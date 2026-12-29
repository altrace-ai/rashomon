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
}

func parseConfigKVs(body string) []rawKV {
	trimmed := strings.TrimSpace(body)
	if strings.HasPrefix(trimmed, "{") {
		return parseJSONLikeKVs(trimmed)
	}
	var stack []yamlScope
	var out []rawKV
	listIdx := map[string]int{}
	for line := range strings.Lines(body) {
		clean := stripYAMLComment(line)
		t := strings.TrimSpace(clean)
		if t == "" || t == "---" || t == "..." {
			continue
		}
		indent := countIndent(clean)
		for len(stack) > 0 && indent <= stack[len(stack)-1].indent {
			stack = stack[:len(stack)-1]
		}
		if after, isItem := strings.CutPrefix(t, "- "); isItem {
			prefix := stackPrefix(stack)
			idx := listIdx[prefix]
			listIdx[prefix] = idx + 1
			itemTrim := strings.TrimSpace(after)
			if k, v, ok := splitYAMLKV(itemTrim); ok {
				itemPrefix := joinKey(prefix, fmt.Sprintf("[%d]", idx))
				stack = append(stack, yamlScope{indent: indent + 1, key: fmt.Sprintf("[%d]", idx)})
				emitYAMLPair(joinKey(itemPrefix, k), v, &stack, indent+2, k, &out)
			} else if itemTrim != "" {
				out = append(out, rawKV{key: joinKey(prefix, fmt.Sprintf("[%d]", idx)), val: unquoteScalar(itemTrim)})
			}
			continue
		}
		k, v, ok := splitYAMLKV(t)
		if !ok || k == "" {
			continue
		}
		prefix := joinKey(stackPrefix(stack), k)
		emitYAMLPair(prefix, v, &stack, indent, k, &out)
	}
	return out
}

func emitYAMLPair(fullKey, rawVal string, stack *[]yamlScope, indent int, localKey string, out *[]rawKV) {
	v := strings.TrimSpace(rawVal)
	if v == "" || v == "|" || v == ">" || v == "|-" || v == ">-" {
		*stack = append(*stack, yamlScope{indent: indent, key: localKey})
		return
	}
	if strings.HasPrefix(v, "{") && strings.HasSuffix(v, "}") {
		for _, sub := range parseFlowMap(v[1 : len(v)-1]) {
			*out = append(*out, rawKV{key: joinKey(fullKey, sub.key), val: sub.val})
		}
		return
	}
	if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
		for i, elem := range splitTopLevel(v[1:len(v)-1], ',') {
			s := unquoteScalar(strings.TrimSpace(elem))
			if s != "" {
				*out = append(*out, rawKV{key: joinKey(fullKey, fmt.Sprintf("[%d]", i)), val: s})
			}
		}
		return
	}
	*out = append(*out, rawKV{key: fullKey, val: unquoteScalar(v)})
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
		k, v, ok := splitYAMLKV(strings.TrimSpace(field))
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

func classifyResource(key, val, tenant string) (kind, tmpl, contractID string) {
	v := strings.TrimSpace(val)
	if v == "" {
		return "", "", ""
	}
	lk, lv := strings.ToLower(key), strings.ToLower(v)
	switch {
	case strings.HasPrefix(lv, "s3://") || strings.HasPrefix(lv, "arn:aws:s3:::"):
		kind = "s3"
		tmpl = normalizeS3Template(v, tenant)
	case strings.HasPrefix(lv, "arn:aws:dynamodb:") || strings.HasPrefix(lv, "dynamodb://"):
		kind = "ddb"
		tmpl = normalizeDDBTemplate(v, tenant)
	case isSQLDSN(lv):
		kind = "sql"
		tmpl = normalizeSQLTemplate(v, tenant)
	case strings.Contains(lk, "s3") || strings.Contains(lk, "bucket"):
		if !isBooleanOrNumber(lv) {
			kind = "s3"
			tmpl = normalizeS3Template("s3://"+strings.TrimPrefix(v, "/"), tenant)
		}
	case strings.Contains(lk, "ddb") || strings.Contains(lk, "dynamo"):
		if !isBooleanOrNumber(lv) {
			kind = "ddb"
			tmpl = normalizeDDBTemplate(v, tenant)
		}
	case strings.Contains(lk, "sql") || strings.Contains(lk, "postgres") || strings.Contains(lk, "mysql") ||
		strings.HasSuffix(lk, ".dsn") || lk == "dsn" || strings.Contains(lk, "database_url") || strings.Contains(lk, "db_table"):
		if !isBooleanOrNumber(lv) {
			kind = "sql"
			tmpl = normalizeSQLTemplate(v, tenant)
		}
	}
	if kind == "" {
		return "", "", ""
	}
	return kind, tmpl, "contract:" + kind + ":" + tmpl
}

func isSQLDSN(lv string) bool {
	for _, pre := range [...]string{"postgres://", "postgresql://", "mysql://", "sqlite://", "sqlserver://", "jdbc:"} {
		if strings.HasPrefix(lv, pre) {
			return true
		}
	}
	return false
}

func isBooleanOrNumber(lv string) bool {
	if lv == "true" || lv == "false" || lv == "null" || lv == "none" {
		return true
	}
	for i := 0; i < len(lv); i++ {
		if (lv[i] < '0' || lv[i] > '9') && lv[i] != '.' && lv[i] != '-' {
			return false
		}
	}
	return true
}

func normalizeS3Template(raw, tenant string) string {
	s := strings.TrimSpace(raw)
	if after, ok := strings.CutPrefix(s, "arn:aws:s3:::"); ok {
		s = "s3://" + after
	}
	s = strings.TrimRight(s, "/")
	return templatizeTenant(s, tenant)
}

func normalizeDDBTemplate(raw, tenant string) string {
	s := strings.TrimSpace(raw)
	if after, ok := strings.CutPrefix(s, "dynamodb://"); ok {
		s = after
	} else if strings.HasPrefix(strings.ToLower(s), "arn:aws:dynamodb:") {
		if _, tbl, ok := strings.Cut(s, ":table/"); ok {
			s = tbl
		}
	}
	return templatizeTenant(strings.Trim(s, "/"), tenant)
}

func normalizeSQLTemplate(raw, tenant string) string {
	s := strings.TrimSpace(raw)
	if q := strings.IndexByte(s, '?'); q >= 0 {
		s = s[:q]
	}
	if scheme, rest, ok := strings.Cut(s, "://"); ok {
		if at := strings.LastIndexByte(rest, '@'); at >= 0 {
			rest = rest[at+1:]
		}
		s = strings.ToLower(scheme) + "://" + rest
	}
	return templatizeTenant(strings.TrimRight(s, "/"), tenant)
}

func templatizeTenant(val, tenant string) string {
	if tenant == "" || len(tenant) < 2 {
		return val
	}
	if strings.Contains(val, "/"+tenant) {
		val = strings.ReplaceAll(val, "/"+tenant+"/", "/{tenant}/")
		if strings.HasSuffix(val, "/"+tenant) {
			val = strings.TrimSuffix(val, "/"+tenant) + "/{tenant}"
		}
	}
	return val
}

func normalizeConfigKey(k string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(k)), "_", ".")
}
