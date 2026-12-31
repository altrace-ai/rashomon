package store

import (
	"reflect"
	"strconv"
	"testing"
	"time"
)

// Every kind the 1.2.0 record carries, a literal copy of the Contracts and
// names list in the technical spec. A kind added without a version, or a
// version moved, is a contract change and shows up here.
var frozenKindVersions = map[string]int{
	"declaration": 14, "execution": 14, "terminal": 14,
	"coverage": 3, "gap": 3,
	"session": 5, "prompt": 5, "turn_end": 5, "turn_cost": 5, "human": 5, "subagent": 5,
	"batch": 5, "task": 5, "compact": 5, "instructions": 5, "model": 5,
	"verify": 5, "outcome_join": 5, "write_observed": 5,
	// The first kind added after the freeze (card SPEC-RULES-STOP1, D-b).
	"spec_event": 5,
	// The second (card SPEC-RULES1 1b, #216 ruling 1).
	"after_hit": 5,
	// The third (card ORDER-LIVE1).
	"then_check": 5,
	// The fourth, and the first non-critical (card W-M2.6 hook half; the
	// record type was ruled with the pattern id plan-check).
	"plan_check": 5,
	// The fifth, and the second non-critical (card m2-unitbrief-hook1 D7).
	"unitbrief_miss": 5,
	// The sixth, and the third non-critical (card m2-seam1 D4).
	"conflict_check": 5,
	// The seventh (C5): registered here, its record and writer land with
	// store/directive_record.go.
	"directive": 5,
	// The eighth: a call the PreToolUse hook refused, by its id.
	"pretool_denied": 5,
}

func TestKindVersionsAreTheFrozenTable(t *testing.T) {
	if len(kindVersion) != len(frozenKindVersions) {
		t.Fatalf("%d kinds, want %d", len(kindVersion), len(frozenKindVersions))
	}
	for kind, want := range frozenKindVersions {
		if got, ok := KindVersion(kind); !ok || got != want {
			t.Errorf("KindVersion(%q) = %d (present %v), want %d", kind, got, ok, want)
		}
	}
	if _, steer := KindVersion("steer"); steer {
		t.Error("a steer kind is in the table; ED-1 keeps steer lines out of the record")
	}
}

// TestKindVersionIsReadOnly: the table behind KindVersion is a function,
// not an exported map, so no importer can change what a kind accepts by
// writing into it (adversarial 8).
func TestKindVersionIsReadOnly(t *testing.T) {
	typ := reflect.TypeOf(KindVersion)
	if typ.Kind() != reflect.Func {
		t.Fatalf("KindVersion is a %s, want a func", typ.Kind())
	}
	if typ.String() != "func(string) (int, bool)" {
		t.Errorf("KindVersion is %s, want func(string) (int, bool)", typ)
	}
}

func TestAcceptsKindFollowsTheAcceptanceTable(t *testing.T) {
	cases := []struct {
		kind    string
		version int
		want    bool
	}{
		{"declaration", 1, true}, {"declaration", 4, true}, {"declaration", 5, true}, {"declaration", 6, true}, {"declaration", 0, false},
		{"declaration", CallSchemaVersion + 1, false}, // one above CallSchemaVersion: a shape this reader does not know
		{"execution", 5, true}, {"terminal", 3, true},
		{"coverage", 1, true}, {"coverage", 3, true}, {"coverage", 4, false},
		{"gap", 3, true}, {"gap", 5, false},
		{"session", 5, true}, {"session", 4, false}, {"session", 6, false},
		{"verify", 5, true}, {"write_observed", 5, true},
		{"after_hit", 5, true}, {"after_hit", 4, false}, {"after_hit", 6, false},
		{"then_check", 5, true}, {"then_check", 4, false}, {"then_check", 6, false},
		{"plan_check", 5, true}, {"plan_check", 4, false}, {"plan_check", 6, false},
		{"unitbrief_miss", 5, true}, {"unitbrief_miss", 4, false}, {"unitbrief_miss", 6, false},
		{"conflict_check", 5, true}, {"conflict_check", 4, false}, {"conflict_check", 6, false},
		{"directive", 5, true}, {"directive", 4, false}, {"directive", 6, false},
		{"pretool_denied", 5, true}, {"pretool_denied", 4, false}, {"pretool_denied", 6, false},
		{"steer", 1, false}, {"nothing", 5, false},
	}
	for _, c := range cases {
		if got := AcceptsKind(c.kind, c.version); got != c.want {
			t.Errorf("AcceptsKind(%q, %d) = %v, want %v", c.kind, c.version, got, c.want)
		}
	}
}

