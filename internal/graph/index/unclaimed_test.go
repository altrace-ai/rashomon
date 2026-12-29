package index

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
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
// unit (tools/M.scala, tools/N.kt and tools/o.kts among them); and the count is
// the same when the index is read back.
func TestBuild_CountsTheFilesNoReaderClaims(t *testing.T) {
	root, c := mixedRepo(t,
		"app/src/A.groovy", "core/B.groovy", "C.GROOVY", "app/src/D.swift", "stats/e.R", "stats/f.r", "x/g.ex", "x/h.clj",
		"node_modules/n/G.groovy", ".git/H.groovy", "__pycache__/I.swift", ".hidden/J.swift",
		"tools/k.py", "tools/L.java", "tools/M.scala", "tools/N.kt", "tools/o.kts", "README.md")
	if err := os.Mkdir(filepath.Join(root, "dir.swift"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("D.swift", filepath.Join(root, "app", "src", "Link.swift")); err != nil {
		t.Fatal(err)
	}
	want := []graph.UnclaimedLang{{Ext: ".groovy", Files: 3}, {Ext: ".R", Files: 1}, {Ext: ".clj", Files: 1},
		{Ext: ".ex", Files: 1}, {Ext: ".r", Files: 1}, {Ext: ".swift", Files: 1}}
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
// Zig source beside it is, and a Kotlin script is not, for it has a reader.
func TestBuild_ABuildScriptIsNotUnclaimed(t *testing.T) {
	root, c := mixedRepo(t, "build.gradle.kts", "settings.gradle.kts", "app/Deps.Gradle.KTS", "app/src/Foo.kts",
		"build.zig", "app/Build.Zig", "app/src/main.zig")
	want := []graph.UnclaimedLang{{Ext: ".zig", Files: 1}}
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

// TestWire_ClaimsTheTrackedLanguagesThatHaveAReader: of the extensions counted
// where nothing reads them, the ones Wire has a reader for are claimed, and
// each other is not. Break: drop a language from Wire, and its files are
// neither read nor missed here.
func TestWire_ClaimsTheTrackedLanguagesThatHaveAReader(t *testing.T) {
	read := []string{".scala", ".kt", ".kts"}
	for _, ext := range lang.TrackableUnclaimedExts() {
		_, ok, err := Wire().Claim(t.TempDir(), "u/A"+ext)
		if err != nil || ok != slices.Contains(read, ext) {
			t.Errorf("%s: claimed %v, %v; want %v", ext, ok, err, !ok)
		}
	}
}

// TestBuild_AHeaderWithNoneUnclaimedIsAsBefore:where every source file has a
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
