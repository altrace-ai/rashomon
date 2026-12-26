package wiregraph

import "strings"

// rustShapes reads the fields of structs serde encodes: each under its rename,
// or its own name in the case the struct states.
func rustShapes(t text) []key {
	var out []key
	attrs := text(nil)
	for i := 0; i < len(t); i++ {
		switch {
		case t.is(i, "#") && t.is(i+1, "["):
			attrs = append(attrs, t[min(i+2, len(t)):t.end(i+1)]...)
			i = t.end(i + 1)
		case t.is(i, "struct") && t.isWord(i+1):
			open := i + 2
			for open < len(t) && !t.in3(open, "{", "(", ";") {
				open++
			}
			if t.is(open, "{") {
				out = append(out, rustFields(t[:t.end(open)], open+1, t.at(i+1), attrs)...)
				i = t.end(open)
			}
			attrs = nil
		case t.is(i, "pub"): // between an attribute and its struct
			if t.is(i+1, "(") {
				i = t.end(i + 1)
			}
		default:
			attrs = nil
		}
	}
	if len(out) == 0 { // a piece of a struct
		out = rustFields(t, 0, "", nil)
	}
	return out
}

func rustFields(t text, i int, owner string, of text) []key {
	var out []key
	style := serdeValue(of, "rename_all")
	var attrs text
	for i < len(t) {
		if t.is(i, "#") && t.is(i+1, "[") {
			attrs = append(attrs, t[min(i+2, len(t)):min(t.end(i+1), len(t))]...)
			i = t.past(i + 1)
			continue
		}
		if t.is(i, "pub") {
			if i++; t.is(i, "(") {
				i = t.past(i)
			}
			continue
		}
		if !t.isWord(i) || !t.is(i+1, ":") || t.is(i+2, ":") {
			i, attrs = t.past(i), nil
			continue
		}
		k := key{kind: JSON, owner: owner, field: t[i].s, line: t[i].line, wired: has(of, "Serialize"), name: renamed(t[i].s, style)}
		if s := serdeValue(attrs, "rename"); s != "" {
			k.name = s
		}
		k.omit = has(attrs, "skip_serializing_if")
		from := i + 2
		i = rustTypeEnd(t, from)
		typ := t[min(from, len(t)):min(i, len(t))]
		if k.optional = typ.is(0, "Option"); k.optional && len(typ) > 2 {
			typ = typ[2:]
		}
		k.class = classOf(typ.at(0))
		k.optional = k.optional || has(attrs, "default") || has(of, "default")
		if k.name != "" && !has(attrs, "skip") && !has(attrs, "skip_serializing") {
			out = append(out, k)
		}
		attrs = nil
		i++
	}
	return out
}

// rustTypeEnd is the comma that ends the type at i, or the slice's end.
func rustTypeEnd(t text, i int) int {
	for depth := 0; i < len(t) && (depth > 0 || !t.is(i, ",")); i = t.past(i) {
		if t.is(i, "<") {
			depth++
		} else if t.is(i, ">") {
			depth--
		}
	}
	return i
}

func has(t text, w string) bool {
	for i := range t {
		if t.is(i, w) {
			return true
		}
	}
	return false
}

// serdeValue is the string an attribute gives name, or what it gives the
// serializing side: rename = "x", rename(serialize = "x"). t is a slice of a
// file's tokens, whose mates are of the file, so none is followed.
func serdeValue(t text, name string) string {
	for i := range t {
		if !t.is(i, name) {
			continue
		}
		if t.is(i+1, "=") && t.isStr(i+2) {
			return t[i+2].s
		}
		for j := i + 2; t.is(i+1, "(") && j < len(t) && !t.is(j, ")"); j++ {
			if t.is(j, "serialize") && t.is(j+1, "=") && t.isStr(j+2) {
				return t[j+2].s
			}
		}
	}
	return ""
}

// renamed is a snake_case field in the case serde's rename_all names, "" for
// a case this reader does not have, whose fields are then not read.
func renamed(field, style string) string {
	switch style {
	case "", "snake_case":
		return field
	case "camelCase":
		return camelCase(field)
	case "kebab-case":
		return strings.ReplaceAll(field, "_", "-")
	case "SCREAMING_SNAKE_CASE", "UPPERCASE":
		return strings.ToUpper(field)
	case "SCREAMING-KEBAB-CASE":
		return strings.ToUpper(strings.ReplaceAll(field, "_", "-"))
	}
	return ""
}
