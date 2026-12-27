package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/internal/graph"
	"github.com/altrace-ai/rashomon/internal/graph/index"
	"github.com/altrace-ai/rashomon/internal/lanes"
	"github.com/altrace-ai/rashomon/internal/regfile"
	"github.com/altrace-ai/rashomon/internal/store"
)

// lanesUsage is the usage screen's lanes entry.
const lanesUsage = `  rashomon lanes [--json] [DIR]
                               the sessions recorded in the last 30 minutes in
                               DIR's repository, its worktrees among them:
                               each one's branch, the files it wrote and its
                               failing checks, then the files two of them
                               wrote and, with a graph index of the commit
                               checked out in DIR's work tree, the files of one
                               that use the other's; writes nothing
  rashomon lanes check PATH... -- PATH...
                               whether two sets of files collide: exit 0
                               disjoint (as far as the index reads), 3 the
                               same file or a dependent one, 4 not known

`

// verbStatus is a verb's answer that is its exit status: it has printed what
// it has to say.
type verbStatus int

func (s verbStatus) Error() string { return "exit status " + strconv.Itoa(int(s)) }

// The statuses of `lanes check` past 0, disjoint. 2 is none of them: this
// program never exits with it (main.go), so a usage error is 1.
const (
	statusCollide  verbStatus = 3
	statusNotKnown verbStatus = 4
)

// runVerb is guarded for a verb of verbNamed, which may end with a status of
// its own and nothing more to say.
func runVerb(stderr io.Writer, fn func() error) int {
	var status verbStatus
	code := guarded(stderr, func() error {
		if err := fn(); !errors.As(err, &status) {
			return err
		}
		return nil
	})
	return cmp.Or(int(status), code)
}

// lanesSchema names the shape of `lanes --json`.
const lanesSchema = "lanes/1"

// lanesDoc is `lanes --json`. A list whose complete key is false may be short
// of an entry, for the reasons its not_known key gives.
type lanesDoc struct {
	Schema             string          `json:"schema"`
	AtMS               int64           `json:"at_unix_ms"`
	Worktree           string          `json:"worktree"`
	Lanes              []lanes.Lane    `json:"lanes"`
	Overlaps           []lanes.Overlap `json:"overlaps"`
	OverlapsComplete   bool            `json:"overlaps_complete"`
	OverlapsNotKnown   []string        `json:"overlaps_not_known"`
	Dependents         []laneDependent `json:"dependents"`
	DependentsComplete bool            `json:"dependents_complete"`
	DependentsNotKnown []string        `json:"dependents_not_known"`
}

// laneDependent is a written file that uses what another written file
// declares, each with the sessions that wrote it, latest write first.
type laneDependent struct {
	Path           string   `json:"path"`
	Sessions       []string `json:"sessions"`
	UsedBy         string   `json:"used_by"`
	UsedBySessions []string `json:"used_by_sessions"`
}

// cmdLanes is `rashomon lanes [--json] [DIR]` and `lanes check`. It reads the
// store, the git directory and the index, and writes nothing.
func cmdLanes(args []string, stdout io.Writer) error {
	if len(args) > 0 && args[0] == "check" {
		return lanesCheck(args[1:], stdout)
	}
	asJSON, dirs := false, []string(nil)
	for _, a := range args {
		switch {
		case a == "--json":
			asJSON = true
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("unknown argument %q", a)
		default:
			dirs = append(dirs, a)
		}
	}
	dir, err := oneDir("lanes", dirs)
	if err != nil {
		return err
	}
	// A mistyped DIR would read as the repository above it.
	if _, ok := briefRoot(dir); !ok {
		return fmt.Errorf("%q is not a directory this process can read", dir)
	}
	st, err := openStoreForRead()
	if err != nil && !errors.Is(err, store.ErrNoStore) {
		return err
	}
	now := time.Now()
	v, err := lanes.Gather(st, dir, now)
	if err != nil {
		return err
	}
	doc := lanesDocOf(v, now)
	if asJSON {
		return printLanesJSON(stdout, doc)
	}
	_, err = io.WriteString(stdout, lanesText(doc, st != nil, now))
	return err
}

// lanesDocOf is the view with its overlaps and dependents.
func lanesDocOf(v lanes.View, now time.Time) lanesDoc {
	doc := lanesDoc{Schema: lanesSchema, AtMS: now.UnixMilli(), Worktree: v.Worktree, Lanes: v.Lanes,
		Overlaps: lanes.Overlaps(v.Lanes), OverlapsNotKnown: []string{}}
	for _, h := range v.Holes() {
		why := h.Why
		if h.Session != "" {
			why = "session " + shortSession(h.Session) + ": " + why
		}
		doc.OverlapsNotKnown = append(doc.OverlapsNotKnown, why)
	}
	doc.OverlapsComplete = len(doc.OverlapsNotKnown) == 0
	var unread []string
	doc.Dependents, unread = laneDependents(v)
	doc.DependentsNotKnown = append(slices.Clone(doc.OverlapsNotKnown), unread...)
	doc.DependentsComplete = len(doc.DependentsNotKnown) == 0
	return doc
}

