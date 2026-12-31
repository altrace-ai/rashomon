package treesit

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/rootio"
)

// Java, Scala and Kotlin compile to one form, and a file of one names the
// types of the others as it names its own. Extract is given the files of one
// language; what follows finds the others' files its imports and its
// packages lead to and reads what they declare, and jvm_uses.go writes the
// imports and the calls that end there. Only a file in a unit of its own language is read
// (Resolver.PeerUnits), so each id written is one that language's reader
// writes too, and where no other language has a unit nothing is listed or
// read. An edit's overlay reads no other file (Overlay), so it says nothing
// of the imports of these languages.

// The most that is read of other languages for one Extract: the files and
// their bytes, the directories listed to find them, and those of them a
// module is looked for in. Past one of them a use of what was not read is
// written nowhere, as one of a library's is. Fewer files to read for are
// given less (find): the files of a hook's index come a few at a time, each
// part with its own.
const (
	maxPeerFiles = 2048
	maxPeerBytes = 32 << 20
	maxPeerDirs  = 1 << 14
	maxPeerWalk  = 1 << 12
	maxPeerDepth = 4 // of the directories looked in for a module's source
)

// isJVMLang reports whether files of the language name types of the others
// of the JVM.
func isJVMLang(l string) bool { return l == "java" || l == "scala" || l == "kotlin" }

// Peers is the languages whose types a file of the language l names as it
// names its own, whose units its resolver is told (Resolver.PeerUnits).
func Peers(l string) []string {
	if !isJVMLang(l) {
		return nil
	}
	return slices.DeleteFunc([]string{"java", "scala", "kotlin"}, func(o string) bool { return o == l })
}

// listing is what a directory holds: its directories, and its regular files
// that are a peer's, each in order.
type listing struct{ dirs, files []string }

// peersJVM is the files of the other languages an Extract has found, own the
// declarations of its own and x theirs. A module of x is under its file's
// path with its suffix, since two languages' files may differ in it alone.
type peersJVM struct {
	r      Resolver
	rt     *os.Root
	own    *symIndex
	x      *symIndex
	lists  map[string]*listing
	near   map[string][]string // by where a file's packages start, where its peers' may, close by
	far    []string            // where the packages of the units and of every module found start
	want   map[string]bool     // the packages looked for, by where: true with those around it
	unread map[string]string   // a file no reader could read, by its path less its suffix

	files, bytes, dirs int // what may still be read, and listed
}

// jvmPeers sets what the files kept use of the other languages of the JVM:
// the packages their imports name, their own, and those a call spells out.
// It sets nothing for a language that is none of them, nor for Java with no
// peer, whose own imports are read by their paths alone.
func (w *writer) jvmPeers(kept []scanned, own *symIndex, rt *os.Root) {
	if !isJVMLang(w.r.Of) || own == nil {
		return
	}
	p := &peersJVM{r: w.r, rt: rt, own: own, lists: map[string]*listing{}, near: map[string][]string{}, want: map[string]bool{}, unread: map[string]string{},
		x: &symIndex{r: w.r, sp: w.sp, syms: map[string]sym{}, modules: map[string]*module{},
			byPkg: map[string][]*module{}, tops: map[string]map[string][]*module{}, types: map[string]sym{}}}
	if len(p.units()) > 0 {
		p.find(kept)
	} else if w.r.Of == "java" {
		return
	}
	w.peers = p
}

// units is the units of every peer.
func (p *peersJVM) units() []string {
	var out []string
	for _, l := range Peers(p.r.Of) {
		out = append(out, p.r.PeerUnits[l]...)
	}
	return out
}

