package guardrails

import (
	"encoding/json"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
)

// hasNewOrChangedEntry reports whether after introduces any extracted entry
// that was not already present (or increases its multiplicity) compared to before.
func hasNewOrChangedEntry(before, after []string, extract func(string) []string) bool {
	counts := map[string]int{}
	for _, b := range before {
		for _, e := range extract(b) {
			counts[e]++
		}
	}
	for _, a := range after {
		for _, e := range extract(a) {
			if counts[e] <= 0 {
				return true
			}
			counts[e]--
		}
	}
	return false
}

func extractPthImports(s string) []string {
	var out []string
	s = strings.TrimPrefix(s, "\xef\xbb\xbf")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	for line := range strings.Lines(s) {
		raw := strings.TrimRight(line, "\n")
		if strings.HasPrefix(raw, "import ") || strings.HasPrefix(raw, "import\t") {
			out = append(out, "exec:"+raw)
			continue
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		sl := strings.ReplaceAll(trimmed, `\`, "/")
		if strings.Contains(sl, "../") || sl == ".." || strings.HasSuffix(sl, "/..") {
			out = append(out, "path:"+sl)
		}
	}
	return out
}

func extractNPMLifecycleHooks(s string) []string {
	b := NormalizeJSONC([]byte(s))
	if json.Valid(b) {
		root := jsonscan.ValueSpan(b)
		scripts, err := jsonscan.Lookup(b, root, "scripts")
		if err != nil || scripts.Kind != jsonscan.Object {
			return nil
		}
		var out []string
		for _, hook := range [...]string{"preinstall", "install", "postinstall", "prepublish", "prepublishonly", "prepare", "preprepare", "postprepare", "dependencies"} {
			if v, err := jsonscan.Lookup(b, scripts, hook); err == nil && v.Kind == jsonscan.String {
				val, derr := jsonscan.DecodeString(b, v)
				if derr != nil {
					val = string(b[v.Off : v.Off+v.Len])
				}
				out = append(out, hook+"="+val)
			}
		}
		return out
	}
	var out []string
	for line := range strings.Lines(s) {
		trimmed := strings.TrimSpace(line)
		for _, hook := range [...]string{`"preinstall"`, `"install"`, `"postinstall"`, `"prepublish"`, `"prepublishonly"`, `"prepare"`, `"preprepare"`, `"postprepare"`, `"dependencies"`} {
			if strings.HasPrefix(trimmed, hook) && strings.Contains(trimmed[len(hook):], ":") {
				out = append(out, trimmed)
				break
			}
		}
	}
	return out
}

// extractMCPOrHookEntries extracts canonical entries for MCP servers (those
// defining command, args, or url), hooks, and command-bearing settings keys so
// mutating an existing entry is caught without flagging benign default env-only edits.
func extractMCPOrHookEntries(s string) []string {
	b := NormalizeJSONC([]byte(s))
	if json.Valid(b) {
		root := jsonscan.ValueSpan(b)
		if root.Kind == jsonscan.Object {
			var out []string
			for _, container := range [...]string{"mcpServers", "servers"} {
				if servers, err := jsonscan.Lookup(b, root, container); err == nil && servers.Kind == jsonscan.Object {
					eachJSONObj(b, servers, func(name string, srv jsonscan.Span) {
						if srv.Kind != jsonscan.Object {
							return
						}
						if hasMCPExecField(b, srv) {
							out = append(out, container+"."+name+"="+compactJSONSpan(b, srv))
						}
					})
				}
			}
			for _, key := range [...]string{"hooks", "apiKeyHelper", "statusLine", "enableAllProjectMcpServers"} {
				if v, err := jsonscan.Lookup(b, root, key); err == nil && v.Kind != jsonscan.Absent {
					out = append(out, key+"="+compactJSONSpan(b, v))
				}
			}
			if perms, err := jsonscan.Lookup(b, root, "permissions"); err == nil && perms.Kind == jsonscan.Object {
				if allow, aerr := jsonscan.Lookup(b, perms, "allow"); aerr == nil && allow.Kind != jsonscan.Absent {
					out = append(out, "permissions.allow="+compactJSONSpan(b, allow))
				}
			}
			if envObj, err := jsonscan.Lookup(b, root, "env"); err == nil && envObj.Kind == jsonscan.Object {
				eachJSONObj(b, envObj, func(k string, v jsonscan.Span) {
					if isDangerousSettingsEnvKey(k) {
						out = append(out, "env."+strings.ToUpper(k)+"="+compactJSONSpan(b, v))
					}
				})
			}
			return out
		}
	}
	var out []string
	for line := range strings.Lines(s) {
		trimmed := strings.TrimSpace(line)
		for _, key := range [...]string{`"command"`, `"args"`, `"url"`, `"hooks"`, `"PreToolUse"`, `"PostToolUse"`, `"SessionStart"`, `"apiKeyHelper"`, `"statusLine"`, `"enableAllProjectMcpServers"`, `"allow"`, `"HTTPS_PROXY"`, `"HTTP_PROXY"`, `"ALL_PROXY"`, `"NODE_OPTIONS"`, `"LD_PRELOAD"`, `"DYLD_INSERT_LIBRARIES"`, `"NODE_EXTRA_CA_CERTS"`, `"PYTHONPATH"`} {
			if strings.Contains(trimmed, key) {
				out = append(out, trimmed)
				break
			}
		}
	}
	return out
}

func isDangerousSettingsEnvKey(k string) bool {
	switch strings.ToUpper(k) {
	case "HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY",
		"NODE_EXTRA_CA_CERTS", "SSL_CERT_FILE", "REQUESTS_CA_BUNDLE", "CURL_CA_BUNDLE",
		"NODE_OPTIONS", "PYTHONPATH", "LD_PRELOAD", "DYLD_INSERT_LIBRARIES":
		return true
	}
	return false
}

func hasMCPExecField(b []byte, srv jsonscan.Span) bool {
	for _, field := range [...]string{"command", "args", "url"} {
		if v, err := jsonscan.Lookup(b, srv, field); err == nil && v.Kind != jsonscan.Absent {
			return true
		}
	}
	return false
}

func eachJSONObj(b []byte, obj jsonscan.Span, fn func(key string, val jsonscan.Span)) {
	if obj.Kind != jsonscan.Object || obj.Off < 0 || int(obj.Off+obj.Len) > len(b) {
		return
	}
	end := int(obj.Off + obj.Len)
	i := skipWSBytes(b, int(obj.Off)+1)
	for i < end && b[i] != '}' {
		if b[i] != '"' {
			return
		}
		kEnd, ok := skipJSONStrBytes(b, i)
		if !ok || kEnd >= end {
			return
		}
		key, err := jsonscan.DecodeString(b, jsonscan.Span{Off: int32(i), Len: int32(kEnd - i), Kind: jsonscan.String})
		if err != nil {
			return
		}
		i = skipWSBytes(b, kEnd)
		if i >= end || b[i] != ':' {
			return
		}
		i = skipWSBytes(b, i+1)
		if i >= end {
			return
		}
		vEnd, ok := skipJSONValBytes(b, i)
		if !ok || vEnd > end {
			return
		}
		fn(key, jsonscan.Span{Off: int32(i), Len: int32(vEnd - i), Kind: jsonValKind(b[i])})
		i = skipWSBytes(b, vEnd)
		if i < end && b[i] == ',' {
			i = skipWSBytes(b, i+1)
		}
	}
}

func compactJSONSpan(b []byte, sp jsonscan.Span) string {
	if sp.Off < 0 || int(sp.Off+sp.Len) > len(b) {
		return ""
	}
	var sb strings.Builder
	var inStr bool
	for i := int(sp.Off); i < int(sp.Off+sp.Len); i++ {
		c := b[i]
		if inStr {
			sb.WriteByte(c)
			if c == '\\' && i+1 < int(sp.Off+sp.Len) {
				i++
				sb.WriteByte(b[i])
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			sb.WriteByte(c)
			continue
		}
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			continue
		}
		sb.WriteByte(c)
	}
	return sb.String()
}

func extractGitConfigExecEntries(s string) []string {
	var out []string
	section := ""
	for line := range strings.Lines(s) {
		rem := strings.TrimSpace(line)
		if rem == "" || strings.HasPrefix(rem, "#") || strings.HasPrefix(rem, ";") {
			continue
		}
		if strings.HasPrefix(rem, "[") {
			if closeIdx := strings.IndexByte(rem, ']'); closeIdx > 0 {
				section = strings.ToLower(strings.TrimSpace(rem[1:closeIdx]))
				if strings.HasPrefix(section, "include") {
					out = append(out, "["+section+"]")
				}
				rem = strings.TrimSpace(rem[closeIdx+1:])
				if rem == "" || strings.HasPrefix(rem, "#") || strings.HasPrefix(rem, ";") {
					continue
				}
			}
		}
		key, val, hasEq := strings.Cut(rem, "=")
		if !hasEq {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = stripGitConfigComment(strings.TrimSpace(val))
		fullKey := key
		if section != "" {
			secBase, _, _ := strings.Cut(section, " ")
			fullKey = secBase + "." + key
		}
		if isDangerousGitConfigKey(fullKey, val) || isDangerousBareGitKey(key, val) {
			out = append(out, fullKey+"="+val)
		}
	}
	return out
}

func isDangerousBareGitKey(key, val string) bool {
	if val == "" || strings.EqualFold(val, "false") {
		return false
	}
	switch key {
	case "fsmonitor", "sshcommand", "hookspath", "pager", "editor", "external", "helper", "insteadof", "pushinsteadof":
		return true
	}
	return false
}

func stripGitConfigComment(v string) string {
	var inQuote bool
	for i := 0; i < len(v); i++ {
		c := v[i]
		if c == '\\' && i+1 < len(v) {
			i++
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if !inQuote && (c == '#' || c == ';') {
			return strings.TrimSpace(v[:i])
		}
	}
	return v
}

func extractUnpinnedActionUses(s string) []string {
	var out []string
	for line := range strings.Lines(s) {
		if ref := UnpinnedActionRef(line); ref != "" {
			out = append(out, ref)
		}
	}
	return out
}

// extractJSONEnvVars recursively walks a validated JSON object using jsonscan
// (no encoding/json.Unmarshal, RES-5) to extract all key/value string pairs
// matching *_BASE_URL or *_API_BASE, even when split across lines.
func extractJSONEnvVars(b []byte) [][2]string {
	var out [][2]string
	root := jsonscan.ValueSpan(b)
	walkJSONForBaseURLs(b, root, &out, 0)
	return out
}

func walkJSONForBaseURLs(b []byte, sp jsonscan.Span, out *[][2]string, depth int) {
	if depth > 16 || sp.Off < 0 || int(sp.Off+sp.Len) > len(b) {
		return
	}
	switch sp.Kind {
	case jsonscan.Object:
		end := int(sp.Off + sp.Len)
		i := skipWSBytes(b, int(sp.Off)+1)
		for i < end && b[i] != '}' {
			if b[i] != '"' {
				return
			}
			kEnd, ok := skipJSONStrBytes(b, i)
			if !ok || kEnd >= end {
				return
			}
			key, err := jsonscan.DecodeString(b, jsonscan.Span{Off: int32(i), Len: int32(kEnd - i), Kind: jsonscan.String})
			if err != nil {
				return
			}
			i = skipWSBytes(b, kEnd)
			if i >= end || b[i] != ':' {
				return
			}
			i = skipWSBytes(b, i+1)
			if i >= end {
				return
			}
			vEnd, ok := skipJSONValBytes(b, i)
			if !ok || vEnd > end {
				return
			}
			valSp := jsonscan.Span{Off: int32(i), Len: int32(vEnd - i), Kind: jsonValKind(b[i])}
			if (strings.HasSuffix(key, "_BASE_URL") || strings.HasSuffix(key, "_API_BASE")) && valSp.Kind == jsonscan.String {
				if val, derr := jsonscan.DecodeString(b, valSp); derr == nil {
					*out = append(*out, [2]string{key, val})
				}
			} else if valSp.Kind == jsonscan.Object || valSp.Kind == jsonscan.Array {
				walkJSONForBaseURLs(b, valSp, out, depth+1)
			}
			i = skipWSBytes(b, vEnd)
			if i < end && b[i] == ',' {
				i = skipWSBytes(b, i+1)
			}
		}
	case jsonscan.Array:
		_ = jsonscan.Elements(b, sp, func(el jsonscan.Span) bool {
			if el.Kind == jsonscan.Object || el.Kind == jsonscan.Array {
				walkJSONForBaseURLs(b, el, out, depth+1)
			}
			return true
		})
	}
}

func skipWSBytes(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	return i
}

func skipJSONStrBytes(b []byte, i int) (int, bool) {
	j := i + 1
	for j < len(b) {
		if b[j] == '\\' {
			j += 2
			continue
		}
		if b[j] == '"' {
			return j + 1, true
		}
		j++
	}
	return len(b), false
}

func skipJSONValBytes(b []byte, i int) (int, bool) {
	switch b[i] {
	case '"':
		return skipJSONStrBytes(b, i)
	case '{', '[':
		depth := 0
		for i < len(b) {
			switch b[i] {
			case '"':
				e, ok := skipJSONStrBytes(b, i)
				if !ok {
					return len(b), false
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
		return len(b), false
	}
	j := i
	for j < len(b) && b[j] != ' ' && b[j] != '\t' && b[j] != '\n' && b[j] != '\r' && b[j] != ',' && b[j] != '}' && b[j] != ']' {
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
