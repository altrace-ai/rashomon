package treesit

import (
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// What the peers an Extract has read (jvm_peers.go) are used for: the imports
// and the calls of its own files that end in them.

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
	if len(p.unread) == 0 {
		return "", false
	}
	roots := slices.Concat(p.rootsOf(rootJVM(m.at)), p.far)
	for s, n := spec, 0; s != "" && n < maxSegments; s, n = outer(s), n+1 {
		rel := strings.ReplaceAll(s, ".", "/")
		for _, base := range roots {
			if to, ok := p.unread[path.Join(base, rel)]; ok {
				return p.module(to), true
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
		if _, ok := x.sym(t.stem, t.qual, "class", "type", "method"); ok || !strings.Contains(t.qual, ".") {
			return t.stem, true
		}
	}
	s, ok := x.funcOf(m, outer(spec), spec[strings.LastIndexByte(spec, '.')+1:])
	return s.stem, ok
}

// peerCallee is the declaration of another language the call c is of, where
// the file's own, x, holds neither it nor the type it is called on.
func (w *writer) peerCallee(x *symIndex, m *module, at *around, c *Call) (sym, bool) {
	if w.peers == nil || len(w.peers.x.modules) == 0 || x.holds(m, at, c) {
		return sym{}, false
	}
	return w.sp.callee(w.peers.x, m, at, c)
}

// holds reports whether the type the call c is made on, or makes, is one x
// declares. A method such a type is not seen to have is one it inherits, and
// is of no other type of its name.
func (x *symIndex) holds(m *module, at *around, c *Call) bool {
	name := c.Recv
	switch c.Recv {
	case "this":
		return true
	case madeJava:
		name = c.Name
	case "":
		if x.sp.lang == "java" {
			return false // a method's name, and no type's
		}
		name = c.Name
	}
	d, _ := at.inner("class", "type")
	return slices.ContainsFunc(x.placesJVM(m, d.Qual, name), func(t typeAt) bool {
		if _, ok := x.sym(t.stem, t.qual, "class", "type"); ok {
			return true
		}
		return !strings.Contains(t.qual, ".") && (t.stem != m.at.stem || x.topOf(m, m.at.pkg, t.qual) == m)
	})
}
