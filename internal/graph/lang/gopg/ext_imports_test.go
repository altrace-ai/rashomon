package gopg

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

func TestExtGoPkg(t *testing.T) {
	cases := []struct {
		in     string
		want   string
		stdlib bool
		ok     bool
	}{
		{"github.com/stripe/stripe-go/v79/charge", "github.com/stripe/stripe-go/v79", false, true},
		{"github.com/aws/aws-sdk-go-v2/service/s3/types", "github.com/aws/aws-sdk-go-v2/service/s3", false, true},
		{"github.com/jackc/pgx/v5/pgxpool", "github.com/jackc/pgx/v5", false, true},
		{"google.golang.org/grpc/codes", "google.golang.org/grpc", false, true},
		{"go.uber.org/zap/zapcore", "go.uber.org/zap", false, true},
		{"k8s.io/client-go/kubernetes", "k8s.io/client-go", false, true},
		{"gopkg.in/yaml.v3", "gopkg.in/yaml.v3", false, true},
		{"gopkg.in/go-playground/validator.v9", "gopkg.in/go-playground/validator.v9", false, true},
		{"golang.org/x/sync/errgroup", "golang.org/x/sync", false, true},
		{"net/http", "net/http", true, true},
		{"database/sql", "database/sql", true, true},
		{"os/exec", "os/exec", true, true},
		{"crypto/tls", "crypto/tls", true, true},
		{"encoding/json", "", false, false},
		// Non-critical stdlib and special paths are skipped.
		{"fmt", "", false, false},
		{"strconv", "", false, false},
		{"strings", "", false, false},
		{"C", "", false, false},
		{"./local", "", false, false},
		{"", "", false, false},
	}
	for _, tc := range cases {
		got, stdlib, ok := extGoPkg(tc.in)
		if got != tc.want || stdlib != tc.stdlib || ok != tc.ok {
			t.Errorf("extGoPkg(%q) = (%q, %v, %v); want (%q, %v, %v)",
				tc.in, got, stdlib, ok, tc.want, tc.stdlib, tc.ok)
		}
	}
}

func TestExtractInProcess_ExtImports(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/svc\n\ngo 1.24.0\n",
		"api/api.go": `package api

import (
	"database/sql"
	"fmt"
	"net/http"

	"example.com/svc/util"
	"github.com/stripe/stripe-go/v79/charge"
	"github.com/stripe/stripe-go/v79/customer"
	"google.golang.org/grpc"
)

func Handle() { _ = fmt.Sprint(sql.Drivers(), http.StatusOK, util.X(), charge.Get, customer.Get, grpc.Version) }
`,
		"util/util.go": "package util\n\nfunc X() int { return 1 }\n",
	}
	var list []string
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if filepath.Ext(rel) == ".go" {
			list = append(list, rel)
		}
	}
	recs, err := Resolver{}.ExtractInProcess(root, list, graph.RevCommit("c1"))
	if err != nil {
		t.Fatal(err)
	}
	nodes, edges := split(recs)
	wantPkgs := map[string]bool{
		"pkg:go:github.com/stripe/stripe-go/v79": false,
		"pkg:go:google.golang.org/grpc":          false,
		"pkg:go:net/http":                        true,
		"pkg:go:database/sql":                    true,
	}
	for id, wantStd := range wantPkgs {
		n, ok := nodes[graph.ID(id)]
		if !ok || n.Kind != "pkg" || n.Attrs["external"] != "true" {
			t.Errorf("missing or bad pkg node %s: %+v", id, n)
		}
		if (n.Attrs["stdlib"] == "true") != wantStd {
			t.Errorf("pkg %s stdlib=%q; want %v", id, n.Attrs["stdlib"], wantStd)
		}
		ek := key("file:api/api.go", graph.Imports, graph.ID(id))
		if _, ok := edges[ek]; !ok {
			t.Errorf("missing Imports edge %s", ek)
		}
	}
	if _, ok := nodes["pkg:go:fmt"]; ok {
		t.Error("unexpected non-critical stdlib node pkg:go:fmt")
	}
	if _, ok := edges[key("file:api/api.go", graph.Imports, "unit:go:util")]; !ok {
		t.Error("missing internal Imports edge to unit:go:util")
	}
	stripeCount := 0
	for _, e := range edges {
		if e.Src == "file:api/api.go" && e.Pred == graph.Imports && e.Dst == "pkg:go:github.com/stripe/stripe-go/v79" {
			stripeCount++
		}
	}
	if stripeCount != 1 {
		t.Errorf("stripe import edges = %d; want 1", stripeCount)
	}
}
