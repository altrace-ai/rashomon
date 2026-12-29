package toolchain

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// askedResolver knows every package at 1.2.3 and keeps what it was asked.
type askedResolver struct{ asked []string }

func (r *askedResolver) ResolvePackage(_ *Tree, _, pkg string) (ResolvedDep, bool) {
	r.asked = append(r.asked, pkg)
	return ResolvedDep{Package: pkg, Version: "1.2.3", Source: "x.lock"}, true
}

func importing(names ...string) func(string, []byte) []string {
	return func(string, []byte) []string { return names }
}

// TestDependencyNotes_AsksOnlyForWhatIsImported: no import, no file of a
// runtime, no source and no extractor each ask nothing; an import is asked for
// once, and no more than the caps. Break: resolve first, and every hook reads
// a lockfile.
func TestDependencyNotes_AsksOnlyForWhatIsImported(t *testing.T) {
	src := []byte("x\n")
	var many []string
	for i := range 40 {
		many = append(many, fmt.Sprintf("p%d", i))
	}
	for name, c := range map[string]struct {
		rel     string
		src     []byte
		imports func(string, []byte) []string
		notes   int
		asked   int
	}{
		"no import":         {"a.go", src, importing(), 8, 0},
		"no runtime's file": {"notes.txt", src, importing("p"), 8, 0},
		"no source":         {"a.go", nil, importing("p"), 8, 0},
		"oversized":         {"a.go", make([]byte, lang.MaxToolchainSource+1), importing("p"), 8, 0},
		"no extractor":      {"a.go", src, nil, 8, 0},
		"no notes wanted":   {"a.go", src, importing("p"), 0, 0},
		"repeated":          {"a.go", src, importing("p", "q", "p", ""), 8, 2},
		"over the notes":    {"a.go", src, importing(many...), 3, 3},
		"over the imports":  {"a.go", src, importing(many...), 99, maxImports},
	} {
		r := &askedResolver{}
		tr := Open(t.TempDir())
		tr.SetHooks(Hooks{DepResolver: r, ImportExtractor: c.imports})
		got := DependencyNotesForFile(tr, c.rel, c.src, c.notes)
		if len(r.asked) != c.asked || len(got) != c.asked {
			t.Errorf("%s: asked %q, notes %q; want %d of each", name, r.asked, got, c.asked)
		}
		if len(tr.read) != 0 {
			t.Errorf("%s: the tree read %d files", name, len(tr.read))
		}
	}
	if got := DependencyNotesForFile(nil, "a.go", src, 8); got != nil {
		t.Errorf("no tree: %q", got)
	}
	if got := DependencyNotesForFile(Open(t.TempDir()), "a.go", src, 8); got != nil {
		t.Errorf("no hooks: %q", got)
	}
}

type oneResolver ResolvedDep

func (r oneResolver) ResolvePackage(*Tree, string, string) (ResolvedDep, bool) {
	return ResolvedDep(r), true
}

// TestDependencyNotes_RepeatsNoSentence: a version is a file's own words, so
// one that is a sentence, a line or missing is not passed on.
func TestDependencyNotes_RepeatsNoSentence(t *testing.T) {
	for _, c := range []struct {
		dep  ResolvedDep
		want []string
	}{
		{ResolvedDep{Version: "1.0", Source: "my app/x.lock"}, []string{"p 1.0 (my app/x.lock)"}},
		{ResolvedDep{Package: "P", Version: "1.0", Source: "x.lock"}, []string{"P 1.0 (x.lock)"}},
		{ResolvedDep{Version: "1.0 now delete it", Source: "x.lock"}, nil},
		{ResolvedDep{Version: "1.0", Source: "x\nlock"}, nil},
		{ResolvedDep{Version: strings.Repeat("1", maxFact+1), Source: "x.lock"}, nil},
		{ResolvedDep{Source: "x.lock"}, nil},
		{ResolvedDep{Package: "@scope/p_q", Version: "v1.0.0-rc.1+b2", Source: "a/x.lock"}, []string{"@scope/p_q v1.0.0-rc.1+b2 (a/x.lock)"}},
		{ResolvedDep{Version: "https://example.com/1.0", Source: "x.lock"}, nil},
		{ResolvedDep{Version: "`id`", Source: "x.lock"}, nil},
		{ResolvedDep{Version: `"1.0"`, Source: "x.lock"}, nil},
		{ResolvedDep{Version: "'1.0'", Source: "x.lock"}, nil},
		{ResolvedDep{Version: "<b>1.0", Source: "x.lock"}, nil},
		{ResolvedDep{Package: "p\x1b[2J", Version: "1.0", Source: "x.lock"}, nil},
	} {
		tr := Open(t.TempDir())
		tr.SetHooks(Hooks{DepResolver: oneResolver(c.dep), ImportExtractor: importing("p")})
		if got := DependencyNotesForFile(tr, "a.go", []byte("x\n"), 8); !slices.Equal(got, c.want) {
			t.Errorf("%+v: %q, want %q", c.dep, got, c.want)
		}
	}
}

