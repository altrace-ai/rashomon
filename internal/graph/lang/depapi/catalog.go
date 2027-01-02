// Package depapi is the per-importer dependency API catalog (PRD page 10):
// for each directory of a workspace that holds a manifest (an importer), what
// its declared dependencies, as installed for that importer, export. It reads
// files inside the workspace only, runs nothing and uses no network.
//
// It answers absent only where it read the whole declaration surface of the
// installed dependency. Anything it could not resolve or read in full is
// unknown.
package depapi

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// ExportStatus is whether a dependency exports a symbol.
type ExportStatus string

const (
	ExportAvailable ExportStatus = "available"
	ExportAbsent    ExportStatus = "absent"
	ExportUnknown   ExportStatus = "unknown"
)

// DeclarationLocation is where a symbol is declared: File is slash-separated
// and relative to the workspace root, Line counts from 1.
type DeclarationLocation struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Symbol string `json:"symbol"`
}

// ExportResult is what Lookup knows of one symbol.
type ExportResult struct {
	Importer         string               `json:"importer"`
	Dependency       string               `json:"dependency"`
	Symbol           string               `json:"symbol"`
	DeclaredVersion  string               `json:"declared_version,omitempty"`
	InstalledVersion string               `json:"installed_version,omitempty"`
	Status           ExportStatus         `json:"status"`
	Location         *DeclarationLocation `json:"location,omitempty"`
	Reason           string               `json:"reason,omitempty"`
	Generation       uint64               `json:"generation"`
}

// The bounds of one scan.
const (
	maxFileBytes = 2 << 20
	maxImporters = 512
	maxDirs      = 20000
	maxDepFiles  = 512
)

// dependency is one declared dependency as one ecosystem of an importer has
// it: its declaration surface, read when the snapshot was taken.
type dependency struct {
	ecosystem  string
	name       string
	declared   string
	installed  string
	symbols    map[string]DeclarationLocation
	incomplete string // why a symbol not found may still exist; "" for none
}

// snapshot is one importer's dependencies, by every name each answers to.
type snapshot struct {
	deps     map[string][]*dependency
	problems []string // manifests that did not read
}

// Catalog holds a snapshot for each importer. It is safe for concurrent use.
type Catalog struct {
	root string

	mu    sync.Mutex
	snaps map[string]*snapshot
	gens  map[string]uint64
}

// NewCatalog is an empty catalog of the workspace at workspaceRoot; RefreshAll
// or RefreshImporter fills it.
func NewCatalog(workspaceRoot string) *Catalog {
	root, err := filepath.Abs(workspaceRoot)
	if err != nil {
		root = workspaceRoot
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	return &Catalog{root: root, snaps: map[string]*snapshot{}, gens: map[string]uint64{}}
}

// RefreshAll finds every importer and takes its snapshot again. An importer
// that is gone is dropped, and its generation moves too.
func (c *Catalog) RefreshAll() error {
	importers, err := c.importers()
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for name := range c.snaps {
		if !slices.Contains(importers, name) {
			delete(c.snaps, name)
			c.gens[name]++
		}
	}
	for _, name := range importers {
		c.snaps[name] = c.scan(name)
		c.gens[name]++
	}
	return nil
}

// RefreshImporter takes one importer's snapshot again and moves its generation
// alone: no other importer's snapshot or generation changes.
func (c *Catalog) RefreshImporter(importer string) error {
	name, err := clean(importer)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	dir := filepath.Join(c.root, filepath.FromSlash(name))
	if !c.inside(dir) || !hasManifest(dir) {
		if _, known := c.snaps[name]; !known {
			return fmt.Errorf("depapi: %q is no importer: it holds no manifest", importer)
		}
		delete(c.snaps, name)
		c.gens[name]++
		return nil
	}
	c.snaps[name] = c.scan(name)
	c.gens[name]++
	return nil
}

// Generation is how many times importer's snapshot has changed hands; 0 for
// one never taken.
func (c *Catalog) Generation(importer string) uint64 {
	name, err := clean(importer)
	if err != nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gens[name]
}

// Lookup says whether dependency, as installed for importer, exports symbol.
// It reads the snapshot and no file.
func (c *Catalog) Lookup(importer, dep, symbol string) ExportResult {
	res := ExportResult{Importer: importer, Dependency: dep, Symbol: symbol, Status: ExportUnknown}
	name, err := clean(importer)
	if err != nil {
		res.Reason = err.Error()
		return res
	}
	res.Importer = name
	c.mu.Lock()
	defer c.mu.Unlock()
	res.Generation = c.gens[name]
	s := c.snaps[name]
	if s == nil {
		res.Reason = "the importer has no snapshot"
		return res
	}
	found := s.deps[dep]
	if len(found) == 0 {
		found = s.deps[pythonKey(dep)]
		found = slices.DeleteFunc(slices.Clone(found), func(d *dependency) bool { return d.ecosystem != "python" })
	}
	if len(found) == 0 {
		res.Reason = "the importer declares no such dependency"
		if len(s.problems) > 0 {
			res.Reason += "; " + strings.Join(s.problems, "; ")
		}
		return res
	}
	res.DeclaredVersion, res.InstalledVersion = found[0].declared, found[0].installed
	var reason string
	for _, d := range found {
		if loc, ok := d.symbols[symbol]; ok {
			res.DeclaredVersion, res.InstalledVersion = d.declared, d.installed
			res.Status, res.Location, res.Reason = ExportAvailable, &loc, ""
			return res
		}
		if d.incomplete != "" {
			reason = d.incomplete
		}
	}
	// Two ecosystems of one name: absent only where each is sure of it.
	if reason != "" {
		res.Reason = reason
		return res
	}
	res.Status, res.Reason = ExportAbsent, "the installed declarations were read in full and do not export it"
	return res
}

// clean is importer as the catalog keys it: slash-separated, relative to the
// root, "." for the root.
func clean(importer string) (string, error) {
	p := path.Clean(filepath.ToSlash(importer))
	if path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") {
		return "", fmt.Errorf("depapi: importer %q is not inside the workspace", importer)
	}
	return p, nil
}

