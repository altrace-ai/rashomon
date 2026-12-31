package gateinfer

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// A repository of more than one ecosystem has one root manifest that wins
// Infer's order and tests one of them alone: a root pom.xml names mvn test,
// which says nothing of the Python package under python/. InferForTouched
// names a command for each ecosystem the session wrote in.
//
// Cost, over Infer's: nothing where the command Infer names tests every
// touched file. Else, for each ecosystem it does not test, a few Lstats in
// each directory from the root down to the touched files, and only where none
// of those holds a test configuration one walk of file names (namesBelow) from
// the outermost of them it can finish, each under MaxWalk.

// InferForTouched is the test commands of the project at root for the files
// at touchedRels, slash paths relative to root: Infer's alone where nothing
// was touched, where no touched file is of a known ecosystem, where it tests
// them all (a generic delegate, `make test`, tests anything), or where the
// project's CI or root Makefile names the command (ProjectWideFrom), which no
// convention outranks. An ecosystem's own manifest (package.json, pytest.ini,
// pyproject.toml) speaks for that ecosystem alone and outranks no other touched
// ecosystem. Else it is Infer's, where that tests one of the touched
// ecosystems, then one for each other touched ecosystem that has one, in the
// ecosystems' own order. It is never without Infer's command and one or more
// others at once, and nil where Infer names none.
func InferForTouched(root string, touchedRels []string, by ...lang.TestNames) []Inferred {
	base, ok := Infer(root, by...)
	if !ok {
		return nil
	}
	return ScopedFrom(root, base, touchedRels, by...)
}

// ProjectWideFrom reports a source in Infer that speaks for the whole
// repository rather than one ecosystem's files: a CI workflow or a root
// Makefile.
func ProjectWideFrom(from string) bool {
	return strings.HasPrefix(from, ".github/workflows/") || from == ".gitlab-ci.yml" || from == "Makefile"
}

// ScopedFrom is InferForTouched over base, what Infer named at root, so a
// caller that holds it reads the project's files for it once.
func ScopedFrom(root string, base Inferred, touchedRels []string, by ...lang.TestNames) []Inferred {
	if ProjectWideFrom(base.From) {
		return []Inferred{base}
	}
	touched := map[string][]string{}
	for _, rel := range touchedRels {
		if eco := lang.EcosystemOfPath(rel); eco != "" {
			touched[eco] = append(touched[eco], path.Clean(rel))
		}
	}
	ecos := make([]string, 0, len(touched))
	for eco := range touched {
		ecos = append(ecos, eco)
	}
	slices.Sort(ecos)
	runner, own := strings.Join(base.Argv, " "), ""
	var others []Inferred
	for _, eco := range ecos {
		if !slices.ContainsFunc(touched[eco], func(rel string) bool { return !lang.FileMatchesRunnerAt(root, runner, rel) }) {
			if own == "" {
				own = eco
			}
			continue
		}
		if in, ok := ecosystemGate(root, eco, touched[eco], by); ok {
			in.Ecosystem = eco
			others = append(others, in)
		}
	}
	switch {
	case len(others) == 0:
		return []Inferred{base}
	case own == "":
		return others
	}
	base.Ecosystem = own
	return append([]Inferred{base}, others...)
}

// ecosystemGate is ecosystem eco's test command for rels, its touched files:
// the first test configuration or manifest that names one in the directories
// from the root down to each file's, so the outermost, which runs in its own
// directory; else, by the names of the test files below them, the command
// lang.NamesTest gives, or the rule's own, at the root.
func ecosystemGate(root, eco string, rels []string, by []lang.TestNames) (Inferred, bool) {
	dirs := enclosing(rels)
	for _, dir := range dirs {
		if in, ok := manifestGate(filepath.Join(root, filepath.FromSlash(dir)), eco); ok {
			in.Dir, in.From = dir, path.Join(dir, in.From)
			return in, true
		}
	}
	for _, t := range by {
		if len(t.Argv) == 0 || len(t.Files) == 0 || lang.EcosystemOfPath(t.Files[0]) != eco {
			continue
		}
		for _, dir := range dirs {
			rel, ok := namesBelow(root, dir, t)
			if !ok {
				continue
			}
			argv := t.Argv
			// A configuration found by its name (conftest.py) is its own
			// runner's, and the rule's argv is that one's.
			conf := slices.ContainsFunc(manifests(), func(m manifest) bool { return m.file == path.Base(rel) })
			if plain := lang.NamesTest(eco); plain != nil && !conf {
				argv = plain
			}
			return Inferred{Argv: native(root, argv), From: rel, FromNames: true}, true
		}
	}
	return Inferred{}, false
}

// enclosing is every directory that holds one of rels, at any depth, the root
// ("") first, then by depth and name.
func enclosing(rels []string) []string {
	dirs := []string{""}
	for _, rel := range rels {
		for d := path.Dir(rel); d != "." && d != "/" && d != ".." && !strings.HasPrefix(d, "../"); d = path.Dir(d) {
			if !slices.Contains(dirs, d) {
				dirs = append(dirs, d)
			}
		}
	}
	slices.SortFunc(dirs[1:], func(a, b string) int {
		if n := strings.Count(a, "/") - strings.Count(b, "/"); n != 0 {
			return n
		}
		return strings.Compare(a, b)
	})
	return dirs
}

// manifestGate is the test command ecosystem eco's own files at dir name, as
// Infer reads them at a root; From is relative to dir.
func manifestGate(dir, eco string) (Inferred, bool) {
	if lang.EcosystemOfPath(lang.NodeManifest) == eco {
		if body, ok := readJSON(dir, lang.NodeManifest); ok && scriptsTest(body) {
			argv, bun := lang.NodeTest(func(name string) bool { return exists(dir, name) })
			if bun {
				argv = bunTest(body, argv)
			}
			return Inferred{Argv: argv, From: lang.NodeManifest, Declared: true}, true
		}
	}
	for _, m := range manifests() {
		if lang.EcosystemOfPath(m.file) != eco || !exists(dir, m.file) {
			continue
		}
		argv, from := m.argv, m.file
		if m.decide != nil {
			a, f, ok := m.decide(dir, m.file)
			if !ok {
				continue
			}
			if a != nil {
				argv = a
			}
			if f != "" {
				from = f
			}
		}
		return Inferred{Argv: native(dir, argv), From: from, Declared: m.declared}, true
	}
	if f, ok := dotnet(dir); ok && lang.EcosystemOfPath(f) == eco {
		return Inferred{Argv: []string{"dotnet", "test"}, From: f}, true
	}
	if in, ok := pyTools(dir); ok && lang.EcosystemOfPath(in.From) == eco {
		return in, true
	}
	return Inferred{}, false
}