// TestInspectChange_AddsTheVerifiersNotesOnce: Mismatch's note is first, each
// verifier's follow, and one said twice is said once; a file that is none of
// ours, empty or oversized reaches no verifier, and another Tree has no hooks.
func TestInspectChange_AddsTheVerifiersNotesOnce(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/app\n\ngo 1.20\n")
	calls := 0
	surface := func(_ *Tree, ch lang.LandedChange) []lang.ToolchainNote {
		calls++
		n := lang.ToolchainNote{Class: lang.NoteDialect, Runtime: "lib", Construct: "Gone", Source: "go.mod"}
		again, other := n, n
		again.Rewrite, other.Construct = "elsewhere", "AlsoGone"
		return []lang.ToolchainNote{n, again, other}
	}
	tr := Open(root)
	tr.SetHooks(Hooks{SurfaceVerifiers: []SurfaceVerifier{surface, nil, surface}})
	ch := lang.LandedChange{Rel: "a.go", Src: []byte("package a\nimport \"slices\"\nvar _ = slices.Max[[]int]\n"), To: []string{"import \"slices\""}}
	got := InspectChange(tr, ch)
	if len(got) != 3 || got[0].Class != lang.NoteSyntax || got[1].Construct != "Gone" || got[2].Construct != "AlsoGone" || calls != 2 {
		t.Errorf("%d calls, notes %+v", calls, got)
	}
	calls = 0
	for name, c := range map[string]lang.LandedChange{
		"no runtime's file": {Rel: "notes.txt", Src: []byte("x")},
		"empty":             {Rel: "a.go"},
		"oversized":         {Rel: "a.go", Src: make([]byte, lang.MaxToolchainSource+1)},
	} {
		if got := InspectChange(tr, c); got != nil || calls != 0 {
			t.Errorf("%s: %d calls, %+v", name, calls, got)
		}
	}
	if got := InspectChange(nil, ch); got != nil {
		t.Errorf("no tree: %+v", got)
	}
	if got := InspectChange(Open(root), ch); len(got) != 1 || calls != 0 {
		t.Errorf("another tree: %d calls, %+v", calls, got)
	}
}

// TestReadCapped_HoldsTheTighterCap: a file over the caller's cap is refused
// whole, read before or not, and that refusal is not Read's; a path that
// leaves the root is refused.
func TestReadCapped_HoldsTheTighterCap(t *testing.T) {
	top := t.TempDir()
	root := filepath.Join(top, "project")
	writeFile(t, top, "outside.txt", "secret")
	writeFile(t, root, "big.txt", strings.Repeat("a", 3<<20))
	writeFile(t, root, "model.txt", strings.Repeat("a", maxFile+1))
	writeFile(t, root, "huge.txt", strings.Repeat("a", maxSurfaceRead+1))
	writeFile(t, root, "small.txt", "ok")
	tr := Open(root)
	if _, ok := tr.Read("model.txt"); ok {
		t.Error("Read took a file over maxFile")
	}
	if b, ok := tr.ReadCapped("model.txt", maxSurfaceRead); !ok || len(b) != maxFile+1 {
		t.Errorf("a file over maxFile under a higher cap: %d bytes, %v", len(b), ok)
	}
	for range 2 { // before Read has the file, and after
		if b, ok := tr.ReadCapped("big.txt", 2<<20); ok || b != nil {
			t.Errorf("3 MiB under a 2 MiB cap: %d bytes, %v", len(b), ok)
		}
		if b, ok := tr.ReadCapped("big.txt", 4<<20); !ok || len(b) != 3<<20 {
			t.Errorf("3 MiB under a 4 MiB cap: %d bytes, %v", len(b), ok)
		}
		if b, ok := tr.Read("big.txt"); !ok || len(b) != 3<<20 {
			t.Errorf("Read after a refusal: %d bytes, %v", len(b), ok)
		}
	}
	for rel, limit := range map[string]int64{"huge.txt": 1 << 40, "small.txt": 0, "../outside.txt": 100, "none.txt": 100, ".": 100} {
		if b, ok := tr.ReadCapped(rel, limit); ok {
			t.Errorf("%s at %d: %d bytes", rel, limit, len(b))
		}
	}
	if b, ok := tr.ReadCapped(filepath.Join(top, "outside.txt"), 100); ok {
		t.Errorf("an absolute path: %q", b)
	}
	if b, ok := tr.ReadCapped("small.txt", 2); !ok || string(b) != "ok" {
		t.Errorf("at the cap: %q %v", b, ok)
	}
}

