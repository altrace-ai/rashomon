package index

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// mixedRepo is a repository of one unit whose language has a reader, with
// files beside it, given by slash path.
func mixedRepo(t *testing.T, beside ...string) (string, Config) {
	t.Helper()
	root := t.TempDir()
	put(t, filepath.Join(root, "app", "pom.xml"), "<project/>\n")
	put(t, filepath.Join(root, "app", "src", "Row.java"), "package a;\nclass Row { void f() {} }\n")
	for _, p := range beside {
		put(t, filepath.Join(root, filepath.FromSlash(p)), "x\n")
	}
	return root, Config{Units: []Unit{{Path: "app", Lang: "java"}}}
}

// builds is each way an index is made of a repository.
func builds(c Config) map[string]func(root string) (Result, error) {
	return map[string]func(root string) (Result, error){
		"Build":             func(root string) (Result, error) { return Build(root, "c1", c) },
		"BuildFromSource":   func(root string) (Result, error) { return BuildFromSource(root, "c1", c) },
		"BuildInMemory":     func(root string) (Result, error) { return BuildInMemory(root, "c1") },
		"BuildFullInMemory": func(root string) (Result, error) { return BuildFullInMemory(root, "c1", time.Minute) },
	}
}

// TestBuild_CountsTheFilesNoReaderClaims (PF-PL11): every way of making an
// index counts each source file no reader claims by its extension, wherever
// it is, the most first. A directory the walk skips is not counted, nor is a
// directory of such a name, nor a file of a language that has a reader and no
// unit; and the count is the same when the index is read back.
func TestBuild_CountsTheFilesNoReaderClaims(t *testing.T) {
	root, c := mixedRepo(t,
		"app/src/A.scala", "core/B.scala", "C.SCALA", "app/src/D.kt", "stats/e.R", "stats/f.r",
		"node_modules/n/G.scala", ".git/H.scala", "__pycache__/I.kt", ".hidden/J.kt",
		"tools/k.py", "tools/L.java", "README.md")
	if err := os.Mkdir(filepath.Join(root, "dir.kt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("D.kt", filepath.Join(root, "app", "src", "Link.kt")); err != nil {
		t.Fatal(err)
	}
	want := []graph.UnclaimedLang{{Ext: ".scala", Files: 3}, {Ext: ".R", Files: 1}, {Ext: ".kt", Files: 1}, {Ext: ".r", Files: 1}}
	for name, build := range builds(c) {
		t.Run(name, func(t *testing.T) {
			r, err := build(root)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(r.Header.Unclaimed, want) {
				t.Fatalf("Unclaimed = %+v, want %+v", r.Header.Unclaimed, want)
			}
			at := t.TempDir()
			if err := graph.SaveFile(at, r.Store, r.Header); err != nil {
				t.Fatal(err)
			}
			h, err := graph.ReadIndexHeader(filepath.Join(at, filepath.FromSlash(graph.GraphFile)))
			if err != nil || !slices.Equal(h.Unclaimed, want) {
				t.Errorf("read back = %+v (%v), want %+v", h.Unclaimed, err, want)
			}
			if _, h, err = graph.LoadFile(at); err != nil || !slices.Equal(h.Unclaimed, want) {
				t.Errorf("loaded = %+v (%v), want %+v", h.Unclaimed, err, want)
			}
		})
	}
}

// TestBuild_ABuildScriptIsNotUnclaimed: a Gradle or Zig build script is no
// source of the program, so it is not counted, in any case of its name; a
// Kotlin script and a Zig source beside it are.
func TestBuild_ABuildScriptIsNotUnclaimed(t *testing.T) {
	root, c := mixedRepo(t, "build.gradle.kts", "settings.gradle.kts", "app/Deps.Gradle.KTS", "app/src/Foo.kts",
		"build.zig", "app/Build.Zig", "app/src/main.zig")
	want := []graph.UnclaimedLang{{Ext: ".kts", Files: 1}, {Ext: ".zig", Files: 1}}
	for name, build := range builds(c) {
		r, err := build(root)
		if err != nil {
			t.Fatal(name, err)
		}
		if !slices.Equal(r.Header.Unclaimed, want) {
			t.Errorf("%s: Unclaimed = %+v, want %+v", name, r.Header.Unclaimed, want)
		}
	}
}

// TestBuild_AHeaderWithNoneUnclaimedIsAsBefore: where every source file has a
// reader the header does not say the word.
func TestBuild_AHeaderWithNoneUnclaimedIsAsBefore(t *testing.T) {
	root, c := mixedRepo(t, "tools/k.py", "node_modules/n/G.scala")
	for name, build := range builds(c) {
		r, err := build(root)
		if err != nil {
			t.Fatal(name, err)
		}
		var b bytes.Buffer
		if err := graph.Save(&b, r.Store, r.Header); err != nil {
			t.Fatal(name, err)
		}
		line, _, _ := bytes.Cut(b.Bytes(), []byte("\n"))
		if bytes.Contains(line, []byte("unclaimed")) {
			t.Errorf("%s: the header is %s", name, line)
		}
	}
}
