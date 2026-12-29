package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// TestGraphIndex_AnIndexOverItsCapKeepsTheConfiguration: when the index is
// refused over graph.MaxGraphFileBytes, the configuration beside it stays,
// whether this run wrote it or a person did, and the person is told to edit
// its units. A save that fails for another reason still takes back the one
// this run wrote. Break: take it back for every failed save, and the next run
// infers the same units and is refused the same way.
func TestGraphIndex_AnIndexOverItsCapKeepsTheConfiguration(t *testing.T) {
	// The real refusal: two nodes whose attributes are over the cap together.
	dir := t.TempDir()
	s := graph.NewStore()
	half := strings.Repeat("x", graph.MaxGraphFileBytes/2+1)
	for _, id := range []graph.ID{"file:a.x", "file:b.x"} {
		s.AssertNode(graph.Node{ID: id, Kind: "file", Rev: graph.RevCommit("c1"), Attrs: map[string]string{"text": half}})
	}
	over := graph.SaveFile(dir, s, graph.Header{Repo: "r", Rev: graph.HeaderRev{Commit: "c1"}})
	if !errors.Is(over, regfile.ErrOverCap) {
		t.Fatalf("SaveFile over its cap = %v; want one matching regfile.ErrOverCap", over)
	}
	other := errors.New("the save was refused")
	for _, c := range []struct {
		name       string
		wrote      bool
		cause      error
		kept, hint bool
	}{
		{"over the cap, this run's", true, over, true, true},
		{"over the cap, a person's", false, over, true, true},
		{"another failure, this run's", true, other, false, false},
		{"another failure, a person's", false, other, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			var out strings.Builder
			var inf *index.Inferred
			if c.wrote {
				inf = &index.Inferred{Bytes: []byte(setupConfig)}
				if _, wrote, err := graphWriteConfig(dir, inf, &out); err != nil || !wrote {
					t.Fatalf("graphWriteConfig = %v, %v", wrote, err)
				}
			} else {
				putFiles(t, dir, map[string]string{index.ConfigFile: setupConfig})
			}
			err := graphSaveFailure(dir, c.wrote, inf, &out, c.cause)
			if !errors.Is(err, c.cause) {
				t.Fatalf("graphSaveFailure = %v; want the save's own error", err)
			}
			b, rerr := os.ReadFile(setupPath(dir))
			if c.kept && (rerr != nil || string(b) != setupConfig) {
				t.Errorf("the configuration is %q, %v; want it as it was", b, rerr)
			}
			if !c.kept && !errors.Is(rerr, os.ErrNotExist) {
				t.Errorf("the configuration is %q, %v; want it removed", b, rerr)
			}
			if got := strings.Contains(out.String(), "hint: "+index.ConfigFile+" was kept intact; edit its units to exclude"); got != c.hint {
				t.Errorf("the hint is printed: %v, want %v:\n%s", got, c.hint, out.String())
			}
			if got := strings.Contains(err.Error(), "to exclude vendored or generated directories"); got != c.hint {
				t.Errorf("the error says what to do: %v, want %v: %v", got, c.hint, err)
			}
		})
	}
}

// tableRows is how many rows out prints of the table whose head begins with
// head, and the count it gives of the ones left out ("" for none).
func tableRows(t *testing.T, out, head string) (rows int, more string) {
	t.Helper()
	_, rest, ok := strings.Cut(out, "\n"+head)
	if !ok {
		t.Fatalf("no table %q in\n%s", head, out)
	}
	rest, _, _ = strings.Cut(rest, "\n\n")
	for _, l := range strings.Split(rest, "\n")[1:] {
		if strings.HasPrefix(l, "  ... ") {
			more = strings.TrimSpace(l)
		} else {
			rows++
		}
	}
	return rows, more
}

