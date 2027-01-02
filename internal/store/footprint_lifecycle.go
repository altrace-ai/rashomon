package store

import (
	"cmp"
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

type fpFile struct {
	rel  string // slash-separated
	size int64
}

type fpListing struct {
	exists     bool
	files      []fpFile
	symlinks   int
	unreadable int
	gaps       []string
}

func (l *fpListing) skip(rel, why string) {
	l.unreadable++
	l.gaps = append(l.gaps, fmt.Sprintf("unreadable %q: %s", rel, why))
}

// fpOpen opens a store root. It returns nil and no gap for a root that is not
// configured or does not exist.
func fpOpen(dir string, l *fpListing) *os.Root {
	if dir == "" {
		return nil
	}
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		l.skip(".", "root cannot be examined")
		return nil
	}
	l.exists = true
	if info.Mode()&fs.ModeSymlink != 0 {
		l.symlinks++
		l.gaps = append(l.gaps, `skipped symlink ".": store root is a link`)
		return nil
	}
	if !info.IsDir() {
		l.skip(".", "root is not a directory")
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		l.skip(".", "root cannot be opened")
		return nil
	}
	return root
}

func fpReadDir(root *os.Root, dir string) ([]fs.DirEntry, error) {
	f, err := root.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return cmp.Compare(a.Name(), b.Name()) })
	return entries, err
}

// fpLinkClass says where the link at rel under dir leads, without following it
// for anything else.
func fpLinkClass(dir, rel string) string {
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "root cannot be resolved"
	}
	target, err := filepath.EvalSymlinks(filepath.Join(base, filepath.FromSlash(rel)))
	if err != nil {
		return "target cannot be resolved"
	}
	in, err := filepath.Rel(base, target)
	if err != nil || in == ".." || strings.HasPrefix(in, ".."+string(filepath.Separator)) {
		return "target is outside the store"
	}
	return "target is inside the store"
}

// fpList walks one store without following any link.
func fpList(dir string) fpListing {
	var l fpListing
	root := fpOpen(dir, &l)
	if root == nil {
		return l
	}
	defer root.Close()
	seen := 0
	var walk func(string) bool
	walk = func(d string) bool {
		entries, err := fpReadDir(root, d)
		if err != nil {
			l.skip(d, "directory cannot be read")
		}
		for _, e := range entries {
			if seen++; seen > fpMaxEntries {
				l.skip(d, "entry limit reached")
				return false
			}
			rel := path.Join(d, e.Name())
			info, err := root.Lstat(rel)
			switch {
			case err != nil:
				l.skip(rel, "entry cannot be examined")
			case info.Mode()&fs.ModeSymlink != 0:
				l.symlinks++
				l.gaps = append(l.gaps, fmt.Sprintf("skipped symlink %q: %s", rel, fpLinkClass(dir, rel)))
			case info.IsDir():
				if !walk(rel) {
					return false
				}
			case info.Mode().IsRegular():
				l.files = append(l.files, fpFile{rel, info.Size()})
			default:
				l.skip(rel, "not a regular file")
			}
		}
		return true
	}
	walk(".")
	return l
}

// fpCheckRoots refuses relative roots, the filesystem root, the home directory
// and what holds it, and stores that share or nest directories.
func fpCheckRoots(roots FootprintRoots, needAll bool) error {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	var seen []string
	for _, s := range roots.stores() {
		if s.root == "" {
			if needAll {
				return fmt.Errorf("%w: %s root is not configured", ErrInvalidRoots, s.category)
			}
			continue
		}
		if !filepath.IsAbs(s.root) {
			return fmt.Errorf("%w: %s root is not absolute", ErrInvalidRoots, s.category)
		}
		dir := fpResolve(s.root)
		if filepath.Dir(dir) == dir || home != "" && fpHolds(dir, fpResolve(home)) {
			return fmt.Errorf("%w: %s root is too broad", ErrInvalidRoots, s.category)
		}
		for _, other := range seen {
			if fpHolds(dir, other) || fpHolds(other, dir) {
				return fmt.Errorf("%w: %s root overlaps another store", ErrInvalidRoots, s.category)
			}
		}
		seen = append(seen, dir)
	}
	return nil
}

// fpResolve resolves the links of the deepest existing part of p.
func fpResolve(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for {
		if got, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(got, rest)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Join(p, rest)
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = parent
	}
}

