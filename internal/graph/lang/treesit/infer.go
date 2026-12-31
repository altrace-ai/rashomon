package treesit

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// The words of an inferred unit's rule.
const (
	ruleNearest   = "a project (the nearest manifest at or above its source)"
	ruleOutermost = "a project (the topmost manifest above its source)"
	ruleBare      = "the repository, one project"
	fromBare      = "the repository root, which holds no manifest"
)

// Infer is InferAmong with no project of another language.
func (r Resolver) Infer(files []string) lang.Inferred { return r.InferAmong(files, nil) }

// manifestsOf is the project manifest names of language of. C/C++ and
// TypeScript/JavaScript additionally recognize SCons, GYP, Autoconf, Deno and
// TS/JS config roots while keeping spec.manifests[0] unchanged for package-name
// readers.
func manifestsOf(of string) []string {
	switch of {
	case "cpp":
		return []string{"CMakeLists.txt", "meson.build", "SConstruct", "SCsub", "node.gyp", "configure.ac"}
	case "ts":
		return []string{"package.json", "node.gyp", "deno.json", "deno.jsonc", "tsconfig.json", "jsconfig.json"}
	}
	if sp := specOf(of); sp != nil {
		return slices.Clone(sp.manifests)
	}
	return nil
}

// isWeakManifest reports whether name marks a project only where no strong
// manifest of language of sits at or above its directory (e.g. a src/tsconfig.json
// inside a package.json project does not split the package, whereas web/tsconfig.json
// in a polyglot repository without package.json marks web as a TS unit).
func isWeakManifest(of, name string) bool {
	return of == "ts" && (name == "tsconfig.json" || name == "jsconfig.json")
}

// isExtraManifest reports whether name marks a project of language of by a
// convention not listed as an exact filename in Manifests (Makefile for C/C++,
// *.gemspec for Ruby).
func isExtraManifest(of, name string) bool {
	return of == "cpp" && name == "Makefile" || of == "ruby" && strings.HasSuffix(name, ".gemspec")
}

// InferAmong is the language's units under a root with no configuration, by
// the layout alone: no manifest is parsed. A unit is the directory of the
// manifest nearest above a source file, or the topmost where the language's
// tools put one in every directory (spec.outermost); a manifest over no
// source marks none. A root that holds no manifest suppressing the language's
// family is one project, of the files no project below it owns. Any other
// source is in no project, and is left out under the shallowest directory
// above it that holds no project of a language the index reads (others is the
// directory of each manifest of the others).
func (r Resolver) InferAmong(files, others []string) lang.Inferred {
	sp := specOf(r.Of)
	if sp == nil {
		return lang.Inferred{}
	}
	manifests := manifestsOf(r.Of)
	marks, weak := map[string]string{}, map[string]string{} // a directory: the first manifest in it
	bare, sawRootMark := true, false
	for _, f := range files {
		if underTestdata(f) || underVendored(f) {
			continue
		}
		name, d := path.Base(f), path.Dir(f)
		if d == "." && (isKnownRootManifest(name) || isExtraManifest(r.Of, name)) {
			sawRootMark = true
			if suppressesBare(r.Of, name) {
				bare = false
			}
		}
		if slices.Contains(manifests, name) || isExtraManifest(r.Of, name) {
			at := marks
			if isWeakManifest(r.Of, name) {
				at = weak
			}
			if at[d] == "" || f < at[d] {
				at[d] = f
			}
			if !isWeakManifest(r.Of, name) {
				bare = bare && d != "."
			}
		}
	}
	for d, f := range weak {
		if _, ok := projectOf(d, marks, sp.outermost); !ok {
			marks[d] = f
			bare = bare && d != "."
		}
	}
	if slices.Contains(others, ".") && !sawRootMark {
		bare = false
	}
	units := map[string]lang.Unit{}
	var loose []string
	for _, f := range files {
		if underTestdata(f) || underVendored(f) || sp.suffix(f) == "" || gradleScript(f) {
			continue
		}
		d, ok := projectOf(path.Dir(f), marks, sp.outermost)
		switch {
		case ok && sp.outermost:
			units[d] = lang.Unit{Path: d, ModRoot: d, From: marks[d], Rule: ruleOutermost}
		case ok:
			units[d] = lang.Unit{Path: d, ModRoot: d, From: marks[d], Rule: ruleNearest}
		case bare:
			units["."] = lang.Unit{Path: ".", ModRoot: ".", From: fromBare, Rule: ruleBare}
		default:
			loose = append(loose, f)
		}
	}
	var got lang.Inferred
	for _, u := range units {
		got.Units = append(got.Units, u)
	}
	slices.SortFunc(got.Units, func(a, b lang.Unit) int { return strings.Compare(a.Path, b.Path) })
	got.Left = noProject(sp, loose, marks, others)
	return got
}

// underTestdata reports whether p lies under a Go testdata directory, matching
// gopg and pylite so fixture manifests never become inferred repository units.
func underTestdata(p string) bool {
	return slices.Contains(strings.Split(path.Dir(p), "/"), "testdata")
}

