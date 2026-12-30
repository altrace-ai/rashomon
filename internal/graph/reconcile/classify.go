package reconcile

import "strings"

func classifyResource(key, val, tenant string, tenantInferred bool) (kind, tmpl, contractID, region, account string) {
	v := strings.TrimSpace(val)
	if v == "" {
		return "", "", "", "", ""
	}
	lk, lv := strings.ToLower(key), strings.ToLower(v)
	if _, svc, reg, acct, _, ok := parseAWSARN(v); ok {
		switch svc {
		case "s3":
			kind = "s3"
			tmpl = normalizeS3Template(v, tenant, tenantInferred)
			return kind, tmpl, "contract:" + kind + ":" + tmpl, reg, acct
		case "dynamodb":
			kind = "ddb"
			tmpl, region, account = normalizeDDBTemplate(v, tenant, tenantInferred)
			return kind, tmpl, "contract:" + kind + ":" + tmpl, region, account
		}
	}
	switch {
	case strings.HasPrefix(lv, "s3://"):
		kind = "s3"
		tmpl = normalizeS3Template(v, tenant, tenantInferred)
	case strings.HasPrefix(lv, "dynamodb://"):
		kind = "ddb"
		tmpl, region, account = normalizeDDBTemplate(v, tenant, tenantInferred)
	case isSQLDSN(lv):
		kind = "sql"
		tmpl = normalizeSQLTemplate(v, tenant, tenantInferred)
	case isSecretConfigKey(key):
		return "", "", "", "", ""
	case isTableConfigKey(lk):
		if isSafeResourceIdent(v) && !isResourceMetadataKey(lk) {
			kind = "table"
			tmpl = templatizeTenant(v, tenant, tenantInferred)
		}
	case strings.Contains(lk, "s3") || strings.Contains(lk, "bucket"):
		if isSafeBucketShape(v) && !isResourceMetadataKey(lk) && !strings.HasPrefix(lv, "http://") && !strings.HasPrefix(lv, "https://") {
			kind = "s3"
			tmpl = normalizeS3Template("s3://"+strings.TrimPrefix(v, "/"), tenant, tenantInferred)
		}
	case strings.Contains(lk, "ddb") || strings.Contains(lk, "dynamo"):
		if isSafeResourceIdent(v) && !isResourceMetadataKey(lk) {
			kind = "ddb"
			tmpl, region, account = normalizeDDBTemplate(v, tenant, tenantInferred)
		}
	case isSQLConfigKey(lk):
		if isSafeResourceIdent(v) && !isResourceMetadataKey(lk) {
			kind = "sql"
			tmpl = normalizeSQLTemplate(v, tenant, tenantInferred)
		}
	}
	if kind == "" {
		return "", "", "", "", ""
	}
	return kind, tmpl, "contract:" + kind + ":" + tmpl, region, account
}

func isSafeBucketShape(v string) bool {
	lv := strings.ToLower(v)
	if isBooleanOrNumber(lv) || len(v) < 3 || len(v) > 256 || strings.ContainsAny(v, " \t\r\n@=?;#") {
		return false
	}
	return (v[0] >= 'a' && v[0] <= 'z') || (v[0] >= 'A' && v[0] <= 'Z') || (v[0] >= '0' && v[0] <= '9')
}

func isSafeResourceIdent(v string) bool {
	lv := strings.ToLower(v)
	if isBooleanOrNumber(lv) || len(v) < 2 || len(v) > 128 {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !(('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9') || c == '_' || c == '-' || c == '.' || c == '/') {
			return false
		}
	}
	return true
}

func isTableConfigKey(lk string) bool {
	return strings.Contains(lk, "db_table") || strings.Contains(lk, "sql_table") ||
		strings.Contains(lk, "postgres_table") || strings.Contains(lk, "mysql_table") ||
		strings.HasSuffix(lk, ".table_name") || lk == "table_name"
}

func isSQLConfigKey(lk string) bool {
	return strings.Contains(lk, "sql") || strings.Contains(lk, "postgres") || strings.Contains(lk, "mysql") ||
		strings.HasSuffix(lk, ".dsn") || lk == "dsn" || strings.Contains(lk, "database_url")
}

