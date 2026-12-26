package toolchain

import (
	"path"
	"slices"
	"strings"
	"testing"
)

// memTree is a project held in memory, by slash path.
type memTree map[string]string

func (m memTree) Read(rel string) ([]byte, bool) {
	b, ok := m[path.Clean(rel)]
	return []byte(b), ok
}

func (m memTree) Has(rel string) bool {
	rel = path.Clean(rel)
	for k := range m {
		if k == rel || strings.HasPrefix(k, rel+"/") {
			return true
		}
	}
	return false
}

func (m memTree) List(dir string) []string {
	var out []string
	for k := range m {
		if path.Dir(k) == path.Clean(dir) {
			out = append(out, path.Base(k))
		}
	}
	slices.Sort(out)
	return out
}

// TestEffectiveFloor holds each file each ecosystem's version is read from to
// the floor it gives, and the file named for it.
func TestEffectiveFloor(t *testing.T) {
	for _, tc := range []struct {
		name   string
		eco    Ecosystem
		rel    string
		tree   memTree
		floor  string
		source string
	}{
		{"python image", Python, "app/a.py", memTree{"Dockerfile": "FROM python:3.8-slim\n"}, "3.8", "Dockerfile"},
		{"python final stage", Python, "a.py", memTree{"Dockerfile": "FROM python:3.12 AS build\nRUN x\nFROM python:3.9-slim\n"}, "3.9", "Dockerfile"},
		{"python stage alias", Python, "a.py", memTree{"Dockerfile": "ARG PY=3.8\nFROM python:${PY} AS base\nFROM node:20 AS web\nFROM base\n"}, "3.8", "Dockerfile"},
		{"python final stage is another image", Python, "a.py", memTree{"Dockerfile": "FROM python:3.8 AS build\nFROM debian:12\n"}, "", ""},
		{"python two", Python, "a.py", memTree{"Dockerfile": "FROM python:2\n"}, "2.7", "Dockerfile"},
		{"python registry path", Python, "a.py", memTree{"Dockerfile": "FROM --platform=linux/amd64 docker.io/library/python:3.10@sha256:ab\n"}, "3.10", "Dockerfile"},
		{"runtime.txt", Python, "a.py", memTree{"runtime.txt": "python-3.9.18\n"}, "3.9.18", "runtime.txt"},
		{"requires-python", Python, "a.py", memTree{"pyproject.toml": "[project]\nrequires-python = \">=3.8,<4\"\n"}, "3.8", "pyproject.toml"},
		{"requires-python beats a stale classifier", Python, "a.py", memTree{"pyproject.toml": "[project]\nrequires-python = \">=3.9\"\nclassifiers = [\n \"Programming Language :: Python :: 3.7\",\n]\n"}, "3.9", "pyproject.toml"},
		{"poetry", Python, "a.py", memTree{"pyproject.toml": "[tool.poetry.dependencies]\npython = \"^3.9\"\n"}, "3.9", "pyproject.toml"},
		{"manifest beats a tool's target", Python, "a.py", memTree{"pyproject.toml": "[project]\nrequires-python = \">=3.11\"\n[tool.ruff]\ntarget-version = \"py38\"\n"}, "3.11", "pyproject.toml"},
		{"ruff alone", Python, "a.py", memTree{"pyproject.toml": "[tool.ruff]\ntarget-version = \"py310\"\n"}, "3.10", "pyproject.toml"},
		{"mypy alone", Python, "a.py", memTree{"pyproject.toml": "[tool.mypy]\npython_version = \"3.8\"\n"}, "3.8", "pyproject.toml"},
		{"setup.py", Python, "a.py", memTree{"setup.py": "setup(\n  python_requires='>=2.7, !=3.0.*',\n)\n"}, "2.7", "setup.py"},
		{"setup.cfg", Python, "a.py", memTree{"setup.cfg": "[options]\npython_requires = >=3.7\n"}, "3.7", "setup.cfg"},
		{"classifier 2.7", Python, "a.py", memTree{"setup.py": "'Programming Language :: Python :: 3.6',\n'Programming Language :: Python :: 2.7',\n"}, "2.7", "setup.py"},
		{"tox", Python, "a.py", memTree{"tox.ini": "[tox]\nenvlist =\n    py{38,39}\n    py310-django\n    lint\n"}, "3.8", "tox.ini"},
		{"ci matrix", Python, "a.py", memTree{".github/workflows/ci.yml": "    matrix:\n      python-version: [\"3.10\", '3.9', \"3.12\"]\n"}, "3.9", ".github/workflows/ci.yml"},
		{"ci matrix by another name", Python, "a.py", memTree{".github/workflows/ci.yml": "    matrix:\n      py:\n        - \"3.10\"\n        - \"3.8\"\n    steps:\n      - with:\n          python-version: ${{ matrix.py }}\n"}, "3.8", ".github/workflows/ci.yml"},
		{"gitlab image", Python, "a.py", memTree{".gitlab-ci.yml": "test:\n  image: python:3.8\n"}, "3.8", ".gitlab-ci.yml"},
		{".python-version", Python, "a.py", memTree{".python-version": "3.11.4\n"}, "3.11.4", ".python-version"},
		{"environment alone", Python, "a.py", memTree{".venv/pyvenv.cfg": "home = /usr/bin\nversion = 3.12.1\n"}, "3.12.1", ".venv/pyvenv.cfg"},
		{"manifest beats a newer environment", Python, "a.py", memTree{".venv/pyvenv.cfg": "version = 3.12.1\n", "pyproject.toml": "[project]\nrequires-python = \">=3.8\"\n"}, "3.8", "pyproject.toml"},
		{"nearest package", Python, "pkg/a/src/m.py", memTree{"pyproject.toml": "[project]\nrequires-python = \">=3.8\"\n", "pkg/a/pyproject.toml": "[project]\nrequires-python = \">=3.12\"\n"}, "3.12", "pkg/a/pyproject.toml"},
		{"nothing", Python, "a.py", memTree{}, "", ""},

		{"go.mod", Go, "a.go", memTree{"go.mod": "module x\n\ngo 1.20\n\ntoolchain go1.22.1\n"}, "1.20", "go.mod"},
		{"golang builder", Go, "a.go", memTree{"Dockerfile": "FROM golang:1.19-alpine AS b\nFROM scratch\n", "go.mod": "module x\ngo 1.21\n"}, "1.19", "Dockerfile"},
		{"go ci", Go, "a.go", memTree{".github/workflows/t.yaml": "          go-version: '1.18.x'\n"}, "1.18", ".github/workflows/t.yaml"},

		{"node image", Node, "a.js", memTree{"Dockerfile": "FROM node:18-alpine\n"}, "18", "Dockerfile"},
		{"malformed package json ignored", Node, "a.js", memTree{"package.json": `{"engines":{"node":">=20"},"x":bad}`}, "", ""},
		{"node engines", Node, "a.js", memTree{"package.json": `{"engines":{"node":"^18.12 || >=20"}}`}, "18.12", "package.json"},
		{"node no lower bound", Node, "a.js", memTree{"package.json": `{"engines":{"node":"*"}}`}, "", ""},
		{"node hyphen range", Node, "a.js", memTree{"package.json": `{"engines":{"node":"16 - 20"}}`}, "16", "package.json"},
		{".nvmrc", Node, "a.js", memTree{".nvmrc": "lts/hydrogen\n"}, "18", ".nvmrc"},
		{".node-version", Node, "a.js", memTree{".node-version": "v20.10.0\n"}, "20.10.0", ".node-version"},
		{"node ci", Node, "a.js", memTree{".github/workflows/t.yml": "        node-version: [18, 20.x]\n"}, "18", ".github/workflows/t.yml"},

		{"jdk image", Java, "A.java", memTree{"Dockerfile": "FROM eclipse-temurin:17-jre\n"}, "17", "Dockerfile"},
		{"openjdk", Java, "A.java", memTree{"Dockerfile": "FROM openjdk:8-jdk\n"}, "8", "Dockerfile"},
		{"corretto", Java, "A.java", memTree{"Dockerfile": "FROM amazoncorretto:11\n"}, "11", "Dockerfile"},
		{"maven image", Java, "A.java", memTree{"Dockerfile": "FROM maven:3.9-eclipse-temurin-17-alpine\n"}, "17", "Dockerfile"},
		{"gradle image", Java, "A.java", memTree{"Dockerfile": "FROM gradle:8-jdk11\n"}, "11", "Dockerfile"},
		{"pom release", Java, "src/A.java", memTree{"pom.xml": "<properties><maven.compiler.release>11</maven.compiler.release></properties>"}, "11", "pom.xml"},
		{"pom source 1.8", Java, "A.java", memTree{"pom.xml": "<source>${java.version}</source><java.version>1.8</java.version>"}, "8", "pom.xml"},
		{"gradle toolchain", Java, "A.java", memTree{"build.gradle": "java { toolchain { languageVersion = JavaLanguageVersion.of(17) } }\n"}, "17", "build.gradle"},
		{"gradle source", Kotlin, "A.kt", memTree{"build.gradle.kts": "// jvmTarget = 21\nsourceCompatibility = JavaVersion.VERSION_1_8\nminSdk = 24\n"}, "8", "build.gradle.kts"},
		{"min sdk is no floor", Kotlin, "A.kt", memTree{"build.gradle.kts": "minSdk = 24\n"}, "", ""},
		{".sdkmanrc", Java, "A.java", memTree{".sdkmanrc": "java=17.0.9-tem\n"}, "17.0.9", ".sdkmanrc"},
		{".java-version", Java, "A.java", memTree{".java-version": "1.8\n"}, "8", ".java-version"},
		{"java ci", Java, "A.java", memTree{".github/workflows/t.yml": "java-version: '11'\n"}, "11", ".github/workflows/t.yml"},

		{"rust image", Rust, "src/a.rs", memTree{"Dockerfile": "FROM rust:1.70 AS b\nFROM debian\n"}, "1.70", "Dockerfile"},
		{"rust-version", Rust, "src/a.rs", memTree{"Cargo.toml": "[package]\nedition = \"2021\"\nrust-version = \"1.65\"\n"}, "1.65", "Cargo.toml"},
		{"rust workspace", Rust, "crates/a/src/a.rs", memTree{"crates/a/Cargo.toml": "[package]\nrust-version.workspace = true\n", "Cargo.toml": "[workspace.package]\nrust-version = \"1.74\"\n"}, "1.74", "Cargo.toml"},
		{"rust-toolchain", Rust, "a.rs", memTree{"rust-toolchain.toml": "[toolchain]\nchannel = \"1.72.0\"\n"}, "1.72.0", "rust-toolchain.toml"},
		{"rust stable pins none", Rust, "a.rs", memTree{"rust-toolchain.toml": "[toolchain]\nchannel = \"stable\"\n"}, "", ""},

		{"cmake", Cpp, "src/a.cc", memTree{"CMakeLists.txt": "set(CMAKE_CXX_STANDARD 14)\n"}, "14", "CMakeLists.txt"},
		{"cmake feature", Cpp, "a.cpp", memTree{"CMakeLists.txt": "target_compile_features(x PUBLIC cxx_std_17)\n"}, "17", "CMakeLists.txt"},
		{"makefile", Cpp, "a.cpp", memTree{"Makefile": "CXXFLAGS = -O2 -std=c++1z\n"}, "17", "Makefile"},
		{"compile commands", Cpp, "a.cpp", memTree{"compile_commands.json": `[{"command":"c++ -std=gnu++20 -c a.cpp"}]`}, "20", "compile_commands.json"},

		{"ruby image", Ruby, "a.rb", memTree{"Dockerfile": "FROM ruby:3.1-slim\n"}, "3.1", "Dockerfile"},
		{"gemfile", Ruby, "a.rb", memTree{"Gemfile": "source 'x'\nruby '~> 3.0.2'\n"}, "3.0.2", "Gemfile"},
		{"gemfile.lock", Ruby, "a.rb", memTree{"Gemfile.lock": "RUBY VERSION\n   ruby 3.2.2p53\n"}, "3.2.2", "Gemfile.lock"},
		{".ruby-version", Ruby, "a.rb", memTree{".ruby-version": "ruby-3.1.2\n"}, "3.1.2", ".ruby-version"},
		{"gemspec", Ruby, "a.rb", memTree{"x.gemspec": "s.required_ruby_version = Gem::Requirement.new('>= 2.7')\n"}, "2.7", "x.gemspec"},

		{"php image", PHP, "a.php", memTree{"Dockerfile": "FROM php:8.1-fpm\n"}, "8.1", "Dockerfile"},
		{"composer", PHP, "a.php", memTree{"composer.json": `{"require":{"php":"^7.4|^8.0"}}`}, "7.4", "composer.json"},
		{"composer platform", PHP, "a.php", memTree{"composer.json": `{"require":{"php":">=8.2"},"config":{"platform":{"php":"8.1.0"}}}`}, "8.1.0", "composer.json"},
		{"php ci", PHP, "a.php", memTree{".github/workflows/t.yml": "php-versions: ['8.0', '8.1']\n"}, "8.0", ".github/workflows/t.yml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ReadPins(tc.tree, tc.eco, tc.rel).EffectiveFloor()
			if got.Version.String() != tc.floor || got.Source != tc.source || ok != (tc.floor != "") {
				t.Errorf("floor = %q from %q (%v), want %q from %q", got.Version, got.Source, ok, tc.floor, tc.source)
			}
		})
	}
	if _, ok := jsonText([]byte(`{"engines":{"node":">=20"}} trailing`), "engines", "node"); ok {
		t.Error("jsonText accepted JSON with trailing bytes")
	}
}

