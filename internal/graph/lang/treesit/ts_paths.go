package treesit

import (
	"bytes"
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/v2/internal/rootio"
)

// The caps on a project's configuration: the files read for one, each a parent
// of the one before, the aliases with a star in them, the places one alias
// may lie at, and the bytes of one such place or of the base. Each is looked at,
// or spelled, for every import, and no project nears them.
const (
	maxTSConfigs    = 8
	maxTSStars      = 512
	maxTSPlaces     = 16
	maxTSPlaceBytes = 256
)

// tsPathConfig is what a project's configuration says of where a name that is
// no relative path lies: at the places its alias gives, or under base where
// based. stars are the aliases with a star, the longest before it first.
type tsPathConfig struct {
	base  string
	based bool
	exact map[string][]string
	stars []tsAlias
}

// tsAlias is an alias with a star in it: what stands before and after the
// star, and the places it may lie at, a star in each for what the star took.
type tsAlias struct {
	before, after string
	to            []string
}

// stemsTS is the path to of a module, and to less the suffix it is written or
// compiled with.
func stemsTS(to string) []string {
	for _, s := range [...]string{".d.ts", ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts"} {
		if less, ok := strings.CutSuffix(to, s); ok {
			return []string{to, less}
		}
	}
	return []string{to}
}

// matchesAlias reports whether spec matches a configured compilerOptions.paths
// exact or non-catch-all wildcard alias, whether or not the target file exists.
func (c *tsPathConfig) matchesAlias(spec string) bool {
	if c == nil || spec == "" {
		return false
	}
	if to, ok := c.exact[spec]; ok && len(to) > 0 {
		return true
	}
	for _, a := range c.stars {
		if (a.before != "" || a.after != "") && len(a.to) > 0 &&
			len(spec) >= len(a.before)+len(a.after) &&
			strings.HasPrefix(spec, a.before) && strings.HasSuffix(spec, a.after) {
			return true
		}
	}
	return false
}

// before is the places the configuration says spec may lie at, and after them
// those of rest, as one list: an import ends at the first there is.
func (c *tsPathConfig) before(spec string, rest [][]string) [][]string {
	if c == nil {
		return rest
	}
	var alts []string
	to, ok := c.exact[spec]
	star := ""
	for i := 0; i < len(c.stars) && !ok; i++ {
		a := c.stars[i]
		if ok = len(spec) >= len(a.before)+len(a.after) && strings.HasPrefix(spec, a.before) && strings.HasSuffix(spec, a.after); ok {
			to, star = a.to, spec[len(a.before):len(spec)-len(a.after)]
		}
	}
	for _, t := range to {
		alts = append(alts, stemsTS(path.Join(c.base, strings.Replace(t, "*", star, 1)))...)
	}
	if c.based && !path.IsAbs(spec) {
		alts = append(alts, stemsTS(path.Join(c.base, spec))...)
	}
	for _, r := range rest {
		alts = append(alts, r...)
	}
	if len(alts) == 0 {
		return nil
	}
	return [][]string{alts}
}

// AliasesUnder is the Aliases of a hook under root, nil for a language that has
// none. It reads nothing until a unit is asked of, and each directory's
// configuration once, through a root opened at root, so a link that leaves the
// repository is not followed. More than one goroutine may ask.
func (r Resolver) AliasesUnder(root string) func(unit string) *tsPathConfig {
	if r.Of != "ts" {
		return nil
	}
	var mu sync.Mutex
	read := map[string]*tsPathConfig{}
	return func(unit string) *tsPathConfig {
		mu.Lock()
		defer mu.Unlock()
		if c, ok := read[path.Clean(unit)]; ok {
			return c
		}
		rt, err := os.OpenRoot(root)
		if err != nil {
			return nil
		}
		defer rt.Close() //nolint:errcheck // the root holds only a directory handle
		return tsPathsOf(rt, unit, read)
	}
}

// aliasesIn is the Aliases of one Extract, which holds rt open.
func (r Resolver) aliasesIn(rt *os.Root) func(unit string) *tsPathConfig {
	if r.Of != "ts" {
		return nil
	}
	read := map[string]*tsPathConfig{}
	return func(unit string) *tsPathConfig { return tsPathsOf(rt, unit, read) }
}

// tsPathsOf is the configuration of the unit u: the nearest one, from the
// unit's directory up to the root, or nil. One that does not read is none. read
// keeps the answer of each directory passed, so units under one configuration
// read it once.
func tsPathsOf(rt *os.Root, u string, read map[string]*tsPathConfig) *tsPathConfig {
	var c *tsPathConfig
	var passed []string
	for dir := path.Clean(u); ; dir = path.Dir(dir) {
		if known, ok := read[dir]; ok {
			c = known
			break
		}
		passed = append(passed, dir)
		if own, ok := ownTSConfig(rt, dir); ok {
			c = own.paths()
			break
		}
		if dir == "." || dir == "/" {
			break
		}
	}
	for _, dir := range passed {
		read[dir] = c
	}
	return c
}

