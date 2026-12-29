package pylite

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

var _ lang.InferrerAmong = Resolver{}

// sparkFiles is the shape of Apache Spark's repository: its source in
// python, which is no package, under a manifest at the root.
func sparkFiles() []string {
	return []string{
		"dev/prmerge/__init__.py",
		"examples/src/main/python/__init__.py",
		"pyproject.toml",
		"python/benchmarks/__init__.py",
		"python/packaging/connect/pyspark_connect/__init__.py",
		"python/packaging/connect/setup.py",
		"python/pyspark/__init__.py",
		"python/pyspark/sql/session.py",
		"python/run-tests.py",
		"python/test_support/h.py",
	}
}

func wantUnits(t *testing.T, got lang.Inferred, want []unitRow) {
	t.Helper()
	if !slices.Equal(rows(got.Units), want) {
		t.Errorf("units %+v; want %+v", rows(got.Units), want)
	}
}

// TestInferContainer_SparkLayout: a directory that is no package but holds
// one is where its modules start, so pyspark, and not python, is the module;
// what else it holds yields; dev and examples, which nothing shows to be
// one, are no containers; and the project inside it owns its own package.
func TestInferContainer_SparkLayout(t *testing.T) {
	got := Resolver{}.Infer(sparkFiles())
	wantUnits(t, got, []unitRow{
		{"dev", ".", "dev", "pyproject.toml"},
		{"examples", ".", "examples", "pyproject.toml"},
		{"python/benchmarks", "python", "benchmarks", "pyproject.toml"},
		{"python/packaging/connect/pyspark_connect", "python/packaging/connect", "pyspark_connect", "python/packaging/connect/setup.py"},
		{"python/pyspark", "python", "pyspark", "pyproject.toml"},
		{"python/run-tests.py", "python", "run-tests", "pyproject.toml"},
		{"python/test_support", "python", "test_support", "pyproject.toml"},
	})
	if len(got.Left) != 0 {
		t.Errorf("left out %v; want nothing", leftLines(got.Left))
	}
	yields := []string{"dev", "examples", "python/run-tests.py", "python/test_support"}
	for _, u := range got.Units {
		if u.Yields != slices.Contains(yields, u.Path) {
			t.Errorf("%s yields %v", u.Path, u.Yields)
		}
		if in := strings.HasSuffix(u.Rule, placeContainer); in != (u.ModRoot == "python") {
			t.Errorf("%s: rule %q", u.Path, u.Rule)
		}
	}
	// The import the audit found unresolved now has an owner.
	r := Resolver{Owners: map[string][]string{}}
	for _, u := range got.Units {
		r.Units = append(r.Units, Unit{Path: u.Path, ModRoot: u.ModRoot})
		r.Owners[u.Modules[0]] = append(r.Owners[u.Modules[0]], u.Path)
	}
	if up, ok := r.owner(Unit{Path: "examples", ModRoot: "."}, "pyspark.sql.session"); !ok || up != "python/pyspark" {
		t.Errorf("pyspark.sql.session is owned by %q, %v", up, ok)
	}
}

