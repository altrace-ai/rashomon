package decision

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestPurity(t *testing.T) {
	forbiddenImports := []string{"net", "net/http", "crypto/tls", "os/exec"}
	forbiddenWords := regexp.MustCompile(`(?i)\b(guild|foundable|ted|spark|supabase|stripe|crm|otlp)\b`)

	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if found := forbiddenWords.Find(src); found != nil {
			t.Errorf("%s: forbidden word %q", name, found)
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(path, ".") || strings.HasPrefix(path, "internal/") || slices.Contains(forbiddenImports, path) {
				t.Errorf("%s: forbidden import %q", name, path)
			}
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "init" {
				t.Errorf("%s: declares init", name)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no source files checked")
	}
}
