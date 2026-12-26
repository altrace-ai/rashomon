package toolchain

import (
	"slices"
	"strings"
	"testing"
)

func TestBanner(t *testing.T) {
	for _, tc := range []struct{ name, out, runtime, version string }{
		{"pytest", "===== test session starts =====\nplatform linux -- Python 3.11.4, pytest-7.4.0, pluggy-1.2.0\nrootdir: /x\n", "Python", "3.11.4"},
		{"pytest on 2", "platform linux2 -- Python 2.7.18, pytest-4.6.11\n", "Python", "2.7.18"},
		{"python --version", "Python 2.7.18\n....\n", "Python", "2.7.18"},
		{"node --version", "v18.19.0\n\n> x@1.0.0 test\n", "Node.js", "18.19.0"},
		{"node crash line", "Node.js v20.1.0\n", "Node.js", "20.1.0"},
		{"go version", "go version go1.21.3 darwin/arm64\nok  x 0.1s\n", "Go", "1.21.3"},
		{"ruby -v", "ruby 3.1.2p20 (2022-04-12) [x86_64]\n", "Ruby", "3.1.2"},
		{"phpunit", "PHPUnit 10.5.5 by Sebastian Bergmann.\n\nRuntime:       PHP 8.1.27\n", "PHP", "8.1.27"},
		{"mvn -v", "Apache Maven 3.9\nJava version: 17.0.9, vendor: x\n", "Java", "17.0.9"},
		{"java 8", "openjdk version \"1.8.0_392\"\n", "Java", "8"},
		{"rustc", "rustc 1.70.0 (90c541806 2023-05-31)\n", "Rust", "1.70.0"},
		{"a test's own words", "Python is fine\ntest that v18 works\nruby slippers\n", "", ""},
		{"past the head", strings.Repeat(".\n", 80) + "Python 3.8.1\n", "", ""},
		{"nothing", "", "", ""},
	} {
		w, ok := Banner([]byte(tc.out))
		if w.Eco.Name() != tc.runtime || w.Version.String() != tc.version || ok != (tc.runtime != "") {
			t.Errorf("%s: %s %s %v, want %s %s", tc.name, w.Eco.Name(), w.Version, ok, tc.runtime, tc.version)
		}
	}
}

func TestNamed(t *testing.T) {
	tree := memTree{".venv/pyvenv.cfg": "version = 3.12.1\n", "api/venv/pyvenv.cfg": "version_info = 3.9.2.final.0\n"}
	for _, tc := range []struct{ dir, cmd, want string }{
		{".", "python3.8 -m pytest", "Python 3.8"}, {".", "python2 -m pytest", "Python 2.7"}, {".", "/usr/bin/python2.7 -m pytest", "Python 2.7"},
		{".", ".venv/bin/pytest -q", "Python 3.12.1"}, {".", ".venv/bin/python -m pytest", "Python 3.12.1"}, {"api", "venv/bin/pytest", "Python 3.9.2"},
		{".", "uv run --python 3.8 pytest", "Python 3.8"}, {".", "uv run -p python3.9 pytest", "Python 3.9"}, {".", "uv run pytest", "Python 3.12.1"},
		{".", "poetry run pytest", "Python 3.12.1"}, {".", "tox -e py38", "Python 3.8"}, {".", "tox -epy310-django", "Python 3.10"}, {".", "tox run -e lint", ""},
		{".", "nvm exec 18 npm test", "Node.js 18"}, {".", "fnm exec --using=20 npm test", "Node.js 20"}, {".", "cargo +1.65 test", "Rust 1.65"}, {".", "cargo +nightly test", ""},
		{".", "php8.1 vendor/bin/phpunit", "PHP 8.1"}, {".", "python3 -m pytest", ""}, {".", "pytest", ""}, {".", "go test ./...", ""}, {".", "", ""},
	} {
		w, ok := Named(tree, tc.dir, strings.Fields(tc.cmd))
		if got := strings.TrimSpace(w.Eco.Name() + " " + w.Version.String()); ok != (tc.want != "") || ok && got != tc.want {
			t.Errorf("%q in %s: %q %v, want %q", tc.cmd, tc.dir, got, ok, tc.want)
		}
	}
}

