package depapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

type packageJSON struct {
	Version              string            `json:"version"`
	Types                string            `json:"types"`
	Typings              string            `json:"typings"`
	Dependencies         map[string]string `json:"dependencies"`
	DevDependencies      map[string]string `json:"devDependencies"`
	PeerDependencies     map[string]string `json:"peerDependencies"`
	OptionalDependencies map[string]string `json:"optionalDependencies"`
}

func (c *Catalog) scanNode(s *snapshot, dir string) {
	b := c.manifest(s, dir, "package.json")
	if b == nil {
		return
	}
	var pkg packageJSON
	if err := json.Unmarshal(b, &pkg); err != nil {
		s.problems = append(s.problems, "package.json does not parse")
		return
	}
	declared := map[string]string{}
	for _, m := range []map[string]string{pkg.OptionalDependencies, pkg.PeerDependencies, pkg.DevDependencies, pkg.Dependencies} {
		for name, v := range m {
			declared[name] = v
		}
	}
	for name, v := range declared {
		d := &dependency{ecosystem: "node", name: name, declared: v, symbols: map[string]DeclarationLocation{}}
		s.add(d, name)
		c.nodeSurface(d, dir)
	}
}

// nodeSurface reads the declarations of d as Node resolves it from dir: the
// nearest node_modules on the way up to the root, then @types beside it.
func (c *Catalog) nodeSurface(d *dependency, dir string) {
	if strings.Contains(d.name, "..") {
		d.partial("the dependency's name is not a package name")
		return
	}
	for at := dir; ; at = filepath.Dir(at) {
		home := filepath.Join(at, "node_modules", filepath.FromSlash(d.name))
		if _, err := os.Stat(home); err == nil {
			c.nodePackage(d, home, filepath.Join(at, "node_modules"))
			return
		}
		if at == c.root || filepath.Dir(at) == at {
			break
		}
	}
	d.partial("the dependency is not installed for this importer")
}

func (c *Catalog) nodePackage(d *dependency, home, modules string) {
	if !c.inside(home) {
		d.partial("the installed package leads out of the workspace")
		return
	}
	b, err := c.read(filepath.Join(home, "package.json"))
	var pkg packageJSON
	if err != nil || json.Unmarshal(b, &pkg) != nil {
		d.partial("the installed package.json does not read")
		return
	}
	d.installed = pkg.Version
	entry := ""
	for _, e := range []string{pkg.Types, pkg.Typings, "index.d.ts", "index.ts", "src/index.ts"} {
		if e == "" {
			continue
		}
		if p, ok := c.tsFile(filepath.Join(home, filepath.FromSlash(e))); ok {
			entry = p
			break
		}
	}
	if entry == "" {
		typed := filepath.Join(modules, "@types", strings.ReplaceAll(strings.TrimPrefix(d.name, "@"), "/", "__"), "index.d.ts")
		if p, ok := c.tsFile(typed); ok {
			entry = p
		}
	}
	if entry == "" {
		d.partial("the installed package has no TypeScript declarations")
		return
	}
	c.tsExports(d, entry, map[string]bool{})
}

// tsFile is the declaration file a module path names.
func (c *Catalog) tsFile(p string) (string, bool) {
	base := strings.TrimSuffix(strings.TrimSuffix(p, ".js"), ".mjs")
	for _, cand := range []string{p, base + ".d.ts", base + ".ts", base + ".d.mts", filepath.Join(base, "index.d.ts"), filepath.Join(base, "index.ts")} {
		if !strings.HasSuffix(cand, ".ts") && !strings.HasSuffix(cand, ".mts") {
			continue
		}
		if fi, err := os.Stat(cand); err == nil && fi.Mode().IsRegular() {
			return cand, true
		}
	}
	return "", false
}

type tsRegexes struct {
	tsDecl *regexp.Regexp
	tsStar *regexp.Regexp
	tsList *regexp.Regexp
	tsMany *regexp.Regexp
}

