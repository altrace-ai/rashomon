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
			r.bindJVM(path.String(), r.text(k), "*", "", line)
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
		r.bindJVM(path.String(), name, local, "", line)
		return next
	}
}

// importListJVM reads the names the brace at open lists, all of the path
// before it: each by itself, with another name given it, left out by an
// underscore given it, or every other one, which is those not left out.
func (r *reader) importListJVM(path string, open, line int) {
	end, but := r.t[open].pair, ""
	for i := open + 1; i < end; {
		switch {
		case r.in(i, "_", "*", "given"):
			r.bindJVM(path, r.text(i), "*", but, line)
		case !r.isWord(i):
		case r.in(i+1, "=>", "as") && r.is(i+2, "_"):
			if len(but) <= maxQualBytes {
				but += " " + untick(r.text(i)) + " "
			}
		case r.in(i+1, "=>", "as") && r.isWord(i+2):
			r.bindJVM(path, r.text(i), r.text(i+2), "", line)
		case !r.in(i+1, "=>", "as"):
			r.bindJVM(path, r.text(i), r.text(i), "", line)
		}
		k := r.find(i, end, ",")
		if k < 0 {
			return
		}
		i = k + 1
	}
}

// bindJVM keeps the import of name at the end of path, a dot after each of
// its parts, and the name it has here, "*" for every name of the path but
// those in but, a space on each side of each. One that leaves out more names
// than maxQualBytes hold brings in none here: each use of a name looks
// through them.
func (r *reader) bindJVM(path, name, local, but string, line int) {
	if path == "" || r.spelled >= maxSourceBytes {
		return
	}
	spec := path + untick(name)
	if !r.imports(spec, line) || r.named == nil || len(but) > maxQualBytes {
		return
	}
	if local == "*" {
		spec = strings.TrimSuffix(path, ".")
	}
	r.f.binds = append(r.f.binds, binding{local: untick(local), name: but, spec: spec})
}

// leavesOut reports whether b, a star, was written to leave name out.
func (b binding) leavesOut(name string) bool {
	return b.name != "" && strings.Contains(b.name, " "+name+" ")
}

// signatureJVM is where the function whose keyword is at k is named, -1 for
// one with no name, where its first parameters open, -1 for one with none,
// and the token after all of them. It passes no keyword that opens another
// declaration, so a line of them is read once and not again from each.
func (r *reader) signatureJVM(k, end int) (name, open, next int) {
	name, open, next = -1, -1, k+1
	if r.scala() {
		if r.isWord(next) {
			name = next
			next++
		}
		if name >= 0 && strings.HasSuffix(r.text(name), "_") && r.is(next, "=") && r.is(next+1, "(") {
			name = -1 // what sets a value, called by no name
		}
		for next < end && !r.in(next, "(", "[", ":", "=", "{", ";") && !r.t[next].first && r.opensJVM(next) == "" {
			name, next = -1, next+1 // an operator, whose name no id holds
		}
	} else {
		for next < end && !r.is(next, "(") {
			if j := r.angle(next); j > next {
				next = j
				continue
			}
			if r.isWord(next) && r.opensJVM(next) == "" {
				name = next
			} else if !r.in(next, ".", "?.", "?") {
				return -1, -1, next
			}
			next++
		}
		if name < 0 && r.is(next, "(") && r.is(r.past(next), ".") { // a receiver in parentheses
			if name = r.past(next) + 1; r.isWord(name) && r.is(name+1, "(") {
				return name, name + 1, r.past(name + 1)
			}
			return -1, -1, next
		}
	}
	for next < end && r.is(next, "[") {
		next = r.past(next)
	}
	for next < end && r.is(next, "(") {
		if open < 0 {
			open = next
		}
		if next = r.past(next); !r.scala() {
			break
		}
	}
	return name, open, next
}

// bodyJVM is the token after the function whose parameters end before i, and
// whether it has a body: a block, or what follows an equals sign.
func (r *reader) bodyJVM(i, end, col int) (next int, body bool) {
	for ; i < end; i = r.past(i) {
		switch {
		case r.is(i, "{"):
			return r.past(i), true
		case r.is(i, "="):
			return r.endJVM(i+1, end, col), true
		case r.is(i, ";"), r.opensJVM(i) != "", r.t[i].first && r.t[i].col <= col && !r.goesOnJVM(i):
			return i, false
		}
	}
	return end, false
}

// funcJVM reads the function whose keyword is at k. The arguments a call may
// pass are those of its first list, the one a call is counted by.
func (r *reader) funcJVM(from, k, end int, scope string) int {
	name, open, next := r.signatureJVM(k, end)
	if name < 0 {
		return next
	}
	var p params
	if open >= 0 {
		p = r.params(open, !r.scala(), r.paramJVM)
		if r.in(open+1, "implicit", "using") {
			p.min = 0
		}
		for o := r.past(open); o < next && r.is(o, "("); o = r.past(o) {
			p.sig += r.params(o, false, r.paramJVM).sig
		}
	}
	next, body := r.bodyJVM(next, end, r.t[from].col)
	kind := "method"
	if scope == "" {
		kind = "func"
	}
	if text := r.text(name); plain(text) && !strings.HasPrefix(text, "`") && !r.keywordJVM(text) {
		r.add(kind, scope, text, extent{r.t[from].at, name, max(name, next-1)}, p, body)
	}
	return next
}

// paramJVM reads one parameter: the name before its type.
func (r *reader) paramJVM(lo, hi int) param {
	i := r.headJVM(lo, hi)
	i = r.after(i, "val", "var")
	p := param{name: "_"}
	if i < hi && r.isWord(i) {
		p.name = untick(r.text(i))
	}
	last := hi
	if k := r.find(i, hi, "="); k >= 0 {
		p.opt, last = true, k
	}
	p.rest = r.scala() && r.is(last-1, "*")
	for k := lo; k < i && !r.scala(); k = r.past(k) {
		p.rest = p.rest || r.is(k, "vararg")
	}
	if p.rest {
		p.name = "..." + p.name
	}
	return p
}
