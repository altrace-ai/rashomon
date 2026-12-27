package session

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// FrontierSchema is the frontier's own schema, written first as "schema".
const FrontierSchema = 1

// foldVersion is the version of the rules Step applies, written as
// "fold_version" in every frontier it folds: with ledgerVersion and Through it
// is a saved frontier's key, and a frontier of another version is a miss
// (ParseFrontier, Catch), folded again in full and never continued. A change
// to what Step writes for any input bumps it, and
// TestFold_GoldenTiesFoldVersionSynthetic fails on a change that does not:
// its golden is the frontier its events fold to under this version. The
// limit is the golden's inputs: a Step change no golden input exercises
// passes unbumped.
//
// Version 2 reads the records the hooks write (contract C5): Touched from an
// execution's landed writes and never from a declaration, Obligations and
// Verdicts from the Stop's verify record, conflict_check and spec_event, and
// Directives and CompactionEpoch from the directive and session records.
const foldVersion = 2

// ledgerVersion is the version of the obligation ids the fold makes
// (checkpointRows, conflictsOf, ruleOwed), written as "ledger_version": it moves
// with what an id names, since a change there makes the ids a saved frontier
// holds another ledger's. The ids of fold_version 2 are its first: no writer
// ever wrote the ledger line that version 1 read.
const ledgerVersion = 1

// Mark is an event's place in the merged order (Event.Before): its seq,
// whether it is a steer line, and a line's clock and id. Frontier.Through
// holds the last applied event's. The zero Mark is an empty fold's and sorts
// before every event a log holds: record seqs start at 1, and a record sorts
// before a line at its seq, so only a line at after_seq 0 shares its seq, and
// a line sorts after the zero Mark's record place.
type Mark struct {
	Seq      int64  `json:"seq"`
	Steer    bool   `json:"steer"`
	AtUnixMS int64  `json:"at_unix_ms"`
	ID       string `json:"id"`
}

// ReqStatus is where a requirement stands in the session's history. open
// goes to met_once at evidence after StatedAt, or to superseded when a later
// prompt's delivered line moves past it (supersede). superseded goes to
// met_once at evidence as open does, or back to open only when a delivered
// line states the same Pred and Arg again, never by evidence, a prompt alone
// or time (require). met_once is final. dropped is written on no requirement,
// only on a directive the person revoked. met_once is history and
// named for it: satisfied at least once after StatedAt, MetAt the first such
// seq, so a later red run or a removed call never undoes it. Whether a
// requirement holds now is the Stop's to say; a reader never renders met_once
// as met, holds or verified. superseded is not met: a list or count of
// unfinished requirements includes it, marked.
//
// A DirectiveRef takes three of them: open while it stands, superseded once a
// later directive replaces it and dropped once the person revokes it.
type ReqStatus string

const (
	ReqOpen       ReqStatus = "open"
	ReqMetOnce    ReqStatus = "met_once"
	ReqDropped    ReqStatus = "dropped"
	ReqSuperseded ReqStatus = "superseded"
)

