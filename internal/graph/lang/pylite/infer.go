package pylite

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// Manifests is the files that mark a Python project, those Fallbacks names
// last.
func (Resolver) Manifests() []string {
	return []string{"pyproject.toml", "setup.cfg", "setup.py", "requirements.txt", "Pipfile"}
}

// Fallbacks is the manifests that mark a project only where no other does:
// one marks a project at its directory only when no other of Manifests is
// at, above or below that directory and no fallback manifest above it marks
// one, decided from the root down. So a requirements.txt beside a package,
// or at the root of a repository of pyproject.toml projects, marks none.
func (Resolver) Fallbacks() []string { return []string{"requirements.txt", "Pipfile"} }

// Infer is InferAmong with no project of another language: a .py file in
// no project is then named under the shallowest directory above it that
// holds no Python project.
func (r Resolver) Infer(files []string) lang.Inferred { return r.InferAmong(files, nil) }

// InferAmong is Python's units under a root with no configuration, by the
// layout alone (InferWithManifests is told what a manifest says): a
// directory holding a manifest is a project, one Fallbacks names only as it
// says, and a bare root (bare) is one that no manifest marks; a project inside another is one of its own, as
// a nested Go module is, but one in a directory a default pytest run does not
// enter is left out, named at that directory (skippedAt); and a file belongs
// to the nearest project at or above it. A project's modules start at its src directory when that holds a
// package (a directory with an __init__.py), else at the project's own
// directory, and each name there that a module is imported by is a unit
// owning that module: a package, a directory of .py files with no
// __init__.py directly in it, and a .py file but the setup.py manifest and
// an __init__.py, which no import names. When the modules start at src, so
// is each such name outside it, its modules starting at the project's
// directory; when they do not, a container directory there (containers) is
// a modules' root of its own. The packages of the projects no fallback marks
// come first; every other unit yields (lang.Unit.Yields), is left out, named,
// when its directory is one a default pytest run does not enter
// (pytestSkipped), and, in path order, is left out, naming the owner, when
// another unit of its project already owns its module (guard). Each .py file in no project is left out under the
// shallowest directory above it that holds no project, of Python or of
// another language the index reads (others, the directory of each of that
// language's manifests: lang.InferrerAmong), or by itself when each one
// above it holds one. Each reason is one of package lang's kinds, then what
// this rule checked, but leftPytestSkip, which is pytest's rule in its own
// words.
func (r Resolver) InferAmong(files, others []string) lang.Inferred {
	return r.InferWithManifests(files, others, nil)
}

// InferWithManifests is InferAmong, but where manifests, the bytes of each
// manifest a caller read, by its path in files, says where a project's
// modules lie (ParseManifestHints), they start there. It reads no file.
func (r Resolver) InferWithManifests(files, others []string, manifests map[string][]byte) lang.Inferred {
	files = filterInferredFiles(files)
	strong, weak := map[string]string{}, map[string]string{} // a directory: its first manifest of the kind
	for _, f := range files {
		name := path.Base(f)
		if !slices.Contains(r.Manifests(), name) {
			continue
		}
		at := strong
		if slices.Contains(r.Fallbacks(), name) {
			at = weak
		}
		if d := path.Dir(f); at[d] == "" || f < at[d] {
			at[d] = f
		}
	}
	from := maps.Clone(strong) // a project's directory: the manifest that marks it
	near := holders(strong)    // each directory at or above one holding a manifest no fallback
	for _, d := range slices.SortedFunc(maps.Keys(weak), shallowFirst) {
		if _, ok := projectAt(path.Dir(d), from); ok && d != "." {
			continue
		}
		if near[d] && !hasUnownedPy(d, files, from) {
			continue
		}
		from[d] = weak[d]
	}
	if from["."] == "" && (r.bare(files, others) || r.polyglotBare(files)) {
		from["."] = fromBare
	}
	owned := map[string][]string{} // a project's directory: the files it owns
	for _, f := range files {
		if p, ok := projectAt(path.Dir(f), from); ok {
			owned[p] = append(owned[p], f)
		}
	}
	var got lang.Inferred
	var units []lang.Unit
	for p, m := range from {
		if at, ok := skippedAt(p); ok {
			got.Left = append(got.Left, lang.Left{Path: at, Why: leftPytestSkip})
			continue
		}
		units = append(units, inferProject(p, m, owned[p], strong[p] == "", r.hintsAt(p, manifests))...)
	}
	if from["."] == "" {
		units = append(units, unownedGoRootPackages(files, from)...)
	}
	units, skipped := pytestOut(units)
	units, taken := guard(units)
	got.Units = units
	got.Left = append(got.Left, skipped...)
	got.Left = append(got.Left, taken...)
	got.Left = append(got.Left, r.noProject(files, from, weak, others, units)...)
	slices.SortFunc(got.Units, func(a, b lang.Unit) int { return strings.Compare(a.Path, b.Path) })
	slices.SortFunc(got.Left, func(a, b lang.Left) int {
		return cmp.Or(strings.Compare(a.Path, b.Path), strings.Compare(a.Why, b.Why))
	})
	// A directory pytest skips that two projects lie in, or that pytestOut
	// also names, is named once.
	got.Left = slices.Compact(got.Left)
	return got
}

