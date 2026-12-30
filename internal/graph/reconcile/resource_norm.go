package reconcile

import (
	"slices"
	"strings"
)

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
	case isCredentialKey(key):
		// Never turn raw credential keys (e.g. mysql_password: hunter2) into resource contracts.
		return "", "", ""
	case strings.Contains(lk, "s3") || strings.Contains(lk, "bucket"):
		if isSafeBucketShape(v) {
			kind = "s3"
			tmpl = normalizeS3Template("s3://"+strings.TrimPrefix(v, "/"), tenant)
		}
	case strings.Contains(lk, "ddb") || strings.Contains(lk, "dynamo"):
		if isSafeResourceIdent(v) {
			kind = "ddb"
			tmpl = normalizeDDBTemplate(v, tenant)
		}
	case strings.HasSuffix(lk, "_table") || strings.HasSuffix(lk, ".table") || lk == "db_table":
		if isSafeResourceIdent(v) {
			kind = "sql"
			tmpl = normalizeSQLTemplate(v, tenant)
		}
	}
	if kind == "" {
		return "", "", ""
	}
	return kind, tmpl, "contract:" + kind + ":" + tmpl
}

func isCredentialKey(raw string) bool {
	for _, tok := range splitCredentialTokens(raw) {
		switch tok {
		case "pwd", "pass", "passwd", "password", "secret", "token",
			"credential", "credentials", "passphrase", "auth", "key",
			"apikey", "accesskey", "privatekey", "authkey":
			return true
		}
	}
	lk := strings.ToLower(raw)
	for _, pat := range [...]string{
		"password", "passwd", "secret", "token", "api_key", "apikey",
		"access_key", "private_key", "credential", "auth_key", "passphrase",
	} {
		if strings.Contains(lk, pat) {
			return true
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
	runes := []rune(raw)
	for i, r := range runes {
		if isCredentialSep(r) {
			flush()
			continue
		}
		if r >= 'A' && r <= 'Z' && i > 0 && !isCredentialSep(runes[i-1]) {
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

func isCredentialSep(r rune) bool {
	return r == '_' || r == '.' || r == '-' || r == '/' || r == ':'
}

func isSafeBucketShape(v string) bool {
	lv := strings.ToLower(v)
	if isBooleanOrNumber(lv) || len(v) < 3 || len(v) > 256 {
		return false
	}
	if strings.ContainsAny(v, " \t\r\n@=?;#") {
		return false
	}
	return (v[0] >= 'a' && v[0] <= 'z') || (v[0] >= '0' && v[0] <= '9')
}

func isSafeResourceIdent(v string) bool {
	lv := strings.ToLower(v)
	if isBooleanOrNumber(lv) || len(v) < 2 || len(v) > 128 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !(('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9') || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

func isSQLDSN(lv string) bool {
	for _, pre := range [...]string{"postgres://", "postgresql://", "mysql://", "sqlite://", "sqlserver://", "jdbc:"} {
		if strings.HasPrefix(lv, pre) {
			return true
		}
	}
	// Go MySQL DSN form: user:pw@tcp(host:3306)/dbname or @unix(/sock)/dbname
	if strings.Contains(lv, "@tcp(") || strings.Contains(lv, "@unix(") || strings.Contains(lv, "@udp(") {
		return true
	}
	// libpq/ODBC/Npgsql key-value DSN form (with optional spaces around '=').
	norm := strings.ReplaceAll(lv, " ", "")
	hasHost := strings.Contains(norm, "host=") || strings.Contains(norm, "server=") || strings.Contains(norm, "datasource=")
	hasDB := strings.Contains(norm, "dbname=") || strings.Contains(norm, "database=") || strings.Contains(norm, "initialcatalog=")
	return hasHost && hasDB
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
	if rest, ok := strings.CutPrefix(strings.ToLower(s), "s3://"); ok {
		origRest := s[len("s3://"):]
		head := rest
		if q := strings.IndexByte(head, '?'); q >= 0 {
			head = head[:q]
		}
		slash := strings.IndexByte(head, '/')
		colon := strings.IndexByte(head, ':')
		if at := strings.LastIndexByte(head, '@'); at >= 0 && (slash < 0 || at < slash || (colon >= 0 && colon < slash)) {
			s = "s3://" + origRest[at+1:]
		}
	}
	s = strings.TrimRight(s, "/")
	return templatizeTenant(s, tenant)
}

func normalizeDDBTemplate(raw, tenant string) string {
	s := strings.TrimSpace(raw)
	if after, ok := strings.CutPrefix(s, "dynamodb://"); ok {
		s = after
	}
	// Preserve AWS region & account in arn:aws:dynamodb:<region>:<account>:table/<tbl> (P1-33).
	return templatizeTenant(strings.Trim(s, "/"), tenant)
}

func hasLeadingURLScheme(s string) bool {
	idx := strings.Index(s, "://")
	if idx <= 0 {
		return false
	}
	return !strings.ContainsAny(s[:idx], "=; \t")
}

func normalizeSQLTemplate(raw, tenant string) string {
	s := strings.TrimSpace(raw)
	low := strings.ToLower(s)
	// Strip jdbc: wrapper prefix when followed by scheme:// or oracle:thin: / sqlite:
	if strings.HasPrefix(low, "jdbc:") {
		s = s[len("jdbc:"):]
		low = strings.ToLower(s)
	}
	// Handle jdbc:oracle:thin:user/pass@//host:1521/svc or user/pass@host:1521:sid
	if strings.HasPrefix(low, "oracle:") {
		if at := strings.LastIndexByte(s, '@'); at >= 0 {
			s = "oracle://" + strings.TrimPrefix(s[at+1:], "//")
		} else {
			return "oracle://redacted"
		}
	} else if strings.HasPrefix(low, "sqlite:") && !hasLeadingURLScheme(s) {
		s = "sqlite://" + s[len("sqlite:"):]
	}
	// Handle Go MySQL DSN user:pw@tcp(host:3306)/db?params
	if !hasLeadingURLScheme(s) {
		for _, netTok := range [...]string{"@tcp(", "@unix(", "@udp("} {
			if idx := strings.LastIndex(strings.ToLower(s), netTok); idx >= 0 {
				s = "mysql://" + s[idx+1:]
				break
			}
		}
	}
	// Structural semicolon/space KV DSNs without URL scheme (e.g. ODBC/Npgsql).
	if !hasLeadingURLScheme(s) {
		s = redactKVDSN(s)
		return templatizeTenant(s, tenant)
	}
	scheme, rest, _ := strings.Cut(s, "://")
	// Strip through the LAST '@' in pre-query authority/head BEFORE '/', ';', or '?'
	// so passwords containing '@', '/', or '?' (without '=' query params) never leak.
	head := rest
	if q := strings.IndexByte(head, '?'); q >= 0 {
		afterQ := head[q+1:]
		if !(!strings.ContainsRune(afterQ, '=') && strings.ContainsRune(afterQ, '@')) {
			head = head[:q]
		}
	}
	slash := strings.IndexByte(head, '/')
	colon := strings.IndexByte(head, ':')
	if at := strings.LastIndexByte(head, '@'); at >= 0 && len(head) > 0 && head[0] != '/' &&
		(slash < 0 || at < slash || (colon >= 0 && colon < slash) || strings.ContainsRune(head[:at], '?')) {
		rest = rest[at+1:]
	}
	var queryPart string
	if q := strings.IndexByte(rest, '?'); q >= 0 {
		queryPart = filterSafeSQLQuery(rest[q+1:])
		rest = rest[:q]
	}
	// DB2 JDBC colon-prefixed properties after '/db': db2://h:50000/SAMPLE:password=Hunter2;user=u;
	var colonProps string
	if pathSlash := strings.IndexByte(rest, '/'); pathSlash >= 0 && !strings.EqualFold(scheme, "sqlite") {
		if c := strings.IndexByte(rest[pathSlash+1:], ':'); c >= 0 {
			propStart := pathSlash + 1 + c
			colonProps = redactSemicolonParams(rest[propStart+1:])
			rest = rest[:propStart]
		}
	}
	var semiPart string
	if semi := strings.IndexByte(rest, ';'); semi >= 0 {
		semiPart = redactSemicolonParams(rest[semi+1:])
		rest = rest[:semi]
	}
	if !strings.EqualFold(scheme, "sqlite") {
		rest = strings.TrimRight(rest, "/")
	}
	s = strings.ToLower(scheme) + "://" + rest
	if colonProps != "" {
		s += ":" + colonProps
	}
	if semiPart != "" {
		s += ";" + semiPart
	}
	if queryPart != "" {
		s += "?" + queryPart
	}
	return templatizeTenant(s, tenant)
}

func isAllowedSQLKey(lk string) bool {
	switch lk {
	case "host", "server", "addr", "address", "port",
		"database", "dbname", "databasename", "db", "initial catalog", "data source",
		"schema", "currentschema", "search_path", "sslmode", "encrypt",
		"charset", "encoding", "timezone", "application_name":
		return true
	}
	return false
}

func redactKVDSN(s string) string {
	return parseAndRedactKV(s, strings.ContainsRune(s, ';'))
}

func redactSemicolonParams(s string) string {
	return parseAndRedactKV(s, true)
}

func parseAndRedactKV(s string, semiDelim bool) string {
	var kept []string
	i, n := 0, len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n' || (semiDelim && s[i] == ';')) {
			i++
		}
		if i >= n {
			break
		}
		kStart := i
		for i < n && s[i] != '=' && !(semiDelim && s[i] == ';') {
			i++
		}
		if i >= n || s[i] != '=' {
			if i < n && s[i] == ';' {
				i++
			}
			continue // Drop keyless segment.
		}
		rawKey := strings.TrimSpace(s[kStart:i])
		i++ // skip '='
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		val, next := scanDSNValue(s, i, semiDelim)
		i = next
		if rawKey == "" {
			continue
		}
		// Handle multi-word keys or stray preceding tokens if space-delimited: keep last word when non-semiDelim.
		if !semiDelim && strings.ContainsAny(rawKey, " \t") {
			if fs := strings.Fields(rawKey); len(fs) > 0 {
				rawKey = fs[len(fs)-1]
			}
		}
		if isAllowedSQLKey(strings.ToLower(rawKey)) {
			kept = append(kept, rawKey+"="+val)
		}
	}
	sep := " "
	if semiDelim {
		sep = ";"
	}
	return strings.Join(kept, sep)
}

func scanDSNValue(s string, i int, semiDelim bool) (string, int) {
	n := len(s)
	if i >= n {
		return "", i
	}
	if s[i] == '{' {
		depth := 0
		start := i
		for i < n {
			if s[i] == '{' {
				depth++
			} else if s[i] == '}' {
				depth--
				if depth == 0 {
					return s[start : i+1], i + 1
				}
			}
			i++
		}
		return s[start:], n
	}
	if s[i] == '\'' || s[i] == '"' {
		q := s[i]
		start := i
		i++
		for i < n {
			if s[i] == '\\' && q == '"' && i+1 < n {
				i += 2
				continue
			}
			if s[i] == q {
				return s[start : i+1], i + 1
			}
			i++
		}
		return s[start:], n
	}
	start := i
	for i < n {
		if semiDelim && s[i] == ';' {
			break
		}
		if !semiDelim && (s[i] == ' ' || s[i] == '\t' || s[i] == ';') {
			break
		}
		i++
	}
	return strings.TrimSpace(s[start:i]), i
}

func filterSafeSQLQuery(q string) string {
	var kept []string
	for _, param := range strings.Split(q, "&") {
		if param == "" {
			continue
		}
		k, _, _ := strings.Cut(param, "=")
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "currentschema", "search_path", "schema", "sslmode", "ssl", "charset", "encoding", "timezone", "application_name":
			kept = append(kept, param)
		}
	}
	slices.Sort(kept)
	return strings.Join(kept, "&")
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