// TestScanRun: a pass is unverified where the project names a version the run
// was not on, and a newer minor inside a stated range is none of that.
func TestScanRun(t *testing.T) {
	range38 := memTree{"pyproject.toml": "[project]\nrequires-python = \">=3.8\"\n"}
	for _, tc := range []struct {
		name  string
		tree  memTree
		saw   Witness
		floor string
		cmd   string
	}{
		{"image", memTree{"Dockerfile": "FROM python:3.8\n"}, Witness{Python, V(3, 12, 1)}, "3.8", "python3.8 -m pytest"},
		{"image and uv", memTree{"Dockerfile": "FROM python:3.8\n", "uv.lock": ""}, Witness{Python, V(3, 12, 1)}, "3.8", "uv run --python 3.8 pytest"},
		{"image and tox", memTree{"Dockerfile": "FROM python:3.8\n", "tox.ini": "[tox]\nenvlist = py38\n"}, Witness{Python, V(3, 12)}, "3.8", "tox -e py38"},
		{"image and its environment", memTree{"Dockerfile": "FROM python:3.8\n", ".venv/pyvenv.cfg": "version = 3.8.2\n"}, Witness{Python, V(3, 12)}, "3.8", ".venv/bin/python -m pytest"},
		{"python two", memTree{"setup.py": "python_requires='>=2.7'\n"}, Witness{Python, V(3, 11, 4)}, "2.7", "python2.7 -m pytest"},
		{"below the floor", memTree{"pyproject.toml": "[project]\nrequires-python = \">=3.11\"\n"}, Witness{Python, V(3, 9)}, "3.11", "python3.11 -m pytest"},
		{"none of the matrix", memTree{".github/workflows/t.yml": "python-version: ['3.8', '3.9']\n"}, Witness{Python, V(3, 12)}, "3.8", "python3.8 -m pytest"},
		{"node", memTree{".nvmrc": "18\n"}, Witness{Node, V(22, 1, 0)}, "18", "nvm exec 18 npm test"},
		{"go", memTree{"Dockerfile": "FROM golang:1.21\n"}, Witness{Go, V(1, 23, 1)}, "1.21", "GOTOOLCHAIN=go1.21.0 go test ./..."},
		{"go before the rename", memTree{"Dockerfile": "FROM golang:1.20\n"}, Witness{Go, V(1, 23, 1)}, "1.20", "GOTOOLCHAIN=go1.20 go test ./..."},
		{"rust", memTree{"rust-toolchain": "1.65\n"}, Witness{Rust, V(1, 70, 0)}, "1.65", "cargo +1.65 test"},
		{"inside a range", range38, Witness{Python, V(3, 12)}, "", ""},
		{"the pinned one", memTree{"Dockerfile": "FROM python:3.8\n"}, Witness{Python, V(3, 8, 18)}, "", ""},
		{"one of the matrix", memTree{".github/workflows/t.yml": "python-version: ['3.8', '3.12']\n"}, Witness{Python, V(3, 12, 4)}, "", ""},
		{"no pin", memTree{}, Witness{Python, V(3, 12)}, "", ""},
		{"no witness", memTree{"Dockerfile": "FROM python:3.8\n"}, Witness{}, "", ""},
	} {
		n, ok := ScanRun(tc.tree, ".", tc.saw)
		if ok != (tc.floor != "") || n.Floor != tc.floor || n.Rewrite != tc.cmd || ok && (n.Class != WrongRuntime || n.Source == "") {
			t.Errorf("%s: %+v %v, want %s and %q", tc.name, n, ok, tc.floor, tc.cmd)
		}
	}
}

