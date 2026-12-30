package index

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/rootio"
)

// Refreshed is the configuration RefreshConfig computed for root when merging
// newly discovered project units into an existing .rashomon/graph.json (or
// inferring one afresh when none exists yet).
type Refreshed struct {
	Config  Config
	Bytes   []byte
	Added   []InferredUnit
	Pruned  []Unit
	Left    []lang.Left
	Created bool // true when no configuration file existed yet
}

// RefreshConfig re-runs full multi-language project discovery (Infer) over root
// and merges any newly discovered units into root's existing configuration,
// preserving existing service_map entries, knowledge records, and live
// hand-configured units while pruning units whose path no longer exists on disk.
// When no configuration exists yet, it returns the fresh Inferred configuration
// with Created=true. It writes nothing to disk.
func RefreshConfig(root string) (Refreshed, error) {
	existing, rerr := ReadConfig(root)
	switch {
	case errors.Is(rerr, fs.ErrNotExist):
		inf, err := Infer(root)
		return Refreshed{
			Config:  inf.Config,
			Bytes:   inf.Bytes,
			Added:   inf.Units,
			Left:    inf.Left,
			Created: true,
		}, err
	case rerr != nil:
		return Refreshed{}, rerr
	}

	inf, err := Infer(root)
	if err != nil && !errors.Is(err, ErrNoConfig) {
		return Refreshed{Left: inf.Left}, err
	}

	type unitKey struct{ lang, path string }
	kept := make([]Unit, 0, len(existing.Units)+len(inf.Units))
	seen := map[unitKey]bool{}
	var pruned []Unit
	for _, u := range existing.Units {
		if !unitPathExists(root, u.Path) {
			pruned = append(pruned, u)
			continue
		}
		if u.Modules == nil {
			u.Modules = []string{}
		}
		k := unitKey{u.Lang, u.Path}
		if !seen[k] {
			seen[k] = true
			kept = append(kept, u)
		}
	}

	var added []InferredUnit
	for _, iu := range inf.Units {
		k := unitKey{iu.Lang, iu.Path}
		if seen[k] {
			continue
		}
		seen[k] = true
		added = append(added, iu)
	}

	merged, added, extraLeft, err := fitMergedConfig(existing, kept, added)
	left := append(slices.Clone(inf.Left), extraLeft...)
	if err != nil {
		return Refreshed{Added: added, Pruned: pruned, Left: left}, err
	}
	if len(merged.Units) == 0 {
		return Refreshed{Pruned: pruned, Left: left}, ErrNoConfig
	}
	b, err := encodeFullConfig(merged)
	if err != nil {
		return Refreshed{Left: left}, err
	}
	return Refreshed{
		Config: merged,
		Bytes:  b,
		Added:  added,
		Pruned: pruned,
		Left:   left,
	}, nil
}

// WriteRefreshedConfig atomically replaces ConfigFile under r with content,
// refusing to overwrite a symlink or directory at ConfigFile.
func WriteRefreshedConfig(r *os.Root, content []byte) error {
	name := filepath.FromSlash(ConfigFile)
	if fi, err := r.Lstat(name); err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("%s: refusing to overwrite non-regular entry (%s)", filepath.Join(r.Name(), name), fi.Mode().Type())
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return rootio.ReplaceFile(r, name, 0o644, MaxConfigBytes, func(w io.Writer) error {
		_, err := w.Write(content)
		return err
	})
}

func unitPathExists(root, rel string) bool {
	if rel == "" || rel == "." {
		return true
	}
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

func fitMergedConfig(existing Config, kept []Unit, added []InferredUnit) (Config, []InferredUnit, []lang.Left, error) {
	sm := maps.Clone(existing.ServiceMap)
	if sm == nil {
		sm = map[string]string{}
	}
	know := slices.Clone(existing.Knowledge)
	if know == nil {
		know = []Knowledge{}
	}
	buildCfg := func(curAdded []InferredUnit) Config {
		us := make([]Unit, 0, len(kept)+len(curAdded))
		us = append(us, kept...)
		for _, iu := range curAdded {
			us = append(us, iu.declared())
		}
		return Config{Units: us, ServiceMap: sm, Knowledge: know}
	}

	cfg := buildCfg(added)
	b, err := encodeFullConfig(cfg)
	if err != nil {
		return Config{}, added, nil, err
	}
	if len(b) <= MaxConfigBytes {
		return cfg, added, nil, nil
	}

	var left []lang.Left
	why := noRoomWhy()
	for i := len(added) - 1; i >= 0 && len(b) > MaxConfigBytes; i-- {
		if !added[i].Yields || len(kept)+len(added) <= 1 {
			continue
		}
		left = append(left, lang.Left{Path: added[i].Path, Why: why})
		added = slices.Delete(added, i, i+1)
		cfg = buildCfg(added)
		b, err = encodeFullConfig(cfg)
		if err != nil {
			return Config{}, added, left, err
		}
	}
	if len(b) > MaxConfigBytes {
		return Config{}, added, left, fmt.Errorf("%s: refreshed %w", ConfigFile, &regfile.OverCapError{Size: int64(len(b)), Max: MaxConfigBytes})
	}
	return cfg, added, left, nil
}

func encodeFullConfig(c Config) ([]byte, error) {
	if len(c.ServiceMap) == 0 && len(c.Knowledge) == 0 {
		return encodeConfig(c.Units), nil
	}
	smBytes, err := marshalIndentedField(c.ServiceMap)
	if err != nil {
		return nil, err
	}
	knBytes, err := marshalIndentedField(c.Knowledge)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString(configHead)
	for i, u := range c.Units {
		b.WriteString(unitLine(u))
		if i < len(c.Units)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString("  ],\n  \"service_map\": ")
	b.Write(smBytes)
	b.WriteString(",\n  \"knowledge\": ")
	b.Write(knBytes)
	b.WriteByte('\n')
	b.WriteString("}\n")
	return b.Bytes(), nil
}

func marshalIndentedField(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("  ", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
