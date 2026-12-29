package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/pgraph"
)

func TestPgraphVersion(t *testing.T) {
	for _, flag := range []string{"version", "--version", "-version", "-v"} {
		var out, errb bytes.Buffer
		code := run([]string{flag}, &out, &errb)
		if code != 0 || errb.Len() != 0 {
			t.Errorf("%s: exit %d, stderr %q; want 0 and empty stderr", flag, code, errb.String())
		}
		line := strings.TrimSpace(out.String())
		if !strings.HasPrefix(line, "pgraph ") || len(line) <= len("pgraph ") {
			t.Errorf("%s: stdout %q; want clean 'pgraph <version>' output", flag, out.String())
		}
	}

	var out, errb bytes.Buffer
	if code := run([]string{"--version", "extra"}, &out, &errb); code != 2 || out.Len() != 0 {
		t.Errorf("--version extra: exit %d, stdout %q; want 2 and empty stdout", code, out.String())
	}
}

func TestPgraphSync_GoWorkWorkspace(t *testing.T) {
	root := module(t, map[string]string{
		"go.work":     "go 1.25.0\n\nuse (\n\t./moda\n\t./modb\n)\n",
		"moda/go.mod": "module example.com/moda\n\ngo 1.25.0\n\nrequire example.com/modb v0.0.0\n",
		"moda/a.go":   "package moda\n\nimport \"example.com/modb\"\n\nfunc Run() { modb.Ping() }\n",
		"modb/go.mod": "module example.com/modb\n\ngo 1.25.0\n",
		"modb/b.go":   "package modb\n\nfunc Ping() {}\n",
	})
	code, out, errs := sync(root)
	if code != 0 || errs != "" {
		t.Fatalf("sync(go.work): exit %d, stdout %q, stderr %q", code, out, errs)
	}
	l, err := pgraph.DecodeLog(read(t, filepath.Join(root, ".pgraph", "pgraph.log")))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range l.Live() {
		if f.Triple() == (pgraph.Triple{Subject: "func:example.com/moda.Run", Predicate: pgraph.Calls, Object: "func:example.com/modb.Ping"}) {
			found = true
		}
	}
	if !found {
		t.Errorf("go.work sync missing cross-module call edge")
	}
}
