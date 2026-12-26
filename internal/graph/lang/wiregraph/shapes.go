package wiregraph

import (
	"reflect"
	"strings"
)

// Kind is the wire a key travels on.
type Kind string

// The kinds of a key.
const (
	JSON    Kind = "json"
	Proto   Kind = "proto"
	GraphQL Kind = "graphql"
)

// key is one name a file declares for the wire: a field of a type, or a
// property of a literal it sends.
type key struct {
	kind  Kind
	owner string // the type, "" for a literal's
	field string // the name in the source
	name  string // the name on the wire
	// class is what the value is: one of the classes below for JSON, "" where
	// the source does not tell, and the type as written for an IDL.
	class    string
	num      int // a proto field's number
	line     int
	omit     bool // left out where it is empty (omitempty, omitzero, skip_serializing_if)
	omitZero bool // left out where it is the zero value, under either json package
	optional bool // the reader is told it may be missing, or the source holds a pointer
	// wired is a key whose own declaration says it is sent: a literal handed to
	// a response, a type that derives its encoder, an IDL. Of any other key a
	// reader has to show more before it counts as one (found.related).
	wired bool
	route string // the route whose handler holds the literal
}

// The classes of a JSON value.
const (
	clsString = "string"
	clsNumber = "number"
	clsBool   = "bool"
	clsList   = "list"
	clsObject = "object"
)

// shapesOf is every key the file declares, in the order written. fragment
// says t is a piece of a file, whose types may be opened outside it.
func shapesOf(d dialect, t text, fragment bool) []key {
	switch d {
	case golang:
		return goShapes(t)
	case python:
		return pyShapes(t, fragment)
	case jvm, csharp, swift, dart:
		return classShapes(d, t)
	case rust:
		return rustShapes(t)
	case script:
		return scriptShapes(t)
	case proto:
		return protoShapes(t)
	case graphql:
		return sdlShapes(t, fragment)
	}
	return nil
}

// span is the tokens a declaration holds, and its name.
type span struct {
	name string
	end  int
}

// goShapes reads the json tags of struct fields.
func goShapes(t text) []key {
	var out []key
	var open []span
	for i := range t {
		for len(open) > 0 && open[len(open)-1].end <= i {
			open = open[:len(open)-1]
		}
		owner := ""
		if len(open) > 0 {
			owner = open[len(open)-1].name
		}
		switch {
		case t.is(i, "struct") && t.is(i+1, "{"):
			name := goName(t, i)
			if owner != "" {
				name = owner + "." + name
			}
			open = append(open, span{name, t.end(i + 1)})
		case t.isStr(i) && strings.Contains(t[i].s, `json:"`):
			if k, ok := goField(t, i); ok {
				k.owner = owner
				out = append(out, k)
			}
		}
	}
	return out
}

// goName is the name before the word struct at i: a type's, or a field's
// whose type is written in place.
func goName(t text, i int) string {
	for j := i - 1; j >= 0; j-- {
		switch {
		case t.is(j, "]") && t[j].mate >= 0:
			j = t[j].mate
		case t.is(j, "*"), t.is(j, "="):
		default:
			return t.at(j)
		}
	}
	return ""
}

// goField reads the field whose tag is the string at i.
func goField(t text, i int) (key, bool) {
	tag, ok := reflect.StructTag(t[i].s).Lookup("json")
	if !ok || tag == "-" {
		return key{}, false
	}
	k := key{kind: JSON, line: t[i].line}
	from := t.lineStart(i)
	if t.is(from, "}") && t[from].mate > 1 {
		k.field, k.class = goName(t, t[from].mate-1), clsObject
	} else {
		k.field = t.at(from)
		var typ text
		if from+1 < i {
			typ = t[from+1 : i]
		}
		k.class, k.optional = goClass(typ)
	}
	name, opts, _ := strings.Cut(tag, ",")
	if k.name = name; name == "" {
		k.name = k.field
	}
	for o := range strings.SplitSeq(opts, ",") {
		switch o {
		case "omitempty":
			k.omit = true
		case "omitzero":
			k.omit, k.omitZero = true, true
		case "string":
			k.class = clsString
		}
	}
	return k, k.name != ""
}

// goClass is what a Go type is encoded as, and whether it is a pointer.
func goClass(t text) (class string, pointer bool) {
	if t.is(0, "*") {
		t, pointer = t[1:], true
	}
	if t.is(0, "[") {
		if t.is(1, "]") && t.is(2, "byte") {
			return clsString, pointer
		}
		return clsList, pointer
	}
	if t.is(1, ".") {
		if t.is(0, "time") && t.is(2, "Time") {
			return clsString, pointer
		}
		return "", pointer // another package's type may encode itself
	}
	return classOf(t.at(0)), pointer
}

// classOf is the class of a type's own name in any of the languages read here,
// "" for a type of the project's own.
func classOf(name string) string {
	switch name {
	case "string", "str", "String", "UUID", "EmailStr", "datetime", "date", "Date", "Instant", "uuid":
		return clsString
	case "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "float32", "float64",
		"float", "double", "number", "Int", "Integer", "Long", "long", "short", "Double", "Float", "Decimal", "BigDecimal",
		"decimal", "i8", "i16", "i32", "i64", "u8", "u16", "u32", "u64", "f32", "f64", "usize", "isize", "num", "bigint":
		return clsNumber
	case "bool", "boolean", "Bool", "Boolean":
		return clsBool
	case "list", "List", "Vec", "Array", "array", "Set", "set", "tuple", "Sequence":
		return clsList
	case "dict", "Dict", "map", "Map", "HashMap", "Record", "record", "struct", "object":
		return clsObject
	}
	return ""
}

