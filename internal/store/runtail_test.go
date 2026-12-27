package store

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// anyBytes names every call.
func anyBytes([]byte) bool { return true }

// calls is the tool use ids of the declarations and of the executions
// ReadRunCalls reads of the run s, no line of them unread.
func calls(t *testing.T, st *Store, tail int, named func([]byte) bool) (declared, ended string) {
	t.Helper()
	run := &Run{Dir: "s"}
	if err := st.ReadRunCalls(run, int64(tail), named); err != nil || run.Skipped != 0 {
		t.Fatalf("tail %d: %v, %d lines unread", tail, err, run.Skipped)
	}
	var d, x []string
	for _, r := range run.Declarations {
		d = append(d, r.ToolUseID)
	}
	for _, r := range run.Executions {
		x = append(x, r.ToolUseID)
	}
	return strings.Join(d, " "), strings.Join(x, " ")
}

// TestLAN2e_ReadRunCallsReadsTheEndOfEachFile: the records within the last
// tail bytes are read and no earlier one, the line the cut split is passed
// over without counting as unread, a file within the tail is read whole, and
// a run with no files is empty.
func TestLAN2e_ReadRunCallsReadsTheEndOfEachFile(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "second", "third"} {
		if err := st.AppendDeclaration(Declaration{Type: TypeDeclaration, SchemaVersion: CallSchemaVersion,
			SessionID: "s", ToolUseID: id, ToolName: "Edit"}); err != nil {
			t.Fatal(err)
		}
	}
	whole, err := os.ReadFile(filepath.Join(st.RunDir("s"), FileRecords))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(whole), "\n")
	for _, c := range []struct {
		tail int
		want string
	}{
		{len(whole), "first second third"},
		{len(whole) - 1, "second third"},
		{len(lines[2]) + 1, "third"},
		{len(lines[2]) - 1, ""},
		{8, ""},
	} {
		if got, _ := calls(t, st, c.tail, anyBytes); got != c.want {
			t.Errorf("tail %d read %q, want %q", c.tail, got, c.want)
		}
	}
	run := &Run{Dir: "none"}
	if err := st.ReadRunCalls(run, 64, anyBytes); err != nil || len(run.Declarations) != 0 {
		t.Errorf("a run with no files: %v, %d records", err, len(run.Declarations))
	}
}

// TestLAN2m_ReadRunCallsParsesWhatIsNamed: of the two files only the
// declarations whose lines are named are read; every execution of either file
// is, once there is one, in whichever file it lies; a line in no writer's form
// is read unasked; and where neither file is named, nothing is.
func TestLAN2m_ReadRunCallsParsesWhatIsNamed(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	records, spill := filepath.Join(st.RunDir("s"), FileRecords), filepath.Join(st.RunDir("s"), FileSpill)
	declare := func(id, tool string) {
		if err := st.AppendDeclaration(Declaration{Type: TypeDeclaration, SchemaVersion: CallSchemaVersion,
			SessionID: "s", ToolUseID: id, ToolName: tool}); err != nil {
			t.Fatal(err)
		}
	}
	end := func(id string) {
		if err := st.AppendExecution(Execution{Type: TypeExecution, SchemaVersion: CallSchemaVersion,
			SessionID: "s", ToolUseID: id, ToolName: "Edit", Outcome: ExecOK}); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) []byte {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	named := func(mark string) func([]byte) bool {
		return func(b []byte) bool { return strings.Contains(string(b), mark) }
	}

	// The spill file holds a declaration, an execution, and one in no
	// writer's form; the records file the declaration's end and two more.
	declare("spilled", "Spilled")
	end("apart")
	spill0 := read(records)
	if err := os.Remove(records); err != nil {
		t.Fatal(err)
	}
	declare("one", "Wanted")
	declare("two", "Other")
	end("one")
	end("spilled")
	spaced := `{ "type": "execution", "schema_version": 2, "tool_use_id": "spaced" }` + "\n"
	if err := os.WriteFile(spill, append(spill0, spaced...), 0o600); err != nil {
		t.Fatal(err)
	}
	ends := []string{"apart", "one", "spaced", "spilled"}
	for mark, want := range map[string]string{`"Wanted"`: "one", `"Spilled"`: "spilled"} {
		d, x := calls(t, st, 1<<20, named(mark))
		got := strings.Fields(x)
		slices.Sort(got)
		if d != want || !slices.Equal(got, ends) {
			t.Errorf("%s: declared %q, ended %q", mark, d, got)
		}
	}
	// Named by an execution alone: no declaration, so no end of the writer's
	// form is parsed either.
	if d, x := calls(t, st, 1<<20, named(`"apart"`)); d != "" || x != "spaced" {
		t.Errorf("an execution named: declared %q, ended %q", d, x)
	}
	if d, x := calls(t, st, 1<<20, func([]byte) bool { return false }); d != "" || x != "" {
		t.Errorf("nothing named: declared %q, ended %q", d, x)
	}
	// Asked of the whole read first: lines are not asked where it says no.
	asked := 0
	calls(t, st, 1<<20, func([]byte) bool { asked++; return false })
	if asked != 2 {
		t.Errorf("asked %d times of two files naming nothing", asked)
	}
}

// TestLAN2h_ReadRunEndReadsTheEndOfCoverage: the coverage records within the
// last tail bytes are read and no earlier one, and a run with no coverage file
// is empty.
func TestLAN2h_ReadRunEndReadsTheEndOfCoverage(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"/first", "/second", "/third"} {
		if err := st.AppendCoverage(Coverage{Type: TypeCoverage, SchemaVersion: SessionSchemaVersion,
			SessionID: "s", Phase: PhaseStart, State: StateVerified, CWD: dir}); err != nil {
			t.Fatal(err)
		}
	}
	whole, err := os.ReadFile(filepath.Join(st.RunDir("s"), FileCoverage))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(whole), "\n")
	run, err := st.ReadRunEnd("s", int64(len(lines[2])+len(lines[1])/2))
	if err != nil || run.Skipped != 0 || len(run.Coverage) != 1 || run.Coverage[0].CWD != "/third" {
		t.Fatalf("the last line and half the one before: %v, read %+v", err, run)
	}
	if run, err := st.ReadRunEnd("none", 64); err != nil || len(run.Coverage) != 0 {
		t.Errorf("a run with no coverage: %v, read %+v", err, run)
	}
}
