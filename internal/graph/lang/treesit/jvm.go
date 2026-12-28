package treesit

import "strings"

// readJVM reads a file in one pass for its packages and imports, wherever an
// import is written, and in another for its declarations (scala.go).
func (r *reader) readJVM() error {
	closed := 0 // the end of a package written with braces, past which another is a second one
	for i := 0; i < len(r.t); i++ {
		if !r.t[i].first && !r.in(i-1, ";", "{", "=>") || !r.isWord(i+1) {
			continue
		}
		switch r.text(i) {
		case "import":
			i = max(i, r.importJVM(i)-1)
		case "package":
			if r.is(i+1, "object") {
				continue
			}
			k := r.pathEndJVM(i + 1)
			if closed == 0 || i < closed {
				r.f.Package = r.packageJVM(i+1, k)
			}
			if r.is(k, "{") {
				closed = max(closed, r.t[k].pair)
			}
			i = k - 1
		}
	}
	r.scopeJVM(0, len(r.t), "")
	return nil
}

// pathEndJVM is the token after the names joined by dots from i.
func (r *reader) pathEndJVM(i int) int {
	for r.isWord(i) && r.is(i+1, ".") && r.isWord(i+2) {
		i += 2
	}
	return i + 1
}

// packageJVM is the package whose name is from i to k, in the one stated
// before it: Scala's clauses follow one another, each inside the last.
func (r *reader) packageJVM(i, k int) string {
	var name spelling
	if r.scala() && r.f.Package != "" {
		name.add(r.f.Package + ".")
	}
	for ; i < k; i++ {
		name.add(untick(r.text(i)))
	}
	return name.String()
}

func untick(name string) string { return strings.Trim(name, "`") }

// importJVM reads the import at i, of one path or of several with a comma
// between, and is the token after it.
func (r *reader) importJVM(i int) int {
	line := r.t[i].line
	for i++; ; i++ {
		if i = r.importedJVM(i, line); !r.is(i, ",") {
			return i
		}
	}
}

// importedJVM reads one path of an import from k: a name, with another given
// it, every name of what the path leads to, or a list of them in braces.
func (r *reader) importedJVM(k, line int) int {
	var path spelling
	for ; ; k += 2 {
		switch {
		case r.is(k, "{"):
			r.importListJVM(path.String(), k, line)
			return r.past(k)
		case r.in(k, "_", "*"), r.scala() && r.is(k, "given") && !r.is(k+1, "."):
			r.bindJVM(path.String(), r.text(k), "*", line)
			return k + 1
		case !r.isWord(k):
			return k
		case r.is(k+1, "."):
			if !r.is(k, "_root_") {
				path.add(untick(r.text(k)) + ".")
			}
			continue
		}
		name, local, next := r.text(k), r.text(k), k+1
		if r.is(next, "as") && r.isWord(next+1) && !r.t[next].first {
			local, next = r.text(next+1), next+2
		}
		r.bindJVM(path.String(), name, local, line)
		return next
	}
}

// importListJVM reads the names the brace at open lists, all of the path
// before it: each by itself, with another name given it, left out by an
// underscore given it, or every other one.
func (r *reader) importListJVM(path string, open, line int) {
	end := r.t[open].pair
	for i := open + 1; i < end; {
		switch {
		case r.in(i, "_", "*", "given"):
			r.bindJVM(path, r.text(i), "*", line)
		case !r.isWord(i):
		case r.in(i+1, "=>", "as") && !r.is(i+2, "_") && r.isWord(i+2):
			r.bindJVM(path, r.text(i), r.text(i+2), line)
		case !r.in(i+1, "=>", "as"):
			r.bindJVM(path, r.text(i), r.text(i), line)
		}
		k := r.find(i, end, ",")
		if k < 0 {
			return
		}
		i = k + 1
	}
}

// bindJVM keeps the import of name at the end of path, a dot after each of
// its parts, and the name it has here, "*" for every name of the path.
func (r *reader) bindJVM(path, name, local string, line int) {
	if path == "" || r.spelled >= maxSourceBytes {
		return
	}
	spec := path + untick(name)
	if !r.imports(spec, line) || r.named == nil {
		return
	}
	if local == "*" {
		spec = strings.TrimSuffix(path, ".")
	}
	r.f.binds = append(r.f.binds, binding{local: untick(local), spec: spec})
}
