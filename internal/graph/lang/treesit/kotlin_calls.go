package treesit

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/rootio"
)

// Java, Scala and Kotlin compile to one form, and a file of one names the
// types of the others as it names its own. Extract is given the files of one
// language; what follows finds the others' files its imports and its
// packages lead to, reads what they declare, and writes the imports and the
// calls that end there. An edit's overlay reads no other file (Overlay), so
// it says nothing of these imports.

// The most that is read of other languages for one Extract: the files and
// their bytes, and the directories listed to find them. Past one of them a
// use of what was not read is written nowhere, as one of a library's is.
const (
	maxPeerFiles = 2048
	maxPeerBytes = 32 << 20
	maxPeerDirs  = 1 << 14
	maxPeerDepth = 4 // of the directories looked in for a module's source
)

// isJVMLang reports whether files of the language name types of the others
// of the JVM.
func isJVMLang(l string) bool { return l == "java" || l == "scala" || l == "kotlin" }

// listing is what a directory holds: its directories, and its regular files
// that are another JVM language's or mark a project, each in order.
type listing struct{ dirs, files []string }

// peersJVM is the files of the other languages an Extract has found, own the
// declarations of its own and x theirs. A module of x is under its file's
// path with its suffix, since two languages' files may differ in it alone.
type peersJVM struct {
	r     Resolver
	rt    *os.Root
	own   *symIndex
	x     *symIndex
	lists map[string]*listing
	under map[string][]string // by where a file's packages start, where its peers' may
	mods  []string            // where the packages of every module start
	units map[string]string   // by language and directory
	want  map[string]bool     // the packages looked for, by where the file's own start: true with those around it
	bytes int
}

// jvmPeers sets what the files kept use of the other languages of the JVM:
// the packages their imports name, their own, and those a call spells out.
// It sets nothing for a language that is none of them.
func (w *writer) jvmPeers(kept []scanned, own *symIndex, rt *os.Root) {
	if !isJVMLang(w.r.Of) || own == nil {
		return
	}
	p := &peersJVM{r: w.r, rt: rt, own: own, lists: map[string]*listing{}, under: map[string][]string{}, units: map[string]string{},
		want: map[string]bool{}, x: &symIndex{r: w.r, sp: w.sp, syms: map[string]sym{}, modules: map[string]*module{},
			byPkg: map[string][]*module{}, tops: map[string]map[string][]*module{}}}
	p.modules(".", 0)
	for _, s := range kept {
		root := rootJVM(s.at)
		p.readDir(s.at.dir())
		p.readPackages(root, s.at.pkg, 1)
		for _, b := range s.f.binds {
			p.readPackages(root, b.spec, maxSegments)
			if w.r.Of == "scala" && s.at.pkg != "" { // a name the file's own package holds
				p.readPackages(root, s.at.pkg+"."+b.spec, maxSegments)
			}
		}
		for _, c := range s.f.calls {
			if strings.Contains(c.Recv, ".") {
				p.readPackages(root, c.Recv, maxSegments)
			}
		}
	}
	w.peers = p
}

// list is what the directory dir holds, nil for what is none or is past the
// cap. It is reached only by names another listing gave, so no link is
// followed to it.
func (p *peersJVM) list(dir string) *listing {
	if l, ok := p.lists[dir]; ok {
		return l
	}
	if len(p.lists) >= maxPeerDirs {
		return nil
	}
	p.lists[dir] = nil
	f, err := p.rt.Open(filepath.FromSlash(dir))
	if err != nil {
		return nil
	}
	defer f.Close()          //nolint:errcheck // read-only
	es, err := f.ReadDir(-1) // what was read before an error is still there
	if err != nil && len(es) == 0 {
		return nil
	}
	l := &listing{}
	for _, e := range es {
		name := e.Name()
		switch sp := specFor(name); {
		case e.IsDir():
			l.dirs = append(l.dirs, name)
		case !e.Type().IsRegular():
		case sp != nil && isJVMLang(sp.lang) && sp.lang != p.r.Of, name == "build.sbt", name == "pom.xml", name == "build.gradle", name == "build.gradle.kts":
			l.files = append(l.files, name)
		}
	}
	slices.Sort(l.dirs)
	slices.Sort(l.files)
	p.lists[dir] = l
	return l
}

// at is the listing of the directory rel under base, each directory on the
// way looked for in the one above it.
func (p *peersJVM) at(base, rel string) *listing {
	l := p.list(base)
	for l != nil && rel != "" && rel != "." {
		name, rest, _ := strings.Cut(rel, "/")
		if _, ok := slices.BinarySearch(l.dirs, name); !ok {
			return nil
		}
		base, rel = path.Join(base, name), rest
		l = p.list(base)
	}
	return l
}

