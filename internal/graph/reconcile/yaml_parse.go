package reconcile

import (
	"fmt"
	"strings"
)

type rawKV struct {
	key, val string
}

type yamlScope struct {
	indent int
	key    string
	anchor string
}

type yamlParser struct {
	stack       []yamlScope
	out         []rawKV
	listIdx     map[string]int
	scalarAnch  map[string]string
	mapAnch     map[string][]rawKV
	inBlock     bool
	blockIndent int
	truncated   bool
}

func parseConfigKVsChecked(body string) ([]rawKV, error) {
	kvs, truncated, err := parseConfigKVs("config.yaml", body)
	if err != nil {
		return nil, err
	}
	if truncated {
		return nil, fmt.Errorf("parsed key count exceeds %d: %w", MaxKeysPerTenant, errArchiveLimit)
	}
	return kvs, nil
}

// splitYAMLDocs splits a multi-document YAML stream on document separator
// lines ("---") outside block scalars, returning non-empty document bodies.
func splitYAMLDocs(body string) []string {
	var docs []string
	var cur strings.Builder
	inBlock := false
	blockIndent := 0
	flush := func() {
		s := strings.TrimSpace(cur.String())
		if s != "" {
			docs = append(docs, cur.String())
		}
		cur.Reset()
	}
	for line := range strings.Lines(body) {
		rawTrim := strings.TrimSpace(line)
		indent := countIndent(line)
		if inBlock {
			if rawTrim == "" || indent > blockIndent {
				cur.WriteString(line)
				continue
			}
			inBlock = false
		}
		clean := strings.TrimSpace(stripYAMLComment(line))
		if clean == "---" || strings.HasPrefix(clean, "--- ") {
			flush()
			continue
		}
		if clean == "..." {
			flush()
			continue
		}
		if _, v, ok := splitYAMLKV(clean); ok {
			_, vRest := extractYAMLAnchor(strings.TrimSpace(v))
			if isBlockScalarHeader(vRest) {
				inBlock = true
				blockIndent = indent
			}
		}
		cur.WriteString(line)
	}
	flush()
	return docs
}

func parseConfigKVs(rel, body string) ([]rawKV, bool, error) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return nil, false, nil
	}
	lowerRel := strings.ToLower(rel)
	if strings.HasSuffix(lowerRel, ".cfg") || strings.HasSuffix(lowerRel, ".conf") {
		if looksLikeINI(trimmed) {
			return parseINIKVs(body)
		}
	}
	if strings.HasSuffix(lowerRel, ".json") || strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return parseJSONKVs(trimmed)
	}
	return parseYAMLKVs(body)
}

func looksLikeINI(body string) bool {
	hasEq, hasColon := false, false
	for line := range strings.Lines(body) {
		t := strings.TrimSpace(stripINIComment(line))
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			return true
		}
		if _, _, ok := splitYAMLKV(t); ok {
			hasColon = true
		} else if strings.Contains(t, "=") {
			hasEq = true
		}
	}
	return hasEq && !hasColon
}

func parseYAMLKVs(body string) ([]rawKV, bool, error) {
	p := yamlParser{
		listIdx:    map[string]int{},
		scalarAnch: map[string]string{},
		mapAnch:    map[string][]rawKV{},
	}
	for line := range strings.Lines(body) {
		if p.truncated {
			break
		}
		if err := p.feedLine(line); err != nil {
			return nil, p.truncated, err
		}
	}
	return p.out, p.truncated, nil
}

