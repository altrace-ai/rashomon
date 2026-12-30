package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/reconcile"
)

const graphReconcileUsage = `  rashomon graph reconcile --configs PATH [--repo DIR] [--json] [--out FILE] [DIR]
                               reconcile multi-tenant YAML/JSON configs from a
                               directory or .tar/.tar.gz bundle at PATH against
                               DIR (default the working directory): 2-hop
                               config-to-resource bindings, 95% Wilson score
                               outlier drift, unresolved upstream wires, and
                               cross-repo fleet ABI/version matrix

`

type reconcileAsk struct {
	configs string
	repo    string
	extra   []string
	out     string
	asJSON  bool
}

func parseReconcileArgs(args []string) (reconcileAsk, error) {
	var a reconcileAsk
	var dir string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			a.asJSON = true
		case arg == "--configs":
			v, next, err := takeFlagValue(args, i, "--configs")
			if err != nil {
				return a, err
			}
			a.configs, i = v, next
		case strings.HasPrefix(arg, "--configs="):
			a.configs = strings.TrimPrefix(arg, "--configs=")
			if a.configs == "" {
				return a, errors.New("--configs needs a value")
			}
		case arg == "--repo":
			v, next, err := takeFlagValue(args, i, "--repo")
			if err != nil {
				return a, err
			}
			if a.repo == "" {
				a.repo = v
			} else {
				a.extra = append(a.extra, v)
			}
			i = next
		case strings.HasPrefix(arg, "--repo="):
			v := strings.TrimPrefix(arg, "--repo=")
			if v == "" {
				return a, errors.New("--repo needs a value")
			}
			if a.repo == "" {
				a.repo = v
			} else {
				a.extra = append(a.extra, v)
			}
		case arg == "--out":
			v, next, err := takeFlagValue(args, i, "--out")
			if err != nil {
				return a, err
			}
			a.out, i = v, next
		case strings.HasPrefix(arg, "--out="):
			a.out = strings.TrimPrefix(arg, "--out=")
			if a.out == "" {
				return a, errors.New("--out needs a file")
			}
		case strings.HasPrefix(arg, "-"):
			return a, fmt.Errorf("unknown argument %q", arg)
		case dir != "":
			return a, errors.New("graph reconcile takes at most one DIR")
		default:
			dir = arg
		}
	}
	if a.configs == "" {
		return a, errors.New("graph reconcile needs --configs PATH")
	}
	if a.repo == "" {
		if dir != "" {
			a.repo = dir
		} else {
			a.repo = "."
		}
	} else if dir != "" {
		a.extra = append(a.extra, dir)
	}
	return a, nil
}

func takeFlagValue(args []string, i int, flag string) (string, int, error) {
	if i+1 >= len(args) {
		return "", i, fmt.Errorf("%s needs a value", flag)
	}
	v := args[i+1]
	if v == "" {
		return "", i + 1, fmt.Errorf("%s needs a value", flag)
	}
	return v, i + 1, nil
}

func checkReconcileOut(out string) error {
	if out == "" {
		return errors.New("--out needs a file")
	}
	if os.IsPathSeparator(out[len(out)-1]) {
		return fmt.Errorf("--out %q names a directory: give a file to write", out)
	}
	if fi, err := os.Stat(out); err == nil && fi.IsDir() {
		return fmt.Errorf("--out %q is a directory: give a file to write", out)
	}
	dir := filepath.Dir(out)
	fi, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("--out %q is in a directory that does not exist: make %s first", out, dir)
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("--out %q: %s is not a directory", out, dir)
	}
	return nil
}

func graphReconcile(args []string, stdout io.Writer) error {
	ask, err := parseReconcileArgs(args)
	if err != nil {
		return err
	}
	if ask.out != "" {
		if err := checkReconcileOut(ask.out); err != nil {
			return err
		}
	}
	rep, err := reconcile.Reconcile(reconcile.Options{
		ConfigsPath: ask.configs,
		RepoRoot:    ask.repo,
		ExtraRepos:  ask.extra,
	})
	if err != nil {
		return err
	}
	var payload []byte
	if ask.asJSON {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return err
		}
		payload = buf.Bytes()
	} else {
		payload = []byte(reconcile.FormatText(rep))
	}
	if ask.out != "" {
		if err := writeShareFile(ask.out, payload); err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "Wrote %s\n", shown(ask.out))
		return err
	}
	_, err = stdout.Write(payload)
	return err
}
