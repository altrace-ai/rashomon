package reconcile

import (
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/secretshape"
)

func isResourceURI(val string) bool {
	lv := strings.ToLower(strings.TrimSpace(val))
	if strings.HasPrefix(lv, "s3://") || strings.HasPrefix(lv, "dynamodb://") {
		return true
	}
	if _, svc, _, _, _, ok := parseAWSARN(lv); ok && (svc == "s3" || svc == "dynamodb") {
		return true
	}
	return isSQLDSN(lv)
}

func isSecretConfigKey(key string) bool {
	if secretshape.SecretNamed(key) {
		return true
	}
	norm := normalizeConfigKey(key)
	parts := strings.Split(norm, ".")
	leaf := parts[len(parts)-1]
	if secretshape.SecretNamed(leaf) {
		return true
	}
	for _, tok := range splitCredentialTokens(key) {
		switch tok {
		case "password", "passwd", "pass", "pwd", "pw", "secret", "token", "apikey",
			"passphrase", "credential", "credentials", "auth", "cookie", "pat",
			"private", "secretkey", "accesskey", "sessionkey", "key",
			"user", "username", "usr", "uid":
			return true
		}
		for _, suf := range [...]string{"pass", "pwd", "pw", "auth", "key", "secret", "token", "passwd", "password"} {
			if strings.HasSuffix(tok, suf) {
				return true
			}
		}
	}
	return false
}

func splitCredentialTokens(raw string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, strings.ToLower(cur.String()))
			cur.Reset()
		}
	}
	isSep := func(r rune) bool { return r == '_' || r == '.' || r == '-' || r == '/' || r == ':' }
	runes := []rune(raw)
	for i, r := range runes {
		if isSep(r) {
			flush()
			continue
		}
		if r >= 'A' && r <= 'Z' && i > 0 && !isSep(runes[i-1]) {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && runes[i+1] >= 'a' && runes[i+1] <= 'z'
			if (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9') || (prev >= 'A' && prev <= 'Z' && nextLower) {
				flush()
			}
		}
		cur.WriteRune(r)
	}
	flush()
	return out
}

// sanitizeConfigValue strips credentials from DSNs and redacts secret-named
// or secret-shaped values at ingest so no downstream report ever receives raw
// credentials.
func sanitizeConfigValue(key, rawVal string) (string, bool) {
	v := strings.TrimSpace(rawVal)
	if v == "" {
		return "", false
	}
	if isResourceURI(v) {
		stripped := stripDSNUserinfo(v)
		cleaned := redactResourceURI(stripped)
		return cleaned, false
	}
	if isSecretConfigKey(key) {
		return secretshape.Redacted, true
	}
	if isKeyValueDSN(v) {
		stripped := stripKeyValueDSNSecrets(v)
		cleaned, n := secretshape.Redact(stripped)
		return cleaned, n > 0
	}
	cleaned, n := secretshape.Redact(v)
	if n > 0 {
		return cleaned, true
	}
	return rawVal, false
}

func redactResourceURI(s string) string {
	scheme, rest, ok := strings.Cut(s, "://")
	if !ok {
		cleaned, _ := secretshape.Redact(s)
		return cleaned
	}
	pathPart, queryPart, hasQ := strings.Cut(rest, "?")
	segs := strings.Split(pathPart, "/")
	for i, seg := range segs {
		if seg != "" {
			segs[i], _ = secretshape.Redact(seg)
		}
	}
	out := scheme + "://" + strings.Join(segs, "/")
	if !hasQ || queryPart == "" {
		return out
	}
	qParts := strings.Split(queryPart, "&")
	for i, qp := range qParts {
		if k, v, eq := strings.Cut(qp, "="); eq {
			cv, _ := secretshape.Redact(v)
			qParts[i] = k + "=" + cv
		} else {
			qParts[i], _ = secretshape.Redact(qp)
		}
	}
	return out + "?" + strings.Join(qParts, "&")
}

// stripDSNUserinfo removes embedded credentials from URI-style DSNs (handling
// passwords containing '?' before '@'), JDBC Oracle/SQLServer forms, and
// key=value DSN strings.
func hasLeadingURLScheme(s string) bool {
	idx := strings.Index(s, "://")
	return idx > 0 && !strings.ContainsAny(s[:idx], "=; \t")
}

func stripDSNUserinfo(raw string) string {
	s := strings.TrimSpace(raw)
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "jdbc:") {
		return stripJDBCSecrets(s)
	}
	if hasLeadingURLScheme(s) {
		return stripURLSecrets(s, false)
	}
	if strings.HasPrefix(low, "sqlite:") {
		return "sqlite://" + s[len("sqlite:"):]
	}
	if at := strings.LastIndex(low, "@tcp("); at >= 0 {
		return stripGoMySQLTail(s[at+1:])
	}
	if at := strings.LastIndex(low, "@unix("); at >= 0 {
		return stripGoMySQLTail(s[at+1:])
	}
	if isKeyValueDSN(s) {
		return stripKeyValueDSNSecrets(s)
	}
	return s
}

