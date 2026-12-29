package toolchain_test

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	. "github.com/altrace-ai/rashomon/v2/internal/graph/lang/toolchain"
	disk "github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

// The package is an external one, so that one file can hold the resolver to a
// project in memory and to internal/toolchain's own on disk, which imports it.

// memTree is a project held in memory that lists directories as a disk does
// and counts what is read.
type memTree struct {
	files map[string]string
	reads map[string]int
}

func newMem(files map[string]string) *memTree {
	return &memTree{files: files, reads: map[string]int{}}
}

func (m *memTree) Read(rel string) ([]byte, bool) {
	m.reads[rel]++
	b, ok := m.files[rel]
	return []byte(b), ok
}

func (m *memTree) Has(rel string) bool {
	_, ok := m.files[rel]
	return ok
}

func (m *memTree) List(dir string) []string {
	var out []string
	for k := range m.files {
		rest := k
		if dir != "." {
			var ok bool
			if rest, ok = strings.CutPrefix(k, dir+"/"); !ok {
				continue
			}
		}
		name, _, _ := strings.Cut(rest, "/")
		out = append(out, name)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// cappedMemTree also refuses a file by its size, as the disk's Tree does.
type cappedMemTree struct {
	*memTree
	caps map[string]int64
}

func (c *cappedMemTree) ReadCapped(rel string, maxBytes int64) ([]byte, bool) {
	c.caps[rel] = maxBytes
	if b, ok := c.files[rel]; !ok || int64(len(b)) > maxBytes {
		return nil, false
	}
	return c.Read(rel)
}

const site = ".venv/lib/python3.12/site-packages/"

func metadata(name, version string) string {
	return "Metadata-Version: 2.1\nName: " + name + "\nVersion: " + version + "\n\nVersion: 9.9.9\n"
}

func pkgJSON(name, version string) string {
	return `{"name": "` + name + `", "version": "` + version + `"}`
}

// want is what a resolution gives: "" for a name that resolves to nothing.
type want struct {
	pkg, version, raw, source string
	kind                      DepSource
}

func check(t *testing.T, d ResolvedDep, ok bool, asked string, w want) {
	t.Helper()
	if w == (want{}) {
		if ok {
			t.Fatalf("%s = %+v, want nothing", asked, d)
		}
		return
	}
	if !ok {
		t.Fatalf("%s resolved to nothing, want %+v", asked, w)
	}
	if d.ImportName != asked {
		t.Errorf("ImportName = %q, want %q", d.ImportName, asked)
	}
	if got := (want{d.Package, d.Version.String(), d.RawSpec, d.Source, d.Kind}); got != w {
		t.Errorf("%s = %+v, want %+v", asked, got, w)
	}
}

type depCase struct {
	name  string
	files map[string]string
	rel   string
	ask   string
	want  want
}

func runCases(t *testing.T, eco Ecosystem, cases []depCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rel := tc.rel
			if rel == "" {
				rel = "main.src"
			}
			d, ok := ResolvePackage(newMem(tc.files), eco, rel, tc.ask)
			check(t, d, ok, tc.ask, tc.want)
		})
	}
}

func TestDepSourceString(t *testing.T) {
	for s, w := range map[DepSource]string{DepInstalled: "installed", DepLockfile: "lockfile", DepManifest: "manifest", 0: "unknown"} {
		if s.String() != w {
			t.Errorf("%d = %q, want %q", s, s, w)
		}
	}
}

// TestDepPrecedence takes the best source away one at a time.
func TestDepPrecedence(t *testing.T) {
	for _, tc := range []struct {
		eco   Ecosystem
		ask   string
		files map[string]string
		order []want
	}{
		{Python, "requests", map[string]string{
			site + "requests-2.32.3.dist-info/METADATA": metadata("requests", "2.32.3"),
			"uv.lock":        "[[package]]\nname = \"requests\"\nversion = \"2.31.0\"\n",
			"pyproject.toml": "[project]\ndependencies = [\"requests>=2.28\"]\n",
		}, []want{
			{"requests", "2.32.3", "2.32.3", site + "requests-2.32.3.dist-info/METADATA", DepInstalled},
			{"requests", "2.31.0", "2.31.0", "uv.lock", DepLockfile},
			{"requests", "2.28", ">=2.28", "pyproject.toml", DepManifest},
		}},
		{Node, "react", map[string]string{
			"node_modules/react/package.json": pkgJSON("react", "18.3.1"),
			"package-lock.json":               `{"packages": {"node_modules/react": {"version": "18.2.0"}}}`,
			"package.json":                    `{"dependencies": {"react": "^18.1.0"}}`,
		}, []want{
			{"react", "18.3.1", "18.3.1", "node_modules/react/package.json", DepInstalled},
			{"react", "18.2.0", "18.2.0", "package-lock.json", DepLockfile},
			{"react", "18.1.0", "^18.1.0", "package.json", DepManifest},
		}},
	} {
		for _, w := range tc.order {
			// From a subdirectory: a tier is asked all the way up before the next.
			d, ok := ResolvePackage(newMem(tc.files), tc.eco, "src/app/main.src", tc.ask)
			check(t, d, ok, tc.ask, w)
			delete(tc.files, w.source)
		}
		d, ok := ResolvePackage(newMem(tc.files), tc.eco, "main.src", tc.ask)
		check(t, d, ok, tc.ask, want{})
	}
}

func TestDepPythonAliases(t *testing.T) {
	for module, dist := range map[string]string{
		"PIL": "pillow", "cv2": "opencv-python", "yaml": "PyYAML", "bs4": "beautifulsoup4", "sklearn": "scikit-learn",
		"dotenv": "python-dotenv", "genai": "google-genai", "jwt": "PyJWT", "dateutil": "python-dateutil",
		"PIL.Image": "pillow", "google.genai": "google-genai", "yaml.loader": "PyYAML",
	} {
		dir := site + strings.ReplaceAll(dist, "-", "_") + "-4.5.6.dist-info"
		d, ok := ResolvePackage(newMem(map[string]string{dir + "/METADATA": metadata(dist, "4.5.6")}), Python, "a.py", module)
		check(t, d, ok, module, want{dist, "4.5.6", "4.5.6", dir + "/METADATA", DepInstalled})

		d, ok = ResolvePackage(newMem(map[string]string{"requirements.txt": dist + "==1.2.3\n"}), Python, "a.py", module)
		check(t, d, ok, module, want{dist, "1.2.3", "==1.2.3", "requirements.txt", DepLockfile})
	}
}

