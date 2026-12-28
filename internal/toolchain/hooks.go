package toolchain

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	// maxImports is the most packages one file is looked up for, whatever its
	// extractor names: each may cost a read.
	maxImports = 16
	// maxFact is the longest name, version or source a note repeats. They are
	// a file's own words, so a longer one is no version and is not repeated.
	maxFact = 128
)

// ResolvedDep is one package as the project has it: the name it is published
// under and the one source imports it by, its exact version, what the project's
// manifest asked for, and the file that says so.
type ResolvedDep struct {
	Package, ImportName, Version, RawSpec, Source string
}

// DepResolver finds the version of one package for the source file rel. It is
// asked for a package the file imports and for no other, so it reads what that
// one needs and lists nothing whole. False is "not known".
type DepResolver interface {
	ResolvePackage(t *Tree, rel, pkg string) (ResolvedDep, bool)
}

// SurfaceVerifier is what a landed change says of a library that the library's
// installed version does not have. It returns before it reads anything where
// the change is of no file or library it knows.
type SurfaceVerifier func(t *Tree, ch lang.LandedChange) []lang.ToolchainNote

// Hooks is what a caller adds to a Tree. The zero value adds nothing, and
// nothing is read on its account.
type Hooks struct {
	DepResolver      DepResolver
	SurfaceVerifiers []SurfaceVerifier
	// ImportExtractor is the packages the source file rel imports, by the
	// names DepResolver takes.
	ImportExtractor func(rel string, src []byte) []string
}

// SetHooks gives t its hooks in place of the ones it had. They are t's alone:
// two Trees share none. Like the rest of t, it is for one goroutine.
func (t *Tree) SetHooks(h Hooks) { t.hooks = h }

// ReadCapped is Read with a cap of limit bytes, or of maxFile where that is
// less. A file over it is not known, never read in part. What it reads is not
// kept, and a refusal here is none for Read, whose cap is higher.
func (t *Tree) ReadCapped(rel string, limit int64) ([]byte, bool) {
	limit = min(limit, maxFile)
	if limit <= 0 {
		return nil, false
	}
	if b := t.read[rel]; b != nil {
		if int64(len(b)) > limit {
			return nil, false
		}
		return b, true
	}
	p, ok := t.full(rel)
	if !ok {
		return nil, false
	}
	b, err := regfile.ReadCapped(p, limit)
	return b, err == nil
}

// InspectChange is Mismatch's note of a landed change and then each hooked
// verifier's, one of a kind. None is "none found", never "the change is right".
func InspectChange(t *Tree, ch lang.LandedChange) []lang.ToolchainNote {
	if t == nil || !Concerns(ch.Rel) || len(ch.Src) == 0 || len(ch.Src) > lang.MaxToolchainSource {
		return nil
	}
	var out []lang.ToolchainNote
	add := func(n lang.ToolchainNote) {
		if !slices.ContainsFunc(out, func(o lang.ToolchainNote) bool {
			return o.Class == n.Class && o.Runtime == n.Runtime && o.Construct == n.Construct && o.Source == n.Source
		}) {
			out = append(out, n)
		}
	}
	if n, ok := Mismatch(t, ch); ok {
		add(n)
	}
	for _, verify := range t.hooks.SurfaceVerifiers {
		if verify == nil {
			continue
		}
		for _, n := range verify(t, ch) {
			add(n)
		}
	}
	return out
}

// DependencyNotesForFile is the versions the project has of the packages the
// source file rel imports, "name version (source)" each, at most maxNotes of
// them. It asks the resolver for no other package, for maxImports at most, and
// with no resolver or no extractor it reads nothing.
func DependencyNotesForFile(t *Tree, rel string, src []byte, maxNotes int) []string {
	if t == nil || maxNotes <= 0 || t.hooks.DepResolver == nil || t.hooks.ImportExtractor == nil ||
		len(src) == 0 || len(src) > lang.MaxToolchainSource || !Concerns(rel) {
		return nil
	}
	var asked, out []string
	for _, pkg := range t.hooks.ImportExtractor(rel, src) {
		if pkg == "" || slices.Contains(asked, pkg) {
			continue
		}
		if len(asked) == maxImports || len(out) == maxNotes {
			break
		}
		asked = append(asked, pkg)
		d, ok := t.hooks.DepResolver.ResolvePackage(t, rel, pkg)
		if !ok {
			continue
		}
		if d.Package == "" {
			d.Package = pkg
		}
		if note, ok := dependencyNote(d); ok && !slices.Contains(out, note) {
			out = append(out, note)
		}
	}
	return out
}

// dependencyNote is d in words, false where a part is missing or is no name,
// version or path: a lockfile is the repository's text, and a sentence in a
// version's place is not the project's version.
func dependencyNote(d ResolvedDep) (string, bool) {
	if !fact(d.Package) || !fact(d.Version) || !fact(strings.ReplaceAll(d.Source, " ", "_")) {
		return "", false
	}
	return d.Package + " " + d.Version + " (" + d.Source + ")", true
}

// fact reports a short printable word.
func fact(s string) bool {
	return s != "" && len(s) <= maxFact && utf8.ValidString(s) &&
		!strings.ContainsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) })
}

// PreflightConstraint is the runtime constraint worth saying before any edit,
// "" for a project whose pins agree and are current.
func PreflightConstraint(t *Tree) string {
	if t == nil {
		return ""
	}
	return lang.ToolchainPreflightNote(t)
}