// ownTSConfig is the configuration in the directory dir itself.
func ownTSConfig(rt *os.Root, dir string) (tsConfig, bool) {
	for _, name := range [...]string{"tsconfig.json", "jsconfig.json"} {
		if c, ok := readTSConfig(rt, path.Join(dir, name), map[string]bool{}); ok {
			return c, true
		}
	}
	return tsConfig{}, false
}

// tsConfig is what one file and those it extends say: the base directory where
// one is stated, and the aliases, with the directory of the file they are in.
type tsConfig struct {
	base    *string
	aliases map[string][]string
	dir     string
}

// readTSConfig reads the configuration at file and what it extends by a
// relative path, what it says itself before that. seen is the files read for
// it: one is read once, so two that extend each other end.
func readTSConfig(rt *os.Root, file string, seen map[string]bool) (tsConfig, bool) {
	if seen[file] || len(seen) >= maxTSConfigs || file == ".." || strings.HasPrefix(file, "../") {
		return tsConfig{}, false
	}
	seen[file] = true
	b, err := rootio.ReadRegular(rt, filepath.FromSlash(file), maxSourceBytes)
	if err != nil {
		return tsConfig{}, false
	}
	var says struct {
		Extends         json.RawMessage `json:"extends"`
		CompilerOptions struct {
			BaseURL *string             `json:"baseUrl"`
			Paths   map[string][]string `json:"paths"`
		} `json:"compilerOptions"`
	}
	if json.Unmarshal(plainJSON(b), &says) != nil {
		return tsConfig{}, false
	}
	var parents []string // one path, or a list whose later ones stand first
	if one := ""; json.Unmarshal(says.Extends, &one) == nil {
		parents = []string{one}
	} else if json.Unmarshal(says.Extends, &parents) != nil {
		parents = nil
	}
	var out tsConfig
	dir := path.Dir(file)
	for _, p := range parents {
		if !strings.HasPrefix(p, "./") && !strings.HasPrefix(p, "../") {
			continue // a package's
		}
		if !strings.HasSuffix(p, ".json") {
			p += ".json"
		}
		if from, ok := readTSConfig(rt, path.Join(dir, p), seen); ok {
			out = from.under(out)
		}
	}
	own := tsConfig{aliases: says.CompilerOptions.Paths, dir: dir}
	if base := says.CompilerOptions.BaseURL; base != nil && len(*base) <= maxTSPlaceBytes && !path.IsAbs(*base) {
		at := path.Join(dir, *base)
		own.base = &at
	}
	return own.under(out), true
}

// under is c, with what it does not say taken from parent.
func (c tsConfig) under(parent tsConfig) tsConfig {
	if c.base == nil {
		c.base = parent.base
	}
	if c.aliases == nil {
		c.aliases, c.dir = parent.aliases, parent.dir
	}
	return c
}

// paths is c as imports are held to it, nil where it says nothing of them.
func (c tsConfig) paths() *tsPathConfig {
	if c.base == nil && len(c.aliases) == 0 {
		return nil
	}
	out := &tsPathConfig{base: c.dir, exact: map[string][]string{}}
	if c.base != nil {
		out.base, out.based = *c.base, true
	}
	for name, to := range c.aliases {
		to = slices.DeleteFunc(slices.Clone(to), func(t string) bool { return t == "" || len(t) > maxTSPlaceBytes || path.IsAbs(t) })
		to = to[:min(len(to), maxTSPlaces)]
		if before, after, star := strings.Cut(name, "*"); star {
			out.stars = append(out.stars, tsAlias{before, after, to})
		} else {
			out.exact[name] = to
		}
	}
	slices.SortFunc(out.stars, func(a, b tsAlias) int {
		if len(a.before) != len(b.before) {
			return len(b.before) - len(a.before)
		}
		return strings.Compare(a.before+"*"+a.after, b.before+"*"+b.after)
	})
	out.stars = out.stars[:min(len(out.stars), maxTSStars)]
	return out
}

// plainJSON is b, which may hold comments and a comma before a closing
// bracket, as JSON, which holds neither. What a string holds stays.
func plainJSON(b []byte) []byte {
	b = bytes.TrimPrefix(b, []byte(bom))
	out := make([]byte, 0, len(b))
	last := -1 // in out, the last byte that is not white space
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case c == '"':
			end := i + 1
			for end < len(b) && b[end] != '"' {
				if b[end] == '\\' {
					end++
				}
				end++
			}
			end = min(end+1, len(b))
			out = append(out, b[i:end]...)
			i, last = end-1, len(out)-1
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			if n := bytes.IndexByte(b[i:], '\n'); n >= 0 {
				i += n
			} else {
				i = len(b)
			}
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			if n := bytes.Index(b[i+2:], []byte("*/")); n >= 0 {
				i += n + 3
			} else {
				i = len(b)
			}
		default:
			if (c == '}' || c == ']') && last >= 0 && out[last] == ',' {
				out[last] = ' '
			}
			out = append(out, c)
			if c != ' ' && c != '\t' && c != '\r' && c != '\n' {
				last = len(out) - 1
			}
		}
	}
	return out
}

