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
	case isCredentialKey(lk):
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

func isCredentialKey(lk string) bool {
	if lk == "pwd" || strings.HasSuffix(lk, "_pwd") || strings.HasSuffix(lk, ".pwd") || strings.HasPrefix(lk, "pwd_") {
		return true
	}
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
	// libpq/ODBC/Npgsql key-value DSN form (space or semicolon delimited).
	hasHost := strings.Contains(lv, "host=") || strings.Contains(lv, "server=") || strings.Contains(lv, "data source=")
	hasDB := strings.Contains(lv, "dbname=") || strings.Contains(lv, "database=") || strings.Contains(lv, "initial catalog=")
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

func normalizeSQLTemplate(raw, tenant string) string {
	s := strings.TrimSpace(raw)
	low := strings.ToLower(s)
	// Strip jdbc: wrapper prefix when followed by scheme:// or subscheme:
	if strings.HasPrefix(low, "jdbc:") {
		s = s[len("jdbc:"):]
		low = strings.ToLower(s)
	}
	// Handle Go MySQL DSN user:pw@tcp(host:3306)/db?params
	if !strings.Contains(s, "://") {
		if idx := strings.Index(low, "@tcp("); idx >= 0 {
			s = "mysql://" + s[idx+1:]
		} else if idx := strings.Index(low, "@unix("); idx >= 0 {
			s = "mysql://" + s[idx+1:]
		} else if idx := strings.Index(low, "@udp("); idx >= 0 {
			s = "mysql://" + s[idx+1:]
		}
	}
	// Structural semicolon/space KV DSNs without URL scheme (e.g. ODBC/Npgsql).
	if !strings.Contains(s, "://") {
		s = redactKVDSN(s)
		return templatizeTenant(s, tenant)
	}
	// Handle JDBC semicolon suffix parameters after authority/path (e.g. sqlserver://host:1433;databaseName=db;password=pw).
	var semiPart string
	if semi := strings.IndexByte(s, ';'); semi >= 0 {
		q := strings.IndexByte(s, '?')
		if q < 0 || semi < q {
			end := len(s)
			if q >= 0 {
				end = q
			}
			semiPart = redactSemicolonParams(s[semi+1 : end])
			s = s[:semi] + s[end:]
		}
	}
	// Allow-list safe query parameters, dropping credentials and unknown keys.
	var queryPart string
	if q := strings.IndexByte(s, '?'); q >= 0 {
		queryPart = filterSafeSQLQuery(s[q+1:])
		s = s[:q]
	}
	if scheme, rest, ok := strings.Cut(s, "://"); ok {
		if at := strings.LastIndexByte(rest, '@'); at >= 0 {
			rest = rest[at+1:]
		}
		s = strings.ToLower(scheme) + "://" + rest
	}
	s = strings.TrimRight(s, "/")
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
		"database", "dbname", "databasename", "db", "initial catalog",
		"schema", "currentschema", "search_path", "sslmode", "encrypt",
		"charset", "encoding", "timezone", "application_name":
		return true
	}
	return false
}

func redactKVDSN(s string) string {
	if strings.ContainsRune(s, ';') {
		return redactSemicolonParams(s)
	}
	var kept []string
	for _, f := range strings.Fields(s) {
		k, _, ok := strings.Cut(f, "=")
		if !ok {
			kept = append(kept, f)
			continue
		}
		if isAllowedSQLKey(strings.ToLower(strings.TrimSpace(k))) {
			kept = append(kept, f)
		}
	}
	return strings.Join(kept, " ")
}

func redactSemicolonParams(s string) string {
	var kept []string
	for _, seg := range strings.Split(s, ";") {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		k, _, ok := strings.Cut(seg, "=")
		if !ok {
			kept = append(kept, seg)
			continue
		}
		if isAllowedSQLKey(strings.ToLower(strings.TrimSpace(k))) {
			kept = append(kept, seg)
		}
	}
	return strings.Join(kept, ";")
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