// modules finds where the packages of each module start, from dir down: the
// directories of source in its src, but a test's.
func (p *peersJVM) modules(dir string, depth int) {
	l := p.list(dir)
	if l == nil {
		return
	}
	for _, d := range l.dirs {
		at := path.Join(dir, d)
		switch {
		case d == "src":
			for _, set := range p.dirsOf(at) {
				if set == "main" || strings.HasSuffix(set, "Main") {
					p.mods = append(p.mods, p.sourcesOf(path.Join(at, set))...)
				}
			}
		case strings.HasPrefix(d, "."), d == "node_modules", d == "target", d == "build", d == "testdata", depth >= maxPeerDepth:
		default:
			p.modules(at, depth+1)
		}
	}
}

func (p *peersJVM) dirsOf(dir string) []string {
	if l := p.at(".", dir); l != nil {
		return l.dirs
	}
	return nil
}

// sourcesOf is the directories of source directly in dir.
func (p *peersJVM) sourcesOf(dir string) []string {
	var out []string
	for _, d := range p.dirsOf(dir) {
		if sourceDirJVM(d) {
			out = append(out, path.Join(dir, d))
		}
	}
	return out
}

// rootsOf is where the packages of the peers of a file may start, whose own
// start at root: there, beside it, in its module's main source, then in
// every module.
func (p *peersJVM) rootsOf(root string) []string {
	if out, ok := p.under[root]; ok {
		return out
	}
	out := []string{root}
	add := func(dirs []string) {
		for _, d := range dirs {
			if !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	if sourceDirJVM(path.Base(root)) {
		set := path.Dir(root)
		add(p.sourcesOf(set))
		add(p.sourcesOf(path.Join(path.Dir(set), "main")))
	}
	for _, u := range p.r.Units {
		add(p.sourcesOf(path.Join(u, "src/main")))
	}
	add(p.mods)
	p.under[root] = out
	return out
}

// readPackages reads the peers in the package spec and in each around it, n
// of them at most, for a file whose own packages start at root: where the
// package ends and the types start a name does not say.
func (p *peersJVM) readPackages(root, spec string, n int) {
	if len(spec) > maxSpecBytes || strings.Count(spec, ".") >= maxSegments {
		return
	}
	for ; spec != "" && n > 0; spec, n = outer(spec), n-1 {
		key := root + "\x00" + spec
		if around, ok := p.want[key]; around || ok && n == 1 {
			return // and with it those around it
		}
		p.want[key] = n > 1
		rel := strings.ReplaceAll(spec, ".", "/")
		for _, base := range p.rootsOf(root) {
			if p.at(base, rel) != nil {
				p.readDir(path.Join(base, rel))
			}
		}
	}
}

// readDir reads each peer in the directory dir, once.
func (p *peersJVM) readDir(dir string) {
	l := p.at(".", dir)
	if l == nil {
		return
	}
	for _, name := range l.files {
		rel := path.Join(dir, name)
		if sp := specFor(name); sp == nil || sp.lang == p.r.Of || p.x.modules[rel] != nil || gradleScript(name) {
			continue
		}
		if len(p.x.modules) >= maxPeerFiles || p.bytes >= maxPeerBytes {
			return
		}
		p.read(rel)
	}
}

// read takes in what the peer rel declares. One that cannot be read declares
// nothing, and is still a file an import may end at.
func (p *peersJVM) read(rel string) {
	sp := specFor(rel)
	at := place{stem: strings.TrimSuffix(rel, sp.suffix(rel)), unit: p.unit(sp, rel)}
	m := &module{at: place{stem: rel, unit: at.unit}}
	p.x.modules[rel] = m
	b, err := rootio.ReadRegular(p.rt, filepath.FromSlash(rel), maxSourceBytes)
	if err != nil {
		return
	}
	p.bytes += len(b)
	f, err := scanParts(rel, b, false, false)
	if err != nil {
		return
	}
	if m.at.pkg = f.Package; f.Package != "" {
		p.x.byPkg[f.Package] = append(p.x.byPkg[f.Package], m)
	}
	of := Resolver{Of: sp.lang}
	for _, d := range f.Decls {
		id := of.symbol(sp, at, d)
		p.declare(m, d.Qual, d.Kind, id)
		if d.Qual == d.Name && (d.Kind == "class" || d.Kind == "type") {
			m.types = append(m.types, d.Name)
		}
		if sp.lang != "kotlin" {
			continue
		}
		// The names Java and Scala know what a Kotlin file and object hold by.
		if d.Kind == "func" {
			facade := path.Base(at.stem) + "Kt"
			p.declare(m, facade+"."+d.Name, "method", id)
			if !slices.Contains(m.types, facade) {
				m.types = append(m.types, facade)
			}
		}
		if d.Kind == "method" {
			p.declare(m, outer(d.Qual)+".INSTANCE."+d.Name, "method", id)
			p.declare(m, outer(d.Qual)+".Companion."+d.Name, "method", id)
		}
	}
}

// declare keeps the declaration qual of the peer m, the first of its name.
func (p *peersJVM) declare(m *module, qual, kind string, id graph.ID) {
	key := m.at.stem + "\x00" + qual
	if _, ok := p.x.syms[key]; !ok && (kind == "func" || kind == "class" || kind == "method") {
		p.x.syms[key] = sym{id, kind, m.at.stem, qual}
	}
}

// unit is the unit the index holds the peer rel in, by the rule its own
// language's are inferred by (InferAmong): the directory of the nearest
// manifest above it, unless a unit of this language is as near, whose
// manifest is the other's too. With neither it is the module whose src holds
// the file.
func (p *peersJVM) unit(sp *spec, rel string) string {
	key := sp.lang + "\x00" + path.Dir(rel)
	if u, ok := p.units[key]; ok {
		return u
	}
	u, ok := unitOf(p.r.Units, rel)
	near := ""
	for d := path.Dir(rel); near == "" && !(ok && d == u); d = path.Dir(d) {
		l := p.at(".", d)
		if l != nil && slices.ContainsFunc(sp.manifests, func(m string) bool { return slices.Contains(l.files, m) }) {
			near = d
		}
		if d == "." || d == "/" {
			break
		}
	}
	switch k := strings.LastIndex("/"+rel, "/src/"); {
	case near != "":
		u = near
	case !ok && k > 0:
		u = rel[:k-1]
	case !ok:
		u = "."
	}
	p.units[key] = u
	return u
}

// jvmImports writes the imports of s that name no file of its language by
// its path: of a type or a function another of them declares, and then of
// what a file of another language does. An import of every name of a package
// is of no file.
func (w *writer) jvmImports(s scanned) {
	p := w.peers
	if p == nil {
		return
	}
	seen := map[graph.ID]bool{w.r.module(w.sp, s.at.unit, s.at.stem): true}
	for _, id := range w.r.imported(w.sp, s.at, s.f) {
		seen[id] = true
	}
	for _, im := range s.f.Imports {
		if len(im.Spec) > maxSpecBytes || strings.HasSuffix(im.Spec, ".*") || strings.HasSuffix(im.Spec, "._") || w.byPath(s.at, im) {
			continue
		}
		if to, ok := p.imported(p.own.modules[s.at.stem], im.Spec); ok && !seen[to] {
			seen[to] = true
			w.edge(graph.FileID(s.rel), graph.Imports, to, w.conf, nil)
		}
	}
}

// byPath reports whether the import im ends at a file of its own language by
// its path, which writer.file has then written.
func (w *writer) byPath(at place, im Import) bool {
	for _, alts := range w.sp.targets(im, at) {
		if _, ok := w.r.first(w.sp, alts); ok {
			return true
		}
	}
	return false
}

// imported is the module that declares what an import of spec in the module
// m names. Java's own is looked for by its path alone, as it was before it
// had peers.
func (p *peersJVM) imported(m *module, spec string) (graph.ID, bool) {
	specs := []string{spec}
	if p.r.Of == "scala" && m.at.pkg != "" {
		specs = append(specs, m.at.pkg+"."+spec)
	}
	for _, spec := range specs {
		if p.r.Of != "java" {
			if stem, ok := p.own.declares(m, spec); ok {
				return p.r.module(p.own.sp, p.own.modules[stem].at.unit, stem), true
			}
		}
		if rel, ok := p.x.declares(m, spec); ok {
			return p.module(rel), true
		}
	}
	root := rootJVM(m.at)
	for s, n := spec, 0; s != "" && n < maxSegments; s, n = outer(s), n+1 { // a file no reader could read
		dir, name := path.Split(strings.ReplaceAll(s, ".", "/"))
		for _, base := range p.rootsOf(root) {
			if p.at(base, strings.TrimSuffix(dir, "/")) == nil {
				continue
			}
			for _, suffix := range [...]string{".java", ".scala", ".kt", ".kts"} {
				if rel := path.Join(base, dir, name+suffix); p.x.modules[rel] != nil {
					return p.module(rel), true
				}
			}
		}
	}
	return "", false
}

// module is the id an import of the peer rel ends at.
func (p *peersJVM) module(rel string) graph.ID {
	sp := specFor(rel)
	return Resolver{Of: sp.lang}.module(sp, p.x.modules[rel].at.unit, strings.TrimSuffix(rel, sp.suffix(rel)))
}

// declares is the path of the module that declares the type or the function
// spec is the whole name of, as m sees it.
func (x *symIndex) declares(m *module, spec string) (string, bool) {
	if t, ok := x.typeNamed(m, spec); ok {
		return t.stem, true
	}
	s, ok := x.funcOf(m, outer(spec), spec[strings.LastIndexByte(spec, '.')+1:])
	return s.stem, ok
}