func TestDepPythonInstalled(t *testing.T) {
	mine := site + "my_dist-1.4.0.dist-info/"
	meta := want{"my-dist", "1.4.0", "1.4.0", mine + "METADATA", DepInstalled}
	yaml := map[string]string{site + "PyYAML-6.0.1.dist-info/METADATA": metadata("PyYAML", "6.0.1")}
	yamlWant := want{"PyYAML", "6.0.1", "6.0.1", site + "PyYAML-6.0.1.dist-info/METADATA", DepInstalled}
	runCases(t, Python, []depCase{
		{"top_level", map[string]string{mine + "METADATA": metadata("my-dist", "1.4.0"), mine + "top_level.txt": "_my_ext\nmy_mod\n"}, "", "my_mod", meta},
		{"top_level submodule", map[string]string{mine + "METADATA": metadata("my-dist", "1.4.0"), mine + "top_level.txt": "my_mod\n"}, "", "my_mod.sub", meta},
		{"RECORD package", map[string]string{mine + "METADATA": metadata("my-dist", "1.4.0"),
			mine + "RECORD": "../../../bin/my,sha256=x,1\nmy_dist-1.4.0.dist-info/RECORD,,\nmy_mod/__init__.py,sha256=x,1\n"}, "", "my_mod", meta},
		{"RECORD module", map[string]string{mine + "METADATA": metadata("my-dist", "1.4.0"), mine + "RECORD": "my_mod.py,sha256=x,1\n"}, "", "my_mod", meta},
		{"RECORD extension", map[string]string{mine + "METADATA": metadata("my-dist", "1.4.0"), mine + "RECORD": "my_mod.cpython-312-darwin.so,sha256=x,1\n"}, "", "my_mod", meta},
		{"a namespace two distributions share", map[string]string{
			mine + "METADATA": metadata("my-dist", "1.4.0"), mine + "RECORD": "ns/a.py,,\nns/b.py,,\n",
			site + "other-2.0.dist-info/METADATA": metadata("other", "2.0"), site + "other-2.0.dist-info/RECORD": "ns/c.py,,\n"}, "", "ns", want{}},
		{"PEP 503 as published", yaml, "", "PyYAML", yamlWant},
		{"PEP 503 lower", yaml, "", "pyyaml", yamlWant},
		{"PEP 503 separators", map[string]string{site + "ruamel.yaml-0.18.6.dist-info/METADATA": metadata("ruamel.yaml", "0.18.6")}, "", "Ruamel__-YAML",
			want{"ruamel.yaml", "0.18.6", "0.18.6", site + "ruamel.yaml-0.18.6.dist-info/METADATA", DepInstalled}},
		{"the newer of two left behind", map[string]string{
			site + "a-1.10.0.dist-info/METADATA": metadata("a", "1.10.0"), site + "a-1.9.0.dist-info/METADATA": metadata("a", "1.9.0")}, "", "a",
			want{"a", "1.10.0", "1.10.0", site + "a-1.10.0.dist-info/METADATA", DepInstalled}},
		{"the interpreter pyvenv.cfg names", map[string]string{
			".venv/pyvenv.cfg":                                         "home = /usr\nversion = 3.9.1\n",
			site + "a-2.dist-info/METADATA":                            metadata("a", "2"),
			".venv/lib/python3.9/site-packages/a-1.dist-info/METADATA": metadata("a", "1")}, "", "a",
			want{"a", "1", "1", ".venv/lib/python3.9/site-packages/a-1.dist-info/METADATA", DepInstalled}},
		{"venv on Windows", map[string]string{"venv/Lib/site-packages/a-1.0.dist-info/METADATA": metadata("a", "1.0")}, "", "a",
			want{"a", "1.0", "1.0", "venv/Lib/site-packages/a-1.0.dist-info/METADATA", DepInstalled}},
		{"a relative import", yaml, "", ".yaml", want{}},
	})
	// py_yaml is py-yaml under PEP 503, which is not PyYAML's name.
	d, ok := ResolvePackage(newMem(map[string]string{"requirements.txt": "py-yaml==1.0\n"}), Python, "a.py", "Py_YAML")
	check(t, d, ok, "Py_YAML", want{"py-yaml", "1.0", "==1.0", "requirements.txt", DepLockfile})
}

func TestDepCompanions(t *testing.T) {
	for pkg, w := range map[string][]string{"boto3": {"botocore"}, "Boto3": {"botocore"}, "botocore": {"urllib3", "jmespath"}, "pydantic": {"pydantic-core"}, "flask": nil} {
		if got := CompanionPackages(Python, pkg); !slices.Equal(got, w) {
			t.Errorf("CompanionPackages(%s) = %v, want %v", pkg, got, w)
		}
	}
	if got := CompanionPackages(Node, "boto3"); got != nil {
		t.Errorf("a Node companion of boto3: %v", got)
	}
	r := NewDepResolver(newMem(map[string]string{
		site + "botocore-1.34.7.dist-info/METADATA": metadata("botocore", "1.34.7"),
		"requirements.txt":                          "urllib3==2.2.1\n",
	}), ".")
	got := r.ResolveCompanions(Python, "boto3")
	if len(got) != 1 {
		t.Fatalf("companions of boto3 = %+v, want botocore alone", got)
	}
	check(t, got[0], true, "botocore", want{"botocore", "1.34.7", "1.34.7", site + "botocore-1.34.7.dist-info/METADATA", DepInstalled})
	// jmespath is stated nowhere, and is left out rather than guessed.
	if got = r.ResolveCompanions(Python, "botocore"); len(got) != 1 || got[0].Package != "urllib3" {
		t.Errorf("companions of botocore = %+v, want urllib3 alone", got)
	}
}

func TestDepPythonLockfiles(t *testing.T) {
	uv := "version = 1\n\n[[package]]\nname = \"other\"\nversion = \"9.0\"\ndependencies = [\n    { name = \"typing-extensions\" },\n]\n\n" +
		"[[package]]\nname = \"typing-extensions\"\nversion = \"4.12.2\"\nsource = { registry = \"https://pypi.org/simple\" }\n"
	two := "[[package]]\nname = \"numpy\"\nversion = \"1.26.4\"\n[[package]]\nname = \"numpy\"\nversion = \"2.0.2\"\n"
	runCases(t, Python, []depCase{
		{"uv.lock", map[string]string{"uv.lock": uv}, "", "typing_extensions", want{"typing-extensions", "4.12.2", "4.12.2", "uv.lock", DepLockfile}},
		{"poetry.lock", map[string]string{"poetry.lock": "[[package]]\nname = \"PyYAML\"\nversion = \"6.0.1\"\n\n[package.extras]\nversion = \"1\"\n"}, "", "yaml",
			want{"PyYAML", "6.0.1", "6.0.1", "poetry.lock", DepLockfile}},
		{"pdm.lock", map[string]string{"pdm.lock": "[[package]]\nname = \"rich\"\nversion = \"13.7.1rc1\"\n"}, "", "rich",
			want{"rich", "13.7.1", "13.7.1rc1", "pdm.lock", DepLockfile}},
		{"uv before poetry", map[string]string{"uv.lock": uv, "poetry.lock": "[[package]]\nname = \"other\"\nversion = \"1.0\"\n"}, "", "other",
			want{"other", "9.0", "9.0", "uv.lock", DepLockfile}},
		{"Pipfile.lock default", map[string]string{"Pipfile.lock": `{"default": {"requests": {"version": "==2.31.0"}}}`}, "", "requests",
			want{"requests", "2.31.0", "==2.31.0", "Pipfile.lock", DepLockfile}},
		{"Pipfile.lock develop", map[string]string{"Pipfile.lock": `{"default": {}, "develop": {"pytest": {"version": "==8.0.0"}}}`}, "", "pytest",
			want{"pytest", "8.0.0", "==8.0.0", "Pipfile.lock", DepLockfile}},
		{"a damaged Pipfile.lock", map[string]string{"Pipfile.lock": `{"default": {"requests": {"version": "==2.31.0"`}, "", "requests", want{}},
		{"two majors", map[string]string{"uv.lock": two}, "", "numpy", want{}},
		{"two majors, one the range admits", map[string]string{"uv.lock": two, "pyproject.toml": "[project]\ndependencies = [\"numpy~=1.24\"]\n"}, "", "numpy",
			want{"numpy", "1.26.4", "1.26.4", "uv.lock", DepLockfile}},
	})
}

func TestDepPythonRequirements(t *testing.T) {
	reqs := map[string]string{
		"requirements.txt": "# requests==1.0\n-r base.txt\nRequests[security,socks] == 2.31.0 ; python_version >= \"3.8\"  # pinned\n" +
			"hashed==1.5.0 \\\n    --hash=sha256:aa\nflask>=2.0,<3\nattrs~=23.1\nold<2.0\nnot!=1.5\nwild==1.2.*\nbare\nurl @ https://x.test/url-1.0.tar.gz\n",
		"requirements-dev.txt": "flask==3.0.1\npytest==8.1.1\n",
	}
	const src = "requirements.txt"
	runCases(t, Python, []depCase{
		{"exact, extras, marker, comment", reqs, "", "requests", want{"Requests", "2.31.0", "== 2.31.0", src, DepLockfile}},
		{"exact with a hash", reqs, "", "hashed", want{"hashed", "1.5.0", "==1.5.0", src, DepLockfile}},
		{"another requirements file", reqs, "", "pytest", want{"pytest", "8.1.1", "==8.1.1", "requirements-dev.txt", DepLockfile}},
		{"compatible", reqs, "", "attrs", want{"attrs", "23.1", "~=23.1", src, DepManifest}},
		{"upper bound", reqs, "", "old", want{"old", "", "<2.0", src, DepManifest}},
		{"exclusion", reqs, "", "not", want{"not", "", "!=1.5", src, DepManifest}},
		{"wildcard", reqs, "", "wild", want{"wild", "1.2", "==1.2.*", src, DepManifest}},
		{"bare", reqs, "", "bare", want{}},
		{"URL", reqs, "", "url", want{}},
		{"range", map[string]string{src: "flask>=2.0,<3\n"}, "", "flask", want{"flask", "2.0", ">=2.0,<3", src, DepManifest}},
	})
}