// TestGraphBrief_IsCompactUntilAskedToExplain: graph brief prints one line on
// the read and the brief; --explain adds the scored tables, 50 rows of each or
// --top's, and all of them for 0. Break: print the tables by default, tens of
// thousands of rows in a large repository.
func TestGraphBrief_IsCompactUntilAskedToExplain(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{}
	for i := range 70 {
		files[fmt.Sprintf("web/src/purge%02d.ts", i)] = fmt.Sprintf("export function purgeSessions%02d(n: number): number { return n }\n", i)
	}
	putFiles(t, dir, files)
	webProject(t, dir, true)
	brief := func(args ...string) string {
		t.Helper()
		out, errs, code := said(t, append([]string{"graph", "brief", dir}, args...)...)
		if code != exitOK {
			t.Fatalf("%q: exit %d: %s", args, code, errs)
		}
		return out
	}
	const ask = "fix purgeSessions in web/src/store.ts"

	out := brief("--prompt", ask)
	has(t, out, "  kept: ", "  load: ", "  pipeline: ", "\nbrief:\n")
	if !strings.HasPrefix(out, "rev: ") {
		t.Errorf("the first line is not the read's:\n%s", out)
	}
	for _, table := range []string{"scope (", "rank (", "select (", "render (", "prompt: ", "units ("} {
		if strings.Contains(out, table) {
			t.Errorf("printed %q unasked:\n%s", table, out)
		}
	}
	_, text, _ := strings.Cut(out, "\nbrief:\n")
	if !strings.Contains(text, "web/src/store.ts") {
		t.Errorf("the brief does not name the file asked about:\n%s", text)
	}
	if joined := brief("--prompt=" + ask); !strings.HasSuffix(joined, "\nbrief:\n"+text) {
		t.Errorf("--prompt=TEXT is another brief:\n%s\nwant\n%s", joined, text)
	}

	all := brief("--prompt", ask, "--explain", "--top", "0")
	scored, more := tableRows(t, all, "scope (")
	if scored <= briefTop || more != "" {
		t.Fatalf("--top 0: %d scope rows, %q left out; the test needs more than %d and all of them", scored, more, briefTop)
	}
	reached, more := tableRows(t, all, "rank (")
	if more != "" {
		t.Errorf("--top 0 leaves out rank rows: %q", more)
	}
	for _, c := range []struct {
		args []string
		top  int
	}{
		{[]string{"--explain"}, briefTop},
		{[]string{"--explain", "--top", "5"}, 5},
		{[]string{"--top=5", "--explain"}, 5},
	} {
		out := brief(append([]string{"--prompt", ask}, c.args...)...)
		for head, total := range map[string]int{"scope (": scored, "rank (": reached} {
			want := ""
			if total > c.top {
				want = fmt.Sprintf("... %d more", total-c.top)
			}
			if rows, more := tableRows(t, out, head); rows != min(total, c.top) || more != want {
				t.Errorf("%q: %s has %d rows and %q; want %d and %q", c.args, head, rows, more, min(total, c.top), want)
			}
		}
		if !strings.HasSuffix(out, "\nbrief:\n"+text) {
			t.Errorf("%q: another brief than without it:\n%s", c.args, out)
		}
	}
}

// TestGraphBrief_RefusesWhatItCannotRead: each wrong use is its own line, and
// a word beside the flags is the DIR, never the prompt.
func TestGraphBrief_RefusesWhatItCannotRead(t *testing.T) {
	for _, c := range []struct {
		args []string
		say  string
	}{
		{nil, "graph brief needs --prompt"},
		{[]string{"fix it"}, "graph brief needs --prompt"},
		{[]string{"--prompt", ""}, "graph brief needs --prompt"},
		{[]string{"--prompt"}, "--prompt needs a value"},
		{[]string{"--prompt", "x", "--top", "5"}, "--top requires --explain"},
		{[]string{"--prompt", "x", "--explain", "--top"}, "--top needs a non-negative integer"},
		{[]string{"--prompt", "x", "--explain", "--top", "-1"}, "--top needs a non-negative integer"},
		{[]string{"--prompt", "x", "--explain", "--top=many"}, "--top needs a non-negative integer"},
		{[]string{"--prompt", "x", "--explain=yes"}, `unknown argument "--explain=yes"`},
		{[]string{"--prompt", "x", "--all"}, `unknown argument "--all"`},
	} {
		if _, _, _, _, _, err := parseBriefArgs(c.args); err == nil || !strings.Contains(err.Error(), c.say) {
			t.Errorf("%q: %v; want %q", c.args, err, c.say)
		}
	}
	prompt, dirs, opt, explain, top, err := parseBriefArgs([]string{"src", "--tf", "--prompt", "--top is a flag"})
	if err != nil || prompt != "--top is a flag" || len(dirs) != 1 || dirs[0] != "src" || opt.IDF || explain || top != briefTop {
		t.Errorf("parsed %q %q %+v %v %d, %v", prompt, dirs, opt, explain, top, err)
	}
}

