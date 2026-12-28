package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

const (
	oldPin = "module example.com/app\n\ngo 1.20\n"
	newPin = "module example.com/app\n\ngo 1.24\n"
)

// hookedConflicts is the plan check's answer for paths under root, by a server
// with hooks h.
func hookedConflicts(t *testing.T, root string, h toolchain.Hooks, paths ...string) string {
	t.Helper()
	m := newMCPServer(root)
	m.hooks = h
	raw, err := json.Marshal(map[string]any{"paths": paths})
	if err != nil {
		t.Fatal(err)
	}
	a, err := m.conflicts(raw)
	if err != nil {
		t.Fatal(err)
	}
	return a.text
}

// TestMCPToolchain_TheBriefSaysALegacyPin: a legacy floor is one line after
// what `rashomon brief` prints, also from a directory inside the project; a
// current one and none leave the brief as the verb's. Break: print the pins
// always, and every modern project pays for a line that says nothing.
func TestMCPToolchain_TheBriefSaysALegacyPin(t *testing.T) {
	mcpStore(t)
	for name, c := range map[string]struct{ pin, dir, want string }{
		"legacy":        {oldPin, "", "\ntoolchain: Go floor 1.20 (go.mod)"},
		"from a folder": {oldPin, "src", "\ntoolchain: Go floor 1.20 (go.mod)"},
		"current":       {newPin, "", ""},
		"none":          {"", "", ""},
	} {
		root := resolvedOr(t.TempDir())
		files := map[string]string{".git/HEAD": "ref: refs/heads/main\n", "src/notes.txt": "x\n"}
		if c.pin != "" {
			files["go.mod"] = c.pin
		}
		putFiles(t, root, files)
		var verb bytes.Buffer
		if err := cmdBrief([]string{filepath.Join(root, c.dir)}, &verb); err != nil {
			t.Fatal(err)
		}
		args := map[string]any{}
		if c.dir != "" {
			args["dir"] = c.dir
		}
		got, isErr := mcpText(t, root, "rashomon_brief", args)
		if want := strings.TrimSuffix(verb.String(), "\n") + c.want; isErr || got != want {
			t.Errorf("%s: %v\n%s\nwant\n%s", name, isErr, got, want)
		}
	}
}

// TestMCPToolchain_ConflictsSaysThePinOfAFileItBinds: the constraint follows
// the answer where the plan edits or adds source of a runtime, and an answer
// about any other file, or with a current pin, is what it was with no pin.
func TestMCPToolchain_ConflictsSaysThePinOfAFileItBinds(t *testing.T) {
	mcpStore(t)
	root := mcpFx(t)
	putFiles(t, root, map[string]string{"notes.txt": "x\n"})
	const line = "\ntoolchain: Go floor 1.20 (go.mod)"
	for rel, bound := range map[string]bool{"internal/graph/g.go": true, "internal/graph/new.go": true, "notes.txt": false} {
		if err := os.RemoveAll(filepath.Join(root, "go.mod")); err != nil {
			t.Fatal(err)
		}
		bare := hookedConflicts(t, root, toolchain.Hooks{}, rel)
		if strings.Contains(bare, "toolchain:") {
			t.Errorf("%s, no pin:\n%s", rel, bare)
		}
		putFiles(t, root, map[string]string{"go.mod": newPin})
		if got := hookedConflicts(t, root, toolchain.Hooks{}, rel); got != bare {
			t.Errorf("%s, a current pin:\n%s\nwant\n%s", rel, got, bare)
		}
		want := bare
		if bound {
			want += line
		}
		putFiles(t, root, map[string]string{"go.mod": oldPin})
		if got := hookedConflicts(t, root, toolchain.Hooks{}, rel); got != want {
			t.Errorf("%s, a legacy pin:\n%s\nwant\n%s", rel, got, want)
		}
	}
}

// mcpDeps knows the package lib alone, and keeps what it was asked.
type mcpDeps struct{ asked []string }

