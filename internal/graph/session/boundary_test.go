package session

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/events"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// decoded is a record as its writer marshals it, at seq, decoded.
func decoded(t *testing.T, seq int64, rec store.SeqRecord) Event {
	t.Helper()
	rec.SetSeq(&seq)
	b, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	return recordEvent(t, string(b))
}

// recordEvent is line decoded, which must be an event.
func recordEvent(t *testing.T, line string) Event {
	t.Helper()
	ev, ok, err := RecordEvent([]byte(line))
	if err != nil || !ok {
		t.Fatalf("%s: %v, %v", line, ok, err)
	}
	return ev
}

// The two directives of the compacted session, and the paths they name.
const (
	dirKeep  = "fact:dir:aaaaaaaaaaaaaaaaaaaaaaaa"
	dirPrior = "fact:dir:bbbbbbbbbbbbbbbbbbbbbbbb"
)

// compactedSession is one session across a compaction and a resume, every
// record as its writer marshals it but the ones whose keys no writer has yet
// (landed, continues): two directives, a write, a conflict, a Stop with a gate
// owed, the compaction, the second directive replaced by a third, and the
// resume. SYNTHETIC records.
func compactedSession(t *testing.T, scope string) []Event {
	t.Helper()
	add := func(id string, replaces ...string) store.DirectiveItem {
		return store.DirectiveItem{FactID: id, Op: "add", Kind: "directive", Polarity: "neg", SaidDigest: strings.Repeat("ab", 32), SaidBytes: 40,
			ReplacesFactIDs: replaces, ScopePaths: []string{"internal/pay/charge.go"}, ScopePathDigests: []string{strings.Repeat("cd", 32)}}
	}
	directives := func(items ...store.DirectiveItem) *store.DirectiveRecord {
		prompt := "p1"
		rec := store.NewDirectiveRecord("s1", &prompt, items, 1)
		store.GateDirectiveRecord(rec, scope)
		return rec
	}
	stop := &verify.Checkpoint{Type: store.TypeVerify, SchemaVersion: store.EventSchemaVersion, SessionID: "s1", Point: string(verify.PointStop),
		Gates:  []verify.CheckpointGate{{Gate: "spec:unit", Kind: "test", Required: true, State: verify.Stale}},
		Claims: []verify.ClaimVerdict{{Class: verify.ClaimDone, Strict: true, Verdict: verify.Verdict(verify.Stale)}}}
	return []Event{
		recordEvent(t, `{"type":"session","seq":1,"source":"startup","continues":"s0"}`),
		recordEvent(t, `{"type":"prompt","seq":2,"prompt_id":"p1"}`),
		decoded(t, 3, directives(add(dirKeep), add(dirPrior))),
		recordEvent(t, `{"type":"execution","seq":4,"landed":[{"path":"internal/pay/api.go","op":"modify"}],"landed_complete":true}`),
		decoded(t, 5, store.NewConflictCheck("s1", 4, "c0ffee", "sha256:f", []store.ConflictCheckRow{{Kind: "boundary_cross", Unit: "sha256:u", Key: "sha256:k"}}, 1)),
		decoded(t, 6, stop),
		recordEvent(t, string(sessionLineSynthetic(t, 7, events.Compact))),
		decoded(t, 8, directives(add("fact:dir:cccccccccccccccccccccccc", dirPrior))),
		recordEvent(t, string(sessionLineSynthetic(t, 9, events.Resume))),
	}
}

// TestBoundary_TheFrontierSurvivesCompaction: what a briefing after a
// compaction needs is in the frontier folded from the record alone: the
// directives with which of them still stand, the files written, the gate and
// the conflict owed, the epoch and the last boundary. Below record scope v5 no
// directive path is held, its digest is, and the reason is said.
func TestBoundary_TheFrontierSurvivesCompaction(t *testing.T) {
	for _, scope := range []string{store.RecordScopeV4, store.RecordScopeV5} {
		f := Fold("s1", compactedSession(t, scope))
		if f.CompactionEpoch != 1 || f.LastBoundary != 9 || f.Continues != "s0" {
			t.Errorf("%s: epoch %d, last boundary %d, continues %q; want 1, 9, s0", scope, f.CompactionEpoch, f.LastBoundary, f.Continues)
		}
		if len(f.Touched) != 1 || f.Touched[0] != string(graph.FileID("internal/pay/api.go")) {
			t.Errorf("%s: Touched %q", scope, f.Touched)
		}
		states := map[string]ReqStatus{}
		for _, d := range f.Directives {
			states[d.FactID] = d.Status
			paths, withheld := 0, "no_consent"
			if scope == store.RecordScopeV5 {
				paths, withheld = 1, ""
			}
			if len(d.ScopePaths) != paths || d.ScopePathsWithheld != withheld || len(d.ScopePathDigests) != 1 {
				t.Errorf("%s: %+v; want %d paths, withheld %q, one digest", scope, d, paths, withheld)
			}
		}
		if len(states) != 3 || states[dirKeep] != ReqOpen || states[dirPrior] != ReqSuperseded || states["fact:dir:cccccccccccccccccccccccc"] != ReqOpen {
			t.Errorf("%s: directives %v; want the second superseded, the others open", scope, states)
		}
		owed := map[string]string{}
		for _, o := range f.Obligations {
			owed[o.ID] = o.State
		}
		if len(owed) != 2 || owed["gate:spec:unit"] != "unmet" || owed["conflict:sha256:f:sha256:k"] != "unmet" {
			t.Errorf("%s: owed %v; want the gate and the conflict unmet", scope, owed)
		}
		if want := (VerdictRef{Seq: 6, DoneFlagged: true, Unmet: 2}); len(f.Verdicts) != 1 || f.Verdicts[0] != want {
			t.Errorf("%s: Verdicts %+v, want %+v", scope, f.Verdicts, want)
		}
	}
}

// TestBoundary_ReplayFromZeroEqualsCatch: a saved frontier is a cache: folding
// the record from its first line gives the bytes that a frontier saved at any
// line, read back and caught up by the rest gives, so deleting the saved one
// loses no directive and no epoch.
func TestBoundary_ReplayFromZeroEqualsCatch(t *testing.T) {
	for _, scope := range []string{store.RecordScopeV4, store.RecordScopeV5} {
		evs := compactedSession(t, scope)
		full := mustMarshal(t, Fold("s1", evs))
		for j := range evs {
			saved, err := ParseFrontier([]byte(mustMarshal(t, Fold("s1", evs[:j]))))
			if err != nil {
				t.Fatal(err)
			}
			g, ok := Catch(saved, evs[j:])
			if !ok {
				t.Fatalf("%s: catch from %d missed", scope, j)
			}
			if got := mustMarshal(t, g); got != full {
				t.Errorf("%s: catch from %d is not the fold from zero; %s", scope, j, firstDiff(got, full))
			}
		}
	}
}