func TestDepPyproject(t *testing.T) {
	project := map[string]string{"pyproject.toml": `[project]
name = "app"
description = """
dependencies = ["fake==1"]
"""
dependencies = [
    "httpx[http2]>=0.27", # a ] in a comment
    'uvicorn ~= 0.30 ; python_version > "3.8"',
]

[project.optional-dependencies]
dev = ["mypy>=1.8"]

[dependency-groups]
test = [{include-group = "dev"}, "pytest>=8"]
`}
	poetry := map[string]string{"pyproject.toml": `[tool.poetry.dependencies]
python = "^3.10"
Django = "^4.2"
celery = {version = "~5.3", extras = ["redis", "x"]}
local = {path = "../local"}
any = "*"

[tool.poetry.group.dev.dependencies]
black = "24.1.0"

[tool.poetry.dependencies.sentry-sdk]
extras = ["a"]
version = ">=1.40"
`}
	const src = "pyproject.toml"
	runCases(t, Python, []depCase{
		{"array", project, "", "httpx", want{"httpx", "0.27", ">=0.27", src, DepManifest}},
		{"array, literal string and marker", project, "", "uvicorn", want{"uvicorn", "0.30", "~= 0.30", src, DepManifest}},
		{"optional", project, "", "mypy", want{"mypy", "1.8", ">=1.8", src, DepManifest}},
		{"group", project, "", "pytest", want{"pytest", "8", ">=8", src, DepManifest}},
		{"text in a string", project, "", "fake", want{}},
		{"poetry string", poetry, "", "django", want{"Django", "4.2", "^4.2", src, DepManifest}},
		{"poetry inline table", poetry, "", "celery", want{"celery", "5.3", "~5.3", src, DepManifest}},
		{"poetry group", poetry, "", "black", want{"black", "24.1.0", "24.1.0", src, DepManifest}},
		{"poetry table", poetry, "", "sentry_sdk", want{"sentry-sdk", "1.40", ">=1.40", src, DepManifest}},
		{"poetry path", poetry, "", "local", want{}},
		{"poetry any", poetry, "", "any", want{"any", "", "*", src, DepManifest}},
	})
}

func TestDepNodeInstalled(t *testing.T) {
	files := map[string]string{
		"node_modules/lodash/package.json":     pkgJSON("lodash", "4.17.21"),
		"node_modules/@scope/pkg/package.json": pkgJSON("@scope/pkg", "2.0.1"),
		"node_modules/broken/package.json":     `{"version": "1.0.0"`,
		"secret/package.json":                  pkgJSON("secret", "1.0.0"),
	}
	lodash := want{"lodash", "4.17.21", "4.17.21", "node_modules/lodash/package.json", DepInstalled}
	scoped := want{"@scope/pkg", "2.0.1", "2.0.1", "node_modules/@scope/pkg/package.json", DepInstalled}
	runCases(t, Node, []depCase{
		{"plain", files, "", "lodash", lodash},
		{"subpath", files, "", "lodash/fp", lodash},
		{"scoped", files, "", "@scope/pkg", scoped},
		{"scoped subpath", files, "src/a.ts", "@scope/pkg/sub/x", scoped},
		{"scope alone", files, "", "@scope", want{}},
		{"relative", files, "", "./lodash", want{}},
		{"path out of node_modules", files, "", "../secret", want{}},
		{"scoped path out of node_modules", files, "", "@scope/../../secret", want{}},
		{"builtin", files, "", "node:fs", want{}},
		{"damaged", files, "", "broken", want{}},
	})
}

func TestDepNodeLockfiles(t *testing.T) {
	pnpm9 := map[string]string{"pnpm-lock.yaml": `lockfileVersion: '9.0'

importers:

  .:
    dependencies:
      react:
        specifier: ^17.0.0
        version: 17.0.2
  apps/web:
    dependencies:
      '@scope/ui':
        specifier: ^2.0.0
        version: 2.1.0(react@18.2.0(x@1.0.0))
      react:
        specifier: ^18.0.0
        version: 18.2.0
      sibling:
        specifier: workspace:*
        version: link:../sibling

packages:

  react@16.0.0:
    resolution: {integrity: sha512-x}
`}
	legacy := map[string]string{"pnpm-lock.yaml": "lockfileVersion: 5.4\n\nspecifiers:\n  react: ^18.0.0\n\ndependencies:\n  react: 18.2.0_abc\n\npackages:\n\n  /react/18.2.0:\n    dev: false\n"}
	pnpm6 := map[string]string{"pnpm-lock.yaml": "lockfileVersion: '6.0'\n\ndevDependencies:\n  vite:\n    specifier: ^5.0.0\n    version: 5.1.4(@types/node@20.0.0)\n"}
	npm3 := map[string]string{"package-lock.json": `{"lockfileVersion": 3, "packages": {"": {"name": "x"},
		"node_modules/react": {"version": "17.0.2"}, "apps/web/node_modules/react": {"version": "18.2.0"}, "node_modules/@scope/pkg": {"version": "1.2.3"}}}`}
	npm1 := map[string]string{"package-lock.json": `{"lockfileVersion": 1, "dependencies": {"react": {"version": "16.14.0"}}}`}
	yarn1 := map[string]string{"yarn.lock": "# yarn lockfile v1\n\n\n\"@scope/name@^1.0.0\", \"@scope/name@^1.1.0\":\n  version \"1.2.3\"\n  dependencies:\n    react \"^18\"\n\nreact-dom@^17:\n  version \"17.0.2\"\n\nreact@^18:\n  version \"18.2.0\"\n"}
	berry := map[string]string{"yarn.lock": "__metadata:\n  version: 8\n\n\"@scope/name@npm:^1.0.0\":\n  version: 1.2.3\n  resolution: \"@scope/name@npm:1.2.3\"\n\n\"app@workspace:.\":\n  version: 0.0.0-use.local\n"}
	yarn2 := "react@^17:\n  version \"17.0.2\"\n\nreact@^18:\n  version \"18.2.0\"\n"
	bun := map[string]string{"bun.lock": "{\n  \"workspaces\": {\"\": {\"dependencies\": {\"react\": \"^18\"}}},\n  \"packages\": {\n    \"react\": [\"react@18.3.1\", \"\", {}],\n    \"@s/p\": [\"@s/p@1.0.4\", \"\", {}],\n  }\n}\n"}
	runCases(t, Node, []depCase{
		{"pnpm 9, the root's importer", pnpm9, "a.js", "react", want{"react", "17.0.2", "17.0.2", "pnpm-lock.yaml", DepLockfile}},
		{"pnpm 9, a member's importer", pnpm9, "apps/web/src/a.js", "react", want{"react", "18.2.0", "18.2.0", "pnpm-lock.yaml", DepLockfile}},
		{"pnpm 9, peer suffix", pnpm9, "apps/web/a.js", "@scope/ui", want{"@scope/ui", "2.1.0", "2.1.0(react@18.2.0(x@1.0.0))", "pnpm-lock.yaml", DepLockfile}},
		{"pnpm 9, a link", pnpm9, "apps/web/a.js", "sibling", want{}},
		{"pnpm 6", pnpm6, "", "vite", want{"vite", "5.1.4", "5.1.4(@types/node@20.0.0)", "pnpm-lock.yaml", DepLockfile}},
		{"pnpm legacy", legacy, "", "react", want{"react", "18.2.0", "18.2.0_abc", "pnpm-lock.yaml", DepLockfile}},
		{"npm 3", npm3, "", "react", want{"react", "17.0.2", "17.0.2", "package-lock.json", DepLockfile}},
		{"npm 3, nested in a member", npm3, "apps/web/src/a.js", "react", want{"react", "18.2.0", "18.2.0", "package-lock.json", DepLockfile}},
		{"npm 3, scoped", npm3, "", "@scope/pkg/x", want{"@scope/pkg", "1.2.3", "1.2.3", "package-lock.json", DepLockfile}},
		{"npm 1", npm1, "", "react", want{"react", "16.14.0", "16.14.0", "package-lock.json", DepLockfile}},
		{"yarn 1", yarn1, "", "react", want{"react", "18.2.0", "18.2.0", "yarn.lock", DepLockfile}},
		{"yarn 1, scoped", yarn1, "", "@scope/name", want{"@scope/name", "1.2.3", "1.2.3", "yarn.lock", DepLockfile}},
		{"yarn berry", berry, "", "@scope/name", want{"@scope/name", "1.2.3", "1.2.3", "yarn.lock", DepLockfile}},
		{"yarn berry, the workspace itself", berry, "", "app", want{}},
		{"yarn, two majors", map[string]string{"yarn.lock": yarn2}, "", "react", want{}},
		{"yarn, two majors, one the range admits", map[string]string{"yarn.lock": yarn2, "package.json": `{"dependencies": {"react": "^17.0.0"}}`}, "", "react",
			want{"react", "17.0.2", "17.0.2", "yarn.lock", DepLockfile}},
		{"bun", bun, "", "react", want{"react", "18.3.1", "18.3.1", "bun.lock", DepLockfile}},
		{"bun, scoped", bun, "", "@s/p", want{"@s/p", "1.0.4", "1.0.4", "bun.lock", DepLockfile}},
	})
}