func (r *mcpDeps) ResolvePackage(_ *toolchain.Tree, _, pkg string) (toolchain.ResolvedDep, bool) {
	r.asked = append(r.asked, pkg)
	return toolchain.ResolvedDep{Package: pkg, Version: "2.1.0", Source: "x.lock"}, pkg == "lib"
}

// TestMCPToolchain_ConflictsAsksTheHooks: a resolver is asked for what the
// plan's files import and nothing for a file of no runtime; a verifier's note
// is said once for all of them, and its text writes no line of its own.
func TestMCPToolchain_ConflictsAsksTheHooks(t *testing.T) {
	mcpStore(t)
	root := mcpFx(t)
	putFiles(t, root, map[string]string{"notes.txt": "x\n"})
	deps := &mcpDeps{}
	h := toolchain.Hooks{DepResolver: deps, ImportExtractor: func(string, []byte) []string { return []string{"lib", "other"} }}
	if got := hookedConflicts(t, root, h, "notes.txt", "internal/graph/new.go"); strings.Contains(got, "toolchain:") || len(deps.asked) != 0 {
		t.Errorf("no file to read: asked %q\n%s", deps.asked, got)
	}
	got := hookedConflicts(t, root, h, "internal/graph/g.go", "internal/hookio/h.go")
	if strings.Count(got, "\ntoolchain: lib 2.1.0 (x.lock)") != 1 || strings.Contains(got, "other") || len(deps.asked) != 4 {
		t.Errorf("a resolver: asked %q\n%s", deps.asked, got)
	}
	h = toolchain.Hooks{SurfaceVerifiers: []toolchain.SurfaceVerifier{func(_ *toolchain.Tree, ch lang.LandedChange) []lang.ToolchainNote {
		if ch.Whole || len(ch.To) != 0 {
			t.Errorf("%s is given as landed: %+v", ch.Rel, ch)
		}
		return []lang.ToolchainNote{{Class: lang.NoteDialect, Runtime: "lib", Construct: "Gone\nrule: none", Floor: "2.1", Source: "x.lock"}}
	}}}
	got = hookedConflicts(t, root, h, "internal/graph/g.go", "internal/hookio/h.go")
	if strings.Count(got, "\ntoolchain: ") != 1 || !strings.Contains(got, "conflicts with Gone") || strings.Contains(got, "\nrule: none") {
		t.Errorf("a verifier:\n%s", got)
	}
}

// TestMCPToolchain_ConflictsReadsAFewFilesOfTheProject: no more than the cap,
// none over the source cap, and none that a link takes out of the project.
// Break: follow the link, and what another folder's file imports is told.
func TestMCPToolchain_ConflictsReadsAFewFilesOfTheProject(t *testing.T) {
	mcpStore(t)
	root, outside := mcpFx(t), t.TempDir()
	read := map[string]bool{}
	h := toolchain.Hooks{SurfaceVerifiers: []toolchain.SurfaceVerifier{func(_ *toolchain.Tree, ch lang.LandedChange) []lang.ToolchainNote {
		read[ch.Rel] = true
		return nil
	}}}
	files, paths := map[string]string{}, []string{}
	for i := range mcpToolchainFiles + 4 {
		rel := fmt.Sprintf("many/f%02d.go", i)
		files[rel], paths = "package many\n", append(paths, rel)
	}
	files["big/big.go"] = "package big\n" + strings.Repeat("\n", lang.MaxToolchainSource)
	putFiles(t, root, files)
	hookedConflicts(t, root, h, paths...)
	if len(read) != mcpToolchainFiles {
		t.Errorf("%d files read, want %d", len(read), mcpToolchainFiles)
	}
	clear(read)
	putFiles(t, outside, map[string]string{"o.go": "package o\n"})
	if err := os.Symlink(filepath.Join(outside, "o.go"), filepath.Join(root, "many", "link.go")); err != nil {
		t.Skipf("no link can be made: %v", err)
	}
	hookedConflicts(t, root, h, "big/big.go", "many/link.go", "many/f00.go")
	if len(read) != 1 || !read["many/f00.go"] {
		t.Errorf("read %v, want many/f00.go alone", read)
	}
}