// TestInferContainer_Edges: what is and is not a container, one row each.
func TestInferContainer_Edges(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		want  []unitRow
		left  []string
	}{
		{"siblings stay at the project", []string{"other/__init__.py", "py/pkg/__init__.py", "setup.py", "tool.py"}, []unitRow{
			{"other", ".", "other", "setup.py"}, {"py/pkg", "py", "pkg", "setup.py"}, {"tool.py", ".", "tool", "setup.py"}}, nil},
		{"a package holding packages", []string{"pkg/__init__.py", "pkg/sub/__init__.py", "setup.py"}, []unitRow{
			{"pkg", ".", "pkg", "setup.py"}}, nil},
		{"a namespace directory with no package", []string{"ns/sub/a.py", "setup.py"}, []unitRow{
			{"ns", ".", "ns", "setup.py"}}, nil},
		{"tests holding packages", []string{"setup.py", "tests/unit/__init__.py"}, []unitRow{
			{"tests", ".", "tests", "setup.py"}}, nil},
		{"tests holding packages with conftest", []string{"setup.py", "tests/conftest.py", "tests/pytest.ini", "tests/unit/__init__.py"}, []unitRow{
			{"tests", ".", "tests", "setup.py"}}, nil},
		{"a src layout has none", []string{"py/pkg/__init__.py", "setup.py", "src/a/__init__.py"}, []unitRow{
			{"py", ".", "py", "setup.py"}, {"src/a", "src", "a", "setup.py"}}, nil},
		{"only a skipped package", []string{"py/build/__init__.py", "setup.py"}, []unitRow{
			{"py", ".", "py", "setup.py"}}, nil},
		{"a skipped package beside another", []string{"py/build/__init__.py", "py/pkg/__init__.py", "setup.py"}, []unitRow{
			{"py/pkg", "py", "pkg", "setup.py"}}, []string{"py/build: " + leftPytestSkip}},
		{"a module the root owns", []string{"pkg/__init__.py", "py/other/__init__.py", "py/pkg/a.py", "setup.py"}, []unitRow{
			{"pkg", ".", "pkg", "setup.py"}, {"py/other", "py", "other", "setup.py"}, {"py/pkg", "py", "pkg", "setup.py"}}, nil},
		{"a module the container owns", []string{"py/pkg.py", "py/pkg/__init__.py", "setup.py"}, []unitRow{
			{"py/pkg", "py", "pkg", "setup.py"}},
			[]string{"py/pkg.py: a module name another unit already owns (pkg, owned by py/pkg)"}},
		{"one module name in two containers", []string{"dev/prmerge/__init__.py", "dev/run-tests.py", "pyproject.toml",
			"python/pyspark/__init__.py", "python/run-tests.py"}, []unitRow{
			{"dev/prmerge", "dev", "prmerge", "pyproject.toml"}, {"dev/run-tests.py", "dev", "run-tests", "pyproject.toml"},
			{"python/pyspark", "python", "pyspark", "pyproject.toml"}, {"python/run-tests.py", "python", "run-tests", "pyproject.toml"}}, nil},
		{"a PEP 420 namespace package", []string{"google/api_core/__init__.py", "google/api_core/retry.py", "setup.py"}, []unitRow{
			{"google", ".", "google", "setup.py"}}, nil},
		{"names no import spells", []string{"2to3/a/__init__.py", "py-polars/polars/__init__.py", "setup.py", "é_1/b/__init__.py"}, []unitRow{
			{"2to3/a", "2to3", "a", "setup.py"}, {"py-polars/polars", "py-polars", "polars", "setup.py"}, {"é_1", ".", "é_1", "setup.py"}}, nil},
		{"a file no namespace package holds", []string{"core/mypy.ini", "core/pkg/__init__.py", "corelib/pkg/__init__.py", "corelib/pkg/tox.ini", "setup.py"}, []unitRow{
			{"core/pkg", "core", "pkg", "setup.py"}, {"corelib", ".", "corelib", "setup.py"}}, nil},
		{"a nested project", []string{"app/py/pkg/__init__.py", "app/setup.py"}, []unitRow{
			{"app/py/pkg", "app/py", "pkg", "app/setup.py"}}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Resolver{}.Infer(c.files)
			wantUnits(t, got, c.want)
			if l := leftLines(got.Left); !slices.Equal(l, c.left) {
				t.Errorf("left out %q; want %q", l, c.left)
			}
		})
	}
	if us := (Resolver{}).Infer([]string{"py/pkg/__init__.py", "requirements.txt"}).Units; len(us) != 1 || !us[0].Yields {
		t.Errorf("under a fallback manifest: %+v; want one unit, yielding", us)
	}
}