func (p *yamlParser) feedLine(line string) error {
	rawTrim := strings.TrimSpace(line)
	indent := countIndent(line)
	if p.inBlock {
		if rawTrim == "" || indent > p.blockIndent {
			return nil
		}
		p.inBlock = false
	}
	clean := stripYAMLComment(line)
	t := strings.TrimSpace(clean)
	if t == "" || t == "---" || t == "..." {
		return nil
	}
	isSeq := strings.HasPrefix(t, "- ") || t == "-"
	for len(p.stack) > 0 {
		top := p.stack[len(p.stack)-1]
		if indent > top.indent ||
			(isSeq && indent == top.indent && !strings.HasPrefix(top.key, "[")) {
			break
		}
		p.stack = p.stack[:len(p.stack)-1]
	}
	if len(p.stack) >= MaxParseDepth {
		return errConfigDepth
	}
	if isSeq {
		return p.feedSeqItem(t, indent)
	}
	k, v, ok := splitYAMLKV(t)
	if !ok || k == "" {
		return nil
	}
	if k == "<<" {
		return p.mergeAlias(v)
	}
	prefix := joinKey(stackPrefix(p.stack), k)
	if len(prefix) > MaxKeyBytes {
		return errConfigKeyLen
	}
	return p.emitPair(prefix, v, indent, k)
}

func (p *yamlParser) feedSeqItem(t string, indent int) error {
	after := ""
	if len(t) > 2 {
		after = t[2:]
	}
	prefix := stackPrefix(p.stack)
	idx := p.listIdx[prefix]
	p.listIdx[prefix] = idx + 1
	elemKey := fmt.Sprintf("[%d]", idx)
	itemPrefix := joinKey(prefix, elemKey)
	if len(itemPrefix) > MaxKeyBytes {
		return errConfigKeyLen
	}
	itemTrim := strings.TrimSpace(after)
	if itemTrim == "" {
		p.stack = append(p.stack, yamlScope{indent: indent + 1, key: elemKey})
		return nil
	}
	if k, v, ok := splitYAMLKV(itemTrim); ok {
		p.stack = append(p.stack, yamlScope{indent: indent + 1, key: elemKey})
		if k == "<<" {
			return p.mergeAlias(v)
		}
		full := joinKey(itemPrefix, k)
		if len(full) > MaxKeyBytes {
			return errConfigKeyLen
		}
		return p.emitPair(full, v, indent+2, k)
	}
	anch, val := extractYAMLAnchor(itemTrim)
	resolved := p.resolveScalarAlias(unquoteScalar(val))
	if anch != "" {
		p.scalarAnch[anch] = resolved
	}
	return p.recordKV(itemPrefix, resolved)
}

func (p *yamlParser) emitPair(fullKey, rawVal string, indent int, localKey string) error {
	anch, v := extractYAMLAnchor(strings.TrimSpace(rawVal))
	if isBlockScalarHeader(v) {
		p.inBlock = true
		p.blockIndent = indent
		return nil
	}
	if v == "" {
		p.stack = append(p.stack, yamlScope{indent: indent, key: localKey, anchor: anch})
		return nil
	}
	if strings.HasPrefix(v, "{") && strings.HasSuffix(v, "}") {
		for _, sub := range parseFlowMap(v[1 : len(v)-1]) {
			fk := joinKey(fullKey, sub.key)
			rv := p.resolveScalarAlias(sub.val)
			if err := p.recordKV(fk, rv); err != nil {
				return err
			}
			if anch != "" {
				p.mapAnch[anch] = append(p.mapAnch[anch], rawKV{key: sub.key, val: rv})
			}
			if p.truncated {
				return nil
			}
		}
		return nil
	}
	if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
		for i, elem := range splitTopLevel(v[1:len(v)-1], ',') {
			s := p.resolveScalarAlias(unquoteScalar(strings.TrimSpace(elem)))
			if s != "" {
				fk := joinKey(fullKey, fmt.Sprintf("[%d]", i))
				if err := p.recordKV(fk, s); err != nil {
					return err
				}
				if p.truncated {
					return nil
				}
			}
		}
		return nil
	}
	resolved := p.resolveScalarAlias(unquoteScalar(v))
	if anch != "" {
		p.scalarAnch[anch] = resolved
	}
	return p.recordKV(fullKey, resolved)
}

func (p *yamlParser) recordKV(fullKey, val string) error {
	if err := appendBoundedKV(&p.out, fullKey, val, &p.truncated); err != nil {
		return err
	}
	for i := range p.stack {
		if p.stack[i].anchor == "" {
			continue
		}
		ancPrefix := stackPrefix(p.stack[:i+1])
		rel := strings.TrimPrefix(fullKey, ancPrefix+".")
		if rel != fullKey && len(p.mapAnch[p.stack[i].anchor]) < MaxKeysPerTenant {
			p.mapAnch[p.stack[i].anchor] = append(p.mapAnch[p.stack[i].anchor], rawKV{key: rel, val: val})
		}
	}
	return nil
}

