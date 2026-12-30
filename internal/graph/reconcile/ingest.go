package reconcile

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// IngestConfigs reads multi-tenant YAML/JSON/INI config files from a directory,
// a single config file, or a .tar / .tar.gz / .tgz archive, enforcing strict
// entry and byte caps.
func IngestConfigs(srcPath string) ([]TenantConfig, error) {
	configs, _, err := ingestConfigsDetailed(srcPath)
	return configs, err
}

func ingestConfigsDetailed(srcPath string) ([]TenantConfig, []SkippedFile, error) {
	if srcPath == "" {
		return nil, nil, fmt.Errorf("reconcile: config path is empty")
	}
	fi, err := os.Lstat(srcPath)
	if err != nil {
		return nil, nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		if target, serr := os.Stat(srcPath); serr == nil {
			fi = target
		}
	}
	var configs []TenantConfig
	var skipped []SkippedFile
	if fi.IsDir() {
		configs, skipped, err = ingestDir(srcPath)
	} else if isConfigFilename(filepath.Base(srcPath)) {
		configs, skipped, err = ingestSingleFile(srcPath)
	} else {
		configs, skipped, err = ingestArchive(srcPath)
	}
	if err != nil {
		return nil, nil, err
	}
	disambiguateInferredTenants(configs)
	return configs, skipped, nil
}

func ingestSingleFile(filePath string) ([]TenantConfig, []SkippedFile, error) {
	raw, err := regfile.ReadCapped(filePath, MaxEntryBytes)
	if err != nil {
		return nil, nil, err
	}
	configs, skipped := parseTenantConfigs(filepath.Base(filePath), raw)
	return configs, skipped, nil
}

