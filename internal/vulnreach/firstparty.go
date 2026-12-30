package vulnreach

import (
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

const (
	maxCallerDepth  = 3
	maxCallerNodes  = 64
	maxCallerPaths  = 12
	maxSubsysFiles  = 16
	maxNamedSources = 6
)

// firstParty is what one analysis knows of the repository as the thing an
// advisory is about, not as a user of packages. The history and the index are
// read on the first advisory that asks.
type firstParty struct {
	absRoot string
	view    graph.View
	rev     graph.Rev
	repos   []string // the addresses this repository is known by
	mkVer   kernelVersion
	prof    AMIProfile
	kc      *kconfigTree
	hist    *gitHistory
	idx     *firstPartyIndex
}

func newFirstParty(absRoot string, view graph.View, rev graph.Rev, indexRepo string, prof AMIProfile) *firstParty {
	f := &firstParty{absRoot: absRoot, view: view, rev: rev, prof: prof, kc: newKconfigTree(absRoot, prof),
		mkVer: readKernelMakefileVersion(absRoot)}
	origin, _ := baseline.RepoID(absRoot)
	for _, s := range [...]string{indexRepo, origin} {
		if n := normRepoURL(s); n != "" && !slices.Contains(f.repos, n) {
			f.repos = append(f.repos, n)
		}
	}
	return f
}

func (f *firstParty) close() { f.hist.close() }

func (f *firstParty) history() *gitHistory {
	if f.hist == nil {
		f.hist = readGitHistory(f.absRoot)
	}
	return f.hist
}

func (f *firstParty) index() *firstPartyIndex {
	if f.idx == nil {
		f.idx = buildFirstPartyIndex(f.view, f.rev)
	}
	return f.idx
}

func (f *firstParty) ownsRepo(repo string) bool {
	n := normRepoURL(repo)
	return n != "" && (slices.Contains(f.repos, n) || n == linuxRepo && f.mkVer.present)
}

// advisoryScope is which of an advisory's entries are about what.
type advisoryScope struct {
	own         []Affected // this repository
	third       bool       // some package a manifest reader resolves
	unsupported bool       // something this analysis can say nothing of
}

func isKernelEntry(aff Affected) bool {
	return strings.EqualFold(aff.Package.Ecosystem, "Linux") &&
		(aff.Package.Name == "" || strings.EqualFold(aff.Package.Name, "Kernel"))
}

// scope matches each entry of adv to this repository (matchesFirstPartyRepo)
// and to the ecosystems a manifest resolves.
func (f *firstParty) scope(adv Advisory) advisoryScope {
	kernel := (f.mkVer.present || slices.Contains(f.repos, linuxRepo)) && slices.ContainsFunc(adv.Affected, isKernelEntry)
	s := advisoryScope{unsupported: len(adv.Affected) == 0}
	for _, aff := range adv.Affected {
		own := f.matchesFirstPartyRepo(aff, kernel)
		if own {
			s.own = append(s.own, aff)
		}
		if ecosystemNameForOSV(aff.Package.Ecosystem, aff.Package.PURL) != "" {
			s.third = true
		} else if !own {
			s.unsupported = true
		}
	}
	return s
}

// matchesFirstPartyRepo is whether aff is about this repository; kernel is
// that the advisory has a kernel entry and this is a kernel tree.
func (f *firstParty) matchesFirstPartyRepo(aff Affected, kernel bool) bool {
	if kernel && isKernelEntry(aff) {
		return true
	}
	return slices.ContainsFunc(aff.Ranges, func(r Range) bool {
		if !strings.EqualFold(r.Type, "GIT") {
			return false
		}
		if r.Repo != "" {
			return f.ownsRepo(r.Repo)
		}
		return aff.Package.Name == "" && kernel || f.holdsCommitOf(r)
	})
}

func underInvestigation(res AdvisoryResult, stage, notes string) AdvisoryResult {
	res.Status, res.Stage, res.StatusNotes = StatusUnderInvestigation, stage, notes
	res.Justification, res.ImpactStatement = "", ""
	return res
}

func unsupportedEcosystem(res AdvisoryResult) AdvisoryResult {
	return underInvestigation(res, "unsupported_ecosystem",
		"Advisory ecosystem is not supported by third-party manifest resolution and does not match this repository.")
}

// amiExcluded is res for an advisory whose code the Golden-AMI does not hold.
func amiExcluded(res AdvisoryResult, ih IndexHealth, just, reason string) AdvisoryResult {
	res.AMIFiltered, res.AMIReason, res.Stage = true, reason, "ami"
	if ih.Complete {
		res.Status, res.Justification, res.ImpactStatement = StatusNotAffected, just, reason
		return res
	}
	return underInvestigation(res, "ami", reason+"; index incomplete ("+ih.Reason+")")
}

// evaluate is the verdict on adv as an advisory about this repository.
func (f *firstParty) evaluate(ih IndexHealth, adv Advisory, own []Affected, res AdvisoryResult) AdvisoryResult {
	st := f.rangeState(own)
	res.FixedVersion, res.ResolvedVersion, res.ResolvedSource = st.fixed, st.version, st.source
	switch st.verdict {
	case rangeSafe:
		return finishSafeOrUncertain(res, ih, false, false, JustificationNotPresent, st.why)
	case rangeUnknown:
		return underInvestigation(res, "stage1", st.why)
	}
	if f.view == nil {
		return underInvestigation(res, "index_incomplete", "Checkout is in the vulnerable range; no index to match code against: "+ih.Reason+".")
	}
	m := f.match(adv, own)
	if reason, off := f.disabledByAMI(m); off {
		return amiExcluded(res, ih, JustificationNotInExecutePath, "Golden-AMI kernel config disables "+reason)
	}
	if len(m.targets) == 0 {
		return underInvestigation(res, "stage1", m.note)
	}
	return f.affected(adv, m, res)
}

// disabledByAMI is whether all the code m names is out of the profile's
// build. One target left in, or not known to be out, is enough to say no.
func (f *firstParty) disabledByAMI(m firstPartyMatch) (string, bool) {
	if !f.prof.Configured || len(f.prof.KernelConfigs) == 0 {
		return "", false
	}
	if len(m.targets) == 0 {
		if len(m.outside) > 0 {
			return f.kc.disabled(filesAsTargets(m.outside))
		}
		return f.kc.dirsDisabled(m.sub.dirs)
	}
	if m.narrowed {
		// Code matched outside the subject's own directory was set aside: only
		// the whole of that directory being out settles the advisory.
		return f.kc.dirsDisabled(m.sub.dirs)
	}
	return f.kc.disabled(append(slices.Clone(m.targets), filesAsTargets(m.outside)...))
}

func filesAsTargets(files []string) []codeTarget {
	out := make([]codeTarget, 0, len(files))
	for _, rel := range files {
		out = append(out, codeTarget{file: rel})
	}
	return out
}

func (f *firstParty) affected(adv Advisory, m firstPartyMatch, res AdvisoryResult) AdvisoryResult {
	var syms, files []string
	var ids []codeTarget
	for _, t := range m.targets {
		files = append(files, t.file)
		if t.name != "" {
			syms = append(syms, t.name)
			ids = append(ids, t)
		}
	}
	slices.Sort(files)
	slices.Sort(syms)
	files, syms = slices.Compact(files), slices.Compact(syms)
	res.Status, res.Stage, res.MatchedSymbols, res.ProdFiles = StatusAffected, "stage2", syms, files
	res.CallPaths, res.HasMayEdge = f.callers(ids)
	where := "Checkout " + res.ResolvedVersion + " (" + res.ResolvedSource + ") is in the vulnerable range"
	switch {
	case m.fallback:
		res.Stage = "stage1"
		res.ProdFiles = files[:min(len(files), maxSubsysFiles)]
		res.ImpactStatement = where + "; subsystem " + m.sub.dir + " is indexed in Prod (" + strconv.Itoa(len(files)) + " files) and no narrower symbol or file is named."
	case len(syms) > 0:
		res.ImpactStatement = where + "; vulnerable symbol(s) [" + strings.Join(syms, ", ") + "] declared in Prod file(s): " + strings.Join(files, ", ") + "."
	default:
		res.ImpactStatement = where + "; vulnerable Prod file(s): " + strings.Join(files, ", ") + "."
	}
	res.ActionStatement = "Update this source tree for " + adv.ID
	if res.FixedVersion != "" {
		res.ActionStatement += " to include fix " + res.FixedVersion
	}
	res.ActionStatement += "."
	return res
}

// callers is the call paths into syms, nearest first, each from the caller to
// the symbol. A symbol no edge enters has the file that declares it instead.
func (f *firstParty) callers(syms []codeTarget) (paths [][]string, may bool) {
	type item struct {
		id   graph.ID
		path []string
	}
	var queue []item
	visited := map[graph.ID]bool{}
	for _, s := range syms {
		if s.id != "" && !visited[s.id] && len(visited) < maxCallerNodes {
			visited[s.id] = true
			queue = append(queue, item{s.id, []string{string(s.id)}})
		}
	}
	for at := 0; at < len(queue); at++ {
		cur := queue[at]
		if len(cur.path) > maxCallerDepth {
			continue
		}
		for _, e := range f.view.In(cur.id, f.rev, graph.Calls, graph.MayCall, graph.References) {
			if visited[e.Src] || len(visited) >= maxCallerNodes {
				continue
			}
			visited[e.Src] = true
			may = may || isUncertainEdge(e)
			next := append([]string{string(e.Src)}, cur.path...)
			if len(paths) < maxCallerPaths {
				paths = append(paths, next)
			}
			queue = append(queue, item{e.Src, next})
		}
	}
	for _, s := range syms {
		if len(paths) > 0 {
			break
		}
		paths = append(paths, []string{"file:" + s.file, string(s.id)})
	}
	return paths, may
}

// codeTarget is a declared symbol, or with no name the whole of a file.
type codeTarget struct {
	id         graph.ID
	name, file string
	line       int
}

// firstPartyIndex is the graph's files and symbols as an advisory names them.
// Every declared symbol of a Prod file is in it, however many files there are.
type firstPartyIndex struct {
	prod, nonProd map[string]bool
	prodDirs      map[string]bool // every directory above a Prod file
	dirFiles      map[string][]string
	byTail        map[string][]string // Prod files by their last two elements
	funcs, vars   map[string][]codeTarget
}

func buildFirstPartyIndex(view graph.View, rev graph.Rev) *firstPartyIndex {
	x := &firstPartyIndex{prod: map[string]bool{}, nonProd: map[string]bool{}, prodDirs: map[string]bool{},
		dirFiles: map[string][]string{}, byTail: map[string][]string{}, funcs: map[string][]codeTarget{}, vars: map[string][]codeTarget{}}
	if view == nil {
		return x
	}
	type symbol struct {
		codeTarget
		fn bool
	}
	syms := map[graph.ID]symbol{}
	var files []string
	view.ForEachNode(rev, func(n graph.Node) {
		if rel, ok := strings.CutPrefix(string(n.ID), "file:"); ok {
			files = append(files, rel)
			return
		}
		kind := n.Attrs["symkind"]
		if fn := kind == "func" || kind == "method"; fn || kind == "var" || kind == "const" {
			line, _ := strconv.Atoi(n.Attrs["line"])
			syms[n.ID] = symbol{codeTarget{id: n.ID, name: shortSymName(n), line: line}, fn}
		}
	})
	slices.Sort(files)
	for _, rel := range files {
		id := graph.ID("file:" + rel)
		if nodeStratum(view, rev, id) != graph.StratumProd {
			x.nonProd[rel] = true
			continue
		}
		x.addFile(rel)
		for _, e := range view.Out(id, rev, graph.Declares) {
			s, ok := syms[e.Dst]
			if !ok || s.name == "" {
				continue
			}
			s.file = rel
			if s.fn {
				x.funcs[s.name] = append(x.funcs[s.name], s.codeTarget)
			} else {
				x.vars[s.name] = append(x.vars[s.name], s.codeTarget)
			}
		}
	}
	return x
}

func (x *firstPartyIndex) addFile(rel string) {
	x.prod[rel] = true
	dir := path.Dir(rel)
	x.dirFiles[dir] = append(x.dirFiles[dir], rel)
	tail := path.Join(path.Base(dir), path.Base(rel))
	x.byTail[tail] = append(x.byTail[tail], rel)
	for ; dir != "." && dir != "/" && !x.prodDirs[dir]; dir = path.Dir(dir) {
		x.prodDirs[dir] = true
	}
}

// filesUnder is the Prod files of dir itself, or of all below it where it
// holds none.
func (x *firstPartyIndex) filesUnder(dir string) []string {
	if own := x.dirFiles[dir]; len(own) > 0 {
		return own
	}
	var out []string
	for d, files := range x.dirFiles {
		if underDir(d, dir) {
			out = append(out, files...)
		}
	}
	slices.Sort(out)
	return out
}

func underDir(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir) && p[len(dir)] == '/'
}

func shortSymName(n graph.Node) string {
	name := n.Attrs["name"]
	if name == "" {
		name = string(n.ID)
	}
	return name[strings.LastIndexAny(name, ".:")+1:]
}
