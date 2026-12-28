package wiregraph

import (
	"cmp"
	"path"
	"strings"
)

// PyO3Export is one Rust item a crate hands to Python.
type PyO3Export struct {
	Kind   string // "function", "class", "method" or "module"
	Name   string // as Rust has it
	PyName string // as Python has it
	Class  string // the Rust type a method is of
	Module string // the Python module it is in, "" where the file does not say
	Path   string
	Line   int
}

// ExtractPyO3Exports is every item src exports to Python through PyO3, in its
// order. A constructor's PyName is __new__.
func ExtractPyO3Exports(rel string, src []byte) []PyO3Export {
	r := readRust(rel, src)
	out := r.exports()
	joinModules(out, r.registered(), "")
	return out
}

// rustReader reads one Rust file for its PyO3 items.
type rustReader struct {
	rel   string
	t     text
	found []rustItem
	mods  []rustModule
	regs  []rustItem // a name handed to a module, by where that is done
}

type rustItem struct {
	exp PyO3Export
	at  int
}

// rustModule is the tokens a #[pymodule]'s body is between.
type rustModule struct {
	name     string
	from, to int
}

func readRust(rel string, src []byte) *rustReader {
	r := &rustReader{rel: rel}
	if !strings.Contains(string(src), "py") {
		return r
	}
	r.t = lex(string(src), rust, 1)
	for i := 0; i < len(r.t); {
		if r.t.is(i, "#") && r.t.is(i+1, "[") {
			i = r.item(i)
			continue
		}
		r.registration(i)
		i++
	}
	return r
}

// item reads the item the attributes at i are on, and returns the index after
// the attributes, so what is inside the item is read in its turn.
func (r *rustReader) item(i int) int {
	t, end := r.t, attrsEnd(r.t, i)
	attrs, k := t[i:end], declAt(t, end)
	switch {
	case (has(attrs, "pyfunction") || has(attrs, "pyfn")) && t.is(k, "fn"):
		r.export("function", "", i, end, k+1)
	case has(attrs, "pyclass") && (t.is(k, "struct") || t.is(k, "enum")):
		r.export("class", "", i, end, k+1)
	case has(attrs, "pymodule") && (t.is(k, "fn") || t.is(k, "mod")):
		if e, ok := r.export("module", "", i, end, k+1); ok {
			open := bodyOf(t, k)
			r.mods = append(r.mods, rustModule{e.PyName, open, t.end(open)})
		}
	case has(attrs, "pymethods") && t.is(k, "impl"):
		r.methods(k)
	case has(attrs, "pymodule_export") && t.is(k, "use"):
		for j := k + 1; j < len(t) && !t.is(j, ";"); j++ {
			if t.isWord(j) && (t.is(j+1, ",") || t.is(j+1, "}") || t.is(j+1, ";")) {
				r.regs = append(r.regs, rustItem{PyO3Export{Name: t[j].s}, j})
			}
		}
	}
	return end
}

func attrsEnd(t text, i int) int {
	for t.is(i, "#") && t.is(i+1, "[") {
		i = t.past(i + 1)
	}
	return min(i, len(t))
}

// declAt is the index of the word that says what the item at i is.
func declAt(t text, i int) int {
	for ; t.in(i); i++ {
		switch {
		case t.is(i, "pub"):
			if t.is(i+1, "(") {
				i = t.past(i+1) - 1
			}
		case t.is(i, "async"), t.is(i, "unsafe"), t.is(i, "const"), t.is(i, "extern"), t.isStr(i):
		default:
			return i
		}
	}
	return i
}

// bodyOf is the brace that opens the body of the item at i, or where the item
// ends with none.
func bodyOf(t text, i int) int {
	for i < len(t) && !t.is(i, "{") && !t.is(i, ";") {
		i = t.past(i)
	}
	return i
}

// export records the item named at k whose attributes are in [from, end).
func (r *rustReader) export(kind, class string, from, end, k int) (PyO3Export, bool) {
	t := r.t
	if t.is(k, "r") && t.is(k+1, "#") { // r#type
		k += 2
	}
	if !t.isWord(k) {
		return PyO3Export{}, false
	}
	e := PyO3Export{Kind: kind, Name: t[k].s, Class: class, Path: r.rel, Line: t[k].line}
	e.PyName = cmp.Or(pyName(t, from, end), e.Name)
	r.found = append(r.found, rustItem{e, k})
	return e, true
}