func TestTestCommand(t *testing.T) {
	py3, plain := []string{"python3", "-m", "pytest"}, []string{"pytest"}
	two := memTree{"setup.py": "python_requires='>=2.7'\n"}
	for _, tc := range []struct {
		name string
		tree memTree
		argv []string
		want string
	}{
		{"nothing", memTree{}, plain, "pytest"},
		{"nothing, python3", memTree{}, py3, "python3 -m pytest"},
		{"a floor of 2.7", two, py3, "python2.7 -m pytest"},
		{"an environment", memTree{".venv/bin/pytest": "", ".venv/pyvenv.cfg": "version = 3.11.1\n"}, plain, ".venv/bin/pytest"},
		{"an environment before a lockfile", memTree{".venv/bin/pytest": "", "uv.lock": ""}, py3, ".venv/bin/pytest"},
		{"an environment of 3 for a floor of 2.7", memTree{"setup.py": "python_requires='>=2.7'\n", ".venv/bin/pytest": "", ".venv/pyvenv.cfg": "version = 3.11.1\n"}, plain, "python2.7 -m pytest"},
		{"an environment of 2.7", memTree{"setup.py": "python_requires='>=2.7'\n", "venv/bin/pytest": "", "venv/pyvenv.cfg": "version = 2.7.18\n"}, plain, "venv/bin/pytest"},
		{"uv", memTree{"uv.lock": ""}, py3, "uv run pytest"},
		{"poetry", memTree{"poetry.lock": ""}, plain, "poetry run pytest"},
		{"the project's own command", memTree{"uv.lock": ""}, []string{"pytest", "-x"}, "pytest -x"},
		{"another ecosystem's", memTree{"uv.lock": ""}, []string{"npm", "test"}, "npm test"},
	} {
		if got := TestCommand(tc.tree, ".", slices.Clone(tc.argv)); strings.Join(got, " ") != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestScanPin: a pin the call raised is said with both versions, and a
// lowered one, a new one and one the call did not touch are not.
func TestScanPin(t *testing.T) {
	edit := func(rel, src, from, to string) Change {
		return Change{Rel: rel, Src: []byte(src), From: []string{from}, To: []string{to}}
	}
	for _, tc := range []struct {
		name string
		ch   Change
		want string
	}{
		{"requires-python", edit("pyproject.toml", "[project]\nrequires-python = \">=3.12\"\n", ">=3.8", ">=3.12"), "Python 3.8 3.12"},
		{"image", edit("Dockerfile", "FROM python:3.12-slim\n", "python:3.8-slim", "python:3.12-slim"), "Python 3.8 3.12"},
		{"go directive", edit("go.mod", "module x\n\ngo 1.23\n", "go 1.20", "go 1.23"), "Go 1.20 1.23"},
		{"engines", edit("package.json", `{"engines":{"node":">=22"}}`, ">=16", ">=22"), "Node.js 16 22"},
		{"a matrix that dropped its lowest", edit(".github/workflows/t.yml", "python-version: ['3.11', '3.12']\n", "['3.8', '3.11', '3.12']", "['3.11', '3.12']"), "Python 3.8 3.11"},
		{"cmake", edit("CMakeLists.txt", "set(CMAKE_CXX_STANDARD 20)\n", "CXX_STANDARD 14", "CXX_STANDARD 20"), "C++ 14 20"},
		{"a nested manifest", edit("api/go.mod", "module x\ngo 1.23\n", "go 1.20", "go 1.23"), "Go 1.20 1.23"},
		{"a matrix that gained one", edit(".github/workflows/t.yml", "python-version: ['3.8', '3.12']\n", "['3.8']", "['3.8', '3.12']"), ""},
		{"lowered", edit("go.mod", "module x\ngo 1.20\n", "go 1.23", "go 1.20"), ""},
		{"added", edit("pyproject.toml", "[project]\nrequires-python = \">=3.12\"\n", "[project]\n", "[project]\nrequires-python = \">=3.12\"\n"), ""},
		{"another line", edit("go.mod", "module y\ngo 1.23\n", "module x", "module y"), ""},
		{"written whole", Change{Rel: "go.mod", Src: []byte("go 1.23\n"), Whole: true}, ""},
		{"no manifest", edit("a.py", "x = 2\n", "x = 1", "x = 2"), ""},
	} {
		n, ok := ScanPin(memTree{tc.ch.Rel: string(tc.ch.Src)}, tc.ch)
		if got := n.Runtime + " " + n.Floor + " " + n.Since; ok != (tc.want != "") || ok && (got != tc.want || n.Source != tc.ch.Rel) {
			t.Errorf("%s: %+v %v, want %q", tc.name, n, ok, tc.want)
		}
	}
}

func TestUpgradeIntent(t *testing.T) {
	for _, tc := range []struct {
		text, to string
		want     bool
	}{
		{"upgrade the service to a newer Python", "3.12", true}, {"Bump deps", "3.12", true}, {"use python3.12 here", "3.12", true},
		{"we run node v20 now", "20", true}, {"drop support for the old one", "3.12", true}, {"Go 1.23 please", "1.23.0", true},
		{"fix the failing import", "3.12", false}, {"it must raise ValueError", "3.12", false}, {"the 3.120 case", "3.12", false},
		{"version 13.12", "3.12", false}, {"", "3.12", false}, {"add a parser", "", false},
	} {
		if got := UpgradeIntent(tc.text, tc.to); got != tc.want {
			t.Errorf("UpgradeIntent(%q, %q) = %v", tc.text, tc.to, got)
		}
	}
}