// underVendored reports whether p lies under a vendored third-party tree
// (deps or thirdparty) so bundled dependencies never become inferred units.
func underVendored(p string) bool {
	for _, seg := range strings.Split(path.Dir(p), "/") {
		if seg == "deps" || seg == "thirdparty" {
			return true
		}
	}
	return false
}

// isKnownRootManifest reports whether name is a project manifest of any
// ecosystem recognized at the repository root.
func isKnownRootManifest(name string) bool {
	return lang.IsProjectManifestName(name)
}

// suppressesBare reports whether a root manifest named name prevents bare
// unit discovery for language of. Compiled, systems and JVM languages are
// suppressed only by their own ecosystem's root manifests (which mark "."
// directly), while TypeScript/JavaScript, PHP, Ruby and Protocol Buffers are
// suppressed only by their own root manifests or by a Go module/workspace root
// (go.mod, go.work).
func suppressesBare(of, name string) bool {
	switch of {
	case "cpp":
		return name == "Makefile" || slices.Contains(manifestsOf(of), name)
	case "rust":
		return slices.Contains(manifestsOf(of), name)
	case "java", "scala", "kotlin":
		switch name {
		case "pom.xml", "build.gradle", "build.gradle.kts", "build.sbt":
			return true
		}
		return false
	case "ts", "php", "ruby":
		if name == "go.mod" || name == "go.work" {
			return true
		}
		return isExtraManifest(of, name) || slices.Contains(manifestsOf(of), name)
	case "proto": // most builds keep these files under a manifest of another language
		if name == "go.mod" || name == "go.work" {
			return true
		}
		return slices.Contains(manifestsOf(of), name)
	}
	return true
}

// projectOf is the directory of the project a file in dir belongs to: of
// those at or above it that marks holds, the nearest, or the topmost.
func projectOf(dir string, marks map[string]string, outermost bool) (string, bool) {
	at, ok := "", false
	for _, d := range chain(dir) {
		if marks[d] != "" {
			at, ok = d, true
			if outermost {
				break
			}
		}
	}
	return at, ok
}

// chain is dir and each directory above it, from "." down.
func chain(dir string) []string {
	out := []string{dir}
	for dir != "." && dir != "/" {
		dir = path.Dir(dir)
		out = append(out, dir)
	}
	slices.Reverse(out)
	return out
}

// noProject is the source files loose, each under the shallowest directory
// above it with no project at or below it, or by itself where each one
// holds one; each path once, in order.
func noProject(sp *spec, loose []string, marks map[string]string, others []string) []lang.Left {
	held := map[string]bool{}
	for d := range marks {
		for _, up := range chain(d) {
			held[up] = true
		}
	}
	for _, d := range others {
		for _, up := range chain(d) {
			held[up] = true
		}
	}
	why := lang.LeftNoProject + " (no " + strings.Join(manifestsOf(sp.lang), " or ") + " at or above it)"
	var out []lang.Left
	seen := map[string]bool{}
	for _, f := range loose {
		at := f
		for _, d := range chain(path.Dir(f)) {
			if !held[d] {
				at = d
				break
			}
		}
		if !seen[at] {
			seen[at] = true
			out = append(out, lang.Left{Path: at, Why: why})
		}
	}
	slices.SortFunc(out, func(a, b lang.Left) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// LeftOut names a directory a tool wrote, by a file that tool leaves in it,
// or a vendored dependency tree (deps, thirdparty) not explicitly configured
// (lang.Leaver): the packages a package manager installed, or what a build
// wrote. It stats that one name, follows no link and reads no file.
func (r Resolver) LeftOut(root, rel string) (string, bool) {
	if base := path.Base(rel); (base == "deps" || base == "thirdparty") && !r.holdsExplicitUnit(rel) {
		if fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); err == nil && fi.IsDir() {
			return lang.LeftEnvironment + " (vendored " + base + ")", true
		}
	}
	mark, why := "", lang.LeftBuildOutput
	switch r.Of {
	case "php":
		// The file is written by hand too, so the directory's name counts.
		if path.Base(rel) != "vendor" {
			return "", false
		}
		mark, why = "autoload.php", lang.LeftEnvironment
	case "rust":
		mark = "CACHEDIR.TAG"
	case "cpp":
		mark = "CMakeCache.txt"
	default:
		return "", false
	}
	fi, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel), mark))
	if err != nil || !fi.Mode().IsRegular() {
		return "", false
	}
	return why + " (holds " + mark + ")", true
}

// holdsExplicitUnit reports whether rel overlaps an explicit non-root unit of r.
func (r Resolver) holdsExplicitUnit(rel string) bool {
	for _, u := range r.Units {
		if u != "" && u != "." && (u == rel || strings.HasPrefix(u, rel+"/") || strings.HasPrefix(rel, u+"/")) {
			return true
		}
	}
	return false
}
