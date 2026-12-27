package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/report"
	"github.com/altrace-ai/rashomon/v2/internal/rootio"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/ui/reportview"
)

const (
	defaultReportHTML     = "rashomon-report.html"
	unknownNoPlatformSyms = "symbols not matched, no platform graph log"
)

func withoutGraphSymbols(in intent.Intent, graphNote bool) *intent.Intent {
	if graphNote {
		in.Symbols = nil
		in.Unknown = slices.DeleteFunc(slices.Clone(in.Unknown), func(u string) bool {
			return u == unknownNoPlatformSyms
		})
	}
	return &in
}

func takeHTMLArg(args []string, i int) (string, int, bool, error) {
	if len(args[i]) >= 7 && args[i][:7] == "--html=" {
		v := args[i][7:]
		if v == "" {
			return "", i, true, errors.New("--html needs a file name")
		}
		return v, i, true, nil
	}
	if args[i] == "--html" {
		if i+1 < len(args) && args[i+1] == "" {
			return "", i + 1, true, errors.New("--html needs a file name")
		}
		out := defaultReportHTML
		if i+1 < len(args) && args[i+1][0] != '-' {
			out = args[i+1]
			i++
		}
		return out, i, true, nil
	}
	return "", i, false, nil
}

func checkReportHTMLOut(out string) error {
	if out == "" {
		return errors.New("--html needs a file name")
	}
	if os.IsPathSeparator(out[len(out)-1]) {
		return fmt.Errorf("--html %q names a directory: give a file to write", out)
	}
	if fi, err := os.Stat(out); err == nil && fi.IsDir() {
		return fmt.Errorf("--html %q is a directory: give a file to write", out)
	}
	dir := filepath.Dir(out)
	fi, err := os.Stat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("--html %q is in a directory that does not exist: make %s first", out, dir)
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("--html %q: %s is not a directory", out, dir)
	}
	return nil
}

func writeReportHTML(sessionID string, redact bool, out string, other []reportFlag, stdout io.Writer) error {
	for _, f := range other {
		if f.on {
			return fmt.Errorf("--html takes only --session and --redact: drop %s", f.name)
		}
	}
	if err := checkReportHTMLOut(out); err != nil {
		return err
	}
	target := sessionID
	if target == "" {
		if id, ok, err := latestSession(); err != nil && !errors.Is(err, store.ErrNoStore) {
			return err
		} else if ok {
			target = id
		}
	}
	rep, key, err := reportOrEmpty(target, "", time.Now())
	if err != nil {
		return err
	}
	if redact {
		rep = report.Redact(rep, key)
	}
	ov := map[string]string{}
	for i := range rep.Sessions {
		s := &rep.Sessions[i]
		if s.SessionID == store.UnattributedSession {
			continue
		}
		single := *rep
		single.Sessions = []report.Session{*s}
		var b bytes.Buffer
		if report.Overview(&b, &single) == nil {
			ov[s.SessionID] = b.String()
		}
		s.Account = report.Account{}
	}
	htmlBytes, err := reportview.Render(reportview.Page{Report: rep, Overview: ov})
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(filepath.Dir(out))
	if err != nil {
		return err
	}
	defer root.Close() //nolint:errcheck // directory opened for atomic replace
	name := filepath.Base(out)
	if err := rootio.ReplaceFile(root, name, 0o600, int64(len(htmlBytes)), func(w io.Writer) error {
		_, werr := w.Write(htmlBytes)
		return werr
	}); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Wrote %s\n", out)
	return err
}
