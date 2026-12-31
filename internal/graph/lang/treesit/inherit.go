package treesit

import "strings"

// The headers of the languages whose lists follow no word heritageOf holds:
// PHP's names are paths, Ruby's one superclass stands past a `<`, and Rust
// names a trait in the trait's own header and in an impl. Each name is kept
// with the others (File.supers).

func (r *reader) addBase(qual, base string, line int) {
	if qual != "" && base != "" && len(base) <= maxQualBytes {
		r.f.supers = append(r.f.supers, SuperRef{Sub: qual, Raw: base, Line: line})
	}
}

// basesPHP records extends and implements supertypes of a PHP class/interface.
func (r *reader) basesPHP(qual string, from, open int) {
	if open <= from {
		return
	}
	for i := from; i < open; {
		if !r.in(i, "extends", "implements") {
			i = r.past(i)
			continue
		}
		i++
		for i < open && !r.in(i, "extends", "implements", "{") {
			name, next := r.namePHP(i)
			if name == "" {
				break
			}
			r.addBase(qual, name, r.t[i].line)
			i = next
			if i < open && r.is(i, ",") {
				i++
				continue
			}
			break
		}
	}
}

// baseRuby records the superclass after `<` in a Ruby class header.
func (w *rubyReader) baseRuby(qual string, i int) {
	if !w.is(i, "<") {
		return
	}
	k := i + 1
	root := ""
	if w.is(k, "::") {
		root = "."
		k++
	}
	if !w.isWord(k) {
		return
	}
	var q qualified
	q.seg(".", w.text(k))
	for w.is(k+1, "::") && w.isWord(k+2) {
		q.seg(".", w.text(k+2))
		k += 2
	}
	if name := q.String(); name != "" {
		w.addBase(qual, root+name, w.t[i].line)
	}
}

// basesTraitRust records supertraits in `trait Sub: SuperA + SuperB`.
func (r *reader) basesTraitRust(qual string, from, open, end int) {
	stop := open
	if stop < 0 {
		stop = r.through(from, end)
	}
	k := r.angle(from)
	if k >= stop || !r.is(k, ":") {
		return
	}
	for k++; k < stop && !r.in(k, "where", "{", ";"); {
		if r.in(k, "+", "?", "~", "const", "unsafe") {
			k++
			continue
		}
		path, next := r.pathRustAt(k, stop)
		if path != "" && path != "Sized" {
			r.addBase(qual, path, r.t[k].line)
		}
		if next <= k {
			k = r.past(k)
		} else {
			k = next
		}
	}
}

// basesImplRust records the trait implemented in `impl Trait for Type`.
func (r *reader) basesImplRust(qual string, from, open int) {
	if open <= from {
		return
	}
	k := r.angle(from)
	for k < open && r.in(k, "unsafe", "const", "!", "?") {
		k++
	}
	forIdx := -1
	for j := k; j < open && !r.is(j, "where"); {
		if r.is(j, "for") {
			forIdx = j
			break
		}
		if next := r.angle(j); next > j {
			j = next
			continue
		}
		j = r.past(j)
	}
	if forIdx > k {
		if path, _ := r.pathRustAt(k, forIdx); path != "" {
			r.addBase(qual, path, r.t[k].line)
		}
	}
}

func (r *reader) pathRustAt(i, stop int) (string, int) {
	if i >= stop || !r.isWord(i) {
		return "", i
	}
	var q qualified
	q.seg("::", r.text(i))
	k := r.angle(i + 1)
	for k+1 < stop && r.is(k, "::") && r.isWord(k+1) {
		q.seg("::", r.text(k+1))
		k = r.angle(k + 2)
	}
	return q.String(), k
}

// baseOf is the type base is, for a header in the scope of the module m, in a
// language read here.
func (x *symIndex) baseOf(m *module, scope, base string) (sym, bool) {
	switch x.sp.lang {
	case "php":
		for _, t := range x.classesPHP(m, base) {
			if s, ok := x.sym(t.stem, t.qual, "class", "type"); ok {
				return s, true
			}
		}
	case "ruby":
		return resolveBaseRuby(x, m, scope, base)
	case "rust":
		return x.pathRust(m, scope, strings.Split(base, "::"), "type")
	}
	return sym{}, false
}

func resolveBaseRuby(x *symIndex, m *module, scope, base string) (sym, bool) {
	files := x.requiredPHP(m, "")
	if rest, ok := strings.CutPrefix(base, "."); ok {
		scope, base = "", rest
	}
	for {
		qual := within(scope, base)
		if s, ok := x.firstRuby(files, qual, "class"); ok {
			return s, true
		}
		if s, ok := x.firstRuby(files, qual, "type"); ok {
			return s, true
		}
		if scope == "" {
			return sym{}, false
		}
		scope = outer(scope)
	}
}