// pyName is the name the attributes in [from, end) give an item, "" for none:
// name = "..." of the attribute itself, never of a signature inside it.
func pyName(t text, from, end int) string {
	for i := from; i < end; i++ {
		if !t.isWord(i) || !t.is(i+1, "(") {
			continue
		}
		switch t[i].s {
		case "pyo3", "pyfunction", "pyclass", "pymodule":
			for j := i + 2; j < min(t.end(i+1), end); j = t.past(j) {
				if t.is(j, "name") && t.is(j+1, "=") && t.isStr(j+2) {
					return t[j+2].s
				}
			}
		}
	}
	return ""
}

// methods reads the functions of the impl at i.
func (r *rustReader) methods(i int) {
	t, open := r.t, bodyOf(r.t, i)
	class := ""
	for j := i + 1; j < open && !t.is(j, "where"); j++ {
		if t.isWord(j) && !t.is(j-1, "'") && (j+1 == open || t.is(j+1, "<")) {
			class = t[j].s
		}
	}
	end := t.end(open)
	for j := open + 1; j < end; {
		from := j
		j = attrsEnd(t, j)
		k := declAt(t, j)
		if !t.is(k, "fn") {
			j = max(t.past(j), from+1)
			continue
		}
		if _, ok := r.export("method", class, from, j, k+1); ok {
			e := &r.found[len(r.found)-1].exp
			e.PyName = methodName(t, from, j, *e)
		}
		j = t.past(bodyOf(t, k))
	}
}

// methodName is what Python calls the method e.
func methodName(t text, from, end int, e PyO3Export) string {
	attrs := t[from:min(end, len(t))]
	switch {
	case has(attrs, "new"):
		return "__new__"
	case e.PyName != e.Name:
		return e.PyName
	}
	for i := range attrs {
		if !attrs.is(i, "getter") && !attrs.is(i, "setter") {
			continue
		}
		if attrs.is(i+1, "(") && attrs.isWord(i+2) {
			return attrs[i+2].s
		}
		return strings.TrimPrefix(e.Name, attrs[i].s[:3]+"_")
	}
	return e.Name
}

// registration records the name wrap_pyfunction!(name) or add_class::<Name>
// at i hands to a module.
func (r *rustReader) registration(i int) {
	t, at := r.t, -1
	switch {
	case (t.is(i, "wrap_pyfunction") || t.is(i, "wrap_pyfunction_bound")) && t.is(i+1, "!"):
		at = i + 3
	case t.is(i, "add_class") && t.is(i+1, ":") && t.is(i+2, ":") && t.is(i+3, "<"):
		at = i + 4
	}
	if at < 0 || !t.isWord(at) {
		return
	}
	for t.is(at+1, ":") && t.is(at+2, ":") && t.isWord(at+3) {
		at += 3
	}
	r.regs = append(r.regs, rustItem{PyO3Export{Name: t[at].s}, i})
}

// moduleAt is the innermost module whose body holds the token at i.
func (r *rustReader) moduleAt(i int) string {
	name := ""
	for _, m := range r.mods {
		if m.from < i && i < m.to {
			name = m.name
		}
	}
	return name
}

// exports is the file's items, each with the module it is written inside.
func (r *rustReader) exports() []PyO3Export {
	var out []PyO3Export
	for _, f := range r.found {
		f.exp.Module = r.moduleAt(f.at)
		if f.exp.Kind == "module" {
			f.exp.Module = f.exp.PyName
		}
		out = append(out, f.exp)
	}
	return out
}

// registered is the module each name the file registers is handed to.
func (r *rustReader) registered() map[string]string {
	out := map[string]string{}
	for _, g := range r.regs {
		if mod := r.moduleAt(g.at); mod != "" && out[g.exp.Name] == "" {
			out[g.exp.Name] = mod
		}
	}
	return out
}

// joinModules sets the module of each export that has none: the one its name
// is registered to, or only. A method is in its class's.
func joinModules(es []PyO3Export, regs map[string]string, only string) {
	classes := map[string]string{}
	for i := range es {
		e := &es[i]
		if e.Kind == "method" {
			continue
		}
		e.Module = cmp.Or(e.Module, regs[e.Name], only)
		if e.Kind == "class" {
			classes[e.Name] = e.Module
		}
	}
	for i := range es {
		if es[i].Kind == "method" {
			es[i].Module = cmp.Or(es[i].Module, classes[es[i].Class])
		}
	}
}

// pyImport is one module a Python file imports, and the names it takes from
// it, none for a plain import.
type pyImport struct {
	module string // with no leading dot
	dots   int
	names  []tok
	line   int
}