func TestDepPackageJSON(t *testing.T) {
	files := map[string]string{"package.json": `{"peerDependencies": {"react": ">=16", "p": "1.x"}, "devDependencies": {"react": "~18.1.0", "d": "^3.4"},
		"dependencies": {"react": "^18.2.0", "alias": "npm:@real/pkg@^5.1.0", "ws": "workspace:^2.0.0", "git": "git+https://x.test/r.git", "any": "*"}, "optionalDependencies": {"o": "7.0.0"}}`}
	const src = "package.json"
	runCases(t, Node, []depCase{
		{"dependencies first", files, "", "react", want{"react", "18.2.0", "^18.2.0", src, DepManifest}},
		{"dev", files, "", "d", want{"d", "3.4", "^3.4", src, DepManifest}},
		{"peer", files, "", "p", want{"p", "1", "1.x", src, DepManifest}},
		{"optional", files, "", "o", want{"o", "7.0.0", "7.0.0", src, DepManifest}},
		{"alias", files, "", "alias", want{"alias", "5.1.0", "npm:@real/pkg@^5.1.0", src, DepManifest}},
		{"workspace", files, "", "ws", want{"ws", "2.0.0", "workspace:^2.0.0", src, DepManifest}},
		{"no version", files, "", "git", want{"git", "", "git+https://x.test/r.git", src, DepManifest}},
		{"any", files, "", "any", want{"any", "", "*", src, DepManifest}},
	})
}

func TestDepRust(t *testing.T) {
	lock := "version = 3\n\n[[package]]\nname = \"serde\"\nversion = \"1.0.197\"\ndependencies = [\n \"syn 2.0.52\",\n]\n\n" +
		"[[package]]\nname = \"syn\"\nversion = \"1.0.109\"\n\n[[package]]\nname = \"syn\"\nversion = \"2.0.52\"\n\n[[package]]\nname = \"tokio-util\"\nversion = \"0.7.10\"\n"
	toml := map[string]string{
		"Cargo.toml": "[workspace.dependencies]\nshared = \"0.4\"\n",
		"crates/a/Cargo.toml": "[package]\nname = \"a\"\nversion = \"9.9.9\"\n\n[dependencies]\nserde = { version = \"1.0\", features = [\"derive\", \"rc\"] } # x\nanyhow = \"1.0.75\"\nshared = { workspace = true }\n" +
			"\n[dependencies.tokio]\nfeatures = [\"full\"]\nversion = \"1.36\"\n\n[dev-dependencies]\ncriterion = \"0.5\"\n\n[build-dependencies]\ncc = \"1\"\n\n[target.'cfg(unix)'.dependencies]\nnix = \"0.28\"\n",
	}
	const src = "crates/a/Cargo.toml"
	runCases(t, Rust, []depCase{
		{"lock", map[string]string{"Cargo.lock": lock}, "", "serde::de::Error", want{"serde", "1.0.197", "1.0.197", "Cargo.lock", DepLockfile}},
		{"lock, as code names it", map[string]string{"Cargo.lock": lock}, "", "tokio_util", want{"tokio-util", "0.7.10", "0.7.10", "Cargo.lock", DepLockfile}},
		{"lock, two majors", map[string]string{"Cargo.lock": lock}, "", "syn", want{}},
		{"lock, two majors, one declared", map[string]string{"Cargo.lock": lock, "Cargo.toml": "[dependencies]\nsyn = \"2\"\n"}, "", "syn",
			want{"syn", "2.0.52", "2.0.52", "Cargo.lock", DepLockfile}},
		{"string", toml, "crates/a/src/lib.rs", "anyhow", want{"anyhow", "1.0.75", "1.0.75", src, DepManifest}},
		{"inline table", toml, "crates/a/src/lib.rs", "serde", want{"serde", "1.0", "1.0", src, DepManifest}},
		{"table", toml, "crates/a/src/lib.rs", "tokio", want{"tokio", "1.36", "1.36", src, DepManifest}},
		{"dev", toml, "crates/a/src/lib.rs", "criterion", want{"criterion", "0.5", "0.5", src, DepManifest}},
		{"build", toml, "crates/a/src/lib.rs", "cc", want{"cc", "1", "1", src, DepManifest}},
		{"target", toml, "crates/a/src/lib.rs", "nix", want{"nix", "0.28", "0.28", src, DepManifest}},
		{"workspace", toml, "crates/a/src/lib.rs", "shared", want{"shared", "0.4", "0.4", "Cargo.toml", DepManifest}},
	})
}

func TestDepGoMod(t *testing.T) {
	files := map[string]string{"go.mod": `module example.com/app // the module

go 1.22

require example.com/single v0.3.1

require (
	github.com/foo/bar v1.9.0
	github.com/foo/bar/v2 v2.4.0 // indirect
	github.com/foo/bar/v2/nested v2.0.1
	golang.org/x/net v0.0.0-20240101000000-abcdefabcdef
	// github.com/commented/out v1.0.0
)

replace (
	github.com/replaced/only v1.0.0 => ../only
)

exclude github.com/excluded/only v1.0.0
`,
		"tools/go.mod": "module example.com/tools\n"}
	runCases(t, Go, []depCase{
		{"single line", files, "", "example.com/single", want{"example.com/single", "0.3.1", "v0.3.1", "go.mod", DepManifest}},
		{"block, indirect", files, "", "github.com/foo/bar/v2", want{"github.com/foo/bar/v2", "2.4.0", "v2.4.0", "go.mod", DepManifest}},
		{"package of a module", files, "cmd/a/main.go", "github.com/foo/bar/v2/subpkg", want{"github.com/foo/bar/v2", "2.4.0", "v2.4.0", "go.mod", DepManifest}},
		{"longest prefix", files, "", "github.com/foo/bar/v2/nested/x", want{"github.com/foo/bar/v2/nested", "2.0.1", "v2.0.1", "go.mod", DepManifest}},
		{"another major", files, "", "github.com/foo/bar/v3/x", want{}},
		{"no path boundary", files, "", "github.com/foo/barn", want{}},
		{"pseudo-version", files, "", "golang.org/x/net/html", want{"golang.org/x/net", "0.0.0", "v0.0.0-20240101000000-abcdefabcdef", "go.mod", DepManifest}},
		{"comment", files, "", "github.com/commented/out", want{}},
		{"replace", files, "", "github.com/replaced/only", want{}},
		{"exclude", files, "", "github.com/excluded/only", want{}},
		{"the standard library", files, "", "net/http", want{}},
		{"another module's go.mod", files, "tools/main.go", "example.com/single", want{}},
	})
}

