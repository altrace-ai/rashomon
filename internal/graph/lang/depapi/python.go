package depapi

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// pythonKey is a distribution's name as Python compares names.
func pythonKey(name string) string {
	return strings.NewReplacer("-", "_", ".", "_").Replace(strings.ToLower(name))
}

type pyRegexes struct {
	pyRequirement *regexp.Regexp
	pyQuoted      *regexp.Regexp
	pyDef         *regexp.Regexp
	pyAssign      *regexp.Regexp
	pyAnnotated   *regexp.Regexp
	pyFrom        *regexp.Regexp
	pyNested      *regexp.Regexp
}

var getPyRegexes = sync.OnceValue(func() pyRegexes {
	return pyRegexes{
		pyRequirement: regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*)\s*(?:\[[^\]]*\])?\s*(.*)$`),
		pyQuoted:      regexp.MustCompile(`"([^"]*)"|'([^']*)'`),
		pyDef:         regexp.MustCompile(`^(?:async\s+)?(?:def|class)\s+([A-Za-z_]\w*)`),
		pyAssign:      regexp.MustCompile(`^([A-Za-z_]\w*)\s*(?::[^=]*)?(?:=[^=]|=$)`),
		pyAnnotated:   regexp.MustCompile(`^([A-Za-z_]\w*)\s*:\s*\S`),
		pyFrom:        regexp.MustCompile(`^from\s+(\.*)([\w.]*)\s+import\s+(.*)$`),
		pyNested:      regexp.MustCompile(`^\s+(?:(?:async\s+)?def\s|class\s|from\s|import\s|[A-Za-z_]\w*\s*=[^=])`),
	}
})

// requirements is each distribution the importer's requirements.txt and
// pyproject.toml declare, with its version constraint.
func (c *Catalog) requirements(s *snapshot, dir string) map[string]string {
	out := map[string]string{}
	add := func(spec string) {
		spec, _, _ = strings.Cut(spec, "#")
		spec, _, _ = strings.Cut(spec, ";")
		if m := getPyRegexes().pyRequirement.FindStringSubmatch(strings.TrimSpace(spec)); m != nil {
			if v := strings.TrimSpace(m[2]); v != "" || out[m[1]] == "" {
				out[m[1]] = v
			}
		}
	}
	for _, line := range strings.Split(string(c.manifest(s, dir, "requirements.txt")), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "-") {
			add(line)
		}
	}
	section, inList := "", false
	for _, line := range strings.Split(string(c.manifest(s, dir, "pyproject.toml")), "\n") {
		text := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(text, "#"):
		case !inList && strings.HasPrefix(text, "["):
			section = strings.Trim(text, "[] ")
		case inList || section == "project" && strings.HasPrefix(text, "dependencies") ||
			section == "project.optional-dependencies" && strings.Contains(text, "["):
			if !inList {
				_, text, _ = strings.Cut(text, "[")
				inList = true
			}
			for _, m := range getPyRegexes().pyQuoted.FindAllStringSubmatch(text, -1) {
				add(m[1] + m[2])
			}
			// The list closes at a ] outside every quoted requirement.
			if strings.Contains(getPyRegexes().pyQuoted.ReplaceAllString(text, ""), "]") {
				inList = false
			}
		case strings.HasPrefix(section, "tool.poetry") && strings.HasSuffix(section, "dependencies"):
			name, value, ok := strings.Cut(text, "=")
			if name = strings.TrimSpace(name); !ok || name == "python" || name == "" {
				continue
			}
			if m := getPyRegexes().pyQuoted.FindStringSubmatch(value); m != nil {
				out[name] = m[1] + m[2]
			} else {
				out[name] = ""
			}
		}
	}
	return out
}

// sitePackages is where Python packages of the importer at dir may be, nearest
// first: its own directories, then each one's above it up to the root.
func (c *Catalog) sitePackages(dir string) []string {
	var out []string
	for at := dir; ; at = filepath.Dir(at) {
		for _, env := range []string{".venv", "venv"} {
			found, _ := filepath.Glob(filepath.Join(at, env, "lib", "python*", "site-packages"))
			out = append(out, found...)
		}
		out = append(out, filepath.Join(at, "site-packages"), filepath.Join(at, "vendor"))
		if at == c.root || filepath.Dir(at) == at {
			return out
		}
	}
}