// protoShapes reads the fields of messages: the tuple of a message, a number
// and a type is what the bytes depend on, the name what the JSON form does.
func protoShapes(t text) []key {
	var out []key
	var open []span
	for i := 0; i < len(t); i++ {
		for len(open) > 0 && open[len(open)-1].end <= i {
			open = open[:len(open)-1]
		}
		switch {
		case t.is(i, "message") && t.isWord(i+1) && t.is(i+2, "{"):
			name := t.at(i + 1)
			if len(open) > 0 {
				name = open[len(open)-1].name + "." + name
			}
			open = append(open, span{name, t.end(i + 2)})
			i += 2
		case t.is(i, "enum") && t.is(i+2, "{"), t.is(i, "extensions"), t.is(i, "reserved"), t.is(i, "option"):
			if t.is(i+2, "{") {
				i = t.end(i + 2)
			} else {
				i = until(t, i, ";")
			}
		case t.is(i, "=") && t.isWord(i-1) && t.isWord(i+1):
			owner := ""
			if len(open) > 0 {
				owner = open[len(open)-1].name
			}
			if k, ok := protoField(t, i); ok {
				k.owner = owner
				out = append(out, k)
			}
			i = until(t, i, ";")
		}
	}
	return out
}

func protoField(t text, eq int) (key, bool) {
	num := 0
	for _, c := range []byte(t.at(eq + 1)) {
		if c < '0' || c > '9' || num > 1<<29 {
			return key{}, false
		}
		num = num*10 + int(c-'0')
	}
	k := key{kind: Proto, field: t.at(eq - 1), name: t.at(eq - 1), num: num, line: t[eq].line, wired: true}
	from := eq - 2
	for from > 0 && !t.in3(from-1, ";", "{", "}") {
		from--
	}
	var typ strings.Builder
	for _, w := range t[max(from, 0) : eq-1] {
		if w.s == "optional" || w.s == "required" {
			k.optional = w.s == "optional"
			continue
		}
		typ.WriteString(w.s)
		if w.s == "repeated" {
			typ.WriteByte(' ')
		}
	}
	k.class = typ.String()
	return k, k.class != "" && num > 0
}

// in3 reports one of three marks at i.
func (t text) in3(i int, a, b, c string) bool { return t.is(i, a) || t.is(i, b) || t.is(i, c) }

// until is the index of the next mark s at or after i, brackets passed over.
func until(t text, i int, s string) int {
	for ; i < len(t); i = t.past(i) {
		if t.is(i, s) {
			return i
		}
	}
	return len(t)
}

// protoWire is the group of scalar types whose bytes read alike: a change
// inside a group is one protobuf allows.
func protoWire(typ string) string {
	switch rest, repeated := strings.CutPrefix(typ, "repeated "); rest {
	case "int32", "int64", "uint32", "uint64", "bool":
		if repeated {
			return "repeated varint"
		}
		return "varint"
	case "sint32", "sint64":
		return "zigzag"
	case "fixed32", "sfixed32":
		return "fixed32"
	case "fixed64", "sfixed64":
		return "fixed64"
	case "string", "bytes":
		return "bytes" // repeated too: each value is one length and its bytes
	}
	return typ
}

// sdlShapes reads the fields of a GraphQL schema's types.
func sdlShapes(t text, fragment bool) []key {
	var out []key
	found := false
	for i := 0; i < len(t); i++ {
		if !(t.is(i, "type") || t.is(i, "interface") || t.is(i, "input")) || !t.isWord(i+1) {
			continue
		}
		open := i + 2
		for open < len(t) && !t.is(open, "{") && !(t[open].first && (t.is(open, "type") || t.is(open, "input"))) {
			open++
		}
		if !t.is(open, "{") {
			continue
		}
		found = true
		out = append(out, sdlFields(t[:t.end(open)], open+1, t.at(i+1))...)
		i = t.end(open)
	}
	if !found && fragment {
		return sdlFields(t, 0, "")
	}
	return out
}

func sdlFields(t text, i int, owner string) []key {
	var out []key
	for i < len(t) {
		j := i + 1
		if t.is(j, "(") {
			j = t.past(j)
		}
		if !t.isWord(i) || !t.is(j, ":") {
			i = t.past(i)
			continue
		}
		k := key{kind: GraphQL, owner: owner, field: t[i].s, name: t[i].s, line: t[i].line, wired: true, optional: true}
		for j++; j < len(t) && !t[j].first && !t.is(j, "@") && !t.is(j, ",") && !t.is(j, "="); j++ {
			if k.optional = t[j].s != "!"; k.optional {
				k.class += t[j].s
			}
		}
		out = append(out, k)
		for i = j; i < len(t) && !t[i].first; { // its directives
			i = t.past(i)
		}
	}
	return out
}
