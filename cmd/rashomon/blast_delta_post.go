package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io/fs"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

const (
	// blastKeyPrefix opens a blast-delta note's steer key; the symbol's keyed
	// digest follows, so a symbol is told once a session.
	blastKeyPrefix = "blast:"
	// blastFileMax is the longest source file a post parses.
	blastFileMax = 1 << 20
	// blastRecordsMax is the largest index of records a post loads, where the
	// repository has no binary index.
	blastRecordsMax = 2 << 20
	// blastWholeSyms is how many symbols of a file read whole are candidates.
	blastWholeSyms = 2
	// blastListed is how many sites and test files a note lists.
	blastListed = 3
)

// blastTarget is the file a call read or changed, and the lines of it: from
// and to are 1-based and inclusive, both 0 for the whole file.
type blastTarget struct {
	root, rel string
	cur       []byte
	from, to  int
	edit      bool
	scopeV5   bool
	seq       int64
}

// blastSym is a symbol the file declares as it reads now, and its lines.
type blastSym struct {
	id         graph.ID
	name       string // the qualified name (symName)
	start, end int
	callable   bool
}

// blastSite is one use of a symbol from another file. sure is whether the edge
// is a call or an inheritance, not a reference or a possible call.
type blastSite struct {
	file string
	line int
	sure bool
}

// blastJoinState is one post's reads of the index.
type blastJoinState struct {
	v     graph.View
	rev   graph.Rev
	rel   string
	syms  []blastSym
	tests []string // the test files that import the file or its unit
	read  bool     // tests was read
}

// blastDeltaJoin is the note at a read or an edit of a symbol other files
// depend on: where they are, and the test files associated with it. A symbol
// is told once a session. The bool reports whether the call's symbols were
// told of, now or before, so the caller says nothing more of their unit. It
// reads no index of records over blastRecordsMax: what a read costs is the
// binary index's few lookups.
func blastDeltaJoin(st *store.Store, p *hook.Post, env hook.SteerEnv) ([]steer.Finding, bool) {
	if st == nil || p == nil || env.Arm == steer.ArmOff {
		return nil, false
	}
	cf, ok := p.Call()
	if !ok || cf.Failed || cf.Session == "" || p.Unheard(env) {
		return nil, false
	}
	t, ok := blastTargetOf(st, p, cf)
	if !ok {
		return nil, false
	}
	r, claimed, err := index.Wire().Claim(t.root, t.rel)
	if !claimed || err != nil {
		return nil, false
	}
	v, hdr, ok := openPostView(t.root)
	if !ok {
		return nil, false
	}
	defer graph.CloseView(v) //nolint:errcheck // read only
	b := &blastJoinState{v: v, rev: graph.RevCommit(hdr.Rev.Commit), rel: t.rel}
	if b.syms = symbolSpans(v, b.rev, r, t.rel, t.cur); len(b.syms) == 0 {
		return nil, false
	}
	picked := b.pick(t)
	if len(picked) == 0 {
		return nil, false
	}
	lines, _, _ := st.ReadSteer(cf.Session)
	handled := false
	var told []blastSym
	for _, s := range picked {
		// A class whose method was told says nothing more of the same lines.
		if slices.ContainsFunc(told, s.encloses) {
			continue
		}
		prod, tests := b.uses(s)
		if len(prod) == 0 && len(tests) == 0 {
			continue
		}
		key := blastKeyPrefix + intent.PathDigest(st.Key(), string(s.id))
		given := false
		hook.Given(lines, pattern.BlastRadius, key, false, func(rest string) { given = given || rest == "" })
		if given {
			handled = true
			told = append(told, s)
			continue
		}
		var edited map[string]bool
		if len(prod) > 1 {
			run, _ := st.ReadRunConsistent(cf.Session, hook.SteerReadBudget)
			edited = sessionEditedFiles(run, cf.ToolUseID, t.seq)
		}
		f, ok := b.finding(t, s, prod, tests, edited)
		if !ok {
			continue
		}
		if graph.ViewErr(v) != nil {
			return nil, false
		}
		f.Key, f.AgentID = key, cf.AgentID
		if t.scopeV5 && hdr.Repo != "" {
			f.Source = steer.Source{Kind: steer.SourceGraph, ID: string(graph.GlobalID(hdr.Repo, s.id))}
		}
		return []steer.Finding{f}, true
	}
	return nil, handled
}

