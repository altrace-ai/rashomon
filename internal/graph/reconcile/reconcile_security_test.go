package reconcile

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
)

func TestMultiDocYAML_NoCrossTenantMisattribution(t *testing.T) {
	dir := t.TempDir()
	body := `tenant: tenant-a
bucket: s3://lake/tenant-a
---
tenant: tenant-b
bucket: s3://lake/tenant-b
`
	writeTestFile(t, filepath.Join(dir, "multi.yaml"), body)
	configs, err := IngestConfigs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(configs) != 2 {
		t.Fatalf("got %d configs, want 2: %+v", len(configs), configs)
	}
	byTenant := map[string]TenantConfig{}
	for _, tc := range configs {
		byTenant[tc.Tenant] = tc
	}
	for _, name := range []string{"tenant-a", "tenant-b"} {
		tc, ok := byTenant[name]
		if !ok {
			t.Fatalf("missing tenant %s", name)
		}
		e, ok := tc.Lookup("bucket")
		if !ok || e.Value != "s3://lake/"+name || e.Template != "s3://lake/{tenant}" {
			t.Errorf("%s bucket = (%+v, %v), want value s3://lake/%s template s3://lake/{tenant}", name, e, ok, name)
		}
	}

	// Explicit precedence: tenant wins over client_id regardless of order.
	single := "client_id: secondary\ntenant: primary\nbucket: s3://lake/primary\n"
	tc, ok := parseTenantConfig("one.yaml", []byte(single))
	if !ok || tc.Tenant != "primary" {
		t.Fatalf("precedence tenant = (%q, %v), want primary", tc.Tenant, ok)
	}
}

func TestInferredTenantCollisionAndOutlierDenominator(t *testing.T) {
	dir := t.TempDir()
	for i := 1; i <= 48; i++ {
		sub := filepath.Join(dir, fmt.Sprintf("acct-%02d", i))
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		bkt := fmt.Sprintf("s3://lake-v2/acct-%02d", i)
		if i > 46 {
			bkt = fmt.Sprintf("s3://lake-v1/acct-%02d", i)
		}
		writeTestFile(t, filepath.Join(sub, "prod.yaml"), "bucket: "+bkt+"\n")
	}
	configs, err := IngestConfigs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(configs) != 48 {
		t.Fatalf("got %d configs, want 48", len(configs))
	}
	outliers := DetectOutliers(configs)
	if len(outliers) != 1 || outliers[0].TotalTenants != 48 || outliers[0].MajorityCount != 46 || !outliers[0].HasOutliers {
		t.Fatalf("inferred collision outliers = %+v, want 46 vs 2 out of 48", outliers)
	}

	// Duplicate keys normalized across a_b and a.b must not inflate TotalTenants.
	dupConfigs := []TenantConfig{
		mustParseTC(t, "t1.yaml", "tenant: t1\nfoo_bar: v1\nfoo.bar: v1\n"),
		mustParseTC(t, "t2.yaml", "tenant: t2\nfoo_bar: v1\n"),
		mustParseTC(t, "t3.yaml", "tenant: t3\nfoo_bar: v1\n"),
		mustParseTC(t, "t4.yaml", "tenant: t4\nfoo_bar: v1\n"),
		mustParseTC(t, "t5.yaml", "tenant: t5\nfoo_bar: v1\n"),
		mustParseTC(t, "t6.yaml", "tenant: t6\nfoo_bar: v1\n"),
		mustParseTC(t, "t7.yaml", "tenant: t7\nfoo_bar: v1\n"),
		mustParseTC(t, "t8.yaml", "tenant: t8\nfoo_bar: v1\n"),
		mustParseTC(t, "t9.yaml", "tenant: t9\nfoo_bar: v1\n"),
		mustParseTC(t, "t10.yaml", "tenant: t10\nfoo_bar: v2\n"),
	}
	og := DetectOutliers(dupConfigs)
	if len(og) != 1 || og[0].TotalTenants != 10 {
		t.Fatalf("denominator = %+v, want TotalTenants=10", og)
	}
}