func TestDepPom(t *testing.T) {
	dep := func(group, artifact, version string) string {
		if version != "" {
			version = "<version>" + version + "</version>"
		}
		return "<dependency><groupId>" + group + "</groupId>\n<artifactId>" + artifact + "</artifactId>" + version +
			"<exclusions><exclusion><groupId>x</groupId><artifactId>excluded</artifactId></exclusion></exclusions></dependency>\n"
	}
	files := map[string]string{
		"pom.xml": `<?xml version="1.0"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <parent><groupId>org.up</groupId><artifactId>up-parent</artifactId><version>7.1.0</version></parent>
  <artifactId>app</artifactId>
  <!-- <dependency><artifactId>commented</artifactId><version>1.0</version></dependency> -->
  <properties>
    <base.version>3.2.5</base.version>
    <spring.boot.version>${base.version}</spring.boot.version>
    <a>${b}</a><b>${a}</b><self>${self}</self>
    <c0>${c1}${c1}</c0><c1>${c2}${c2}</c1><c2>${c3}${c3}</c2><c3>${c4}${c4}</c3><c4>${c5}${c5}</c4><c5>${c6}${c6}</c5><c6>1</c6>
  </properties>
  <dependencyManagement><dependencies>` + dep("org.m", "managed", "4.5.6") + dep("org.m", "direct", "0.1") + `</dependencies></dependencyManagement>
  <dependencies>` + dep("org.d", "direct", "1.2.3") + dep("org.m", "managed", "") + dep("org.s", "boot", "${spring.boot.version}") +
			dep("org.c", "cyclic", "${a}") + dep("org.c", "selfish", "${self}") + dep("org.c", "unknown", "${nope}") + dep("org.c", "wide", "${c0}") +
			dep("${project.groupId}", "sibling", "${project.version}") + dep("org.r", "ranged", "[1.4,2.0)") + dep("org.q", "suffixed", "${base.version}.RELEASE") + `</dependencies>
  <build><plugins><plugin><dependencies>` + dep("org.p", "plugged", "1.0") + `</dependencies></plugin></plugins></build>
</project>`,
		"child/pom.xml": `<project><properties><base.version>3.3.0</base.version></properties><dependencies>` +
			dep("org.m", "managed", "") + dep("org.s", "boot", "${spring.boot.version}") + `</dependencies></project>`,
		"open/pom.xml": "<project><properties><a><a><a><dependencies><dependency><artifactId>cut</artifactId><version>1.0",
	}
	const src = "pom.xml"
	cases := []depCase{
		{"direct", files, "", "direct", want{"org.d:direct", "1.2.3", "1.2.3", src, DepManifest}},
		{"by group", files, "", "org.m:direct", want{"org.m:direct", "0.1", "0.1", src, DepManifest}},
		{"wrong group", files, "", "org.x:direct", want{}},
		{"case", files, "", "Direct", want{}},
		{"managed", files, "", "managed", want{"org.m:managed", "4.5.6", "4.5.6", src, DepManifest}},
		{"chained property", files, "", "org.s:boot", want{"org.s:boot", "3.2.5", "3.2.5", src, DepManifest}},
		{"property and text", files, "", "suffixed", want{"org.q:suffixed", "3.2.5", "3.2.5.RELEASE", src, DepManifest}},
		{"cycle", files, "", "cyclic", want{}},
		{"self", files, "", "selfish", want{}},
		{"unknown property", files, "", "unknown", want{}},
		{"too many references", files, "", "wide", want{}},
		{"project.version of the parent", files, "", "sibling", want{"org.up:sibling", "7.1.0", "7.1.0", src, DepManifest}},
		{"parent", files, "", "up-parent", want{"org.up:up-parent", "7.1.0", "7.1.0", src, DepManifest}},
		{"range", files, "", "ranged", want{"org.r:ranged", "1.4", "[1.4,2.0)", src, DepManifest}},
		{"exclusion", files, "", "excluded", want{}},
		{"comment", files, "", "commented", want{}},
		{"plugin's", files, "", "plugged", want{}},
		{"managed above", files, "child/src/A.java", "managed", want{"org.m:managed", "4.5.6", "4.5.6", src, DepManifest}},
		{"a module's property over its parent's", files, "child/src/A.java", "boot", want{"org.s:boot", "3.3.0", "3.3.0", "child/pom.xml", DepManifest}},
		{"cut short", files, "open/A.java", "cut", want{}},
	}
	runCases(t, Java, cases)
	runCases(t, Kotlin, cases[:1])
}

func TestDepMonorepo(t *testing.T) {
	runCases(t, Python, []depCase{
		{"a child's lockfile over the root's manifest", map[string]string{
			"svc/uv.lock":    "[[package]]\nname = \"flask\"\nversion = \"3.0.1\"\n",
			"pyproject.toml": "[project]\ndependencies = [\"flask>=2\"]\n"}, "svc/app/a.py", "flask", want{"flask", "3.0.1", "3.0.1", "svc/uv.lock", DepLockfile}},
		{"a child's lockfile over the root's", map[string]string{
			"svc/uv.lock": "[[package]]\nname = \"flask\"\nversion = \"3.0.1\"\n",
			"uv.lock":     "[[package]]\nname = \"flask\"\nversion = \"2.0.0\"\n"}, "svc/app/a.py", "flask", want{"flask", "3.0.1", "3.0.1", "svc/uv.lock", DepLockfile}},
		{"the root's lockfile over a child's range", map[string]string{
			"svc/pyproject.toml": "[project]\ndependencies = [\"flask>=2\"]\n",
			"uv.lock":            "[[package]]\nname = \"flask\"\nversion = \"2.3.3\"\n"}, "svc/app/a.py", "flask", want{"flask", "2.3.3", "2.3.3", "uv.lock", DepLockfile}},
		{"a version above over a bare exclusion", map[string]string{
			"svc/requirements.txt": "flask<3\n", "requirements.txt": "flask>=2.1\n"}, "svc/a.py", "flask", want{"flask", "2.1", ">=2.1", "requirements.txt", DepManifest}},
		{"above the climb", map[string]string{"requirements.txt": "flask==2.1\n"}, strings.Repeat("d/", 20) + "a.py", "flask", want{}},
	})
}

// TestDepNearestProject holds what is above a project to what that project
// itself states.
func TestDepNearestProject(t *testing.T) {
	const above = site + "pydantic-2.9.0.dist-info/METADATA"
	lock := func(name, version string) string {
		return "[[package]]\nname = \"" + name + "\"\nversion = \"" + version + "\"\n"
	}
	two := lock("flask", "1.1.4") + lock("flask", "3.0.1")
	runCases(t, Python, []depCase{
		{"a child's lockfile over the root's environment", map[string]string{
			above: metadata("pydantic", "2.9.0"), "services/api/poetry.lock": lock("pydantic", "1.10.12")}, "services/api/app/a.py", "pydantic",
			want{"pydantic", "1.10.12", "1.10.12", "services/api/poetry.lock", DepLockfile}},
		{"a child's requirements over the root's environment", map[string]string{
			above: metadata("pydantic", "2.9.0"), "svc/requirements-dev.txt": "pydantic>=1.10,<2\n"}, "svc/a.py", "pydantic",
			want{"pydantic", "1.10", ">=1.10,<2", "svc/requirements-dev.txt", DepManifest}},
		{"a child's environment without the package", map[string]string{
			above: metadata("pydantic", "2.9.0"), "svc/" + site + "pip-24.0.dist-info/METADATA": metadata("pip", "24.0")}, "svc/a.py", "pydantic", want{}},
		{"a child with a manifest alone", map[string]string{
			above: metadata("pydantic", "2.9.0"), "svc/pyproject.toml": "[project]\ndependencies = [\"pydantic>=2\"]\n"}, "svc/a.py", "pydantic",
			want{"pydantic", "2.9.0", "2.9.0", above, DepInstalled}},
		{"a pin above that a child's range excludes", map[string]string{
			"svc/requirements.txt": "flask>=3.0\n", "requirements.txt": "flask==1.1.4\n"}, "svc/a.py", "flask",
			want{"flask", "3.0", ">=3.0", "svc/requirements.txt", DepManifest}},
		{"a lockfile of two majors ends the climb", map[string]string{
			"svc/uv.lock": two, "uv.lock": lock("flask", "2.0.0")}, "svc/a.py", "flask", want{}},
		{"a lockfile without the package does not", map[string]string{
			"svc/uv.lock": lock("other", "1.0"), "uv.lock": lock("flask", "2.0.0")}, "svc/a.py", "flask",
			want{"flask", "2.0.0", "2.0.0", "uv.lock", DepLockfile}},
	})
	runCases(t, Node, []depCase{
		{"Node's own resolution is by node_modules alone", map[string]string{
			"node_modules/a/package.json": pkgJSON("a", "2.0.0"), "svc/package-lock.json": `{"packages": {"node_modules/a": {"version": "1.0.0"}}}`}, "svc/a.js", "a",
			want{"a", "2.0.0", "2.0.0", "node_modules/a/package.json", DepInstalled}},
	})
}