// fromBare is the From of the project at a bare root: no manifest marks
// it, so the line naming each of its units says what did. It holds no
// slash, so its path.Dir is the root, the directory guard keys the project
// by.
const fromBare = "the repository root, which holds no manifest"

// bare reports whether the root holds no file of lang.BuildManifests or of
// Manifests and no manifest of another language the index reads (others):
// such a root is one Python project, owning each file no project below it
// owns (row 4). InferAmong asks it after the fallback pass, so a fallback
// manifest below the root still marks its project, and one at the root
// that marks none still keeps the root from being one.
func (r Resolver) bare(files, others []string) bool {
	if slices.Contains(others, ".") {
		return false
	}
	return !slices.ContainsFunc(files, func(f string) bool {
		return !strings.Contains(f, "/") && r.marksRoot(f)
	})
}

// Bare is bare's test for a caller that has listed the root alone, as the
// session brief has (lang.BareRoot): names are the names of the root's
// files, other whether a manifest of another language the index reads is
// among them (BRIEF-BARE).
func (r Resolver) Bare(names []string, other bool) bool {
	return !other && !slices.ContainsFunc(names, r.marksRoot)
}

// marksRoot reports whether name, a file at the root, keeps the root from
// being bare: a file of lang.BuildManifests or of Manifests.
func (r Resolver) marksRoot(name string) bool {
	return slices.Contains(lang.BuildManifests, name) || slices.Contains(r.Manifests(), name)
}

// projectAt is the project whose directory is dir or the nearest one above
// it, false for none: the project a file in dir belongs to, so a file in a
// project inside another belongs to the inner one alone.
func projectAt(dir string, from map[string]string) (string, bool) {
	for {
		if _, ok := from[dir]; ok {
			return dir, true
		}
		if dir == "." || dir == "/" {
			return "", false
		}
		dir = path.Dir(dir)
	}
}

// holders is each directory dirs holds as a key and each directory above
// one, "." among them.
func holders(dirs map[string]string) map[string]bool {
	out := map[string]bool{}
	for k := range dirs {
		for d := k; !out[d]; d = path.Dir(d) {
			out[d] = true
			if d == "." || d == "/" {
				break
			}
		}
	}
	return out
}

// shallowFirst orders directories by depth, then by name, so each is
// decided after every directory above it.
func shallowFirst(a, b string) int {
	return cmp.Or(cmp.Compare(depth(a), depth(b)), strings.Compare(a, b))
}

// depth is how many names below the root dir lies, "." being 0.
func depth(dir string) int {
	if dir == "." {
		return 0
	}
	return strings.Count(dir, "/") + 1
}