// blastTargetOf is the call's file and lines, false for a call of another tool,
// a file under no index, and a test file, which nothing is said of.
func blastTargetOf(st *store.Store, p *hook.Post, cf hook.CallFacts) (blastTarget, bool) {
	var t blastTarget
	switch cf.Tool {
	case "Read":
		var in struct {
			Path   string `json:"file_path"`
			Offset int    `json:"offset"`
			Limit  int    `json:"limit"`
		}
		if json.Unmarshal(cf.Input, &in) != nil || in.Path == "" {
			return t, false
		}
		abs := in.Path
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(cf.Cwd, abs)
		}
		abs, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return t, false
		}
		root := graph.FindIndex(filepath.Dir(abs))
		if root == "" {
			return t, false
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			return t, false
		}
		t.root, t.rel, t.seq = root, filepath.ToSlash(rel), cf.Seq
		t.scopeV5 = hook.PromptRecordScope(st) == store.RecordScopeV5
		if in.Offset > 0 || in.Limit > 0 {
			t.from, t.to = max(1, in.Offset), math.MaxInt
			if in.Limit > 0 && in.Limit < math.MaxInt-t.from {
				t.to = t.from + in.Limit - 1
			}
		}
	case "Edit", "MultiEdit", "Write":
		root, rel, scopeV5, seq, ok := landedTarget(p)
		if !ok {
			return t, false
		}
		t.root, t.rel, t.scopeV5, t.seq, t.edit = root, rel, scopeV5, seq, true
	default:
		return t, false
	}
	if !filepath.IsLocal(filepath.FromSlash(t.rel)) || isTestRelPath(t.rel) {
		return t, false
	}
	cur, err := regfile.ReadCapped(filepath.Join(t.root, filepath.FromSlash(t.rel)), blastFileMax)
	if err != nil {
		return t, false
	}
	t.cur = cur
	if t.edit {
		if before, ok := preEditBytes(t.root, cf.Cwd, cf.Tool, cf.Input, t.rel, cur); ok {
			if t.from, t.to = changedLines(before, cur); t.from == 0 {
				return t, false // the bytes are the ones it held
			}
		}
	}
	return t, true
}

// changedLines is the lines of now that differ from was, first to last and
// 1-based: what is left between the lines the two open with and the lines they
// end with. Lines taken out and none put in are the line that now stands there.
// It is 0, 0 where the two are the same.
func changedLines(was, now []byte) (from, to int) {
	if bytes.Equal(was, now) {
		return 0, 0
	}
	a, b := bytes.Split(was, []byte{'\n'}), bytes.Split(now, []byte{'\n'})
	head := 0
	for head < len(a) && head < len(b) && bytes.Equal(a[head], b[head]) {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && bytes.Equal(a[len(a)-1-tail], b[len(b)-1-tail]) {
		tail++
	}
	from = min(head+1, len(b))
	return from, max(from, len(b)-tail)
}

// symbolSpans is the symbols cur, the file at rel as it reads now, declares,
// each with its first and last line, in line order. A reader that gives a
// symbol no line has the index's; one that gives it no end has it end before
// the next symbol.
func symbolSpans(v graph.View, rev graph.Rev, r lang.Resolver, rel string, cur []byte) []blastSym {
	recs, err := lang.ContractOverlay(r, rel, cur, rev, 1)
	if err != nil {
		return nil
	}
	var out []blastSym
	for _, rec := range recs {
		if rec.Node == nil || rec.Node.Kind != "sym" {
			continue
		}
		kind, name := symName(rec.Node.ID)
		if kind == "" || kind == "mod" || rec.Node.Attrs["symkind"] == "mod" {
			continue
		}
		s := blastSym{id: rec.Node.ID, name: name, callable: kind == "func" || kind == "method"}
		s.start, _ = strconv.Atoi(rec.Node.Attrs["line"])
		s.end, _ = strconv.Atoi(rec.Node.Attrs["end"])
		if s.start <= 0 {
			n, ok := v.Node(s.id, rev)
			if !ok {
				continue
			}
			s.start, _ = strconv.Atoi(n.Attrs["line"])
			s.end, _ = strconv.Atoi(n.Attrs["end"])
		}
		if s.start > 0 {
			out = append(out, s)
		}
	}
	closeSpans(out, len(bytes.Split(bytes.TrimSuffix(cur, []byte{'\n'}), []byte{'\n'})))
	return out
}

// closeSpans puts syms in line order and gives each that has no end the line
// before the next one starts, the last of them last.
func closeSpans(syms []blastSym, last int) {
	slices.SortFunc(syms, func(a, b blastSym) int { return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(a.id, b.id)) })
	for i := range syms {
		if syms[i].end >= syms[i].start {
			continue
		}
		syms[i].end = max(last, syms[i].start)
		for _, next := range syms[i+1:] {
			if next.start > syms[i].start {
				syms[i].end = next.start - 1
				break
			}
		}
	}
}