// TestDepLockAdmitted puts a lockfile above a manifest's range.
func TestDepLockAdmitted(t *testing.T) {
	for _, tc := range []struct {
		eco          Ecosystem
		spec, locked string
		admitted     bool
	}{
		{Python, "<3", "3.0.1", false}, {Python, "<3", "2.9", true},
		{Python, "<=3", "3.1", false}, {Python, ">3", "3.1", true}, {Python, ">3.0", "3.0.0", false},
		{Python, ">=2.0,<3", "1.9", false}, {Python, ">= 2.0, < 3", "2.5", true},
		{Python, "!=2.5", "2.5.0", false}, {Python, "!=2.5", "2.6", true},
		{Python, "==2.*", "2.6", true}, {Python, "==2.*", "3.0", false},
		{Python, "~=1.4", "1.9", true}, {Python, "~=1.4", "2.0", false}, {Python, "~=1.4.2", "1.5.0", false}, {Python, "~=1.4.2", "1.4.1", false},
		{Node, "^18.1.0", "18.3.0", true}, {Node, "^18.1.0", "17.0.2", false}, {Node, "^0.2.1", "0.3.0", false},
		{Node, "~1.2.3", "1.2.9", true}, {Node, "~1.2.3", "1.3.0", false}, {Node, "~1", "1.9.0", true},
		{Node, "^16 || ^18", "18.3.0", true}, {Node, "^16 || ^18", "17.0.2", false},
		{Node, "1.2 - 2.3", "2.3.4", true}, {Node, "1.2 - 2.3", "2.4.0", false}, {Node, "<=3", "3.1.0", true},
		{Node, "1.x", "1.4.0", true}, {Node, "1.2.3", "1.2.4", false}, {Node, "*", "9.0.0", true}, {Node, "latest", "9.0.0", true},
		{Node, "workspace:^2.0.0", "1.0.0", false}, {Node, "npm:@real/pkg@^5.1.0", "4.0.0", false}, {Node, "npm:@real/pkg@^5.1.0", "5.2.0", true},
		{Node, "git+https://x.test/r.git?v=1", "9.0.0", true},
		{Rust, "1.0", "1.4.0", true}, {Rust, "1.0", "2.0.0", false}, {Rust, "=1.0.1", "1.0.2", false}, {Rust, "1.*", "1.4.0", true},
	} {
		files := map[string]string{}
		lock := "[[package]]\nname = \"a\"\nversion = \"" + tc.locked + "\"\n"
		switch tc.eco {
		case Python:
			files["svc/pyproject.toml"], files["uv.lock"] = "[project]\ndependencies = [\"a "+tc.spec+"\"]\n", lock
		case Rust:
			files["svc/Cargo.toml"], files["Cargo.lock"] = "[dependencies]\na = \""+tc.spec+"\"\n", lock
		default:
			files["svc/package.json"] = `{"dependencies": {"a": "` + tc.spec + `"}}`
			files["package-lock.json"] = `{"packages": {"node_modules/a": {"version": "` + tc.locked + `"}}}`
		}
		d, ok := ResolvePackage(newMem(files), tc.eco, "svc/x", "a")
		if !ok || (d.Kind == DepLockfile) != tc.admitted {
			t.Errorf("%v %q with %s locked above = %+v (%v), admitted want %v", tc.eco, tc.spec, tc.locked, d, ok, tc.admitted)
		}
	}
}

// TestDepDottedImport asks for submodules whose path is another package's name.
func TestDepDottedImport(t *testing.T) {
	const flask, testing = site + "Flask-2.3.0.dist-info/", site + "Flask_Testing-0.10.0.dist-info/"
	const storage = site + "google_cloud_storage-2.14.0.dist-info/"
	both := map[string]string{
		flask + "METADATA": metadata("Flask", "2.3.0"), flask + "top_level.txt": "flask\n",
		testing + "METADATA": metadata("Flask-Testing", "0.10.0"), testing + "top_level.txt": "flask_testing\n",
	}
	alone := map[string]string{testing + "METADATA": both[testing+"METADATA"], testing + "top_level.txt": "flask_testing\n"}
	google := map[string]string{
		storage + "METADATA": metadata("google-cloud-storage", "2.14.0"), storage + "RECORD": "google/cloud/storage/__init__.py,,\n",
		site + "google_auth-2.0.dist-info/METADATA": metadata("google-auth", "2.0"), site + "google_auth-2.0.dist-info/RECORD": "google/auth/__init__.py,,\n",
		site + "google_genai-1.5.0.dist-info/METADATA": metadata("google-genai", "1.5.0"), site + "google_genai-1.5.0.dist-info/RECORD": "google/genai/__init__.py,,\n",
	}
	runCases(t, Python, []depCase{
		{"the top level's own package", both, "", "flask.testing", want{"Flask", "2.3.0", "2.3.0", flask + "METADATA", DepInstalled}},
		{"the other by its own module", both, "", "flask_testing", want{"Flask-Testing", "0.10.0", "0.10.0", testing + "METADATA", DepInstalled}},
		{"the other alone, which holds no flask", alone, "", "flask.testing", want{}},
		{"a namespace's package", google, "", "google.cloud.storage", want{"google-cloud-storage", "2.14.0", "2.14.0", storage + "METADATA", DepInstalled}},
		{"a known one", google, "", "google.genai.types", want{"google-genai", "1.5.0", "1.5.0", site + "google_genai-1.5.0.dist-info/METADATA", DepInstalled}},
		{"a range for the package over a pin of the other", map[string]string{"requirements.txt": "flask>=2.0\nFlask-Testing==0.8.1\n"}, "", "flask.testing",
			want{"flask", "2.0", ">=2.0", "requirements.txt", DepManifest}},
		{"a namespace's package, pinned", map[string]string{"requirements.txt": "google-cloud-storage==2.14.0\n"}, "", "google.cloud.storage",
			want{"google-cloud-storage", "2.14.0", "==2.14.0", "requirements.txt", DepLockfile}},
	})
}