// TestDisagreements: every pin whose minor is not the floor's is on record,
// whichever file states it.
func TestDisagreements(t *testing.T) {
	p := ReadPins(memTree{
		"Dockerfile":       "FROM python:3.8\n",
		"pyproject.toml":   "[project]\nrequires-python = \">=3.10\"\n[tool.ruff]\ntarget-version = \"py38\"\n",
		".venv/pyvenv.cfg": "version = 3.12.1\n",
	}, Python, "a.py")
	var got []string
	for _, d := range p.Disagreements() {
		got = append(got, d.Source+" "+d.Version.String())
	}
	if want := []string{"pyproject.toml 3.10", ".venv/pyvenv.cfg 3.12.1"}; !slices.Equal(got, want) {
		t.Errorf("disagreements = %q, want %q", got, want)
	}
	if p := ReadPins(memTree{"package.json": `{"engines":{"node":">=18"}}`, ".nvmrc": "18.19.0"}, Node, "a.js"); p.Disagreements() != nil {
		t.Errorf("18 and 18.19.0 disagree: %v", p.Disagreements())
	}
}

// TestReadModules: a suffix decides before package.json does, and a package
// that builds its source is marked so.
func TestReadModules(t *testing.T) {
	tree := memTree{
		"package.json":     `{"type":"module"}`,
		"cjs/package.json": `{"name":"x"}`,
		"web/package.json": `{"devDependencies":{"vite":"^5"}}`,
		"ts/package.json":  `{"type":"module"}`,
		"ts/tsconfig.json": "{\n  // emitted\n  \"compilerOptions\": {\"module\": \"NodeNext\",},\n}",
	}
	for rel, want := range map[string]Modules{
		"a.js":         {ESM: true, Stated: true, Source: "package.json"},
		"a.cjs":        {Stated: true, Source: "a.cjs"},
		"cjs/a.js":     {Source: "cjs/package.json"},
		"cjs/a.mjs":    {ESM: true, Stated: true, Source: "cjs/a.mjs"},
		"web/src/a.js": {Bundled: true, Source: "web/package.json"},
		"ts/a.ts":      {ESM: true, Stated: true, Emits: "nodenext", Source: "ts/package.json"},
	} {
		if got := ReadModules(tree, rel); got != want {
			t.Errorf("%s: %+v, want %+v", rel, got, want)
		}
	}
}

func TestLowerBound(t *testing.T) {
	for in, want := range map[string]string{
		">=3.8,<4": "3.8", "^18 || >=20": "18", "~> 3.1": "3.1", "3.10.*": "3.10", ">=3.7, !=3.8.1": "3.7",
		"<4": "", "*": "", ">=18 || *": "", "99999999": "", "": "",
	} {
		if v, _ := LowerBound(in); v.String() != want {
			t.Errorf("LowerBound(%q) = %q, want %q", in, v, want)
		}
	}
}