func ingestDir(dir string) ([]TenantConfig, []SkippedFile, error) {
	d, err := regfile.OpenDir(dir)
	if err != nil {
		return nil, nil, err
	}
	_ = d.Close()

	var files []string
	var seen int
	err = filepath.WalkDir(dir, func(p string, e fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == dir {
			return nil
		}
		name := e.Name()
		if e.IsDir() {
			if strings.HasPrefix(name, ".") {
				return fs.SkipDir
			}
			return nil
		}
		if !e.Type().IsRegular() || !isConfigFilename(name) {
			return nil
		}
		if seen++; seen > MaxEntries {
			return errArchiveLimit
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		files = append(files, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	slices.Sort(files)

	var totalBytes int64
	out := make([]TenantConfig, 0, len(files))
	var skipped []SkippedFile
	for _, rel := range files {
		raw, err := regfile.ReadCapped(filepath.Join(dir, filepath.FromSlash(rel)), MaxEntryBytes)
		if err != nil {
			return nil, nil, err
		}
		totalBytes += int64(len(raw))
		if totalBytes > MaxBundleBytes {
			return nil, nil, errArchiveLimit
		}
		tcs, sk := parseTenantConfigs(rel, raw)
		out = append(out, tcs...)
		skipped = append(skipped, sk...)
	}
	return out, skipped, nil
}

func ingestArchive(archivePath string) ([]TenantConfig, []SkippedFile, error) {
	raw, err := regfile.ReadCapped(archivePath, MaxBundleBytes)
	if err != nil {
		return nil, nil, err
	}
	if isGzip(raw) || strings.HasSuffix(strings.ToLower(archivePath), ".gz") || strings.HasSuffix(strings.ToLower(archivePath), ".tgz") {
		raw, err = gunzipBounded(raw, MaxBundleBytes)
		if err != nil {
			return nil, nil, err
		}
	}
	entries, err := parseTar(raw, MaxEntries, MaxEntryBytes)
	if err != nil {
		return nil, nil, err
	}
	// Deduplicate tar members keeping the last occurrence (matching tar extraction).
	latestIdx := make(map[string]int, len(entries))
	for i, e := range entries {
		latestIdx[e.Name] = i
	}
	dedup := make([]tarEntry, 0, len(latestIdx))
	for i, e := range entries {
		if latestIdx[e.Name] == i {
			dedup = append(dedup, e)
		}
	}
	slices.SortFunc(dedup, func(a, b tarEntry) int {
		return strings.Compare(a.Name, b.Name)
	})
	out := make([]TenantConfig, 0, len(dedup))
	var skipped []SkippedFile
	for _, e := range dedup {
		if hasHiddenDir(e.Name) || !isConfigFilename(path.Base(e.Name)) {
			continue
		}
		tcs, sk := parseTenantConfigs(e.Name, e.Data)
		out = append(out, tcs...)
		skipped = append(skipped, sk...)
	}
	return out, skipped, nil
}

func hasHiddenDir(p string) bool {
	segs := strings.Split(p, "/")
	for _, seg := range segs[:len(segs)-1] {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func isConfigFilename(name string) bool {
	if strings.HasPrefix(name, ".") {
		return false
	}
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".yaml") ||
		strings.HasSuffix(lower, ".yml") ||
		strings.HasSuffix(lower, ".json") ||
		strings.HasSuffix(lower, ".cfg") ||
		strings.HasSuffix(lower, ".conf")
}

func parseTenantConfigs(rel string, raw []byte) ([]TenantConfig, []SkippedFile) {
	body := string(raw)
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return nil, []SkippedFile{{Source: rel, Reason: "empty config file"}}
	}
	lowerRel := strings.ToLower(rel)
	isYAML := !strings.HasSuffix(lowerRel, ".json") &&
		!strings.HasSuffix(lowerRel, ".cfg") &&
		!strings.HasSuffix(lowerRel, ".conf") &&
		!strings.HasPrefix(trimmed, "{") &&
		!strings.HasPrefix(trimmed, "[")
	docs := []string{body}
	if isYAML {
		if split := splitYAMLDocs(body); len(split) > 0 {
			docs = split
		}
	}
	var out []TenantConfig
	var skipped []SkippedFile
	for i, doc := range docs {
		src := rel
		if len(docs) > 1 {
			src = fmt.Sprintf("%s#%d", rel, i)
		}
		tc, trunc, err := parseOneTenantDoc(src, rel, doc)
		if err != nil {
			skipped = append(skipped, SkippedFile{Source: src, Reason: err.Error()})
			continue
		}
		if len(tc.Entries) == 0 {
			skipped = append(skipped, SkippedFile{Source: src, Reason: "no parseable key-value entries"})
			continue
		}
		if trunc {
			skipped = append(skipped, SkippedFile{Source: src, Reason: fmt.Sprintf("truncated at MaxKeysPerTenant (%d)", MaxKeysPerTenant)})
		}
		out = append(out, tc)
	}
	return out, skipped
}

func parseTenantConfig(rel string, raw []byte) (TenantConfig, bool) {
	tcs, _ := parseTenantConfigs(rel, raw)
	if len(tcs) == 0 {
		return TenantConfig{}, false
	}
	return tcs[0], true
}

func parseTenantConfigChecked(rel string, raw []byte) (TenantConfig, bool, error) {
	tc, trunc, err := parseOneTenantDoc(rel, rel, string(raw))
	if err != nil {
		return TenantConfig{}, false, err
	}
	if trunc {
		return TenantConfig{}, false, fmt.Errorf("config keys exceeded cap: %w", errArchiveLimit)
	}
	return tc, len(tc.Entries) > 0, nil
}

func parseOneTenantDoc(src, rel, doc string) (TenantConfig, bool, error) {
	kvs, truncated, err := parseConfigKVs(rel, doc)
	if err != nil {
		return TenantConfig{}, truncated, err
	}
	if len(kvs) == 0 {
		return TenantConfig{}, truncated, nil
	}
	tenant, mismatch, inferred := resolveDocTenant(rel, kvs)
	tc := TenantConfig{
		Tenant:         tenant,
		TenantMismatch: mismatch,
		Source:         src,
		byKey:          make(map[string]ConfigEntry, len(kvs)),
		inferred:       inferred,
	}
	idxByKey := make(map[string]int, len(kvs))
	for _, kv := range kvs {
		if _, dup := idxByKey[kv.key]; !dup && len(tc.Entries) >= MaxKeysPerTenant {
			truncated = true
			break
		}
		val, redacted := sanitizeConfigValue(kv.key, kv.val)
		var kind, tmpl, cid, region, account string
		if !redacted {
			kind, tmpl, cid, region, account = classifyResource(kv.key, val, tenant, inferred)
		}
		e := ConfigEntry{
			Key:        kv.key,
			Value:      val,
			Kind:       kind,
			Template:   tmpl,
			ContractID: cid,
			Region:     region,
			Account:    account,
			Redacted:   redacted,
		}
		if prevIdx, dup := idxByKey[kv.key]; dup {
			tc.Entries[prevIdx] = e
		} else {
			idxByKey[kv.key] = len(tc.Entries)
			tc.Entries = append(tc.Entries, e)
		}
		tc.byKey[kv.key] = e
	}
	return tc, truncated, nil
}

// resolveDocTenant picks the tenant identity by explicit precedence
// (tenant > tenant_id > client > client_id). When a config file lives under a
// tenant-scoped directory (e.g. <tenant>/config.json), the path-derived tenant
// is authoritative and a disagreeing payload value is recorded in mismatch.
func resolveDocTenant(rel string, kvs []rawKV) (string, string, bool) {
	order := [...]string{"tenant", "tenant_id", "client", "client_id"}
	found := [4]string{}
	for _, kv := range kvs {
		if kv.val == "" {
			continue
		}
		for i, k := range order {
			if kv.key == k && found[i] == "" {
				found[i] = kv.val
			}
		}
	}
	payloadTenant := ""
	for _, v := range found {
		if v != "" {
			payloadTenant = v
			break
		}
	}
	pathTenant, stemMismatch, fromDir := tenantFromPathKind(rel)
	if fromDir && pathTenant != "" {
		if payloadTenant != "" && payloadTenant != pathTenant {
			return pathTenant, payloadTenant, false
		}
		if stemMismatch != "" {
			return pathTenant, stemMismatch, false
		}
		return pathTenant, "", true
	}
	if payloadTenant != "" {
		return payloadTenant, "", false
	}
	return pathTenant, "", true
}

func isGenericTenantStem(stem string) bool {
	switch strings.ToLower(stem) {
	case "config", "values", "settings", "tenant", "env", "prod", "staging", "dev":
		return true
	}
	return false
}

func isNonTenantDir(dir string) bool {
	switch strings.ToLower(dir) {
	case "", ".", "tenants", "configs", "config", "conf", "clients", "envs", "environments", "env", "prod", "staging", "dev", "production", "development":
		return true
	}
	return false
}

func tenantFromPathKind(rel string) (tenant, stemMismatch string, fromDir bool) {
	base := path.Base(rel)
	if dot := strings.LastIndexByte(base, '.'); dot > 0 {
		base = base[:dot]
	}
	if strings.Contains(rel, "/") {
		parent := path.Dir(rel)
		dir := path.Base(parent)
		if isGenericTenantStem(base) {
			if !isNonTenantDir(dir) {
				return dir, "", true
			}
			grand := path.Base(path.Dir(parent))
			if !isNonTenantDir(grand) {
				return grand, "", true
			}
		} else if path.Dir(parent) != "." && !isNonTenantDir(dir) {
			if !strings.EqualFold(base, dir) {
				return dir, base, true
			}
			return dir, "", true
		} else if !isNonTenantDir(base) {
			return base, "", true
		}
	}
	return base, "", false
}

func disambiguateInferredTenants(configs []TenantConfig) {
	counts := map[string]int{}
	hasInferred := map[string]bool{}
	for _, tc := range configs {
		counts[tc.Tenant]++
		if tc.inferred {
			hasInferred[tc.Tenant] = true
		}
	}
	for i := range configs {
		tc := &configs[i]
		if !tc.inferred || counts[tc.Tenant] < 2 || !hasInferred[tc.Tenant] {
			continue
		}
		qual := qualifiedTenantFromSource(tc.Source)
		if qual == "" || qual == tc.Tenant {
			continue
		}
		tc.Tenant = qual
		for j := range tc.Entries {
			e := &tc.Entries[j]
			if e.Redacted {
				continue
			}
			e.Kind, e.Template, e.ContractID, e.Region, e.Account = classifyResource(e.Key, e.Value, tc.Tenant, true)
			tc.byKey[e.Key] = *e
		}
	}
}

func qualifiedTenantFromSource(src string) string {
	clean := src
	frag := ""
	if base, f, ok := strings.Cut(src, "#"); ok {
		clean, frag = base, "#"+f
	}
	ext := path.Ext(clean)
	stem := strings.TrimSuffix(clean, ext)
	base := path.Base(stem)
	if (base == "config" || base == "values" || base == "settings") && strings.Contains(stem, "/") {
		stem = path.Dir(stem)
	}
	stem = strings.Trim(stem, "./")
	return stem + frag
}
