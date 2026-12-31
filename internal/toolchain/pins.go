// Package toolchain reads a project on disk for what internal/graph/lang knows
// of runtimes: the versions its files pin, the constructs and library forms a
// landed edit added that those versions do not have, and the runtime a test
// run was on.
//
// It names no language (LANG-0): every table, pattern and word a note is made
// of is behind internal/graph/lang's bridge, and what is here is the disk, its
// bounds, and the order the questions are asked in. It runs no program, opens
// no connection and writes no file.
package toolchain

import (
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	// maxFile is the longest file a Tree reads, a lockfile being the longest
	// one asked for. A longer one is not known, never read in part: a version
	// past the cut would read as a version not stated.
	maxFile = 8 << 20
	// maxList is the most entries a Tree lists of one directory; a larger one
	// is not listed.
	maxList = 4096
)

// Tree is the project under one root, read as it is asked for. It keeps what
// it read, since one question reads the same manifest for several runtimes, so
// it is good for one hook call and not for a process that outlives an edit. It
// is not safe for concurrent use.
type Tree struct {
	root      string
	read      map[string][]byte
	kept      map[string]any
	dirs      map[string][]string
	noList    map[string]bool
	preflight bool
	hooks     Hooks
}

// Tree is what the language package asks of a project.
var _ lang.ProjectTree = (*Tree)(nil)

// Open is the project at root. It reads nothing.
func Open(root string) *Tree { return &Tree{root: root} }

// full is rel on disk, false for a path that leaves the root.
func (t *Tree) full(rel string) (string, bool) {
	p := filepath.FromSlash(rel)
	if t.root == "" || !filepath.IsLocal(p) {
		return "", false
	}
	return filepath.Join(t.root, p), true
}

func (t *Tree) dirNames(dir string) ([]string, bool) {
	dir = path.Clean(dir)
	if t.noList[dir] {
		return nil, false
	}
	if names, ok := t.dirs[dir]; ok {
		return names, true
	}
	p, ok := t.full(dir)
	if !ok {
		return nil, false
	}
	f, err := regfile.OpenDir(p)
	if err != nil {
		if t.noList == nil {
			t.noList = map[string]bool{}
		}
		t.noList[dir] = true
		return nil, false
	}
	defer func() { _ = f.Close() }()
	names, err := f.Readdirnames(maxList + 1)
	if err != nil && err != io.EOF || len(names) > maxList {
		if t.noList == nil {
			t.noList = map[string]bool{}
		}
		t.noList[dir] = true
		return nil, false
	}
	slices.Sort(names)
	if t.dirs == nil {
		t.dirs = map[string][]string{}
	}
	t.dirs[dir] = names
	return names, true
}

func (t *Tree) mayExist(rel string) bool {
	clean := path.Clean(rel)
	if clean == "." || clean == "" || strings.HasPrefix(clean, "../") || clean == ".." {
		return false
	}
	first, _, sub := strings.Cut(clean, "/")
	if rootNames, ok := t.dirNames("."); ok {
		if _, found := slices.BinarySearch(rootNames, first); !found {
			return false
		}
	}
	if sub {
		parent := path.Dir(clean)
		if names, cached := t.dirs[parent]; cached {
			_, found := slices.BinarySearch(names, path.Base(clean))
			return found
		}
	}
	return true
}

// Read is the file's bytes, false for one that is missing, not regular or
// longer than maxFile. It opens without blocking, so a named pipe planted
// under a manifest's name costs a stat and not the hook.
func (t *Tree) Read(rel string) ([]byte, bool) {
	if b, ok := t.read[rel]; ok {
		return b, b != nil
	}
	if t.preflight && !t.mayExist(rel) {
		return nil, false
	}
	b := t.load(rel)
	if t.read == nil {
		t.read = map[string][]byte{}
	}
	t.read[rel] = b
	return b, b != nil
}

// load is Read past the memory, nil for a file not known.
func (t *Tree) load(rel string) []byte {
	p, ok := t.full(rel)
	if !ok {
		return nil
	}
	b, err := regfile.ReadCapped(p, maxFile)
	if err != nil {
		return nil
	}
	if b == nil {
		b = []byte{} // an empty file is known, and nil is not
	}
	return b
}

// List is the names in a directory, sorted, none for one that cannot be read
// or holds more than maxList.
func (t *Tree) List(dir string) []string {
	if t.preflight {
		names, ok := t.dirNames(dir)
		if !ok || len(names) == 0 {
			return nil
		}
		return slices.Clone(names)
	}
	p, ok := t.full(dir)
	if !ok {
		return nil
	}
	f, err := regfile.OpenDir(p)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	names, err := f.Readdirnames(maxList + 1)
	if err != nil && err != io.EOF || len(names) > maxList {
		return nil
	}
	slices.Sort(names)
	return names
}

// Has reports a regular file at rel, or a link to one.
func (t *Tree) Has(rel string) bool {
	if t.preflight && !t.mayExist(rel) {
		return false
	}
	p, ok := t.full(rel)
	if !ok {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular()
}

// Pins is what the project states of the runtime the source file rel runs on,
// false for a file of no known runtime.
func Pins(t *Tree, rel string) (lang.RuntimePins, bool) {
	eco := lang.EcosystemOf(rel)
	if eco == 0 {
		return lang.RuntimePins{}, false
	}
	return lang.ReadRuntimePins(t, eco, rel), true
}

// Floor is the version the source file rel has to run on, false where the
// project states none.
func Floor(t *Tree, rel string) (lang.RuntimePin, bool) {
	p, ok := Pins(t, rel)
	if !ok {
		return lang.RuntimePin{}, false
	}
	return p.EffectiveFloor()
}

// Raised is the pin a landed change raised.
func Raised(t *Tree, ch lang.LandedChange) (lang.ToolchainNote, bool) { return lang.ScanPin(t, ch) }
