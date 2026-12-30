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
	for _, tok := range strings.FieldsFunc(strings.ToLower(key), func(r rune) bool {
		return r == '_' || r == '.' || r == '-' || r == '/' || r == ':'
	}) {
		switch tok {
		case "password", "passwd", "pass", "pwd", "secret", "token", "apikey",
			"passphrase", "credential", "credentials", "auth", "cookie", "pat",
			"private", "secretkey", "accesskey", "sessionkey", "key":
			return true
		}
	}
	return false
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
func stripDSNUserinfo(raw string) string {
	s := strings.TrimSpace(raw)
	if scheme, rest, ok := strings.Cut(s, "://"); ok {
		rest = stripAuthorityUserinfo(rest)
		if q := strings.IndexByte(rest, '?'); q >= 0 {
			kept := stripQuerySecrets(rest[q+1:])
			if kept != "" {
				rest = rest[:q] + "?" + kept
			} else {
				rest = rest[:q]
			}
		}
		if semi := strings.IndexByte(rest, ';'); semi >= 0 {
			rest = stripSemicolonSecrets(rest)
		}
		return scheme + "://" + rest
	}
	if at := strings.Index(s, "@tcp("); at >= 0 {
		rest := s[at+1:]
		if q := strings.IndexByte(rest, '?'); q >= 0 {
			if kept := stripQuerySecrets(rest[q+1:]); kept != "" {
				rest = rest[:q] + "?" + kept
			} else {
				rest = rest[:q]
			}
		}
		return rest
	}
	if at := strings.Index(s, "@unix("); at >= 0 {
		rest := s[at+1:]
		if q := strings.IndexByte(rest, '?'); q >= 0 {
			if kept := stripQuerySecrets(rest[q+1:]); kept != "" {
				rest = rest[:q] + "?" + kept
			} else {
				rest = rest[:q]
			}
		}
		return rest
	}
	low := strings.ToLower(s)
	if strings.HasPrefix(low, "jdbc:") {
		return stripJDBCSecrets(s)
	}
	if isKeyValueDSN(s) {
		return stripKeyValueDSNSecrets(s)
	}
	return s
}

func stripAuthorityUserinfo(rest string) string {
	// Password may contain '?' or ';' (e.g. u:p;w@h/db), whereas '/' begins
	// the path after host[:port]. Only stop authority search at '/'.
	authEnd := len(rest)
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		authEnd = slash
	}
	if at := strings.LastIndexByte(rest[:authEnd], '@'); at >= 0 {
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

func stripJDBCSecrets(s string) string {
	// e.g. jdbc:oracle:thin:user/pass@host:1521/sid
	if at := strings.IndexByte(s, '@'); at >= 0 {
		head := s[:at]
		tail := s[at:]
		if semi := strings.IndexByte(tail, ';'); semi >= 0 {
			tail = stripSemicolonSecrets(tail)
		}
		if q := strings.IndexByte(tail, '?'); q >= 0 {
			tail = tail[:q]
		}
		if col := strings.LastIndexByte(head, ':'); col >= 0 {
			return head[:col+1] + tail
		}
		return tail
	}
	if semi := strings.IndexByte(s, ';'); semi >= 0 {
		return stripSemicolonSecrets(s)
	}
	return s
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

func isDSNSecretParam(lk string) bool {
	switch lk {
	case "user", "username", "uid", "user id", "password", "passwd", "pwd", "pass", "passfile", "token", "secret", "apikey", "api_key", "access_token":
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
