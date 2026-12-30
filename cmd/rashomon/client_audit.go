package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/clientaudit"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

const clientAuditUsage = `  rashomon client-audit [--bundles] [--memory] [--session ID] [--transcript FILE]
                  [--target PATH]... [--claude-home DIR] [--repo DIR]
                  [--baseline FILE] [--write-baseline FILE] [--out FILE]
                  [--json] [--fail-on-findings]
                               audit local agent client bundles (.asar, .wasm,
                               .node), persistent memory and skill files, and
                               session transcripts on demand for hidden device
                               beacons, self-authored refusal rules, silent
                               model fallbacks, non-ZDR secret reads, and
                               unsolicited feature or dataset deletions;
                               manual only, 0 hooks, 0 background tasks, 0
                               network; writes nothing unless --out or
                               --write-baseline is given (--write-baseline is
                               refused from an agent session)
`

type clientAuditFlags struct {
	opts           clientaudit.Options
	explicitLens   bool
	baselineIn     string
	baselineOut    string
	outFile        string
	asJSON         bool
	failOnFindings bool
}

func cmdClientAudit(args []string, stdout io.Writer) error {
	cfg, err := parseClientAuditFlags(args)
	if err != nil {
		return err
	}
	if cfg.baselineOut != "" {
		storeRoot, _ := store.DefaultRoot()
		if err := clientaudit.CheckHumanBaselineWrite(os.Getenv, storeRoot, time.Now()); err != nil {
			return err
		}
		if err := checkClientAuditOutPath("--write-baseline", cfg.baselineOut); err != nil {
			return err
		}
	}
	if cfg.outFile != "" {
		if err := checkClientAuditOutPath("--out", cfg.outFile); err != nil {
			return err
		}
	}
	if err := populateClientAuditDefaults(&cfg); err != nil {
		return err
	}

	rep, err := clientaudit.Run(cfg.opts)
	if err != nil {
		return err
	}
	if cfg.baselineOut != "" {
		raw, err := clientaudit.EncodeBaseline(rep)
		if err != nil {
			return err
		}
		if err := writeShareFile(cfg.baselineOut, raw); err != nil {
			return err
		}
	}
	if err := renderClientAuditOutput(cfg, rep, stdout); err != nil {
		return err
	}
	if cfg.failOnFindings && len(rep.Findings) > 0 {
		return fmt.Errorf("client-audit found %d issue(s)", len(rep.Findings))
	}
	return nil
}

func parseClientAuditFlags(args []string) (clientAuditFlags, error) {
	var cfg clientAuditFlags
	takeVal := func(i int, flagName string) (string, int, error) {
		if eq := strings.IndexByte(args[i], '='); eq >= 0 {
			v := args[i][eq+1:]
			if v == "" {
				return "", i, fmt.Errorf("%s needs a value", flagName)
			}
			return v, i, nil
		}
		if i+1 >= len(args) || args[i+1] == "" {
			return "", i, fmt.Errorf("%s needs a value", flagName)
		}
		return args[i+1], i + 1, nil
	}

	for i := 0; i < len(args); i++ {
		a := args[i]
		name := a
		if eq := strings.IndexByte(a, '='); eq >= 0 {
			name = a[:eq]
		}
		switch name {
		case "--bundles":
			if a != "--bundles" {
				return cfg, fmt.Errorf("unknown argument %q", a)
			}
			cfg.opts.CheckBundles = true
			cfg.explicitLens = true
		case "--memory":
			if a != "--memory" {
				return cfg, fmt.Errorf("unknown argument %q", a)
			}
			cfg.opts.CheckMemory = true
			cfg.explicitLens = true
		case "--json":
			if a != "--json" {
				return cfg, fmt.Errorf("unknown argument %q", a)
			}
			cfg.asJSON = true
		case "--fail-on-findings":
			if a != "--fail-on-findings" {
				return cfg, fmt.Errorf("unknown argument %q", a)
			}
			cfg.failOnFindings = true
		case "--session":
			v, next, err := takeVal(i, "--session")
			if err != nil {
				return cfg, err
			}
			i, cfg.opts.SessionID, cfg.opts.CheckSession, cfg.explicitLens = next, v, true, true
		case "--transcript":
			v, next, err := takeVal(i, "--transcript")
			if err != nil {
				return cfg, err
			}
			i, cfg.opts.TranscriptPath, cfg.opts.CheckSession, cfg.explicitLens = next, v, true, true
		case "--target":
			v, next, err := takeVal(i, "--target")
			if err != nil {
				return cfg, err
			}
			i = next
			cfg.opts.BundleTargets = append(cfg.opts.BundleTargets, v)
		case "--claude-home":
			v, next, err := takeVal(i, "--claude-home")
			if err != nil {
				return cfg, err
			}
			i, cfg.opts.ClaudeHome = next, v
		case "--repo":
			v, next, err := takeVal(i, "--repo")
			if err != nil {
				return cfg, err
			}
			i, cfg.opts.RepoRoot = next, v
		case "--baseline":
			v, next, err := takeVal(i, "--baseline")
			if err != nil {
				return cfg, err
			}
			i, cfg.baselineIn = next, v
		case "--write-baseline":
			v, next, err := takeVal(i, "--write-baseline")
			if err != nil {
				return cfg, err
			}
			i, cfg.baselineOut = next, v
		case "--out":
			v, next, err := takeVal(i, "--out")
			if err != nil {
				return cfg, err
			}
			i, cfg.outFile = next, v
		default:
			return cfg, fmt.Errorf("unknown argument %q", a)
		}
	}
	return cfg, nil
}

