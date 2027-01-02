package depapi

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// goModule is one required module: its version and the directory it is
// replaced by, "" for none.
type goModule struct{ version, replaced string }

// goRequires reads a go.mod's require and replace lines.
func goRequires(src string) map[string]goModule {
	out := map[string]goModule{}
	replaced := map[string]string{}
	block := ""
	for _, line := range strings.Split(src, "\n") {
		line, _, _ = strings.Cut(line, "//")
		words := strings.Fields(line)
		if len(words) == 0 {
			continue
		}
		verb := block
		switch {
		case words[0] == ")":
			block = ""
			continue
		case block != "":
		case len(words) == 2 && words[1] == "(":
			block = words[0]
			continue
		default:
			verb, words = words[0], words[1:]
		}
		switch {
		case verb == "require" && len(words) >= 2:
			out[words[0]] = goModule{version: words[1]}
		case verb == "replace":
			for i, w := range words {
				if w == "=>" && i > 0 && i+1 < len(words) {
					replaced[words[0]] = strings.Trim(words[i+1], `"`)
				}
			}
		}
	}
	for name, m := range out {
		m.replaced = replaced[name]
		out[name] = m
	}
	return out
}

// vendored is each module's version as vendor/modules.txt lists it.
func vendored(src string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(src, "\n") {
		if words := strings.Fields(line); len(words) >= 3 && words[0] == "#" {
			out[words[1]] = words[2]
		}
	}
	return out
}

func (c *Catalog) scanGo(s *snapshot, dir string) {
	b := c.manifest(s, dir, "go.mod")
	if b == nil {
		return
	}
	versions, _ := c.read(filepath.Join(dir, "vendor", "modules.txt"))
	installed := vendored(string(versions))
	for name, m := range goRequires(string(b)) {
		var home, version string
		switch {
		case strings.HasPrefix(m.replaced, "./") || strings.HasPrefix(m.replaced, "../"):
			home = filepath.Join(dir, filepath.FromSlash(m.replaced))
		case !strings.Contains(name, ".."):
			home, version = filepath.Join(dir, "vendor", filepath.FromSlash(name)), installed[name]
		}
		if fi, err := os.Stat(home); home == "" || err != nil || !fi.IsDir() || !c.inside(home) {
			d := &dependency{ecosystem: "go", name: name, declared: m.version, symbols: map[string]DeclarationLocation{}}
			d.partial("the module's source is not in the workspace (neither vendored nor replaced by a directory)")
			s.add(d, name)
			continue
		}
		c.goPackages(s, home, name, m.version, version)
	}
}

// goPackages keeps each package of the module at home under its import path.
func (c *Catalog) goPackages(s *snapshot, home, module, declared, installed string) {
	dirs := 0
	_ = filepath.WalkDir(home, func(p string, e fs.DirEntry, err error) error {
		if err != nil || !e.IsDir() {
			return nil
		}
		n := e.Name()
		if p != home {
			if n == "testdata" || n == "vendor" || n == "internal" || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") {
				return fs.SkipDir
			}
			if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
				return fs.SkipDir
			}
		}
		if dirs++; dirs > maxDepFiles {
			return fs.SkipAll
		}
		rel, err := filepath.Rel(home, p)
		if err != nil {
			return nil
		}
		importPath := module
		if rel != "." {
			importPath += "/" + filepath.ToSlash(rel)
		}
		d := &dependency{ecosystem: "go", name: importPath, declared: declared, installed: installed, symbols: map[string]DeclarationLocation{}}
		if c.goDecls(d, p) || p == home {
			s.add(d, importPath)
		}
		return nil
	})
}

// goDecls reads the exported declarations of the package in dir, its methods
// as Type.Method, and reports whether it holds any Go file.
func (c *Catalog) goDecls(d *dependency, dir string) bool {
	files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	any := false
	for i, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		if i >= maxDepFiles {
			d.partial("the package has more files than are read")
			break
		}
		any = true
		src, err := c.read(file)
		if err != nil {
			d.partial("a source file does not read")
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, file, src, parser.SkipObjectResolution)
		if err != nil {
			d.partial("a source file does not parse")
			continue
		}
		rel := c.rel(file)
		define := func(prefix string, id *ast.Ident) {
			if id.IsExported() {
				d.define(prefix+id.Name, rel, fset.Position(id.Pos()).Line)
			}
		}
		for _, decl := range f.Decls {
			switch x := decl.(type) {
			case *ast.FuncDecl:
				if x.Recv == nil {
					define("", x.Name)
				} else if t := receiver(x.Recv); t != "" {
					define(t+".", x.Name)
				}
			case *ast.GenDecl:
				for _, sp := range x.Specs {
					switch y := sp.(type) {
					case *ast.TypeSpec:
						define("", y.Name)
					case *ast.ValueSpec:
						for _, id := range y.Names {
							define("", id)
						}
					}
				}
			}
		}
	}
	if !any {
		d.partial("the module's root holds no Go source")
	}
	return any
}

// receiver is the type name of a method's receiver.
func receiver(r *ast.FieldList) string {
	if len(r.List) == 0 {
		return ""
	}
	t := r.List[0].Type
	for {
		switch x := t.(type) {
		case *ast.StarExpr:
			t = x.X
		case *ast.IndexExpr:
			t = x.X
		case *ast.IndexListExpr:
			t = x.X
		case *ast.Ident:
			return x.Name
		default:
			return ""
		}
	}
}
