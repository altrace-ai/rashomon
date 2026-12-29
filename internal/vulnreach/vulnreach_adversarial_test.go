package vulnreach

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/harnessaudit"
)

func TestAdversarialP0_UnmatchedIdentityAliasesAndTransitives(t *testing.T) {
	dir := t.TempDir()
	putTestFiles(t, dir, map[string]string{
		"app/main.py":      "import yaml\n",
		"app/Server.java":  "import org.apache.logging.log4j.LogManager;\n",
		"app/main.go":      "package main\nimport _ \"net/http\"\n",
		"requirements.txt": "PyYAML==6.0\nrequests==2.31.0\n",
		"uv.lock":          "[[package]]\nname = \"urllib3\"\nversion = \"1.26.4\"\n",
	})
	commit := gitInitCommit(t, dir)
	rev := graph.RevCommit(commit)
	prov := graph.Prov{Extractor: "pylite", Version: "17"}
	s := graph.NewStore()
	s.AssertNode(graph.Node{ID: "file:app/main.py", Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Prov: prov})
	s.AssertNode(graph.Node{ID: "file:app/Server.java", Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Prov: prov})
	s.AssertNode(graph.Node{ID: "file:app/main.go", Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Prov: prov})
	s.AssertNode(graph.Node{ID: "pkg:py:yaml", Kind: "pkg", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Prov: prov, Attrs: map[string]string{"name": "yaml", "lang": "py"}})
	s.AssertNode(graph.Node{ID: "pkg:java:org.apache.logging", Kind: "pkg", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Prov: prov, Attrs: map[string]string{"name": "org.apache.logging", "lang": "java"}})
	s.AssertNode(graph.Node{ID: "pkg:go:net/http", Kind: "pkg", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Prov: prov, Attrs: map[string]string{"name": "net/http", "lang": "go"}})
	s.AssertEdge(graph.Edge{Src: "file:app/main.py", Pred: graph.Imports, Dst: "pkg:py:yaml", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Prov: prov})
	s.AssertEdge(graph.Edge{Src: "file:app/Server.java", Pred: graph.Imports, Dst: "pkg:java:org.apache.logging", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Prov: prov})
	s.AssertEdge(graph.Edge{Src: "file:app/main.go", Pred: graph.Imports, Dst: "pkg:go:net/http", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Prov: prov})
	saveIndexAt(t, dir, commit, s, nil)

	advs := []Advisory{
		{
			ID: "CVE-P01-PYYAML",
			Affected: []Affected{{
				Package: Package{Ecosystem: "PyPI", Name: "PyYAML"},
				Ranges:  []Range{{Type: "ECOSYSTEM", Events: []Event{{Introduced: "0"}, {Fixed: "6.0.1"}}}},
			}},
		},
		{
			ID: "CVE-P01-LOG4J",
			Affected: []Affected{{
				Package: Package{Ecosystem: "Maven", Name: "org.apache.logging.log4j:log4j-core"},
				Ranges:  []Range{{Type: "ECOSYSTEM", Events: []Event{{Introduced: "2.0"}, {Fixed: "2.17.1"}}}},
			}},
		},
		{
			ID: "CVE-P01-GO-STDLIB",
			Affected: []Affected{{
				Package:           Package{Ecosystem: "Go", Name: "stdlib"},
				Ranges:            []Range{{Type: "SEMVER", Events: []Event{{Introduced: "0"}, {Fixed: "1.23.0"}}}},
				EcosystemSpecific: &EcosystemSpec{Imports: []ImportSymbols{{Path: "net/http"}}},
			}},
		},
		{
			ID: "CVE-P01-NUGET",
			Affected: []Affected{{
				Package: Package{Ecosystem: "NuGet", Name: "Newtonsoft.Json"},
				Ranges:  []Range{{Type: "ECOSYSTEM", Events: []Event{{Introduced: "0"}}}},
			}},
		},
		{
			ID:       "CVE-P01-EMPTY-AFF",
			Affected: nil,
		},
		{
			ID: "CVE-P02-TRANSITIVE",
			Affected: []Affected{{
				Package: Package{Ecosystem: "PyPI", Name: "urllib3"},
				Ranges:  []Range{{Type: "ECOSYSTEM", Events: []Event{{Introduced: "0"}, {Fixed: "1.26.5"}}}},
			}},
		},
	}

	rep, err := Analyze(Options{Root: dir, Advisories: advs})
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	byID := map[string]AdvisoryResult{}
	for _, r := range rep.Results {
		byID[r.Advisory.ID] = r
	}
	for _, id := range []string{"CVE-P01-PYYAML", "CVE-P01-LOG4J", "CVE-P01-GO-STDLIB", "CVE-P01-NUGET", "CVE-P01-EMPTY-AFF", "CVE-P02-TRANSITIVE"} {
		r := byID[id]
		if r.Status == StatusNotAffected {
			t.Errorf("%s falsely emitted not_affected: %+v", id, r)
		}
	}
	if !slices.Contains(byID["CVE-P01-PYYAML"].ProdFiles, "app/main.py") {
		t.Errorf("PyYAML did not match pkg:py:yaml: %+v", byID["CVE-P01-PYYAML"])
	}
	if !slices.Contains(byID["CVE-P01-LOG4J"].ProdFiles, "app/Server.java") {
		t.Errorf("Maven log4j did not match pkg:java:org.apache.logging: %+v", byID["CVE-P01-LOG4J"])
	}
	if !slices.Contains(byID["CVE-P01-GO-STDLIB"].ProdFiles, "app/main.go") {
		t.Errorf("Go stdlib did not match pkg:go:net/http: %+v", byID["CVE-P01-GO-STDLIB"])
	}
	// Verify VEX Product.ID does not leak local absolute path and Subcomponent.ID is a PURL
	for _, st := range rep.VEX.Statements {
		for _, p := range st.Products {
			if strings.Contains(p.ID, dir) || strings.HasPrefix(p.ID, "repo:/") {
				t.Errorf("VEX product @id leaks local path: %q", p.ID)
			}
			for _, sub := range p.Subcomponents {
				if strings.HasPrefix(sub.ID, "pkg:py:") || strings.HasPrefix(sub.ID, "pkg:go:") {
					t.Errorf("VEX subcomponent @id is raw graph ID instead of PURL: %q", sub.ID)
				}
			}
		}
	}
}

