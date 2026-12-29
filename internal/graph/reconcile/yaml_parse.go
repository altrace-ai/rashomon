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

const (
	maxParsedKVs = MaxKeysPerTenant * 2
	maxAnchorKVs = 1024
	maxFlowLines = 128
	maxFlowBytes = 64 * 1024
)

func parseConfigKVs(body string) []rawKV {
	kvs, _ := parseConfigKVsChecked(body)
	return kvs
}

func parseConfigKVsChecked(body string) ([]rawKV, error) {
	body = strings.TrimPrefix(body, "\xef\xbb\xbf")
	trimmed := strings.TrimSpace(body)
	if strings.HasPrefix(trimmed, "{") {
		kvs := parseJSONLikeKVs(trimmed)
		if len(kvs) > maxParsedKVs {
			return nil, fmt.Errorf("parsed key count exceeds %d: %w", maxParsedKVs, errArchiveLimit)
		}
		return kvs, nil
	}
	var stack []yamlScope
	var out []rawKV
	listIdx := map[string]int{}
	anchors := map[string][]rawKV{}
	anchorVal := map[string]string{}
	inBlock := false
	blockIndent := -1

	lines := mergeMultilineFlows(body)
	for _, line := range lines {
		if len(out) > maxParsedKVs {
			return nil, fmt.Errorf("parsed key count exceeds %d: %w", maxParsedKVs, errArchiveLimit)
		}
		clean := stripYAMLComment(line)
		t := strings.TrimSpace(clean)
		if t == "" || t == "---" || t == "..." {
			continue
		}
		indent := countIndent(clean)
		if inBlock {
			if indent > blockIndent {
				continue
			}
			inBlock = false
		}
		if strings.HasPrefix(t, "- ") || t == "-" {
			for len(stack) > 0 && (indent < stack[len(stack)-1].indent ||
				(indent == stack[len(stack)-1].indent && strings.HasPrefix(stack[len(stack)-1].key, "["))) {
				stack = stack[:len(stack)-1]
			}
			prefix := stackPrefix(stack)
			idx := listIdx[prefix]
			listIdx[prefix] = idx + 1
			itemTrim := strings.TrimSpace(strings.TrimPrefix(t, "-"))
			if k, v, ok := splitYAMLKV(itemTrim); ok {
				itemPrefix := joinKey(prefix, fmt.Sprintf("[%d]", idx))
				stack = append(stack, yamlScope{indent: indent + 1, key: fmt.Sprintf("[%d]", idx)})
				emitYAMLPair(joinKey(itemPrefix, k), v, &stack, indent+2, k, anchors, anchorVal, &out, &inBlock, &blockIndent)
			} else if itemTrim != "" {
				appendWithAnchors(stack, joinKey(prefix, fmt.Sprintf("[%d]", idx)), unquoteScalar(itemTrim), anchors, &out)
			}
			continue
		}
		for len(stack) > 0 && indent <= stack[len(stack)-1].indent {
			stack = stack[:len(stack)-1]
		}
		k, v, ok := splitYAMLKV(t)
		if !ok || k == "" {
			continue
		}
		prefix := joinKey(stackPrefix(stack), k)
		if k == "<<" {
			if err := mergeYAMLAlias(stackPrefix(stack), v, anchors, &out); err != nil {
				return nil, err
			}
			continue
		}
		emitYAMLPair(prefix, v, &stack, indent, k, anchors, anchorVal, &out, &inBlock, &blockIndent)
	}
	if len(out) > maxParsedKVs {
		return nil, fmt.Errorf("parsed key count exceeds %d: %w", maxParsedKVs, errArchiveLimit)
	}
	return out, nil
}

func mergeYAMLAlias(parentPrefix, v string, anchors map[string][]rawKV, out *[]rawKV) error {
	alias, isAlias := strings.CutPrefix(strings.TrimSpace(v), "*")
	if !isAlias {
		return nil
	}
	for _, akv := range anchors[alias] {
		if len(*out) >= maxParsedKVs {
			return fmt.Errorf("alias expansion exceeds %d keys: %w", maxParsedKVs, errArchiveLimit)
		}
		*out = append(*out, rawKV{key: joinKey(parentPrefix, akv.key), val: akv.val})
	}
	return nil
}

func mergeMultilineFlows(body string) []string {
	rawLines := strings.Split(body, "\n")
	var merged []string
	var buf strings.Builder
	depth, flowLines := 0, 0
	for _, line := range rawLines {
		clean := stripYAMLComment(line)
		if depth > 0 {
			buf.WriteByte(' ')
			buf.WriteString(strings.TrimSpace(clean))
			depth += flowBalanceDelta(clean)
			flowLines++
			if depth <= 0 || flowLines >= maxFlowLines || buf.Len() >= maxFlowBytes {
				merged = append(merged, buf.String())
				buf.Reset()
				depth, flowLines = 0, 0
			}
			continue
		}
		delta := flowBalanceDelta(clean)
		if delta > 0 {
			buf.WriteString(clean)
			depth = delta
			flowLines = 1
			continue
		}
		merged = append(merged, line)
	}
	if buf.Len() > 0 {
		merged = append(merged, buf.String())
	}
	return merged
}

