package toolchain

import (
	"encoding/json"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
)

// minorOf is a version that says enough to compare by its minor: a tag such
// as `python:3` follows the newest minor and pins none.
func minorOf(v Version, ok bool) (Version, bool) { return v, ok && v.Parts >= 2 }

// fileVersion adds the lowest version the lines of a version file state, past
// any word before it ("ruby-3.1.2", "java=17.0.9-tem").
func fileVersion(t Tree, src string, p *Pins, kind PinKind, prefix string) {
	body, ok := t.Read(src)
	if !ok {
		return
	}
	var low Version
	for line := range strings.Lines(string(body)) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		if v, ok := ParseVersion(strings.TrimPrefix(line, prefix)); ok && (low.Parts == 0 || v.Compare(low) < 0) {
			low = v
		}
	}
	p.add(kind, normal(p.Eco, low), src, "version")
}

// normal is v as its ecosystem counts: Java's 1.8 is 8.
func normal(e Ecosystem, v Version) Version {
	if (e == Java || e == Kotlin) && v.Major == 1 && v.Parts >= 2 {
		return V(v.Minor)
	}
	return v
}

// pythonPins reads the files that pin Python in dir.
func pythonPins(t Tree, dir string, p *Pins) {
	dockerPins(t, dir, p, true, func(base, tag string) (Version, bool) {
		if base != "python" {
			return Version{}, false
		}
		v, ok := ParseVersion(tag)
		if ok && v.Parts == 1 && v.Major == 2 {
			return V(2, 7), true
		}
		return minorOf(v, ok)
	})
	if body, ok := t.Read(at(dir, "runtime.txt")); ok {
		if v, ok := minorOf(ParseVersion(strings.TrimPrefix(strings.TrimSpace(string(body)), "python-"))); ok {
			p.add(Deploy, v, at(dir, "runtime.txt"), "version")
		}
	}
	pythonManifests(t, dir, p)
	if body, ok := t.Read(at(dir, "tox.ini")); ok {
		for _, v := range toxVersions(string(body)) {
			p.add(CI, v, at(dir, "tox.ini"), "envlist")
		}
	}
	fileVersion(t, at(dir, ".python-version"), p, Local, "")
	for _, env := range venvDirs {
		if v, ok := VenvVersion(t, at(dir, env)); ok {
			p.add(Local, v, at(dir, env+"/pyvenv.cfg"), "version")
		}
	}
}

// venvDirs are the names a project's own environment has.
var venvDirs = [...]string{".venv", "venv"}

// VenvVersion is the interpreter's version of the environment at dir.
func VenvVersion(t Tree, dir string) (Version, bool) {
	body, ok := t.Read(dir + "/pyvenv.cfg")
	if !ok {
		return Version{}, false
	}
	for _, key := range [...]string{"version", "version_info"} {
		if s, ok := keyed(string(body), "", key); ok {
			return minorOf(ParseVersion(s))
		}
	}
	return Version{}, false
}

// pythonManifests adds the floor pyproject.toml, setup.py and setup.cfg
// declare; the classifiers' lowest where none does; and a linter's or type
// checker's target.
func pythonManifests(t Tree, dir string, p *Pins) {
	var classified Pin
	declared := false
	declare := func(s, src, field string) {
		if v, ok := minorOf(LowerBound(s)); ok {
			p.add(Manifest, v, src, field)
			declared = true
		}
	}
	classify := func(body, src string) {
		if v, ok := classifiers(body); ok && (classified.Kind == 0 || v.Compare(classified.Version) < 0) {
			classified = Pin{Kind: Manifest, Version: v, Source: src, Field: "classifiers"}
		}
	}
	if b, ok := t.Read(at(dir, "pyproject.toml")); ok {
		body, src := string(b), at(dir, "pyproject.toml")
		if s, ok := keyed(body, "project", "requires-python"); ok {
			declare(s, src, "requires-python")
		}
		if s, ok := keyed(body, "tool.poetry.dependencies", "python"); ok {
			declare(s, src, "python")
		}
		classify(body, src)
		if s, ok := keyed(body, "tool.ruff", "target-version"); ok {
			p.add(Tool, pyTag(s), src, "target-version")
		}
		if s, ok := keyed(body, "tool.mypy", "python_version"); ok {
			if v, ok := minorOf(ParseVersion(s)); ok {
				p.add(Tool, v, src, "python_version")
			}
		}
	}
	if b, ok := t.Read(at(dir, "setup.py")); ok {
		body, src := string(b), at(dir, "setup.py")
		if _, after, ok := strings.Cut(body, "python_requires"); ok {
			if after, ok = strings.CutPrefix(strings.TrimSpace(after), "="); ok {
				declare(scalar(after), src, "python_requires")
			}
		}
		classify(body, src)
	}
	if b, ok := t.Read(at(dir, "setup.cfg")); ok {
		body, src := string(b), at(dir, "setup.cfg")
		if s, ok := keyed(body, "options", "python_requires"); ok {
			declare(s, src, "python_requires")
		}
		classify(body, src)
	}
	if !declared && classified.Kind != 0 {
		p.All = append(p.All, classified)
	}
}