// TestDepDottedGuess asks for submodules of a package that is Python's own, or
// that a manifest names without a version: neither is the one named for the
// whole path, though a lockfile holds that.
func TestDepDottedGuess(t *testing.T) {
	lock := func(name, version string) string {
		return "[[package]]\nname = \"" + name + "\"\nversion = \"" + version + "\"\n"
	}
	const backport = site + "importlib_metadata-6.0.0.dist-info/"
	testing := lock("Flask-Testing", "0.10.1")
	cases := []depCase{
		{"the standard library, a backport locked", map[string]string{"uv.lock": lock("importlib-metadata", "6.0.0")}, "", "importlib.metadata", want{}},
		{"the standard library, a backport pinned", map[string]string{"requirements.txt": "importlib-metadata==6.0.0\n"}, "", "importlib.metadata", want{}},
		{"the standard library, a backport installed", map[string]string{"requirements.txt": "importlib-metadata==6.0.0\n",
			backport + "METADATA": metadata("importlib-metadata", "6.0.0"), backport + "top_level.txt": "importlib_metadata\n"}, "", "importlib.metadata", want{}},
		{"the backport by its own module", map[string]string{"uv.lock": lock("importlib-metadata", "6.0.0")}, "", "importlib_metadata",
			want{"importlib-metadata", "6.0.0", "6.0.0", "uv.lock", DepLockfile}},
		{"a known one, pinned", map[string]string{"requirements.txt": "google-genai==1.2.0\n"}, "", "google.genai",
			want{"google-genai", "1.2.0", "==1.2.0", "requirements.txt", DepLockfile}},
		{"a known one, bare and locked", map[string]string{"requirements.txt": "google-genai\n", "uv.lock": lock("google-genai", "1.2.0")}, "", "google.genai",
			want{"google-genai", "1.2.0", "1.2.0", "uv.lock", DepLockfile}},
		{"another package bare", map[string]string{"requirements.txt": "-r flask.txt\n-flask\nflask-login\n", "uv.lock": testing}, "", "flask.testing",
			want{"Flask-Testing", "0.10.1", "0.10.1", "uv.lock", DepLockfile}},
		{"a quoted name that only starts alike", map[string]string{"pyproject.toml": "[tool.poetry.dependencies]\n\"flask.x\" = {path = \"x\"}\n", "uv.lock": testing}, "", "flask.testing",
			want{"Flask-Testing", "0.10.1", "0.10.1", "uv.lock", DepLockfile}},
	}
	for file, bodies := range map[string][]string{
		"requirements.txt":     {"flask\n", "Flask[async] ; python_version > \"3.8\" # x\n", "flask @ https://x.test/f.tar.gz\n"},
		"requirements-dev.txt": {"flask\n"},
		"pyproject.toml": {
			"[project]\ndependencies = [\"rich>=1\", \"Flask\"]\n", "[project.optional-dependencies]\nweb = [\"flask\"]\n", "[dependency-groups]\nweb = [\"flask\"]\n",
			"[tool.poetry.dependencies]\nflask = {path = \"../flask\"}\n", "[tool.poetry.dependencies]\n\"flask\" = {path = \"../flask\"}\n",
			"[tool.poetry.group.dev.dependencies]\nflask.git = \"https://x.test/f.git\"\n", "[tool.poetry.dependencies.flask]\npath = \"../flask\"\n",
		},
	} {
		for _, body := range bodies {
			cases = append(cases,
				depCase{"beside: " + body, map[string]string{file: body, "uv.lock": testing}, "", "flask.testing", want{}},
				depCase{"above: " + body, map[string]string{file: body, "svc/uv.lock": testing}, "svc/a.py", "flask.testing", want{}})
		}
	}
	cases = append(cases, depCase{"bare beside the pin", map[string]string{"requirements.txt": "flask\nFlask-Testing==0.10.1\n"}, "", "flask.testing", want{}})
	runCases(t, Python, cases)
}

// TestDepModulesIncomplete leaves a claim to a module unread: the claims that
// were read then prove nothing.
func TestDepModulesIncomplete(t *testing.T) {
	const a, b = site + "a-1.0.dist-info/", site + "b-1.0.dist-info/"
	for name, extra := range map[string]map[string]string{
		"RECORD over its bound":        {b + "RECORD": "ns/b.py,,\n" + strings.Repeat("x", 2<<20)},
		"top_level.txt over its bound": {b + "top_level.txt": "ns\n" + strings.Repeat("x", 2<<20)},
		"too many distributions":       nil,
	} {
		files := map[string]string{a + "METADATA": metadata("a", "1.0"), a + "RECORD": "ns/a.py,,\n"}
		if d, ok := ResolvePackage(newMem(files), Python, "x.py", "ns"); !ok || d.Package != "a" {
			t.Fatalf("ns = %+v (%v), want a", d, ok)
		}
		for k, v := range extra {
			files[k] = v
		}
		if extra == nil {
			for i := range 1024 {
				files[site+"p"+strings.Repeat("p", i)+"-1.dist-info/METADATA"] = ""
			}
		}
		if d, ok := ResolvePackage(newMem(files), Python, "x.py", "ns"); ok {
			t.Errorf("%s: ns = %+v, want nothing", name, d)
		}
	}
}

func TestDepYarnBlankLines(t *testing.T) {
	files := map[string]string{"yarn.lock": "\n\r\n# yarn lockfile v1\n\n \na@^1:\n# a note\n\n  version \"1.2.3\"\n\n\t\n\nb@^2:\n  version \"2.0.0\"\n\n"}
	runCases(t, Node, []depCase{
		{"first", files, "", "a", want{"a", "1.2.3", "1.2.3", "yarn.lock", DepLockfile}},
		{"second", files, "", "b", want{"b", "2.0.0", "2.0.0", "yarn.lock", DepLockfile}},
	})
}

// TestDepBunLockLinear reads lockfiles made to be scanned to their end for
// each match, which takes minutes where the reader is quadratic.
func TestDepBunLockLinear(t *testing.T) {
	for _, unit := range []string{`"x":[1,`, "\"x\":[1,\n", `"x":["`, `"x":["1",`} {
		body := strings.Repeat(unit, 512<<10/len(unit))
		start := time.Now()
		if d, ok := ResolvePackage(newMem(map[string]string{"bun.lock": body}), Node, "a.js", "x"); ok {
			t.Errorf("%q = %+v, want nothing", unit, d)
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("%q took %v", unit, took)
		}
	}
}

// TestDepTomlTableLinear puts many keys under a table of a long name, which
// takes minutes where the name is scanned again for each key.
func TestDepTomlTableLinear(t *testing.T) {
	long := strings.Repeat("a", 1<<20)
	for _, tc := range []struct {
		eco        Ecosystem
		file, open string
	}{
		{Rust, "Cargo.toml", "[" + long + "]\n"},
		{Rust, "Cargo.toml", "[target." + long + "]\n"},
		{Python, "pyproject.toml", "[" + long + "]\n"},
	} {
		body := tc.open + strings.Repeat("a = \"1.0\"\n", 90_000)
		start := time.Now()
		if d, ok := ResolvePackage(newMem(map[string]string{tc.file: body}), tc.eco, "x", "a.b"); ok {
			t.Errorf("%s %.9s = %+v, want nothing", tc.file, tc.open, d)
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("%s %.9s took %v", tc.file, tc.open, took)
		}
	}
	// The keys of such a table are no other's, and the next table is read.
	over := "[dependencies]\n[target." + strings.Repeat("a", 512) + ".dependencies]\nlost = \"1.0\"\n[dependencies]\nkept = \"2.0\"\n"
	runCases(t, Rust, []depCase{
		{"under the long name", map[string]string{"Cargo.toml": over}, "", "lost", want{}},
		{"after it", map[string]string{"Cargo.toml": over}, "", "kept", want{"kept", "2.0", "2.0", "Cargo.toml", DepManifest}},
	})
}

func TestDepGoReplace(t *testing.T) {
	files := map[string]string{"go.mod": `module example.com/app

require (
	k8s.io/client-go v0.0.0
	example.com/fork v1.2.0
	example.com/pinned v1.0.0
	example.com/other v1.1.0
	example.com/local v0.0.0
	example.com/up v0.0.0
	example.com/abs v1.0.0
)

replace k8s.io/client-go => k8s.io/client-go v0.28.4 // staging

replace example.com/local => ./third_party/local

replace (
	example.com/fork => github.com/me/fork v1.3.1
	example.com/pinned v1.0.0 => example.com/pinned v1.0.5
	example.com/pinned => ../pinned
	example.com/other v1.0.0 => ../other
	example.com/up v0.0.0 => ../up
	example.com/abs => /abs
)
`}
	runCases(t, Go, []depCase{
		{"a version", files, "", "k8s.io/client-go/rest", want{"k8s.io/client-go", "0.28.4", "v0.28.4", "go.mod", DepManifest}},
		{"another module", files, "", "example.com/fork/x", want{"github.com/me/fork", "1.3.1", "v1.3.1", "go.mod", DepManifest}},
		{"the one for the version first", files, "", "example.com/pinned", want{"example.com/pinned", "1.0.5", "v1.0.5", "go.mod", DepManifest}},
		{"another version's", files, "", "example.com/other", want{"example.com/other", "1.1.0", "v1.1.0", "go.mod", DepManifest}},
		{"a directory", files, "", "example.com/local/x", want{}},
		{"a directory for the version", files, "", "example.com/up", want{}},
		{"an absolute directory", files, "", "example.com/abs", want{}},
	})
}