// find reads the peers the files kept lead to, what is close by before what
// is looked for: the files' own directories and packages, what they name
// beside those, then the same in the units and in the modules found.
func (p *peersJVM) find(kept []scanned) {
	n := len(kept)
	p.files, p.bytes = min(maxPeerFiles, 256+2*n), min(maxPeerBytes, 2<<20+n<<15)
	p.dirs = min(maxPeerDirs, 1024+16*n)
	for _, s := range kept {
		p.readDir(s.at.dir())
		p.readPackages(rootJVM(s.at), s.at.pkg, 1)
	}
	for _, s := range kept {
		p.readUsed(rootJVM(s.at), s)
	}
	seen := map[string]bool{}
	add := func(dirs []string) {
		for _, d := range dirs {
			if !seen[d] {
				seen[d] = true
				p.far = append(p.far, d)
			}
		}
	}
	for _, u := range slices.Concat(p.r.Units, p.units()) {
		add(p.sourcesOf(path.Join(u, "src/main")))
	}
	add(p.modules(min(maxPeerWalk, 256+4*n)))
	for _, s := range kept {
		p.readPackages("", s.at.pkg, 1)
	}
	for _, s := range kept {
		p.readUsed("", s)
	}
}

// readUsed reads the packages the imports, the calls and the headers of s
// name, at root.
func (p *peersJVM) readUsed(root string, s scanned) {
	for _, b := range s.f.binds {
		p.readPackages(root, b.spec, maxSegments)
		if p.r.Of == "scala" && s.at.pkg != "" { // a name the file's own package holds
			p.readPackages(root, s.at.pkg+"."+b.spec, maxSegments)
		}
	}
	for _, c := range s.f.calls {
		if strings.Contains(c.Recv, ".") {
			p.readPackages(root, c.Recv, maxSegments)
		}
	}
	for _, sr := range s.f.supers {
		if strings.Contains(sr.Raw, ".") {
			p.readPackages(root, sr.Raw, maxSegments)
		}
	}
}

// peer is the spec of the peer a file of that name is of, nil for one of no
// other language that has a unit.
func (p *peersJVM) peer(name string) *spec {
	sp := specFor(name)
	if sp == nil || !isJVMLang(sp.lang) || sp.lang == p.r.Of || len(p.r.PeerUnits[sp.lang]) == 0 || gradleScript(name) {
		return nil
	}
	return sp
}

