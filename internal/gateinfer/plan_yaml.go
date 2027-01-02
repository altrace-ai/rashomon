package gateinfer

import "strings"

// list or a mapping with its keys in file order.
type node struct {
	value string
	list  []*node
	keys  []string
	m     map[string]*node
}

func (n *node) get(key string) *node {
	if n == nil {
		return nil
	}
	return n.m[key]
}

func (n *node) text() string {
	if n == nil {
		return ""
	}
	return n.value
}

// strings is a scalar as a list of one, or a list's scalars.
func (n *node) strings() []string {
	if n == nil {
		return nil
	}
	if n.value != "" {
		return []string{n.value}
	}
	var out []string
	for _, x := range n.list {
		if x.value != "" {
			out = append(out, x.value)
		}
	}
	return out
}

type yamlLine struct {
	indent int
	text   string
}

type yamlReader struct {
	lines []yamlLine
	at    int
	depth int
	bad   bool // something was not read
}

// maxYAMLDepth bounds the nesting read.
const maxYAMLDepth = 64

// parseYAML reads block mappings and lists, flow lists and mappings, quoted
// and plain scalars and block scalars; JSON laid out over lines reads too.
// whole is false where it met an anchor, an alias, a tab or a line it could
// not place.
func parseYAML(src string) (*node, bool) {
	if t := strings.TrimSpace(src); strings.HasPrefix(t, "{") {
		r := &yamlReader{}
		doc := r.flow(strings.Join(strings.Fields(t), " "))
		return doc, !r.bad
	}
	r := &yamlReader{}
	for _, raw := range strings.Split(src, "\n") {
		raw = strings.TrimRight(raw, " \r")
		text := strings.TrimLeft(raw, " ")
		if strings.HasPrefix(text, "\t") {
			r.bad = true
			text = strings.TrimLeft(text, "\t ")
		}
		if text == "---" {
			continue
		}
		r.lines = append(r.lines, yamlLine{len(raw) - len(text), text})
	}
	doc := r.block(0)
	r.skip()
	if doc == nil {
		doc = &node{}
	}
	return doc, !r.bad && r.at == len(r.lines)
}

// skip passes blank and comment lines.
func (r *yamlReader) skip() {
	for r.at < len(r.lines) && (r.lines[r.at].text == "" || strings.HasPrefix(r.lines[r.at].text, "#")) {
		r.at++
	}
}

// block reads the mapping or list whose lines are indented at least min.
func (r *yamlReader) block(min int) *node {
	r.skip()
	if r.at >= len(r.lines) || r.lines[r.at].indent < min {
		return nil
	}
	if r.depth++; r.depth > maxYAMLDepth {
		r.bad, r.at = true, len(r.lines)
		return nil
	}
	defer func() { r.depth-- }()
	indent := r.lines[r.at].indent
	n := &node{}
	isItem := func(s string) bool { return s == "-" || strings.HasPrefix(s, "- ") }
	list := isItem(r.lines[r.at].text)
	for {
		r.skip()
		if r.at >= len(r.lines) || r.lines[r.at].indent != indent || isItem(r.lines[r.at].text) != list {
			return n
		}
		text := r.lines[r.at].text
		if list {
			rest := strings.TrimLeft(text[1:], " ")
			_, _, isKey := cutKey(rest)
			switch {
			case rest == "":
				r.at++
				n.list = append(n.list, orEmpty(r.block(indent+1)))
			case isKey || isItem(rest):
				// The item's first key stands where the text after the dash does.
				r.lines[r.at] = yamlLine{indent + len(text) - len(rest), rest}
				n.list = append(n.list, orEmpty(r.block(indent+1)))
			default:
				r.at++
				n.list = append(n.list, r.scalar(rest, indent))
			}
			continue
		}
		key, rest, ok := cutKey(text)
		if !ok {
			// A scalar alone on its lines, as the value of the key above.
			if len(n.keys) == 0 {
				r.at++
				return r.scalar(text, indent-1)
			}
			r.bad = true
			r.at++
			continue
		}
		r.at++
		var child *node
		if rest == "" || strings.HasPrefix(rest, "#") {
			r.skip()
			// A list may sit at its key's own column.
			if r.at < len(r.lines) && r.lines[r.at].indent == indent && isItem(r.lines[r.at].text) {
				child = r.block(indent)
			} else {
				child = r.block(indent + 1)
			}
		} else {
			child = r.scalar(rest, indent)
		}
		if n.m == nil {
			n.m = map[string]*node{}
		}
		if key == "<<" {
			r.bad = true
		}
		if _, seen := n.m[key]; !seen {
			n.keys = append(n.keys, key)
		}
		n.m[key] = orEmpty(child)
	}
}

