package vulnreach

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	cfgKSMBD     = "CONFIG_KSMBD"
	cfgSMBServer = "CONFIG_SMB_SERVER"
)

// ReadAMIConfig reads a Golden-AMI profile (ami-profile.json). A kernel config
// value is a boolean, or a .config's own y, m or n; one that is neither is
// left unstated, never read as unset.
func ReadAMIConfig(filePath string) (AMIConfig, error) {
	data, err := regfile.ReadCapped(filePath, maxAMIKernelBytes)
	if err != nil {
		return AMIConfig{}, err
	}
	var raw struct {
		AMIConfig
		KernelConfigs map[string]json.RawMessage `json:"kernel_configs"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return AMIConfig{}, fmt.Errorf("vulnreach: decode AMI profile %s: %w", filePath, err)
	}
	cfg := raw.AMIConfig
	cfg.KernelConfigs, cfg.KernelBuiltin = map[string]bool{}, map[string]bool{}
	for _, k := range slices.Sorted(maps.Keys(raw.KernelConfigs)) {
		nk := normKernelConfig(k)
		if nk == "" {
			continue
		}
		val := strings.ToLower(strings.TrimSpace(strings.Trim(string(raw.KernelConfigs[k]), `"`)))
		switch val {
		case "y":
			cfg.KernelConfigs[nk], cfg.KernelBuiltin[nk] = true, true
		case "m", "true", "1":
			cfg.KernelConfigs[nk] = true
		case "n", "0", "false", "is not set", "not set":
			cfg.KernelConfigs[nk] = false
		}
	}
	aliasKSMBD(cfg.KernelConfigs)
	return cfg, nil
}

func normKernelConfig(k string) string {
	k = strings.ToUpper(strings.TrimSpace(k))
	if k == "" {
		return ""
	}
	if !strings.HasPrefix(k, "CONFIG_") {
		k = "CONFIG_" + k
	}
	return k
}

// aliasKSMBD states the option the tree guards the ksmbd server by, where a
// profile states only the name it is commonly called by.
func aliasKSMBD(cfgs map[string]bool) {
	if on, stated := cfgs[cfgKSMBD]; stated && !on {
		if _, own := cfgs[cfgSMBServer]; !own {
			cfgs[cfgSMBServer] = false
		}
	}
}

// parseKernelConfig reads a .config into dst, and the options set to y into
// builtin. An option whose value is 0 is set, to a number: it is left
// unstated, since a guard on its being defined holds.
func parseKernelConfig(raw []byte, dst, builtin map[string]bool) {
	for line := range strings.Lines(string(raw)) {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		if strings.HasPrefix(s, "# CONFIG_") && strings.HasSuffix(s, " is not set") {
			name := normKernelConfig(strings.TrimSuffix(strings.TrimPrefix(s, "# "), " is not set"))
			if name != "" {
				dst[name] = false
				delete(builtin, name)
			}
			continue
		}
		if strings.HasPrefix(s, "CONFIG_") {
			if k, v, ok := strings.Cut(s, "="); ok {
				nk := normKernelConfig(k)
				if nk == "" {
					continue
				}
				v = strings.TrimSpace(v)
				delete(builtin, nk)
				switch v {
				case "", "0":
					delete(dst, nk)
				case "n":
					dst[nk] = false
				case "y":
					dst[nk], builtin[nk] = true, true
				default:
					dst[nk] = true
				}
			}
		}
	}
}
