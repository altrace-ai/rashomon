package gopg

import (
	"errors"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

func TestP11_GoSourceFourMiBCap(t *testing.T) {
	padding := strings.Repeat("// large generated Go file padding line for >1 MiB cap test\n", 38000)
	largeGo := "package big\n\nfunc Target() int { return 42 }\n" + padding + "\nfunc Caller() int { return Target() }\n"
	if len(largeGo) <= 2<<20 || len(largeGo) >= maxSourceBytes {
		t.Fatalf("largeGo size = %d, want between 2 MiB and 4 MiB", len(largeGo))
	}
	overGo := "package big\n" + strings.Repeat("// over 4 MiB\n", (maxSourceBytes/14)+10)

	root := plant(t, map[string]string{
		"go.mod":      "module example.com/big\n",
		"big/big.go":  largeGo,
		"big/over.go": overGo,
	})
	recs, err := (Resolver{}).ExtractInProcess(root, []string{"big/big.go", "big/over.go"}, graph.RevCommit("c1"))
	var rf graph.Refusals
	if !errors.As(err, &rf) || len(rf) != 1 || rf[0].Path != "big/over.go" {
		t.Fatalf("refusals = %+v (err=%v), want only big/over.go refused", rf, err)
	}
	foundCall := false
	for _, rec := range recs {
		if rec.Edge != nil && rec.Edge.Pred == graph.Calls &&
			rec.Edge.Src == "sym:go:big:func:Caller" && rec.Edge.Dst == "sym:go:big:func:Target" {
			foundCall = true
		}
	}
	if !foundCall {
		t.Errorf("2.2 MiB big.go missing Caller -> Target call edge")
	}
}
