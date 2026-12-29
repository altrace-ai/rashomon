package treesit

import (
	"path"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/pylite"
)

// keywordKotlin reports whether a word is Kotlin's own: it calls nothing and
// names no declaration.
func keywordKotlin(s string) bool {
	switch s {
	case "as", "break", "catch", "class", "constructor", "continue", "do", "else", "false", "finally", "for", "fun", "if", "import",
		"in", "init", "interface", "is", "null", "object", "package", "return", "super", "this", "throw", "true", "try", "typealias",
		"typeof", "val", "var", "when", "while":
		return true
	}
	return false
}

// readKotlin reads a Kotlin file: its package, its imports, its
// declarations.
func readKotlin(r *reader) error { return r.readJVM() }

// gradleScript reports whether the file name is a build's own script. Its
// suffix is Kotlin's, and it is no source of the project it builds: a
// project of Java alone is no project of Kotlin for being built by one.
func gradleScript(name string) bool { return strings.HasSuffix(name, ".gradle.kts") }

// targetsScala is where a Scala import may lie (targetsJVM).
func targetsScala(im Import, at place) [][]string { return targetsJVM(im, at, "src/main/scala") }

// targetsKotlin is where a Kotlin import may lie (targetsJVM): the layout
// Android's projects share keeps Kotlin beside Java.
func targetsKotlin(im Import, at place) [][]string {
	return targetsJVM(im, at, "src/main/kotlin", "src/main/java")
}

// targetsJVM is where an import may lie, by the rule of targetsJava: under
// the directory the file's own packages start at, or under one of dirs in
// any unit, by its longest part that is a file.
func targetsJVM(im Import, at place, dirs ...string) [][]string {
	roots := []string{rootJVM(at)}
	for _, d := range dirs {
		roots = append(roots, path.Join(at.unit, d))
	}
	for _, u := range at.units {
		for _, d := range dirs {
			if u != at.unit {
				roots = append(roots, path.Join(u, d))
			}
		}
	}
	parts := segments(strings.TrimSuffix(strings.TrimSuffix(im.Spec, ".*"), "._"), ".")
	var alts []string
	for n := len(parts); n > 0; n-- {
		rel := strings.Join(parts[:n], "/")
		for _, root := range roots {
			alts = append(alts, path.Join(root, rel))
		}
	}
	return [][]string{alts}
}

// rootJVM is the directory the packages of the file at at start at: above
// the directories its package names, or, of a file whose directories leave a
// part of its package out, the source directory the build tools' layout
// gives it. It is the file's own directory where neither says.
func rootJVM(at place) string {
	dir, pkg := at.dir(), strings.ReplaceAll(at.pkg, ".", "/")
	if dir == pkg {
		return "."
	}
	if root, ok := strings.CutSuffix(dir, "/"+pkg); ok {
		return root
	}
	for d := dir; d != "." && d != "/"; d = path.Dir(d) {
		if sourceDirJVM(path.Base(d)) && path.Base(path.Dir(path.Dir(d))) == "src" {
			return d
		}
	}
	return dir
}

// sourceDirJVM reports whether a directory of that name holds the source of
// one of the JVM's languages, by the layout the build tools share.
func sourceDirJVM(name string) bool {
	return name == "java" || name == "kotlin" || name == "scala" || strings.HasPrefix(name, "scala-")
}

// routed is a type of a file the walk of contractsJVM is in: the token it
// ends at, and the path it states for its routes.
type routed struct {
	end  int
	base statedPath
}

// statedPath is the path a type or a function states for its routes: whether
// it states one, and whether that one is no literal, and so not known.
type statedPath struct {
	text           string
	stated, unread bool
}

// annotatedRoute is what the annotations before the keyword at at say of a
// route: its method, "" for none, its path, and the token to place it at.
type annotatedRoute struct {
	at, verbAt int
	verb       string
	path       statedPath
}

