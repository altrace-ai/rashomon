package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/reconcile"
)

func TestGraphReconcileCLI_TextJSONAndOut(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repoDir := t.TempDir()
	cfgDir := t.TempDir()

	// Seed a saved graph index with a 2-hop config reference and one upstream exposer.
	st := graph.NewStore()
	rev := graph.RevCommit("c0ffee")
	st.AssertNode(graph.Node{ID: "sym:go:svc:func:Sync", Kind: "sym", Tier: graph.Declared, Conf: 1, Rev: rev})
	st.AssertNode(graph.Node{ID: "contract:cfg:s3.bucket", Kind: "contract", Tier: graph.Declared, Conf: 1, Rev: rev})
	st.AssertEdge(graph.Edge{Src: "sym:go:svc:func:Sync", Pred: graph.Reads, Dst: "contract:cfg:s3.bucket", Tier: graph.Declared, Conf: 1, Rev: rev})
	st.AssertNode(graph.Node{ID: "sym:go:svc:func:Shadow", Kind: "sym", Tier: graph.Declared, Conf: 1, Rev: rev})
	st.AssertNode(graph.Node{ID: "contract:cfg:s3.shadow", Kind: "contract", Tier: graph.Declared, Conf: 1, Rev: rev})
	st.AssertEdge(graph.Edge{Src: "sym:go:svc:func:Shadow", Pred: graph.Consumes, Dst: "contract:cfg:s3.shadow", Tier: graph.Declared, Conf: 1, Rev: rev})
	st.AssertNode(graph.Node{ID: "sym:go:infra:func:MakeBucket", Kind: "sym", Tier: graph.Declared, Conf: 1, Rev: rev})
	st.AssertNode(graph.Node{ID: "contract:s3:s3://prod-v2/{tenant}", Kind: "contract", Tier: graph.Declared, Conf: 1, Rev: rev})
	st.AssertEdge(graph.Edge{Src: "sym:go:infra:func:MakeBucket", Pred: graph.Exposes, Dst: "contract:s3:s3://prod-v2/{tenant}", Tier: graph.Declared, Conf: 1, Rev: rev})
	if err := graph.SaveFile(repoDir, st, graph.Header{Schema: 1, Repo: "test-repo", Rev: graph.HeaderRev{Commit: rev.Commit}}); err != nil {
		t.Fatal(err)
	}

	var tarBuf bytes.Buffer
	gz := gzip.NewWriter(&tarBuf)
	tw := tar.NewWriter(gz)
	for i := 1; i <= 12; i++ {
		tenant := fmt.Sprintf("c%02d", i)
		bkt := "s3://prod-v2/" + tenant
		if i == 12 {
			bkt = "s3://legacy-v1/" + tenant
		}
		body := fmt.Sprintf("tenant: %s\ns3:\n  bucket: %s\n  shadow: s3://unwired-upstream/%s\n", tenant, bkt, tenant)
		if err := os.WriteFile(filepath.Join(cfgDir, tenant+".yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = tw.WriteHeader(&tar.Header{Name: tenant + ".yaml", Mode: 0o600, Size: int64(len(body))})
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	_ = gz.Close()
	tarPath := filepath.Join(t.TempDir(), "bundle.tar.gz")
	if err := os.WriteFile(tarPath, tarBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	// Text output from directory
	out, errs, code := said(t, "graph", "reconcile", "--configs", cfgDir, repoDir)
	if code != exitOK {
		t.Fatalf("text reconcile exit %d: %s", code, errs)
	}
	has(t, out,
		"graph reconcile:",
		"2-hop bindings",
		"95% Wilson score outliers",
		"OUTLIER",
		"missing upstream wires",
		"unresolved_upstream",
		"fleet ABI/version matrix",
	)

	// JSON output from .tar.gz written via --out
	outFile := filepath.Join(t.TempDir(), "reconcile.json")
	out, errs, code = said(t, "graph", "reconcile", "--configs="+tarPath, "--repo", repoDir, "--json", "--out", outFile)
	if code != exitOK {
		t.Fatalf("json --out reconcile exit %d: %s", code, errs)
	}
	if !strings.Contains(out, "Wrote ") {
		t.Fatalf("expected Wrote confirmation, got %q", out)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	var rep reconcile.Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatalf("invalid JSON report: %v\n%s", err, raw)
	}
	if rep.Summary.Tenants != 12 || rep.Summary.OutlierGroups != 1 || rep.Summary.UnresolvedUpstream == 0 {
		t.Fatalf("unexpected CLI JSON summary: %+v", rep.Summary)
	}
}

func TestGraphReconcileCLI_RefusesInvalidArgs(t *testing.T) {
	t.Chdir(t.TempDir())
	for want, args := range map[string][]string{
		"graph reconcile needs --configs PATH": {"reconcile"},
		"--configs needs a value":              {"reconcile", "--configs"},
		`unknown argument "--bogus"`:           {"reconcile", "--configs", "x", "--bogus"},
		"--out needs a file":                   {"reconcile", "--configs", "x", "--out="},
		"does not exist":                       {"reconcile", "--configs", "x", "--out", filepath.Join("absent", "out.json")},
	} {
		_, errs, code := said(t, append([]string{"graph"}, args...)...)
		if code != exitFail || !strings.Contains(errs, want) {
			t.Errorf("%v: exit %d, %q; want %q", args, code, errs, want)
		}
	}
}