func stripURLSecrets(s string, _ bool) string {
	scheme, rest, _ := strings.Cut(s, "://")
	if idx := findTrailingCredOrDSNProps(rest); idx >= 0 {
		rest = stripAuthorityUserinfoFirst(rest[:idx]) + rest[idx:]
	} else {
		rest = stripAuthorityUserinfoFirst(rest)
	}
	rest, queryPart := splitRealQuery(rest)
	rest, colonProps := splitColonKVProps(rest)
	rest, semiProps := splitSemiKVProps(rest)
	if colonProps != "" {
		if kept := stripSemicolonSecrets("h;" + colonProps); strings.HasPrefix(kept, "h;") {
			rest += ":" + strings.TrimPrefix(kept, "h;")
		}
	}
	if semiProps != "" {
		rest = stripSemicolonSecrets(rest + ";" + semiProps)
	}
	if queryPart != "" {
		if kept := stripQuerySecrets(queryPart); kept != "" {
			rest += "?" + kept
		}
	}
	return scheme + "://" + rest
}

func findTrailingCredOrDSNProps(rest string) int {
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if c != '?' && c != ';' && (c != ':' || !strings.ContainsRune(rest[:i], '/')) {
			continue
		}
		if !isCredOrDSNKeyStart(rest[i+1:]) {
			continue
		}
		if isValidAuthorityAndPath(rest[:i]) {
			return i
		}
	}
	return -1
}

func isCredOrDSNKeyStart(s string) bool {
	eq := strings.IndexByte(s, '=')
	if eq <= 0 {
		return false
	}
	k := strings.ToLower(strings.TrimSpace(s[:eq]))
	if strings.ContainsAny(k, "/@?;") {
		return false
	}
	return isDSNSecretParam(k) || isDSNAllowedParam(k)
}

func isValidAuthorityAndPath(prefix string) bool {
	if prefix == "" {
		return false
	}
	if at := strings.LastIndexByte(prefix, '@'); at >= 0 {
		prefix = prefix[at+1:]
	}
	if slash := strings.IndexByte(prefix, '/'); slash >= 0 {
		prefix = prefix[:slash]
	}
	return isValidHostList(prefix)
}

func isValidHostList(hosts string) bool {
	if hosts == "" {
		return false
	}
	for _, h := range strings.Split(hosts, ",") {
		if !isValidHostPortToken(strings.TrimSpace(h)) {
			return false
		}
	}
	return true
}

func isValidHostPortToken(tok string) bool {
	if tok == "" {
		return false
	}
	if strings.HasPrefix(tok, "[") {
		closeIdx := strings.IndexByte(tok, ']')
		if closeIdx <= 1 {
			return false
		}
		after := tok[closeIdx+1:]
		return after == "" || (strings.HasPrefix(after, ":") && isDigits(after[1:]))
	}
	if colon := strings.IndexByte(tok, ':'); colon >= 0 {
		return colon > 0 && isDigits(tok[colon+1:])
	}
	return true
}

func hasHostBeforeSlash(preSlash string) bool {
	if at := strings.LastIndexByte(preSlash, '@'); at >= 0 {
		preSlash = preSlash[at+1:]
	}
	return isValidHostList(preSlash)
}

func splitRealQuery(rest string) (head, query string) {
	seenSlash := false
	for i := 0; i < len(rest); i++ {
		if rest[i] == '/' {
			seenSlash = true
			continue
		}
		if rest[i] == '?' {
			after := rest[i+1:]
			at := strings.IndexByte(after, '@')
			eq := strings.IndexByte(after, '=')
			if seenSlash || at < 0 || (eq >= 0 && eq < at) {
				return rest[:i], after
			}
		}
	}
	return rest, ""
}

func splitColonKVProps(rest string) (head, props string) {
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return rest, ""
	}
	tail := rest[slash+1:]
	for i := 0; i < len(tail); i++ {
		if tail[i] == ':' && hasKVAssignPrefix(tail[i+1:]) {
			return rest[:slash+1+i], tail[i+1:]
		}
	}
	return rest, ""
}

func splitSemiKVProps(rest string) (head, props string) {
	for i := 0; i < len(rest); i++ {
		if rest[i] == ';' && hasKVAssignPrefix(rest[i+1:]) {
			return rest[:i], rest[i+1:]
		}
	}
	return rest, ""
}

func hasKVAssignPrefix(s string) bool {
	eq := strings.IndexByte(s, '=')
	if eq <= 0 {
		return false
	}
	k := strings.TrimSpace(s[:eq])
	return k != "" && !strings.ContainsAny(k, "/@?;")
}

func stripGoMySQLTail(rest string) string {
	if q := strings.IndexByte(rest, '?'); q >= 0 {
		if kept := stripQuerySecrets(rest[q+1:]); kept != "" {
			return rest[:q] + "?" + kept
		}
		return rest[:q]
	}
	return rest
}