func TestAdversarialP03AndP17_RangesManifestFloorAndMonorepo(t *testing.T) {
	dir := t.TempDir()
	putTestFiles(t, dir, map[string]string{
		"service-a/app.py":           "import requests\n",
		"service-a/requirements.txt": "requests==2.32.0\n",
		"service-b/app.py":           "import requests\n",
		"service-b/requirements.txt": "requests==2.31.0\n",
		"pkg-range/app.py":           "import flask\n",
		"pkg-range/pyproject.toml":   "[project]\ndependencies = [\"flask>=2.0.0\"]\n",
		"ver-test/app.py":            "import multi\nimport pre\nimport four\nimport gitonly\n",
		"ver-test/requirements.txt":  "multi==1.1.0\npre==2.0.0rc1\nfour==1.2.3.1\ngitonly==1.0.0\n",
	})
	commit := gitInitCommit(t, dir)
	rev := graph.RevCommit(commit)
	s := graph.NewStore()
	for _, f := range []string{"service-a/app.py", "service-b/app.py", "pkg-range/app.py", "ver-test/app.py"} {
		s.AssertNode(graph.Node{ID: graph.FileID(f), Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev})
	}
	for _, p := range []string{"requests", "flask", "multi", "pre", "four", "gitonly"} {
		s.AssertNode(graph.Node{ID: graph.ID("pkg:py:" + p), Kind: "pkg", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"name": p, "lang": "py"}})
	}
	s.AssertEdge(graph.Edge{Src: "file:service-a/app.py", Pred: graph.Imports, Dst: "pkg:py:requests", Tier: graph.Algorithmic, Conf: 1, Rev: rev})
	s.AssertEdge(graph.Edge{Src: "file:service-b/app.py", Pred: graph.Imports, Dst: "pkg:py:requests", Tier: graph.Algorithmic, Conf: 1, Rev: rev})
	s.AssertEdge(graph.Edge{Src: "file:pkg-range/app.py", Pred: graph.Imports, Dst: "pkg:py:flask", Tier: graph.Algorithmic, Conf: 1, Rev: rev})
	for _, p := range []string{"multi", "pre", "four", "gitonly"} {
		s.AssertEdge(graph.Edge{Src: "file:ver-test/app.py", Pred: graph.Imports, Dst: graph.ID("pkg:py:" + p), Tier: graph.Algorithmic, Conf: 1, Rev: rev})
	}
	saveIndexAt(t, dir, commit, s, nil)

	advs := []Advisory{
		{
			ID: "CVE-MONOREPO",
			Affected: []Affected{{
				Package: Package{Ecosystem: "PyPI", Name: "requests"},
				Ranges:  []Range{{Type: "ECOSYSTEM", Events: []Event{{Introduced: "0"}, {Fixed: "2.32.0"}}}},
			}},
		},
		{
			ID: "CVE-MANIFEST-FLOOR",
			Affected: []Affected{{
				Package: Package{Ecosystem: "PyPI", Name: "flask"},
				Ranges:  []Range{{Type: "ECOSYSTEM", Events: []Event{{Introduced: "0"}, {Fixed: "2.0.0"}}}},
			}},
		},
		{
			ID: "CVE-MULTI-INTERVAL",
			Affected: []Affected{{
				Package: Package{Ecosystem: "PyPI", Name: "multi"},
				Ranges: []Range{{Type: "ECOSYSTEM", Events: []Event{
					{Introduced: "0"}, {Fixed: "1.2.5"},
					{Introduced: "2.0.0"}, {Fixed: "2.3.1"},
				}}},
			}},
		},
		{
			ID: "CVE-PRERELEASE",
			Affected: []Affected{{
				Package: Package{Ecosystem: "PyPI", Name: "pre"},
				Ranges:  []Range{{Type: "ECOSYSTEM", Events: []Event{{Introduced: "0"}, {Fixed: "2.0.0"}}}},
			}},
		},
		{
			ID: "CVE-FOUR-PART",
			Affected: []Affected{{
				Package: Package{Ecosystem: "PyPI", Name: "four"},
				Ranges:  []Range{{Type: "ECOSYSTEM", Events: []Event{{Introduced: "0"}, {Fixed: "1.2.3.4"}}}},
			}},
		},
		{
			ID: "CVE-GIT-ONLY",
			Affected: []Affected{{
				Package: Package{Ecosystem: "PyPI", Name: "gitonly"},
				Ranges:  []Range{{Type: "GIT", Events: []Event{{Introduced: "deadbeef"}, {Fixed: "cafebabe"}}}},
			}},
		},
		{
			ID: "CVE-MIXED-AFFECTED",
			Affected: []Affected{
				{
					Package: Package{Ecosystem: "PyPI", Name: "requests"},
					Ranges:  []Range{{Type: "ECOSYSTEM", Events: []Event{{Introduced: "0"}, {Fixed: "1.0.0"}}}},
				},
				{
					Package: Package{Ecosystem: "PyPI", Name: "unresolved_other"},
					Ranges:  []Range{{Type: "ECOSYSTEM", Events: []Event{{Introduced: "0"}}}},
				},
			},
		},
	}

	rep, err := Analyze(Options{Root: dir, Advisories: advs})
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	for _, r := range rep.Results {
		if r.Status == StatusNotAffected {
			t.Errorf("%s falsely emitted not_affected: %+v", r.Advisory.ID, r)
		}
	}
}

