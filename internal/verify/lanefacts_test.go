package verify

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/altrace-ai/rashomon/internal/shape"
	"github.com/altrace-ai/rashomon/internal/store"
)

// TestLAN1n_Writes: a call's writes are the classifier's, and a path that is
// missing for the record scope or a cap says so.
func TestLAN1n_Writes(t *testing.T) {
	path, why := "a.txt", "no_consent"
	yes, no := true, false
	v5 := func(x store.DeclarationV5) store.DeclarationV5 { return x }
	for _, c := range []struct {
		name string
		d    store.Declaration
		want CallWrites
	}{
		{"an edit", store.Declaration{ToolName: "Edit", Shape: shape.Shape{VerbClass: shape.VerbWrite},
			DeclarationV5: v5(store.DeclarationV5{FilePath: &path})}, CallWrites{Paths: []string{path}}},
		{"an edit at v4", store.Declaration{ToolName: "Edit", Shape: shape.Shape{VerbClass: shape.VerbWrite},
			DeclarationV5: v5(store.DeclarationV5{FilePathWithheld: &why})}, CallWrites{Unnamed: true, Withheld: why}},
		{"a read at v4", store.Declaration{ToolName: "Read", Shape: shape.Shape{VerbClass: shape.VerbRead},
			DeclarationV5: v5(store.DeclarationV5{FilePathWithheld: &why})}, CallWrites{}},
		{"an mcp call", store.Declaration{ToolName: "mcp__x__y", Shape: shape.Shape{VerbClass: shape.VerbMCP}},
			CallWrites{Unnamed: true}},
		{"a shell line with every target", store.Declaration{ToolName: "Bash",
			DeclarationV5: v5(store.DeclarationV5{WrittenPaths: []string{path}, WrittenPathsComplete: &yes})},
			CallWrites{Paths: []string{path}}},
		{"a shell line with one of them", store.Declaration{ToolName: "Bash",
			DeclarationV5: v5(store.DeclarationV5{WrittenPaths: []string{path}, WrittenPathsComplete: &no})},
			CallWrites{Paths: []string{path}, Unnamed: true}},
		{"a shell line at v4 that named one", store.Declaration{ToolName: "Bash",
			DeclarationV5: v5(store.DeclarationV5{WrittenPathsWithheld: &why, WrittenPathsComplete: &no})},
			CallWrites{Unnamed: true, Withheld: why}},
		{"a shell line that only looks", store.Declaration{ToolName: "Bash", Shape: shape.Shape{VerbClass: shape.VerbRead},
			DeclarationV5: v5(store.DeclarationV5{WrittenPathsComplete: &yes})}, CallWrites{}},
	} {
		if got := Writes(&c.d); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// TestLAN1o_OpenFailing: a check is failing while its last run that says
// anything failed; a pass clears it, and a run whose status was hidden or
// that went to the background does not.
func TestLAN1o_OpenFailing(t *testing.T) {
	type call struct {
		digest           string
		launch, bg       bool
		exit             int
		masked, runnerID string
	}
	fail := func(d string) call { return call{digest: d, launch: true, exit: 1} }
	pass := func(d string) call { return call{digest: d, launch: true} }
	for _, c := range []struct {
		name  string
		calls []call
		want  int
	}{
		{"nothing", nil, 0},
		{"a script fails", []call{fail("a")}, 1},
		{"fails twice, one check", []call{fail("a"), fail("a")}, 1},
		{"two checks", []call{fail("a"), fail("b")}, 2},
		{"then passes", []call{fail("a"), pass("a")}, 0},
		{"passes then fails", []call{pass("a"), fail("a")}, 1},
		{"no check", []call{{digest: "a", exit: 1}}, 0},
		{"not found", []call{{digest: "a", launch: true, exit: 127}}, 0},
		{"a runner", []call{{digest: "a", exit: 1, runnerID: "r"}}, 1},
		{"a hidden status", []call{{digest: "a", exit: 1, runnerID: "r"}, {digest: "b", runnerID: "r", masked: shape.MaskedTest}}, 1},
		{"backgrounded", []call{fail("a"), {digest: "a", launch: true, bg: true}}, 1},
	} {
		run := &store.Run{}
		for i, k := range c.calls {
			id, seq := fmt.Sprint(i), int64(2*i+2)
			d := store.Declaration{Seq: seq - 1, ToolUseID: id, ToolName: "Bash", Launch: k.launch,
				Shape: shape.Shape{Digest: k.digest}}
			x := store.Execution{Seq: &seq, ToolUseID: id, Outcome: store.ExecOK, Backgrounded: k.bg}
			if k.exit != 0 {
				x.Outcome, x.ExitCode = store.ExecFailed, &k.exit
			}
			if k.masked != "" {
				x.StatusMasked = &k.masked
			}
			if k.runnerID != "" {
				x.RunnerDigest = &k.runnerID
			}
			run.Declarations, run.Executions = append(run.Declarations, d), append(run.Executions, x)
		}
		if got := OpenFailing(run); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}
