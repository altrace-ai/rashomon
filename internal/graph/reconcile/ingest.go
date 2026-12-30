package reconcile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// IngestConfigs reads multi-tenant YAML/JSON config files from a directory or a
// .tar / .tar.gz / .tgz archive, enforcing strict entry and byte caps.
func IngestConfigs(srcPath string) ([]TenantConfig, error) {
	if srcPath == "" {
		return nil, fmt.Errorf("reconcile: config path is empty")
	}
	fi, err := os.Lstat(srcPath)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		if target, serr := os.Stat(srcPath); serr == nil {
			fi = target
		}
	}
	if fi.IsDir() {
		return ingestDir(srcPath)
	}
	return ingestArchive(srcPath)
}

func ingestDir(dir string) ([]TenantConfig, error) {
	d, err := regfile.OpenDir(dir)
	if err != nil {
		return nil, err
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
		return nil, err
	}
	slices.Sort(files)

	var totalBytes int64
	out := make([]TenantConfig, 0, len(files))
	for _, rel := range files {
		raw, err := regfile.ReadCapped(filepath.Join(dir, filepath.FromSlash(rel)), MaxEntryBytes)
		if err != nil {
			return nil, err
		}
		totalBytes += int64(len(raw))
		if totalBytes > MaxBundleBytes {
			return nil, errArchiveLimit
		}
		tc, ok, perr := parseTenantConfigChecked(rel, raw)
		if perr != nil {
			return nil, perr
		}
		if ok {
			out = append(out, tc)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("reconcile: no valid tenant configs found")
	}
	return out, nil
}

func ingestArchive(archivePath string) ([]TenantConfig, error) {
	raw, err := regfile.ReadCapped(archivePath, MaxBundleBytes)
	if err != nil {
		return nil, err
	}
	if isGzip(raw) || strings.HasSuffix(strings.ToLower(archivePath), ".gz") || strings.HasSuffix(strings.ToLower(archivePath), ".tgz") {
		raw, err = gunzipBounded(raw, MaxBundleBytes)
		if err != nil {
			return nil, err
		}
	}
	entries, err := parseTar(raw, MaxEntries, MaxEntryBytes)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(entries, func(a, b tarEntry) int {
		return strings.Compare(a.Name, b.Name)
	})
	out := make([]TenantConfig, 0, len(entries))
	for _, e := range entries {
		if !isConfigFilename(path.Base(e.Name)) {
			continue
		}
		tc, ok, perr := parseTenantConfigChecked(e.Name, e.Data)
		if perr != nil {
			return nil, perr
		}
		if ok {
			out = append(out, tc)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("reconcile: no valid tenant configs found")
	}
	return out, nil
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

func parseTenantConfig(rel string, raw []byte) (TenantConfig, bool) {
	tc, ok, err := parseTenantConfigChecked(rel, raw)
	return tc, ok && err == nil
}

func parseTenantConfigChecked(rel string, raw []byte) (TenantConfig, bool, error) {
	kvs, err := parseConfigKVsChecked(string(raw))
	if err != nil {
		return TenantConfig{}, false, err
	}
	if len(kvs) == 0 {
		return TenantConfig{}, false, nil
	}
	// Derive tenant identity strictly from path so self-declared tenant fields
	// cannot spoof cross-tenant bucket/resource templating (P1-28).
	tenant, stemMismatch := tenantFromPath(rel)
	declaredMismatch := stemMismatch
	for _, kv := range kvs {
		switch normalizeConfigKey(kv.key) {
		case "tenant", "tenant.id", "client", "client.id":
			if kv.val != "" && !strings.EqualFold(kv.val, tenant) {
				declaredMismatch = kv.val
			}
		}
	}
	tc := TenantConfig{
		Tenant:         tenant,
		TenantMismatch: declaredMismatch,
		Source:         rel,
		byKey:          make(map[string]ConfigEntry, min(len(kvs), MaxKeysPerTenant)),
	}
	var order []string
	for _, kv := range kvs {
		kind, tmpl, cid := classifyResource(kv.key, kv.val, tenant)
		e := ConfigEntry{
			Key:        kv.key,
			Value:      kv.val,
			Kind:       kind,
			Template:   tmpl,
			ContractID: cid,
		}
		if _, exists := tc.byKey[kv.key]; !exists {
			if len(order) >= MaxKeysPerTenant {
				return TenantConfig{}, false, errArchiveLimit
			}
			order = append(order, kv.key)
		}
		// Last-wins semantics match standard YAML/JSON overrides (P1-29).
		tc.byKey[kv.key] = e
	}
	tc.Entries = make([]ConfigEntry, 0, len(order))
	for _, k := range order {
		tc.Entries = append(tc.Entries, tc.byKey[k])
	}
	return tc, len(tc.Entries) > 0, nil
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

func tenantFromPath(rel string) (tenant, stemMismatch string) {
	base := path.Base(rel)
	if dot := strings.LastIndexByte(base, '.'); dot > 0 {
		base = base[:dot]
	}
	if strings.Contains(rel, "/") {
		parent := path.Dir(rel)
		dir := path.Base(parent)
		if isGenericTenantStem(base) {
			if !isNonTenantDir(dir) {
				return dir, ""
			}
			grand := path.Base(path.Dir(parent))
			if !isNonTenantDir(grand) {
				return grand, ""
			}
		} else if path.Dir(parent) != "." && !isNonTenantDir(dir) {
			if !strings.EqualFold(base, dir) {
				return dir, base
			}
			return dir, ""
		}
	}
	return base, ""
}