func flowBalanceDelta(s string) int {
	delta := 0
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
		switch c {
		case '"', '\'':
			quote = c
		case '{', '[':
			delta++
		case '}', ']':
			delta--
		}
	}
	return delta
}

func emitYAMLPair(
	fullKey, rawVal string,
	stack *[]yamlScope,
	indent int,
	localKey string,
	anchors map[string][]rawKV,
	anchorVal map[string]string,
	out *[]rawKV,
	inBlock *bool,
	blockIndent *int,
) {
	v := strings.TrimSpace(rawVal)
	anchorName := ""
	if strings.HasPrefix(v, "&") {
		sp := strings.IndexAny(v, " \t")
		if sp > 1 {
			anchorName = v[1:sp]
			v = strings.TrimSpace(v[sp+1:])
		} else {
			anchorName = v[1:]
			v = ""
		}
	}
	if strings.HasPrefix(v, "*") {
		alias := strings.TrimSpace(v[1:])
		if av, ok := anchorVal[alias]; ok {
			*out = append(*out, rawKV{key: fullKey, val: av})
			return
		}
		for _, akv := range anchors[alias] {
			if len(*out) >= maxParsedKVs {
				break
			}
			*out = append(*out, rawKV{key: joinKey(fullKey, akv.key), val: akv.val})
		}
		return
	}
	if isBlockScalarHeader(v) {
		*inBlock = true
		*blockIndent = indent
		return
	}
	if v == "" {
		*stack = append(*stack, yamlScope{indent: indent, key: localKey, anchor: anchorName})
		return
	}
	if strings.HasPrefix(v, "{") && strings.HasSuffix(v, "}") {
		var tmp []rawKV
		walkJSONObject(v, "", &tmp)
		for _, sub := range tmp {
			appendWithAnchors(*stack, joinKey(fullKey, sub.key), sub.val, anchors, out)
		}
		if anchorName != "" {
			anchors[anchorName] = tmp
		}
		return
	}
	if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
		for i, elem := range splitTopLevel(v[1:len(v)-1], ',') {
			s := unquoteScalar(strings.TrimSpace(elem))
			if s != "" {
				appendWithAnchors(*stack, joinKey(fullKey, fmt.Sprintf("[%d]", i)), s, anchors, out)
			}
		}
		return
	}
	val := unquoteScalar(v)
	appendWithAnchors(*stack, fullKey, val, anchors, out)
	if anchorName != "" {
		anchorVal[anchorName] = val
	}
}

func appendWithAnchors(stack []yamlScope, fullKey, val string, anchors map[string][]rawKV, out *[]rawKV) {
	if len(*out) < maxParsedKVs {
		*out = append(*out, rawKV{key: fullKey, val: val})
	}
	for i := range stack {
		if stack[i].anchor == "" {
			continue
		}
		pfx := stackPrefix(stack[:i+1])
		if rel, ok := strings.CutPrefix(fullKey, pfx+"."); ok && rel != "" && len(anchors[stack[i].anchor]) < maxAnchorKVs {
			anchors[stack[i].anchor] = append(anchors[stack[i].anchor], rawKV{key: rel, val: val})
		}
	}
}

func isBlockScalarHeader(v string) bool {
	if v == "|" || v == ">" || v == "|-" || v == ">-" || v == "|+" || v == ">+" {
		return true
	}
	return false
}

func parseJSONLikeKVs(body string) []rawKV {
	var out []rawKV
	walkJSONObject(body, "", &out)
	return out
}

func walkJSONObject(obj, prefix string, out *[]rawKV) {
	s := strings.TrimSpace(obj)
	if !strings.HasPrefix(s, "{") || !strings.HasSuffix(s, "}") {
		return
	}
	for _, field := range splitTopLevel(s[1:len(s)-1], ',') {
		k, v, ok := splitJSONKV(strings.TrimSpace(field))
		if !ok || k == "" {
			continue
		}
		fk := joinKey(prefix, k)
		v = strings.TrimSpace(v)
		switch {
		case strings.HasPrefix(v, "{") && strings.HasSuffix(v, "}"):
			walkJSONObject(v, fk, out)
		case strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]"):
			for i, elem := range splitTopLevel(v[1:len(v)-1], ',') {
				et := strings.TrimSpace(elem)
				if strings.HasPrefix(et, "{") && strings.HasSuffix(et, "}") {
					walkJSONObject(et, joinKey(fk, fmt.Sprintf("[%d]", i)), out)
				} else if u := unquoteScalar(et); u != "" {
					*out = append(*out, rawKV{key: joinKey(fk, fmt.Sprintf("[%d]", i)), val: u})
				}
			}
		default:
			if v != "null" {
				*out = append(*out, rawKV{key: fk, val: unquoteScalar(v)})
			}
		}
	}
}

func splitJSONKV(s string) (key, val string, ok bool) {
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
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == ':' {
			return unquoteScalar(strings.TrimSpace(s[:i])), strings.TrimSpace(s[i+1:]), true
		}
	}
	return "", "", false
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
			quote = c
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
		if c == '"' || c == '\'' {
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
		if c == '"' || c == '\'' {
			quote = c
			continue
		}
		if c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			return line[:i]
		}
	}
	return line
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

func normalizeConfigKey(k string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(k)), "_", ".")
}
