package wiregraph

import "strings"

// namesKey reports an annotation that gives a field its name on the wire:
// each JSON library calls its own by JSON or by serializing.
func namesKey(w string) bool {
	low := strings.ToLower(w)
	return strings.HasPrefix(low, "json") || strings.HasPrefix(low, "serial")
}

// classShapes reads the fields of classes in the languages that write the name
// on the wire beside the field, as an annotation does, and the properties a
// class declares as name: Type, each under its own name.
func classShapes(d dialect, t text) []key {
	var out []key
	var open []span
	for i := 0; i < len(t); i++ {
		for len(open) > 0 && open[len(open)-1].end <= i {
			open = open[:len(open)-1]
		}
		owner := ""
		if len(open) > 0 {
			owner = open[len(open)-1].name
		}
		if opensClass(t, i) {
			if end := classEnd(t, i+2); end > 0 {
				name := t.at(i + 1)
				if t.is(i, "enum") && owner != "" {
					name = owner
				}
				open = append(open, span{name, end})
				i++
			}
			continue
		}
		k, next := classField(d, t, i)
		if next == i {
			continue
		}
		k.owner = owner
		had := fieldAt(out, owner, k.field)
		switch {
		case k.name == "" || owner == "" && !k.wired:
		case had >= 0 && k.name != k.field: // an enum of keys names it again
			out[had].name, out[had].line = k.name, k.line
		case had < 0:
			k.wired = false
			out = append(out, k)
		}
		i = next - 1
	}
	return out
}

func opensClass(t text, i int) bool {
	return t.isWord(i+1) && (t.in3(i, "class", "record", "interface") || t.is(i, "struct") || t.is(i, "enum"))
}

// classEnd is where the class whose head goes on at i ends, 0 for one with no
// body.
func classEnd(t text, i int) int {
	for i < len(t) && !t.in3(i, "{", "(", ";") {
		i++
	}
	if !t.in3(i, "{", "(", "(") {
		return 0
	}
	end := t.end(i)
	if t.is(i, "(") {
		if body := until(t, end+1, "{"); body < len(t) && body < end+12 {
			end = t.end(body)
		}
	}
	return end
}

// fieldAt is the index of the owner's field among the keys read last, or -1.
func fieldAt(ks []key, owner, field string) int {
	for i := len(ks) - 1; i >= 0 && ks[i].owner == owner; i-- {
		if ks[i].field == field && field != "" {
			return i
		}
	}
	return -1
}

// classField reads the field that starts at i and the index after what was
// read, i itself for none. wired says that an annotation named the key, which
// needs no class around it to be one.
func classField(d dialect, t text, i int) (key, int) {
	k := key{kind: JSON, line: t[i].line}
	switch {
	case t.isWord(i) && namesKey(t[i].s) && t.is(i+1, "("):
		end := t.end(i + 1)
		for j := i + 2; j < end && k.name == ""; j++ {
			if t.isStr(j) {
				k.name = t[j].s
			}
		}
		k.wired = k.name != ""
		next := annotatedField(t, end+1, &k)
		return k, next
	case d == swift && t.is(i, "case") && t.is(i+2, "=") && t.isStr(i+3):
		k.field, k.name = t.at(i+1), t.at(i+3)
		return k, i + 4
	case t.isWord(i) && t.isWord(i+1) && t.is(i+2, ":") && t.isWord(i+3) && !t.is(i, "case"):
		k.field, k.name = t.at(i+1), t.at(i+1)
		property(t, i+1, &k)
		return k, i + 4
	}
	return k, i
}

// property reads the type of the field whose name is at i, written after it.
func property(t text, i int, k *key) {
	k.class = classOf(t.at(i + 2))
	k.optional = t.is(i+3, "?")
}

// annotatedField reads into k the field an annotation that ended before i is
// on, and gives the index after its name.
func annotatedField(t text, i int, k *key) int {
	for t.in3(i, "]", "@", "[") { // what closes this one, and the ones after it
		switch {
		case t.is(i, "]"):
			i++
		case t.is(i, "["):
			i = t.past(i)
		default:
			if i += 2; t.is(i, "(") {
				i = t.past(i)
			}
		}
	}
	for ; i < len(t) && !t.in3(i, ";", "=", ",") && !t.in3(i, ")", "(", "{"); i++ {
		if !t.isWord(i) {
			continue
		}
		if t.is(i+1, ":") {
			k.field = t[i].s
			property(t, i, k)
			return i + 1
		}
		if k.class == "" {
			k.class = classOf(k.field)
		}
		k.field = t[i].s
	}
	return i
}