// TestParseManifestHints: each form of hint, and that nothing else is one.
func TestParseManifestHints(t *testing.T) {
	dirs := func(kv ...string) map[string]string {
		m := map[string]string{}
		for i := 0; i < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	cases := []struct {
		name, file, text string
		want             ManifestHints
	}{
		{"setuptools inline", "pyproject.toml", "[tool.setuptools]\npackage-dir = {\"\" = \"python\", 'my.pkg' = 'lib/x'} # why\n",
			ManifestHints{PackageDirs: dirs("", "python", "my.pkg", "lib/x")}},
		{"setuptools table", "a/pyproject.toml", "[tool.setuptools.package-dir]\r\n\"\" = \"python\"\r\nmylib = \"custom\"\r\n",
			ManifestHints{PackageDirs: dirs("", "python", "mylib", "custom")}},
		{"setuptools find", "pyproject.toml", "[tool.setuptools.packages.find]\nwhere = [\n  \"python\", # one\n  \"lib\",\n]\nexclude = [\"x\"]\n",
			ManifestHints{Where: []string{"python", "lib"}}},
		{"setuptools find, inline and dotted", "pyproject.toml", "[tool.setuptools]\npackages.find = {where = [\"python\"]}\n",
			ManifestHints{Where: []string{"python"}}},
		{"setuptools packages", "pyproject.toml", "[tool.setuptools]\npackages = [\"a\", \"a.b\"]\n",
			ManifestHints{Packages: []string{"a", "a.b"}}},
		{"poetry", "pyproject.toml", "[tool.poetry]\npackages = [{include = \"pyspark\", from = \"python\"}, {include = \"x/**/*.py\"}]\n",
			ManifestHints{Packages: []string{"python/pyspark", "x"}}},
		{"poetry, a table each", "pyproject.toml", "[[tool.poetry.packages]]\ninclude = \"a\"\nfrom = \"py\"\n[[tool.poetry.packages]]\ninclude = \"b\"\n",
			ManifestHints{Packages: []string{"py/a", "b"}}},
		{"hatch", "pyproject.toml", "[tool.hatch.build.targets.wheel]\npackages = [\"python/pyspark\"]\n",
			ManifestHints{Packages: []string{"python/pyspark"}}},
		{"toml in comments and strings", "pyproject.toml",
			"# [tool.setuptools.package-dir]\n[project]\ndescription = \"\"\"\n[tool.setuptools.package-dir]\nx = \"y\"\n\"\"\"\nname = \"a # b\"\n", ManifestHints{}},
		{"toml past a broken line", "pyproject.toml", "[tool.setuptools]\nbad = [\"x\"\npackage-dir = {\"\" = \"python\"}\n",
			ManifestHints{PackageDirs: dirs("", "python")}},
		{"toml that never closes", "pyproject.toml", "[tool.setuptools]\npackage-dir = {\"\" = \"python\"", ManifestHints{}},

		{"cfg", "setup.cfg", "[metadata]\nname = x\n[options]\npackage_dir =\n    = python\n    # note\n    pkg = lib/pkg\npackages =\n    pkg\n    pkg.sub\n[options.packages.find]\nwhere = python\n",
			ManifestHints{PackageDirs: dirs("", "python", "pkg", "lib/pkg"), Where: []string{"python"}, Packages: []string{"pkg", "pkg.sub"}}},
		{"cfg on one line", "setup.cfg", "[options]\npackage_dir = =src2, a=b\npackages = find:\n",
			ManifestHints{PackageDirs: dirs("", "src2", "a", "b")}},
		{"cfg of another section", "setup.cfg", "where = a\n[flake8]\npackage_dir = = python\n", ManifestHints{}},

		{"setup.py", "setup.py", "from setuptools import setup, find_packages\nsetup(\n    package_dir={\"\": \"python\"},  # here\n    packages=find_packages(exclude=[\"t\"], where='python'),\n)\n",
			ManifestHints{PackageDirs: dirs("", "python"), Where: []string{"python"}}},
		{"setup.py positional", "setup.py", "setup(packages=find_packages(\"python\") + find_namespace_packages(where=\"ns\"))\n",
			ManifestHints{Where: []string{"python", "ns"}}},
		{"setup.py computed", "setup.py", "x = find_packages()\ny = find_packages(here + \"a\")\nz = find_packages(\"a\" + b)\nw = find_packages(f\"a\")\npackage_dir = {\"\": join(\"a\", \"b\")}\n",
			ManifestHints{}},
		{"setup.py in comments and strings", "setup.py", "# find_packages(\"a\")\n\"\"\"\npackage_dir={\"\": \"a\"}\n\"\"\"\ns = 'find_packages(\"a\")'\n", ManifestHints{}},
		{"another file", "requirements.txt", "package_dir={\"\": \"python\"}\n", ManifestHints{}},
		{"too big", "setup.py", "package_dir={\"\": \"python\"}\n" + strings.Repeat("#", maxManifestBytes), ManifestHints{}},
		{"empty", "setup.py", "", ManifestHints{}},
		{"a key path too long", "pyproject.toml", "[tool.setuptools]\npackage-dir = {" + strings.Repeat("k", maxKeyPath) + " = \"a\", b = \"b\"}\n",
			ManifestHints{PackageDirs: dirs("b", "b")}},
		{"a cfg key path too long", "setup.cfg", "[options]\n" + strings.Repeat("k", maxKeyPath) + " = a\npackage_dir = b=b\n",
			ManifestHints{PackageDirs: dirs("b", "b")}},
		{"too deep", "setup.py", "package_dir=" + strings.Repeat("{\"\":", 1000) + "\"a\"" + strings.Repeat("}", 1000), ManifestHints{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ParseManifestHints(c.file, []byte(c.text))
			if !maps.Equal(got.PackageDirs, c.want.PackageDirs) || !slices.Equal(got.Where, c.want.Where) || !slices.Equal(got.Packages, c.want.Packages) {
				t.Errorf("got %+v; want %+v", got, c.want)
			}
			// Cut off anywhere, or begun anywhere, it is still read without a panic.
			if len(c.text) < 1000 {
				for i := range len(c.text) {
					for _, name := range []string{"pyproject.toml", "setup.cfg", "setup.py"} {
						ParseManifestHints(name, []byte(c.text[:i]))
						ParseManifestHints(name, []byte(c.text[i:]))
					}
				}
			}
		})
	}
}

// TestInferWithManifests: a hint says where modules start where the layout
// alone does not, and one no file bears out changes nothing.
func TestInferWithManifests(t *testing.T) {
	const toml = "pyproject.toml"
	lib := []string{toml, "tools/mylib/__init__.py", "tools/mylib/a.py", "tools/run.py"}
	libAtTools := []unitRow{{"tools/mylib", "tools", "mylib", toml}, {"tools/run.py", "tools", "run", toml}}
	cases := []struct {
		name  string
		files []string
		texts map[string]string
		want  []unitRow
	}{
		{"no hint", lib, map[string]string{toml: "[project]\n"}, []unitRow{{"tools", ".", "tools", toml}}},
		{"where", lib, map[string]string{toml: "[tool.setuptools.packages.find]\nwhere = [\"./tools/\"]\n"}, libAtTools},
		{"package-dir of all", lib, map[string]string{toml: "[tool.setuptools]\npackage-dir = {\"\" = \"tools\"}\n"}, libAtTools},
		{"poetry", lib, map[string]string{toml: "[tool.poetry]\npackages = [{include = \"mylib\", from = \"tools\"}]\n"}, libAtTools},
		{"hatch", lib, map[string]string{toml: "[tool.hatch.build.targets.wheel]\npackages = [\"tools/mylib\"]\n"}, libAtTools},
		{"a manifest beside the one that marks the project", append([]string{"setup.py"}, lib...),
			map[string]string{"setup.py": "setup(package_dir={'': 'tools'})"}, libAtTools},
		{"a deep where", []string{toml, "a/b/mylib/__init__.py"},
			map[string]string{toml: "[tool.setuptools.packages.find]\nwhere = [\"a/b\"]\n"}, []unitRow{{"a/b/mylib", "a/b", "mylib", toml}}},
		{"package-dir of one, by its name", lib, map[string]string{toml: "[tool.setuptools.package-dir]\nmylib = \"tools/mylib\"\n"},
			[]unitRow{{"tools", ".", "tools", toml}, {"tools/mylib", "tools", "mylib", toml}}},
		{"package-dir of one, by another, which no unit can say", []string{toml, "custom_root/__init__.py", "custom_root/a.py"},
			map[string]string{toml: "[tool.setuptools.package-dir]\nmylib = \"custom_root\"\n"}, []unitRow{{"custom_root", ".", "custom_root", toml}}},
		{"package-dir of one at the project is no container", []string{toml, "lib/core/__init__.py"},
			map[string]string{toml: "[tool.setuptools.package-dir]\nlib = \"lib\"\n"}, []unitRow{{"lib", ".", "lib", toml}}},
		{"beside a src layout", []string{toml, "custom_root/mylib/__init__.py", "src/pkg/__init__.py"},
			map[string]string{toml: "[tool.setuptools.packages.find]\nwhere = [\"src\", \"custom_root\"]\n"},
			[]unitRow{{"custom_root/mylib", "custom_root", "mylib", toml}, {"src/pkg", "src", "pkg", toml}}},
		{"a namespace package listed is no container", []string{toml, "lib/cloud/__init__.py"},
			map[string]string{toml: "[tool.setuptools]\npackages = [\"lib.cloud\"]\n"}, []unitRow{{"lib", ".", "lib", toml}}},
		{"a subpackage listed leaves its package whole", []string{toml, "pkg/__init__.py", "pkg/sub/__init__.py"},
			map[string]string{toml: "[tool.hatch.build.targets.wheel]\npackages = [\"pkg/sub\"]\n"}, []unitRow{{"pkg", ".", "pkg", toml}}},
		{"no such directory, or one outside", []string{toml, "lib/mylib/__init__.py"},
			map[string]string{toml: "[tool.setuptools.packages.find]\nwhere = [\"gone\", \"../lib\", \"/lib\", \".\", \"l*\", \"\"]\n"},
			[]unitRow{{"lib/mylib", "lib", "mylib", toml}}},
		{"a project's own manifest", []string{"app/setup.cfg", "app/tools/mylib/__init__.py"},
			map[string]string{"app/setup.cfg": "[options]\npackage_dir =\n  = tools\n"}, []unitRow{{"app/tools/mylib", "app/tools", "mylib", "app/setup.cfg"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			manifests := map[string][]byte{}
			for k, v := range c.texts {
				manifests[k] = []byte(v)
			}
			wantUnits(t, Resolver{}.InferWithManifests(c.files, nil, manifests), c.want)
		})
	}
	for _, m := range []map[string][]byte{nil, {toml: nil}} {
		a, b := Resolver{}.InferAmong(sparkFiles(), nil), Resolver{}.InferWithManifests(sparkFiles(), nil, m)
		if !slices.Equal(rows(a.Units), rows(b.Units)) || !slices.Equal(a.Left, b.Left) {
			t.Errorf("with no hint: %+v; InferAmong gives %+v", b, a)
		}
	}
}

// TestDiagnoseUnownedImports: a package enough imports name, no unit owns
// and a directory is named for is warned of, and nothing else is.
func TestDiagnoseUnownedImports(t *testing.T) {
	r := Resolver{Owners: map[string][]string{"owned": {"lib/owned"}}, Modules: map[string]string{"mapped": "lib/mapped"}}
	var imports []string
	for mod, n := range map[string]int{
		"pyspark.sql": 2, "pyspark": 1, "zeta": 3, "alpha": 3, "many.a.b": 5, "few": 2, "owned.a": 9, "mapped": 9,
		".rel": 9, "..rel.x": 9, "": 9, "os": 9, "numpy": 9, "hidden": 9, "cached": 9, "dist": 9,
	} {
		imports = append(imports, slices.Repeat([]string{mod}, n)...)
	}
	dirs := []string{".", "..", "", "../os", "pyspark", "x/y/pyspark", "./python/pyspark/", "zeta/", "a//alpha", "a/many", "a/few", "lib/owned", "lib/mapped",
		"a/rel", ".venv/hidden", "a/__pycache__/cached", "a/dist"}
	hint := func(dir, root, top string) string {
		return `declare a unit with "path": "` + dir + `", "mod_root": "` + root + `", "modules": ["` + top + `"], "lang": "py"`
	}
	want := []UnownedImportWarning{
		{"many", "a/many", 5, hint("a/many", "a", "many")},
		{"alpha", "a/alpha", 3, hint("a/alpha", "a", "alpha")},
		{"pyspark", "python/pyspark", 3, hint("python/pyspark", "python", "pyspark")},
		{"zeta", "zeta", 3, hint("zeta", ".", "zeta")},
	}
	if got := DiagnoseUnownedImports(r, imports, dirs); !slices.Equal(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	slices.Reverse(dirs)
	if got := DiagnoseUnownedImports(r, imports, dirs); !slices.Equal(got, want) {
		t.Errorf("directories reversed: got %+v\nwant %+v", got, want)
	}
	line := `3 unresolved imports of pyspark, which no Python unit owns, though python/pyspark exists: ` + want[2].Hint
	if got := want[2].String(); got != line {
		t.Errorf("String: %q; want %q", got, line)
	}
}
