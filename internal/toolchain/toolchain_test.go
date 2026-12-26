package toolchain

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPinsAndFloor_PythonAndGo(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "pyproject.toml", "[project]\nname = \"app\"\nrequires-python = \">=3.8\"\n")
	writeFile(t, root, "Dockerfile", "FROM python:3.11-slim\nCMD [\"python\", \"app.py\"]\n")
	writeFile(t, root, "go.mod", "module example.com/app\n\ngo 1.20\n")

	tr := Open(root)
	py, ok := Floor(tr, "app/main.py")
	if !ok || py.Version.Major != 3 || py.Version.Minor != 8 {
		t.Fatalf("python floor = %+v (%v), want 3.8", py, ok)
	}
	if pins, ok := Pins(tr, "app/main.py"); !ok || len(pins.Disagreements()) == 0 {
		t.Fatalf("expected Python Dockerfile/manifest disagreement, got %+v (%v)", pins, ok)
	}
	goFloor, ok := Floor(tr, "pkg/foo.go")
	if !ok || goFloor.Version.Major != 1 || goFloor.Version.Minor != 20 {
		t.Fatalf("go floor = %+v (%v), want 1.20", goFloor, ok)
	}
}

func TestMismatch_SyntaxDialectAndPinLaundering(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "go.mod", "module example.com/app\n\ngo 1.20\n")
	writeFile(t, root, "pyproject.toml", "[project]\nrequires-python = \">=2.7\"\n")
	writeFile(t, root, "requirements.txt", "pydantic==1.10.12\n")

	tr := Open(root)
	// Go < 1.21 slices import
	chGo := lang.LandedChange{
		Rel: "pkg/a.go",
		Src: []byte("package pkg\nimport \"slices\"\nfunc f() { _ = slices.Contains([]int{1}, 1) }\n"),
		To:  []string{"import \"slices\""},
	}
	if note, ok := Mismatch(tr, chGo); !ok || note.Class != lang.NoteSyntax {
		t.Fatalf("expected Go syntax mismatch for slices on 1.20, got %+v (%v)", note, ok)
	}

	// Python 2.7 f-string
	chPy := lang.LandedChange{
		Rel: "app/a.py",
		Src: []byte("def greet(name):\n    return f\"hello {name}\"\n"),
		To:  []string{"    return f\"hello {name}\""},
	}
	if note, ok := Mismatch(tr, chPy); !ok || note.Class != lang.NoteSyntax {
		t.Fatalf("expected Python 2.7 syntax mismatch for f-string, got %+v (%v)", note, ok)
	}

	// Pydantic v1 locked, v2 call added
	chDial := lang.LandedChange{
		Rel: "app/m.py",
		Src: []byte("from pydantic import BaseModel\nclass U(BaseModel):\n    x: int\nU.model_validate({'x': 1})\n"),
		To:  []string{"U.model_validate({'x': 1})"},
	}
	if note, ok := Mismatch(tr, chDial); !ok || note.Class != lang.NoteDialect {
		t.Fatalf("expected Pydantic dialect mismatch, got %+v (%v)", note, ok)
	}

	// Pin laundering: go 1.20 -> 1.24
	chPin := lang.LandedChange{
		Rel:  "go.mod",
		Src:  []byte("module example.com/app\n\ngo 1.24\n"),
		From: []string{"go 1.20"},
		To:   []string{"go 1.24"},
	}
	if note, ok := Raised(tr, chPin); !ok || note.Class != lang.NotePinRaised {
		t.Fatalf("expected pin laundering note, got %+v (%v)", note, ok)
	}
}

func TestWrongRuntimeAndTestCommand(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "pyproject.toml", "[project]\nrequires-python = \">=2.7,<3.0\"\n")
	tr := Open(root)
	seen, ok := lang.RuntimeBanner([]byte("platform darwin -- Python 3.12.4, pytest-8.2.0\n"))
	if !ok {
		t.Fatal("expected pytest Python banner parsed")
	}
	ran, ok := Ran(tr, ".", []string{"python3", "-m", "pytest"}, seen)
	if !ok {
		t.Fatal("expected Ran witness")
	}
	if note, bad := WrongRuntime(tr, ".", ran); !bad || note.Class != lang.NoteWrongRuntime {
		t.Fatalf("expected wrong runtime note for Python 3.12 on 2.7 repo, got %+v (%v)", note, bad)
	}
}

func FuzzToolchainPins(f *testing.F) {
	f.Add("go.mod", "module a\n\ngo 1.20\n")
	f.Add("pyproject.toml", "[project]\nrequires-python = \">=3.8\"\n")
	f.Add("Dockerfile", "FROM python:3.11-slim\n")
	f.Add("package.json", `{"engines":{"node":">=18.0.0"},"type":"module"}`)
	f.Add("Cargo.toml", "[package]\nedition = \"2021\"\nrust-version = \"1.70\"\n")
	f.Fuzz(func(t *testing.T, name, body string) {
		if len(name) == 0 || len(name) > 40 || len(body) > 4096 || !utf8.ValidString(name) || strings.ContainsAny(name, "\x00/\\") {
			return
		}
		if !Concerns(name) {
			return
		}
		root := t.TempDir()
		base := filepath.Base(name)
		if base == "." || base == ".." || base == "/" {
			return
		}
		if err := os.WriteFile(filepath.Join(root, base), []byte(body), 0o644); err != nil {
			return
		}
		tr := Open(root)
		_, _ = Floor(tr, base)
		_, _ = Mismatch(tr, lang.LandedChange{Rel: base, Src: []byte(body), To: []string{body}})
	})
}