// TestMCPImpact_TakesANodeID: rashomon_impact takes each kind of node id that
// graph impact and the brief print. One of a file, a package or a symbol is
// answered as its path or name is, and an id the index does not hold is an
// error that says so.
func TestMCPImpact_TakesANodeID(t *testing.T) {
	noStore(t)
	p := newPlanFx(t)
	foo, hook := graph.SymID("go", "internal/graph", "func", "FooBar"), graph.SymID("go", "internal/hookio", "func", "HookIt")
	const unit, table, route = graph.ID("unit:go:internal/graph"), graph.ID("tbl:sessions"), graph.ID("contract:route:POST /v1/charge")
	p.s.AssertNode(graph.Node{ID: unit, Kind: "unit", Attrs: map[string]string{"path": "internal/graph"}, Rev: p.rev})
	p.s.AssertNode(graph.Node{ID: table, Kind: "table", Rev: p.rev})
	p.s.AssertNode(graph.Node{ID: route, Kind: "contract", Rev: p.rev})
	for _, e := range []graph.Edge{
		{Src: hook, Pred: graph.Calls, Dst: foo}, {Src: "file:internal/hookio/h.go", Pred: graph.Imports, Dst: unit},
		{Src: hook, Pred: graph.Reads, Dst: table}, {Src: hook, Pred: graph.Consumes, Dst: route},
	} {
		e.Rev = p.rev
		p.s.AssertEdge(e)
	}
	if err := graph.SaveFile(p.root, p.s, graph.Header{Repo: p.rid, Rev: graph.HeaderRev{Commit: "c1"}}); err != nil {
		t.Fatal(err)
	}
	ask := func(target string) string {
		t.Helper()
		text, isErr := mcpText(t, p.root, "rashomon_impact", map[string]any{"target": target})
		if isErr {
			t.Fatalf("%s: %s", target, text)
		}
		return text
	}
	for id, name := range map[string]string{string(foo): "FooBar", "file:internal/graph/g.go": "internal/graph/g.go", string(unit): "internal/graph"} {
		got := ask(id)
		if want := ask(name); got != want {
			t.Errorf("%s:\n%s\nwant what %s answers:\n%s", id, got, name, want)
		}
		has(t, got, "internal/hookio/h.go", "index at commit c1")
	}
	for id, head := range map[graph.ID]string{table: "table sessions", route: "route:POST /v1/charge"} {
		got := ask(string(id))
		has(t, got, head, "used directly by: ", "HookIt", "index at commit c1")
		if strings.Contains(got, "from the index at commit") {
			t.Errorf("%s: the index is named twice:\n%s", id, got)
		}
	}
	for _, id := range []string{"sym:go:internal/graph:func:Gone", "file:gone.go", "unit:go:gone", "tbl:gone", "contract:route:GET /gone"} {
		if text, isErr := mcpText(t, p.root, "rashomon_impact", map[string]any{"target": id}); !isErr || !strings.Contains(text, "is no file, package or symbol in the index") {
			t.Errorf("%s: isError %v: %s", id, isErr, text)
		}
	}
}