func orEmpty(n *node) *node {
	if n == nil {
		return &node{}
	}
	return n
}

// cutKey splits `key: rest`.
func cutKey(s string) (key, rest string, ok bool) {
	if s == "" || s[0] == '{' || s[0] == '[' {
		return "", "", false
	}
	from := 0
	if s[0] == '"' || s[0] == '\'' {
		end := strings.IndexByte(s[1:], s[0])
		if end < 0 {
			return "", "", false
		}
		from = end + 2
	}
	i := strings.Index(s[from:], ":")
	for i >= 0 {
		at := from + i
		if at+1 == len(s) || s[at+1] == ' ' {
			return unquote(strings.TrimSpace(s[:at])), strings.TrimSpace(s[at+1:]), true
		}
		from = at + 1
		i = strings.Index(s[from:], ":")
	}
	return "", "", false
}

// scalar reads the value v of a line at indent, taking the deeper lines a
// block scalar, an open flow collection or a plain scalar goes on over.
func (r *yamlReader) scalar(v string, indent int) *node {
	if v != "" && (v[0] == '&' || v[0] == '*') {
		r.bad = true
	}
	if v != "" && (v[0] == '|' || v[0] == '>') {
		var body []string
		for r.at < len(r.lines) && (r.lines[r.at].text == "" || r.lines[r.at].indent > indent) {
			body = append(body, r.lines[r.at].text)
			r.at++
		}
		return &node{value: strings.TrimSpace(strings.Join(body, "\n"))}
	}
	v = uncomment(v)
	flow := v != "" && (v[0] == '[' || v[0] == '{')
	quoted := v != "" && (v[0] == '"' || v[0] == '\'')
	for !quoted && r.at < len(r.lines) && r.lines[r.at].indent > indent && r.lines[r.at].text != "" {
		v += " " + uncomment(r.lines[r.at].text)
		r.at++
	}
	if flow {
		return r.flow(strings.TrimSpace(v))
	}
	return &node{value: unquote(strings.TrimSpace(v))}
}

// uncomment cuts a comment that follows a value.
func uncomment(s string) string {
	var quote byte
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case (c == '"' || c == '\'') && (i == 0 || strings.IndexByte(" [{,:", s[i-1]) >= 0):
			quote = c
		case c == '#' && (i == 0 || s[i-1] == ' '):
			return strings.TrimSpace(s[:i])
		}
	}
	return s
}

// flow reads a flow collection or a scalar of one.
func (r *yamlReader) flow(v string) *node {
	if len(v) < 2 || v[0] != '[' && v[0] != '{' {
		return &node{value: unquote(v)}
	}
	if v[len(v)-1] != ']' && v[len(v)-1] != '}' || r.depth >= maxYAMLDepth {
		r.bad = true
		return &node{}
	}
	r.depth++
	defer func() { r.depth-- }()
	n := &node{}
	var items []string
	var quote byte
	level, from := 0, 1
	for i := 1; i < len(v)-1; i++ {
		switch c := v[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '[' || c == '{':
			level++
		case c == ']' || c == '}':
			level--
		case c == ',' && level == 0:
			items, from = append(items, v[from:i]), i+1
		}
	}
	items = append(items, v[from:len(v)-1])
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if v[0] == '[' {
			n.list = append(n.list, r.flow(item))
			continue
		}
		key, rest, ok := cutKey(item)
		if !ok {
			// JSON may have no space after the colon.
			key, rest, ok = strings.Cut(item, ":")
			key = unquote(strings.TrimSpace(key))
		}
		if !ok {
			r.bad = true
			continue
		}
		if n.m == nil {
			n.m = map[string]*node{}
		}
		n.keys = append(n.keys, key)
		n.m[key] = r.flow(strings.TrimSpace(rest))
	}
	return n
}