// Frontier is a session's state folded from its record and steer log: a
// pure function of them, so deleting a saved one changes no answer, only its
// cost. Every string in it is an id, a digest or a closed name, never prompt
// or file words (TestFrontier_WordsByReference). It holds no map, so its
// JSON is its canonical order (MarshalFrontier).
//
// What it holds and leaves out, each for a reason: no Repo and no Commit,
// because no record line carries a repo id or the session's start commit,
// and a field the record cannot give would make the frontier more than a
// function of its logs; no Drift yet, which a later fold_version adds;
// ObligationsAt, because obligations carry over from one Stop to the next
// and a reader must know which record they are from; ObligationsOmitted, the
// rows the Stop's record cut, so a short list is never
// read as a complete one; Touched holds files, not units, for the same
// reason (its doc); TouchedWithheld and TouchedOutside, the writes Touched
// cannot place in the project, counted for the same reason;
// StopsWithoutVerdict, the Stop checkpoints that hold no verdict; VerdictRef's
// DoneFlagged and Unmet, named for what the writer decides (VerdictRef's
// doc); a ReqState keyed Pred:Arg, not by its line's key, because one steer
// line's slots hold up to five graph lines; and ReqState's LastStatedAt,
// which supersede reads: a Catch from a saved frontier must know it, and no
// other field holds it. FoldVersion, LedgerVersion and Through are the saved
// frontier's key: the versions live here and nowhere else, the file's
// envelope holding only its schema and cursors, and Through is the last
// applied event's place in the merged order, not a seq bound, because a
// steer line's after_seq can name a seq a later line has passed.
type Frontier struct {
	Schema int `json:"schema"`
	// FoldVersion and LedgerVersion are foldVersion and ledgerVersion as the
	// frontier was folded, and Through is the place of the last event it
	// applied, Mark{} for none: the three are its key. A frontier is continued
	// only under its own versions and only by events after Through (Catch);
	// they follow Schema so a file opens with its validity key.
	FoldVersion   int    `json:"fold_version"`
	LedgerVersion int    `json:"ledger_version"`
	Through       Mark   `json:"through"`
	Session       string `json:"session"`
	Continues     string `json:"continues"`
	// Intents are the session's prompts by reference: graph.PromptNodeID
	// and the prompt digest.
	Intents []IntentRef `json:"intents"`
	// Reqs are the requirements the session's delivered lines stated, one
	// per key Pred:Arg, the first kept, StatedAt the stating line's
	// after_seq (require), each from one graph line (graphSlot.stated):
	// opened_unit, called_symbol and edited_or_verified on a path as the
	// line holds it, its keyed digest at record scope v4, and
	// paths_untouched on a decision id. The fold marks only opened_unit,
	// met_once at a later write under the unit (openedUnit); it never marks
	// the rest, and no Stop resolves them. A later prompt's line supersedes
	// an earlier Req of a predicate it states on another argument, and a
	// line stating a superseded Req again reopens it (supersede, require).
	// Open is "not seen met", never "not done" or "unmet": the record names
	// no read, and a write it withheld or placed outside the project
	// (TouchedWithheld, TouchedOutside) meets nothing. The ID is opaque: a
	// reader takes Pred and Arg from their fields and never splits the ID,
	// since an Arg may hold a colon.
	Reqs      []ReqState    `json:"reqs"`
	Decisions []DecisionRef `json:"decisions"`
	// Touched are file ids: the graph.FileID of each project-relative path
	// an execution's landed list says was created, modified or deleted,
	// sorted and unique, so one log always folds to one list. Landed only,
	// never declared: a call that was denied or failed wrote nothing, and a
	// declaration says only what was asked. Below record scope v5 an execution
	// holds no landed list, so Touched is empty there and no count says so.
	// Files, not units: a unit id needs the language's
	// resolver, and pylite's units come from the index, not the record, so a
	// unit here would make the frontier more than a function of its logs. The
	// unit form and the global form are the reader's, made at read time:
	// lang.Registry maps a file to its unit, and the repo id makes the global
	// id (graph.GlobalID).
	Touched []string `json:"touched"`
	// TouchedWithheld counts executions, not files: each whose landed list the
	// record says is not complete (landed_complete false: over the list's
	// caps, or a tree that could not be read whole) counts once, beside the
	// paths it does hold. When it is above zero Touched is not every file the
	// session wrote, and nothing built from it may say every.
	TouchedWithheld int `json:"touched_withheld"`
	// TouchedOutside counts executions, not files, that landed a write
	// outside the project: still absolute after the project and cwd
	// prefixes are cut, climbing out, or on another drive (inProject). An
	// execution with paths on both sides adds its inside ones to Touched
	// and counts once here. No symlink is resolved, so a path written
	// through an alias of the project (/tmp for /private/tmp) is outside.
	// Both counts at zero still do not make an empty Touched "wrote nothing":
	// a record below scope v5, or written before the landed list, holds none.
	TouchedOutside int `json:"touched_outside"`
	// Obligations are the rows the last Stop's verify record left, one per
	// gate, spec rule and integrity check, with what the records since have
	// changed, as of the last such record's seq (ObligationsAt): a
	// conflict_check replaces the conflicts of its file, a rule_hit raises
	// its rule's row and a code_checked clears it. A conflict outlives a Stop,
	// since the verify record holds none. Each state is one of open, met,
	// unmet and unknown: unknown never reads unmet, which would claim a
	// failure nobody saw. ObligationsOmitted is the rows the Stop's record cut
	// to fit; above zero, the list is not every obligation, and nothing built
	// from it may say every. UnitRowsCut is 0: no record holds a unit row or
	// a count of the ones cut.
	Obligations        []ObligationRef `json:"obligations"`
	ObligationsAt      int64           `json:"obligations_at"`
	ObligationsOmitted int             `json:"obligations_omitted"`
	UnitRowsCut        int             `json:"unit_rows_cut"`
	Delivered          []LineRef       `json:"delivered"`
	Verdicts           []VerdictRef    `json:"verdicts"`
	// StopsWithoutVerdict are the seqs of the Stop checkpoints the record
	// holds that Verdicts has no entry for: the record has no snapshot keys
	// (record_green absent). The Stop happened; its verdict was not logged,
	// and nothing may read it as not done. Each checkpoint is in Verdicts or
	// here, never both, so len(Verdicts) + len(StopsWithoutVerdict) is the
	// record's Stop checkpoints.
	StopsWithoutVerdict []int64 `json:"stops_without_verdict"`
	// CompactionEpoch counts the session records at source compact, 0 before
	// the first: the key a compaction's briefing is given under.
	CompactionEpoch int `json:"compaction_epoch"`
	// Directives are what the person asked to stand, by digest and closed
	// token, one per FactID, each with whether it still stands. A replaced or
	// revoked one stays, marked, so a reader can say what changed.
	Directives []DirectiveRef `json:"directives"`
	// LastBoundary is the seq of the last session record whose SessionStart
	// source is compact or resume, where the session's context was rebuilt;
	// 0 for none. Startup is no boundary, and neither is clear: clear starts
	// a new run, and that run's Continues carries the link.
	LastBoundary int64 `json:"last_boundary"`
}