// TestHeadCommit_ACorruptHEADIsAnErrorAndNeverC1: C1 is for a folder that is
// no repository, a repository with no HEAD, and a branch with no commit yet.
// Any other HEAD that names no commit is an error, and graph index stops on it
// and writes nothing. Break: answer C1, and an index of real commits is keyed
// at the commit of none.
func TestHeadCommit_ACorruptHEADIsAnErrorAndNeverC1(t *testing.T) {
	const hash = "0123456789abcdef0123456789abcdef01234567"
	const packed = "# pack-refs with: peeled fully-peeled sorted\n" + hash + " refs/heads/main\n"
	for name, c := range map[string]struct {
		files map[string]string
		want  string // "" is an error
	}{
		"no repository":            {map[string]string{"a.txt": ""}, noCommit},
		"no HEAD":                  {map[string]string{".git/config": ""}, noCommit},
		"an unborn branch":         {map[string]string{".git/HEAD": "ref: refs/heads/main\n"}, noCommit},
		"an unborn nested branch":  {map[string]string{".git/HEAD": "ref: refs/heads/feat/one\n"}, noCommit},
		"a loose ref":              {map[string]string{".git/HEAD": "ref: refs/heads/main\n", ".git/refs/heads/main": hash + "\n"}, hash[:12]},
		"a packed ref":             {map[string]string{".git/HEAD": "ref: refs/heads/main\n", ".git/packed-refs": packed}, hash[:12]},
		"a detached HEAD":          {map[string]string{".git/HEAD": hash + "\n"}, hash[:12]},
		"a SHA-256 HEAD":           {map[string]string{".git/HEAD": strings.Repeat("ab12", 16) + "\n"}, "ab12ab12ab12"},
		"an empty HEAD":            {map[string]string{".git/HEAD": ""}, ""},
		"a blank HEAD":             {map[string]string{".git/HEAD": " \n"}, ""},
		"a word":                   {map[string]string{".git/HEAD": "corrupt\n"}, ""},
		"a hash cut short":         {map[string]string{".git/HEAD": hash[:11] + "\n"}, ""},
		"a hash too long":          {map[string]string{".git/HEAD": strings.Repeat("a", 65) + "\n"}, ""},
		"an empty loose ref":       {map[string]string{".git/HEAD": "ref: refs/heads/main\n", ".git/refs/heads/main": ""}, ""},
		"a loose ref of no hash":   {map[string]string{".git/HEAD": "ref: refs/heads/main\n", ".git/refs/heads/main": "corrupt\n"}, ""},
		"a packed ref of no hash":  {map[string]string{".git/HEAD": "ref: refs/heads/main\n", ".git/packed-refs": "corrupt refs/heads/main\n"}, ""},
		"a missing ref, no branch": {map[string]string{".git/HEAD": "ref: refs/tags/v1\n"}, ""},
		"a ref of no name":         {map[string]string{".git/HEAD": "ref: \n"}, ""},
	} {
		dir := t.TempDir()
		putFiles(t, dir, c.files)
		got, err := headCommit(dir)
		if c.want != "" && (got != c.want || err != nil) {
			t.Errorf("%s: headCommit = %q, %v; want %q, nil", name, got, err, c.want)
		}
		if c.want == "" && (got != "" || err == nil || !strings.HasPrefix(err.Error(), "corrupt .git/HEAD: ")) {
			t.Errorf("%s: headCommit = %q, %v; want no commit and the error of a corrupt HEAD", name, got, err)
		}
	}

	dir := t.TempDir()
	webProject(t, dir, false)
	putFiles(t, dir, map[string]string{".git/HEAD": "corrupt\n"})
	out, errs, code := said(t, "graph", "index", dir)
	if code == exitOK || !strings.Contains(errs, "corrupt .git/HEAD: ") {
		t.Errorf("graph index: exit %d, printed %q, %q; want the corrupt HEAD said", code, out, errs)
	}
	for _, name := range []string{graph.GraphFile, index.ConfigFile} {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(name))); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was written: %v", name, err)
		}
	}
}