// overlaps reports whether s has a line in from to to.
func (s blastSym) overlaps(from, to int) bool { return s.start <= to && s.end >= from }

// encloses reports whether in is a member of s, a class or another type.
func (s blastSym) encloses(in blastSym) bool {
	return !s.callable && in.id != s.id && strings.HasPrefix(in.name, s.name+".")
}

// pick is the symbols the call is about, the one to tell of first. A file read
// whole, or changed in no lines that could be told, is about the two symbols
// with the most dependents outside tests, and about none where none has one.
// Else it is about the symbols on its lines: one with such a dependent before
// one with none, and a member before the type around it. Of a read the one with
// the most dependents is then first, and of an edit the one with the fewest
// lines, which is the one the edit is in.
func (b *blastJoinState) pick(t blastTarget) []blastSym {
	type cand struct {
		blastSym
		prod  int
		outer bool
	}
	var in []cand
	for _, s := range b.syms {
		if t.from > 0 && !s.overlaps(t.from, t.to) {
			continue
		}
		prod, _ := b.dependents(s.id)
		if t.from == 0 && len(prod) == 0 {
			continue
		}
		in = append(in, cand{blastSym: s, prod: len(prod)})
	}
	for i := range in {
		in[i].outer = slices.ContainsFunc(in, func(c cand) bool { return in[i].encloses(c.blastSym) })
	}
	first := func(is bool) int {
		if is {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(in, func(x, y cand) int {
		most, narrow := cmp.Compare(y.prod, x.prod), cmp.Compare(x.end-x.start, y.end-y.start)
		if t.edit && t.from > 0 {
			most, narrow = narrow, most
		}
		return cmp.Or(cmp.Compare(first(x.prod > 0), first(y.prod > 0)), cmp.Compare(first(!x.outer), first(!y.outer)),
			most, narrow, cmp.Compare(x.start, y.start))
	})
	if t.from == 0 {
		in = in[:min(len(in), blastWholeSyms)]
	}
	out := make([]blastSym, len(in))
	for i, c := range in {
		out[i] = c.blastSym
	}
	return out
}

// dependents is the uses of id in other files, each line once: those outside
// tests, and the test files that hold the others.
func (b *blastJoinState) dependents(id graph.ID) (prod []blastSite, tests []string) {
	type siteKey struct {
		file string
		line int
	}
	atKey := map[siteKey]int{}
	hasPos := map[string]bool{}
	for _, e := range b.v.In(id, b.rev, graph.Calls, graph.Pred("inherits"), graph.Pred("implements"), graph.References, graph.MayCall) {
		file := declaringFileInView(b.v, b.rev, e.Src)
		if skipDeltaCallerFile(file, b.rel) {
			continue
		}
		if isTestRelPath(file) {
			tests = append(tests, file)
			continue
		}
		line, _ := strconv.Atoi(e.Attrs["line"])
		site := blastSite{file: file, line: line, sure: e.Pred != graph.References && e.Pred != graph.MayCall}
		if line == 0 && hasPos[file] {
			continue
		}
		if line > 0 {
			hasPos[file] = true
			if z, ok := atKey[siteKey{file: file, line: 0}]; ok {
				delete(atKey, siteKey{file: file, line: 0})
				if at, dup := atKey[siteKey{file: file, line: line}]; dup {
					prod[at].sure = prod[at].sure || prod[z].sure || site.sure
					prod[z].file = ""
				} else {
					prod[z] = blastSite{file: file, line: line, sure: prod[z].sure || site.sure}
					atKey[siteKey{file: file, line: line}] = z
				}
				continue
			}
		}
		key := siteKey{file: file, line: line}
		if at, ok := atKey[key]; ok {
			prod[at].sure = prod[at].sure || site.sure
		} else {
			atKey[key] = len(prod)
			prod = append(prod, site)
		}
	}
	prod = slices.DeleteFunc(prod, func(s blastSite) bool { return s.file == "" })
	slices.Sort(tests)
	return prod, slices.Compact(tests)
}

// uses is dependents of s, with the test files of the type s is a member of and,
// when another non-test file depends on s, those that import the file or its unit.
func (b *blastJoinState) uses(s blastSym) (prod []blastSite, tests []string) {
	prod, tests = b.dependents(s.id)
	add := func(files []string) {
		for _, f := range files {
			if !slices.Contains(tests, f) {
				tests = append(tests, f)
			}
		}
	}
	if of, ok := b.typeOf(s); ok {
		_, more := b.dependents(of.id)
		add(more)
	}
	if len(prod) > 0 {
		if !b.read {
			b.tests, b.read = b.importingTests(), true
		}
		add(b.tests)
	}
	return prod, tests
}

// typeOf is the type of the file s is a member of.
func (b *blastJoinState) typeOf(s blastSym) (blastSym, bool) {
	if i := slices.IndexFunc(b.syms, func(o blastSym) bool { return o.encloses(s) }); i >= 0 {
		return b.syms[i], true
	}
	return blastSym{}, false
}

// importingTests is the test files that import or refer to the file, the module
// it declares, or its unit.
func (b *blastJoinState) importingTests() []string {
	file := graph.FileID(b.rel)
	ids := []graph.ID{file}
	for _, e := range b.v.Out(file, b.rev, graph.Declares) {
		if kind, _ := symName(e.Dst); kind == "mod" {
			ids = append(ids, e.Dst)
		}
	}
	if unit := unitOf(b.v, b.rev, file); unit != "" {
		ids = append(ids, unit)
	}
	var out []string
	for _, id := range ids {
		for _, e := range b.v.In(id, b.rev, graph.Imports, graph.References) {
			if f := declaringFileInView(b.v, b.rev, e.Src); f != b.rel && isTestRelPath(f) {
				out = append(out, f)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// finding is the note of s, false where no form of it renders: a site or a path
// the slots refuse is counted and not named. Below record scope v5 its record
// is the two counts, with no path and no name.
func (b *blastJoinState) finding(t blastTarget, s blastSym, prod []blastSite, tests []string, edited map[string]bool) (steer.Finding, bool) {
	slices.SortStableFunc(prod, func(x, y blastSite) int {
		rank := func(s blastSite) int {
			n := 0
			if !s.sure {
				n = 2
			}
			if edited[s.file] {
				n++
			}
			return n
		}
		return cmp.Or(cmp.Compare(rank(x), rank(y)), cmp.Compare(x.file, y.file), cmp.Compare(x.line, y.line))
	})
	var sites []slot.Site
	for _, at := range prod {
		if len(sites) == blastListed {
			break
		}
		if at.line > 0 {
			at.line = siteLineNow(t.root, at.file, shortID(s.id), at.line)
		}
		if site := slot.NewSite(at.file, at.line); site.Validate() == nil {
			sites = append(sites, site)
		}
	}
	var paths []slot.Path
	for _, f := range tests {
		if len(paths) < blastListed && slot.Path(f).Validate() == nil {
			paths = append(paths, slot.Path(f))
		}
	}
	symbol := slot.Ident(shortID(s.id))
	if of, ok := b.typeOf(s); ok {
		if q := slot.Ident(shortID(of.id) + "." + string(symbol)); q.Validate() == nil {
			symbol = q
		}
	}
	file, siteList, testSet := slot.Path(t.rel), slot.NewSiteList(sites, len(prod)-len(sites)), slot.NewPathSet(paths, len(tests)-len(paths), 0)
	var m, rec render.Message
	var err error
	switch {
	case len(sites) > 0 && len(paths) > 0:
		m, err = render.New(pattern.BlastRadius, render.BlastDeltaBinding{Symbol: symbol, File: file, Sites: siteList, Tests: testSet})
	case len(sites) > 0:
		m, err = render.New(pattern.BlastRadius, render.BlastDeltaProdOnlyBinding{Symbol: symbol, File: file, Sites: siteList})
	case len(paths) > 0:
		m, err = render.New(pattern.BlastRadius, render.BlastDeltaTestsOnlyBinding{Symbol: symbol, File: file, Tests: testSet})
	default:
		return steer.Finding{}, false
	}
	if err == nil && !t.scopeV5 {
		rec, err = render.New(pattern.BlastRadius, render.BlastDeltaRecordBinding{Prod: slot.Count(len(prod)), Tests: slot.Count(len(tests))})
	}
	if err != nil {
		return steer.Finding{}, false
	}
	prio, _ := pattern.Priority(pattern.BlastRadius)
	return steer.Finding{Pattern: pattern.BlastRadius, Priority: prio, MaxLevel: steer.LevelNudge, StopForm: steer.StopFormNone,
		Message: m, Record: rec, AfterSeq: t.seq}, true
}

// siteLineNow is the line of file near hint that holds name as the file reads
// now, 0 where none does: the index's line may be of an older file. A path the
// index holds that leaves root is not read.
func siteLineNow(root, file, name string, hint int) int {
	if !fs.ValidPath(file) || !filepath.IsLocal(filepath.FromSlash(file)) {
		return 0
	}
	src, err := regfile.ReadCapped(filepath.Join(root, filepath.FromSlash(file)), blastFileMax)
	if err != nil {
		return 0
	}
	return confirmLineNear(src, name, hint, 5)
}