// pyImports is every import statement of src.
func pyImports(src []byte) []pyImport {
	if !strings.Contains(string(src), "import") {
		return nil
	}
	t := lex(string(src), python, 1)
	var out []pyImport
	for i := range t {
		if !t[i].first && !t.is(i-1, ";") && !t.is(i-1, ":") {
			continue
		}
		switch {
		case t.is(i, "import"):
			for j := i + 1; t.isWord(j) && !newStatement(t, j); j++ {
				im := pyImport{line: t[i].line}
				im.module, j = dotted(t, j)
				if out = append(out, im); t.is(j, "as") {
					j += 2
				}
				if !t.is(j, ",") {
					break
				}
			}
		case t.is(i, "from"):
			im, j := pyImport{line: t[i].line}, i+1
			for ; t.is(j, "."); j++ {
				im.dots++
			}
			if !t.is(j, "import") {
				im.module, j = dotted(t, j)
			}
			if t.is(j, "import") {
				im.names = importNames(t, j+1)
				out = append(out, im)
			}
		}
	}
	return out
}

func newStatement(t text, i int) bool {
	return !t.in(i) || t[i].first && !t.is(i-1, `\`) || t.is(i, ";")
}

// importNames is the names after import at i, "*" for all, what each is
// renamed to left out.
func importNames(t text, i int) []tok {
	end := len(t)
	bracket := t.is(i, "(")
	if bracket {
		end = t.end(i)
		i++
	}
	var out []tok
	for ; i < end && (bracket || !newStatement(t, i)); i++ {
		if t.is(i, "as") {
			i++
		} else if t.isWord(i) || t.is(i, "*") {
			out = append(out, t[i])
		}
	}
	return out
}

// pyLink is one export an import names, and the line it is named on.
type pyLink struct {
	exp  PyO3Export
	line int
}

// linksOf is the exports of crates the import im of the file at rel names.
func linksOf(crates []*crate, rel string, im pyImport, files map[string][]byte) []pyLink {
	var out []pyLink
	_, last := cutLast(im.module)
	for _, c := range nearest(crates, rel, last) {
		if pythonModule(rel, im.dots, im.module, files) {
			break
		}
		if len(im.names) == 0 {
			out = append(out, pyLink{c.modules[last], im.line})
		}
		for _, n := range im.names {
			out = append(out, c.named(last, n)...)
		}
	}
	for _, n := range im.names { // from package import module
		full := strings.TrimPrefix(im.module+"."+n.s, ".")
		for _, c := range nearest(crates, rel, n.s) {
			if n.s != last && !pythonModule(rel, im.dots, full, files) {
				out = append(out, pyLink{c.modules[n.s], n.line})
			}
		}
	}
	return out
}

// named is what the name n taken from the module mod is, or the module itself
// for a name no export is seen to have: a constant, a submodule, or all.
func (c *crate) named(mod string, n tok) []pyLink {
	var out []pyLink
	for _, e := range c.exports {
		if e.Module == mod && e.PyName == n.s && (e.Kind == "function" || e.Kind == "class") {
			out = append(out, pyLink{e, n.line})
		}
	}
	if len(out) == 0 {
		out = append(out, pyLink{c.modules[mod], n.line})
	}
	return out
}

// nearest is the crates with a module of that name, those that share the most
// of the importing file's path where there are more than one: each package of a
// repository may have its own _native.
func nearest(crates []*crate, rel, module string) []*crate {
	var out []*crate
	best := -1
	for _, c := range crates {
		if _, ok := c.modules[module]; !ok {
			continue
		}
		n, dirs := 0, strings.Split(rel, "/")
		for _, s := range strings.Split(c.dir, "/") {
			if n >= len(dirs)-1 || dirs[n] != s {
				break
			}
			n++
		}
		if n > best {
			best, out = n, nil
		}
		if n == best {
			out = append(out, c)
		}
	}
	return out
}

// pythonModule reports whether a module imported by the file at rel is one of
// files, and so is no extension of the same name.
func pythonModule(rel string, dots int, module string, files map[string][]byte) bool {
	at := strings.ReplaceAll(module, ".", "/")
	held := func(p string) bool { return files[p+".py"] != nil || files[p+"/__init__.py"] != nil }
	dir := path.Dir(rel)
	if dots > 0 {
		for ; dots > 1; dots-- {
			dir = path.Dir(dir)
		}
		return held(path.Join(dir, at))
	}
	if held(at) || held("src/"+at) || held(path.Join(dir, at)) {
		return true
	}
	if !strings.Contains(at, "/") {
		return false
	}
	for p := range files {
		if strings.HasSuffix(p, "/"+at+".py") || strings.HasSuffix(p, "/"+at+"/__init__.py") {
			return true
		}
	}
	return false
}