// The words of an inferred unit's rule: its shape, then its place.
const (
	shapePackage   = "a package (a directory holding __init__.py)"
	shapeDir       = "a directory of .py files with no __init__.py directly in it"
	shapeFile      = "a .py file"
	placeAt        = "at the project's directory"
	placeSrc       = "in the project's src directory"
	placeOutside   = "outside the project's src directory"
	placeContainer = "in a container directory of the project"
	placeManifest  = "in a directory the project's manifest names"
)

// inferProject is the units of the project at p, whose manifest is from,
// out of files, the files it owns: those of each directory that is a
// modules' root of its own, by hints or as a container directory (claim);
// of the rest, those under the project's modules' root (rootUnits); and,
// when the modules start at src, each such name outside src, its modules
// starting at p. A package under a modules' root yields only when a
// fallback manifest marks the project; every other unit yields.
func inferProject(p, from string, files []string, fallback bool, hints ManifestHints) []lang.Unit {
	rels := make([]string, 0, len(files))
	src := false
	for _, f := range files {
		rel := f
		if p != "." {
			rel = strings.TrimPrefix(f, p+"/")
		}
		rels = append(rels, rel)
		parts := strings.Split(rel, "/")
		src = src || len(parts) == 3 && parts[0] == "src" && parts[2] == "__init__.py"
	}
	us, rels := claim(p, from, rels, src, fallback, hints)
	if !src {
		return append(us, rootUnits(p, placeAt, from, rels, false, fallback)...)
	}
	inside, outside := under("src", "", rels)
	us = append(us, rootUnits(path.Join(p, "src"), placeSrc, from, inside, true, fallback)...)
	return append(us, rootUnits(p, placeOutside, from, outside, false, true)...)
}

// under is each of rels under dir, from it, with as before it, and each
// that is not.
func under(dir, as string, rels []string) (in, rest []string) {
	for _, rel := range rels {
		if r, ok := strings.CutPrefix(rel, dir+"/"); ok {
			in = append(in, as+r)
		} else {
			rest = append(rest, rel)
		}
	}
	return in, rest
}

// containers is each container directory among rels, the paths of a
// project's files from its directory, in order: a directory directly there
// that is no package but holds one directly (python/pyspark/__init__.py),
// so an import names what it holds and never it. One pytest skips, one in
// atTop and one nothing shows to be no namespace package (isContainer) is none.
func containers(rels []string, atTop map[string]bool) []string {
	holds := map[string]bool{}
	for _, rel := range rels {
		if parts := strings.Split(rel, "/"); len(parts) == 3 && parts[2] == "__init__.py" && !pytestSkipped(parts[1]) {
			holds[parts[0]] = true
		}
	}
	maps.DeleteFunc(holds, func(d string, _ bool) bool {
		return pytestSkipped(d) || atTop[d] || slices.Contains(rels, d+"/__init__.py") || !isContainer(d, rels)
	})
	return slices.Sorted(maps.Keys(holds))
}

// isContainer reports whether something shows d, a directory of packages,
// to be no PEP 420 namespace package (google/api_core/__init__.py): a name
// no import can spell, one projects give a directory of Python source, or a
// file directly in it, among rels, that no namespace package holds.
func isContainer(d string, rels []string) bool {
	if slices.Contains([]string{"python", "py", "lib", "packages", "pkg"}, d) || strings.IndexFunc(d, unicode.IsDigit) == 0 ||
		strings.ContainsFunc(d, func(c rune) bool { return c != '_' && !unicode.In(c, unicode.L, unicode.N, unicode.M) }) {
		return true
	}
	return slices.ContainsFunc([]string{"run-tests.py", "mypy.ini", "MANIFEST.in", ".coveragerc", "tox.ini", "noxfile.py"},
		func(name string) bool { return slices.Contains(rels, d+"/"+name) })
}

