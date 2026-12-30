package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/pgraph"
)

func TestPgraph2_PartialLoadRefusedPreservesLiveFacts(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	root := repo(t, map[string]string{
		"go.mod":       "module example.test/mid\n\ngo 1.25.0\n",
		"core/core.go": "package core\n\nfunc ID() int { return 1 }\n",
		"api/api.go":   "package api\n\nimport \"example.test/mid/core\"\n\nfunc Serve() int { return core.ID() }\n",
		"util/util.go": "package util\n\nfunc Help() int { return 2 }\n",
	})
	if code, _, errs := sync(root); code != 0 {
		t.Fatalf("initial sync: exit %d, stderr %q", code, errs)
	}
	logPath := filepath.Join(root, ".pgraph", "pgraph.log")
	digestsPath := filepath.Join(root, ".pgraph", "pgraph.digests")
	beforeLog := read(t, logPath)
	beforeDigests := read(t, digestsPath)

	// Repro A: introduce a type error in core while util stays healthy.
	write(t, filepath.Join(root, "core", "core.go"), "package core\n\nfunc ID() int { return undefinedSym }\n")
	code, out, errs := sync(root)
	if code != 1 || out != "" {
		t.Fatalf("partial sync: exit %d, stdout %q, stderr %q; want exit 1 and no stdout", code, out, errs)
	}
	if !bytes.Equal(read(t, logPath), beforeLog) {
		t.Error("partial sync rewrote pgraph.log and retracted broken packages' live facts")
	}
	if !bytes.Equal(read(t, digestsPath), beforeDigests) {
		t.Error("partial sync rewrote pgraph.digests")
	}

	// Hook mode refuses without touching log/digests and remembers the refusal.
	code, out, errs = hookRun(t, payload(root))
	if code != 0 || out != "" || !strings.HasPrefix(errs, "pgraph: not synced") {
		t.Fatalf("partial hook: exit %d, stdout %q, stderr %q", code, out, errs)
	}
	if !bytes.Equal(read(t, logPath), beforeLog) {
		t.Error("partial hook rewrote pgraph.log")
	}
	walk := readWalk(filepath.Join(root, ".pgraph"))
	if !walk.refused || walk.synced {
		t.Errorf("walk after partial hook = %+v, want refused=true synced=false", walk)
	}
}

