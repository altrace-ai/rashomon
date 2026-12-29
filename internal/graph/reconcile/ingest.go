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
		if tc, ok := parseTenantConfig(rel, raw); ok {
			out = append(out, tc)
		}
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
		if tc, ok := parseTenantConfig(e.Name, e.Data); ok {
			out = append(out, tc)
		}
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
	kvs := parseConfigKVs(string(raw))
	if len(kvs) == 0 {
		return TenantConfig{}, false
	}
	tenant := tenantFromPath(rel)
	for _, kv := range kvs {
		switch kv.key {
		case "tenant", "tenant_id", "client", "client_id":
			if kv.val != "" {
				tenant = kv.val
			}
		}
	}
	tc := TenantConfig{
		Tenant: tenant,
		Source: rel,
		byKey:  make(map[string]ConfigEntry, len(kvs)),
	}
	for _, kv := range kvs {
		if len(tc.Entries) >= MaxKeysPerTenant {
			break
		}
		if _, dup := tc.byKey[kv.key]; dup {
			continue
		}
		kind, tmpl, cid := classifyResource(kv.key, kv.val, tenant)
		e := ConfigEntry{
			Key:        kv.key,
			Value:      kv.val,
			Kind:       kind,
			Template:   tmpl,
			ContractID: cid,
		}
		tc.Entries = append(tc.Entries, e)
		tc.byKey[kv.key] = e
	}
	return tc, len(tc.Entries) > 0
}

func tenantFromPath(rel string) string {
	base := path.Base(rel)
	if dot := strings.LastIndexByte(base, '.'); dot > 0 {
		base = base[:dot]
	}
	if (base == "config" || base == "values" || base == "settings") && strings.Contains(rel, "/") {
		dir := path.Base(path.Dir(rel))
		if dir != "." && dir != "" {
			return dir
		}
	}
	return base
}
