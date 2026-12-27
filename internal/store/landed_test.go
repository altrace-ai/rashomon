package store

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// landedOf is n landed writes, each of a path of width bytes, the first a
// delete.
func landedOf(n, width int) []LandedWrite {
	ws := make([]LandedWrite, n)
	for i := range ws {
		name := strconv.Itoa(i)
		ws[i] = LandedWrite{Path: name + strings.Repeat("p", width-len(name)), Op: MutModify, Source: MutSourceLexical}
	}
	ws[0].Op = MutDelete
	return ws
}

// TestLanded_SetCountsTheDeletes: SetLanded keeps the list, whether it is
// whole and its deletes; SetLandedWithDeleted adds the deletes no entry
// names, and says so of a call with no entry too.
func TestLanded_SetCountsTheDeletes(t *testing.T) {
	var x Execution
	SetLanded(&x, landedOf(3, 4), true)
	if len(x.Landed) != 3 || x.LandedComplete == nil || !*x.LandedComplete || x.LandedDeleted == nil || *x.LandedDeleted != 1 {
		t.Errorf("SetLanded: %d entries, complete %v, deleted %v", len(x.Landed), x.LandedComplete, x.LandedDeleted)
	}
	SetLandedWithDeleted(&x, landedOf(3, 4), 2, false)
	if *x.LandedComplete || *x.LandedDeleted != 3 {
		t.Errorf("SetLandedWithDeleted: complete %v, deleted %d; want false and 3", *x.LandedComplete, *x.LandedDeleted)
	}
	SetLandedWithDeleted(&x, nil, 2, true)
	if x.Landed != nil || !*x.LandedComplete || *x.LandedDeleted != 2 {
		t.Errorf("no entry: %v, complete %v, deleted %d; want null, true and 2", x.Landed, *x.LandedComplete, *x.LandedDeleted)
	}
}

// TestLanded_GateNullsBelowV5: the three keys are null below record scope v5
// and kept at it, and no withheld key stands for them (Ruling 5).
func TestLanded_GateNullsBelowV5(t *testing.T) {
	for _, scope := range []string{RecordScopeV4, "", RecordScopeV5} {
		var x Execution
		SetLanded(&x, landedOf(1, 4), true)
		GateExecution(&x, scope)
		m := wire(t, x)
		for _, k := range []string{"landed", "landed_complete", "landed_deleted"} {
			v, present := m[k]
			if !present || (v != nil) != (scope == RecordScopeV5) {
				t.Errorf("at %q: %s = %v (present %v)", scope, k, v, present)
			}
			if _, has := m[k+"_withheld"]; has {
				t.Errorf("at %q: %s_withheld exists", scope, k)
			}
		}
	}
}

// TestLanded_CapCutsAndSaysSo: a list at both caps is kept whole; one entry
// or one byte more is cut, reads incomplete and keeps the call's delete
// count; and the caller's own bool is not written.
func TestLanded_CapCutsAndSaysSo(t *testing.T) {
	const each = MaxLandedPathBytes / MaxLandedWrites
	long := landedOf(MaxLandedWrites, each)
	long[MaxLandedWrites-1].Path += "p"
	for _, c := range []struct {
		name string
		ws   []LandedWrite
		want int
	}{
		{"at both caps", landedOf(MaxLandedWrites, each), MaxLandedWrites},
		{"one entry over", landedOf(MaxLandedWrites+1, 4), MaxLandedWrites},
		{"one byte over", long, MaxLandedWrites - 1},
	} {
		var x Execution
		SetLanded(&x, c.ws, true)
		before := x.LandedComplete
		cut := c.want != len(c.ws)
		if CapExecution(&x) != cut {
			t.Errorf("%s: CapExecution reported %v, want %v", c.name, !cut, cut)
		}
		if len(x.Landed) != c.want || *x.LandedComplete == cut || *x.LandedDeleted != 1 {
			t.Errorf("%s: %d entries, complete %v, deleted %d; want %d, %v and 1",
				c.name, len(x.Landed), *x.LandedComplete, *x.LandedDeleted, c.want, !cut)
		}
		if !*before {
			t.Errorf("%s: the caller's bool was written", c.name)
		}
	}
}

