package guardrails

import (
	"bytes"
	"encoding/json"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
)

// NormalizeJSONC strips a leading UTF-8 BOM, // and /* */ comments outside
// strings, and trailing commas before } or ] so BOM/JSONC files parse cleanly.
func NormalizeJSONC(raw []byte) []byte {
	b := bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	if len(b) == 0 {
		return b
	}
	out := make([]byte, 0, len(b))
	var inStr bool
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inStr {
			out = append(out, c)
			if c == '\\' && i+1 < len(b) {
				i++
				out = append(out, b[i])
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			out = append(out, c)
			continue
		}
		if c == '/' && i+1 < len(b) {
			if b[i+1] == '/' {
				i += 2
				for i < len(b) && b[i] != '\n' {
					i++
				}
				if i < len(b) && b[i] == '\n' {
					out = append(out, '\n')
				}
				continue
			}
			if b[i+1] == '*' {
				i += 2
				for i+1 < len(b) && !(b[i] == '*' && b[i+1] == '/') {
					if b[i] == '\n' {
						out = append(out, '\n')
					}
					i++
				}
				i++
				continue
			}
		}
		out = append(out, c)
	}
	return stripTrailingCommas(out)
}

func stripTrailingCommas(b []byte) []byte {
	out := make([]byte, 0, len(b))
	var inStr bool
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inStr {
			out = append(out, c)
			if c == '\\' && i+1 < len(b) {
				i++
				out = append(out, b[i])
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			out = append(out, c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(b) && (b[j] == ' ' || b[j] == '\t' || b[j] == '\r' || b[j] == '\n') {
				j++
			}
			if j < len(b) && (b[j] == '}' || b[j] == ']') {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

func pthHazards(s string) map[string]int {
	haz := map[string]int{}
	s = strings.TrimPrefix(s, "\xef\xbb\xbf")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	for line := range strings.Lines(s) {
		raw := strings.TrimRight(line, "\n")
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(raw, "import ") || strings.HasPrefix(raw, "import\t") {
			haz["exec:"+trimmed]++
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		sl := strings.ReplaceAll(trimmed, `\`, "/")
		if strings.Contains(sl, "../") || sl == ".." || strings.HasSuffix(sl, "/..") {
			haz["path:"+sl]++
		}
	}
	return haz
}

func npmHookHazards(s string) map[string]int {
	haz := map[string]int{}
	b := NormalizeJSONC([]byte(s))
	if json.Valid(b) {
		root := jsonscan.ValueSpan(b)
		scripts, err := jsonscan.Lookup(b, root, "scripts")
		if err != nil || scripts.Kind != jsonscan.Object {
			return haz
		}
		for _, hook := range [...]string{
			"preinstall", "install", "postinstall", "prepublish",
			"prepare", "preprepare", "postprepare", "prepublishonly",
		} {
			if v, err := jsonscan.Lookup(b, scripts, hook); err == nil && v.Kind == jsonscan.String {
				val, derr := jsonscan.DecodeString(b, v)
				if derr != nil {
					val = string(b[v.Off : v.Off+v.Len])
				}
				haz[hook+"="+val]++
			}
		}
		return haz
	}
	for line := range strings.Lines(s) {
		trimmed := strings.TrimSpace(line)
		for _, hook := range [...]string{
			"preinstall", "install", "postinstall", "prepublish",
			"prepare", "preprepare", "postprepare", "prepublishonly",
		} {
			q := `"` + hook + `"`
			if strings.HasPrefix(trimmed, q) && strings.Contains(trimmed[len(q):], ":") {
				haz[trimmed]++
				break
			}
		}
	}
	return haz
}

func gitConfigHazards(s string) map[string]int {
	haz := map[string]int{}
	section := ""
	for line := range strings.Lines(s) {
		clean := stripGitConfigComment(line)
		trimmed := strings.TrimSpace(clean)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "[") {
			closeIdx := strings.IndexByte(trimmed, ']')
			if closeIdx < 0 {
				continue
			}
			section = strings.ToLower(strings.TrimSpace(trimmed[1:closeIdx]))
			rest := strings.TrimSpace(trimmed[closeIdx+1:])
			if rest == "" {
				continue
			}
			trimmed = rest
		}
		key, val, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		fullKey := strings.ToLower(strings.TrimSpace(key))
		if section != "" && !strings.Contains(fullKey, ".") {
			secBase := section
			if sp := strings.IndexAny(secBase, " \t\""); sp >= 0 {
				head := secBase[:sp]
				sub := strings.Trim(strings.TrimSpace(secBase[sp:]), `"`)
				if sub != "" {
					secBase = head + "." + sub
				} else {
					secBase = head
				}
			}
			fullKey = secBase + "." + fullKey
		}
		val = strings.TrimSpace(val)
		if isGitExecConfigKey(fullKey) && val != "" && !strings.EqualFold(val, "false") {
			haz[fullKey+"="+val]++
		}
	}
	return haz
}

func stripGitConfigComment(line string) string {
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
		if c == '"' {
			quote = c
			continue
		}
		if c == '#' || c == ';' {
			return line[:i]
		}
	}
	return line
}

func countInvisibleRunes(s string) int {
	n := 0
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && w == 1 {
			i++
			continue
		}
		if i == 0 && r == 0xfeff {
			i += w
			continue
		}
		if spec.IsInvisibleRune(r) {
			n++
		}
		i += w
	}
	return n
}

func hasAddedHazard(before, after []string, extract func(string) map[string]int) bool {
	had := map[string]int{}
	for _, b := range before {
		for k, c := range extract(b) {
			had[k] += c
		}
	}
	now := map[string]int{}
	for _, a := range after {
		for k, c := range extract(a) {
			now[k] += c
		}
	}
	for k, c := range now {
		if c > had[k] {
			return true
		}
	}
	return false
}

func unpinnedActionsOnLine(line string) []string {
	cleaned := stripYAMLComment(line)
	var out []string
	// Match uses: in block style (`- uses: ...` or `uses: ...`), JSON/flow (`{ uses: ... }` or `"uses": "..."`).
	for from := 0; from < len(cleaned); {
		idx := strings.Index(cleaned[from:], "uses")
		if idx < 0 {
			break
		}
		pos := from + idx
		from = pos + 4
		// Check word boundary before "uses".
		if pos > 0 {
			prev := cleaned[pos-1]
			if prev != ' ' && prev != '\t' && prev != '-' && prev != '{' && prev != ',' && prev != '"' && prev != '\'' {
				continue
			}
		}
		rest := cleaned[pos+4:]
		if strings.HasPrefix(rest, `"`) || strings.HasPrefix(rest, `'`) {
			rest = rest[1:]
		}
		rest = strings.TrimLeft(rest, " \t")
		if !strings.HasPrefix(rest, ":") {
			continue
		}
		val := strings.TrimSpace(rest[1:])
		if val == "" {
			continue
		}
		if end := strings.IndexAny(val, ",}"); end >= 0 && (val[0] != '"' && val[0] != '\'' || strings.IndexByte(val[1:], val[0]) < end) {
			val = strings.TrimSpace(val[:end])
		}
		val = strings.Trim(val, `"'`)
		if ref := classifyActionRef(val); ref != "" {
			out = append(out, ref)
		}
	}
	return out
}

func classifyActionRef(ref string) string {
	if ref == "" || strings.HasPrefix(ref, "./") || strings.Contains(ref, "${{") {
		return ""
	}
	if strings.HasPrefix(ref, "docker://") {
		if _, dig, ok := strings.Cut(ref, "@sha256:"); ok && isHexLen(dig, 64) {
			return ""
		}
		return ref
	}
	_, tag, hasAt := strings.Cut(ref, "@")
	if !hasAt || !isHexLen(tag, 40) {
		return ref
	}
	return ""
}

func isHexLen(s string, want int) bool {
	if len(s) != want {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
			return false
		}
	}
	return true
}

var _ = path.Base

func eachJSONObject(buf []byte, obj jsonscan.Span, fn func(key string, val jsonscan.Span)) {
	if obj.Kind != jsonscan.Object || obj.Off < 0 || int(obj.Off+obj.Len) > len(buf) {
		return
	}
	end := int(obj.Off + obj.Len)
	i := skipJSONWS(buf, int(obj.Off)+1)
	for i < end && buf[i] != '}' {
		if buf[i] != '"' {
			return
		}
		kEnd, ok := skipJSONStr(buf, i)
		if !ok || kEnd >= end {
			return
		}
		kSpan := jsonscan.Span{Off: int32(i), Len: int32(kEnd - i), Kind: jsonscan.String}
		key, err := jsonscan.DecodeString(buf, kSpan)
		if err != nil {
			return
		}
		i = skipJSONWS(buf, kEnd)
		if i >= end || buf[i] != ':' {
			return
		}
		i = skipJSONWS(buf, i+1)
		if i >= end {
			return
		}
		vEnd, ok := skipJSONVal(buf, i)
		if !ok || vEnd > end {
			return
		}
		fn(key, jsonscan.Span{Off: int32(i), Len: int32(vEnd - i), Kind: jsonValKind(buf[i])})
		i = skipJSONWS(buf, vEnd)
		if i < end && buf[i] == ',' {
			i = skipJSONWS(buf, i+1)
		}
	}
}

func skipJSONWS(buf []byte, i int) int {
	for i < len(buf) && (buf[i] == ' ' || buf[i] == '\t' || buf[i] == '\n' || buf[i] == '\r') {
		i++
	}
	return i
}

func skipJSONStr(buf []byte, i int) (int, bool) {
	j := i + 1
	for j < len(buf) {
		if buf[j] == '\\' {
			j += 2
			continue
		}
		if buf[j] == '"' {
			return j + 1, true
		}
		j++
	}
	return len(buf), false
}

func skipJSONVal(buf []byte, i int) (int, bool) {
	switch buf[i] {
	case '"':
		return skipJSONStr(buf, i)
	case '{', '[':
		depth := 0
		for i < len(buf) {
			switch buf[i] {
			case '"':
				e, ok := skipJSONStr(buf, i)
				if !ok {
					return len(buf), false
				}
				i = e
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1, true
				}
			}
			i++
		}
		return len(buf), false
	}
	j := i
	for j < len(buf) && buf[j] != ' ' && buf[j] != '\t' && buf[j] != '\n' && buf[j] != '\r' &&
		buf[j] != ',' && buf[j] != '}' && buf[j] != ']' {
		j++
	}
	return j, j > i
}

func jsonValKind(c byte) jsonscan.Kind {
	switch {
	case c == '"':
		return jsonscan.String
	case c == '{':
		return jsonscan.Object
	case c == '[':
		return jsonscan.Array
	case c == 't':
		return jsonscan.True
	case c == 'f':
		return jsonscan.False
	case c == 'n':
		return jsonscan.Null
	case c == '-' || (c >= '0' && c <= '9'):
		return jsonscan.Number
	}
	return jsonscan.Absent
}
