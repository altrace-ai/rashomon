package vulnreach

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	maxKconfigSource = 4 << 20
	maxKconfigFiles  = 256 // sources held read at once
	maxKconfigNamed  = 4   // reasons one verdict states
	maxGuardLines    = 10
)

// kconfigTree says which code of a kernel tree a set of CONFIG_* values
// leaves out of the build. It answers yes only on proof: an option the
// profile does not state, a rule it cannot read and a file no rule names are
// all code that may be built.
type kconfigTree struct {
	absRoot string
	prof    AMIProfile
	dirs    map[string]*kbuildDir
	sources map[string]*guardedSource
}

func newKconfigTree(absRoot string, prof AMIProfile) *kconfigTree {
	return &kconfigTree{absRoot: absRoot, prof: prof, dirs: map[string]*kbuildDir{}, sources: map[string]*guardedSource{}}
}

func (k *kconfigTree) at(rel string) string {
	return filepath.Join(k.absRoot, filepath.FromSlash(rel))
}

func (k *kconfigTree) dirExists(rel string) bool {
	d, err := regfile.OpenDir(k.at(rel))
	if err != nil {
		return false
	}
	_ = d.Close()
	return true
}

// off is whether the profile states cfg and states it unset.
func (k *kconfigTree) off(cfg string) bool {
	on, stated := k.prof.KernelConfigs[cfg]
	return stated && !on
}

// name is cfg as a reason states it: the option the user set, where cfg is
// only the tree's own name for it.
func (k *kconfigTree) name(cfg string) string {
	if cfg == cfgSMBServer && k.off(cfgKSMBD) {
		return cfgKSMBD + "=n (" + cfgSMBServer + ")"
	}
	if k.off(cfg) {
		return cfg + "=n"
	}
	return cfg + "=y"
}

// disabled is whether every one of targets is left out, and why.
func (k *kconfigTree) disabled(targets []codeTarget) (string, bool) {
	var why []string
	for _, t := range targets {
		reason, off := k.isFileDisabledByMakefile(t.file)
		if !off {
			reason, off = k.guardedOut(t)
		}
		if !off {
			return "", false
		}
		if !slices.Contains(why, reason) {
			why = append(why, reason)
		}
	}
	return strings.Join(why[:min(len(why), maxKconfigNamed)], "; "), len(why) > 0
}

// dirsDisabled is whether each of dirs the tree has is left out whole.
func (k *kconfigTree) dirsDisabled(dirs []string) (string, bool) {
	why := ""
	for _, d := range dirs {
		if !k.dirExists(d) {
			continue
		}
		reason, off := k.dirDisabled(d)
		if !off {
			return "", false
		}
		if why == "" {
			why = reason
		}
	}
	return why, why != ""
}

// kbuildClause is one conditional rule that builds a target: with none of
// cfgs set, it does not.
type kbuildClause struct {
	cfgs []string
	mod  string // the composite object it is a part of, "" for obj- and lib-
}

// kbuildDir is what a directory's Makefile and Kbuild build.
type kbuildDir struct {
	src     string // the files read, for a reason
	always  map[string]bool
	clauses map[string][]kbuildClause
	opaque  bool // a rule makes names this does not follow
}

func (k *kconfigTree) dir(rel string) *kbuildDir {
	if d := k.dirs[rel]; d != nil {
		return d
	}
	d := &kbuildDir{always: map[string]bool{}, clauses: map[string][]kbuildClause{}}
	k.dirs[rel] = d
	for _, name := range [...]string{"Kbuild", "Makefile"} {
		data, err := regfile.ReadCapped(k.at(path.Join(rel, name)), maxKconfigSource)
		if err != nil {
			continue
		}
		if d.src != "" {
			d.src += ", "
		}
		d.src += path.Join(rel, name)
		text := strings.ReplaceAll(strings.ReplaceAll(string(data), "\r\n", "\n"), "\\\n", " ")
		for line := range strings.Lines(text) {
			line, _, _ = strings.Cut(line, "#")
			d.rule(line)
		}
	}
	return d
}