// fpHolds reports whether p is dir or lies under it.
func fpHolds(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// MeasureFootprint counts the regular files in each store. It writes nothing,
// follows no link, and reports what it could not read.

type LifecycleStage string

// The stages, in their only order.
const (
	StagePreview   LifecycleStage = "preview"
	StageEnabled   LifecycleStage = "enabled"
	StageInspected LifecycleStage = "inspected"
	StageDetached  LifecycleStage = "detached"
	StageDeleted   LifecycleStage = "deleted"
)

// LifecycleOptions configures a first run.
type LifecycleOptions struct {
	RedactOnWrite bool
	CustomMarkers []string
}

// SessionSeed is the synthetic content of one session, by store.
type SessionSeed struct {
	Graph      string
	Metadata   string
	Transcript string
	Export     string
	Cache      string
}

// SessionInspection is what inspecting one session left behind.
type SessionInspection struct {
	SessionID string
	Footprint FootprintReport
	Markers   []MarkerHit
}

// CategoryPurge is what Delete removed from one store.
type CategoryPurge struct {
	Category         StoreCategory
	Files            int
	Bytes            int64
	SymlinksUnlinked int
}

// PurgeReport is what Delete removed and what it found afterwards.
type PurgeReport struct {
	Removed   []CategoryPurge
	Remaining FootprintReport
	Complete  bool
}

// FirstRunLifecycle is the first run of one set of stores. It is safe for
// concurrent use.
type FirstRunLifecycle struct {
	mu    sync.Mutex
	roots FootprintRoots
	opts  LifecycleOptions
	stage LifecycleStage
	made  map[StoreCategory]bool // roots Enable created
}

// NewFirstRunLifecycle starts at no stage. It touches nothing.
func NewFirstRunLifecycle(roots FootprintRoots, opts LifecycleOptions) *FirstRunLifecycle {
	opts.CustomMarkers = slices.Clone(opts.CustomMarkers)
	return &FirstRunLifecycle{roots: roots, opts: opts, made: map[StoreCategory]bool{}}
}

// Stage is the last stage reached, empty before Preview.
func (l *FirstRunLifecycle) Stage() LifecycleStage {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stage
}

func (l *FirstRunLifecycle) require(op string, allowed ...LifecycleStage) error {
	if slices.Contains(allowed, l.stage) {
		return nil
	}
	return fmt.Errorf("%w: %s after %q", ErrInvalidTransition, op, cmp.Or(l.stage, "start"))
}

// Preview measures the stores and changes nothing on disk.
func (l *FirstRunLifecycle) Preview() (FootprintReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.require("preview", "", StagePreview); err != nil {
		return FootprintReport{}, err
	}
	rep, err := MeasureFootprint(l.roots)
	if err != nil {
		return rep, err
	}
	l.stage = StagePreview
	return rep, nil
}

// fpWrite creates or rewrites one file of a store.
func fpWrite(dir, name string, b []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("store: open store root: %w", err)
	}
	info, err := root.Lstat(name)
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%w: %s is not a regular file", ErrInvalidRoots, name)
	} else if err == nil || errors.Is(err, fs.ErrNotExist) {
		err = root.WriteFile(name, b, 0o600)
	}
	return errors.Join(err, root.Close())
}

func fpOwned(dir string) bool {
	info, err := os.Lstat(filepath.Join(dir, fpOwnerMarker))
	return err == nil && info.Mode().IsRegular()
}

// Enable creates the store directories. It refuses a directory that holds data
// it did not put there, since Delete would remove it.
func (l *FirstRunLifecycle) Enable() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.require("enable", StagePreview); err != nil {
		return err
	}
	if err := fpCheckRoots(l.roots, true); err != nil {
		return err
	}
	// Every root is examined before any is made.
	for _, s := range l.roots.stores() {
		info, err := os.Lstat(s.root)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !info.IsDir() {
			return fmt.Errorf("%w: %s root is not a directory", ErrInvalidRoots, s.category)
		}
		entries, err := os.ReadDir(s.root)
		if err != nil {
			return fmt.Errorf("%w: %s root cannot be read", ErrInvalidRoots, s.category)
		}
		if len(entries) > 0 && !fpOwned(s.root) {
			return fmt.Errorf("%w: %s", ErrRootNotEmpty, s.category)
		}
	}
	for _, s := range l.roots.stores() {
		if _, err := os.Lstat(s.root); errors.Is(err, fs.ErrNotExist) {
			if err := os.MkdirAll(s.root, 0o700); err != nil {
				return fmt.Errorf("store: create %s root: %w", s.category, err)
			}
			l.made[s.category] = true
		}
		if err := fpWrite(s.root, fpOwnerMarker, []byte(s.category+"\n")); err != nil {
			return err
		}
	}
	if err := fpWrite(l.roots.Metadata, "lifecycle.state", []byte(StageEnabled+"\n")); err != nil {
		return err
	}
	l.stage = StageEnabled
	return nil
}

func fpValidSession(id string) bool {
	if id == "" || len(id) > 128 || id[0] == '.' {
		return false
	}
	for i := 0; i < len(id); i++ {
		if !fpTokenByte(id[i]) && id[i] != '.' {
			return false
		}
	}
	return true
}