// TestLanded_DegradedDropsTheList: a record still over the line limit loses
// the list whole, incomplete, with the delete count kept; one with no list
// has nothing to drop.
func TestLanded_DegradedDropsTheList(t *testing.T) {
	var x Execution
	if _, withheld := x.degraded(); withheld {
		t.Error("an execution with no list says something was withheld")
	}
	SetLanded(&x, landedOf(2, 4), true)
	got, withheld := x.degraded()
	d := got.(Execution)
	if !withheld || d.Landed != nil || *d.LandedComplete || *d.LandedDeleted != 1 {
		t.Errorf("withheld %v, landed %v, complete %v, deleted %d", withheld, d.Landed, *d.LandedComplete, *d.LandedDeleted)
	}
	if len(x.Landed) != 2 || !*x.LandedComplete {
		t.Error("degraded wrote the record it was asked of")
	}
}

// landedLine is the one execution of a run's file, decoded.
func landedLine(t *testing.T, st *Store, file string) Execution {
	t.Helper()
	var out []Execution
	if err := eachLine(filepath.Join(st.RunDir("s"), file), func(line []byte) {
		var x Execution
		if len(line) > 0 && json.Unmarshal(line, &x) == nil && x.Type == TypeExecution {
			out = append(out, x)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 {
		t.Fatalf("%s holds %d executions, want 1", file, len(out))
	}
	return out[0]
}

// TestLandExecutionWith_StampsTheSeqItLandsAt: stamp runs with the seq the
// record is written at, before it is marshalled, so the line on disk holds
// what stamp set; nil stamps nothing.
func TestLandExecutionWith_StampsTheSeqItLandsAt(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AppendDeclaration(testDecl("s", "toolu_1")); err != nil {
		t.Fatal(err)
	}
	x := Execution{Type: TypeExecution, SchemaVersion: SchemaVersion, ToolUseID: "toolu_1", SessionID: "s"}
	SetLanded(&x, landedOf(2, 4), true)
	var stamped []int64
	seq, err := st.LandExecutionWith(x, func(seq int64, rec *Execution) {
		stamped = append(stamped, seq)
		for i := range rec.Landed {
			rec.Landed[i].FactID = "at-" + strconv.FormatInt(seq, 10)
		}
	})
	if err != nil || seq != 2 || !slices.Equal(stamped, []int64{2}) {
		t.Fatalf("landed at %d stamped with %v, %v; want 2", seq, stamped, err)
	}
	got := landedLine(t, st, FileRecords)
	if got.Seq == nil || *got.Seq != 2 || len(got.Landed) != 2 || got.Landed[0].FactID != "at-2" || got.Landed[1].FactID != "at-2" {
		t.Errorf("on disk: seq %v, landed %+v", got.Seq, got.Landed)
	}
	if seq, err := st.LandExecutionWith(x, nil); err != nil || seq != 3 {
		t.Errorf("nil stamp: %d, %v; want 3", seq, err)
	}
}

// TestLandExecutionWith_ASpillIsStampedWithZero: an execution whose lock
// wait ran out is spilled, stamped with seq 0, and reports no seq.
func TestLandExecutionWith_ASpillIsStampedWithZero(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AppendDeclaration(testDecl("s", "toolu_1")); err != nil {
		t.Fatal(err)
	}
	unlock, _, err := lockFileWait(openForAppend(t, filepath.Join(st.RunDir("s"), FileRecords)), lockBudget)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	x := Execution{Type: TypeExecution, SchemaVersion: SchemaVersion, ToolUseID: "toolu_1", SessionID: "s"}
	SetLanded(&x, landedOf(1, 4), true)
	seq, err := st.LandExecutionWith(x, func(seq int64, rec *Execution) {
		rec.Landed[0].FactID = "at-" + strconv.FormatInt(seq, 10)
	})
	if err != nil || seq != 0 {
		t.Fatalf("a held lock: %d, %v; want a spill at 0", seq, err)
	}
	if got := landedLine(t, st, FileSpill); got.Seq != nil || got.Landed[0].FactID != "at-0" {
		t.Errorf("spilled: seq %v, fact id %q; want null and at-0", got.Seq, got.Landed[0].FactID)
	}
}