// exposeJVM writes the route of a function whose annotations say p, in a
// type of the path base. Where neither states a path, or one states what is
// no literal, it writes none: a sub-resource is served under a path that
// another class gives it, and / is not it.
func (r *reader) exposeJVM(p annotatedRoute, base statedPath) {
	if p.verb == "" || !base.stated && !p.path.stated || base.unread || p.path.unread {
		return
	}
	if len(base.text) <= maxContractBytes && len(p.path.text) <= maxContractBytes {
		r.expose(p.verb, joined(base.text, p.path.text), p.verbAt)
	}
}

// contractsJVM reads what Scala and Kotlin write a contract by and no other
// language here does: the annotations of JAX-RS, the routes of Play, and the
// tables a data frame is read from and written to by name.
func contractsJVM(r *reader) {
	var in []routed
	var p annotatedRoute
	indent := 0
	for i := 0; i < len(r.t); i++ {
		if r.t[i].first {
			indent = r.t[i].col
		}
		for n := len(in); n > 0 && in[n-1].end <= i; n-- {
			in = in[:n-1]
		}
		if r.is(i, "@") {
			p = r.routeJVM(i, r.headJVM(i, len(r.t)))
			i = p.at - 1
			continue
		}
		if !r.isWord(i) {
			continue
		}
		own := p.at == i && i > 0
		switch r.opensJVM(i) {
		case "type":
			k := i + 1
			if r.isWord(k) {
				k++
			}
			if lo, hi, _ := r.headerJVM(k, len(r.t), indent); lo < hi {
				t := routed{end: hi}
				if own {
					t.base = p.path
				}
				in = append(in, t)
			}
		case "func":
			if own {
				var base statedPath
				if n := len(in); n > 0 {
					base = in[n-1].base
				}
				r.exposeJVM(p, base)
			}
		case "":
			r.playJVM(i)
			r.frameJVM(i)
		}
	}
}

// verbJVM reports whether a name is a method as JAX-RS and Play spell it.
func verbJVM(name string) bool {
	switch name {
	case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS":
		return true
	}
	return false
}

// routeJVM is what the annotations from i to before k say of a route, in
// whatever order they stand. A method JAX-RS names takes no argument: one
// that is given a path is that of a request a client sends (Retrofit), which
// serves nothing.
func (r *reader) routeJVM(i, k int) annotatedRoute {
	p := annotatedRoute{at: k}
	for ; i < k; i++ {
		if !r.is(i, "@") || !r.isWord(i+1) {
			continue
		}
		next := r.pathEndJVM(i + 1)
		switch name := r.text(next - 1); {
		case verbJVM(name):
			if !r.is(next, "(") || r.is(next+1, ")") {
				p.verb, p.verbAt = name, i
			}
		case name == "Path":
			text := r.annotationText(next)
			p.path = statedPath{text: text, stated: true, unread: text == "" && !r.isStr(next+1)}
		}
		i = next - 1
	}
	return p
}

// playJVM reads a route of Play's: a method and its path, as a case of a
// router or first on a line. The same call anywhere else is a client's or a
// test's as often.
func (r *reader) playJVM(i int) {
	if !r.scala() || !verbJVM(r.text(i)) || !r.is(i+1, "(") || !r.isStr(i+2) || !r.is(i+3, ")") || !r.is(i-1, "case") && !r.t[i].first {
		return
	}
	if p, base, ok := r.address([2]int{i + 2, i + 3}); ok && base == "" {
		r.expose(r.text(i), p, i)
	}
}

// frameJVM reads a table a data frame is read from or written to by its
// name: a literal with nothing put into it, by the rule a name in SQL is
// kept by.
func (r *reader) frameJVM(i int) {
	pred := graph.Reads
	switch r.text(i) {
	case "saveAsTable":
		pred = graph.Writes
	case "table":
	default:
		return
	}
	if !r.is(i-1, ".") || !r.is(i+1, "(") || !r.isStr(i+2) || !r.in(i+3, ")", ",") {
		return
	}
	name := r.t[i+2].text
	if len(name) > maxContractBytes || strings.Contains(name, "$") {
		return
	}
	if got := pylite.SQLTables("SELECT a FROM " + name); len(got) == 1 && got[0].Name == name {
		r.contract(Contract{Kind: kindTable, Name: name, Pred: pred}, i+2)
	}
}
