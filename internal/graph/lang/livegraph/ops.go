package livegraph

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func (t *Tracker) deadline() time.Time { return t.now().Add(t.limits.MaxScanDuration) }

func (t *Tracker) expired(deadline time.Time) bool {
	if !t.now().After(deadline) {
		return false
	}
	t.addGap(GapMaxScanDuration, ".", fmt.Sprintf("scan exceeded %s", t.limits.MaxScanDuration))
	return true
}

func (t *Tracker) addGap(code, scope, detail string) {
	t.incomplete = true
	g := Gap{Code: code, Scope: scope, Detail: detail}
	if !t.gaps[g] && len(t.gaps) >= maxGaps {
		g = Gap{Code: GapHistoryTruncated, Scope: ".", Detail: "further gaps were not kept"}
	}
	t.gaps[g] = true
}

func (t *Tracker) record(evt ChangeEvent) {
	if len(t.events) >= maxEvents {
		t.events = slices.Delete(t.events, 0, 1)
		t.addGap(GapHistoryTruncated, ".", "older events were not kept")
	}
	t.events = append(t.events, evt)
}

// refuse records a path that leaves the root.
func (t *Tracker) refuse(p string) {
	t.record(ChangeEvent{Kind: BoundaryViolation, Path: p, Reason: boundaryDetail, ObservedAt: t.now()})
	t.addGap(GapIncompleteSource, p, boundaryDetail)
}