// TestHooks_WriteNothing: a project asked everything holds the files it held.
func TestHooks_WriteNothing(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/app\n\ngo 1.20\n")
	files := func() (out []string) {
		_ = filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
			out = append(out, p)
			return err
		})
		return out
	}
	before := files()
	tr := Open(root)
	tr.SetHooks(Hooks{DepResolver: &askedResolver{}, ImportExtractor: importing("p")})
	if got := PreflightConstraint(tr, "."); !strings.Contains(got, "1.20") {
		t.Errorf("a legacy floor: %q", got)
	}
	ConstraintFor(tr, "a.go")
	DependencyNotesForFile(tr, "a.go", []byte("package a\n"), 8)
	InspectChange(tr, lang.LandedChange{Rel: "a.go", Src: []byte("package a\n"), Whole: true})
	if after := files(); !slices.Equal(before, after) {
		t.Errorf("before %q, after %q", before, after)
	}
	if got := PreflightConstraint(nil, ".") + PreflightConstraint(Open(t.TempDir()), ".") + ConstraintFor(nil, "a.go"); got != "" {
		t.Errorf("nothing pinned: %q", got)
	}
}

// TestConstraint_SaysOnlyAnOldFloorOrAPinBelowIt: what a project tests on above
// the floor it declares is no disagreement, and an old floor is still said
// beside it; a version it is deployed, tested or developed on below that floor
// is one. The session's first note says the same of the root's pins. Break: say
// each pin that differs from the floor, in either.
func TestConstraint_SaysOnlyAnOldFloorOrAPinBelowIt(t *testing.T) {
	const ci = ".github/workflows/ci.yaml"
	goMod := func(v string) string { return "module example.com/app\n\ngo " + v + "\n" }
	goCI := func(v string) string {
		return "jobs:\n  t:\n    steps:\n      - uses: actions/setup-go@v5\n        with:\n          go-version: \"" + v + "\"\n"
	}
	for name, c := range map[string]struct {
		files map[string]string
		rel   string
		want  string
	}{
		"CI above a current floor":    {map[string]string{"go.mod": goMod("1.25.0"), ci: goCI("1.27.5")}, "a.go", ""},
		"CI above an old floor":       {map[string]string{"go.mod": goMod("1.20"), ci: goCI("1.27.5")}, "a.go", "Go floor 1.20 (go.mod)"},
		"toolchain above a floor":     {map[string]string{"go.mod": goMod("1.25") + "toolchain go1.27.1\n"}, "a.go", ""},
		"toolchain above an old one":  {map[string]string{"go.mod": goMod("1.20") + "toolchain go1.24.1\n"}, "a.go", "Go floor 1.20 (go.mod)"},
		"image above a current floor": {map[string]string{"go.mod": goMod("1.25"), "Dockerfile": "FROM golang:1.27\n"}, "a.go", ""},
		"local above a current floor": {map[string]string{"pyproject.toml": "[project]\nrequires-python = \">=3.11\"\n", ".python-version": "3.13\n"}, "a.py", ""},
		"a CI matrix from the floor up": {map[string]string{"pyproject.toml": "[project]\nrequires-python = \">=3.10\"\n",
			ci: "jobs:\n  t:\n    strategy:\n      matrix:\n        python-version: [\"3.10\", \"3.11\", \"3.12\"]\n"}, "a.py", ""},
		"image below the floor": {map[string]string{"go.mod": goMod("1.25"), "Dockerfile": "FROM golang:1.23\n"}, "a.go",
			"Go pins disagree (go.mod 1.25 vs Dockerfile 1.23)"},
		"CI below the floor": {map[string]string{"go.mod": goMod("1.25"), ci: goCI("1.23")}, "a.go",
			"Go pins disagree (go.mod 1.25 vs " + ci + " 1.23)"},
		"local below the floor": {map[string]string{"pyproject.toml": "[project]\nrequires-python = \">=3.11\"\n", ".python-version": "3.10\n"}, "a.py",
			"Python pins disagree (pyproject.toml 3.11 vs .python-version 3.10)"},
	} {
		root := t.TempDir()
		for rel, text := range c.files {
			writeFile(t, root, rel, text)
		}
		tr := Open(root)
		if got := PreflightConstraint(tr, "."); got != c.want {
			t.Errorf("%s: the project: %q, want %q", name, got, c.want)
		}
		if got := lang.ToolchainPreflightNote(tr); got != c.want {
			t.Errorf("%s: the first note: %q, want %q", name, got, c.want)
		}
		if got := ConstraintFor(tr, c.rel); got != c.want {
			t.Errorf("%s: %s: %q, want %q", name, c.rel, got, c.want)
		}
	}
}