// classifiers is the lowest `Programming Language :: Python :: X.Y` of body.
func classifiers(body string) (Version, bool) {
	const mark = "Programming Language :: Python :: "
	var low Version
	for {
		_, after, ok := strings.Cut(body, mark)
		if !ok {
			return low, low.Parts > 0
		}
		if v, ok := minorOf(ParseVersion(after)); ok && (low.Parts == 0 || v.Compare(low) < 0) {
			low = v
		}
		body = after
	}
}

// pyTag is the version of a tag such as py38 or py310: one digit of major and
// the rest the minor.
func pyTag(s string) Version {
	s, ok := strings.CutPrefix(s, "py")
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	if !ok || n < 2 || n > 3 {
		return Version{}
	}
	v, _ := ParseVersion(s[:1] + "." + s[1:n])
	return v
}

// toxVersions is the versions a tox envlist names, a factor such as
// py{38,39} read as each.
func toxVersions(body string) []Version {
	var out []Version
	in := false
	for line := range strings.Lines(body) {
		key, value, set := strings.Cut(line, "=")
		switch k := strings.TrimSpace(key); {
		case set && (k == "envlist" || k == "env_list"):
			in, line = true, value
		case strings.TrimSpace(line) == "" || line[0] != ' ' && line[0] != '\t':
			in = false
		}
		if !in {
			continue
		}
		for i := strings.Index(line, "py"); i >= 0; i = strings.Index(line, "py") {
			whole := i == 0 || !isWord(line[i-1])
			line = line[i+2:]
			if !whole {
				continue
			}
			factors := line
			if inner, ok := strings.CutPrefix(line, "{"); ok {
				factors, _, _ = strings.Cut(inner, "}")
			} else {
				factors, _, _ = strings.Cut(line, ",")
			}
			for _, f := range strings.Split(factors, ",") {
				if v := pyTag("py" + strings.TrimSpace(f)); v.Parts > 0 {
					out = append(out, v)
				}
			}
		}
	}
	return out
}

// goPins reads the files that pin Go in dir. The go directive is the floor;
// the toolchain line only says what a developer's machine fetches.
func goPins(t Tree, dir string, p *Pins) {
	dockerPins(t, dir, p, false, func(base, tag string) (Version, bool) {
		v, ok := minorOf(ParseVersion(tag))
		return v, ok && base == "golang"
	})
	src := at(dir, "go.mod")
	body, ok := t.Read(src)
	if !ok {
		return
	}
	for line := range strings.Lines(string(body)) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "go":
			v, _ := minorOf(ParseVersion(f[1]))
			p.add(Manifest, v, src, "go")
		case "toolchain":
			v, _ := minorOf(ParseVersion(strings.TrimPrefix(f[1], "go")))
			p.add(Local, v, src, "toolchain")
		}
	}
}

// nodePins reads the files that pin Node in dir.
func nodePins(t Tree, dir string, p *Pins) {
	dockerPins(t, dir, p, false, func(base, tag string) (Version, bool) {
		v, ok := nodeVersion(tag)
		return v, ok && base == "node"
	})
	if body, ok := readJSON(t, at(dir, "package.json")); ok {
		if s, ok := jsonText(body, "engines", "node"); ok {
			v, _ := LowerBound(s)
			p.add(Manifest, v, at(dir, "package.json"), "engines.node")
		}
		if s, ok := jsonText(body, "volta", "node"); ok {
			v, _ := ParseVersion(s)
			p.add(Local, v, at(dir, "package.json"), "volta.node")
		}
	}
	for _, name := range [...]string{".nvmrc", ".node-version"} {
		if body, ok := t.Read(at(dir, name)); ok {
			v, _ := nodeVersion(strings.TrimSpace(string(body)))
			p.add(Local, v, at(dir, name), "version")
		}
	}
	if body, ok := readJSON(t, at(dir, "tsconfig.json")); ok {
		if s, ok := jsonText(body, "compilerOptions", "target"); ok {
			v, _ := ParseVersion(strings.TrimPrefix(strings.ToLower(s), "es"))
			p.add(Advisory, v, at(dir, "tsconfig.json"), "target")
		}
	}
}

// nodeVersion reads a Node version or the code name of an LTS line.
func nodeVersion(s string) (Version, bool) {
	name := strings.ToLower(strings.TrimPrefix(s, "lts/"))
	name, _, _ = strings.Cut(name, "-")
	switch name {
	case "fermium":
		return V(14), true
	case "gallium":
		return V(16), true
	case "hydrogen":
		return V(18), true
	case "iron":
		return V(20), true
	case "jod":
		return V(22), true
	case "krypton":
		return V(24), true
	}
	return ParseVersion(s)
}