// maxBarrel is how many modules a name is looked for through the ones that
// give every name of others. A module of a hundred such lines is common, and
// the reader of calls follows few of them (exportTS).
const maxBarrel = 256

// barrelEnd is what a name a module gives is: a name the module at stem gives
// of its own, or, for the name "", that module whole. It is found where stem
// is not "".
type barrelEnd struct{ stem, name string }

// barrelsTS follows the names files take from modules that only pass them on,
// where the reader of calls does not: past the first few modules a barrel
// names, and to a module given whole under a name. What is found is written
// where that reader looks: as a name the barrel gives, or takes.
func (x *symIndex) barrelsTS(files []scanned) {
	if x.sp.lang != "ts" {
		return
	}
	type gives struct {
		m    *module
		name string
	}
	ends, stars := map[gives]barrelEnd{}, map[*module][]*module{}
	var given, taken []func() // done last, so that no answer rests on another
	follow := func(m *module, b binding) {
		if _, ok := x.exportTS(m, b); ok {
			return
		}
		from := x.moduleOf(m, b.spec)
		if from == nil {
			return
		}
		key := gives{from, b.name}
		end, ok := ends[key]
		if !ok {
			end = x.barrelTS(from, b.name, stars)
			ends[key] = end
			if end.stem != "" && end.name != "" {
				given = append(given, func() {
					from.exports[key.name] = binding{local: key.name, name: end.name, spec: fromTo(from.at, end.stem)}
				})
			}
		}
		if end.stem != "" && end.name == "" && b.local != "" {
			taken = append(taken, func() { m.binds[b.local] = binding{local: b.local, spec: fromTo(m.at, end.stem)} })
		}
	}
	for _, s := range files {
		m := x.modules[s.at.stem]
		for _, b := range s.f.binds {
			if b.name != "" && b.local != "*" {
				follow(m, b)
			}
		}
		for _, c := range s.f.calls {
			if b, ok := m.binds[c.Recv]; ok && c.Recv != "" && b.name == "" {
				follow(m, binding{name: c.Name, spec: b.spec})
			}
		}
	}
	for _, do := range append(given, taken...) {
		do()
	}
}

// moduleOf is the module spec names from m, nil for none read.
func (x *symIndex) moduleOf(m *module, spec string) *module {
	stem, ok := x.moduleTS(m.at, spec)
	if !ok {
		return nil
	}
	return x.modules[stem]
}

// barrelTS is what the module m gives as name, the modules it takes names of
// looked through nearest first, each once. stars keeps the modules each gives
// every name of.
func (x *symIndex) barrelTS(m *module, name string, stars map[*module][]*module) barrelEnd {
	type step struct {
		m    *module
		name string
	}
	todo, seen := []step{{m, name}}, map[step]bool{{m, name}: true}
	push := func(m *module, name string) {
		if s := (step{m, name}); m != nil && !seen[s] && len(todo) < maxBarrel {
			seen[s] = true
			todo = append(todo, s)
		}
	}
	for n := 0; n < len(todo); n++ {
		m, name := todo[n].m, todo[n].name
		if name == "" {
			return barrelEnd{m.at.stem, ""}
		}
		e, ok := m.exports[name]
		if !ok {
			e = binding{name: name}
		}
		if e.spec != "" {
			push(x.moduleOf(m, e.spec), e.name)
			continue
		}
		if _, own := x.sym(m.at.stem, e.name, "func", "class"); own {
			return barrelEnd{m.at.stem, name}
		}
		if ok {
			if b, taken := m.binds[e.name]; taken {
				push(x.moduleOf(m, b.spec), b.name)
			}
			continue
		}
		if name == "default" {
			continue // a star gives every name but this one
		}
		of, known := stars[m]
		if !known {
			for _, s := range m.stars[:min(len(m.stars), maxBarrel)] {
				of = append(of, x.moduleOf(m, s.spec))
			}
			stars[m] = of
		}
		for _, o := range of {
			push(o, name)
		}
	}
	return barrelEnd{}
}

// fromTo is the relative path an import in the file at at names the module at
// stem by.
func fromTo(at place, stem string) string {
	up := 0
	if dir := at.dir(); dir != "." {
		up = strings.Count(dir, "/") + 1
	}
	return "./" + strings.Repeat("../", up) + stem
}