func isResourceMetadataKey(lk string) bool {
	norm := normalizeConfigKey(lk)
	parts := strings.Split(norm, ".")
	leaf := parts[len(parts)-1]
	switch leaf {
	case "region", "endpoint", "timeout", "retries", "retry", "port", "prefix",
		"acl", "kms", "role", "ssl", "tls", "mode", "driver", "dialect",
		"encoding", "charset", "version", "enabled", "disabled", "pool",
		"max", "min", "size", "connections", "encryption", "class", "path",
		"style", "force", "verify", "ca", "cert", "log", "debug", "level":
		return true
	}
	for _, suf := range [...]string{
		".region", ".endpoint", ".timeout", ".retries", ".port", ".acl",
		".kms", ".role", ".ssl", ".tls", ".mode", ".driver", ".dialect",
		".version", ".pool.size", ".max.connections", ".storage.class",
		".force.path.style", ".encryption",
	} {
		if strings.HasSuffix(norm, suf) {
			return true
		}
	}
	return false
}

func parseAWSARN(raw string) (partition, service, region, account, resource string, ok bool) {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(s), "arn:") {
		return "", "", "", "", "", false
	}
	parts := strings.SplitN(s, ":", 6)
	if len(parts) != 6 {
		return "", "", "", "", "", false
	}
	part := strings.ToLower(parts[1])
	if !strings.HasPrefix(part, "aws") {
		return "", "", "", "", "", false
	}
	return part, strings.ToLower(parts[2]), strings.ToLower(parts[3]), parts[4], parts[5], true
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return s, false
}

func isSQLDSN(lv string) bool {
	for _, pre := range [...]string{"postgres://", "postgresql://", "mysql://", "sqlite://", "sqlserver://", "jdbc:"} {
		if strings.HasPrefix(lv, pre) {
			return true
		}
	}
	if strings.Contains(lv, "@tcp(") || strings.Contains(lv, "@unix(") || strings.HasPrefix(lv, "tcp(") {
		return true
	}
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

func normalizeS3Template(raw, tenant string, tenantInferred bool) string {
	s := strings.TrimSpace(raw)
	if _, svc, _, _, res, ok := parseAWSARN(s); ok && svc == "s3" {
		s = "s3://" + res
	} else if after, ok := cutPrefixFold(s, "s3://"); ok {
		head := after
		if q := strings.IndexByte(head, '?'); q >= 0 {
			head = head[:q]
		}
		slash := strings.IndexByte(head, '/')
		colon := strings.IndexByte(head, ':')
		if at := strings.LastIndexByte(head, '@'); at >= 0 && (slash < 0 || at < slash || (colon >= 0 && colon < slash)) {
			after = after[at+1:]
		}
		s = "s3://" + after
	}
	s = strings.TrimRight(s, "/")
	return templatizeTenant(s, tenant, tenantInferred)
}

func normalizeDDBTemplate(raw, tenant string, tenantInferred bool) (tmpl, region, account string) {
	s := strings.TrimSpace(raw)
	isARN := false
	part := "aws"
	if after, ok := cutPrefixFold(s, "dynamodb://"); ok {
		s = after
	} else if p, svc, reg, acct, res, ok := parseAWSARN(s); ok && svc == "dynamodb" {
		isARN = true
		part, region, account = p, reg, acct
		if after, ok2 := cutPrefixFold(res, "table/"); ok2 {
			s = after
		} else {
			s = res
		}
	}
	s = strings.Trim(s, "/")
	// Cut at first '/' so index/stream suffixes normalize to the base table name.
	if tbl, _, hasSlash := strings.Cut(s, "/"); hasSlash && tbl != "" {
		s = tbl
	}
	base := templatizeTenant(s, tenant, tenantInferred)
	if isARN && (region != "" || account != "") {
		return "arn:" + part + ":dynamodb:" + region + ":" + account + ":table/" + base, region, account
	}
	return base, region, account
}

func normalizeSQLTemplate(raw, tenant string, tenantInferred bool) string {
	s := stripDSNUserinfo(raw)
	if scheme, rest, ok := strings.Cut(s, "://"); ok && hasLeadingURLScheme(s) {
		low := strings.ToLower(scheme)
		if low != "sqlite" {
			rest = strings.TrimRight(rest, "/")
		}
		s = low + "://" + rest
	} else {
		s = strings.TrimRight(s, "/")
	}
	return templatizeTenant(s, tenant, tenantInferred)
}

func templatizeTenant(val, tenant string, tenantInferred bool) string {
	tok := tenantTemplateToken(tenant, tenantInferred)
	if tok == "" {
		return val
	}
	return replaceBoundedToken(val, tok, "{tenant}")
}

func tenantTemplateToken(tenant string, inferred bool) string {
	if tenant == "" {
		return ""
	}
	// For disambiguated inferred paths like "acme/prod", prefer the specific
	// parent segment over generic env names.
	if inferred && strings.Contains(tenant, "/") {
		parts := strings.Split(tenant, "/")
		for i := len(parts) - 1; i >= 0; i-- {
			p := parts[i]
			if len(p) >= 2 && !isGenericEnvName(p) {
				return p
			}
		}
		return ""
	}
	if len(tenant) < 2 {
		return ""
	}
	if inferred && isGenericEnvName(tenant) {
		return ""
	}
	return tenant
}

func isGenericEnvName(s string) bool {
	switch strings.ToLower(s) {
	case "prod", "production", "staging", "stage", "dev", "development",
		"test", "testing", "qa", "uat", "default", "config", "values", "settings":
		return true
	}
	return false
}

func replaceBoundedToken(val, tok, repl string) string {
	if !strings.Contains(val, tok) {
		return val
	}
	var b strings.Builder
	b.Grow(len(val))
	i := 0
	for i < len(val) {
		idx := strings.Index(val[i:], tok)
		if idx < 0 {
			b.WriteString(val[i:])
			break
		}
		start := i + idx
		end := start + len(tok)
		leftOK := start == 0 || isTokenDelim(val[start-1])
		rightOK := end == len(val) || isTokenDelim(val[end])
		if leftOK && rightOK {
			b.WriteString(val[i:start])
			b.WriteString(repl)
			i = end
		} else {
			b.WriteString(val[i : start+1])
			i = start + 1
		}
	}
	return b.String()
}

func isTokenDelim(c byte) bool {
	return c == '/' || c == '-' || c == '_' || c == '.' || c == ':'
}

func normalizeConfigKey(k string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(k)), "_", ".")
}