func TestAdversarialP18AndP05_CompletenessGates(t *testing.T) {
	setupTestOnly := func(t *testing.T) (string, string, *graph.Store) {
		t.Helper()
		dir := t.TempDir()
		putTestFiles(t, dir, map[string]string{
			"tests/test_only.py": "import testpkg\n",
			"requirements.txt":   "testpkg==1.0.0\n",
		})
		commit := gitInitCommit(t, dir)
		rev := graph.RevCommit(commit)
		s := graph.NewStore()
		s.AssertNode(graph.Node{ID: "file:tests/test_only.py", Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev})
		s.AssertNode(graph.Node{ID: "pkg:py:testpkg", Kind: "pkg", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"name": "testpkg", "lang": "py"}})
		s.AssertEdge(graph.Edge{Src: "file:tests/test_only.py", Pred: graph.Imports, Dst: "pkg:py:testpkg", Tier: graph.Algorithmic, Conf: 1, Rev: rev})
		return dir, commit, s
	}
	adv := Advisory{
		ID: "CVE-GATE-1",
		Affected: []Affected{{
			Package: Package{Ecosystem: "PyPI", Name: "testpkg"},
			Ranges:  []Range{{Type: "ECOSYSTEM", Events: []Event{{Introduced: "0"}}}},
		}},
	}

	t.Run("stale_producer", func(t *testing.T) {
		dir, commit, s := setupTestOnly(t)
		saveIndexAt(t, dir, commit, s, func(h *graph.Header) {
			h.Producers = map[string]string{"py": "pylite/1"}
		})
		rep, err := Analyze(Options{Root: dir, Advisories: []Advisory{adv}})
		if err != nil || rep.Index.ProducersOK || rep.Index.Complete || rep.Results[0].Status != StatusUnderInvestigation {
			t.Fatalf("stale producer failed gate: err=%v idx=%+v res=%+v", err, rep.Index, rep.Results[0])
		}
	})

	t.Run("dirty_worktree", func(t *testing.T) {
		dir, commit, s := setupTestOnly(t)
		saveIndexAt(t, dir, commit, s, nil)
		// Uncommitted modification to requirements.txt
		if err := os.WriteFile(filepath.Join(dir, "requirements.txt"), []byte("testpkg==9.9.9\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		rep, err := Analyze(Options{Root: dir, Advisories: []Advisory{adv}})
		if err != nil || rep.Index.WorkTreeClean || rep.Index.Complete || rep.Results[0].Status != StatusUnderInvestigation {
			t.Fatalf("dirty worktree failed gate: err=%v idx=%+v res=%+v", err, rep.Index, rep.Results[0])
		}
	})

	t.Run("truncated_harness_report", func(t *testing.T) {
		dir, commit, s := setupTestOnly(t)
		saveIndexAt(t, dir, commit, s, nil)
		hRep := harnessaudit.Report{Root: dir, Truncated: true, UnreadCount: 1}
		rep, err := Analyze(Options{Root: dir, Advisories: []Advisory{adv}, HarnessReport: &hRep})
		if err != nil || rep.Index.HarnessComplete || rep.Index.Complete || rep.Results[0].Status != StatusUnderInvestigation {
			t.Fatalf("truncated harness failed gate: err=%v idx=%+v res=%+v", err, rep.Index, rep.Results[0])
		}
	})

	t.Run("infra_stratum_not_safe", func(t *testing.T) {
		dir := t.TempDir()
		putTestFiles(t, dir, map[string]string{
			"infra/lambda/handler.py": "import infrapkg\n",
			"requirements.txt":        "infrapkg==1.0.0\n",
		})
		commit := gitInitCommit(t, dir)
		rev := graph.RevCommit(commit)
		s := graph.NewStore()
		s.AssertNode(graph.Node{ID: "file:infra/lambda/handler.py", Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev})
		s.AssertNode(graph.Node{ID: "pkg:py:infrapkg", Kind: "pkg", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"name": "infrapkg", "lang": "py"}})
		s.AssertEdge(graph.Edge{Src: "file:infra/lambda/handler.py", Pred: graph.Imports, Dst: "pkg:py:infrapkg", Tier: graph.Algorithmic, Conf: 1, Rev: rev})
		saveIndexAt(t, dir, commit, s, nil)
		infraAdv := Advisory{
			ID:       "CVE-INFRA",
			Affected: []Affected{{Package: Package{Ecosystem: "PyPI", Name: "infrapkg"}}},
		}
		rep, err := Analyze(Options{Root: dir, Advisories: []Advisory{infraAdv}})
		if err != nil || rep.Results[0].Status == StatusNotAffected {
			t.Fatalf("infra/lambda/handler.py falsely marked not_affected: err=%v res=%+v", err, rep.Results[0])
		}
	})
}

