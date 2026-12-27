package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLAN2e_ReadRunTailReadsTheEndOfEachFile: the records within the last
// tail bytes are read and no earlier one, the line the cut split is passed
// over without counting as unread, a file within the tail is read whole, and
// a run with no files is empty.
func TestLAN2e_ReadRunTailReadsTheEndOfEachFile(t *testing.T) {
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
	ids := func(tail int) (out []string) {
		run, err := st.ReadRunTail("s", int64(tail))
		if err != nil || run.Skipped != 0 {
			t.Fatalf("tail %d: %v, %d lines unread", tail, err, run.Skipped)
		}
		for _, d := range run.Declarations {
			out = append(out, d.ToolUseID)
		}
		return out
	}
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
		if got := strings.Join(ids(c.tail), " "); got != c.want {
			t.Errorf("tail %d read %q, want %q", c.tail, got, c.want)
		}
	}
	if run, err := st.ReadRunTail("none", 64); err != nil || len(run.Declarations) != 0 {
		t.Errorf("a run with no files: %v, %d records", err, len(run.Declarations))
	}
}

// TestLAN2h_ReadRunStartReadsTheStartOfCoverage: the coverage records within
// the first head bytes are read and no later one, and a run with no coverage
// file is empty.
func TestLAN2h_ReadRunStartReadsTheStartOfCoverage(t *testing.T) {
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
	run, err := st.ReadRunStart("s", int64(len(lines[0])+len(lines[1])/2))
	if err != nil || len(run.Coverage) != 1 || run.Coverage[0].CWD != "/first" {
		t.Fatalf("the first line and half the next: %v, read %+v", err, run)
	}
	if run, err := st.ReadRunStart("none", 64); err != nil || len(run.Coverage) != 0 {
		t.Errorf("a run with no coverage: %v, read %+v", err, run)
	}
}
