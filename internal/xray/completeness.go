package xray

import (
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
	"github.com/altrace-ai/rashomon/v2/internal/ui/graphview"
)

// scanEntries bounds the files and directories scanCompleteness reads the
// names of. A repository of thirty thousand files is under it, so its counts
// are whole and not a least.
const scanEntries = 50000

// scanCompleteness is what the disk says that the index does not: the source
// files under root no reader covers, by the names of the files alone, and the
// runtimes the project's own files pin. It writes nothing, runs nothing and
// goes through no link. graphview.Complete cleans it and cuts it to size.
func scanCompleteness(root string) *graphview.Completeness {
	return scanUpTo(root, scanEntries)
}

// scanUpTo is scanCompleteness with the bound as a parameter.
func scanUpTo(root string, left int) *graphview.Completeness {
	reg := index.Wire()
	c := &graphview.Completeness{LangName: reg.Name}
	unclaimed, ecos := map[string]int{}, map[lang.Ecosystem]bool{}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real // a walk does not enter a root that is itself a link
	}
	_ = filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error { // what cannot be read is not counted
		if left--; left < 0 {
			c.ScanTruncated = true
			return fs.SkipAll
		}
		if err != nil {
			return nil
		}
		if e.IsDir() {
			if p != root && notOurs(e.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(p))
		rel, err := filepath.Rel(root, p)
		if err != nil || !e.Type().IsRegular() || !lang.IsSourceExt(ext) {
			return nil
		}
		rel = filepath.ToSlash(rel)
		c.SourceFiles++
		if eco := lang.EcosystemOf(rel); eco != 0 {
			ecos[eco] = true
		}
		if _, ok := reg.For(root, rel); !ok {
			unclaimed[ext]++
			c.UnclaimedFiles++
		}
		return nil
	})
	for ext, n := range unclaimed {
		c.UnclaimedExts = append(c.UnclaimedExts, graphview.ExtCount{Ext: ext, Files: n})
	}
	sort.Slice(c.UnclaimedExts, func(i, j int) bool {
		a, b := c.UnclaimedExts[i], c.UnclaimedExts[j]
		if a.Files != b.Files {
			return a.Files > b.Files
		}
		return a.Ext < b.Ext
	})
	t := toolchain.Open(root)
	c.Runtimes = runtimesOf(t, ecos)
	// The note has a clause to a language, so two on one runtime say one twice.
	c.Preflight = strings.Join(slices.Compact(strings.Split(lang.ToolchainPreflightNote(t), "; ")), "; ")
	return c
}

// notOurs is a directory of what the project did not write, by its name.
func notOurs(name string) bool {
	return strings.HasPrefix(name, ".") || slices.Contains([]string{"node_modules", "__pycache__", "vendor", "dist", "build"}, name)
}

// runtimesOf is what the files at t's root pin of each runtime in ecos, which
// the source files are of, and of each one a file at the root may pin.
func runtimesOf(t *toolchain.Tree, ecos map[lang.Ecosystem]bool) []graphview.RuntimeInfo {
	for _, name := range t.List(".") {
		for _, eco := range lang.PinningEcosystems(name) {
			ecos[eco] = true
		}
	}
	order := make([]lang.Ecosystem, 0, len(ecos))
	for eco := range ecos {
		order = append(order, eco)
	}
	slices.Sort(order)
	var out []graphview.RuntimeInfo
	for _, eco := range order {
		pins := lang.ReadRuntimePins(t, eco, "x") // "x": any file at the root
		floor, ok := pins.EffectiveFloor()
		if !ok && pins.Edition == 0 {
			continue
		}
		r := graphview.RuntimeInfo{Name: eco.Name(), Floor: floor.Version.String(), Source: floor.Source,
			Edition: pins.Edition, EditionSource: pins.EditionSource}
		// Two languages may run on one runtime, which is said once.
		if slices.ContainsFunc(out, func(o graphview.RuntimeInfo) bool { return o.Name == r.Name }) {
			continue
		}
		for _, p := range pins.Disagreements() {
			if d := p.Source + " " + p.Version.String(); !slices.Contains(r.Disagree, d) {
				r.Disagree = append(r.Disagree, d)
			}
		}
		out = append(out, r)
	}
	return out
}