// rootUnits is a unit for each name directly under root, a directory
// modules start at, that a module is imported by, out of rels, the paths
// under it: a package, which yields as fallback says, and, each yielding, a
// directory of .py files that is no package and a .py file but an
// __init__.py and, unless setup, a setup.py.
func rootUnits(root, place, from string, rels []string, setup, fallback bool) []lang.Unit {
	pkgs, pyDirs := map[string]bool{}, map[string]bool{}
	hasRootInit := false
	var us []lang.Unit
	add := func(name, module, shape string, yields bool) {
		us = append(us, lang.Unit{Path: path.Join(root, name), ModRoot: root, Modules: []string{module},
			From: from, Rule: shape + " " + place, Yields: yields})
	}
	for _, rel := range rels {
		py := strings.HasSuffix(rel, ".py")
		first, rest, dir := strings.Cut(rel, "/")
		switch {
		case !py:
		case rest == "__init__.py":
			pkgs[first] = true
		case dir:
			pyDirs[first] = true
		case rel == "__init__.py":
			hasRootInit = true
		case setup || rel != "setup.py":
			add(rel, strings.TrimSuffix(rel, ".py"), shapeFile, true)
		}
	}
	if hasRootInit {
		mod := "__init__"
		if place == placeSrc {
			mod = "src.__init__"
		}
		add("__init__.py", mod, shapeFile, true)
	}
	for d := range pkgs {
		add(d, d, shapePackage, fallback)
	}
	for d := range pyDirs {
		if !pkgs[d] {
			add(d, d, shapeDir, true)
		}
	}
	return us
}

// guard is units less each that yields whose module another unit of the same
// manifest's directory (the root for fromBare) and the same project (project,
// so a container is one of its own) already owns, and those left out, each
// naming the owner. The units that do not yield come first, so one that
// yields never displaces one, then those that do, in path order; of two that
// do not, both stay, as before.
func guard(units []lang.Unit) ([]lang.Unit, []lang.Left) {
	slices.SortFunc(units, func(a, b lang.Unit) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), strings.Compare(a.Path, b.Path))
	})
	owner := map[[3]string]string{} // a manifest's directory, a project and a module: the unit that owns it
	var kept []lang.Unit
	var left []lang.Left
	for _, u := range units {
		m := u.Modules[0]
		k := [3]string{path.Dir(u.From), project(Unit{ModRoot: u.ModRoot}), m}
		if o, ok := owner[k]; ok && u.Yields {
			left = append(left, lang.Left{Path: u.Path, Why: lang.LeftNameTaken + " (" + m + ", owned by " + o + ")"})
			continue
		}
		if _, ok := owner[k]; !ok {
			owner[k] = u.Path
		}
		kept = append(kept, u)
	}
	return kept, left
}

// rank is 1 for a unit that yields, 0 for one that does not.
func rank(u lang.Unit) int {
	if u.Yields {
		return 1
	}
	return 0
}

// pytestSkips is the directories a default pytest run does not enter (its
// norecursedirs, as its fnmatch patterns) that the index's walk enters: the
// walk already skips dot directories, node_modules, __pycache__ and
// environments. It is the one list read for a unit that yields, for a
// project's directory (skippedAt) and, through TestNames, for the test gate's
// walk, and leftPytestSkip names it.
var pytestSkips = []string{"build", "dist", "venv", "*.egg"}

// leftPytestSkip is why a unit that yields is left out when pytestSkips
// names its directory, and why a project is when it names a directory at or
// above the project's (skippedAt).
const leftPytestSkip = "a directory pytest skips by default (build, dist, venv or a name ending .egg)"

// pytestSkipped reports whether pytestSkips names a directory named name.
func pytestSkipped(name string) bool {
	return slices.ContainsFunc(pytestSkips, func(p string) bool {
		ok, _ := path.Match(p, name) // each pattern is well formed
		return ok
	})
}

// skippedAt is the shallowest directory at or above dir, a project's slash
// path, whose name pytestSkips names, false for none: a default pytest run
// enters no project there, as the go tool leaves a module under testdata out
// of ./..., so a source package unpacked in dist is no second copy of the
// project's own. The root is never one.
func skippedAt(dir string) (string, bool) {
	for _, d := range chain(dir) {
		if d != "." && pytestSkipped(path.Base(d)) {
			return d, true
		}
	}
	return "", false
}