func TestSecretsRedactedFromReportsAndOutliers(t *testing.T) {
	dir := t.TempDir()
	for i := 1; i <= 12; i++ {
		apiKey := "sk-live-sharedsecretvalue123456"
		if i == 12 {
			apiKey = "sk-live-othersecretvalue999999"
		}
		body := fmt.Sprintf(`tenant: t%02d
dsn: postgres://dbuser:s3cr3t?pw@db.internal:5432/app
mssql_dsn: jdbc:sqlserver://sql.internal;user=sa;password=TopSecretSqlPass
oracle_dsn: jdbc:oracle:thin:orauser/OraSecretPass@ora.internal:1521/orcl
libpq_dsn: host=pg.internal port=5432 dbname=app user=pguser password=LibpqSecretPass
s3_secret_access_key: MyAwsSecretAccessKeyValue12345
api_key: %s
`, i, apiKey)
		writeTestFile(t, filepath.Join(dir, fmt.Sprintf("t%02d.yaml", i)), body)
	}
	rep, err := Reconcile(Options{ConfigsPath: dir})
	if err != nil {
		t.Fatal(err)
	}
	rawJSON, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	text := FormatText(rep)
	combined := string(rawJSON) + "\n" + text
	for _, secret := range []string{
		"s3cr3t?pw", "dbuser", "TopSecretSqlPass", "OraSecretPass",
		"LibpqSecretPass", "MyAwsSecretAccessKeyValue12345",
		"sk-live-sharedsecretvalue123456", "sk-live-othersecretvalue999999",
	} {
		if strings.Contains(combined, secret) {
			t.Errorf("secret %q leaked into report output", secret)
		}
	}
	// Verify DSN host/db survived userinfo stripping.
	foundAppDSN := false
	for _, b := range rep.Bindings {
		if b.TargetKind == "s3" && strings.Contains(string(b.TargetContract), "Secret") {
			t.Errorf("secret key misclassified as S3 contract: %+v", b)
		}
		if b.ConfigKey == "dsn" && b.TargetTemplate == "postgres://db.internal:5432/app" && b.RawValue == "postgres://db.internal:5432/app" {
			foundAppDSN = true
		}
	}
	if !foundAppDSN {
		t.Errorf("expected sanitized postgres://db.internal:5432/app binding, got %+v", rep.Bindings)
	}
}

func TestS3PrefixNoCrossTenantMatchAndBareBucketProducer(t *testing.T) {
	st := graph.NewStore()
	rev := graph.RevCommit("r1")
	st.AssertEdge(graph.Edge{Src: "sym:a", Pred: graph.Exposes, Dst: "contract:s3:s3://lake/tenant-a/raw", Tier: graph.Declared, Conf: 1, Rev: rev})
	st.AssertEdge(graph.Edge{Src: "sym:shared", Pred: graph.Exposes, Dst: "contract:s3:s3://shared-bucket", Tier: graph.Declared, Conf: 1, Rev: rev})

	cfgs := []TenantConfig{
		mustParseTC(t, "b.yaml", "tenant: tenant-b\nbucket: s3://lake/tenant-b/export\nshared: s3://shared-bucket/tenant-b/out\n"),
	}
	bindings, _ := Resolve(st, rev, cfgs)
	byKey := map[string]Binding{}
	for _, b := range bindings {
		byKey[b.ConfigKey] = b
	}
	if byKey["bucket"].Status != StatusUnresolvedUpstream {
		t.Errorf("cross-prefix bucket resolved falsely: %+v", byKey["bucket"])
	}
	if byKey["shared"].Status != StatusResolvedInGraph {
		t.Errorf("bare-bucket producer did not resolve sub-path: %+v", byKey["shared"])
	}
}