var getTSRegexes = sync.OnceValue(func() tsRegexes {
	return tsRegexes{
		tsDecl: regexp.MustCompile(`^export\s+(?:declare\s+)?(?:default\s+)?(?:abstract\s+)?(?:async\s+)?(?:const\s+enum|function\*?|class|interface|type|enum|namespace|const|let|var|module)\s+([A-Za-z_$][\w$]*)`),
		tsStar: regexp.MustCompile(`^export\s+(?:type\s+)?\*\s*(?:as\s+([A-Za-z_$][\w$]*)\s+)?from\s*['"]([^'"]+)['"]`),
		tsList: regexp.MustCompile(`^export\s+(?:type\s+)?\{`),
		tsMany: regexp.MustCompile(`^export\s+(?:declare\s+)?(?:const|let|var)\s+(?:[{\[]|[^=;]*,)`),
	}
})

// tsExports reads file's exports into d, following relative re-exports.
func (c *Catalog) tsExports(d *dependency, file string, seen map[string]bool) {
	if seen[file] {
		return
	}
	if len(seen) >= maxDepFiles {
		d.partial("the package has more declaration files than are read")
		return
	}
	seen[file] = true
	b, err := c.read(file)
	if err != nil {
		d.partial("a declaration file does not read")
		return
	}
	rel := c.rel(file)
	lines := strings.Split(blankComments(string(b)), "\n")
	for i := 0; i < len(lines); i++ {
		text := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(text, "export") {
			if strings.HasPrefix(text, "module.exports") || strings.HasPrefix(text, "exports.") {
				d.partial("the package assigns its exports at run time")
			}
			continue
		}
		if getTSRegexes().tsMany.MatchString(text) {
			d.partial("a declaration names several exports at once")
		}
		if m := getTSRegexes().tsDecl.FindStringSubmatch(text); m != nil {
			d.define(m[1], rel, i+1)
			continue
		}
		if m := getTSRegexes().tsStar.FindStringSubmatch(text); m != nil {
			switch {
			case m[1] != "":
				d.define(m[1], rel, i+1)
			case !strings.HasPrefix(m[2], "."):
				d.partial("it re-exports all of another package, " + m[2])
			default:
				next, ok := c.tsFile(filepath.Join(filepath.Dir(file), filepath.FromSlash(m[2])))
				if !ok {
					d.partial("a re-exported file is missing: " + m[2])
					continue
				}
				c.tsExports(d, next, seen)
			}
			continue
		}
		if getTSRegexes().tsList.MatchString(text) {
			open := strings.Index(lines[i], "{")
			body := lines[i][open+1:]
			line := i
			for {
				part, _, closed := strings.Cut(body, "}")
				for _, item := range strings.Split(part, ",") {
					if words := strings.Fields(item); len(words) > 0 {
						d.define(strings.Trim(words[len(words)-1], `'"`), rel, line+1)
					}
				}
				if closed || line+1 >= len(lines) {
					break
				}
				line++
				body = lines[line]
			}
			i = line
			continue
		}
		if strings.HasPrefix(text, "export =") || strings.HasPrefix(text, "export import") {
			d.partial("it uses an export form that is not read")
		}
	}
}

// blankComments is src with its comments blanked and its lines kept.
func blankComments(src string) string {
	out := []byte(src)
	var quote byte
	for i := 0; i < len(out); i++ {
		ch := out[i]
		switch {
		case quote != 0:
			if ch == '\\' {
				i++
			} else if ch == quote || ch == '\n' && quote != '`' {
				quote = 0
			}
		case ch == '\'' || ch == '"' || ch == '`':
			quote = ch
		case ch == '/' && i+1 < len(out) && out[i+1] == '/':
			for ; i < len(out) && out[i] != '\n'; i++ {
				out[i] = ' '
			}
		case ch == '/' && i+1 < len(out) && out[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			stop := len(out)
			if end >= 0 {
				stop = i + 2 + end + 2
			}
			for ; i < stop; i++ {
				if out[i] != '\n' {
					out[i] = ' '
				}
			}
			i--
		}
	}
	return string(out)
}