// pytestOut is units less each that yields whose directory pytestSkips
// names, and those left out, named. A file unit's name ends .py, which no
// pattern matches, so only a directory is left out; a unit that does not
// yield stays, as before.
func pytestOut(units []lang.Unit) ([]lang.Unit, []lang.Left) {
	var kept []lang.Unit
	var left []lang.Left
	for _, u := range units {
		if u.Yields && pytestSkipped(path.Base(u.Path)) {
			left = append(left, lang.Left{Path: u.Path, Why: leftPytestSkip})
			continue
		}
		kept = append(kept, u)
	}
	return kept, left
}

// What this rule checked for source in no project, after its opener: that
// no manifest is at or above the path, or, where a fallback one is, why
// each such marks none, the names from Manifests and Fallbacks in their
// order. fallbackGlue is the one constant for that case's words.
const (
	dirOpener    = ".py files under it"
	fileOpener   = "a .py file"
	noneDirGlue  = ", and no %s in it or any directory above it"
	noneFileGlue = ", and no %s in its directory or any directory above it"
	fallbackGlue = "; each %s at or above it marks no project, because a %s sits under that manifest's directory"
)

// noProject is each .py file in no project, left out under the shallowest
// directory above it that holds no project at or below it, a Python one or
// one of another language at others, or by itself when each one above it
// holds one, each path once; so "." is named only where no language's
// project is anywhere. A manifest at or above such a path that marked a
// project would put the path in it, so no other than a fallback is there,
// and a fallback one there marks none only for one below it that is no
// fallback: the words say which holds.
func (r Resolver) noProject(files []string, from, weak map[string]string, others []string, kept []lang.Unit) []lang.Left {
	marked := maps.Clone(from) // each directory holding a project of a language the index reads
	for _, u := range kept {
		if _, ok := marked[u.Path]; !ok {
			marked[u.Path] = ""
		}
	}
	for _, d := range others {
		if _, ok := marked[d]; !ok {
			marked[d] = ""
		}
	}
	held := holders(marked)
	seen := map[string]bool{}
	var out []lang.Left
	for _, f := range files {
		if _, ok := projectAt(path.Dir(f), from); ok || claimedByUnits(f, kept) || !strings.HasSuffix(f, ".py") {
			continue
		}
		at, top := f, path.Dir(f) // the path named, and the directory its words look from
		for _, d := range chain(path.Dir(f)) {
			if !held[d] {
				at, top = d, d
				break
			}
		}
		if seen[at] {
			continue
		}
		seen[at] = true
		fb := slices.ContainsFunc(chain(top), func(d string) bool { return weak[d] != "" })
		out = append(out, lang.Left{Path: at, Why: lang.LeftNoProject + " (" + r.noProjectChecked(at != f, fb) + ")"})
	}
	return out
}

// noProjectChecked is what noProject checked for a directory or a file,
// with a fallback manifest at or above it or none.
func (r Resolver) noProjectChecked(dir, fallback bool) string {
	opener, none := fileOpener, noneFileGlue
	if dir {
		opener, none = dirOpener, noneDirGlue
	}
	if !fallback {
		return opener + fmt.Sprintf(none, orList(r.Manifests()))
	}
	var others []string
	for _, m := range r.Manifests() {
		if !slices.Contains(r.Fallbacks(), m) {
			others = append(others, m)
		}
	}
	return opener + fmt.Sprintf(fallbackGlue, orList(r.Fallbacks()), orList(others))
}

// chain is dir and each directory above it, from "." down.
func chain(dir string) []string {
	var out []string
	for {
		out = append(out, dir)
		if dir == "." || dir == "/" {
			break
		}
		dir = path.Dir(dir)
	}
	slices.Reverse(out)
	return out
}

// orList is names as a person reads a list of them: commas, then "or"
// before the last.
func orList(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}
