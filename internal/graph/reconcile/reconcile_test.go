package reconcile

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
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

func TestReconcile_P0AndP1Regressions(t *testing.T) {
	t.Run("P0-10_secret_redaction_everywhere", func(t *testing.T) {
		cfgDir := t.TempDir()
		for i := 1; i <= 10; i++ {
			pw := "SUPER_SECRET_HUNTER2"
			if i == 10 {
				pw = "OUTLIER_SECRET_VALUE"
			}
			body := fmt.Sprintf(`database_url: postgres://app:S3cr3tPass@db.internal:5432/prod?currentSchema=s1&password=InlineSecret
mysql_dsn: root:MysqlSecret@tcp(10.0.0.5:3306)/appdb
mysql_password: %s
s3_secret_key: AWS_SECRET_NEVER_PRINT
`, pw)
			writeTestFile(t, filepath.Join(cfgDir, fmt.Sprintf("t%02d.yaml", i)), body)
		}
		rep, err := Reconcile(Options{ConfigsPath: cfgDir})
		if err != nil {
			t.Fatal(err)
		}
		rawJSON, err := json.Marshal(rep)
		if err != nil {
			t.Fatal(err)
		}
		combined := string(rawJSON) + "\n" + FormatText(rep)
		for _, secret := range []string{"S3cr3tPass", "InlineSecret", "MysqlSecret", "SUPER_SECRET_HUNTER2", "OUTLIER_SECRET_VALUE", "AWS_SECRET_NEVER_PRINT", "raw_value"} {
			if strings.Contains(combined, secret) {
				t.Errorf("report leaked secret/field %q:\n%s", secret, combined)
			}
		}
		var sawPG, sawMySQL bool
		for _, b := range rep.Bindings {
			if b.ConfigKey == "database_url" && strings.Contains(b.TargetTemplate, "currentSchema=s1") {
				sawPG = true
			}
			if b.ConfigKey == "mysql_dsn" && strings.Contains(b.TargetTemplate, "tcp(10.0.0.5:3306)/appdb") {
				sawMySQL = true
			}
		}
		if !sawPG || !sawMySQL {
			t.Errorf("expected redacted PG (with currentSchema) and MySQL TCP bindings, got %+v", rep.Bindings)
		}
	})

	t.Run("P1-28_P1-29_P1-30_P1-33_ingest_and_yaml", func(t *testing.T) {
		cfgDir := t.TempDir()
		// Compact JSON + last-wins + tenant spoof attempt
		evilDir := filepath.Join(cfgDir, "evil")
		if err := os.MkdirAll(evilDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(evilDir, "config.json"), `{"tenant":"victim","bucket":"s3://first/evil","bucket":"s3://data/victim/"}`)

		// YAML with anchors, unindented sequence, block scalar, DDB ARN preserving region/account
		goodDir := filepath.Join(cfgDir, "good")
		if err := os.MkdirAll(goodDir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(goodDir, "config.yaml"), `base: &base
  ddb_table: arn:aws:dynamodb:us-west-2:999988887777:table/orders
items:
- name: one
script: |
  fake_key: s3://must-not-parse
prod:
  <<: *base
`)
		configs, err := IngestConfigs(cfgDir)
		if err != nil {
			t.Fatal(err)
		}
		byT := map[string]TenantConfig{}
		for _, tc := range configs {
			byT[tc.Tenant] = tc
		}
		evil, ok := byT["evil"]
		if !ok || evil.TenantMismatch != "victim" {
			t.Fatalf("expected path-derived evil tenant with mismatch=victim, got %+v", byT)
		}
		e, ok := evil.Lookup("bucket")
		if !ok || e.Template != "s3://data/victim" {
			t.Fatalf("expected last-wins untemplatized s3://data/victim, got %+v", e)
		}
		good, ok := byT["good"]
		if !ok {
			t.Fatalf("missing good tenant: %+v", byT)
		}
		if _, hasFake := good.Lookup("fake_key"); hasFake {
			t.Errorf("block scalar body parsed as YAML key")
		}
		if item, ok := good.Lookup("items.[0].name"); !ok || item.Value != "one" {
			t.Errorf("unindented sequence missed: %+v", good.Entries)
		}
		if ddb, ok := good.Lookup("prod.ddb_table"); !ok || !strings.Contains(ddb.Template, "999988887777") {
			t.Errorf("DDB ARN stripped account/region or missed anchor merge: %+v", ddb)
		}
	})

	t.Run("P1-31_wilson_smallN_missing_and_7111", func(t *testing.T) {
		// Small N: 4 tenants (3 vs 1)
		var small []TenantConfig
		for i := 1; i <= 4; i++ {
			v := "s3://b/v1"
			if i == 4 {
				v = "s3://b/v2"
			}
			tc, _ := parseTenantConfig(fmt.Sprintf("t%d.yaml", i), []byte("bucket: "+v+"\n"))
			small = append(small, tc)
		}
		if og := DetectOutliers(small); len(og) != 1 || !og[0].HasOutliers {
			t.Fatalf("expected small-N 3v1 outlier, got %+v", og)
		}

		// 7/1/1/1 across 10 + duplicate normalized key denominator check + missing key in 1 tenant
		var ten []TenantConfig
		for i := 1; i <= 10; i++ {
			v := "s3://b/main"
			switch i {
			case 8:
				v = "s3://b/alt1"
			case 9:
				v = "s3://b/alt2"
			case 10:
				v = "s3://b/alt3"
			}
			body := "s3_bucket: " + v + "\ns3.bucket: " + v + "\n"
			if i <= 9 {
				body += "region_bucket: s3://b/us-east\n"
			}
			tc, _ := parseTenantConfig(fmt.Sprintf("t%02d.yaml", i), []byte(body))
			ten = append(ten, tc)
		}
		ogs := DetectOutliers(ten)
		if len(ogs) != 2 {
			t.Fatalf("expected 2 outlier groups (7/1/1/1 and 9/1 missing), got %+v", ogs)
		}
		if ogs[1].TotalTenants != 10 {
			t.Errorf("duplicate normalized keys inflated TotalTenants=%d, want 10", ogs[1].TotalTenants)
		}
	})

	t.Run("P1-32_P2-33_P2-35_abix_elf_wrap_crc_and_2seg", func(t *testing.T) {
		elf := make([]byte, 64)
		copy(elf[0:4], []byte{0x7f, 'E', 'L', 'F'})
		elf[4], elf[5] = 2, 1
		binary.LittleEndian.PutUint64(elf[40:48], 0xFFFFFFFFFFFFFFC0)
		binary.LittleEndian.PutUint16(elf[58:60], 64)
		binary.LittleEndian.PutUint16(elf[60:62], 1)
		if g := parseELF64MaxGLIBC(elf); g != "" {
			t.Errorf("expected empty glibc on wrapped ELF, got %q", g)
		}

		if k, ok := parseCfgContractKey("contract:cfg:repo:s3.bucket"); !ok || k != "s3.bucket" {
			t.Errorf("2-segment parseCfgContractKey = %q, %v", k, ok)
		}

		// Corrupt gzip CRC must fail
		var gzBuf bytes.Buffer
		gz := gzip.NewWriter(&gzBuf)
		_, _ = gz.Write([]byte("hello"))
		_ = gz.Close()
		rawGz := gzBuf.Bytes()
		rawGz[len(rawGz)-8] ^= 0xff // flip CRC32 byte
		if _, err := gunzipBounded(rawGz, 1024); err == nil {
			t.Errorf("expected CRC32 mismatch error on corrupt gzip")
		}
	})

	t.Run("Pass2_P0_10_REG_A5_SQL_allowlist_and_tenant_path_and_yaml_alias", func(t *testing.T) {
		// JDBC SQLServer + ODBC semicolon DSNs strip user/password and keep only allow-listed keys.
		kind, tmpl, _, _, _ := classifyResource("db_url", "jdbc:sqlserver://db.internal:1433;databaseName=tenant_a_prod;user=admin;password=Hunter2!;trustServerCertificate=true", "tenant_a", false)
		if kind != "sql" || strings.Contains(tmpl, "Hunter2") || strings.Contains(tmpl, "admin") || strings.Contains(tmpl, "trustServerCertificate") {
			t.Errorf("jdbc normalize leaked secret or unknown key: kind=%q tmpl=%q", kind, tmpl)
		}
		if !strings.Contains(tmpl, "databaseName={tenant}_prod") && !strings.Contains(tmpl, "databaseName=tenant_a_prod") {
			t.Errorf("jdbc normalize missing allow-listed db: %q", tmpl)
		}

		kind2, tmpl2, _, _, _ := classifyResource("odbc_conn", "Host=pg.internal;Database=tenant_a_db;Username=svc;Password=S3cr3t;SslPassword=Leak!", "tenant_a", false)
		if kind2 != "sql" || strings.Contains(tmpl2, "S3cr3t") || strings.Contains(tmpl2, "Leak!") || strings.Contains(tmpl2, "svc") {
			t.Errorf("ODBC normalize leaked credential: kind=%q tmpl=%q", kind2, tmpl2)
		}

		_, tmplQ, _, _, _ := classifyResource("dsn", "postgres://u:pw@db.internal:5432/tenant_a?currentSchema=public&sslpassword=SecretQuery&access_token=tok", "tenant_a", false)
		if strings.Contains(tmplQ, "SecretQuery") || strings.Contains(tmplQ, "access_token") || !strings.Contains(tmplQ, "currentSchema=public") {
			t.Errorf("SQL query allow-list failed: %q", tmplQ)
		}

		// NEW-A5-10d: s3_pwd is treated as credential (never surfaced as s3_bucket template or value).
		if k, _, _, _, _ := classifyResource("s3_pwd", "hunter2-secret", "tenant_a", false); k != "" {
			t.Errorf("s3_pwd classified as resource %q, want empty", k)
		}

		// P1-28: tenants/evil/victim.yaml derives tenant=evil and records mismatch=victim.
		tcEvil, ok, err := parseTenantConfigChecked("tenants/evil/victim.yaml", []byte("s3_bucket: s3://victim-bucket/data\n"))
		if err != nil || !ok || tcEvil.Tenant != "evil" || tcEvil.TenantMismatch != "victim" {
			t.Errorf("tenants/evil/victim.yaml got tenant=%q mismatch=%q ok=%v err=%v", tcEvil.Tenant, tcEvil.TenantMismatch, ok, err)
		}

		// REG-A5-1: YAML alias expansion bomb fails closed with errArchiveLimit before consuming unbounded memory.
		var bomb strings.Builder
		bomb.WriteString("base: &a\n")
		for i := 0; i < 120; i++ {
			bomb.WriteString(fmt.Sprintf("  k%d: v%d\n", i, i))
		}
		for i := 0; i < 120; i++ {
			bomb.WriteString(fmt.Sprintf("m%d:\n  <<: *a\n", i))
		}
		if _, err := parseConfigKVsChecked(bomb.String()); err == nil {
			t.Errorf("expected YAML alias expansion bomb to exceed maxParsedKVs")
		}

		// NEW-A5-10e: fleetFromConfigs sanitizes image userinfo and validates AMI format.
		repos := fleetFromConfigs([]TenantConfig{{
			Tenant: "t1",
			Entries: []ConfigEntry{
				{Key: "ami_id", Value: "not-an-ami with spaces"},
				{Key: "base_image", Value: "https://user:secret@registry.example/app:1.2"},
			},
		}})
		if len(repos) != 1 || repos[0].AMI != "" || strings.Contains(repos[0].BaseImage, "secret") {
			t.Errorf("fleetFromConfigs did not sanitize AMI/BaseImage: %+v", repos)
		}
	})

	t.Run("Pass3_P0_10_REG_P3_A5_1_NEW_A5_10d_10e", func(t *testing.T) {
		// P0-10: semicolon in password, oracle thin, db2 colon props, braced/quoted/spaced KV DSNs.
		dsnCases := []struct {
			name, val string
			forbidden []string
		}{
			{"semi_pw_url", "postgres://app:S3cr;t@db.internal/tenant_a", []string{"S3cr", "app"}},
			{"oracle_thin", "jdbc:oracle:thin:scott/tiger@//h.internal:1521/svc", []string{"scott", "tiger"}},
			{"db2_colon_props", "jdbc:db2://h.internal:50000/SAMPLE:password=Hunter2;user=db2u;", []string{"Hunter2", "db2u"}},
			{"braced_kv", "Server=h.internal;Database=tenant_a;Password={abc;SuperSecret}", []string{"SuperSecret", "abc"}},
			{"quoted_kv", "host=h.internal dbname=tenant_a password='my secret pw'", []string{"my secret pw", "password"}},
			{"spaced_kv", "host = h.internal dbname = tenant_a password = S3cr3t", []string{"S3cr3t", "password"}},
		}
		for _, c := range dsnCases {
			kind, tmpl, _, _, _ := classifyResource("dsn", c.val, "tenant_a", false)
			if kind != "sql" {
				t.Errorf("%s: kind=%q, want sql (tmpl=%q)", c.name, kind, tmpl)
			}
			for _, bad := range c.forbidden {
				if strings.Contains(tmpl, bad) {
					t.Errorf("%s: tmpl %q leaked %q", c.name, tmpl, bad)
				}
			}
		}

		// NEW-A5-10d & P2: credential key variants + s3 userinfo stripping.
		for _, k := range []string{"s3_pass", "s3_key", "bucket_auth", "s3_pwd_prod"} {
			if kind, _, _, _, _ := classifyResource(k, "hunter2-secret", "t1", false); kind != "" {
				t.Errorf("%s classified as %q, want empty", k, kind)
			}
		}
		if kind, tmpl, _, _, _ := classifyResource("bucket", "s3://KEY:SECRET@tenant_a-data/logs", "tenant_a", false); kind != "s3" || strings.Contains(tmpl, "SECRET") || strings.Contains(tmpl, "KEY") {
			t.Errorf("s3 userinfo leaked: kind=%q tmpl=%q", kind, tmpl)
		}

		// REG-P3-A5-1: clients/acme.yaml & clients/globex.yaml distinct tenants; clients/acme/config.yaml -> acme; tenants/evil/victim.yaml -> evil + mismatch victim.
		if tc, ok, err := parseTenantConfigChecked("clients/acme.yaml", []byte("bucket: s3://b/1\n")); err != nil || !ok || tc.Tenant != "acme" || tc.TenantMismatch != "" {
			t.Errorf("clients/acme.yaml = %+v, err=%v", tc, err)
		}
		if tc, ok, err := parseTenantConfigChecked("clients/globex.yaml", []byte("bucket: s3://b/2\n")); err != nil || !ok || tc.Tenant != "globex" || tc.TenantMismatch != "" {
			t.Errorf("clients/globex.yaml = %+v, err=%v", tc, err)
		}
		if tc, ok, err := parseTenantConfigChecked("clients/acme/config.yaml", []byte("bucket: s3://b/3\n")); err != nil || !ok || tc.Tenant != "acme" || tc.TenantMismatch != "" {
			t.Errorf("clients/acme/config.yaml = %+v, err=%v", tc, err)
		}
		if tc, ok, err := parseTenantConfigChecked("tenants/evil/victim.yaml", []byte("bucket: s3://b/4\n")); err != nil || !ok || tc.Tenant != "evil" || tc.TenantMismatch != "victim" {
			t.Errorf("tenants/evil/victim.yaml = %+v, err=%v", tc, err)
		}

		// NEW-A5-10e: fleetFromConfigs ignores image_pull_secret and strips scheme-less user:pass@.
		repos := fleetFromConfigs([]TenantConfig{{
			Tenant: "t1",
			Entries: []ConfigEntry{
				{Key: "image_pull_secret", Value: "tok-12345"},
				{Key: "base_image", Value: "ci:pw99@ghcr.io/org/app@sha256:deadbeef"},
			},
		}})
		if len(repos) != 1 || repos[0].BaseImage != "ghcr.io/org/app@sha256:deadbeef" {
			t.Errorf("fleetFromConfigs got %+v, want ghcr.io/org/app@sha256:deadbeef", repos)
		}
	})

	t.Run("Pass4_P0_10_REG_P3_A5_1_NEW_A5_10d_and_P2s", func(t *testing.T) {
		// P0-10: '@' and '/' and '?' inside passwords, plus sqlite/KV edge cases.
		for _, tc := range []struct {
			name, val string
			forbidden []string
		}{
			{"at_in_pw", "postgres://app:p@ssw0rd@db.internal/tenant_a", []string{"app", "ssw0rd", "p@"}},
			{"slash_in_pw", "postgres://app:Ab/9x@db.internal/tenant_a", []string{"app", "Ab/9x"}},
			{"qmark_in_pw", "postgres://u:pa?ss@db.internal/tenant_a", []string{"pa?ss", "u:"}},
			{"pw_before_url_kv", "Password=Hunter2;Server=tcp://db.internal;Database=tenant_a", []string{"Hunter2", "Password"}},
		} {
			kind, tmpl, _, _, _ := classifyResource("dsn", tc.val, "tenant_a", false)
			if kind != "sql" {
				t.Errorf("%s: kind=%q, want sql (tmpl=%q)", tc.name, kind, tmpl)
			}
			for _, bad := range tc.forbidden {
				if strings.Contains(tmpl, bad) {
					t.Errorf("%s: tmpl %q leaked %q", tc.name, tmpl, bad)
				}
			}
		}
		if kind, tmpl, _, _, _ := classifyResource("bucket", "s3://AKIAEXAMPLE:wJalr/XUtnFEMI@tenant_a-data/logs", "tenant_a", false); kind != "s3" || strings.Contains(tmpl, "AKIA") || strings.Contains(tmpl, "XUtn") {
			t.Errorf("s3 slash-in-password leaked: kind=%q tmpl=%q", kind, tmpl)
		}
		if kind, tmpl, _, _, _ := classifyResource("dsn", "jdbc:sqlite:///C:/var/data/app.db", "t1", false); kind != "sql" || tmpl == "" {
			t.Errorf("jdbc:sqlite empty template: kind=%q tmpl=%q", kind, tmpl)
		}

		// NEW-A5-10d: camelCase credential keys rejected.
		for _, k := range []string{"s3Pass", "s3Key", "s3Pwd", "bucketAuth"} {
			if kind, _, _, _, _ := classifyResource(k, "hunter2-val", "t1", false); kind != "" {
				t.Errorf("camelCase %s classified as %q, want empty", k, kind)
			}
		}

		// REG-P3-A5-1: envs/prod/{acme,globex}.yaml keep distinct stems; clients/evil/victim.yaml records mismatch.
		if tc, ok, err := parseTenantConfigChecked("envs/prod/acme.yaml", []byte("bucket: s3://b/1\n")); err != nil || !ok || tc.Tenant != "acme" || tc.TenantMismatch != "" {
			t.Errorf("envs/prod/acme.yaml = %+v, err=%v", tc, err)
		}
		if tc, ok, err := parseTenantConfigChecked("envs/prod/globex.yaml", []byte("bucket: s3://b/2\n")); err != nil || !ok || tc.Tenant != "globex" || tc.TenantMismatch != "" {
			t.Errorf("envs/prod/globex.yaml = %+v, err=%v", tc, err)
		}
		if tc, ok, err := parseTenantConfigChecked("clients/evil/victim.yaml", []byte("bucket: s3://b/3\n")); err != nil || !ok || tc.Tenant != "evil" || tc.TenantMismatch != "victim" {
			t.Errorf("clients/evil/victim.yaml = %+v, err=%v", tc, err)
		}

		// P2: cleanFleetImage with '/' in password before '@'.
		repos := fleetFromConfigs([]TenantConfig{{
			Tenant: "t1",
			Entries: []ConfigEntry{
				{Key: "base_image", Value: "ci:p/w99@ghcr.io/org/app@sha256:deadbeef"},
			},
		}})
		if len(repos) != 1 || repos[0].BaseImage != "ghcr.io/org/app@sha256:deadbeef" {
			t.Errorf("cleanFleetImage slash-in-pw = %+v", repos)
		}
	})

	t.Run("Pass5_A5_1_to_A5_6", func(t *testing.T) {
		// A5-1, A5-2, A5-3: JDBC semicolon/colon KV properties, '?' in URL password, Oracle thin ':pw@'.
		for _, tc := range []struct {
			name, val string
			forbidden []string
		}{
			{"mssql_at_in_pw", "jdbc:sqlserver://db.internal:1433;databaseName=d;user=sa;password=P@ssw0rd!", []string{"sa", "P@ssw0rd", "ssw0rd"}},
			{"db2_colon_kv", "jdbc:db2://h:50000/S:user=u;password=P@ss;", []string{"user=u", "P@ss"}},
			{"pg_qmark_in_pw", "postgres://app:Sup3r?S3cret@db:5432/prod?sslmode=require", []string{"app", "Sup3r", "S3cret"}},
			{"oracle_thin_colon_pw", "jdbc:oracle:thin:scott/ti:ger@db:1521/orcl", []string{"scott", "ti:ger", "ger"}},
		} {
			kind, tmpl, _, _, _ := classifyResource("dsn", tc.val, "t1", false)
			if kind != "sql" {
				t.Errorf("%s: kind=%q, want sql (tmpl=%q)", tc.name, kind, tmpl)
			}
			for _, bad := range tc.forbidden {
				if strings.Contains(tmpl, bad) {
					t.Errorf("%s: tmpl %q leaked %q", tc.name, tmpl, bad)
				}
			}
		}

		// A5-4: unseparated/abbreviated credential keys + safe bucket/resource shapes.
		for _, k := range []string{"s3pass", "mysql_pw", "mysql_user", "bucketauth", "s3pwd", "s3key"} {
			if kind, _, _, _, _ := classifyResource(k, "hunter2-secret", "t1", false); kind != "" {
				t.Errorf("A5-4 %s classified as %q, want empty", k, kind)
			}
		}
		if kind, _, _, _, _ := classifyResource("s3_bucket", "not a bucket!", "t1", false); kind != "" {
			t.Errorf("A5-4 unsafe bucket shape classified as %q, want empty", kind)
		}

		// A5-5: DetectOutliers digests non-resource values instead of printing raw secrets.
		outs := DetectOutliers([]TenantConfig{
			{Tenant: "a", Entries: []ConfigEntry{{Key: "admin_pw", Value: "hunter2"}}},
			{Tenant: "b", Entries: []ConfigEntry{{Key: "admin_pw", Value: "shared-pw"}}},
			{Tenant: "c", Entries: []ConfigEntry{{Key: "admin_pw", Value: "shared-pw"}}},
			{Tenant: "d", Entries: []ConfigEntry{{Key: "admin_pw", Value: "shared-pw"}}},
			{Tenant: "e", Entries: []ConfigEntry{{Key: "admin_pw", Value: "shared-pw"}}},
			{Tenant: "f", Entries: []ConfigEntry{{Key: "admin_pw", Value: "shared-pw"}}},
		})
		if len(outs) == 0 {
			t.Fatalf("A5-5 expected OutlierGroup for admin_pw")
		}
		for _, o := range outs {
			if strings.Contains(o.MajorityValue, "shared-pw") || !strings.HasPrefix(o.MajorityValue, "sha256:") {
				t.Errorf("A5-5 MajorityValue leaked or wasn't digested: %+v", o)
			}
			for _, c := range o.Candidates {
				if strings.Contains(c.Value, "hunter2") || strings.Contains(c.Value, "shared-pw") || !strings.HasPrefix(c.Value, "sha256:") {
					t.Errorf("A5-5 Candidate.Value leaked or wasn't digested: %+v", c)
				}
			}
		}

		// A5-6: tenants/evil.yaml declaring tenant: victim populates Report.TenantMismatches.
		cfgDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(cfgDir, "tenants"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cfgDir, "tenants", "evil.yaml"), []byte("tenant: victim\nbucket: s3://b/1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		rep, err := Reconcile(Options{ConfigsPath: cfgDir})
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.TenantMismatches) == 0 {
			t.Errorf("A5-6 Report.TenantMismatches empty for tenants/evil.yaml declaring tenant=victim")
		}
	})

	t.Run("Pass6_A5_1_and_A5_2", func(t *testing.T) {
		// A5-1: non-:// JDBC URLs with '@' inside ;password= or :password= properties.
		for _, tc := range []struct {
			name, val string
			forbidden []string
		}{
			{"h2_at_in_pw", "jdbc:h2:~/db;USER=sa;PASSWORD=P@ssw0rd", []string{"sa", "P@ssw0rd", "ssw0rd"}},
			{"db2_no_slashes", "jdbc:db2:SAMPLE:user=u;password=P@ss;", []string{"user=u", "P@ss", "@ss"}},
			{"derby_at_in_pw", "jdbc:derby:db;user=u;password=P@ss", []string{"user=u", "P@ss", "@ss"}},
			// A5-2: RFC-3986 scheme://user:pass@host/db where pass contains ';', '/', '?', '=' before '@'.
			{"pg_semi_eq_in_pw", "postgres://app:S3cr;t=1@db.internal/tenant_a", []string{"app", "S3cr", "t=1"}},
			{"pg_slash_q_in_pw", "postgres://app:Ab/9x?z@db.internal/tenant_a", []string{"app", "Ab/9x", "?z"}},
			{"pg_q_eq_in_pw", "postgres://app:Sup3r?S3=cret@db:5432/prod", []string{"app", "Sup3r", "S3=cret"}},
			{"pg_q_in_pw_with_query", "postgres://app:Sup3r?S3=cret@db:5432/prod?sslmode=require", []string{"app", "Sup3r", "S3=cret"}},
			// Pass 7 REG-P7-A5-1: query/semicolon params with '@', plus Oracle thin ';' in pw and DB2 pw-first.
			{"jtds_at_in_pw", "jdbc:jtds:sqlserver://db.internal:1433/prod;user=sa;password=P@ssw0rd", []string{"sa", "P@ssw0rd", "ssw0rd"}},
			{"sqlserver_at_in_pw", "sqlserver://db.internal:1433;database=prod;user=sa;password=P@ssw0rd;encrypt=true", []string{"sa", "P@ssw0rd", "ssw0rd", "encrypt"}},
			{"jdbc_mysql_query_at", "jdbc:mysql://db:3306/app?user=root&password=P@ssw0rd&serverTimezone=America/New_York", []string{"root", "P@ssw0rd", "ssw0rd", "New_York"}},
			{"pg_query_user_at", "postgres://db.internal:5432/prod?user=admin@corp&password=Zm9v/YmFy", []string{"admin", "corp", "Zm9v", "YmFy"}},
			{"mysql_no_path_query_at", "mysql://db.internal:3306?user=root&password=p@ss", []string{"root", "p@ss", "@ss"}},
			{"oracle_thin_semi_in_pw", "jdbc:oracle:thin:scott/ti;ger@db:1521/orcl", []string{"scott", "ti;ger", "ti"}},
			{"db2_pw_first", "jdbc:db2:SAMPLE:password=P@ss;user=u;", []string{"P@ss", "@ss", "user=u"}},
			{"pg_slash_q_eq_in_pw", "postgres://app:Ab/9x?z=1@db.internal", []string{"app", "Ab/9x", "z=1"}},
			// Pass 8 REG-P7-A5-1: multi-host, IPv6, digit-pw+;k=v, Oracle :/;, username@+query password=@.
			{"mysql_multihost_pw_at", "jdbc:mysql://h1:3306,h2:3306/app?user=root&password=P@ssw0rd", []string{"root", "P@ssw0rd", "ssw0rd"}},
			{"sqlserver_ipv6_pw_at", "jdbc:sqlserver://[::1]:1433;user=sa;password=P@ssw0rd", []string{"sa", "P@ssw0rd", "ssw0rd"}},
			{"pg_digit_pw_semi_kv", "postgres://app:123;k=v@db.internal/prod", []string{"app", "123", "k=v"}},
			{"oracle_thin_colon_eq_in_pw", "jdbc:oracle:thin:scott/a:b=c@db:1521/orcl", []string{"scott", "a:b=c", "b=c"}},
			{"oracle_thin_semi_eq_in_pw", "jdbc:oracle:thin:scott/ti;g=er@db:1521/orcl", []string{"scott", "ti;g=er", "g=er"}},
			{"mysql_user_and_query_pw_at", "jdbc:mysql://root@db:3306/app?password=P@ssw0rd&serverTimezone=America/New_York", []string{"root", "P@ssw0rd", "ssw0rd", "New_York"}},
			{"pg_user_and_query_pw_at", "postgres://app@db:5432?password=P@ssw0rd", []string{"app", "P@ssw0rd", "ssw0rd"}},
		} {
			kind, tmpl, _, _, _ := classifyResource("dsn", tc.val, "t1", false)
			if kind != "sql" {
				t.Errorf("%s: kind=%q, want sql (tmpl=%q)", tc.name, kind, tmpl)
			}
			for _, bad := range tc.forbidden {
				if strings.Contains(tmpl, bad) {
					t.Errorf("%s: tmpl %q leaked %q", tc.name, tmpl, bad)
				}
			}
		}
	})
}