func within(root, p string) (string, bool) {
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// confine turns p into a slash-separated path relative to the root, with the
// symlinks of its directories resolved. It reports false, with the cleaned p,
// when p or anything p passes through leaves the root.
func (t *Tracker) confine(p string) (string, bool) {
	clean := filepath.Clean(p)
	abs := clean
	if !filepath.IsAbs(clean) {
		abs = filepath.Join(t.root, clean)
	}
	rel, ok := within(t.root, abs)
	if !ok {
		rel, ok = within(t.alias, abs)
	}
	if !ok || rel == "." {
		return clean, false
	}
	parts := strings.Split(rel, "/")
	cur := t.root
	for i, part := range parts {
		next := filepath.Join(cur, part)
		info, err := os.Lstat(next)
		if err != nil {
			// What does not exist cannot be a link. Reading decides the rest.
			cur = filepath.Join(append([]string{cur}, parts[i:]...)...)
			break
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			target, err := filepath.EvalSymlinks(next)
			if err != nil {
				return clean, false
			}
			if _, ok := within(t.root, target); !ok {
				return clean, false
			}
			if i < len(parts)-1 {
				next = target
			}
		}
		cur = next
	}
	out, ok := within(t.root, cur)
	if !ok {
		return clean, false
	}
	return out, true
}

func skippedDir(name string) bool {
	return name == ".git" || name == "node_modules" || name == "vendor"
}

func inSkippedDir(rel string) bool {
	return slices.ContainsFunc(strings.Split(rel, "/"), skippedDir)
}

func (t *Tracker) abs(rel string) string { return filepath.Join(t.root, filepath.FromSlash(rel)) }

// caseOnly reports a rename that changed only letter case on a filesystem that
// folds it, where the old name still finds the file.
func (t *Tracker) caseOnly(oldRel, rel string) bool {
	if oldRel == rel || !strings.EqualFold(oldRel, rel) {
		return false
	}
	a, errA := os.Lstat(t.abs(oldRel))
	b, errB := os.Lstat(t.abs(rel))
	return errA == nil && errB == nil && os.SameFile(a, b)
}

// drop forgets rel and everything under it.
func (t *Tracker) drop(rel string) {
	prefix := rel + "/"
	delete(t.files, rel)
	for p := range t.files {
		if strings.HasPrefix(p, prefix) {
			delete(t.files, p)
		}
	}
	for d := range t.dirs {
		if d != "." && (d == rel || strings.HasPrefix(d, prefix)) {
			if _, err := os.Lstat(t.abs(d)); err != nil {
				delete(t.dirs, d)
			}
		}
	}
}

// admitDirs counts the directories down to dir against MaxDirs.
func (t *Tracker) admitDirs(dir string) bool {
	var fresh []string
	for d := dir; ; d = path.Dir(d) {
		if !t.dirs[d] {
			fresh = append(fresh, d)
		}
		if d == "." {
			break
		}
	}
	if len(t.dirs)+len(fresh) > t.limits.MaxDirs {
		t.addGap(GapMaxDirs, dir, fmt.Sprintf("more than %d directories", t.limits.MaxDirs))
		return false
	}
	for _, d := range fresh {
		t.dirs[d] = true
	}
	return true
}

// resync makes the graph of rel agree with the disk.
func (t *Tracker) resync(rel string, mustExist bool, deadline time.Time) {
	t.drop(rel)
	if inSkippedDir(rel) {
		return
	}
	info, err := os.Lstat(t.abs(rel))
	switch {
	case err != nil && os.IsNotExist(err):
		if mustExist {
			t.addGap(GapUnreadableScope, rel, "changed file is missing")
		}
	case err != nil:
		t.addGap(GapUnreadableScope, rel, "path cannot be examined")
	case info.IsDir():
		t.scan(rel, deadline)
	case info.Mode().IsRegular():
		if t.admitDirs(path.Dir(rel)) {
			t.index(rel, info)
		}
	}
}

func (t *Tracker) scan(dir string, deadline time.Time) {
	if t.expired(deadline) || !t.admitDirs(dir) {
		return
	}
	entries, err := os.ReadDir(t.abs(dir)) // sorted by name
	if err != nil {
		t.addGap(GapUnreadableScope, dir, "directory cannot be read")
		t.record(ChangeEvent{Kind: UnreadableScope, Path: dir, ObservedAt: t.now()})
	}
	for _, e := range entries {
		if t.expired(deadline) {
			return
		}
		rel := path.Join(dir, e.Name())
		switch {
		case e.Type()&fs.ModeSymlink != 0:
			// A link is never followed: its target, if inside, is indexed
			// under its own path.
			target, err := filepath.EvalSymlinks(t.abs(rel))
			if err != nil {
				t.addGap(GapUnreadableScope, rel, "symlink cannot be resolved")
			} else if _, ok := within(t.root, target); !ok {
				t.refuse(rel)
			}
		case e.IsDir():
			if !skippedDir(e.Name()) {
				t.scan(rel, deadline)
			}
		case e.Type().IsRegular():
			info, err := e.Info()
			if err != nil {
				t.addGap(GapUnreadableScope, rel, "file cannot be examined")
				continue
			}
			t.index(rel, info)
		}
	}
}

func language(rel string) string {
	switch path.Ext(rel) {
	case ".go":
		return "go"
	case ".py":
		return "python"
	case ".ts", ".tsx":
		return "typescript"
	case ".js", ".jsx":
		return "javascript"
	}
	return ""
}

// read returns the content of the regular file rel, within MaxFileBytes.
func (t *Tracker) read(rel string, seen fs.FileInfo) ([]byte, bool) {
	f, err := os.Open(t.abs(rel))
	if err != nil {
		t.unreadable(rel)
		return nil, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, seen) {
		t.unreadable(rel)
		return nil, false
	}
	src, err := io.ReadAll(io.LimitReader(f, t.limits.MaxFileBytes+1))
	if err != nil {
		t.unreadable(rel)
		return nil, false
	}
	if int64(len(src)) > t.limits.MaxFileBytes {
		t.addGap(GapMaxFileBytes, rel, fmt.Sprintf("file is larger than %d bytes", t.limits.MaxFileBytes))
		return nil, false
	}
	return src, true
}

func (t *Tracker) unreadable(rel string) {
	t.addGap(GapUnreadableScope, rel, "file cannot be read")
	t.record(ChangeEvent{Kind: UnreadableScope, Path: rel, ObservedAt: t.now()})
}

// index parses rel into the graph if it is a source file.
func (t *Tracker) index(rel string, info fs.FileInfo) {
	lang := language(rel)
	if lang == "" {
		return
	}
	src, ok := t.read(rel, info)
	if !ok {
		return
	}
	sum := sha256.Sum256(src)
	fg := FileGraph{Path: rel, Language: lang, Digest: hex.EncodeToString(sum[:]), GeneratedFrom: generatedFrom(src)}
	switch lang {
	case "go":
		if err := parseGo(&fg, src); err != nil {
			t.addGap(GapParseError, rel, "go source does not parse")
		}
	case "python":
		parsePython(&fg, src)
	default:
		parseScript(&fg, src, strings.HasSuffix(rel, "x"))
	}
	slices.SortFunc(fg.References, compareEdge)
	fg.References = slices.Compact(fg.References)
	slices.SortFunc(fg.Definitions, func(a, b Definition) int {
		return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Name, b.Name), cmp.Compare(a.Kind, b.Kind))
	})
	slices.SortFunc(fg.CallSites, compareCall)
	fg.CallSites = slices.Compact(fg.CallSites)
	t.files[rel] = fg
}