// rule reads one assignment. Whatever it does not know the meaning of builds
// the objects it names always, which can only keep code in.
func (d *kbuildDir) rule(line string) {
	lhs, rhs, ok := strings.Cut(line, "=")
	if !ok || strings.HasPrefix(line, "\t") {
		return
	}
	for _, fn := range [...]string{"patsubst", "wildcard", "addsuffix", "foreach", "%.o"} {
		if strings.Contains(rhs, fn) {
			d.opaque = true
		}
	}
	lhs = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(lhs), "+:?"))
	stem, sel, _ := strings.Cut(lhs, "-$(")
	cfgs := []string(nil)
	if sel != "" {
		cfgs = selectorConfigs("$(" + sel)
	} else if at := strings.LastIndexByte(lhs, '-'); at > 0 {
		stem, sel = lhs[:at], lhs[at+1:]
	}
	object := stem == "obj" || stem == "lib"
	member := !object && (len(cfgs) > 0 || sel == "y" || sel == "m" || sel == "objs")
	for _, tok := range strings.Fields(rhs) {
		tok = strings.Trim(tok, "$(),")
		if at := strings.IndexByte(tok, '/'); at >= 0 && at < len(tok)-1 {
			d.always[tok[:at+1]] = true // a path below a directory builds in it
			continue
		}
		switch {
		case !strings.HasSuffix(tok, "/") && !strings.HasSuffix(tok, ".o"):
		case object && len(cfgs) > 0:
			d.clauses[tok] = append(d.clauses[tok], kbuildClause{cfgs: cfgs})
		case member && strings.HasSuffix(tok, ".o"):
			d.clauses[tok] = append(d.clauses[tok], kbuildClause{cfgs: cfgs, mod: stem + ".o"})
		default:
			d.always[tok] = true
		}
	}
}

// selectorConfigs is the options a rule's $(CONFIG_X) is, one or several side
// by side; nil for any other expression, which then guards nothing.
func selectorConfigs(sel string) []string {
	var out []string
	for sel = strings.TrimSpace(sel); sel != ""; {
		body, rest, ok := strings.Cut(strings.TrimPrefix(sel, "$(subst m,y,"), ")")
		if strings.HasPrefix(sel, "$(subst m,y,") {
			rest, ok = strings.CutPrefix(rest, ")")
		}
		name, _, _ := strings.Cut(strings.TrimPrefix(body, "$("), ":")
		if !ok || !strings.HasPrefix(body, "$(") || !isConfigName(name) {
			return nil
		}
		out, sel = append(out, name), rest
	}
	return out
}

func isConfigName(s string) bool {
	name, ok := strings.CutPrefix(s, "CONFIG_")
	if !ok || name == "" {
		return false
	}
	for i := range len(name) {
		if !isIdentByte(name[i]) {
			return false
		}
	}
	return true
}

// targetOff is whether every rule that builds target needs an option the
// profile states unset. A target no rule names is not known to be off.
func (k *kconfigTree) targetOff(d *kbuildDir, target string, depth int) (string, bool) {
	rules := d.clauses[target]
	if d.opaque || d.always[target] || len(rules) == 0 || depth > 8 {
		return "", false
	}
	why := ""
	for _, c := range rules {
		reason, off := "", len(c.cfgs) > 0
		for _, cfg := range c.cfgs {
			off = off && k.off(cfg)
		}
		if off {
			names := make([]string, 0, len(c.cfgs))
			for _, cfg := range c.cfgs {
				names = append(names, k.name(cfg))
			}
			reason = strings.Join(names, ", ") + " (Makefile guard in " + d.src + ")"
		} else if c.mod != "" && c.mod != target {
			reason, off = k.targetOff(d, c.mod, depth+1)
		}
		if !off {
			return "", false
		}
		if why == "" {
			why = reason
		} else if !strings.Contains(why, reason) {
			why += ", " + reason
		}
	}
	return why, true
}

// dirDisabled is whether the build never enters rel, by the rules of any
// directory above it.
func (k *kconfigTree) dirDisabled(rel string) (string, bool) {
	parent := "."
	for step := range strings.SplitSeq(rel, "/") {
		if step == "" || step == "." || step == ".." {
			return "", false
		}
		if reason, off := k.targetOff(k.dir(parent), step+"/", 0); off {
			return reason, true
		}
		parent = path.Join(parent, step)
	}
	return "", false
}

// isFileDisabledByMakefile is whether the rules leave out the directory of
// rel, or, for a source that is compiled by itself, its object.
func (k *kconfigTree) isFileDisabledByMakefile(rel string) (string, bool) {
	dir := path.Dir(rel)
	if dir != "." {
		if reason, off := k.dirDisabled(dir); off {
			return reason, true
		}
	}
	base := path.Base(rel)
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 || base[dot+1:] != "c" {
		return "", false
	}
	return k.targetOff(k.dir(dir), base[:dot]+".o", 0)
}
