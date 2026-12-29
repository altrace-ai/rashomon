package reconcile

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

func TestReconcile_DirAndTarGz_2Hop_Wilson46vs2_AndUpstream(t *testing.T) {
	cfgDir := t.TempDir()
	tarPath := filepath.Join(t.TempDir(), "tenants.tar.gz")

	var tarBuf bytes.Buffer
	gz := gzip.NewWriter(&tarBuf)
	tw := tar.NewWriter(gz)

	for i := 1; i <= 48; i++ {
		tenant := fmt.Sprintf("tenant-%02d", i)
		s3Bucket := "s3://lake-prod-v2/" + tenant
		ddbTable := "arn:aws:dynamodb:us-east-1:123456789012:table/orders_v2"
		sqlDSN := "postgres://db.internal:5432/billing_v2"
		unwiredBucket := "s3://shadow-partner-export/" + tenant
		if i > 46 {
			s3Bucket = "s3://lake-legacy-v1/" + tenant
		}
		yamlBody := fmt.Sprintf(`# tenant %s
tenant: %s
storage:
  s3_bucket: %s
  shadow_s3: %s
ddb:
  orders_table: %s
sql:
  dsn: %s
`, tenant, tenant, s3Bucket, unwiredBucket, ddbTable, sqlDSN)

		filePath := filepath.Join(cfgDir, tenant+".yaml")
		if err := os.WriteFile(filePath, []byte(yamlBody), 0o600); err != nil {
			t.Fatal(err)
		}
		hdr := &tar.Header{Name: "tenants/" + tenant + ".yaml", Mode: 0o600, Size: int64(len(yamlBody))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(yamlBody)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tarPath, tarBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	// Build a graph.Store (implementing graph.View) with Hop-1 and upstream edges.
	st := graph.NewStore()
	rev := graph.RevCommit("rev1")
	assertEdge := func(src graph.ID, pred graph.Pred, dst graph.ID) {
		st.AssertNode(graph.Node{ID: src, Kind: "sym", Tier: graph.Declared, Conf: 1, Rev: rev})
		st.AssertNode(graph.Node{ID: dst, Kind: "contract", Tier: graph.Declared, Conf: 1, Rev: rev})
		st.AssertEdge(graph.Edge{Src: src, Pred: pred, Dst: dst, Tier: graph.Declared, Conf: 1, Rev: rev})
	}

	assertEdge("sym:go:svc:func:Sync", graph.Reads, "contract:cfg:storage.s3_bucket")
	assertEdge("sym:go:svc:func:SaveOrder", graph.Writes, "contract:cfg:ddb.orders_table")
	assertEdge("sym:go:svc:func:MigrateDB", graph.Migrates, "contract:cfg:sql.dsn")
	assertEdge("sym:go:svc:func:ExportShadow", graph.Consumes, "contract:cfg:storage.shadow_s3")

	// Upstream producers exist for lake-prod-v2, orders_v2, billing_v2, NOT for lake-legacy-v1 or shadow-partner-export.
	assertEdge("sym:go:infra:func:Buckets", graph.Exposes, "contract:s3:s3://lake-prod-v2/{tenant}")
	assertEdge("sym:go:infra:func:DDB", graph.Writes, "contract:ddb:orders_v2")
	assertEdge("sym:go:infra:func:Schema", graph.Migrates, "contract:sql:postgres://db.internal:5432/billing_v2")

	for _, srcPath := range []string{cfgDir, tarPath} {
		rep, err := Reconcile(Options{
			ConfigsPath: srcPath,
			View:        st,
			Rev:         rev,
		})
		if err != nil {
			t.Fatalf("Reconcile(%s): %v", srcPath, err)
		}
		if rep.Summary.Tenants != 48 {
			t.Fatalf("%s: Tenants = %d, want 48", srcPath, rep.Summary.Tenants)
		}
		if len(rep.Outliers) != 1 {
			t.Fatalf("%s: Outliers = %d, want 1 (%+v)", srcPath, len(rep.Outliers), rep.Outliers)
		}
		og := rep.Outliers[0]
		if og.ConfigKey != "storage.s3_bucket" || og.MajorityCount != 46 || !og.HasOutliers {
			t.Fatalf("%s: unexpected outlier group %+v", srcPath, og)
		}
		if len(og.Candidates) != 2 || !og.Candidates[1].IsOutlier || og.Candidates[1].Count != 2 {
			t.Fatalf("%s: expected 2-tenant Wilson outlier, got %+v", srcPath, og.Candidates)
		}
		if og.Candidates[1].Wilson.Upper >= og.Candidates[0].Wilson.Lower {
			t.Fatalf("%s: expected disjoint 95%% Wilson intervals, got majority=%+v outlier=%+v",
				srcPath, og.Candidates[0].Wilson, og.Candidates[1].Wilson)
		}
		if !slices.Equal(og.Candidates[1].Tenants, []string{"tenant-47", "tenant-48"}) {
			t.Fatalf("%s: outlier tenants = %v, want [tenant-47 tenant-48]", srcPath, og.Candidates[1].Tenants)
		}

		// Verify 2-hop resolution and missing-upstream wire discovery.
		var resolvedCount, shadowDiscovered, legacyDiscovered int
		for _, b := range rep.Bindings {
			if b.Status == StatusResolvedInGraph {
				resolvedCount++
			}
		}
		if resolvedCount == 0 {
			t.Fatalf("%s: expected resolved_in_graph 2-hop bindings", srcPath)
		}
		for _, u := range rep.UnresolvedUpstream {
			if u.Reason != StatusUnresolvedUpstream {
				t.Errorf("unexpected discovery reason: %+v", u)
			}
			if u.TargetContract == "contract:s3:s3://shadow-partner-export/{tenant}" {
				shadowDiscovered++
				if !slices.Contains(u.ReferencedBy, "sym:go:svc:func:ExportShadow") {
					t.Errorf("shadow discovery missing ReferencedBy: %+v", u)
				}
				if len(u.Tenants) != 48 {
					t.Errorf("shadow discovery tenants = %d, want 48", len(u.Tenants))
				}
			}
			if u.TargetContract == "contract:s3:s3://lake-legacy-v1/{tenant}" {
				legacyDiscovered++
				if len(u.Tenants) != 2 {
					t.Errorf("legacy discovery tenants = %d, want 2", len(u.Tenants))
				}
			}
		}
		if shadowDiscovered != 1 || legacyDiscovered != 1 {
			t.Fatalf("%s: missing expected unresolved_upstream discoveries (shadow=%d, legacy=%d): %+v",
				srcPath, shadowDiscovered, legacyDiscovered, rep.UnresolvedUpstream)
		}
	}
}

func TestWilsonScore_BalancedAndSmallSamples(t *testing.T) {
	var balanced []TenantConfig
	for i := 1; i <= 10; i++ {
		val := "s3://bucket/a"
		if i > 5 {
			val = "s3://bucket/b"
		}
		tc, ok := parseTenantConfig(fmt.Sprintf("t%02d.yaml", i), []byte("bucket: "+val+"\n"))
		if !ok {
			t.Fatal("parseTenantConfig failed")
		}
		balanced = append(balanced, tc)
	}
	if got := DetectOutliers(balanced); len(got) != 0 {
		t.Fatalf("50/50 split flagged false outliers: %+v", got)
	}
}

func TestBuildFleetMatrix_JavaPythonSparkAMIAndABIXDrift(t *testing.T) {
	ws := t.TempDir()
	repoA := filepath.Join(ws, "svc-orders")
	repoB := filepath.Join(ws, "svc-billing")
	for _, d := range []string{filepath.Join(repoA, "lib"), filepath.Join(repoB, "lib"), filepath.Join(repoB, "wheels")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeTestFile(t, filepath.Join(repoA, "pom.xml"), `<project><properties><maven.compiler.release>17</maven.compiler.release></properties></project>`)
	writeTestFile(t, filepath.Join(repoA, "pyproject.toml"), "[project]\nrequires-python = \">=3.11\"\n")
	writeTestFile(t, filepath.Join(repoA, "Dockerfile"), "FROM eclipse-temurin:17-jre\n")
	writeTestFile(t, filepath.Join(repoA, "infra.yaml"), "golden_ami: ami-0aaa1111bbbb2222c\n")
	writeTestFile(t, filepath.Join(repoA, "lib", "spark-core_2.12-3.5.1.jar"), string(buildTestJAR(t, 61, "org/apache/spark/sql/SparkSession")))

	writeTestFile(t, filepath.Join(repoB, "pom.xml"), `<project><properties><maven.compiler.release>21</maven.compiler.release></properties></project>`)
	writeTestFile(t, filepath.Join(repoB, "pyproject.toml"), "[project]\nrequires-python = \">=3.12\"\n")
	writeTestFile(t, filepath.Join(repoB, "Dockerfile"), "FROM eclipse-temurin:21-jre\n")
	writeTestFile(t, filepath.Join(repoB, "infra.yaml"), "golden_ami: ami-0ddd9999eeee8888f\n")
	writeTestFile(t, filepath.Join(repoB, "lib", "spark-core_2.12-3.4.0.jar"), string(buildTestJAR(t, 65, "org/apache/spark/sql/SparkSession")))
	writeTestFile(t, filepath.Join(repoB, "wheels", "native-1.0-cp312-cp312-manylinux_2_28_x86_64.whl"),
		string(buildTestZip(t, map[string][]byte{"native-1.0.dist-info/WHEEL": []byte("Wheel-Version: 1.0\nTag: cp312-cp312-manylinux_2_28_x86_64\n")})))

	fm := BuildFleetMatrix(ws, nil, nil)
	if len(fm.Repos) != 2 {
		t.Fatalf("FleetMatrix.Repos = %d, want 2 (%+v)", len(fm.Repos), fm.Repos)
	}
	driftDims := map[string]bool{}
	for _, d := range fm.Drifts {
		driftDims[d.Dimension] = true
	}
	for _, want := range []string{"Java", "Python", "jvm_bytecode", "spark", "ami", "base_image"} {
		if !driftDims[want] {
			t.Errorf("missing expected fleet drift dimension %q in %+v", want, fm.Drifts)
		}
	}
}

func TestIngestArchive_RejectsPathTraversalAndCaps(t *testing.T) {
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	_ = tw.WriteHeader(&tar.Header{Name: "../escape.yaml", Mode: 0o600, Size: 4})
	_, _ = tw.Write([]byte("a: 1"))
	_ = tw.Close()

	badTar := filepath.Join(t.TempDir(), "bad.tar")
	writeTestFile(t, badTar, tarBuf.String())
	if _, err := IngestConfigs(badTar); err == nil || !strings.Contains(err.Error(), "invalid archive path") {
		t.Fatalf("expected invalid archive path error, got %v", err)
	}
}

func TestCompliance_ZeroBannedImportsOrWrites(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	bannedImports := []string{"net", "net/http", "crypto/tls", "os/exec", "compress/gzip", "archive/tar", "archive/zip", "debug/elf"}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		raw, err := os.ReadFile(e.Name())
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, e.Name(), raw, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if slices.Contains(bannedImports, path) {
				t.Errorf("%s imports banned package %q", e.Name(), path)
			}
		}
		src := string(raw)
		for _, ws := range []string{"os.OpenFile(", "os.WriteFile(", "os.Create(", "os.CreateTemp(", "ReplaceFile(", "CreateFile("} {
			if strings.Contains(src, ws) {
				t.Errorf("%s contains write site %q (violates TRU-23 zero-write invariant)", e.Name(), ws)
			}
		}
	}
}

func writeTestFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func buildTestJAR(t *testing.T, major uint16, className string) []byte {
	t.Helper()
	var cls bytes.Buffer
	_ = binary.Write(&cls, binary.BigEndian, uint32(0xCAFEBABE))
	_ = binary.Write(&cls, binary.BigEndian, uint16(0))
	_ = binary.Write(&cls, binary.BigEndian, major)
	_ = binary.Write(&cls, binary.BigEndian, uint16(1))
	return buildTestZip(t, map[string][]byte{className + ".class": cls.Bytes()})
}

func buildTestZip(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