func TestDepPomRanges(t *testing.T) {
	dep := func(artifact, version string) string {
		return "<dependency><groupId>g</groupId><artifactId>" + artifact + "</artifactId><version>" + version + "</version></dependency>"
	}
	files := map[string]string{
		"pom.xml": "<project><properties><v>1.0</v><long>" + strings.Repeat("9", 600) + "</long></properties><dependencies>" + dep("upto", "(,1.0]") + dep("above", "(1.2,2.0)") +
			dep("exact", "[1.5]") + dep("v", "${v}") + dep("childs", "${only.child}") + dep("long", "${long}") + dep("plain", strings.Repeat("9", 600)) + "</dependencies></project>",
		"child/pom.xml": "<project><properties><v>2.0</v><only.child>3.0</only.child></properties></project>",
	}
	runCases(t, Java, []depCase{
		{"no floor", files, "", "upto", want{"g:upto", "", "(,1.0]", "pom.xml", DepManifest}},
		{"an open floor", files, "", "above", want{"g:above", "1.2", "(1.2,2.0)", "pom.xml", DepManifest}},
		{"one version", files, "", "exact", want{"g:exact", "1.5", "[1.5]", "pom.xml", DepManifest}},
		{"a parent's property is not its child's", files, "child/A.java", "v", want{"g:v", "1.0", "1.0", "pom.xml", DepManifest}},
		{"a child's property in its parent", files, "child/A.java", "childs", want{}},
		{"a property over the bound", files, "", "long", want{}},
		{"a version over the bound", files, "", "plain", want{}},
	})
}

// TestDepReadsLazily holds the resolver to reading what a question needs.
func TestDepReadsLazily(t *testing.T) {
	m := newMem(map[string]string{
		site + "wanted-1.0.dist-info/METADATA":    metadata("wanted", "1.0"),
		site + "unrelated-2.0.dist-info/METADATA": metadata("unrelated", "2.0"),
		site + "unrelated-2.0.dist-info/RECORD":   "mod/__init__.py,,\n",
		"node_modules/a/package.json":             pkgJSON("a", "1.0.0"),
		"node_modules/unrelated/package.json":     pkgJSON("unrelated", "1.0.0"),
	})
	r := NewDepResolver(m, "src")
	if len(m.reads) != 0 {
		t.Fatalf("the constructor read %v", m.reads)
	}
	for range 2 {
		if _, ok := r.ResolvePackage(Python, "wanted"); !ok {
			t.Fatal("wanted did not resolve")
		}
		if _, ok := r.ResolvePackage(Node, "a/sub"); !ok {
			t.Fatal("a/sub did not resolve")
		}
	}
	for rel, n := range m.reads {
		if strings.Contains(rel, "unrelated") || strings.HasSuffix(rel, "/RECORD") || strings.HasSuffix(rel, "/top_level.txt") || n > 1 {
			t.Errorf("%s was read %d times", rel, n)
		}
	}
	// A module no distribution is named for reads RECORD, and one METADATA.
	if d, ok := r.ResolvePackage(Python, "mod"); !ok || d.Package != "unrelated" {
		t.Fatalf("mod = %+v (%v), want unrelated", d, ok)
	}
	if n := m.reads[site+"wanted-1.0.dist-info/METADATA"]; n != 1 {
		t.Errorf("wanted's METADATA was read %d times", n)
	}
}

// TestDepByteCaps pads each file past its bound: it is then unknown, whether
// the Tree refuses it or the resolver does.
func TestDepByteCaps(t *testing.T) {
	const metaCap, lockCap = 2 << 20, 8 << 20
	info := site + "a-1.0.dist-info/METADATA"
	for _, tc := range []struct {
		eco       Ecosystem
		rel, body string
		cap       int
	}{
		{Python, info, metadata("a", "1.0"), metaCap},
		{Python, "uv.lock", "[[package]]\nname = \"a\"\nversion = \"1.0\"\n", lockCap},
		{Python, "requirements.txt", "a==1.0\n", metaCap},
		{Python, "pyproject.toml", "[project]\ndependencies = [\"a>=1.0\"]\n", metaCap},
		{Node, "node_modules/a/package.json", pkgJSON("a", "1.0"), metaCap},
		{Node, "package-lock.json", `{"dependencies": {"a": {"version": "1.0"}}}`, lockCap},
		{Rust, "Cargo.lock", "[[package]]\nname = \"a\"\nversion = \"1.0\"\n", lockCap},
		{Go, "go.mod", "require a v1.0.0\n", metaCap},
		{Java, "pom.xml", "<project><dependency><artifactId>a</artifactId><version>1.0</version></dependency></project>", metaCap},
	} {
		for _, over := range []int{0, 1} {
			m := newMem(map[string]string{tc.rel: tc.body + strings.Repeat(" ", tc.cap+over-len(tc.body))})
			c := &cappedMemTree{m, map[string]int64{}}
			for _, tree := range []Tree{m, c} {
				if _, ok := ResolvePackage(tree, tc.eco, "x", "a"); ok != (over == 0) {
					t.Errorf("%s at its cap+%d: resolved %v", tc.rel, over, ok)
				}
			}
			if c.caps[tc.rel] != int64(tc.cap) {
				t.Errorf("%s was asked for with the cap %d, want %d", tc.rel, c.caps[tc.rel], tc.cap)
			}
		}
	}
}

func TestDepUnknown(t *testing.T) {
	m := newMem(map[string]string{"requirements.txt": "a==1.0\n", "package.json": `{"dependencies": {"a": "1"}}`})
	for _, eco := range []Ecosystem{None, Cpp, Ruby, PHP} {
		if d, ok := ResolvePackage(m, eco, "x", "a"); ok {
			t.Errorf("%v resolved %+v", eco, d)
		}
	}
	for _, eco := range Ecosystems() {
		if d, ok := ResolvePackage(m, eco, "x", ""); ok {
			t.Errorf("%v resolved an empty name: %+v", eco, d)
		}
	}
}

// TestDepOnDisk resolves through internal/toolchain's Tree, and holds that
// Tree's bounded reads to their bounds.
func TestDepOnDisk(t *testing.T) {
	root := t.TempDir()
	write := func(rel string, body []byte) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	info := site + "botocore-1.34.7.dist-info/METADATA"
	write(info, []byte(metadata("botocore", "1.34.7")))
	write("node_modules/@s/p/package.json", []byte(pkgJSON("@s/p", "1.2.3")))
	tr := disk.Open(root)
	d, ok := ResolvePackage(tr, Python, "app/a.py", "botocore")
	check(t, d, ok, "botocore", want{"botocore", "1.34.7", "1.34.7", info, DepInstalled})
	d, ok = ResolvePackage(tr, Node, "app/a.ts", "@s/p/x")
	check(t, d, ok, "@s/p/x", want{"@s/p", "1.2.3", "1.2.3", "node_modules/@s/p/package.json", DepInstalled})

	write("d/plain", []byte("12345"))
	write("d/empty", nil)
	for _, tc := range []struct {
		name string
		rel  string
		max  int64
		n    int // -1 for refused
	}{
		{"plain", "d/plain", 5, 5},
		{"plain over", "d/plain", 4, -1},
		{"empty", "d/empty", 5, 0},
		{"missing", "d/none", 5, -1},
		{"directory", "d", 5000, -1},
		{"outside", "../" + path.Base(root) + "/d/plain", 5, -1},
	} {
		b, ok := tr.ReadCapped(tc.rel, tc.max)
		if ok != (tc.n >= 0) || ok && len(b) != tc.n {
			t.Errorf("%s: %d bytes (%v), want %d", tc.name, len(b), ok, tc.n)
		}
	}
	if _, ok := tr.Read("d/plain"); !ok {
		t.Fatal("d/plain is not read")
	}
	if _, ok := tr.ReadCapped("d/plain", 4); ok {
		t.Error("a file Read holds passes a cap it is over")
	}
	if got := tr.ListBounded("d", 2); !slices.Equal(got, []string{"empty", "plain"}) {
		t.Errorf("ListBounded = %v", got)
	}
	for dir, limit := range map[string]int{"d": 1, "none": 9, "..": 9, "d/plain": 9} {
		if got := tr.ListBounded(dir, limit); got != nil {
			t.Errorf("ListBounded(%s, %d) = %v, want nothing", dir, limit, got)
		}
	}
}
