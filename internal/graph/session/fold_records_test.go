package session

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/events"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// TestConstants_AreTheWriters: every name the fold holds a copy of, because
// its package sits above this one, is the writer's own, and each predicate is
// the first steer.Compliance names for its kind.
func TestConstants_AreTheWriters(t *testing.T) {
	for _, c := range [][2]string{
		{steerLine, steer.LineType},
		{lineDelivered, string(steer.LineStateDelivered)},
		{lineSuppressed, string(steer.LineStateSuppressed)},
		{lineUnit, string(steer.KindUnit)},
		{lineDecision, string(steer.KindDecision)},
		{roleReuse, slot.RoleReuse},
		{roleConsumer, slot.RoleConsumer},
		{stopPoint, verify.PointStop},
		{stateGreen, string(verify.Green)},
		{stateUnknown, string(verify.Unknown)},
		{noGateKnown, string(verify.NoGateKnown)},
		{ruleViolation, string(verify.Violation)},
		{ruleClear, string(verify.NoRecordedViolation)},
		{owedOpen, string(verify.ObligationOpen)},
		{owedMet, string(verify.ObligationMet)},
		{owedUnmet, string(verify.ObligationUnmet)},
		{owedUnknown, string(verify.ObligationUnknown)},
	} {
		if c[0] != c[1] {
			t.Errorf("the fold's %q is the writer's %q", c[0], c[1])
		}
	}
	for k, want := range map[steer.Kind]string{steer.KindUnit: predOpenedUnit, steer.KindReuse: predCalledSymbol,
		steer.KindConsumer: predEditedOrVerified, steer.KindDecision: predPathsUntouched} {
		if preds, ok := steer.Compliance(k); !ok || preds[0] != want {
			t.Errorf("%s: steer.Compliance %q, the fold states %q", k, preds, want)
		}
	}
}