func TestDynamoDBAccountRegionAndIndexStreamARNs(t *testing.T) {
	st := graph.NewStore()
	rev := graph.RevCommit("r1")
	st.AssertEdge(graph.Edge{
		Src: "sym:ddb", Pred: graph.Writes,
		Dst:  "contract:ddb:arn:aws:dynamodb:us-east-1:111111111111:table/orders",
		Tier: graph.Declared, Conf: 1, Rev: rev,
	})

	var cfgs []TenantConfig
	for i := 1; i <= 12; i++ {
		acct := "111111111111"
		suffix := ""
		if i == 11 {
			suffix = "/index/by_date"
		}
		if i == 12 {
			acct = "222222222222"
		}
		body := fmt.Sprintf("tenant: t%02d\nddb_orders: arn:aws:dynamodb:us-east-1:%s:table/orders%s\n", i, acct, suffix)
		cfgs = append(cfgs, mustParseTC(t, fmt.Sprintf("t%02d.yaml", i), body))
	}
	outliers := DetectOutliers(cfgs)
	if len(outliers) != 1 || !outliers[0].HasOutliers {
		t.Fatalf("cross-account DynamoDB outlier missed: %+v", outliers)
	}
	bindings, _ := Resolve(st, rev, cfgs)
	for _, b := range bindings {
		if b.Tenant == "t12" && b.Status == StatusResolvedInGraph {
			t.Errorf("wrong-account tenant t12 falsely resolved: %+v", b)
		}
		if b.Tenant == "t11" && b.Status != StatusResolvedInGraph {
			t.Errorf("index ARN tenant t11 failed to resolve base table: %+v", b)
		}
	}
}

func TestSameIndentYAMLSequencePreservesParentKey(t *testing.T) {
	body := `buckets:
- name: s3://a
tables:
- name: orders
`
	kvs, _, err := parseYAMLKVs(body)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, kv := range kvs {
		got[kv.key] = kv.val
	}
	if got["buckets.[0].name"] != "s3://a" || got["tables.[0].name"] != "orders" {
		t.Fatalf("same-indent sequence keys = %+v, want buckets.[0].name and tables.[0].name", got)
	}
}

func TestMinifiedJSONINIAndSkippedReporting(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "mini.json"), `{"tenant":"acme","bucket":"s3://acme-lake"}`)
	writeTestFile(t, filepath.Join(dir, "app.conf"), "[storage]\nbucket = s3://conf-bucket\n")
	writeTestFile(t, filepath.Join(dir, "broken.json"), `{not valid json`)

	rep, err := Reconcile(Options{ConfigsPath: dir})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Summary.Tenants != 2 {
		t.Fatalf("Tenants = %d, want 2 (mini.json + app.conf); skipped=%+v", rep.Summary.Tenants, rep.Skipped)
	}
	if len(rep.Skipped) != 1 || rep.Skipped[0].Source != "broken.json" {
		t.Fatalf("Skipped = %+v, want broken.json", rep.Skipped)
	}
	if !strings.Contains(FormatText(rep), "skipped/truncated configs (1)") {
		t.Errorf("FormatText omitted skipped configs:\n%s", FormatText(rep))
	}
}