func (c *Catalog) scanPython(s *snapshot, dir string) {
	declared := c.requirements(s, dir)
	if len(declared) == 0 {
		return
	}
	sites := c.sitePackages(dir)
	for name, constraint := range declared {
		d := &dependency{ecosystem: "python", name: name, declared: constraint, symbols: map[string]DeclarationLocation{}}
		key := pythonKey(name)
		s.add(d, name, key)
		c.pythonSurface(s, d, key, sites)
	}
}

// pythonSurface finds d's installed version and module in the first of sites
// that has either.
func (c *Catalog) pythonSurface(s *snapshot, d *dependency, key string, sites []string) {
	for _, site := range sites {
		entries, err := os.ReadDir(site)
		if err != nil || !c.inside(site) {
			continue
		}
		module, info := key, ""
		for _, e := range entries {
			stem, ok := strings.CutSuffix(e.Name(), ".dist-info")
			if !ok {
				continue
			}
			if dist, version, ok := strings.Cut(stem, "-"); ok && pythonKey(dist) == key {
				d.installed, info = version, filepath.Join(site, e.Name())
			}
		}
		if info != "" {
			if b, err := c.read(filepath.Join(info, "top_level.txt")); err == nil {
				tops := strings.Fields(string(b))
				if len(tops) > 0 && !slices.Contains(tops, key) {
					module = tops[0]
				}
			}
		}
		if strings.ContainsAny(module, `/\`) {
			continue
		}
		entry, ok := pyModule(filepath.Join(site, module))
		if !ok {
			if info != "" {
				break
			}
			continue
		}
		s.add(d, module)
		c.pyExports(d, entry, map[string]bool{})
		return
	}
	d.partial("the dependency's module is not installed for this importer")
}

// pyModule is the file of the module at p, a stub before its source.
func pyModule(p string) (string, bool) {
	for _, cand := range []string{filepath.Join(p, "__init__.pyi"), filepath.Join(p, "__init__.py"), p + ".pyi", p + ".py"} {
		if fi, err := os.Stat(cand); err == nil && fi.Mode().IsRegular() {
			return cand, true
		}
	}
	return "", false
}

// pyExports reads the module-level names of file into d, and for a package the
// names of its submodules.
func (c *Catalog) pyExports(d *dependency, file string, seen map[string]bool) {
	if seen[file] {
		return
	}
	if len(seen) >= maxDepFiles {
		d.partial("the package has more modules than are read")
		return
	}
	seen[file] = true
	b, err := c.read(file)
	if err != nil {
		d.partial("a module does not read")
		return
	}
	rel := c.rel(file)
	if base := filepath.Base(file); len(seen) == 1 && strings.HasPrefix(base, "__init__.") {
		c.pySubmodules(d, filepath.Dir(file))
	}
	lines, docs := pyLines(string(b))
	guarded := false
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if line == "" {
			continue
		}
		if line[0] == ' ' || line[0] == '\t' {
			if guarded && getPyRegexes().pyNested.MatchString(line) {
				d.partial("it declares names under a condition")
			}
			continue
		}
		first, _, _ := strings.Cut(strings.TrimSuffix(line, ":"), " ")
		guarded = slices.Contains([]string{"if", "elif", "else", "try", "except", "finally", "with", "for", "while"}, first)
		if strings.HasPrefix(line, "__all__") {
			// Its names are exports whether or not a declaration is seen.
			for j := i; j < len(lines); j++ {
				for _, m := range getPyRegexes().pyQuoted.FindAllStringSubmatch(docs[j], -1) {
					d.define(m[1]+m[2], rel, j+1)
				}
				if strings.Contains(lines[j], "]") || strings.Contains(lines[j], ")") {
					break
				}
			}
			continue
		}
		if m := getPyRegexes().pyDef.FindStringSubmatch(line); m != nil {
			if m[1] == "__getattr__" {
				d.partial("it makes attributes at run time (__getattr__)")
			}
			d.define(m[1], rel, i+1)
			continue
		}
		if m := getPyRegexes().pyFrom.FindStringSubmatch(line); m != nil {
			names, last := m[3], i
			if strings.HasPrefix(names, "(") {
				for !strings.Contains(names, ")") && last+1 < len(lines) {
					last++
					names += " " + lines[last]
				}
			}
			if strings.TrimSpace(names) == "*" {
				c.pyStar(d, file, m[1], m[2], seen)
				continue
			}
			for _, item := range strings.Split(strings.Trim(names, "() \\"), ",") {
				if words := strings.Fields(item); len(words) > 0 {
					d.define(words[len(words)-1], rel, i+1)
				}
			}
			i = last
			continue
		}
		if rest, ok := strings.CutPrefix(line, "import "); ok {
			for _, item := range strings.Split(rest, ",") {
				if words := strings.Fields(item); len(words) > 0 {
					name := words[len(words)-1]
					if len(words) == 1 {
						name, _, _ = strings.Cut(name, ".")
					}
					d.define(name, rel, i+1)
				}
			}
			continue
		}
		if m := getPyRegexes().pyAssign.FindStringSubmatch(line); m != nil {
			d.define(m[1], rel, i+1)
		} else if m := getPyRegexes().pyAnnotated.FindStringSubmatch(line); m != nil && !guarded && first != "class" {
			d.define(m[1], rel, i+1)
		}
		if strings.HasPrefix(line, "globals()") || strings.Contains(line, "sys.modules[__name__]") {
			d.partial("it makes names at run time")
		}
	}
}

// pyStar follows `from .x import *`; one from outside the package is not read.
func (c *Catalog) pyStar(d *dependency, file, dots, module string, seen map[string]bool) {
	if dots == "" {
		d.partial("it imports all of another module, " + module)
		return
	}
	at := filepath.Dir(file)
	for range len(dots) - 1 {
		at = filepath.Dir(at)
	}
	next, ok := pyModule(filepath.Join(at, filepath.FromSlash(strings.ReplaceAll(module, ".", "/"))))
	if !ok {
		d.partial("a star-imported module is missing: " + dots + module)
		return
	}
	c.pyExports(d, next, seen)
}

// pySubmodules are importable from their package by name.
func (c *Catalog) pySubmodules(d *dependency, dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		d.partial("the package directory does not read")
		return
	}
	for _, e := range entries {
		name, p := e.Name(), filepath.Join(dir, e.Name())
		if e.IsDir() {
			if f, ok := pyModule(p); ok {
				d.define(name, c.rel(f), 1)
			}
			continue
		}
		ext := filepath.Ext(name)
		switch stem := strings.TrimSuffix(name, ext); {
		case strings.HasPrefix(stem, "__"):
		case ext == ".py" || ext == ".pyi":
			d.define(stem, c.rel(p), 1)
		case ext == ".so" || ext == ".pyd":
			stem, _, _ = strings.Cut(stem, ".")
			d.define(stem, c.rel(p), 1)
		}
	}
}

// pyLines is src by line twice over: code with its comments and the insides of
// its strings blanked, and text with only comments and triple-quoted strings
// blanked, for the names __all__ quotes.
func pyLines(src string) (code, text []string) {
	a, b := []byte(src), []byte(src)
	blank := func(x []byte, i int) {
		if x[i] != '\n' {
			x[i] = ' '
		}
	}
	for i := 0; i < len(src); i++ {
		switch ch := src[i]; {
		case ch == '#':
			for ; i < len(src) && src[i] != '\n'; i++ {
				blank(a, i)
				blank(b, i)
			}
		case ch == '"' || ch == '\'':
			q := src[i : i+1]
			if triple := strings.Repeat(q, 3); strings.HasPrefix(src[i:], triple) {
				end := strings.Index(src[i+3:], triple)
				stop := len(src)
				if end >= 0 {
					stop = i + 3 + end + 3
				}
				for ; i < stop; i++ {
					blank(a, i)
					blank(b, i)
				}
				i--
				continue
			}
			for i++; i < len(src) && src[i] != ch && src[i] != '\n'; i++ {
				blank(a, i)
				if src[i] == '\\' && i+1 < len(src) {
					i++
					blank(a, i)
				}
			}
		}
	}
	return strings.Split(string(a), "\n"), strings.Split(string(b), "\n")
}