// Modules is how Node loads the file rel: the module system its suffix or the
// nearest package.json gives it, and what says so.
type Modules struct {
	// ESM is whether the file is an ES module; Stated is whether a file or a
	// suffix says so, rather than the default.
	ESM, Stated bool
	// Bundled is whether the package builds its source before it runs, so
	// what the file says is not what Node loads.
	Bundled bool
	// Emits is tsconfig's module setting, "" for none.
	Emits  string
	Source string
}

// bundlers are the packages whose presence means Node does not load the
// source as it is written.
var bundlers = [...]string{"vite", "webpack", "rollup", "esbuild", "parcel", "next", "tsup", "tsx", "ts-node", "babel-jest",
	"@babel/core", "@babel/preset-env", "@swc/core", "react-scripts", "react-native", "expo", "gatsby", "nuxt", "@sveltejs/kit", "astro",
	"@angular/cli", "@remix-run/dev", "wrangler", "browserify", "vitest", "bun-types"}

// ReadModules is the module system of the file rel.
func ReadModules(t Tree, rel string) Modules {
	var m Modules
	for i, dir := 0, dirOf(rel); i < maxClimb; i, dir = i+1, dirOf(dir) {
		if body, ok := readJSON(t, at(dir, "package.json")); ok {
			s, stated := jsonText(body, "type")
			m.ESM, m.Stated, m.Source = s == "module", stated, at(dir, "package.json")
			for _, b := range bundlers {
				for _, group := range [...]string{"dependencies", "devDependencies"} {
					if _, ok := jsonText(body, group, b); ok {
						m.Bundled = true
					}
				}
			}
			if ts, ok := readJSON(t, at(dir, "tsconfig.json")); ok {
				m.Emits, _ = jsonText(ts, "compilerOptions", "module")
				m.Emits = strings.ToLower(m.Emits)
			}
			break
		}
		if dir == "." {
			break
		}
	}
	switch {
	case strings.HasSuffix(rel, ".mjs"), strings.HasSuffix(rel, ".mts"):
		m.ESM, m.Stated, m.Source = true, true, rel
	case strings.HasSuffix(rel, ".cjs"), strings.HasSuffix(rel, ".cts"):
		m.ESM, m.Stated, m.Source = false, true, rel
	}
	return m
}

// dirOf is the directory of a slash path, "." at the root.
func dirOf(rel string) string {
	if i := strings.LastIndexByte(rel, '/'); i > 0 {
		return rel[:i]
	}
	return "."
}

// readJSON is a JSON file as jsonscan can read it: its comments and trailing
// commas, which tsconfig.json may hold, blanked, and false where what is left
// is no JSON.
func readJSON(t Tree, rel string) ([]byte, bool) {
	body, ok := t.Read(rel)
	if !ok {
		return nil, false
	}
	if json.Valid(body) {
		return body, true
	}
	body = plainJSON(body)
	return body, json.Valid(body)
}

// plainJSON is body with comments and trailing commas made spaces.
func plainJSON(body []byte) []byte {
	out := append([]byte(nil), body...)
	comma := -1
	for i := 0; i < len(out); i++ {
		switch c := out[i]; {
		case c == '"':
			comma = -1
			for i++; i < len(out) && out[i] != '"'; i++ {
				if out[i] == '\\' {
					i++
				}
			}
		case c == '/' && i+1 < len(out) && (out[i+1] == '/' || out[i+1] == '*'):
			line := out[i+1] == '/'
			for ; i < len(out); i++ {
				if line && out[i] == '\n' {
					break
				}
				if !line && out[i] == '*' && i+1 < len(out) && out[i+1] == '/' {
					out[i], out[i+1] = ' ', ' '
					i++
					break
				}
				out[i] = ' '
			}
		case c == ',':
			comma = i
		case (c == '}' || c == ']') && comma >= 0:
			out[comma], comma = ' ', -1
		case c > ' ':
			comma = -1
		}
	}
	return out
}

// jsonText is the string at keys in body, valid JSON, located and never
// decoded whole (RES-5).
func jsonText(body []byte, keys ...string) (string, bool) {
	if !json.Valid(body) {
		return "", false
	}
	at := jsonscan.ValueSpan(body)
	for _, k := range keys {
		next, err := jsonscan.Lookup(body, at, k)
		if err != nil || !next.Present() {
			return "", false
		}
		at = next
	}
	if at.Kind != jsonscan.String {
		return "", false
	}
	s, err := jsonscan.DecodeString(body, at)
	return s, err == nil
}
