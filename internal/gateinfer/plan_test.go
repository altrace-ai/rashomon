package gateinfer

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func planRoot(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const planCI = `name: ci
on:
  push:
    branches: [main]
    paths-ignore: ['**/*.md', 'docs/**']
  pull_request:
    paths:
      - 'api/**'   # schemas
      - '**.go'
      - go.mod
jobs:
  compat:
    needs: [producer, client]
    runs-on: ubuntu-latest
    steps:
      - run: make compat
  client:
    needs: producer
    runs-on: ubuntu-latest
    strategy:
      matrix:
        go: ['1.22', "1.23"]
        os:
        - linux
    steps:
      - run: |
          make generate
          go test ./client/...
  producer:
    runs-on: ubuntu-latest
    steps:
    - uses: actions/checkout@v4
    - run: go test ./server/...
`

func planFiles() map[string]string {
	return map[string]string{
		"go.mod":                           "module m\n",
		"Makefile":                         "generate:\n\tbuf generate\ncompat:\n\t./compat.sh\n",
		"api/user.proto":                   "syntax = \"proto3\";\n",
		".github/workflows/ci.yml":         planCI,
		".github/CODEOWNERS":               "* @everyone\n/api/ @schema-team\ndocs/ @writers\n",
		".github/PULL_REQUEST_TEMPLATE.md": "## Checks\n- [ ] Backward compatible\n",
	}
}

func commandsOf(steps []PlanStep) string {
	var out []string
	for _, s := range steps {
		out = append(out, s.Command)
	}
	return strings.Join(out, "; ")
}

func jobIDs(jobs []CIJob) string {
	var out []string
	for _, j := range jobs {
		out = append(out, j.ID)
	}
	return strings.Join(out, " ")
}

func TestBuildMergePlan_SchemaEdit(t *testing.T) {
	root := planRoot(t, planFiles())
	got := BuildMergePlan(MergePlanOptions{Root: root, ChangedFiles: []string{"api/user.proto"}})
	if c := commandsOf(got.Build); c != "make generate" {
		t.Errorf("build %q", c)
	}
	if c := commandsOf(got.AffectedTests); c != "go test ./...; make compat" {
		t.Errorf("tests %q", c)
	}
	if !slices.Equal(got.AffectedTests[0].Needs, []string{"codegen:make generate"}) {
		t.Errorf("the tests do not wait for the generator: %+v", got.AffectedTests[0])
	}
	if j := jobIDs(got.CIJobs); j != "ci:producer ci:client ci:compat" {
		t.Errorf("jobs %q", j)
	}
	if m := got.CIJobs[1].Matrix; !slices.Equal(m["go"], []string{"1.22", "1.23"}) || !slices.Equal(m["os"], []string{"linux"}) {
		t.Errorf("matrix %v", m)
	}
	if len(got.Review) != 2 || got.Review[0].ID != "review:@schema-team" || got.Review[1].Reason != "Backward compatible" {
		t.Errorf("review %+v", got.Review)
	}
	if !got.FullCIClaim || len(got.Gaps) != 0 {
		t.Errorf("claim %v, gaps %+v", got.FullCIClaim, got.Gaps)
	}
}

func TestBuildMergePlan_DocOnlyEdit(t *testing.T) {
	root := planRoot(t, planFiles())
	got := BuildMergePlan(MergePlanOptions{Root: root, ChangedFiles: []string{"docs/guide.md"}})
	if len(got.Prepare)+len(got.Build)+len(got.AffectedTests)+len(got.CIJobs) != 0 {
		t.Errorf("a doc edit plans %+v", got)
	}
	if !got.FullCIClaim || len(got.Review) == 0 || got.Review[0].ID != "review:@writers" {
		t.Errorf("claim %v, review %+v", got.FullCIClaim, got.Review)
	}
}

func TestBuildMergePlan_PrivateReusableWorkflow(t *testing.T) {
	files := planFiles()
	files[".github/workflows/release.yaml"] = `on: [pull_request]
jobs:
  scan:
    uses: acme/platform/.github/workflows/scan.yml@v1
    secrets: inherit
  local:
    needs: scan
    uses: ./.github/workflows/lint.yml
  after:
    needs: local
    runs-on: x
`
	files[".github/workflows/lint.yml"] = "on:\n  workflow_call: {}\njobs:\n  lint:\n    runs-on: x\n"
	got := BuildMergePlan(MergePlanOptions{Root: planRoot(t, files), ChangedFiles: []string{"go.mod"}})
	if got.FullCIClaim {
		t.Error("full CI is claimed past a workflow that was not read")
	}
	if len(got.Gaps) != 1 || got.Gaps[0].Kind != GapIncompleteSource || !strings.Contains(got.Gaps[0].Detail, "acme/platform/") {
		t.Errorf("gaps %+v", got.Gaps)
	}
	want := "ci:producer release:scan ci:client release:local:lint ci:compat release:local release:after"
	order := strings.Fields(jobIDs(got.CIJobs))
	at := func(id string) int { return slices.Index(order, id) }
	if len(order) != len(strings.Fields(want)) || at("release:scan") > at("release:local:lint") || at("release:local:lint") > at("release:after") {
		t.Errorf("jobs %v", order)
	}
	if c := commandsOf(got.Prepare); c != "go mod download" {
		t.Errorf("prepare %q", c)
	}
}

func TestBuildMergePlan_Unknowns(t *testing.T) {
	got := BuildMergePlan(MergePlanOptions{Root: planRoot(t, map[string]string{"a.proto": ""}), ChangedFiles: []string{"a.proto"}})
	var kinds []string
	for _, g := range got.Gaps {
		kinds = append(kinds, g.Kind)
	}
	if got.FullCIClaim || !slices.Contains(kinds, GapUnresolved) || !slices.Contains(kinds, GapNoCI) || len(got.Build) != 0 {
		t.Errorf("%+v", got)
	}
}