// InspectOneSession writes one synthetic session into the stores and reports
// what they then hold.
func (l *FirstRunLifecycle) InspectOneSession(sessionID string, seed SessionSeed) (SessionInspection, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out SessionInspection
	if err := l.require("inspect", StageEnabled); err != nil {
		return out, err
	}
	if err := fpCheckMarkers(l.opts.CustomMarkers); err != nil {
		return out, err
	}
	if !fpValidSession(sessionID) || len(fpFind([]byte(sessionID), l.opts.CustomMarkers)) > 0 {
		return out, ErrInvalidSession
	}
	name := "session-" + sessionID
	for _, w := range []struct{ dir, body string }{
		{l.roots.Cache, seed.Cache},
		{l.roots.Export, seed.Export},
		{l.roots.Graph, seed.Graph},
		{l.roots.Metadata, seed.Metadata},
		{l.roots.Transcript, seed.Transcript},
	} {
		b := []byte(w.body)
		if l.opts.RedactOnWrite {
			b = fpRedact(b, fpFind(b, l.opts.CustomMarkers))
		}
		if err := fpWrite(w.dir, name, b); err != nil {
			return out, err
		}
	}
	rep, err := MeasureFootprint(l.roots)
	if err != nil {
		return out, err
	}
	hits, err := ScanMarkers(l.roots, l.opts.CustomMarkers)
	if err != nil {
		return out, err
	}
	l.stage = StageInspected
	return SessionInspection{SessionID: sessionID, Footprint: rep, Markers: hits}, nil
}

// Detach stops session writes. The data stays until Delete.
func (l *FirstRunLifecycle) Detach() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.require("detach", StageInspected); err != nil {
		return err
	}
	if err := fpWrite(l.roots.Metadata, "lifecycle.state", []byte(StageDetached+"\n")); err != nil {
		return err
	}
	l.stage = StageDetached
	return nil
}

// Delete removes everything in the stores, and the directories Enable made. A
// link is unlinked; what it points to is left alone. After an error the
// lifecycle is still detached and Delete may be tried again.
func (l *FirstRunLifecycle) Delete() (PurgeReport, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var rep PurgeReport
	if err := l.require("delete", StageDetached); err != nil {
		return rep, err
	}
	if err := fpCheckRoots(l.roots, true); err != nil {
		return rep, err
	}
	var failed []error
	for _, s := range l.roots.stores() {
		removed, err := l.purge(s)
		rep.Removed = append(rep.Removed, removed)
		if err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", s.category, err))
		}
	}
	remaining, err := MeasureFootprint(l.roots)
	if err != nil {
		failed = append(failed, err)
	}
	rep.Remaining = remaining
	rep.Complete = len(failed) == 0 && remaining.TotalFiles == 0 && remaining.TotalBytes == 0 &&
		remaining.TotalSkippedSymlinks == 0 && remaining.TotalUnreadable == 0
	if !rep.Complete {
		return rep, errors.Join(append(failed, ErrPurgeIncomplete)...)
	}
	l.stage = StageDeleted
	return rep, nil
}

func (l *FirstRunLifecycle) purge(s fpStore) (CategoryPurge, error) {
	out := CategoryPurge{Category: s.category}
	info, err := os.Lstat(s.root)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil || !info.IsDir() {
		return out, fmt.Errorf("%w: root is no longer a directory", ErrInvalidRoots)
	}
	entries, err := os.ReadDir(s.root)
	if err != nil {
		return out, err
	}
	if len(entries) > 0 && !fpOwned(s.root) {
		return out, ErrRootNotEmpty
	}
	before := fpList(s.root)
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return out, err
	}
	var failed []error
	// The ownership marker goes last, so that a partial purge can be retried.
	slices.SortStableFunc(entries, func(a, b fs.DirEntry) int {
		return cmp.Compare(fpBool(a.Name() == fpOwnerMarker), fpBool(b.Name() == fpOwnerMarker))
	})
	for _, e := range entries {
		if e.Name() == fpOwnerMarker && len(failed) > 0 {
			break
		}
		if err := root.RemoveAll(e.Name()); err != nil {
			failed = append(failed, err)
		}
	}
	failed = append(failed, root.Close())
	after := fpList(s.root)
	out.Files = len(before.files) - len(after.files)
	out.SymlinksUnlinked = before.symlinks - after.symlinks
	for _, f := range before.files {
		out.Bytes += f.size
	}
	for _, f := range after.files {
		out.Bytes -= f.size
	}
	if err := errors.Join(failed...); err != nil {
		return out, err
	}
	if l.made[s.category] {
		return out, os.Remove(s.root)
	}
	return out, nil
}

func fpBool(b bool) int {
	if b {
		return 1
	}
	return 0
}

// LifecycleVerification is the evidence of one complete first run.
