package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// The caps of one impact answer: how many symbols of a name are answered,
// how many rows a list prints and how many files a summary names, and how much
// of a file is read to compare its digest with the index's.
const (
	impactSymbols = 4
	impactRows    = 25
	impactFiles   = 8
	impactFileMax = 8 << 20
)

// impactView is the index as one impact call reads it.
type impactView struct {
	s    graph.View
	hdr  graph.Header
	rev  graph.Rev
	root string
	rel  func(string) string // a root-relative path as the caller opens it
}

// impactLines are the lines of a file asked about, both 0 for all of it.
type impactLines struct{ from, to int }

// loadImpactView is the index impact reads for abs: the project's binary index
// opened for the few lookups an answer takes (openRidxOf), and else whatever
// loadGraph opens. One found above the project served is refused as index
// refuses it.
func (m *mcpServer) loadImpactView(abs string) (graph.View, graph.Header, string, error) {
	root := graph.FindIndex(abs)
	if root == "" {
		return m.loadGraph(abs)
	}
	if !m.pushed && !m.serves(baseline.Resolve(root)) {
		return nil, graph.Header{}, "", errors.New(mcpIndexAbove)
	}
	if hdr, err := graph.ReadIndexHeader(filepath.Join(root, filepath.FromSlash(graph.GraphFile))); err == nil {
		if rv, ok := openRidxOf(root, hdr); ok {
			return rv, hdr, root, nil
		}
	}
	return m.loadGraph(abs)
}

// impact is who depends on a file, a package or a symbol, or on the symbols
// that lines of a file declare.
func (m *mcpServer) impact(raw json.RawMessage) (mcpAnswer, error) {
	var in struct {
		Dir       string `json:"dir"`
		Target    string `json:"target"`
		StartLine int    `json:"start_line"`
		EndLine   int    `json:"end_line"`
	}
	if err := mcpArgs(raw, &in); err != nil {
		return mcpAnswer{}, err
	}
	abs, _, err := m.at(in.Dir)
	if err != nil {
		return mcpAnswer{}, err
	}
	a := mcpAnswer{dir: abs}
	target := strings.TrimSpace(in.Target)
	if target == "" {
		return a, errors.New("target names nothing: give a path or a symbol's name")
	}
	switch {
	case in.StartLine < 0 || in.EndLine < 0:
		return a, errors.New("start_line and end_line count from 1")
	case in.StartLine > 0 && in.EndLine > 0 && in.EndLine < in.StartLine:
		return a, fmt.Errorf("end_line %d is before start_line %d", in.EndLine, in.StartLine)
	}
	s, h, root, err := m.loadImpactView(abs)
	if err != nil {
		return a, err
	}
	if s != m.autoStore {
		defer graph.CloseView(s) //nolint:errcheck // read only
	}
	v := impactView{s: s, hdr: h, rev: graph.RevCommit(h.Rev.Commit), root: root, rel: relTo(abs, root)}
	var at impactLines
	if in.StartLine > 0 || in.EndLine > 0 {
		at = impactLines{max(1, in.StartLine), in.EndLine}
		if at.to == 0 {
			at.to = math.MaxInt
		}
	}
	var b strings.Builder
	files, ok := v.path(&b, abs, target, at)
	if !ok {
		if files, ok = v.symbols(&b, target); ok && at.from > 0 {
			b.WriteString("start_line and end_line pick lines of a file, and the target is a symbol, so they were not used\n")
		}
	}
	if !ok {
		files, ok = v.contractOrTable(&b, target)
	}
	if err := graph.ViewErr(s); err != nil {
		return a, errBadSavedIndex{err} // what was read before it broke is not an answer
	}
	if !ok {
		return a, fmt.Errorf("%q is no file, package or symbol in the index (at commit %s); it may be new since, or not indexed",
			target, shown(h.Rev.Commit))
	}
	v.basis(&b, h.Rev.Commit, files)
	a.text = strings.TrimSuffix(b.String(), "\n")
	return a, nil
}