// generatedFrom is the source a "Code generated" header names.
func generatedFrom(src []byte) string {
	head := src[:min(len(src), 1024)]
	if !bytes.Contains(head, []byte("Code generated")) {
		return ""
	}
	_, after, ok := strings.Cut(string(head), "source: ")
	if !ok {
		return ""
	}
	line, _, _ := strings.Cut(after, "\n")
	return strings.TrimSpace(line)
}

// applyGenerated re-reads an edited generator input and its outputs. With no
// outputs named, they are the files whose header names the input.
func (t *Tracker) applyGenerated(rel string, outs []string, deadline time.Time) {
	if rel == "" {
		return
	}
	if len(outs) == 0 {
		for p, f := range t.files {
			if f.GeneratedFrom == rel {
				outs = append(outs, p)
			}
		}
	}
	slices.Sort(outs)
	t.resync(rel, true, deadline)
	for _, out := range slices.Compact(outs) {
		info, err := os.Lstat(t.abs(out))
		if err == nil && info.Mode().IsRegular() {
			var f *os.File
			if f, err = os.Open(t.abs(out)); err == nil {
				err = f.Close()
			}
		}
		if err != nil || !info.Mode().IsRegular() {
			t.drop(out)
			t.addGap(GapStaleGeneratedOutput, out, "expected generated output is missing or unreadable")
			continue
		}
		t.resync(out, true, deadline)
	}
}

func (t *Tracker) snapshot() Snapshot {
	s := Snapshot{
		Root: t.root, Revision: t.revision, Incomplete: t.incomplete,
		Events: slices.Clone(t.events), UniqueCallers: map[string][]string{},
	}
	for i := range s.Events {
		s.Events[i].GeneratedOutputs = slices.Clone(s.Events[i].GeneratedOutputs)
	}
	for g := range t.gaps {
		s.Gaps = append(s.Gaps, g)
	}
	slices.SortFunc(s.Gaps, compareGap)
	paths := make([]string, 0, len(t.files))
	for p := range t.files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		f := t.files[p]
		f.References = slices.Clone(f.References)
		f.Definitions = slices.Clone(f.Definitions)
		f.CallSites = slices.Clone(f.CallSites)
		s.Files = append(s.Files, f)
		s.References = append(s.References, f.References...)
		s.CallSites = append(s.CallSites, f.CallSites...)
		for _, c := range f.CallSites {
			s.UniqueCallers[c.Callee] = append(s.UniqueCallers[c.Callee], c.Caller)
		}
	}
	for callee, callers := range s.UniqueCallers {
		slices.Sort(callers)
		s.UniqueCallers[callee] = slices.Compact(callers)
	}

	h := sha256.New()
	fmt.Fprintf(h, "%q %t\n", s.Revision, s.Incomplete)
	for _, g := range s.Gaps {
		fmt.Fprintf(h, "g %q %q %q\n", g.Code, g.Scope, g.Detail)
	}
	for _, f := range s.Files {
		fmt.Fprintf(h, "f %q %s\n", f.Path, f.Digest)
	}
	for _, e := range s.References {
		fmt.Fprintf(h, "r %q %q %q\n", e.FromFile, e.ToTarget, e.Kind)
	}
	for _, c := range s.CallSites {
		fmt.Fprintf(h, "c %q %d %q %q\n", c.File, c.Line, c.Caller, c.Callee)
	}
	s.ContentHash = hex.EncodeToString(h.Sum(nil))
	return s
}
