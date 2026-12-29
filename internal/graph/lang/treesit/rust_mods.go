package treesit

import (
	"path"
	"slices"
	"strings"
)

// The modules of a Rust crate are a tree of files: a module's file lies in the
// directory of the module that declares it, unless a path attribute names
// another. What is here says where in that tree a file stands, and so where a
// path from it leads.

// crateRust is where a file stands in its crate: the directory its own modules
// lie in, whether it is a crate's root, and the directories a path from crate
// may start at, the likeliest first.
type crateRust struct {
	own  string
	root bool
	from []string
}

// standsRust is the crateRust of the file at at, by the layout Cargo reads.
// The crate is under the first directory named src; and each file of a
// tests, an examples, a benches or a src/bin directory is a crate of its own,
// as each directory there is that holds a main. Where no directory says so,
// the crate is the unit's src or the unit.
func standsRust(at place) crateRust {
	stem := at.stem
	if at.as != "" {
		stem = at.as
	}
	base, dir := path.Base(stem), path.Dir(stem)
	c := crateRust{own: stem}
	first := base == "lib" || base == "main"
	if first || base == "mod" {
		c.own = dir
	}
	parts := strings.Split(strings.TrimPrefix(stem, at.unit+"/"), "/")
	i := slices.IndexFunc(parts[:len(parts)-1], func(s string) bool {
		return s == "src" || s == "tests" || s == "examples" || s == "benches"
	})
	if i < 0 {
		if base == "build" && dir == path.Clean(at.unit) {
			c.own, first = dir, true
		}
		if c.root = first; first {
			c.from = []string{dir}
		} else {
			c.from = []string{path.Join(at.unit, "src"), at.unit}
		}
		return c
	}
	home, rest := path.Join(at.unit, strings.Join(parts[:i+1], "/")), parts[i+1:]
	if parts[i] == "src" && (len(rest) == 1 || rest[0] != "bin") {
		c.root, c.from = first && len(rest) == 1, []string{home}
		return c
	}
	var around []string
	if parts[i] == "src" {
		around, home, rest = []string{home}, path.Join(home, "bin"), rest[1:]
	}
	if len(rest) == 1 {
		c.own, c.root, c.from = dir, base != "mod", append([]string{home}, around...)
		return c
	}
	c.root, c.from = len(rest) == 2 && base == "main", append([]string{path.Join(home, rest[0]), home}, around...)
	return c
}

// altRust is one place a path may lead: a file's path less its suffix, and
// the names of the path left to look up in it.
type altRust struct {
	stem string
	left []string
}

// altsRust is each place spec may lead from the file at at: from the crate's
// root, the file's own module or the one above it, its longest part first, and
// then the crate's own file. A path that starts with a name is another
// crate's, and leads nowhere.
func altsRust(spec string, at place) []altRust {
	parts := segments(spec, "::")
	c := standsRust(at)
	dirs, up := c.from, false
	switch parts[0] {
	case "crate":
	case "self":
		dirs = []string{c.own}
	case "super":
		dirs, up = []string{path.Join(c.own, "..")}, true
	default:
		return nil
	}
	parts = parts[1:]
	for len(parts) > 0 && parts[0] == "super" {
		dirs, up = []string{path.Join(dirs[0], "..")}, true
		parts = parts[1:]
	}
	var out []altRust
	add := func(stem string, left []string) {
		if to, ok := at.moved[stem]; ok {
			stem = to
		}
		out = append(out, altRust{stem, left})
	}
	for _, dir := range dirs {
		for n := len(parts); n >= 0; n-- {
			add(path.Join(dir, strings.Join(parts[:n], "/")), parts[n:])
		}
		switch {
		case c.root && !up:
			add(at.stem, parts)
		case slices.Contains(c.from, dir):
			add(path.Join(dir, "lib"), parts)
			add(path.Join(dir, "main"), parts)
		}
	}
	return out
}

// targetsRust is where a Rust path may lie (altsRust), or the one file an
// attribute gives the module im declares.
func targetsRust(im Import, at place) [][]string {
	if len(im.Names) == 1 {
		return [][]string{{attrFileRust(im, at)}}
	}
	var alts []string
	for _, a := range altsRust(im.Spec, at) {
		alts = append(alts, a.stem)
	}
	if alts == nil {
		return nil
	}
	return [][]string{alts}
}

// attrFileRust is the path less its suffix of the file the attribute on the
// module im declares names: from the directory of the file it is written in,
// or, for a module inside one written in that file, from where that one's own
// files would lie.
func attrFileRust(im Import, at place) string {
	dir, parts := at.dir(), segments(im.Spec, "::")
	if len(parts) > 2 {
		at.as = ""
		dir = path.Join(standsRust(at).own, strings.Join(parts[1:len(parts)-1], "/"))
	}
	return path.Join(dir, strings.TrimSuffix(im.Names[0], ".rs"))
}