func cleanVer(s string) string {
	s = strings.TrimLeft(strings.TrimSpace(s), "vV=<>~^\"'")
	end := 0
	dots := 0
	for end < len(s) {
		c := s[end]
		if c >= '0' && c <= '9' {
			end++
			continue
		}
		if c == '.' && end > 0 && end+1 < len(s) && s[end+1] >= '0' && s[end+1] <= '9' && dots < 2 {
			dots++
			end++
			continue
		}
		break
	}
	if end == 0 {
		return ""
	}
	return s[:end]
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isHexOrAlnum(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func stripJDBCSecrets(s string) string {
	after := strings.TrimSpace(s[len("jdbc:"):])
	if hasLeadingURLScheme(after) {
		return stripURLSecrets(after, true)
	}
	if strings.HasPrefix(strings.ToLower(after), "sqlite:") {
		return stripDSNUserinfo(after)
	}
	// A5-1c: Oracle thin/oci URLs place user/pass before '@' even if the password contains ';' or ':'.
	if strings.HasPrefix(strings.ToLower(s), "jdbc:oracle:") {
		if at := strings.LastIndexByte(s, '@'); at >= 0 {
			head, tail := s[:at], s[at:]
			if semi := strings.IndexByte(tail, ';'); semi >= 0 {
				tail = stripSemicolonSecrets(tail)
			}
			if q := strings.IndexByte(tail, '?'); q >= 0 {
				tail = tail[:q]
			}
			if col := oracleDriverColonEnd(head); col >= 0 {
				return head[:col+1] + tail
			}
			return tail
		}
	}
	at := strings.LastIndexByte(s, '@')
	if at < 0 || hasJDBCPropAssignBeforeAt(s[:at]) {
		if semi := strings.IndexByte(s, ';'); semi >= 0 {
			s = stripSemicolonSecrets(s)
		}
		s = stripTrailingJDBCColonKV(s)
		at = strings.LastIndexByte(s, '@')
	}
	if at >= 0 {
		head, tail := s[:at], s[at:]
		if semi := strings.IndexByte(tail, ';'); semi >= 0 {
			tail = stripSemicolonSecrets(tail)
		}
		if q := strings.IndexByte(tail, '?'); q >= 0 {
			tail = tail[:q]
		}
		if col := oracleDriverColonEnd(head); col >= 0 {
			return head[:col+1] + tail
		}
		return tail
	}
	return s
}

func hasJDBCPropAssignBeforeAt(prefix string) bool {
	for i := 0; i < len(prefix); i++ {
		if (prefix[i] == ';' || prefix[i] == ':') && hasKVAssignPrefix(prefix[i+1:]) {
			return true
		}
	}
	return false
}

func stripTrailingJDBCColonKV(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == ':' && hasKVAssignPrefix(s[i+1:]) {
			eq := strings.IndexByte(s[i+1:], '=')
			if eq > 0 && !strings.ContainsRune(s[i+1:i+1+eq], '@') {
				return s[:i]
			}
		}
	}
	return s
}

func oracleDriverColonEnd(head string) int {
	colons := 0
	for i := 0; i < len(head); i++ {
		if head[i] == ':' {
			colons++
			if colons == 3 {
				return i
			}
		}
	}
	return strings.LastIndexByte(head, ':')
}