// laneDependents is the depth-1 uses between the files the lanes wrote, and
// why the list may be short of one. No index is asked for until two lanes
// have written a file.
func laneDependents(v lanes.View) (found []laneDependent, unread []string) {
	found = []laneDependent{}
	wrote, all := 0, map[string]string{}
	for _, l := range v.Lanes {
		if len(l.Files) > 0 {
			wrote++
		}
	}
	if wrote < 2 {
		return found, nil
	}
	ix, why := checkoutIndex(v.Worktree)
	if why != "" {
		return found, []string{why}
	}
	for _, l := range v.Lanes {
		for _, f := range l.Files {
			addDigest(all, f.Worktree, f.Path)
		}
	}
	paths, sessions := slices.Sorted(maps.Keys(all)), lanes.FileSessions(v.Lanes)
	for _, d := range ix.Between(paths, paths) {
		of, by := sessions[d.Declares], sessions[d.UsedBy]
		// One session on both sides and no other is set against nobody.
		if len(of) > 1 || len(by) > 1 || of[0] != by[0] {
			found = append(found, laneDependent{d.Declares, of, d.UsedBy, by})
		}
	}
	return found, unreadWords(ix.Unread(all))
}

// checkoutIndex is the graph index of the work tree at root, of the commit
// checked out there, or why there is none to read.
func checkoutIndex(root string) (lanes.Index, string) {
	if graph.FindIndex(root) != root {
		return lanes.Index{}, "no graph index of this checkout (rashomon graph index builds one)"
	}
	s, h, err := graph.LoadFile(root)
	if err != nil {
		return lanes.Index{}, "the graph index could not be read"
	}
	if commit, err := headCommit(root); err != nil || commit != h.Rev.Commit {
		return lanes.Index{}, "the graph index is of another commit"
	}
	return lanes.Index{Graph: s, Header: h, Uses: index.Wire().Uses()}, ""
}

// addDigest sets files[path] to the digest of the file's bytes in worktree
// now, "" where they cannot be read or two work trees hold different ones.
func addDigest(files map[string]string, worktree, path string) {
	now := ""
	if b, err := regfile.ReadCapped(filepath.Join(worktree, filepath.FromSlash(path)), impactFileMax); err == nil {
		now = graph.ContentDigest(b)
	}
	if was, ok := files[path]; ok && was != now {
		now = ""
	}
	files[path] = now
}

// unreadWords says what the index did not read, a line for each cause.
func unreadWords(u lanes.Unread) []string {
	var out []string
	say := func(head string, files []string) {
		if len(files) == 0 {
			return
		}
		named := make([]string, 0, 4)
		for _, f := range files[:min(len(files), 3)] {
			named = append(named, shown(f))
		}
		if more := len(files) - len(named); more > 0 {
			named = append(named, strconv.Itoa(more)+" more")
		}
		out = append(out, counted(len(files), "file")+" "+head+": "+strings.Join(named, ", "))
	}
	say("not in the index", u.Absent)
	say("changed since the index read, or unreadable", u.Changed)
	for _, g := range u.Gaps {
		out = append(out, "not read: "+gapWords(g))
	}
	return out
}

// errLanesCheck is `lanes check`'s usage.
var errLanesCheck = errors.New("lanes check takes PATH... -- PATH...")

// checkSet is one side of `lanes check`: the paths in the repository.
func checkSet(args []string, cwd string, at lanes.At, files map[string]string) ([]string, error) {
	var out []string
	for _, a := range args {
		// A flag this does not know is no file: ./-name names one.
		if strings.HasPrefix(a, "-") {
			return nil, fmt.Errorf("unknown argument %q", a)
		}
		p := a
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
		if info, err := os.Stat(p); err == nil && info.IsDir() {
			return nil, fmt.Errorf("lanes check takes files, and %q is a directory", a)
		}
		worktree, rel, ok := at(p)
		if !ok {
			return nil, fmt.Errorf("lanes check: %q is not a file of this repository", a)
		}
		addDigest(files, worktree, rel)
		out = append(out, rel)
	}
	return out, nil
}

// lanesCheck is `rashomon lanes check PATH... -- PATH...`: the same file in
// both sets, else a depth-1 use between them, else what the index did not
// read, and only with none of those, disjoint as far as it reads.
func lanesCheck(args []string, stdout io.Writer) error {
	cut := slices.Index(args, "--")
	if cut < 1 || cut == len(args)-1 || slices.Contains(args[cut+1:], "--") {
		return errLanesCheck
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	at, root, ok := lanes.Locator(cwd)
	if !ok {
		return fmt.Errorf("%q is in no git repository", cwd)
	}
	files := map[string]string{}
	a, err := checkSet(args[:cut], cwd, at, files)
	if err != nil {
		return err
	}
	b, err := checkSet(args[cut+1:], cwd, at, files)
	if err != nil {
		return err
	}
	var same []string
	for _, p := range a {
		if slices.Contains(b, p) && !slices.Contains(same, p) {
			same = append(same, p)
		}
	}
	var uses []lanes.Dependency
	var unread []string
	if ix, why := checkoutIndex(root); why != "" {
		unread = []string{why}
	} else {
		uses, unread = ix.Between(a, b), unreadWords(ix.Unread(files))
	}
	text, status := checkText(same, uses, unread)
	if _, err := io.WriteString(stdout, text); err != nil {
		return err
	}
	if status != 0 {
		return status
	}
	return nil
}