// IntentRef is one prompt by reference. Its Status is open and only open in
// v1: no rule closes, meets or supersedes an intent.
type IntentRef struct {
	ID       string    `json:"id"`
	Digest   string    `json:"digest"`
	StatedAt int64     `json:"stated_at"`
	Status   ReqStatus `json:"status"`
}

// ReqState is a requirement by its predicate's name and argument, so a
// frontier is printed, compared and re-delivered without the store.
// StatedAt is the after_seq of the first delivered line that named it, kept
// for good; LastStatedAt is the last such line's, which supersede reads;
// MetAt is the seq of the first evidence after StatedAt, 0 until met_once.
// SupersededBy is the IntentRef.ID of the prompt whose line superseded it,
// set exactly while Status is superseded: a line that states it again, or
// evidence that marks it met_once, empties it, and after a reopen the next
// supersede sets it anew.
type ReqState struct {
	ID           string    `json:"id"`
	Pred         string    `json:"pred"`
	Arg          string    `json:"arg"`
	Status       ReqStatus `json:"status"`
	StatedAt     int64     `json:"stated_at"`
	LastStatedAt int64     `json:"last_stated_at"`
	MetAt        int64     `json:"met_at"`
	SupersededBy string    `json:"superseded_by"`
}

// DecisionRef is a delivered decision line: the ids it applies to and what
// it asks of them.
type DecisionRef struct {
	IDs    []string `json:"ids"`
	Action string   `json:"action"`
}

// DirectiveRef is one directive as its record states it: a value with no
// pointer, so ScopePathsWithheld is "" where the record's key is null, and no
// word of the person's, only the clause's keyed digest and length. ScopePaths
// is empty below record scope v5, where only ScopePathDigests are kept.
// StatedAt is the seq of the last directive record that added it.
type DirectiveRef struct {
	FactID             string    `json:"fact_id"`
	Kind               string    `json:"kind"`
	Polarity           string    `json:"polarity"`
	SaidDigest         string    `json:"said_digest"`
	SaidBytes          int       `json:"said_bytes"`
	ScopePaths         []string  `json:"scope_paths"`
	ScopePathDigests   []string  `json:"scope_path_digests"`
	Programs           []string  `json:"programs"`
	ScopePathsWithheld string    `json:"scope_paths_withheld"`
	StatedAt           int64     `json:"stated_at"`
	Status             ReqStatus `json:"status"`
}

// ObligationRef is one row owed: "gate:", "rule:", "integrity:" or
// "conflict:" and what it names, with its state.
type ObligationRef struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"`
	Unit  string `json:"unit"`
	State string `json:"state"`
}

// LineRef is a steer line the session was delivered.
type LineRef struct {
	ID   string `json:"id"`
	Key  string `json:"key"`
	Kind string `json:"kind"`
	Unit string `json:"unit"`
	Seq  int64  `json:"seq"`
}

// VerdictRef is a Stop's verdict, by the seq of its checkpoint record: the
// verify record at point stop, whose point_seq, the last call record it
// judged, stays on that record.
// DoneFlagged is true when the record holds a strict claim whose verdict is a
// gate state other than green (unsupportedStrict): one of the grounds
// recap.DoneFlag fires on, and the one the record alone can show, so the two
// can differ. False includes a Stop with no claim, so it is never read as
// done or verified. Unmet counts the rows of Obligations in state unmet once
// the Stop's are in, standing conflicts included; open and unknown rows are
// not counted, since neither is a failure seen. A false DoneFlagged is not
// done, and Unmet is not every row still owed.
type VerdictRef struct {
	Seq         int64 `json:"seq"`
	DoneFlagged bool  `json:"done_flagged"`
	Unmet       int   `json:"unmet"`
}

func newFrontier(sessionID string) Frontier {
	return Frontier{Schema: FrontierSchema, FoldVersion: foldVersion, LedgerVersion: ledgerVersion, Session: sessionID}
}

