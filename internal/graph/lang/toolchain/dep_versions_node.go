package toolchain

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
)

// nodePackage is the package an import specifier names, "" for a path, a URL
// or a builtin.
func nodePackage(spec string) string {
	parts := strings.Split(spec, "/")
	n := 1
	if strings.HasPrefix(spec, "@") {
		n = 2
	}
	if len(parts) < n || strings.ContainsAny(spec, ":\\\"") {
		return ""
	}
	for _, p := range parts[:n] {
		if p == "" || p == "@" || p[0] == '.' {
			return ""
		}
	}
	return strings.Join(parts[:n], "/")
}

func (r *DepResolver) nodeInstalled(dir, name string) (ResolvedDep, bool) {
	src := at(dir, "node_modules/"+name+"/package.json")
	body, ok := r.read(src, maxDepMetadataBytes)
	if !ok || !json.Valid(body) {
		return ResolvedDep{}, false
	}
	d := ResolvedDep{Package: jsonAt(body, "name"), RawSpec: jsonAt(body, "version"), Source: src}
	if d.Package == "" {
		d.Package = name
	}
	d.Version, ok = ParseVersion(d.RawSpec)
	return d, ok
}

// jsonAt is the string at keys in body, "" for none. The caller has found body
// valid, once for all it asks of it.
func jsonAt(body []byte, keys ...string) string {
	at := jsonscan.ValueSpan(body)
	for _, k := range keys {
		var err error
		if at, err = jsonscan.Lookup(body, at, k); err != nil {
			return ""
		}
	}
	if at.Kind != jsonscan.String {
		return ""
	}
	s, err := jsonscan.DecodeString(body, at)
	if err != nil {
		return ""
	}
	return s
}

// nodeNpmLock reads the copy of a package the member's files load: the one
// nested nearest it, then the root's.
func nodeNpmLock(body []byte, name, member string) []lockedDep {
	if !json.Valid(body) {
		return nil
	}
	for dir := member; ; dir = path.Dir(dir) {
		if raw := jsonAt(body, "packages", at(dir, "node_modules/"+name), "version"); raw != "" {
			return lockEntry(nil, name, raw)
		}
		if dir == "." || dir == "/" {
			return lockEntry(nil, name, jsonAt(body, "dependencies", name, "version"))
		}
	}
}

// nodePnpmLock reads what the member's importer resolved, the nearest one
// above it that has the package, and where none does, every importer's.
func nodePnpmLock(body []byte, name, member string) []lockedDep {
	type key struct {
		indent int
		name   string
	}
	var open []key
	by := map[string][]lockedDep{}
	var all []lockedDep
	for line := range strings.Lines(string(body)) {
		text := strings.TrimSpace(line)
		k, v, ok := yamlPair(text)
		if !ok {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if indent == 0 && (k == "packages" || k == "snapshots") {
			break
		}
		for len(open) > 0 && open[len(open)-1].indent >= indent {
			open = open[:len(open)-1]
		}
		open = append(open, key{indent, k})
		n := len(open) - 1 // where the package's own key is
		if k == "version" && n >= 2 && open[n-1].name == name {
			n--
		}
		if v == "" || n < 1 || open[n].name != name || !pnpmGroup(open[n-1].name) {
			continue
		}
		importer := "."
		if open[0].name == "importers" && n >= 3 {
			importer = open[1].name
		}
		by[importer] = lockEntry(by[importer], name, scalar(v))
		all = lockEntry(all, name, scalar(v))
	}
	for dir := member; ; dir = path.Dir(dir) {
		if held := by[dir]; len(held) > 0 {
			return held
		}
		if dir == "." || dir == "/" {
			return all
		}
	}
}

func pnpmGroup(key string) bool {
	return key == "dependencies" || key == "devDependencies" || key == "optionalDependencies"
}

// yamlPair is the key, unquoted, and value of a line of a block mapping.
func yamlPair(text string) (key, value string, ok bool) {
	if text == "" || text[0] == '#' {
		return "", "", false
	}
	if q := text[0]; q == '\'' || q == '"' {
		key, value, ok = strings.Cut(text[1:], string(q)+":")
	} else if key, value, ok = strings.Cut(text, ": "); !ok {
		key, ok = strings.CutSuffix(text, ":")
	}
	return key, strings.TrimSpace(value), ok
}

// nodeYarnLock reads both formats of yarn.lock: an entry's key lists the
// ranges it answers, and its version is indented once.
func nodeYarnLock(body []byte, name, _ string) []lockedDep {
	var out []lockedDep
	in := false
	for line := range strings.Lines(string(body)) {
		if text := strings.TrimSpace(line); text == "" || text[0] == '#' {
			continue
		}
		if line[0] != ' ' {
			in = false
			for _, k := range strings.Split(strings.TrimRight(line, ":\r\n"), ",") {
				of, ok := strings.CutPrefix(strings.Trim(k, `" `), name+"@")
				in = in || ok && !strings.HasPrefix(of, "workspace:")
			}
			continue
		}
		if v, ok := strings.CutPrefix(line, "  version"); in && ok {
			out = lockEntry(out, name, scalar(strings.TrimLeft(v, ": ")))
			in = false
		}
	}
	return out
}

// nodeBunLock reads `"name": ["name@1.2.3", ...` of bun.lock, which is no
// strict JSON.
func nodeBunLock(body []byte, name, _ string) []lockedDep {
	rest := string(body)
	for {
		var ok bool
		if _, rest, ok = strings.Cut(rest, `"`+name+`"`); !ok {
			return nil
		}
		entry, isKey := strings.CutPrefix(strings.TrimLeft(rest, " \t\r\n"), ":")
		entry, isList := strings.CutPrefix(strings.TrimLeft(entry, " \t\r\n"), "[")
		entry, isText := strings.CutPrefix(strings.TrimLeft(entry, " \t\r\n"), `"`)
		if !isKey || !isList || !isText {
			continue
		}
		// To its closing quote and no further: the rest of the file, or of a
		// line that is all of it, read for each match would be quadratic.
		entry, _, _ = strings.Cut(entry, `"`)
		if i := strings.LastIndexByte(entry, '@'); i > 0 {
			return lockEntry(nil, entry[:i], entry[i+1:])
		}
	}
}

// nodeDeclared is the range package.json declares, by the first group of
// dependencies that names the package.
func (r *DepResolver) nodeDeclared(dir, name string) (ResolvedDep, bool) {
	src := at(dir, "package.json")
	body, ok := r.read(src, maxDepMetadataBytes)
	if !ok || !json.Valid(body) {
		return ResolvedDep{}, false
	}
	for _, group := range [...]string{"dependencies", "devDependencies", "peerDependencies", "optionalDependencies"} {
		raw := jsonAt(body, group, name)
		if raw == "" {
			continue
		}
		spec := strings.TrimPrefix(raw, "workspace:")
		if alias, ok := strings.CutPrefix(spec, "npm:"); ok {
			spec = alias[strings.LastIndexByte(alias, '@')+1:]
		}
		d := declaredAs(name, spec, src)
		d.RawSpec = raw
		return d, true
	}
	return ResolvedDep{}, false
}