// executionLine is an execution at seq with landed paths, project and cwd,
// "" for a null one. SYNTHETIC: no writer fills landed yet.
func executionLine(t *testing.T, seq int64, project, cwd string, paths ...string) string {
	t.Helper()
	dir := func(d string) any {
		if d == "" {
			return nil
		}
		return d
	}
	landed := []map[string]string{}
	for _, p := range paths {
		landed = append(landed, map[string]string{"path": p, "op": "modify", "source": "tool"})
	}
	b, err := json.Marshal(map[string]any{"type": store.TypeExecution, "seq": seq, "project": dir(project), "cwd": dir(cwd), "landed": landed, "landed_complete": true})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestEvent_DecodeWrites: an execution's landed paths decode as verify reads
// a write: the project prefix first, else the cwd prefix, cleaned, and
// nothing outside the project; an execution that landed a path outside it is
// marked (WroteOutside), its inside paths kept.
func TestEvent_DecodeWrites(t *testing.T) {
	for _, c := range []struct {
		name, project, cwd string
		paths              []string
		want               []string
		outside            bool
	}{
		{"as the record holds it", "", "", []string{"internal/a/x.go"}, []string{"internal/a/x.go"}, false},
		{"under the project", "/w/p", "/w/p", []string{"/w/p/internal/a/x.go"}, []string{"internal/a/x.go"}, false},
		{"project before cwd", "/w/p", "/w/p/sub", []string{"/w/p/sub/x.go"}, []string{"sub/x.go"}, false},
		{"cwd without a project", "", "/w/p", []string{"/w/p/x.go"}, []string{"x.go"}, false},
		{"relative, cleaned", "/w/p", "/w/p", []string{"./a/../b/c.go"}, []string{"b/c.go"}, false},
		{"climbs out", "/w/p", "/w/p", []string{"../q/x.go"}, nil, true},
		{"outside the project", "/w/p", "/w/p", []string{"/etc/hosts"}, nil, true},
		{"an alias of the project", "/private/tmp/t", "/private/tmp/t", []string{"/tmp/t/x.go"}, nil, true},
		{"a sibling is not below", "/w/p", "", []string{"/w/pab/x.go"}, nil, true},
		{"the project itself", "/w/p", "", []string{"/w/p"}, nil, true},
		{"the project's parent", "/w/p", "", []string{"/w/p/.."}, nil, true},
		{"a project with a trailing slash", "/w/p/", "", []string{"/w/p/x.go"}, []string{"x.go"}, false},
		{"the root is no prefix", "/", "", []string{"/etc/hosts"}, nil, true},
		{"a drive letter without case", `C:\r`, "", []string{`c:\r\a\b.go`}, []string{"a/b.go"}, false},
		{"another drive", `C:\r`, "", []string{`D:\o\x.go`}, nil, true},
		{"inside and outside", "/w/p", "/w/p", []string{"a.go", "/w/p/sub/b.go", "/etc/x"}, []string{"a.go", "sub/b.go"}, true},
		{"none landed", "/w/p", "/w/p", nil, nil, false},
	} {
		ev := recordEvent(t, executionLine(t, 3, c.project, c.cwd, c.paths...))
		if !reflect.DeepEqual(ev.Wrote, c.want) || ev.WroteOutside != c.outside || ev.WroteWithheld {
			t.Errorf("%s: Wrote %q, outside %v, withheld %v; want %q, outside %v", c.name, ev.Wrote, ev.WroteOutside, ev.WroteWithheld, c.want, c.outside)
		}
	}
}

// TestEvent_OnlyLandedIsWritten: a declaration says what was asked and never
// writes, whatever paths it names or withholds; a landed list the record says
// is not complete is withheld beside the paths it holds, and one below record
// scope v5, all null, is neither.
func TestEvent_OnlyLandedIsWritten(t *testing.T) {
	for _, c := range []struct {
		name, line string
		wrote      []string
		withheld   bool
	}{
		{"an edit's declaration", `{"type":"declaration","seq":3,"tool_name":"Edit","file_path":"/w/p/x.go","project":"/w/p","cwd":"/w/p"}`, nil, false},
		{"a shell line's declaration", `{"type":"declaration","seq":3,"tool_name":"Bash","written_paths":["a.go","/etc/x"],"project":"/w/p"}`, nil, false},
		{"a withheld declaration", `{"type":"declaration","seq":3,"file_path":null,"file_path_withheld":"no_consent"}`, nil, false},
		{"a landed list on a declaration", `{"type":"declaration","seq":3,"landed":[{"path":"a.go","op":"create"}],"landed_complete":false}`, nil, false},
		{"an instructions file", `{"type":"instructions","seq":3,"file_path":"/w/p/CLAUDE.md"}`, nil, false},
		{"each op", `{"type":"execution","seq":3,"landed":[{"path":"a.go","op":"create"},{"path":"b.go","op":"delete"}],"landed_complete":true}`, []string{"a.go", "b.go"}, false},
		{"not complete", `{"type":"execution","seq":3,"landed":[{"path":"a.go","op":"modify"}],"landed_complete":false}`, []string{"a.go"}, true},
		{"not complete and empty", `{"type":"execution","seq":3,"landed":[],"landed_complete":false}`, nil, true},
		{"below v5", `{"type":"execution","seq":3,"landed":null,"landed_complete":null}`, nil, false},
		{"before the key", `{"type":"execution","seq":3}`, nil, false},
	} {
		ev := recordEvent(t, c.line)
		if !reflect.DeepEqual(ev.Wrote, c.wrote) || ev.WroteWithheld != c.withheld || ev.WroteOutside {
			t.Errorf("%s: Wrote %q, withheld %v, outside %v; want %q, %v", c.name, ev.Wrote, ev.WroteWithheld, ev.WroteOutside, c.wrote, c.withheld)
		}
	}
}

// TestEvent_DecodeCheckpoint: a verify record at point stop is a Stop's
// checkpoint, with a verdict only where it holds the snapshot
// (record_green, true or false); a verify record at another point or with
// none, and any other record carrying the keys, are neither.
func TestEvent_DecodeCheckpoint(t *testing.T) {
	for _, c := range []struct {
		name, line          string
		checkpoint, verdict bool
	}{
		{"bare", `{"type":"verify","seq":12,"point":"stop","point_seq":11}`, true, false},
		{"record_green null", `{"type":"verify","seq":12,"point":"stop","record_green":null}`, true, false},
		{"green", `{"type":"verify","seq":12,"point":"stop","record_green":true}`, true, true},
		{"not green", `{"type":"verify","seq":12,"point":"stop","record_green":false}`, true, true},
		{"a subagent's stop", `{"type":"verify","seq":12,"point":"` + verify.PointSubagentStop + `","record_green":true}`, false, false},
		{"no point", `{"type":"verify","seq":12,"record_green":true}`, false, false},
		{"a ledger line", `{"type":"ledger","seq":12,"point":"stop","record_green":true,"obligations":[]}`, false, false},
		{"a declaration", `{"type":"declaration","seq":12,"point":"stop","record_green":true}`, false, false},
	} {
		if ev := recordEvent(t, c.line); ev.Checkpoint != c.checkpoint || ev.Verdict != c.verdict {
			t.Errorf("%s: Checkpoint %v, Verdict %v; want %v, %v", c.name, ev.Checkpoint, ev.Verdict, c.checkpoint, c.verdict)
		}
	}
}

// TestEvent_DecodeSnapshot: a real verify.Checkpoint, as it marshals, decodes
// to one row per gate, rule and unresolved check with its state, and the three
// cut counts summed. Every gate state and rule verdict verify has is mapped.
func TestEvent_DecodeSnapshot(t *testing.T) {
	c := &verify.Checkpoint{Type: store.TypeVerify, SchemaVersion: store.EventSchemaVersion, Point: verify.PointStop,
		GatesOmitted: 1, SpecVerdictsOmitted: 2, IntegrityOmitted: 4}
	var want []ObligationRef
	for _, s := range verify.States {
		for _, required := range []bool{true, false} {
			id, state := string(s)+map[bool]string{true: "-required"}[required], owedOpen
			switch {
			case s == verify.Green:
				state = owedMet
			case s == verify.Unknown:
				state = owedUnknown
			case required:
				state = owedUnmet
			}
			c.Gates = append(c.Gates, verify.CheckpointGate{Gate: id, Kind: "test", Required: required, State: s})
			want = append(want, ObligationRef{ID: "gate:" + id, Kind: "test", State: state})
		}
	}
	for v, state := range map[verify.RuleVerdictValue]string{verify.Violation: owedUnmet, verify.NoRecordedViolation: owedMet,
		verify.RuleUnknown: owedUnknown, verify.Insufficient: owedUnknown} {
		c.SpecVerdicts = append(c.SpecVerdicts, verify.CheckpointRuleVerdict{Rule: verify.SlotID("spec:" + string(v)), Verdict: v})
		want = append(want, ObligationRef{ID: "rule:spec:" + string(v), Kind: "spec_rule", State: state})
	}
	c.Integrity.Unresolved = []verify.IntegrityEntry{{Check: verify.SkipAdded, Marker: "go.t_skip", Seq: 4}}
	want = append(want, ObligationRef{ID: "integrity:skip_added", Kind: "integrity", State: owedUnmet})
	if ev := decoded(t, 9, c); !slices.Equal(ev.Obligations, want) || ev.ObligationsOmitted != 7 || !ev.Verdict || ev.DoneFlagged {
		t.Errorf("decoded %+v\nwant rows %+v, 7 omitted", ev, want)
	}
}

// TestEvent_DecodeDoneFlagged: only a strict claim whose verdict is a gate
// state other than green flags the Stop.
func TestEvent_DecodeDoneFlagged(t *testing.T) {
	flagged := func(claims ...verify.ClaimVerdict) bool {
		return decoded(t, 9, &verify.Checkpoint{Type: store.TypeVerify, Point: verify.PointStop, Claims: claims}).DoneFlagged
	}
	for _, s := range verify.States {
		c := verify.ClaimVerdict{Class: verify.ClaimDone, Strict: true, Verdict: verify.Verdict(s)}
		if got := flagged(c); got != (s != verify.Green) {
			t.Errorf("a strict claim read %s: flagged %v", s, got)
		}
		if c.Strict = false; flagged(c) {
			t.Errorf("a loose claim read %s is flagged", s)
		}
	}
	silent := verify.ClaimVerdict{Strict: true, Verdict: verify.NoGateKnown}
	if flagged() || flagged(silent) || !flagged(silent, verify.ClaimVerdict{Strict: true, Verdict: verify.Verdict(verify.Red)}) {
		t.Error("no claim or one no gate speaks to is flagged, or an unsupported one beside it is not")
	}
}

// TestStep_AGuardrailHitOutlivesTheStop: a guardrail's hit is in no verify
// record, so the Stop after it leaves its row unmet and counts it, and only a
// clean read settles it; a rule the Stop does name reads as the Stop says.
// Break: keep the conflicts alone, and a Stop pays every guardrail's debt.
func TestStep_AGuardrailHitOutlivesTheStop(t *testing.T) {
	const fence = "guardrail-chesterton-fence"
	hit := func(seq int64, rule string) Event {
		return decoded(t, seq, store.NewRuleHit("s1", "PostToolUse", rule, "sha256:1", seq-1, 1))
	}
	stop := decoded(t, 6, &verify.Checkpoint{Type: store.TypeVerify, Point: verify.PointStop,
		SpecVerdicts: []verify.CheckpointRuleVerdict{{Rule: "spec:a", Verdict: verify.NoRecordedViolation}}})
	f := stepAll(hit(3, fence), hit(4, "spec:a"), stop)
	row := func(id, state string) ObligationRef {
		return ObligationRef{ID: "rule:" + id, Kind: "spec_rule", State: state}
	}
	if want := []ObligationRef{row(fence, owedUnmet), row("spec:a", owedMet)}; !slices.Equal(f.Obligations, want) || len(f.Verdicts) != 1 || f.Verdicts[0].Unmet != 1 {
		t.Fatalf("after the Stop: %+v, verdicts %+v; want %+v and one unmet", f.Obligations, f.Verdicts, want)
	}
	Step(&f, decoded(t, 8, store.NewCodeChecked("s1", "PostToolUse", fence, "sha256:1", 7, 1)))
	if want := []ObligationRef{row(fence, owedMet), row("spec:a", owedMet)}; !slices.Equal(f.Obligations, want) {
		t.Errorf("after a clean read: %+v; want %+v", f.Obligations, want)
	}
}

// TestStep_Snapshot: a Stop's rows replace the ones before it but for the
// conflicts and guardrail hits, which no verify record holds (while a spec
// rule removed from spec.json clears when the next Stop omits it); its verdict
// counts the unmet rows of all; a bare checkpoint changes no row and stays without a verdict; and
// every checkpoint is in Verdicts or StopsWithoutVerdict. A Frontier copied
// before a Step keeps its own lists. SYNTHETIC events.
func TestStep_Snapshot(t *testing.T) {
	conflict := ObligationRef{ID: "conflict:f1:k", Kind: "boundary_cross", State: owedUnmet}
	guardrail := ObligationRef{ID: "rule:guardrail-skip", Kind: kindSpecRule, State: owedUnmet}
	f := stepAll(
		Event{Seq: 7, Type: store.TypeSpecEvent, RuleID: "guardrail-skip", RuleState: owedUnmet},
		Event{Seq: 8, Type: store.TypeConflictCheck, ConflictFile: "f1", Obligations: []ObligationRef{conflict}},
		Event{Seq: 9, Type: store.TypeVerify, Checkpoint: true},
		Event{Seq: 10, Type: store.TypeVerify, Checkpoint: true, Verdict: true, DoneFlagged: true, ObligationsOmitted: 3,
			Obligations: []ObligationRef{{ID: "gate:a", State: owedUnmet}, {ID: "rule:r", State: owedUnmet}}})
	before := mustMarshal(t, f)
	g := f
	Step(&g, Event{Seq: 20, Type: store.TypeVerify, Checkpoint: true, Verdict: true, Obligations: []ObligationRef{{ID: "gate:b", State: owedMet}}})
	Step(&g, Event{Seq: 30, Type: store.TypeVerify, Checkpoint: true})
	if after := mustMarshal(t, f); after != before {
		t.Errorf("a copy changed; %s", firstDiff(after, before))
	}
	if want := []ObligationRef{guardrail, conflict, {ID: "gate:b", State: owedMet}}; !slices.Equal(g.Obligations, want) || g.ObligationsAt != 20 || g.ObligationsOmitted != 0 {
		t.Errorf("Obligations %+v at %d, omitted %d; want %+v at 20, 0", g.Obligations, g.ObligationsAt, g.ObligationsOmitted, want)
	}
	if want := []VerdictRef{{Seq: 10, DoneFlagged: true, Unmet: 4}, {Seq: 20, Unmet: 2}}; !slices.Equal(g.Verdicts, want) || !slices.Equal(g.StopsWithoutVerdict, []int64{9, 30}) {
		t.Errorf("Verdicts %+v, without %v; want %+v, [9 30]", g.Verdicts, g.StopsWithoutVerdict, want)
	}
}

// TestStep_OneRowPerID: two gates of one id, as two project roots give, are
// one row in the state that owes more, in either order. SYNTHETIC events.
func TestStep_OneRowPerID(t *testing.T) {
	states := []string{owedMet, owedOpen, owedUnknown, owedUnmet}
	for i, a := range states {
		for j, b := range states {
			f := stepAll(Event{Seq: 5, Checkpoint: true, Verdict: true, Obligations: []ObligationRef{{ID: "gate:x", State: a}, {ID: "gate:x", State: b}}})
			if len(f.Obligations) != 1 || f.Obligations[0].State != states[max(i, j)] {
				t.Errorf("%s then %s: %+v; want one row, %s", a, b, f.Obligations, states[max(i, j)])
			}
		}
	}
}

// TestStep_ConflictCheck: a conflict_check, as its writer marshals it,
// replaces the conflicts of its own file and no other row, and one that found
// nothing clears them.
func TestStep_ConflictCheck(t *testing.T) {
	check := func(seq int64, file string, keys ...string) Event {
		var rows []store.ConflictCheckRow
		for _, k := range keys {
			rows = append(rows, store.ConflictCheckRow{Kind: "boundary_cross", RuleID: "b1", Unit: "u-" + k, Key: k})
		}
		return decoded(t, seq, store.NewConflictCheck("s1", seq-1, "c0ffee", file, rows, 1))
	}
	row := func(file, key string) ObligationRef {
		return ObligationRef{ID: "conflict:" + file + ":" + key, Kind: "boundary_cross", Unit: "u-" + key, State: owedUnmet}
	}
	gate := ObligationRef{ID: "gate:a", State: owedMet}
	f := stepAll(Event{Seq: 2, Checkpoint: true, Verdict: true, Obligations: []ObligationRef{gate}},
		check(4, "f1", "k1", "k2"), check(6, "f11", "k1"), check(8, "f1", "k3", "k3"))
	if want := []ObligationRef{gate, row("f11", "k1"), row("f1", "k3")}; !slices.Equal(f.Obligations, want) || f.ObligationsAt != 8 {
		t.Errorf("Obligations %+v at %d; want %+v at 8", f.Obligations, f.ObligationsAt, want)
	}
	g := f
	Step(&g, check(10, "f1"))
	if want := []ObligationRef{gate, row("f11", "k1")}; !slices.Equal(g.Obligations, want) || g.ObligationsAt != 10 || len(f.Obligations) != 3 {
		t.Errorf("after a clean check: %+v at %d, the copy %+v; want %+v at 10", g.Obligations, g.ObligationsAt, f.Obligations, want)
	}
}

// TestStep_SpecEvent: a rule_hit of a landed call owes its rule's row, the
// one a verify record's rule names; a code_checked settles a row that is
// there and makes none; a hit that names no execution, or a reason this reader
// does not know, changes nothing. A copy keeps its own row.
func TestStep_SpecEvent(t *testing.T) {
	hit := func(seq, landed int64, rule string) Event {
		return decoded(t, seq, store.NewRuleHit("s1", "PostToolUse", rule, "sha256:1", landed, 1))
	}
	clean := func(seq int64, rule string) Event {
		return decoded(t, seq, store.NewCodeChecked("s1", "PostToolUse", rule, "sha256:1", seq-1, 1))
	}
	other := store.NewRuleHit("s1", "PostToolUse", "spec:z", "sha256:1", 3, 1)
	other.Reason = "a later reason"
	owed := func(state string) []ObligationRef {
		return []ObligationRef{{ID: "rule:spec:a", Kind: "spec_rule", State: state}}
	}
	if f := stepAll(hit(4, 0, "spec:a"), decoded(t, 5, other)); len(f.Obligations) != 0 || f.ObligationsAt != 0 {
		t.Errorf("no landed call and an unknown reason: %+v at %d; want nothing", f.Obligations, f.ObligationsAt)
	}
	met := stepAll(Event{Seq: 2, Checkpoint: true, Verdict: true, Obligations: owed(owedMet)}, clean(3, "spec:new"))
	if !slices.Equal(met.Obligations, owed(owedMet)) {
		t.Errorf("a clean read of a rule with no row: %+v; want none made", met.Obligations)
	}
	raised := met
	Step(&raised, hit(6, 5, "spec:a"))
	cleared := raised
	Step(&cleared, clean(8, "spec:a"))
	if !slices.Equal(met.Obligations, owed(owedMet)) || !slices.Equal(raised.Obligations, owed(owedUnmet)) || raised.ObligationsAt != 6 ||
		!slices.Equal(cleared.Obligations, owed(owedMet)) || cleared.ObligationsAt != 8 {
		t.Errorf("met %+v, raised %+v at %d, cleared %+v at %d", met.Obligations, raised.Obligations, raised.ObligationsAt, cleared.Obligations, cleared.ObligationsAt)
	}
	if f := stepAll(hit(4, 3, "spec:a")); !slices.Equal(f.Obligations, owed(owedUnmet)) {
		t.Errorf("a first hit: %+v; want %+v", f.Obligations, owed(owedUnmet))
	}
}

// TestEvent_DecodeSession: compact is a boundary and an epoch, resume a
// boundary alone, startup, clear and no source neither, and only a session
// record is read for them; a session it continues is kept where one is named.
func TestEvent_DecodeSession(t *testing.T) {
	for _, c := range []struct {
		name, line          string
		boundary, compacted bool
		continues           string
	}{
		{"compact", string(sessionLineSynthetic(t, 4, events.Compact)), true, true, ""},
		{"resume", string(sessionLineSynthetic(t, 4, events.Resume)), true, false, ""},
		{"startup", string(sessionLineSynthetic(t, 4, "startup")), false, false, ""},
		{"clear, continuing", `{"type":"session","seq":4,"source":"clear","continues":"s0"}`, false, false, "s0"},
		{"continues null", `{"type":"session","seq":4,"source":"clear","continues":null}`, false, false, ""},
		{"no source", `{"type":"session","seq":4}`, false, false, ""},
		{"source null", `{"type":"session","seq":4,"source":null}`, false, false, ""},
		{"a compact record", `{"type":"compact","seq":4,"trigger":"auto","source":"compact","continues":"s0"}`, false, false, ""},
		{"a declaration", `{"type":"declaration","seq":4,"source":"resume"}`, false, false, ""},
	} {
		if ev := recordEvent(t, c.line); ev.Boundary != c.boundary || ev.Compacted != c.compacted || ev.Continues != c.continues {
			t.Errorf("%s: Boundary %v, Compacted %v, Continues %q; want %v, %v, %q", c.name, ev.Boundary, ev.Compacted, ev.Continues, c.boundary, c.compacted, c.continues)
		}
	}
}

// TestStep_Session: the epoch counts compactions alone, the last boundary is
// the last compact or resume, and a record that continues none keeps the link
// an earlier one made. SYNTHETIC events.
func TestStep_Session(t *testing.T) {
	f := stepAll(Event{Seq: 1, Type: store.TypeSession, Continues: "s0"}, Event{Seq: 3, Type: store.TypeSession, Boundary: true, Compacted: true},
		Event{Seq: 5, Type: store.TypeSession}, Event{Seq: 8, Type: store.TypeSession, Boundary: true, Compacted: true},
		Event{Seq: 9, Type: store.TypeSession, Boundary: true}, Event{Seq: 10, Type: store.TypeSession})
	if f.CompactionEpoch != 2 || f.LastBoundary != 9 || f.Continues != "s0" {
		t.Errorf("epoch %d, last boundary %d, continues %q; want 2, 9, s0", f.CompactionEpoch, f.LastBoundary, f.Continues)
	}
}

// TestStep_Directives: an added directive stands open from its record; one it
// replaces is superseded, one a revocation names dropped, and both stay; one
// added again stands open from the later record in its new form. An item with
// an op the fold does not know, or an add with no id, adds nothing. A copy
// keeps its own list.
func TestStep_Directives(t *testing.T) {
	item := func(op, kind, id string, replaces ...string) store.DirectiveItem {
		return store.DirectiveItem{Op: op, Kind: kind, FactID: id, ReplacesFactIDs: replaces}
	}
	rec := func(seq int64, items ...store.DirectiveItem) Event {
		return decoded(t, seq, store.NewDirectiveRecord("s1", nil, items, 1))
	}
	status := func(f Frontier) map[string]DirectiveRef {
		m := map[string]DirectiveRef{}
		for _, d := range f.Directives {
			m[d.FactID] = DirectiveRef{Kind: d.Kind, Status: d.Status, StatedAt: d.StatedAt}
		}
		return m
	}
	f := stepAll(rec(3, item("add", "directive", "a"), item("add", "directive", "b"), item("add", "directive", "c")))
	before := mustMarshal(t, f)
	g := f
	for _, ev := range []Event{
		rec(5, item("add", "correction", "d", "a"), item("revoke", "revoke", "", "b")),
		rec(6, item("later", "directive", "e", "c"), item("add", "directive", "", "nobody")),
	} {
		Step(&g, ev)
	}
	want := map[string]DirectiveRef{
		"a": {Kind: "directive", Status: ReqSuperseded, StatedAt: 3}, "b": {Kind: "directive", Status: ReqDropped, StatedAt: 3},
		"c": {Kind: "directive", Status: ReqOpen, StatedAt: 3}, "d": {Kind: "correction", Status: ReqOpen, StatedAt: 5},
	}
	if got := status(g); !reflect.DeepEqual(got, want) {
		t.Errorf("directives %+v\nwant %+v", got, want)
	}
	Step(&g, rec(9, item("add", "correction", "a", "d")))
	want["a"], want["d"] = DirectiveRef{Kind: "correction", Status: ReqOpen, StatedAt: 9}, DirectiveRef{Kind: "correction", Status: ReqSuperseded, StatedAt: 5}
	if got := status(g); !reflect.DeepEqual(got, want) || len(g.Directives) != 4 {
		t.Errorf("stated again: %+v\nwant %+v", got, want)
	}
	if after := mustMarshal(t, f); after != before {
		t.Errorf("a copy changed; %s", firstDiff(after, before))
	}
}

// TestStep_IntentEvents: a prompt record is an intent at its own seq, and its
// steer lines are the same one; prompts with no id are each their own, with
// no digest; and a briefing line, which has no prompt either, supersedes
// nothing on their account.
func TestStep_IntentEvents(t *testing.T) {
	f := stepAll(recordEvent(t, `{"type":"prompt","seq":1,"prompt_id":"p1"}`), unitLine(1, "l1", "p1", "a"),
		recordEvent(t, `{"type":"prompt","seq":3,"prompt_id":null,"prompt_id_withheld":"oversize"}`), Event{Seq: 4, Intent: true},
		unitLine(5, "b1", "", "b"), recordEvent(t, `{"type":"declaration","seq":6,"prompt_id":"p9"}`))
	ref := func(n int, digest string, at int64) IntentRef {
		return IntentRef{ID: string(graph.PromptNodeID("s1", n)), Digest: digest, StatedAt: at, Status: ReqOpen}
	}
	if want := []IntentRef{ref(1, "p1", 1), ref(2, "", 3), ref(3, "", 4)}; !slices.Equal(f.Intents, want) {
		t.Errorf("Intents %+v\nwant %+v", f.Intents, want)
	}
	if a := unitReq(f, "a"); a.Status != ReqOpen {
		t.Errorf("a briefing line superseded %+v", a)
	}
}