func stripAuthorityUserinfo(rest string) string {
	slash := strings.IndexByte(rest, '/')
	colon := strings.IndexByte(rest, ':')
	if at := strings.LastIndexByte(rest, '@'); at >= 0 && len(rest) > 0 && rest[0] != '/' &&
		(slash < 0 || at < slash || (colon >= 0 && colon < slash) || strings.ContainsRune(rest[:at], '?')) {
		return rest[at+1:]
	}
	return rest
}

func stripSemicolonSecrets(rest string) string {
	parts := splitKVTokens(rest, ';')
	if len(parts) == 0 {
		return rest
	}
	head := parts[0]
	if slash := strings.IndexByte(head, '/'); slash >= 0 {
		if col := strings.IndexByte(head[slash:], ':'); col >= 0 && strings.Contains(head[slash+col:], "=") {
			head = head[:slash+col]
		}
	}
	kept := []string{head}
	for _, p := range parts[1:] {
		k, _, ok := strings.Cut(p, "=")
		if !ok {
			continue
		}
		lk := strings.ToLower(strings.TrimSpace(k))
		if isDSNSecretParam(lk) || !isDSNAllowedParam(lk) {
			continue
		}
		kept = append(kept, p)
	}
	return strings.Join(kept, ";")
}

func isDSNAllowedParam(lk string) bool {
	switch lk {
	case "host", "server", "data source", "port", "dbname", "database", "databasename",
		"initial catalog", "schema", "currentschema", "search_path", "sslmode":
		return true
	}
	return false
}

func isKeyValueDSN(s string) bool {
	norm := strings.ReplaceAll(strings.ToLower(s), " ", "")
	hasHost := strings.Contains(norm, "host=") || strings.Contains(norm, "server=") || strings.Contains(norm, "datasource=")
	hasSecret := strings.Contains(norm, "password=") || strings.Contains(norm, "pwd=") || strings.Contains(norm, "user=") || strings.Contains(norm, "dbname=") || strings.Contains(norm, "database=")
	return hasHost && hasSecret
}

func stripKeyValueDSNSecrets(s string) string {
	sep := " "
	var parts []string
	if strings.Contains(s, ";") {
		sep = ";"
		parts = splitKVTokens(s, ';')
	} else {
		parts = splitSpaceKVTokens(s)
	}
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		k, _, ok := strings.Cut(p, "=")
		if ok {
			lk := strings.ToLower(strings.TrimSpace(k))
			if isDSNSecretParam(lk) || !isDSNAllowedParam(lk) {
				continue
			}
			kept = append(kept, strings.TrimSpace(p))
		}
	}
	return strings.Join(kept, sep)
}

func splitKVTokens(s string, delim byte) []string {
	var out []string
	start, brace := 0, 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && i+1 < len(s) {
				i++
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '{':
			brace++
		case '}':
			if brace > 0 {
				brace--
			}
		default:
			if c == delim && brace == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, s[start:])
	return out
}

func splitSpaceKVTokens(s string) []string {
	var out []string
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		start := i
		for i < len(s) && s[i] != '=' && s[i] != ' ' && s[i] != '\t' {
			i++
		}
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) || s[i] != '=' {
			continue
		}
		i++
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i < len(s) && (s[i] == '\'' || s[i] == '"') {
			q := s[i]
			i++
			for i < len(s) && s[i] != q {
				if s[i] == '\\' && i+1 < len(s) {
					i++
				}
				i++
			}
			if i < len(s) {
				i++
			}
		} else {
			for i < len(s) && s[i] != ' ' && s[i] != '\t' {
				i++
			}
		}
		out = append(out, s[start:i])
	}
	return out
}

func stripAuthorityUserinfoFirst(rest string) string {
	if len(rest) == 0 || rest[0] == '/' {
		return rest
	}
	for end := len(rest); end > 0; {
		at := strings.LastIndexByte(rest[:end], '@')
		if at < 0 {
			return rest
		}
		slash := strings.IndexByte(rest[:at], '/')
		qmark := strings.IndexByte(rest[:at], '?')
		if slash >= 0 && qmark > slash && hasHostBeforeSlash(rest[:slash]) &&
			hasKVAssignPrefix(rest[qmark+1:at]) && !strings.ContainsAny(rest[at+1:], "/:") {
			end = at
			continue
		}
		return rest[at+1:]
	}
	return rest
}

func isDSNSecretParam(lk string) bool {
	switch lk {
	case "user", "username", "usr", "uid", "user id", "password", "passwd", "pwd", "pass", "passfile", "token", "secret", "auth", "apikey", "api_key", "access_token":
		return true
	}
	return false
}

func stripQuerySecrets(q string) string {
	var kept []string
	for _, part := range strings.Split(q, "&") {
		if part == "" {
			continue
		}
		k, _, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		lk := strings.ToLower(strings.TrimSpace(k))
		if isDSNSecretParam(lk) {
			continue
		}
		switch lk {
		case "currentschema", "search_path", "schema", "dbname", "database", "sslmode":
			kept = append(kept, part)
		}
	}
	return strings.Join(kept, "&")
}