func TestSingleFileAndTruncatedNonTarRejection(t *testing.T) {
	// Single YAML file under 512 bytes succeeds.
	single := filepath.Join(t.TempDir(), "tenant.yaml")
	writeTestFile(t, single, "tenant: solo\nbucket: s3://solo-bkt\n")
	cfgs, err := IngestConfigs(single)
	if err != nil || len(cfgs) != 1 || cfgs[0].Tenant != "solo" {
		t.Fatalf("single file ingest = (%+v, %v)", cfgs, err)
	}

	// Short non-tar non-config file must error.
	short := filepath.Join(t.TempDir(), "not-a-tar.bin")
	writeTestFile(t, short, "hello world")
	if _, err := IngestConfigs(short); err == nil {
		t.Error("short non-tar input succeeded; want errBadArchive")
	}

	// Truncated tar missing zero EOF block must error.
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	body := "tenant: a\nbucket: s3://x\n"
	_ = tw.WriteHeader(&tar.Header{Name: "a.yaml", Mode: 0o600, Size: int64(len(body))})
	_, _ = tw.Write([]byte(body))
	_ = tw.Flush() // no tw.Close() => no zero EOF blocks!
	truncTar := filepath.Join(t.TempDir(), "trunc.tar")
	if err := os.WriteFile(truncTar, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := IngestConfigs(truncTar); err == nil {
		t.Error("truncated tar without EOF zero block succeeded; want errBadArchive")
	}

	// Corrupt tar header checksum must error.
	var good bytes.Buffer
	tw2 := tar.NewWriter(&good)
	_ = tw2.WriteHeader(&tar.Header{Name: "a.yaml", Mode: 0o600, Size: int64(len(body))})
	_, _ = tw2.Write([]byte(body))
	_ = tw2.Close()
	badSum := append([]byte(nil), good.Bytes()...)
	badSum[148] = '9'
	badSumPath := filepath.Join(t.TempDir(), "badsum.tar")
	if err := os.WriteFile(badSumPath, badSum, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := IngestConfigs(badSumPath); err == nil {
		t.Error("corrupt tar checksum succeeded; want errBadArchive")
	}
}

func TestParserCapsDepthAndKeyLength(t *testing.T) {
	var deep strings.Builder
	for i := 0; i < 128; i++ {
		deep.WriteString(`{"a":`)
	}
	deep.WriteString(`"x"`)
	for i := 0; i < 128; i++ {
		deep.WriteByte('}')
	}
	if _, _, err := parseJSONKVs(deep.String()); err == nil {
		t.Error("deep JSON exceeded MaxParseDepth without error")
	}
	longKey := strings.Repeat("k", MaxKeyBytes+64) + ": val\n"
	if _, _, err := parseYAMLKVs(longKey); err == nil {
		t.Error("overlong YAML key exceeded MaxKeyBytes without error")
	}
}

func TestCodeOnlyIndexAndSQLTableSeparationAndUnreadableIndex(t *testing.T) {
	// P1-7: code-only graph without contract:s3:* producers reports config_only.
	st := graph.NewStore()
	rev := graph.RevCommit("r1")
	st.AssertNode(graph.Node{ID: "file:main.go", Kind: "file", Tier: graph.Algorithmic, Conf: 1, Rev: rev})
	// P1-9: tbl:orders must match db_table: orders, NOT postgres://any-host/orders.
	st.AssertEdge(graph.Edge{Src: "sym:mig", Pred: graph.Migrates, Dst: "tbl:orders", Tier: graph.Declared, Conf: 1, Rev: rev})

	cfgs := []TenantConfig{
		mustParseTC(t, "a.yaml", "tenant: a\nbucket: s3://bkt/a\ndsn: postgres://any-host/orders\ndb_table: orders\n"),
	}
	bindings, discoveries := Resolve(st, rev, cfgs)
	byKey := map[string]Binding{}
	for _, b := range bindings {
		byKey[b.ConfigKey] = b
	}
	if byKey["bucket"].Status != StatusConfigOnly {
		t.Errorf("code-only index s3 status = %s, want config_only", byKey["bucket"].Status)
	}
	if byKey["dsn"].Status == StatusResolvedInGraph {
		t.Errorf("DSN falsely matched tbl:orders: %+v", byKey["dsn"])
	}
	if byKey["db_table"].Status != StatusResolvedInGraph {
		t.Errorf("db_table did not resolve against tbl:orders: %+v", byKey["db_table"])
	}
	if len(discoveries) != 0 {
		t.Errorf("unexpected discoveries on code-only index: %+v", discoveries)
	}

	// P1-8: corrupt index must return error, NOT status="missing".
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".rashomon"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(repo, ".rashomon", "graph.jsonl"), "{corrupt jsonl\n")
	cfgDir := t.TempDir()
	writeTestFile(t, filepath.Join(cfgDir, "a.yaml"), "tenant: a\nbucket: s3://x\n")
	if _, err := Reconcile(Options{ConfigsPath: cfgDir, RepoRoot: repo}); err == nil {
		t.Error("Reconcile silently treated corrupt index as missing; want error")
	}

	// P1-8: relative "." from a subdirectory climbs to parent index.
	parentRepo := t.TempDir()
	subDir := filepath.Join(parentRepo, "pkg", "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := graph.SaveFile(parentRepo, st, graph.Header{Repo: "r", Rev: graph.HeaderRev{Commit: "r1"}}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(subDir)
	rep, err := Reconcile(Options{ConfigsPath: cfgDir, RepoRoot: "."})
	if err != nil {
		t.Fatalf("Reconcile from subdir with '.' failed: %v", err)
	}
	if rep.IndexStatus != "loaded" {
		t.Errorf("IndexStatus from subdir '.' = %q, want loaded", rep.IndexStatus)
	}
}

func TestReconcileP2Hardening(t *testing.T) {
	// P2 normalization: GovCloud ARN, case-insensitive stripping, metadata key skip, delimiter templating.
	tc := mustParseTC(t, "acme.yaml", `tenant: acme
gov_s3: arn:aws-us-gov:s3:::acme-gov-lake
upper_s3: ARN:AWS:S3:::MyBucket/acme
upper_ddb: DynamoDB://orders_acme
s3_region: us-east-1
s3_endpoint: https://s3.us-east-1.amazonaws.com
note: it's ok # trailing comment
script: |+
  bucket: s3://must-not-be-parsed
defaults: &base
  fallback_bucket: s3://base-lake
svc:
  <<: *base
`)
	if e, ok := tc.Lookup("gov_s3"); !ok || e.Kind != "s3" || e.Template != "s3://{tenant}-gov-lake" {
		t.Errorf("gov_s3 = (%+v, %v)", e, ok)
	}
	if e, ok := tc.Lookup("upper_s3"); !ok || e.Template != "s3://MyBucket/{tenant}" {
		t.Errorf("upper_s3 = (%+v, %v)", e, ok)
	}
	if e, ok := tc.Lookup("upper_ddb"); !ok || e.Kind != "ddb" || e.Template != "orders_{tenant}" {
		t.Errorf("upper_ddb = (%+v, %v)", e, ok)
	}
	if e, ok := tc.Lookup("s3_region"); ok && e.Kind != "" {
		t.Errorf("s3_region misclassified as %q", e.Kind)
	}
	if e, ok := tc.Lookup("s3_endpoint"); ok && e.Kind != "" {
		t.Errorf("s3_endpoint misclassified as %q", e.Kind)
	}
	if e, ok := tc.Lookup("note"); !ok || e.Value != "it's ok" {
		t.Errorf("apostrophe comment stripping failed: %+v", e)
	}
	if _, ok := tc.Lookup("script.bucket"); ok {
		t.Error("block scalar body line was parsed as config key")
	}
	if e, ok := tc.Lookup("svc.fallback_bucket"); !ok || e.Value != "s3://base-lake" {
		t.Errorf("YAML merge alias failed: %+v", e)
	}

	// P2 archive: gzip CRC32 mismatch rejected; ..foo.yaml accepted; duplicate member keeps last; hidden dir skipped.
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	tw := tar.NewWriter(gw)
	addTar := func(name, content string) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(content))})
		_, _ = tw.Write([]byte(content))
	}
	addTar("dup.yaml", "tenant: dup\nbucket: s3://old\n")
	addTar("dup.yaml", "tenant: dup\nbucket: s3://new\n")
	addTar("..foo.yaml", "tenant: dotdot\nbucket: s3://ok\n")
	addTar("keep.yaml", "tenant: keep\nbucket: s3://keep\n")
	addTar(".hidden/skip.yaml", "tenant: hidden\nbucket: s3://skip\n")
	_ = tw.Close()
	_ = gw.Close()
	goodGz := filepath.Join(t.TempDir(), "good.tar.gz")
	if err := os.WriteFile(goodGz, gzBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	// Verify parseTar accepts ..foo.yaml without failing the archive as path traversal.
	rawTar, err := gunzipBounded(gzBuf.Bytes(), MaxBundleBytes)
	if err != nil {
		t.Fatalf("gunzipBounded failed: %v", err)
	}
	tarEnts, err := parseTar(rawTar, MaxEntries, MaxEntryBytes)
	if err != nil {
		t.Fatalf("parseTar rejected ..foo.yaml: %v", err)
	}
	foundDotDot := false
	for _, te := range tarEnts {
		if te.Name == "..foo.yaml" {
			foundDotDot = true
		}
	}
	if !foundDotDot {
		t.Errorf("parseTar did not retain ..foo.yaml entry: %+v", tarEnts)
	}
	cfgs, err := IngestConfigs(goodGz)
	if err != nil {
		t.Fatalf("good.tar.gz failed: %v", err)
	}
	if len(cfgs) != 2 {
		t.Fatalf("expected 2 configs (dup last + keep, skipping .hidden and dotfile), got %+v", cfgs)
	}
	for _, c := range cfgs {
		if c.Tenant == "dup" {
			if e, _ := c.Lookup("bucket"); e.Value != "s3://new" {
				t.Errorf("duplicate tar member did not keep last: %+v", e)
			}
		}
	}

	// Flip a byte in gzip CRC32 trailer -> must fail.
	badCRC := append([]byte(nil), gzBuf.Bytes()...)
	badCRC[len(badCRC)-8] ^= 0xFF
	badCRCPath := filepath.Join(t.TempDir(), "badcrc.tar.gz")
	if err := os.WriteFile(badCRCPath, badCRC, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := IngestConfigs(badCRCPath); err == nil {
		t.Error("corrupt gzip CRC32 accepted; want errBadArchive")
	}

	// PAX newline injection cannot forge path.
	pax := []byte("25 comment=hi\n12 path=evil\n14 path=real.yaml\n")
	// Format properly: "27 comment=hi\n12 path=evil\n" has length 27 including the inner newline.
	rec1 := "comment=hi\n12 path=evil\n"
	rec1 = fmt.Sprintf("%d %s", len(rec1)+3, rec1)
	rec2 := "path=real.yaml\n"
	rec2 = fmt.Sprintf("%d %s", len(rec2)+3, rec2)
	_ = pax
	if got := parsePAXPath([]byte(rec1 + rec2)); got != "real.yaml" {
		t.Errorf("parsePAXPath with embedded newline = %q, want real.yaml", got)
	}

	// Control characters sanitized in FormatText.
	rep := Report{
		ConfigsPath: "x",
		IndexStatus: "missing",
		Bindings: []Binding{{
			Tenant:         "evil\x1b[31m\nfake",
			ConfigContract: "contract:cfg:k",
			TargetContract: "contract:s3:s3://b",
			Status:         StatusConfigOnly,
		}},
	}
	if out := FormatText(rep); strings.Contains(out, "\x1b[31m") {
		t.Errorf("FormatText leaked raw ANSI escape sequence:\n%s", out)
	}

	// Fleet basename collision disambiguation.
	repos := []RepoABI{
		{Name: "app", Path: "/ws/team-a/app", SparkVersion: "3.4.0"},
		{Name: "app", Path: "/ws/team-b/app", SparkVersion: "3.5.1"},
	}
	disambiguateRepoNames(repos)
	if repos[0].Name == repos[1].Name {
		t.Errorf("colliding repo basenames not disambiguated: %+v", repos)
	}
}

func mustParseTC(t *testing.T, rel, body string) TenantConfig {
	t.Helper()
	tc, ok := parseTenantConfig(rel, []byte(body))
	if !ok {
		t.Fatalf("parseTenantConfig(%s) failed", rel)
	}
	return tc
}
