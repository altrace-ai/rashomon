package treesit

import (
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// maxCppMayTargets caps candidate method fan-out for an untyped obj.m() or
// ptr->m() call so ubiquitous method names across many headers never explode.
const maxCppMayTargets = 8

type cppMethodCand struct {
	sym     sym
	min     int
	max     int
	counted bool
}

type cppIndex struct {
	methodsByStem map[string]map[string][]cppMethodCand // stem -> method name -> declarations
	funcsByStem   map[string]map[string]sym             // stem -> func qual -> declaration
}

func isCppHeader(rel string) bool {
	switch path.Ext(rel) {
	case ".h", ".hpp", ".hh", ".hxx":
		return true
	}
	return false
}

// unifyCpp resolves C/C++ -I include paths to unique unit headers and unifies
// bodyless function and out-of-line method prototypes across umbrella headers
// (.h/.hpp/.c.h) with their unique defining translation unit (.c/.cpp) within
// each unit, eliminating header/source split-brain symbol IDs.
func (r Resolver) unifyCpp(sp *spec, files []scanned) {
	if r.Of != "cpp" || len(files) == 0 {
		return
	}
	r.resolveIncludesCpp(sp, files)
	type unitKey struct{ unit, key string }
	defs := map[unitKey][]string{}
	localDefs := map[string]map[string]bool{}
	includers := map[string][]string{}

	for _, s := range files {
		for _, im := range s.f.Imports {
			for _, alts := range sp.targets(im, s.at) {
				if hStem, ok := r.first(sp, alts); ok && hStem != s.at.stem {
					if !slices.Contains(includers[hStem], s.at.stem) {
						includers[hStem] = append(includers[hStem], s.at.stem)
					}
				}
			}
		}
		for _, d := range s.all {
			if !d.body || d.Kind != "func" && d.Kind != "method" {
				continue
			}
			if d.local {
				if d.Kind == "func" {
					if localDefs[s.at.stem] == nil {
						localDefs[s.at.stem] = map[string]bool{}
					}
					localDefs[s.at.stem][d.Qual] = true
				}
				continue
			}
			uk := unitKey{s.at.unit, d.Kind + "\x00" + d.Qual}
			if !slices.Contains(defs[uk], s.at.stem) {
				defs[uk] = append(defs[uk], s.at.stem)
			}
		}
	}

	for i := range files {
		s := &files[i]
		rewrite := func(ds []Decl) {
			for j := range ds {
				d := &ds[j]
				if d.body || d.Kind != "func" && d.Kind != "method" {
					continue
				}
				if d.local {
					if d.Kind == "func" && len(includers[s.at.stem]) == 1 {
						inc := includers[s.at.stem][0]
						if localDefs[inc][d.Qual] {
							d.stem = inc
						}
					}
					continue
				}
				cands := defs[unitKey{s.at.unit, d.Kind + "\x00" + d.Qual}]
				if len(cands) == 0 || slices.Contains(cands, s.at.stem) {
					continue
				}
				if len(cands) == 1 {
					d.stem = cands[0]
					continue
				}
				base := path.Base(s.at.stem)
				match := ""
				for _, c := range cands {
					if path.Base(c) == base {
						if match != "" {
							match = ""
							break
						}
						match = c
					}
				}
				if match != "" {
					d.stem = match
				}
			}
		}
		rewrite(s.all)
		rewrite(s.f.Decls)
		rewrite(s.f.spans)
	}
}

// resolveIncludesCpp rewrites unresolved C/C++ #include specs (such as headers
// reached via compiler -I flags like Include/Python.h or libobs/obs-module.h)
// when a unique header in the same unit matches the included suffix.
func (r Resolver) resolveIncludesCpp(sp *spec, files []scanned) {
	if r.Modules == nil {
		return
	}
	type suffixKey struct{ unit, suffix string }
	unique := map[suffixKey]string{}
	ambig := map[suffixKey]bool{}

	for _, s := range files {
		if !isCppHeader(s.rel) {
			continue
		}
		relInUnit := inUnit(sp, s.at.unit, s.at.stem)
		parts := strings.Split(relInUnit, "/")
		for k := range parts {
			suf := strings.Join(parts[k:], "/")
			sk := suffixKey{s.at.unit, suf}
			if ambig[sk] {
				continue
			}
			if prev, exists := unique[sk]; exists && prev != s.at.stem {
				delete(unique, sk)
				ambig[sk] = true
			} else {
				unique[sk] = s.at.stem
			}
		}
	}

	resolves := func(im Import, at place) bool {
		for _, alts := range sp.targets(im, at) {
			if _, ok := r.first(sp, alts); ok {
				return true
			}
		}
		return false
	}

	for i := range files {
		s := &files[i]
		remapped := map[string]string{}
		for j := range s.f.Imports {
			im := &s.f.Imports[j]
			if resolves(*im, s.at) {
				continue
			}
			clean := strings.Trim(im.Spec, "<>")
			ext := path.Ext(clean)
			less := strings.TrimSuffix(clean, ext)
			if ext == "" || less == "" {
				continue
			}
			if hStem, ok := unique[suffixKey{s.at.unit, less}]; ok {
				newSpec := inUnit(sp, s.at.unit, hStem) + ext
				remapped[im.Spec] = newSpec
				im.Spec = newSpec
			}
		}
		if len(remapped) > 0 {
			for j := range s.f.binds {
				if b := &s.f.binds[j]; b.name == includedCpp {
					if to, ok := remapped[b.spec]; ok {
						b.spec = to
					}
				}
			}
		}
	}
}

func (r Resolver) prepareCpp(sp *spec, files []scanned, x *symIndex) *cppIndex {
	if r.Of != "cpp" || x == nil {
		return nil
	}
	ci := &cppIndex{
		methodsByStem: map[string]map[string][]cppMethodCand{},
		funcsByStem:   map[string]map[string]sym{},
	}
	for _, s := range files {
		for _, d := range s.all {
			id := r.symbol(sp, s.at, d)
			switch d.Kind {
			case "method":
				if ci.methodsByStem[s.at.stem] == nil {
					ci.methodsByStem[s.at.stem] = map[string][]cppMethodCand{}
				}
				ci.methodsByStem[s.at.stem][d.Name] = append(ci.methodsByStem[s.at.stem][d.Name], cppMethodCand{
					sym:     sym{id: id, kind: "method", stem: s.at.stem, qual: d.Qual},
					min:     d.Min,
					max:     d.Max,
					counted: d.Counted,
				})
			case "func":
				if ci.funcsByStem[s.at.stem] == nil {
					ci.funcsByStem[s.at.stem] = map[string]sym{}
				}
				if _, exists := ci.funcsByStem[s.at.stem][d.Qual]; !exists {
					ci.funcsByStem[s.at.stem][d.Qual] = sym{id: id, kind: "func", stem: s.at.stem, qual: d.Qual}
				}
			}
		}
	}
	return ci
}

// refCpp records C/C++ function or method identifiers appearing in value
// position (struct/vtable/command-table initializers, callbacks, &Cls::Method).
func (c *callerCpp) refCpp(i int) {
	name := c.text(i)
	if c.named[i] || keywordCpp(name) || isKernelAttrCpp(name) || slices.Contains(builtinCpp, name) || c.is(i+1, "::") {
		return
	}
	after := i + 1
	if c.is(after, "<") && c.skip[after] > after {
		after = c.skip[after]
	}
	if c.is(after, "(") || c.in(i-1, ".", "->") {
		return
	}
	recv, from := "", i
	if c.is(i-1, "::") {
		if recv, from = c.pathCpp(i - 1); from < 0 || c.in(from-1, ".", "->") {
			return
		}
	} else if c.until[name] > i {
		return
	}
	if !c.inValuePosCpp(from, after) {
		return
	}
	c.f.fnRefs = append(c.f.fnRefs, Call{Name: name, Recv: recv, At: c.t[i].at, Line: c.t[i].line, Argc: -1})
}

func (c *callerCpp) inValuePosCpp(from, after int) bool {
	if !c.in(after, ",", "}", ")", ";", ":", "?") {
		return false
	}
	k := from - 1
	if c.is(k, "&") {
		return true
	}
	// Step over a preceding C-style cast such as (PyCFunction)os_open.
	if k >= 0 && c.is(k, ")") && c.t[k].pair < k {
		open := c.t[k].pair
		if !c.isWord(open - 1) {
			k = open - 1
			if c.is(k, "&") {
				return true
			}
		}
	}
	if c.in(k, "=", ",", "{", "(", "return", "?") {
		return true
	}
	return c.is(k, ":") && c.in(after, ",", ")", ";")
}

// cppEdges emits C/C++ MayCall edges for member invocations (obj.m() / ptr->m()
// and multi-backend #include .c implementations) and References edges for
// known functions referenced as values in tables, structs or callbacks.
func (w *writer) cppEdges(s scanned, x *symIndex) {
	if w.r.Of != "cpp" || w.cpp == nil || x == nil {
		return
	}
	m := x.modules[s.at.stem]
	if m == nil {
		return
	}
	files := x.requiredPHP(m, includedCpp)
	seen := map[[3]string]bool{}
	emit := func(src graph.ID, pred graph.Pred, dst graph.ID, line, argc int) {
		if dst == "" || dst == src {
			return
		}
		key := [3]string{string(src), string(pred), string(dst)}
		if seen[key] {
			return
		}
		seen[key] = true
		attrs := map[string]string{"line": strconv.Itoa(line)}
		if argc >= 0 {
			attrs["argc"] = strconv.Itoa(argc)
		}
		w.edge(src, pred, dst, confCall, attrs)
	}

	at := newAround(s.f.spans)
	for _, c := range s.f.calls {
		if c.Recv != "" || len(files) <= 1 {
			continue
		}
		at.to(c.At)
		src := graph.FileID(s.rel)
		if d, ok := at.inner("func", "method"); ok {
			src = w.r.symbol(w.sp, s.at, d)
		}
		primary, ok := calleeCpp(x, m, at, &c)
		if !ok || primary.kind != "func" {
			continue
		}
		for _, fm := range files {
			if alt, has := w.cpp.funcsByStem[fm.at.stem][primary.qual]; has && alt.id != primary.id {
				emit(src, graph.MayCall, alt.id, c.Line, c.Argc)
			}
		}
	}

	atMay := newAround(s.f.spans)
	for _, c := range s.f.mayCalls {
		atMay.to(c.At)
		src := graph.FileID(s.rel)
		if d, ok := atMay.inner("func", "method"); ok {
			src = w.r.symbol(w.sp, s.at, d)
		}
		var targets []graph.ID
		wantSuffix := ""
		if c.Recv != "" {
			wantSuffix = strings.TrimPrefix(c.Recv, ".") + "." + c.Name
		}
		for _, fm := range files {
			for _, cand := range w.cpp.methodsByStem[fm.at.stem][c.Name] {
				if wantSuffix != "" && cand.sym.qual != wantSuffix && !strings.HasSuffix(cand.sym.qual, "."+wantSuffix) {
					continue
				}
				if c.Argc >= 0 && cand.counted && (c.Argc < cand.min || cand.max >= 0 && c.Argc > cand.max) {
					continue
				}
				if cand.sym.id != src && !slices.Contains(targets, cand.sym.id) {
					targets = append(targets, cand.sym.id)
				}
			}
		}
		if len(targets) > 0 && len(targets) <= maxCppMayTargets {
			for _, dst := range targets {
				emit(src, graph.MayCall, dst, c.Line, c.Argc)
			}
		}
	}

	atRef := newAround(s.f.spans)
	for _, ref := range s.f.fnRefs {
		atRef.to(ref.At)
		src := graph.FileID(s.rel)
		if d, ok := atRef.inner("func", "method", "var", "const"); ok {
			src = w.r.symbol(w.sp, s.at, d)
		}
		q := ref
		to, ok := calleeCpp(x, m, atRef, &q)
		if !ok || (to.kind != "func" && to.kind != "method") {
			continue
		}
		if ref.Recv == "" && to.kind == "method" {
			// Bare unqualified method name is valid only inside its enclosing class.
			encl, inClass := atRef.inner("class", "type", "method")
			if !inClass || !strings.HasPrefix(to.qual, outer(encl.Qual)+".") && !strings.HasPrefix(to.qual, encl.Qual+".") {
				continue
			}
		}
		emit(src, graph.References, to.id, ref.Line, -1)
	}
}