func (p *yamlParser) mergeAlias(rawVal string) error {
	v := strings.TrimSpace(rawVal)
	var names []string
	if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
		for _, elem := range splitTopLevel(v[1:len(v)-1], ',') {
			if n, ok := strings.CutPrefix(strings.TrimSpace(elem), "*"); ok && n != "" {
				names = append(names, n)
			}
		}
	} else if n, ok := strings.CutPrefix(v, "*"); ok && n != "" {
		names = append(names, n)
	}
	prefix := stackPrefix(p.stack)
	for _, name := range names {
		for _, kv := range p.mapAnch[name] {
			if err := p.recordKV(joinKey(prefix, kv.key), kv.val); err != nil {
				return err
			}
			if p.truncated {
				return nil
			}
		}
	}
	return nil
}

func (p *yamlParser) resolveScalarAlias(v string) string {
	if name, ok := strings.CutPrefix(v, "*"); ok && name != "" {
		if repl, found := p.scalarAnch[name]; found {
			return repl
		}
	}
	return v
}

func extractYAMLAnchor(v string) (anchor, rest string) {
	if !strings.HasPrefix(v, "&") {
		return "", v
	}
	sp := strings.IndexAny(v, " \t")
	if sp < 0 {
		return v[1:], ""
	}
	return v[1:sp], strings.TrimSpace(v[sp+1:])
}

func isBlockScalarHeader(v string) bool {
	if len(v) == 0 || (v[0] != '|' && v[0] != '>') {
		return false
	}
	rest := v[1:]
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if c != '-' && c != '+' && (c < '1' || c > '9') {
			return false
		}
	}
	return true
}

func parseFlowMap(inner string) []rawKV {
	var out []rawKV
	for _, part := range splitTopLevel(inner, ',') {
		if k, v, ok := splitYAMLKV(strings.TrimSpace(part)); ok && k != "" {
			out = append(out, rawKV{key: k, val: unquoteScalar(strings.TrimSpace(v))})
		}
	}
	return out
}

func splitTopLevel(s string, sep byte) []string {
	var parts []string
	depthBrace, depthBrack := 0, 0
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			if isQuoteStart(s, i) {
				quote = c
			}
		case '{':
			depthBrace++
		case '}':
			depthBrace--
		case '[':
			depthBrack++
		case ']':
			depthBrack--
		case sep:
			if depthBrace == 0 && depthBrack == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	if rest := strings.TrimSpace(s[start:]); rest != "" {
		parts = append(parts, rest)
	}
	return parts
}

func splitYAMLKV(s string) (key, val string, ok bool) {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if (c == '"' || c == '\'') && isQuoteStart(s, i) {
			quote = c
			continue
		}
		if c == ':' && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t') {
			return unquoteScalar(strings.TrimSpace(s[:i])), strings.TrimSpace(s[i+1:]), true
		}
	}
	return "", "", false
}

func stripYAMLComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if (c == '"' || c == '\'') && isQuoteStart(line, i) {
			quote = c
			continue
		}
		if c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			return line[:i]
		}
	}
	return line
}

func isQuoteStart(s string, i int) bool {
	if i == 0 {
		return true
	}
	switch s[i-1] {
	case ' ', '\t', ':', ',', '[', '{', '=', '-':
		return true
	}
	return false
}

func countIndent(s string) int {
	n := 0
	for n < len(s) && (s[n] == ' ' || s[n] == '\t') {
		n++
	}
	return n
}

func unquoteScalar(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

func stackPrefix(stack []yamlScope) string {
	if len(stack) == 0 {
		return ""
	}
	parts := make([]string, len(stack))
	for i, s := range stack {
		parts[i] = s.key
	}
	return strings.Join(parts, ".")
}

func joinKey(prefix, k string) string {
	if prefix == "" {
		return k
	}
	return prefix + "." + k
}
