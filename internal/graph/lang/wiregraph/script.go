package wiregraph

import "strings"

// scriptShapes reads what a JavaScript or TypeScript file declares for the
// wire: the literals it answers a request with, and its interfaces, object
// types and Zod schemas.
func scriptShapes(t text) []key {
	var out []key
	for i := 0; i < len(t); i++ {
		switch {
		case (t.is(i, "interface") || t.is(i, "type")) && t.isWord(i+1):
			open := i + 2
			for open < len(t) && !t.is(open, "{") && !t.is(open, ";") && (open < i+4 || !t[open].first) {
				open++
			}
			if t.is(open, "{") {
				members(t, open, t.at(i+1), "", &out)
				i = t.end(open)
			}
		case t.is(i, "object") && t.is(i-1, ".") && t.is(i+1, "(") && t.is(i+2, "{"):
			if owner := assigned(t, i-2); owner != "" {
				members(t, i+2, owner, "", &out)
				i = t.end(i + 1)
			}
		case answers(t, i):
			from := len(out)
			route := handlerRoute(t, i)
			members(t, i+2, "", "", &out)
			for j := from; j < len(out); j++ {
				out[j].wired, out[j].route = true, route
			}
			i = t.end(i + 1)
		case t.isStr(i) && t.in3(i-1, "gql", "graphql", "typeDefs"), t.isStr(i) && t.is(i-1, "=") && t.is(i-2, "typeDefs"):
			out = append(out, sdlShapes(lex(t[i].s, graphql, t[i].line), false)...)
		}
	}
	return out
}

// assigned is the name the expression that starts at i is given, "" for one
// given none.
func assigned(t text, i int) string {
	for ; i > 0 && !t[i].first; i-- {
		if t.is(i, "=") && t.isWord(i-1) {
			return t[i-1].s
		}
	}
	return ""
}

// answers reports a call at i that answers a request with a literal:
// res.json({, reply.send({, NextResponse.json({, res.status(200).json({.
func answers(t text, i int) bool {
	if !(t.is(i, "json") || t.is(i, "send")) || !t.is(i-1, ".") || !t.is(i+1, "(") || !t.is(i+2, "{") {
		return false
	}
	j := i - 2
	for t.is(j, ")") && t[j].mate > 2 { // the call before it
		if j = t[j].mate - 1; t.is(j-1, ".") {
			j -= 2
		}
	}
	switch t.at(j) {
	case "res", "response", "reply", "resp", "NextResponse", "Response", "c", "ctx", "context":
		return t.isWord(j)
	}
	return false
}

// handlerRoute is the path of the route whose call holds the token at i.
func handlerRoute(t text, i int) string {
	for j := i; j > 0; j-- {
		if t.is(j, "(") && t[j].mate > i && t.isStr(j+1) && strings.HasPrefix(t[j+1].s, "/") {
			return t[j+1].s
		}
	}
	return ""
}

// members reads the properties of the braces that open at open: name: T,
// name?: T, "name": value, and, in a literal, name alone. Those of an object
// in it are its owner's own, under the property's name.
func members(t text, open int, owner, under string, out *[]key) {
	end := t.end(open)
	for i := open + 1; i < end; {
		if t.is(i, ",") || t.is(i, ";") || t.is(i, "readonly") && t.isWord(i+1) {
			i++
			continue
		}
		j := i + 1
		optional := t.is(j, "?")
		if optional {
			j++
		}
		named := (t.isWord(i) || t.isStr(i)) && !t.is(i-1, ".")
		k := key{kind: JSON, owner: owner, field: t.at(i), name: t.at(i), line: t[i].line, optional: optional}
		if under != "" && owner != "" {
			k.owner = owner + "." + under
		}
		switch {
		case named && t.is(j, ":"):
			next := memberEnd(t, j+1, end)
			k.class = scriptClass(t[j+1 : next])
			for _, w := range [...]string{"optional", "nullish", "default", "undefined"} {
				k.optional = k.optional || has(t[j+1:next], w)
			}
			*out = append(*out, k)
			if t.is(j+1, "{") {
				members(t, j+1, owner, t.at(i), out)
			}
			i = next
		case named && (t.is(j, ",") || j == end) && t.isWord(i) && owner == "":
			*out = append(*out, k)
			i = j
		default:
			i = memberEnd(t, i, end)
			if i < end && !t.is(i, ",") && !t.is(i, ";") {
				i++
			}
		}
	}
}

// memberEnd is where the property whose value starts at i ends.
func memberEnd(t text, i, end int) int {
	for from := i; i < end; i = t.past(i) {
		if t.is(i, ",") || t.is(i, ";") {
			return i
		}
		if i > from && t[i].first && !joins(t, i) && !joins(t, i-1) {
			return i
		}
	}
	return end
}

// joins reports a mark a line may start or end with while its expression goes
// on.
func joins(t text, i int) bool {
	return t.in(i) && t[i].k == punct && strings.Contains("|&.?:+=<>-*/", t[i].s)
}

// scriptClass is the class of a type, of a Zod schema or of a value, whichever
// a property has after its colon.
func scriptClass(t text) string {
	if len(t) == 0 {
		return ""
	}
	last := len(t) - 1
	if t.is(last, "]") && t.is(last-1, "[") || t.is(0, "[") {
		return clsList
	}
	switch first := t[0]; {
	case first.k == str:
		return clsString
	case t.is(0, "{"):
		return clsObject
	case t.is(0, "z") && t.is(1, "."):
		return classOf(t.at(2))
	case t.is(0, "true"), t.is(0, "false"):
		return clsBool
	case first.s[0] >= '0' && first.s[0] <= '9':
		return clsNumber
	}
	if len(t) == 1 || t.in3(1, "|", "<", "<") {
		return classOf(t[0].s)
	}
	return ""
}