// path answers a target that is an indexed file or package: by its node id,
// file:PATH or unit:LANG:PATH as `rashomon graph impact` prints one, else as a
// path tried from dir and then from the index's root, an absolute one as it is
// spelled and then with its links resolved. It gives the files it read about.
func (v impactView) path(b *strings.Builder, dir, target string, at impactLines) ([]string, bool) {
	if rel, ok := strings.CutPrefix(target, "file:"); ok {
		if _, ok := v.s.Node(graph.FileID(rel), v.rev); ok {
			return v.file(b, rel, at), true
		}
	}
	if n, ok := v.s.Node(graph.ID(target), v.rev); ok && n.Kind == "unit" {
		return v.unit(b, n.ID), true
	}
	for i, from := range []string{dir, v.root} {
		p, root := target, v.root
		switch {
		case !filepath.IsAbs(p):
			p = filepath.Join(from, filepath.FromSlash(p))
		case i > 0:
			p, root = realDir(p), baseline.Resolve(root)
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		rel = filepath.ToSlash(rel)
		if _, ok := v.s.Node(graph.FileID(rel), v.rev); ok {
			return v.file(b, rel, at), true
		}
		if uid, ok := v.findUnitByPath(rel); ok {
			return v.unit(b, uid), true
		}
	}
	return nil, false
}

func (v impactView) findUnitByPath(rel string) (graph.ID, bool) {
	if rr, ok := v.s.(*graph.RidxReader); ok {
		want := []byte(rel)
		var found graph.ID
		rr.ForEachIDWithPrefix(v.rev, "unit:", func(raw []byte) bool {
			// raw has prefix "unit:<lang>:<path>"
			rest := raw[len("unit:"):]
			if sep := bytes.IndexByte(rest, ':'); sep >= 0 && bytes.Equal(rest[sep+1:], want) {
				found = graph.ID(raw)
				return false
			}
			return true
		})
		return found, found != ""
	}
	for _, n := range v.s.Nodes(v.rev) {
		if n.Kind == "unit" && unitPath(n.ID) == rel {
			return n.ID, true
		}
	}
	return "", false
}

// file is path's answer for the indexed file at rel, or for the symbols the
// lines asked about declare. An importer of the file is not one of a symbol in
// it, so the lines' answer lists none.
func (v impactView) file(b *strings.Builder, rel string, at impactLines) []string {
	if at.from > 0 {
		lines := fmt.Sprintf("from line %d", at.from)
		if at.to < math.MaxInt {
			lines = fmt.Sprintf("lines %d to %d", at.from, at.to)
		}
		syms := v.declaredOn(rel, at)
		if len(syms) == 0 {
			fmt.Fprintf(b, "%s, %s: no symbol in the index is declared there\n", shown(v.rel(rel)), lines)
			return []string{rel}
		}
		names := make([]string, 0, impactRows)
		for _, id := range syms[:min(len(syms), impactRows)] {
			_, q := symName(id)
			names = append(names, shown(q))
		}
		if more := len(syms) - len(names); more > 0 {
			names = append(names, fmt.Sprintf("and %d more", more))
		}
		fmt.Fprintf(b, "%s, %s (declares %s), from outside the file:\n", shown(v.rel(rel)), lines, strings.Join(names, ", "))
		v.dependents(b, syms, nil, func(id graph.ID) bool { return v.fileOf(id) != rel })
		return []string{rel}
	}
	unit := unitOf(v.s, v.rev, graph.FileID(rel))
	fmt.Fprintf(b, "%s (file of package %s), from outside the file:\n", shown(v.rel(rel)), shown(unitPath(unit)))
	v.uses(b, []string{rel}, []graph.ID{unit})
	return []string{rel}
}

// declaredOn is the symbols of the index that rel declares on the lines asked
// about: as the file reads now, since those are the lines the caller sees, and
// as the index read it where the file does not parse or is not there.
func (v impactView) declaredOn(rel string, at impactLines) []graph.ID {
	var spans []blastSym
	if fs.ValidPath(rel) && filepath.IsLocal(filepath.FromSlash(rel)) {
		if cur, err := regfile.ReadCapped(filepath.Join(v.root, filepath.FromSlash(rel)), impactFileMax); err == nil {
			if r, claimed, err := index.Wire().Claim(v.root, rel); claimed && err == nil {
				spans = symbolSpans(v.s, v.rev, r, rel, cur)
			}
		}
	}
	if len(spans) == 0 {
		for _, e := range v.s.Out(graph.FileID(rel), v.rev, graph.Declares) {
			n, ok := v.s.Node(e.Dst, v.rev)
			if kind, _ := symName(e.Dst); !ok || kind == "" || kind == "mod" {
				continue
			}
			s := blastSym{id: e.Dst}
			s.start, _ = strconv.Atoi(n.Attrs["line"])
			s.end, _ = strconv.Atoi(n.Attrs["end"])
			if s.start > 0 {
				spans = append(spans, s)
			}
		}
		closeSpans(spans, math.MaxInt)
	}
	var out []graph.ID
	for _, s := range spans {
		if s.overlaps(at.from, at.to) && v.s.HasNode(s.id) {
			out = append(out, s.id)
		}
	}
	return out
}

// unit is path's answer for the package id, and its files.
func (v impactView) unit(b *strings.Builder, id graph.ID) []string {
	var files []string
	for _, e := range v.s.Out(id, v.rev, graph.Contains) {
		if f, ok := strings.CutPrefix(string(e.Dst), "file:"); ok {
			files = append(files, f)
		}
	}
	fmt.Fprintf(b, "%s (package, %s), from outside the package:\n", shown(v.rel(unitPath(id))), counted(len(files), "file"))
	v.uses(b, files, []graph.ID{id})
	return files
}

// contractOrTable answers the node id of a contract or a table, in the words
// of `rashomon graph impact` less its last line, which says what basis says
// next. It gives the files its direct dependents are in.
func (v impactView) contractOrTable(b *strings.Builder, target string) ([]string, bool) {
	if !strings.HasPrefix(target, "tbl:") && !strings.HasPrefix(target, "contract:") {
		return nil, false
	}
	g := readGraph{impactView: v, from: "the index at commit " + shown(v.hdr.Rev.Commit)}
	blast, err := g.impact(target)
	if err != nil {
		return nil, false
	}
	b.WriteString(strings.TrimSuffix(string(g.impactText(blast)), "from "+g.from+"\n"))
	var files []string
	for _, d := range blast.Direct {
		if f, ok := strings.CutPrefix(string(d.File), "file:"); ok {
			files = append(files, f)
		}
	}
	return files, true
}

// uses lists the callers of every symbol the files declare and the importers
// of the units and of the modules the files declare, each from a file that is
// not one of them. An import ends at the package in one language and at the
// file's own module in another.
func (v impactView) uses(b *strings.Builder, files []string, units []graph.ID) {
	slices.Sort(files) // searched once for every edge, of which an index may hold a million
	var syms []graph.ID
	imported := slices.Clone(units)
	for _, f := range files {
		for _, e := range v.s.Out(graph.FileID(f), v.rev, graph.Declares) {
			syms = append(syms, e.Dst)
			if kind, _ := symName(e.Dst); kind == "mod" {
				imported = append(imported, e.Dst)
			}
		}
	}
	outside := func(id graph.ID) bool { _, in := slices.BinarySearch(files, v.fileOf(id)); return !in }
	v.dependents(b, syms, imported, outside)
}

// dependents lists the callers of syms, who inherits from or implements one,
// and the importers of imported where the answer has any to list, and then sums
// up the files those and the references to syms are in: the ones outside tests,
// and the tests.
func (v impactView) dependents(b *strings.Builder, syms, imported []graph.ID, outside func(graph.ID) bool) {
	v.callers(b, syms, outside)
	v.inheritors(b, syms, outside)
	var all []graph.ID
	if len(imported) > 0 {
		importers := v.sources(imported, graph.Imports, outside)
		v.list(b, "package or module imported by", "", importers)
		all = importers
	}
	v.summary(b, syms, all, outside)
}

// inheritors lists who inherits from or implements any of syms, where any does.
func (v impactView) inheritors(b *strings.Builder, syms []graph.ID, keep func(graph.ID) bool) {
	subs := append(v.sources(syms, graph.Pred("inherits"), keep), v.sources(syms, graph.Pred("implements"), keep)...)
	if slices.Sort(subs); len(subs) > 0 {
		v.list(b, "inherited or implemented by", "", slices.Compact(subs))
	}
}

// summary is two lines on the files that depend on any of syms, or hold one of
// also: the ones outside tests, and the tests. With none it says nothing: the
// lists before it said so.
func (v impactView) summary(b *strings.Builder, syms, also []graph.ID, outside func(graph.ID) bool) {
	all := slices.Clone(also)
	for _, pred := range []graph.Pred{graph.Calls, graph.MayCall, graph.Pred("inherits"), graph.Pred("implements"), graph.References} {
		all = append(all, v.sources(syms, pred, outside)...)
	}
	var prod, tests []string
	for _, id := range all {
		switch f := v.fileOf(id); {
		case f == "":
		case isTestRelPath(f):
			tests = append(tests, f)
		default:
			prod = append(prod, f)
		}
	}
	if len(prod)+len(tests) == 0 {
		return
	}
	line := func(head string, files []string) {
		slices.Sort(files)
		files = slices.Compact(files)
		if len(files) == 0 {
			fmt.Fprintf(b, "%s: none in the index\n", head)
			return
		}
		named := make([]string, 0, impactFiles)
		for _, f := range files[:min(len(files), impactFiles)] {
			named = append(named, shown(v.rel(f)))
		}
		if more := len(files) - len(named); more > 0 {
			named = append(named, fmt.Sprintf("and %d more", more))
		}
		fmt.Fprintf(b, "%s (%s): %s\n", head, counted(len(files), "file"), strings.Join(named, ", "))
	}
	line("production dependents", prod)
	line("associated test files", tests)
}

// symbols answers a symbol's node id or its name: the ones whose id or whole
// qualified name it is, else the ones whose last part it is. On a binary
// index it scans sorted raw "sym:" IDs without materializing Node/Attrs maps.
func (v impactView) symbols(b *strings.Builder, name string) ([]string, bool) {
	var whole, part []graph.ID
	if rr, ok := v.s.(*graph.RidxReader); ok {
		nameB := []byte(name)
		dotB := []byte("." + name)
		colonsB := []byte("::" + name)
		var usrCands []graph.ID
		rr.ForEachIDWithPrefix(v.rev, "sym:", func(raw []byte) bool {
			qual := rawSymQualified(raw)
			if len(qual) == 0 {
				return true
			}
			switch {
			case bytes.Equal(raw, nameB) || bytes.Equal(qual, nameB):
				whole = append(whole, graph.ID(raw))
			case bytes.HasSuffix(qual, dotB) || bytes.HasSuffix(qual, colonsB):
				part = append(part, graph.ID(raw))
			case bytes.IndexByte(qual, '@') >= 0 && bytes.Contains(qual, nameB):
				usrCands = append(usrCands, graph.ID(raw))
			}
			return true
		})
		for _, id := range usrCands {
			if n, exists := rr.Node(id, v.rev); exists && n.Attrs["name"] == name {
				part = append(part, id)
			}
		}
	} else {
		for _, n := range v.s.Nodes(v.rev) {
			if n.Kind != "sym" {
				continue
			}
			switch _, q := symName(n.ID); {
			case string(n.ID) == name || q == name:
				whole = append(whole, n.ID)
			case n.Attrs["name"] == name || strings.HasSuffix(q, "."+name):
				part = append(part, n.ID)
			}
		}
	}
	found := whole
	if len(found) == 0 {
		found = part
	}
	slices.Sort(found)
	var files []string
	for _, id := range found[:min(len(found), impactSymbols)] {
		kind, q := symName(id)
		fmt.Fprintf(b, "%s (%s), %s\n", shown(q), shown(kind), v.place(id))
		v.callers(b, []graph.ID{id}, func(graph.ID) bool { return true })
		v.inheritors(b, []graph.ID{id}, func(graph.ID) bool { return true })
		own := v.fileOf(id)
		v.summary(b, []graph.ID{id}, nil, func(from graph.ID) bool { return v.fileOf(from) != own })
		files = append(files, own)
	}
	if more := len(found) - impactSymbols; more > 0 {
		fmt.Fprintf(b, "%d more of that name are not shown; a qualified name such as Type.Method picks one\n", more)
	}
	return files, len(found) > 0
}

// callers lists who calls any of syms, and apart from them who may. Files
// that can hold a call and were not read for one are named, and with them no
// caller found is "not known": an agent takes "none" as leave to delete.
func (v impactView) callers(b *strings.Builder, syms []graph.ID, keep func(graph.ID) bool) {
	sure := v.sources(syms, graph.Calls, keep)
	gaps := engine.CallGaps(v.s, v.hdr, v.rev, syms, index.Wire().Uses())
	if len(sure) == 0 && len(gaps) > 0 {
		b.WriteString("called by: not known\n")
	} else {
		v.list(b, "called by", "", sure)
	}
	for _, gap := range gaps {
		fmt.Fprintf(b, "  not read, so a caller there is not listed: %s\n", gapWords(gap))
	}
	may := v.sources(syms, graph.MayCall, func(id graph.ID) bool {
		_, certain := slices.BinarySearch(sure, id) // sources sorts it
		return !certain && keep(id)
	})
	if len(may) > 0 {
		v.list(b, "may be called by", " (not certain)", may)
	}
}

// sources is every node with a pred edge into one of ids, once, sorted.
func (v impactView) sources(ids []graph.ID, pred graph.Pred, keep func(graph.ID) bool) []graph.ID {
	var out []graph.ID
	for _, id := range ids {
		for _, e := range v.s.In(id, v.rev, pred) {
			if keep(e.Src) {
				out = append(out, e.Src)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// list prints a heading with its count and the rows under it.
func (v impactView) list(b *strings.Builder, head, tail string, ids []graph.ID) {
	if len(ids) == 0 {
		fmt.Fprintf(b, "%s: none in the index\n", head)
		return
	}
	fmt.Fprintf(b, "%s %d%s:\n", head, len(ids), tail)
	for _, id := range ids[:min(len(ids), impactRows)] {
		if _, q := symName(id); q != "" {
			fmt.Fprintf(b, "  %s, %s\n", shown(q), v.place(id))
		} else {
			fmt.Fprintf(b, "  %s\n", v.place(id))
		}
	}
	if more := len(ids) - impactRows; more > 0 {
		fmt.Fprintf(b, "  and %d more\n", more)
	}
}

// fileOf is the root-relative file a node is or is declared in, "" for none.
func (v impactView) fileOf(id graph.ID) string {
	if f, ok := strings.CutPrefix(string(id), "file:"); ok {
		return f
	}
	for _, e := range v.s.In(id, v.rev, graph.Declares) {
		if f, ok := strings.CutPrefix(string(e.Src), "file:"); ok {
			return f
		}
	}
	return ""
}

// place is where a node is, as path:line where the index has the line.
func (v impactView) place(id graph.ID) string {
	f := v.fileOf(id)
	if f == "" {
		return "in no indexed file"
	}
	at := shown(v.rel(f))
	if n, ok := v.s.Node(id, v.rev); ok && n.Attrs["line"] != "" {
		at += ":" + shown(n.Attrs["line"])
	}
	return at
}

// basis says what the answer rests on: the index's commit, HEAD where that
// is another commit, each of files whose bytes are not the ones the index
// read, HEAD or a file that could not be read to tell, and that a call the
// index could not resolve is in no list. The index is a file a repository can
// commit, so a path in it that is not one inside the root is not read: whether
// such a file is there, and holds what the index says, is nothing of the
// repository's.
func (v impactView) basis(b *strings.Builder, commit string, files []string) {
	fmt.Fprintf(b, "index at commit %s", shown(commit))
	if head, err := headCommit(v.root); err == nil && head != noCommit && head != commit {
		fmt.Fprintf(b, "; HEAD is %s, so what changed between them is not in this answer", shown(head))
	} else if err != nil || head == noCommit && commit != noCommit {
		b.WriteString("; HEAD could not be read, so whether it is another commit is unknown")
	}
	b.WriteString("\n")
	slices.Sort(files)
	for _, f := range slices.Compact(files) {
		n, ok := v.s.Node(graph.FileID(f), v.rev)
		if !ok || n.Attrs["digest"] == "" || !fs.ValidPath(f) || !filepath.IsLocal(filepath.FromSlash(f)) {
			continue
		}
		now, err := regfile.ReadCapped(filepath.Join(v.root, filepath.FromSlash(f)), impactFileMax)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			fmt.Fprintf(b, "%s is gone since the index read it\n", shown(v.rel(f)))
		case err != nil:
			fmt.Fprintf(b, "%s could not be read, so whether it has changed since is unknown\n", shown(v.rel(f)))
		case graph.ContentDigest(now) != n.Attrs["digest"]:
			fmt.Fprintf(b, "%s has changed since the index read it\n", shown(v.rel(f)))
		}
	}
	b.WriteString("a call the index could not resolve, and a file it does not hold, are in no list here\n")
}

// symName is a symbol id's kind and qualified name (graph.SymID), "" and ""
// for a node that is no symbol.
func symName(id graph.ID) (kind, qualified string) {
	p := strings.SplitN(string(id), ":", 5)
	if len(p) < 5 || p[0] != "sym" {
		return "", ""
	}
	return p[3], p[4]
}

func rawSymQualified(raw []byte) []byte {
	rest := raw
	for range 4 {
		i := bytes.IndexByte(rest, ':')
		if i < 0 {
			return nil
		}
		rest = rest[i+1:]
	}
	return rest
}

// unitPath is a unit id's path (graph.UnitID), "" for a node that is none.
func unitPath(id graph.ID) string {
	p := strings.SplitN(string(id), ":", 3)
	if len(p) < 3 || p[0] != "unit" {
		return ""
	}
	return p[2]
}
