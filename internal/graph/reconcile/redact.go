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
	switch leaf {
	case "password", "passwd", "pass", "pwd", "secret", "token", "apikey",
		"passphrase", "credential", "credentials", "auth", "cookie", "pat",
		"private", "secretkey", "accesskey", "sessionkey":
		return true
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
	// Cut path first? No: password may contain '?' (e.g. u:p?w@h/db), whereas
	// '/' begins the path after host[:port]. Find the first '/' and check if
	// an '@' precedes it; if no '/', check the whole authority.
	slash := strings.IndexByte(rest, '/')
	semi := strings.IndexByte(rest, ';')
	authEnd := len(rest)
	if slash >= 0 && slash < authEnd {
		authEnd = slash
	}
	if semi >= 0 && semi < authEnd {
		authEnd = semi
	}
	if at := strings.LastIndexByte(rest[:authEnd], '@'); at >= 0 {
		return rest[at+1:]
	}
	return rest
}

func stripSemicolonSecrets(rest string) string {
	parts := strings.Split(rest, ";")
	kept := parts[:1]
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
	low := strings.ToLower(s)
	hasHost := strings.Contains(low, "host=") || strings.Contains(low, "server=") || strings.Contains(low, "data source=")
	hasSecret := strings.Contains(low, "password=") || strings.Contains(low, "pwd=") || strings.Contains(low, "user=") || strings.Contains(low, "dbname=")
	return hasHost && hasSecret
}

func stripKeyValueDSNSecrets(s string) string {
	sep := " "
	var parts []string
	if strings.Contains(s, ";") {
		sep = ";"
		parts = strings.Split(s, ";")
	} else {
		parts = strings.Fields(s)
	}
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		k, _, ok := strings.Cut(p, "=")
		if ok {
			lk := strings.ToLower(strings.TrimSpace(k))
			if isDSNSecretParam(lk) || !isDSNAllowedParam(lk) {
				continue
			}
		}
		kept = append(kept, p)
	}
	return strings.Join(kept, sep)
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