func TestAdversarialP19AndP112_AMIOverflowKernelAndStage0Attribution(t *testing.T) {
	// P1-9: 64-byte crafted ELF with overflowing e_shoff must not panic in LoadAMIProfile
	dir := t.TempDir()
	crafted := make([]byte, 64)
	copy(crafted[0:4], []byte{0x7f, 'E', 'L', 'F'})
	crafted[4], crafted[5] = 2, 1
	binary.LittleEndian.PutUint16(crafted[18:20], 62)
	binary.LittleEndian.PutUint64(crafted[40:48], 0xFFFFFFFFFFFFFFC0)
	binary.LittleEndian.PutUint16(crafted[58:60], 64)
	binary.LittleEndian.PutUint16(crafted[60:62], 1)
	if err := os.WriteFile(filepath.Join(dir, "bad.so"), crafted, 0o600); err != nil {
		t.Fatal(err)
	}
	prof, err := LoadAMIProfile(dir, &AMIConfig{
		TargetArch:    "x64",
		TargetOS:      "ubuntu",
		TargetGLIBC:   "2.31",
		KernelConfigs: map[string]bool{"CONFIG_64BIT": true, "NF_TABLES": false},
		ArtifactPaths: []string{"bad.so"},
	})
	if err != nil {
		t.Fatalf("LoadAMIProfile: %v", err)
	}
	// Absent kernel key must NOT exclude advisory
	advUnknownK := Advisory{
		ID: "CVE-KERNEL-UNKNOWN",
		Affected: []Affected{{
			Package:           Package{Ecosystem: "PyPI", Name: "k"},
			EcosystemSpecific: &EcosystemSpec{Kernel: []string{"CONFIG_BPF_SYSCALL"}},
		}},
	}
	if filtered, _ := FilterAdvisoryByAMI(advUnknownK, prof); filtered {
		t.Error("absent kernel config key must not filter out advisory")
	}
	// Normalized CONFIG_ prefix + explicitly false must exclude
	advDisabledK := Advisory{
		ID: "CVE-KERNEL-DISABLED",
		Affected: []Affected{{
			Package:           Package{Ecosystem: "PyPI", Name: "k"},
			EcosystemSpecific: &EcosystemSpec{Kernel: []string{"CONFIG_NF_TABLES"}},
		}},
	}
	if filtered, _ := FilterAdvisoryByAMI(advDisabledK, prof); !filtered {
		t.Error("explicitly disabled CONFIG_NF_TABLES should filter out advisory")
	}
	// OS ubuntu matches linux
	advLinux := Advisory{
		ID: "CVE-OS-LINUX",
		Affected: []Affected{{
			Package:           Package{Ecosystem: "PyPI", Name: "k"},
			EcosystemSpecific: &EcosystemSpec{OS: []string{"linux"}, Arch: []string{"amd64"}},
		}},
	}
	if filtered, _ := FilterAdvisoryByAMI(advLinux, prof); filtered {
		t.Error("ubuntu/x64 profile must NOT exclude linux/amd64 advisory")
	}
	// Conflicting elf_arch warning disables arch exclusion
	profConflict, err := LoadAMIProfile(dir, &AMIConfig{
		TargetArch:    "arm64",
		ArtifactPaths: []string{"bad.so"}, // bad.so is x86_64 -> emits elf_arch warning
	})
	if err != nil {
		t.Fatal(err)
	}
	if filtered, _ := FilterAdvisoryByAMI(advLinux, profConflict); filtered {
		t.Error("conflicting elf_arch warning must disable arch-based AMI exclusion")
	}

	// P1-12 & P1-6 & P2: Stage-0 BOM .pth, nested node_modules lockfile, root package.json does not taint all deps
	s0Dir := t.TempDir()
	putTestFiles(t, s0Dir, map[string]string{
		"site-packages/bom.pth": "\xef\xbb\xbfimport bom_evil\n",
		"package.json":          `{"name":"root-app","scripts":{"postinstall":"echo hi"},"dependencies":{"innocent-dep":"^1.0.0"}}`,
		"package-lock.json":     "{\n  \"packages\": {\n    \"node_modules/a/node_modules/nested-evil\": {\n      \"hasInstallScript\": true\n    }\n  }\n}\n",
	})
	hRep := harnessaudit.Report{
		Root: s0Dir,
		Findings: []harnessaudit.Finding{
			{Kind: "python_pth_exec", Path: "site-packages/bom.pth"},
			{Kind: "npm_install_hook", Path: "package.json"},
			{Kind: "npm_lockfile_install_script", Path: "package-lock.json"},
		},
	}
	hits := DetectStage0(s0Dir, hRep)
	if _, ok := MatchStage0(Advisory{ID: "A1", Affected: []Affected{{Package: Package{Ecosystem: "PyPI", Name: "bom_evil"}}}}, hits); !ok {
		t.Errorf("BOM-prefixed .pth not matched in Stage0: %+v", hits)
	}
	if _, ok := MatchStage0(Advisory{ID: "A2", Affected: []Affected{{Package: Package{Ecosystem: "npm", Name: "innocent-dep"}}}}, hits); ok {
		t.Errorf("root package.json postinstall falsely tainted innocent-dep: %+v", hits)
	}
	if hit, ok := MatchStage0(Advisory{ID: "A3", Affected: []Affected{{Package: Package{Ecosystem: "npm", Name: "nested-evil"}}}}, hits); !ok || hit.Package != "nested-evil" {
		t.Errorf("nested node_modules lockfile install script not matched cleanly: ok=%v hit=%+v all=%+v", ok, hit, hits)
	}

	// P2: Duplicate advisory IDs deduplicated cleanly
	deduped := dedupeAdvisories([]Advisory{
		{ID: "CVE-DUP-1", Summary: "first", Affected: []Affected{{Package: Package{Ecosystem: "PyPI", Name: "a"}}}},
		{ID: "CVE-DUP-1", Affected: []Affected{{Package: Package{Ecosystem: "PyPI", Name: "b"}}}},
	})
	if len(deduped) != 1 || len(deduped[0].Affected) != 2 {
		t.Fatalf("dedupeAdvisories failed: %+v", deduped)
	}

	// P2: scanProdSymbols refuses path traversal outside absRoot
	outerDir := t.TempDir()
	innerDir := filepath.Join(outerDir, "sub")
	if err := os.MkdirAll(innerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outerDir, "secret.py"), []byte("SecretSymbol()\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if matched := scanProdSymbols(innerDir, []string{"../secret.py"}, []string{"SecretSymbol"}); len(matched) != 0 {
		t.Fatalf("scanProdSymbols escaped root: %v", matched)
	}

	// P1-8: Depth-truncated Stage-1 walk sets WalkTruncated and refuses not_affected
	sTrunc := graph.NewStore()
	rev := graph.RevCommit("1111111111111111111111111111111111111111")
	sTrunc.AssertNode(graph.Node{ID: "pkg:py:deeppkg", Kind: "pkg", Tier: graph.Algorithmic, Conf: 1, Rev: rev, Attrs: map[string]string{"name": "deeppkg", "lang": "py"}})
	prev := graph.ID("pkg:py:deeppkg")
	for i := range maxReachDepth + 2 {
		cur := graph.ID("sym:py:mod:fn" + string(rune('a'+(i%26))) + string(rune('0'+(i/26))))
		sTrunc.AssertNode(graph.Node{ID: cur, Kind: "sym", Tier: graph.Algorithmic, Conf: 1, Rev: rev})
		sTrunc.AssertEdge(graph.Edge{Src: cur, Pred: graph.Calls, Dst: prev, Tier: graph.Algorithmic, Conf: 1, Rev: rev})
		prev = cur
	}
	pkgNodes := collectPkgNodes(sTrunc, rev)
	wTrunc := runStage1Walk(sTrunc, rev, pkgNodes, nil, lockIndex{}, Advisory{
		ID:       "CVE-TRUNC",
		Affected: []Affected{{Package: Package{Ecosystem: "PyPI", Name: "deeppkg"}}},
	})
	if !wTrunc.truncated {
		t.Fatalf("expected truncated=true for chain exceeding maxReachDepth (%d)", maxReachDepth)
	}
}