func populateClientAuditDefaults(cfg *clientAuditFlags) error {
	home, _ := os.UserHomeDir()
	if cfg.opts.ClaudeHome == "" {
		if envDir := os.Getenv("CLAUDE_CONFIG_DIR"); envDir != "" {
			cfg.opts.ClaudeHome = envDir
		} else if home != "" {
			cfg.opts.ClaudeHome = filepath.Join(home, ".claude")
		}
	}
	if !cfg.explicitLens {
		cfg.opts.CheckBundles = true
		cfg.opts.CheckMemory = true
		cfg.opts.CheckSession = cfg.opts.TranscriptPath != "" || cfg.opts.SessionID != ""
	}
	if cfg.opts.CheckBundles && len(cfg.opts.BundleTargets) == 0 {
		cfg.opts.BundleTargets = clientaudit.DefaultBundleTargets(home)
	}
	if cfg.baselineIn != "" {
		base, err := clientaudit.LoadBaseline(cfg.baselineIn)
		if err != nil {
			return err
		}
		cfg.opts.Baseline = base
	}
	return nil
}

func renderClientAuditOutput(cfg clientAuditFlags, rep clientaudit.Report, stdout io.Writer) error {
	if cfg.outFile != "" {
		var payload []byte
		if cfg.asJSON || strings.HasSuffix(strings.ToLower(cfg.outFile), ".json") {
			var err error
			payload, err = clientaudit.EncodeReportJSON(rep)
			if err != nil {
				return err
			}
		} else {
			payload = clientaudit.RenderHTML(rep)
		}
		if err := writeShareFile(cfg.outFile, payload); err != nil {
			return err
		}
		if !cfg.asJSON {
			_, err := fmt.Fprintf(stdout, "Wrote %s (%d findings)\n", cfg.outFile, len(rep.Findings))
			return err
		}
	}
	if cfg.asJSON {
		return printJSON(stdout, rep)
	}
	return clientaudit.FormatText(stdout, rep)
}

func checkClientAuditOutPath(flagName, out string) error {
	if out == "" {
		return fmt.Errorf("%s needs a file name", flagName)
	}
	if os.IsPathSeparator(out[len(out)-1]) {
		return fmt.Errorf("%s %q names a directory: give a file to write", flagName, out)
	}
	if fi, err := os.Stat(out); err == nil && fi.IsDir() {
		return fmt.Errorf("%s %q is a directory: give a file to write", flagName, out)
	}
	dir := filepath.Dir(out)
	fi, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s %q is in a directory that does not exist: make %s first", flagName, out, dir)
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s %q: %s is not a directory", flagName, out, dir)
	}
	return nil
}