// manifestNames are the files that make a directory an importer.
var manifestNames = []string{"go.mod", "package.json", "pyproject.toml", "requirements.txt"}

func hasManifest(dir string) bool {
	return slices.ContainsFunc(manifestNames, func(n string) bool {
		fi, err := os.Stat(filepath.Join(dir, n))
		return err == nil && fi.Mode().IsRegular()
	})
}

// skipped is a directory that holds installed or generated code and no
// importer.
func skipped(name string) bool {
	switch name {
	case "node_modules", "vendor", "site-packages", "__pycache__", "venv", "dist", "build", "target":
		return true
	}
	return strings.HasPrefix(name, ".")
}

// importers is every directory under the root that holds a manifest.
func (c *Catalog) importers() ([]string, error) {
	var out []string
	dirs := 0
	err := filepath.WalkDir(c.root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			if p == c.root {
				return err
			}
			return nil
		}
		if !e.IsDir() {
			return nil
		}
		if p != c.root && skipped(e.Name()) {
			return fs.SkipDir
		}
		if dirs++; dirs > maxDirs || len(out) >= maxImporters {
			return errors.New("depapi: the workspace is over the scan's bounds")
		}
		if hasManifest(p) {
			rel, err := filepath.Rel(c.root, p)
			if err != nil {
				return err
			}
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out, err
}

// inside reports whether p, its links followed, is the root or under it.
func (c *Catalog) inside(p string) bool {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(c.root, real)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// read is the regular file at p, inside the workspace and at most
// maxFileBytes.
func (c *Catalog) read(p string) ([]byte, error) {
	if !c.inside(p) {
		if _, err := os.Lstat(p); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%s leads out of the workspace", c.rel(p))
	}
	fi, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxFileBytes {
		return nil, fmt.Errorf("%s is not a regular file of at most %d bytes", c.rel(p), maxFileBytes)
	}
	return os.ReadFile(p)
}

func (c *Catalog) rel(p string) string {
	r, err := filepath.Rel(c.root, p)
	if err != nil {
		return filepath.ToSlash(p)
	}
	return filepath.ToSlash(r)
}

// scan takes the snapshot of the importer name.
func (c *Catalog) scan(name string) *snapshot {
	s := &snapshot{deps: map[string][]*dependency{}}
	dir := filepath.Join(c.root, filepath.FromSlash(name))
	c.scanNode(s, dir)
	c.scanPython(s, dir)
	c.scanGo(s, dir)
	return s
}

// manifest is the bytes of the importer's manifest named n, nil where there is
// none. One that is there and does not read is a problem of the snapshot.
func (c *Catalog) manifest(s *snapshot, dir, n string) []byte {
	b, err := c.read(filepath.Join(dir, n))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.problems = append(s.problems, err.Error())
	}
	return b
}

// add keeps d under each of its names.
func (s *snapshot) add(d *dependency, names ...string) {
	for _, n := range names {
		if !slices.Contains(s.deps[n], d) {
			s.deps[n] = append(s.deps[n], d)
		}
	}
}

// define keeps the first place a symbol is declared.
func (d *dependency) define(symbol, file string, line int) {
	if _, ok := d.symbols[symbol]; !ok {
		d.symbols[symbol] = DeclarationLocation{File: file, Line: line, Symbol: symbol}
	}
}

// partial records the first reason the surface is not all read.
func (d *dependency) partial(why string) {
	if d.incomplete == "" {
		d.incomplete = why
	}
}
