package gateinfer

import (
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

func TestP05_GoWorkAndNonBareSystemsRoots(t *testing.T) {
	// go.work root without root go.mod infers go test ./...
	wsRoot := project(t, map[string]string{
		"go.work":       "go 1.25\n\nuse ./svc\n",
		"svc/go.mod":    goMod,
		"svc/a_test.go": "package svc\n",
	})
	got, ok := Infer(wsRoot)
	if !ok || strings.Join(got.Argv, " ") != "go test ./..." || got.From != "go.work" {
		t.Fatalf("go.work Infer = %+v, %v; want 'go test ./...' from go.work", got, ok)
	}

	pyRule := lang.TestNames{
		Bare:  true,
		Files: []string{"test_*.py", "*_test.py"},
		Argv:  []string{"pytest"},
	}

	// Autoconf / SCons / GYP roots (CPython, Godot, Node.js) must not be misclassified as bare pytest projects.
	for _, rootMark := range []string{"configure.ac", "SConstruct", "SCsub", "node.gyp"} {
		sysRoot := project(t, map[string]string{
			rootMark:               "# build root\n",
			"Lib/test/test_sys.py": "def test_x(): pass\n",
		})
		if inf, ok := Infer(sysRoot, pyRule); ok {
			t.Errorf("%s root falsely inferred bare pytest gate: %+v", rootMark, inf)
		}
	}

	// Vendored deps/ and thirdparty/ test files must never trigger byNames gate inference.
	vendoredRoot := project(t, map[string]string{
		"app.py":                      "x = 1\n",
		"deps/lib/test_dep.py":        "def test_dep(): pass\n",
		"thirdparty/z/test_vendor.py": "def test_v(): pass\n",
	})
	if inf, ok := Infer(vendoredRoot, pyRule); ok {
		t.Errorf("vendored deps/thirdparty triggered byNames: %+v", inf)
	}
}