// canon returns f with every slice in its canonical order and every nil
// slice empty, so one state has one encoding. It copies; f is not changed.
// The order is total only while every sort key is unique, which the fold
// keeps: one ReqState per Pred:Arg, one VerdictRef per checkpoint seq, one
// LineRef per steer line id, one DirectiveRef per FactID. Two elements equal on the key and different
// elsewhere would let two input orders encode differently.
func canon(f Frontier) Frontier {
	g := f
	g.Intents = append([]IntentRef{}, f.Intents...)
	sort.Slice(g.Intents, func(i, j int) bool {
		a, b := g.Intents[i], g.Intents[j]
		return a.StatedAt < b.StatedAt || a.StatedAt == b.StatedAt && a.ID < b.ID
	})
	g.Reqs = append([]ReqState{}, f.Reqs...)
	sort.Slice(g.Reqs, func(i, j int) bool {
		a, b := g.Reqs[i], g.Reqs[j]
		return a.StatedAt < b.StatedAt || a.StatedAt == b.StatedAt && a.ID < b.ID
	})
	g.Decisions = make([]DecisionRef, len(f.Decisions))
	for i, d := range f.Decisions {
		ids := append([]string{}, d.IDs...)
		sort.Strings(ids)
		g.Decisions[i] = DecisionRef{IDs: ids, Action: d.Action}
	}
	sort.Slice(g.Decisions, func(i, j int) bool {
		a, b := strings.Join(g.Decisions[i].IDs, "\x00"), strings.Join(g.Decisions[j].IDs, "\x00")
		return a < b || a == b && g.Decisions[i].Action < g.Decisions[j].Action
	})
	g.Touched = append([]string{}, f.Touched...)
	sort.Strings(g.Touched)
	g.Obligations = append([]ObligationRef{}, f.Obligations...)
	sort.Slice(g.Obligations, func(i, j int) bool { return g.Obligations[i].ID < g.Obligations[j].ID })
	g.Delivered = append([]LineRef{}, f.Delivered...)
	sort.Slice(g.Delivered, func(i, j int) bool {
		a, b := g.Delivered[i], g.Delivered[j]
		return a.Seq < b.Seq || a.Seq == b.Seq && a.ID < b.ID
	})
	g.Verdicts = append([]VerdictRef{}, f.Verdicts...)
	sort.Slice(g.Verdicts, func(i, j int) bool { return g.Verdicts[i].Seq < g.Verdicts[j].Seq })
	g.StopsWithoutVerdict = append([]int64{}, f.StopsWithoutVerdict...)
	sort.Slice(g.StopsWithoutVerdict, func(i, j int) bool { return g.StopsWithoutVerdict[i] < g.StopsWithoutVerdict[j] })
	g.Directives = append([]DirectiveRef{}, f.Directives...)
	for i := range g.Directives {
		d := &g.Directives[i]
		d.ScopePaths, d.ScopePathDigests, d.Programs = sorted(d.ScopePaths), sorted(d.ScopePathDigests), sorted(d.Programs)
	}
	sort.Slice(g.Directives, func(i, j int) bool {
		a, b := g.Directives[i], g.Directives[j]
		return a.StatedAt < b.StatedAt || a.StatedAt == b.StatedAt && a.FactID < b.FactID
	})
	return g
}

// sorted is a sorted copy of list, empty for a nil one.
func sorted(list []string) []string {
	s := append([]string{}, list...)
	sort.Strings(s)
	return s
}

// MarshalFrontier encodes f in its canonical order: two orders of one state
// give the same bytes.
func MarshalFrontier(f Frontier) ([]byte, error) {
	return json.Marshal(canon(f))
}

// ParseFrontier decodes a frontier of FrontierSchema, foldVersion and
// ledgerVersion. Any other schema or version, an unknown field or trailing
// data is an error, which a cache reader takes as a miss.
func ParseFrontier(b []byte) (Frontier, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var f Frontier
	if err := dec.Decode(&f); err != nil {
		return Frontier{}, err
	}
	// More would answer false at a stray } or ], which ends no container
	// here; Token reports io.EOF only when nothing but space is left.
	if _, err := dec.Token(); err != io.EOF {
		return Frontier{}, fmt.Errorf("frontier: data after the object")
	}
	if f.Schema != FrontierSchema {
		return Frontier{}, fmt.Errorf("frontier: schema %d, want %d", f.Schema, FrontierSchema)
	}
	if f.FoldVersion != foldVersion || f.LedgerVersion != ledgerVersion {
		return Frontier{}, fmt.Errorf("frontier: fold_version %d, ledger_version %d, want %d and %d", f.FoldVersion, f.LedgerVersion, foldVersion, ledgerVersion)
	}
	return canon(f), nil
}
