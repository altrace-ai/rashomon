package wiregraph

import (
	"strings"
	"unicode"
)

// pyShapes reads the annotated fields of classes: a Pydantic model's, whose
// alias is its name on the wire, a dataclass's and a TypedDict's.
func pyShapes(t text, fragment bool) []key {
	var out []key
	class, header, body, camel := "", -1, -1, false
	for i := 0; i < len(t); i++ {
		if !t[i].first {
			continue
		}
		if header >= 0 && t[i].col <= header && !t.is(i, "@") && !t.is(i, ")") {
			class, header, body, camel = "", -1, -1, false
		}
		if t.is(i, "class") && t.isWord(i+1) {
			class, header, body = t.at(i+1), t[i].col, -1
			end := until(t, i, ":")
			camel = false
			for j := end; j < len(t) && (j == end || !t[j].first || t[j].col > header); j++ {
				camel = camel || t.is(j, "alias_generator") && strings.Contains(strings.ToLower(t.at(j+2)), "camel")
			}
			i = end
			continue
		}
		if class != "" && body < 0 {
			body = t[i].col
		}
		if !t.isWord(i) || !t.is(i+1, ":") || pyStatement(t[i].s) || class == "" && !fragment || class != "" && t[i].col != body {
			i = t.past(i) - 1
			continue
		}
		k := pyField(t, i, camel)
		k.owner = class
		if k.name != "" {
			out = append(out, k)
		}
	}
	return out
}

func pyStatement(w string) bool {
	switch w {
	case "else", "try", "finally", "except", "model_config", "lambda", "default", "case", "_":
		return true
	}
	return false
}

func pyField(t text, i int, camel bool) key {
	k := key{kind: JSON, field: t[i].s, name: t[i].s, line: t[i].line}
	if camel {
		k.name = camelCase(k.field)
	}
	j := i + 2
	from := j
	for j < len(t) && !t[j].first && !t.is(j, "=") {
		j = t.past(j)
	}
	typ := t[min(from, len(t)):min(j, len(t))]
	for n, w := range typ {
		k.optional = k.optional || w.s == "Optional" || w.s == "None" || w.s == "NotRequired"
		if w.s == "ClassVar" {
			return key{}
		}
		if c := classOf(w.s); c != "" && k.class == "" && (n == 0 || k.optional) {
			k.class = c
		}
	}
	if !t.is(j, "=") || !t.isWord(j+1) || !t.is(j+2, "(") {
		k.optional = k.optional || t.is(j, "=") // it has a default
		return k
	}
	k.optional = k.optional || t.in(j+3) && !t.is(j+4, "=") && !t.is(j+3, ".") && !t.is(j+3, ")") // Field(0), not Field(...)
	best := 0
	for a := j + 3; a < t.end(j+2); a = t.past(a) {
		rank := 0
		switch t.at(a) {
		case "default", "default_factory":
			k.optional = true
		case "serialization_alias":
			rank = 2
		case "alias":
			rank = 1
		}
		if rank > best && t.is(a+1, "=") && t.isStr(a+2) {
			best, k.name, k.line = rank, t[a+2].s, t[a].line
		}
	}
	return k
}

// camelCase is a snake_case name in camelCase.
func camelCase(s string) string {
	var b strings.Builder
	up := false
	for _, r := range s {
		if r == '_' {
			up = b.Len() > 0
			continue
		}
		if up {
			r = unicode.ToUpper(r)
		}
		up = false
		b.WriteRune(r)
	}
	return b.String()
}