func TestPgraph2_PartialLoadColdCacheSelfHeals(t *testing.T) {
	t.Setenv("CLAUDE_PROJECT_DIR", "")
	root := repo(t, map[string]string{
		"go.mod": "module example.test/mixedcold\n\ngo 1.25.0\n\nrequire example.invalid/nope v1.2.3\n",
		"go.sum": "example.invalid/nope v1.2.3 h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n" +
			"example.invalid/nope v1.2.3/go.mod h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n",
		"healthy/h.go": "package healthy\n\nfunc Ok() int { return 1 }\n",
		"broken/b.go":  "package broken\n\nimport _ \"example.invalid/nope\"\n",
	})
	// CLI must recognize cold cache and print coldCacheHint, writing nothing.
	code, out, errs := sync(root)
	if code != 1 || out != "" || !strings.Contains(errs, "go mod download") {
		t.Fatalf("partial cold cache sync: exit %d, stdout %q, stderr %q; want exit 1 with coldCacheHint", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(root, ".pgraph")); err == nil {
		t.Error("partial cold cache sync wrote .pgraph")
	}

	// Hook mode must NOT remember a cold-cache refusal so go mod download self-heals.
	if err := os.MkdirAll(filepath.Join(root, ".pgraph"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, _, errs = hookRun(t, payload(root))
	if code != 0 || !strings.Contains(errs, "module cache empty") {
		t.Fatalf("partial cold cache hook: exit %d, stderr %q; want module cache empty", code, errs)
	}
	if walk := readWalk(filepath.Join(root, ".pgraph")); walk.refused || walk.synced {
		t.Errorf("cold cache refusal was remembered in walk file: %+v", walk)
	}
}

func TestPgraph2_EvalAndLinkRefusePartialLoad(t *testing.T) {
	dir := module(t, map[string]string{
		"go.mod":        "module example.test/part\n\ngo 1.25.0\n",
		"okpkg/ok.go":   "package okpkg\n\nfunc OK() int { return 1 }\n",
		"badpkg/bad.go": "package badpkg\n\nfunc Bad() { _ = missingIdent }\n",
		"labels.tsv":    "corpus\tpart\n",
	})
	var out, errb bytes.Buffer
	if code := run([]string{"eval", dir}, &out, &errb); code != 1 {
		t.Errorf("pgraph eval on partial module: exit %d, stderr %q; want 1", code, errb.String())
	}
	good := module(t, map[string]string{
		"go.mod":      "module example.test/part\n\ngo 1.25.0\n",
		"okpkg/ok.go": "package okpkg\n\nfunc OK() int { return 1 }\n",
	})
	out.Reset()
	errb.Reset()
	if code := run([]string{"link", good, dir}, &out, &errb); code != 1 {
		t.Errorf("pgraph link on partial module: exit %d, stderr %q; want 1", code, errb.String())
	}
}

func TestPgraph2_GoWorkSyncHandlesUnlistedRootAndOutsideUse(t *testing.T) {
	t.Run("unlisted module under root is synced alongside go.work", func(t *testing.T) {
		root := module(t, map[string]string{
			"go.work":       "go 1.25.0\n\nuse ./a\n",
			"a/go.mod":      "module example.test/a\n\ngo 1.25.0\n",
			"a/a.go":        "package a\n\nfunc A() {}\n",
			"tools/go.mod":  "module example.test/tools\n\ngo 1.25.0\n",
			"tools/tool.go": "package tools\n\nfunc T() {}\n",
		})
		code, out, errs := sync(root)
		if code != 0 || !strings.HasPrefix(out, "pgraph: synced 2 packages in 2 modules into") {
			t.Fatalf("sync: exit %d, stdout %q, stderr %q", code, out, errs)
		}
		l, err := pgraph.DecodeLog(read(t, filepath.Join(root, ".pgraph", "pgraph.log")))
		if err != nil {
			t.Fatal(err)
		}
		foundA, foundTools := false, false
		for _, f := range l.Live() {
			if f.Triple().Subject == "pkg:example.test/a" {
				foundA = true
			}
			if f.Triple().Subject == "pkg:example.test/tools" {
				foundTools = true
			}
		}
		if !foundA || !foundTools {
			t.Errorf("missing facts: foundA=%v foundTools=%v", foundA, foundTools)
		}
	})

	t.Run("root go.mod not listed in go.work is synced with GOWORK=off", func(t *testing.T) {
		root := module(t, map[string]string{
			"go.work":  "go 1.25.0\n\nuse ./a\n",
			"go.mod":   "module example.test/root\n\ngo 1.25.0\n",
			"root.go":  "package root\n\nfunc Root() {}\n",
			"a/go.mod": "module example.test/a\n\ngo 1.25.0\n",
			"a/a.go":   "package a\n\nfunc A() {}\n",
		})
		code, out, errs := sync(root)
		if code != 0 || !strings.HasPrefix(out, "pgraph: synced 2 packages in 2 modules into") {
			t.Fatalf("sync: exit %d, stdout %q, stderr %q", code, out, errs)
		}
		digests := string(read(t, filepath.Join(root, ".pgraph", "pgraph.digests")))
		if !strings.Contains(digests, "example.test/root\troot.go\t") || !strings.Contains(digests, "example.test/a\ta/a.go\t") {
			t.Errorf("digests missing root or a:\n%s", digests)
		}
	})

	t.Run("go.work with outside-root use falls back to per-module sync", func(t *testing.T) {
		base := module(t, map[string]string{
			"lib/go.mod":  "module example.test/lib\n\ngo 1.25.0\n",
			"lib/lib.go":  "package lib\n\nfunc L() {}\n",
			"app/go.work": "go 1.25.0\n\nuse (\n\t.\n\t../lib\n)\n",
			"app/go.mod":  "module example.test/app\n\ngo 1.25.0\n",
			"app/app.go":  "package app\n\nfunc A() {}\n",
		})
		appRoot := filepath.Join(base, "app")
		code, out, errs := sync(appRoot)
		if code != 0 || !strings.HasPrefix(out, "pgraph: synced 1 package in 1 module into") {
			t.Fatalf("sync with outside-root go.work: exit %d, stdout %q, stderr %q", code, out, errs)
		}
	})
}