// list is what the directory dir holds, nil for what is none or is past the
// cap. It is reached only by names another listing gave, so no link is
// followed to it, and it names no directory an index skips by its name.
func (p *peersJVM) list(dir string) *listing {
	if l, ok := p.lists[dir]; ok {
		return l
	}
	if p.dirs <= 0 {
		return nil
	}
	p.dirs--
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
		switch {
		case e.IsDir():
			if !strings.HasPrefix(name, ".") && name != "node_modules" && name != "__pycache__" {
				l.dirs = append(l.dirs, name)
			}
		case e.Type().IsRegular() && p.peer(name) != nil:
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

// modules is where the packages of each module in the peers' units start:
// the directories of source in its src, but a test's. It looks in most
// directories, those nearest a unit's own first, so that one deep part of a
// repository leaves room for the others.
func (p *peersJVM) modules(most int) []string {
	type place struct {
		dir   string
		depth int
	}
	var next []place
	var out []string
	seen := map[string]bool{}
	add := func(dir string, depth int) {
		if !seen[dir] {
			seen[dir] = true
			next = append(next, place{dir, depth})
		}
	}
	for _, u := range p.units() {
		add(path.Clean(u), 0)
	}
	for ; len(next) > 0 && most > 0; most-- {
		in := next[0]
		next = next[1:]
		for _, d := range p.dirsOf(in.dir) {
			at := path.Join(in.dir, d)
			switch {
			case d == "src":
				for _, set := range p.dirsOf(at) {
					if set == "main" || strings.HasSuffix(set, "Main") {
						out = append(out, p.sourcesOf(path.Join(at, set))...)
					}
				}
			case d == "target", d == "build", d == "testdata", in.depth >= maxPeerDepth:
			default:
				add(at, in.depth+1)
			}
		}
	}
	return out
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
// start at root: there, beside it, and in its module's main source; or, for
// no root, in the units and every module found.
func (p *peersJVM) rootsOf(root string) []string {
	if root == "" {
		return p.far
	}
	if out, ok := p.near[root]; ok {
		return out
	}
	out := []string{root}
	if sourceDirJVM(path.Base(root)) {
		set := path.Dir(root)
		for _, d := range slices.Concat(p.sourcesOf(set), p.sourcesOf(path.Join(path.Dir(set), "main"))) {
			if !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	p.near[root] = out
	return out
}

// readPackages reads the peers in the package spec and in each around it, n
// of them at most, at the places of root (rootsOf): where the package ends
// and the types start a name does not say.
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

// readDir reads each peer in the directory dir that is in a unit of its
// language, once.
func (p *peersJVM) readDir(dir string) {
	l := p.at(".", dir)
	if l == nil {
		return
	}
	for _, name := range l.files {
		rel := path.Join(dir, name)
		sp := p.peer(name)
		if sp == nil || p.x.modules[rel] != nil {
			continue
		}
		unit, ok := unitOf(p.r.PeerUnits[sp.lang], rel)
		if !ok {
			continue // no index holds it
		}
		if p.files <= 0 || p.bytes <= 0 {
			return
		}
		p.files--
		p.read(sp, unit, rel)
	}
}

// read takes in what the peer rel, a file of sp in the unit, declares. One
// that cannot be read declares nothing, and is still a file an import may
// end at.
func (p *peersJVM) read(sp *spec, unit, rel string) {
	at := place{stem: strings.TrimSuffix(rel, sp.suffix(rel)), unit: unit}
	m := &module{at: place{stem: rel, unit: unit}}
	p.x.modules[rel] = m
	var f File
	b, err := rootio.ReadRegular(p.rt, filepath.FromSlash(rel), maxSourceBytes)
	if err == nil {
		p.bytes -= len(b)
		f, err = scanParts(rel, b, false, false)
	}
	if err != nil {
		if _, ok := p.unread[at.stem]; !ok {
			p.unread[at.stem] = rel
		}
		return
	}
	if m.at.pkg = f.Package; f.Package != "" {
		p.x.byPkg[f.Package] = append(p.x.byPkg[f.Package], m)
	}
	of := Resolver{Of: sp.lang}
	facade, faced := facadeKotlin(at.stem), false
	for _, d := range f.Decls {
		id := of.symbol(sp, at, d)
		p.declare(m, d.Qual, d.Kind, id)
		p.x.keepType(rel, d.Qual, d.Kind, id)
		if d.Qual == d.Name && (d.Kind == "class" || d.Kind == "type") {
			m.types = append(m.types, d.Name)
		}
		if sp.lang != "kotlin" {
			continue
		}
		// The names Java and Scala know what a Kotlin file and object hold by.
		if d.Kind == "func" {
			p.declare(m, facade+"."+d.Name, "method", id)
			if !faced {
				faced = true
				m.types = append(m.types, facade)
			}
		}
		if d.Kind == "method" {
			p.declare(m, outer(d.Qual)+".INSTANCE."+d.Name, "method", id)
			p.declare(m, outer(d.Qual)+".Companion."+d.Name, "method", id)
		}
	}
}

// facadeKotlin is the class Kotlin compiles the functions of the file at
// stem into: the file's name with its first letter a capital, and Kt.
func facadeKotlin(stem string) string {
	name := path.Base(stem)
	first, n := utf8.DecodeRuneInString(name)
	return string(unicode.ToUpper(first)) + name[n:] + "Kt"
}

// declare keeps the declaration qual of the peer m, the first of its name.
func (p *peersJVM) declare(m *module, qual, kind string, id graph.ID) {
	key := m.at.stem + "\x00" + qual
	if _, ok := p.x.syms[key]; !ok && (kind == "func" || kind == "class" || kind == "method" || kind == "type") {
		p.x.syms[key] = sym{id, kind, m.at.stem, qual}
	}
}