// pathAttrRust is the file the attributes of the module declared at x give it,
// nil for none. One given under a condition (cfg_attr) is not read: which holds
// the text does not say.
func (r *reader) pathAttrRust(x extent) []string {
	for k := x.name - 1; k >= 2 && r.t[k].at >= x.from; k-- {
		if r.is(k, "path") && r.is(k-1, "[") && r.is(k-2, "#") && r.is(k+1, "=") && r.isStr(k+2) {
			if to := r.t[k+2].text; to != "" && len(to) <= maxSpecBytes && !path.IsAbs(to) && strings.HasSuffix(to, ".rs") {
				return []string{to}
			}
		}
	}
	return nil
}

// selfRust is the path of names in the module written in a file at scope, from
// the file's own module.
func selfRust(scope string, names []string) []string {
	out := []string{"self"}
	if scope != "" {
		out = append(out, strings.Split(scope, ".")...)
	}
	return append(out, names...)
}

// ofFileRust is spec, written in the module at scope of a file, as the file's
// own module would write it: a super there may be the file itself.
func ofFileRust(scope, spec string) string {
	if scope == "" || !strings.HasPrefix(spec, "self::") && !strings.HasPrefix(spec, "super::") {
		return spec
	}
	names := segments(spec, "::")
	if names[0] == "self" {
		names = names[1:]
	}
	for scope != "" && len(names) > 0 && names[0] == "super" {
		scope, names = outer(scope), names[1:]
	}
	if len(names) > 0 && names[0] == "super" {
		return strings.Join(names, "::")
	}
	return strings.Join(selfRust(scope, names), "::")
}

// inline is s one name on, where that name is a module written in the file
// that takes the name after it from another, or every name of one.
func (s stepRust) inline() (stepRust, bool) {
	if len(s.names) < 2 {
		return stepRust{}, false
	}
	in := within(s.scope, s.names[0])
	if _, ok := s.m.binds[within(in, s.names[1])]; !ok && len(s.m.globs[in]) == 0 {
		return stepRust{}, false
	}
	return stepRust{m: s.m, scope: in, names: s.names[1:], globbed: s.globbed}, true
}

// filesRust is each file the start of a path from the module m may be, the
// longest first, with the names left to look up in it. The path starts with
// crate, self or super.
func (x *symIndex) filesRust(m *module, names []string) []stepRust {
	var out []stepRust
	for _, a := range altsRust(strings.Join(names, "::"), m.at) {
		if len(a.left) == 0 {
			continue // the whole path is a module, which is not called
		}
		stem, ok := x.r.first(x.sp, []string{a.stem})
		if in := x.modules[stem]; ok && in != nil {
			out = append(out, stepRust{m: in, names: a.left})
		}
	}
	return out
}

// submodsRust notes which modules may have others in files of their own: those
// whose directory holds one, or is given one by an attribute.
func (x *symIndex) submodsRust() {
	if x.sp.lang != "rust" {
		return
	}
	dirs := map[string]bool{}
	hold := func(stem string) {
		for dir := path.Dir(stem); !dirs[dir]; dir = path.Dir(dir) {
			dirs[dir] = true
		}
	}
	var moved map[string]string
	for stem, m := range x.modules {
		hold(stem)
		moved = m.at.moved
	}
	for stem := range moved {
		hold(stem)
	}
	for _, m := range x.modules {
		m.hasSubmod = dirs[standsRust(m.at).own]
	}
}

// moveRust finds the modules whose file a path attribute names, and what those
// files declare in turn, and gives each file of kept its path in its crate and
// every such module's file. The file an attribute names has its own modules
// beside it, as a mod.rs has.
func (r Resolver) moveRust(sp *spec, kept []scanned) {
	if sp.lang != "rust" {
		return
	}
	at, named, todo := map[string]int{}, map[string]bool{}, []int(nil)
	for i, s := range kept {
		at[s.at.stem] = i
		for _, im := range s.f.Imports {
			if len(im.Names) == 1 {
				named[attrFileRust(im, s.at)] = true
				todo = append(todo, i)
			}
		}
	}
	if len(todo) == 0 {
		return
	}
	// A file an attribute names is read once its own path is known.
	todo = slices.DeleteFunc(slices.Compact(todo), func(i int) bool { return named[kept[i].at.stem] })
	moved := map[string]string{}
	for n := 0; n < len(todo); n++ {
		s := kept[todo[n]]
		for _, im := range s.f.Imports {
			parts := segments(im.Spec, "::")
			attr := len(im.Names) == 1
			if len(parts) < 2 || parts[0] != "self" || !attr && s.at.as == "" {
				continue
			}
			sub, stem := strings.Join(parts[1:], "/"), ""
			if attr {
				stem = attrFileRust(im, s.at)
			} else {
				from := place{stem: s.at.stem, unit: s.at.unit}
				dir := standsRust(from).own
				if named[s.at.stem] {
					dir = s.at.dir()
				}
				stem, _ = r.first(sp, []string{path.Join(dir, sub)})
			}
			to, ok := at[stem]
			if !ok || kept[to].at.as != "" {
				continue
			}
			as := path.Join(standsRust(s.at).own, sub)
			kept[to].at.as, moved[as] = as, stem
			todo = append(todo, to)
		}
	}
	for i := range kept {
		kept[i].at.moved = moved
	}
}