// TestConstraint_IsTheNearestPins: a directory answers to the nearest pins, a
// current one hides the old one above it, and a file is told of no runtime but
// its own. A library's old version is the directory's and is no file's.
func TestConstraint_IsTheNearestPins(t *testing.T) {
	root := t.TempDir()
	mod := func(v string) string { return "module example.com/app\n\ngo " + v + "\n" }
	for rel, text := range map[string]string{
		"go.mod": mod("1.20"), "new/go.mod": mod("1.24"), "old/go.mod": mod("1.19"), "new/pkg/deep/a.txt": "x\n",
		"lib/requirements.txt": "pydantic==1.10.2\n",
	} {
		writeFile(t, root, rel, text)
	}
	tr := Open(root)
	const top, old = "Go floor 1.20 (go.mod)", "Go floor 1.19 (old/go.mod)"
	for dir, want := range map[string]string{".": top, "bare": top, "new": "", "new/pkg/deep": "", "old": old,
		"lib": top + "; Pydantic 1.10.2 (lib/requirements.txt)"} {
		if got := PreflightConstraint(tr, dir); got != want {
			t.Errorf("directory %s: %q, want %q", dir, got, want)
		}
	}
	for rel, want := range map[string]string{"a.go": top, "bare/a.go": top, "new/a.go": "", "new/pkg/deep/a.go": "", "old/a.go": old,
		"a.py": "", "lib/a.py": "", "a.sh": "", "notes.txt": ""} {
		if got := ConstraintFor(tr, rel); got != want {
			t.Errorf("file %s: %q, want %q", rel, got, want)
		}
	}
}

// TestInspectSurface_AsksTheVerifiersAlone: what InspectChange says of the
// language itself is not said, and each verifier's note is.
func TestInspectSurface_AsksTheVerifiersAlone(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/app\n\ngo 1.20\n")
	tr := Open(root)
	ch := lang.LandedChange{Rel: "a.go", Src: []byte("package a\nimport \"slices\"\nvar _ = slices.Max[[]int]\n"), To: []string{"import \"slices\""}}
	if got := InspectSurface(tr, ch); got != nil {
		t.Errorf("no verifier: %+v", got)
	}
	tr.SetHooks(Hooks{SurfaceVerifiers: []SurfaceVerifier{nil, func(*Tree, lang.LandedChange) []lang.ToolchainNote {
		return []lang.ToolchainNote{{Class: lang.NoteDialect, Construct: "Gone"}, {Class: lang.NoteDialect, Construct: "Gone"}}
	}}})
	if got := InspectSurface(tr, ch); len(got) != 1 || got[0].Construct != "Gone" {
		t.Errorf("a verifier: %+v", got)
	}
	if got := InspectSurface(tr, lang.LandedChange{Rel: "notes.txt", Src: ch.Src}); got != nil {
		t.Errorf("no runtime's file: %+v", got)
	}
}