// TestPretoolDenied_NamesTheRefusedCallAndNoOther: a pretool_denied AppendRecord
// takes reads back whole, through ReadRun and through a RunVisitor alike; its
// call is one HookDeniedIDs names and Unexecuted does not, a declared call with
// no refusal still reads unexecuted, and a refused id that ran all the same is
// neither. A run with none has a nil set. Break: leave the id out of
// Unexecuted's exclusion, or name a call that has an execution.
func TestPretoolDenied_NamesTheRefusedCallAndNoOther(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"toolu_refused", "toolu_lost", "toolu_ran"} {
		if err := st.AppendDeclaration(testDecl("s1", id)); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.AppendExecution(Execution{Type: TypeExecution, SchemaVersion: SchemaVersion, ToolUseID: "toolu_ran", SessionID: "s1"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"toolu_refused", "toolu_ran", ""} {
		if err := st.AppendRecord("s1", NewPretoolDenied("s1", id, "keep-migrations", "spec", "sha256:1", 1000)); err != nil {
			t.Fatal(err)
		}
	}
	run, err := st.ReadRun("s1")
	if err != nil {
		t.Fatal(err)
	}
	if run.Skipped != 0 || run.Ignored != 0 || len(run.PretoolDenied) != 3 {
		t.Fatalf("read %d skipped, %d ignored, %+v; want three pretool_denied", run.Skipped, run.Ignored, run.PretoolDenied)
	}
	if d := run.PretoolDenied[0]; !d.Critical || d.Seq == nil || d.ToolUseID != "toolu_refused" || d.RuleID != "keep-migrations" ||
		d.Regime != "spec" || d.SourceDigest != "sha256:1" || d.RecordedAtMS != 1000 {
		t.Errorf("read back %+v", d)
	}
	if got := run.HookDeniedIDs(); !reflect.DeepEqual(got, map[string]bool{"toolu_refused": true}) {
		t.Errorf("HookDeniedIDs = %v, want toolu_refused alone", got)
	}
	if got := run.Unexecuted(); !reflect.DeepEqual(got, []string{"toolu_lost"}) {
		t.Errorf("Unexecuted = %v, want toolu_lost alone", got)
	}
	var seen []PretoolDenied
	v := RunVisitor{PretoolDenied: func(d *PretoolDenied) { seen = append(seen, *d) }}
	if _, err := st.FoldRunConsistent("s1", time.Second, v); err != nil || !reflect.DeepEqual(seen, run.PretoolDenied) {
		t.Errorf("the visitor saw %+v (%v), want %+v", seen, err, run.PretoolDenied)
	}
	if got := (&Run{}).HookDeniedIDs(); got != nil {
		t.Errorf("a run with no refusal has the set %v, want nil", got)
	}
}

// TestREC1_WriterStampsTheCallKindsAtEleven: the call records are written at
// CallSchemaVersion, which is KindVersion's entry for each of them, and the
// session records stay at 3, so an older reader keeps every session (1.2.2).
func TestREC1_WriterStampsTheCallKindsAtEleven(t *testing.T) {
	if SchemaVersion != CallSchemaVersion {
		t.Errorf("SchemaVersion = %d, want CallSchemaVersion %d", SchemaVersion, CallSchemaVersion)
	}
	for _, kind := range []string{TypeDeclaration, TypeExecution, TypeTerminal} {
		if v, _ := KindVersion(kind); v != SchemaVersion {
			t.Errorf("KindVersion(%s) = %d, but the writer stamps %d", kind, v, SchemaVersion)
		}
	}
	if FlushFailedSchemaVersion != 5 {
		t.Errorf("FlushFailedSchemaVersion = %d; REC-34's flush_failed marker is written at 5", FlushFailedSchemaVersion)
	}
	if CallSchemaVersion != 14 || EventSchemaVersion != 5 || SessionSchemaVersion != 3 {
		t.Errorf("version constants moved: call %d event %d session %d", CallSchemaVersion, EventSchemaVersion, SessionSchemaVersion)
	}
}

// TestREC1b_OlderCallRecordsStillRead: a call record written at any version
// below CallSchemaVersion -- among them the v5 records the 1.2.0 dev builds
// left on disk -- reads back and is neither skipped nor ignored. A bump moves
// what this binary writes, never what it reads.
func TestREC1b_OlderCallRecordsStillRead(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for v := 1; v < CallSchemaVersion; v++ {
		d := testDecl("sess-old", "toolu_"+strconv.Itoa(v))
		d.SchemaVersion = v
		if err := st.AppendDeclaration(d); err != nil {
			t.Fatal(err)
		}
	}
	x := Execution{Type: TypeExecution, SchemaVersion: 5, ToolUseID: "toolu_5", SessionID: "sess-old"}
	if err := st.AppendExecution(x); err != nil {
		t.Fatal(err)
	}
	run, err := st.ReadRun("sess-old")
	if err != nil {
		t.Fatal(err)
	}
	if run.Skipped != 0 || run.Ignored != 0 || len(run.Declarations) != CallSchemaVersion-1 || len(run.Executions) != 1 {
		t.Fatalf("skipped %d, ignored %d, declarations %d, executions %d; want 0, 0, %d and 1",
			run.Skipped, run.Ignored, len(run.Declarations), len(run.Executions), CallSchemaVersion-1)
	}
	for i, d := range run.Declarations {
		if d.SchemaVersion != i+1 {
			t.Errorf("declaration %d read at schema_version %d, want %d", i, d.SchemaVersion, i+1)
		}
	}
	if v := run.Executions[0].SchemaVersion; v != 5 {
		t.Errorf("execution read at schema_version %d, want 5", v)
	}
}
