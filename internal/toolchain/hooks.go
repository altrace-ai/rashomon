package toolchain

import (
	"path"
	"slices"
	"strings"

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
	// manifestPin is the PinKind of the floor a project declares it supports,
	// which the bridge gives no name.
	manifestPin = 2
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
//
// Like Read, it holds rel to the root by its spelling alone (filepath.IsLocal):
// a link in the project is followed wherever it goes. Keeping links inside the
// project is the caller's to do, by resolving the path before it asks.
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
	if !inspects(t, ch) {
		return nil
	}
	var out []lang.ToolchainNote
	if n, ok := Mismatch(t, ch); ok {
		out = append(out, n)
	}
	return surfaceNotes(t, ch, out)
}

// InspectSurface is InspectChange without Mismatch: the hooked verifiers' notes
// alone. It is for a plan, where no line is added yet, so that the scans of
// added lines have nothing to find and would only lex the file.
func InspectSurface(t *Tree, ch lang.LandedChange) []lang.ToolchainNote {
	if !inspects(t, ch) {
		return nil
	}
	return surfaceNotes(t, ch, nil)
}

// inspects reports whether ch is of a file, and of a size, that is looked at.
func inspects(t *Tree, ch lang.LandedChange) bool {
	return t != nil && Concerns(ch.Rel) && len(ch.Src) > 0 && len(ch.Src) <= lang.MaxToolchainSource
}

// surfaceNotes is out and after it the verifiers' notes that repeat none.
func surfaceNotes(t *Tree, ch lang.LandedChange, out []lang.ToolchainNote) []lang.ToolchainNote {
	for _, verify := range t.hooks.SurfaceVerifiers {
		if verify == nil {
			continue
		}
		for _, n := range verify(t, ch) {
			if !slices.ContainsFunc(out, func(o lang.ToolchainNote) bool {
				return o.Class == n.Class && o.Runtime == n.Runtime && o.Construct == n.Construct && o.Source == n.Source
			}) {
				out = append(out, n)
			}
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

// fact reports a short word of the letters a package, a version or a path is
// written in. A quote, a backtick, a bracket, a space and a URL are in none.
func fact(s string) bool {
	return s != "" && len(s) <= maxFact && !strings.Contains(s, "://") &&
		!strings.ContainsFunc(s, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("._:/+@=-", r)
		})
}

// PreflightConstraint is what is worth saying before any edit of the runtimes
// and libraries the directory dir of t is bound to, "" where its pins are
// current and none is below what the project declares. The nearest directory
// that pins a runtime speaks for dir, and one whose pins are current has
// nothing to say of an older one above it.
func PreflightConstraint(t *Tree, dir string) string {
	if t == nil {
		return ""
	}
	dir = path.Clean(dir)
	near := "."
	var out []string
	for eco := lang.Ecosystem(1); eco.Name() != ""; eco++ {
		home, clause := constraintOf(t, eco, dir)
		if home == "" {
			continue
		}
		if home != "." && (near == "." || len(home) > len(near)) {
			near, out = home, nil
		}
		if home == near && clause != "" && !slices.Contains(out, clause) {
			out = append(out, clause)
		}
	}
	libs := dialects(t, dir)
	if len(libs) == 0 && near != dir {
		libs = dialects(t, near)
	}
	return strings.Join(append(out, libs...), "; ")
}

// ConstraintFor is the constraint on the runtime the source file rel runs on,
// by the pins of the nearest directory above it that states any: "" for a
// current one and for a file of no runtime. It reads no lockfile.
func ConstraintFor(t *Tree, rel string) string {
	eco := lang.EcosystemOf(rel)
	if t == nil || eco == 0 {
		return ""
	}
	_, clause := constraintOf(t, eco, path.Dir(rel))
	return clause
}

// constraintOf is the directory whose pins of eco bind dir, "" for none, and
// what they say: a pin below what the project declares, or a floor that is
// old. A CI or a local version above the floor is neither, since a project
// may test on more than the least it supports.
func constraintOf(t *Tree, eco lang.Ecosystem, dir string) (home, clause string) {
	pins := lang.ReadRuntimePins(t, eco, path.Join(dir, "x"))
	floor, ok := pins.EffectiveFloor()
	if !ok {
		return "", ""
	}
	for home = dir; home != "." && home != "/" && !strings.HasPrefix(floor.Source, home+"/"); {
		home = path.Dir(home)
	}
	if above, below, ok := conflict(pins, floor); ok {
		return home, eco.Name() + " pins disagree (" + above.Source + " " + above.Version.String() + " vs " +
			below.Source + " " + below.Version.String() + ")"
	}
	if legacy(t, eco, home, pins, floor) {
		return home, floorClause(eco, floor, floor.Source)
	}
	return home, ""
}

// conflict is two pins that cannot both be right: what the project declares
// and a version it is deployed or tested on that is older, or the floor and a
// tool's or a local version that is older.
func conflict(pins lang.RuntimePins, floor lang.RuntimePin) (above, below lang.RuntimePin, ok bool) {
	low := floor.Version.Short()
	if m, ok := pins.Of(manifestPin); ok && m.Version.Short().Compare(low) > 0 {
		return m, floor, true
	}
	for _, d := range pins.Disagreements() {
		if d.Version.Short().Compare(low) < 0 {
			return floor, d, true
		}
	}
	return above, below, false
}

func floorClause(eco lang.Ecosystem, floor lang.RuntimePin, source string) string {
	return eco.Name() + " floor " + floor.Version.String() + " (" + source + ")"
}

// legacy reports whether the language package calls floor an old one. It says
// so only of a project whose pins agree, so it is shown the floor's file alone,
// a later version in that file written as the floor. Whatever else that rewrites,
// only the very clause of this floor counts as a yes.
func legacy(t *Tree, eco lang.Ecosystem, home string, pins lang.RuntimePins, floor lang.RuntimePin) bool {
	body, ok := t.Read(floor.Source)
	if !ok {
		return false
	}
	text := string(body)
	for _, d := range pins.Disagreements() {
		if d.Source == floor.Source {
			text = strings.ReplaceAll(text, d.Version.String(), floor.Version.String())
		}
	}
	rel := strings.TrimPrefix(floor.Source, home+"/")
	note := lang.ToolchainPreflightNote(loneFile{rel: rel, body: []byte(text)})
	return strings.Contains("; "+note+"; ", "; "+floorClause(eco, floor, rel)+"; ")
}

// loneFile is a project of one file, in which every runtime is looked for.
type loneFile struct {
	rel  string
	body []byte
}

func (f loneFile) Read(rel string) ([]byte, bool) { return f.body, rel == f.rel }
func (f loneFile) Has(rel string) bool            { return rel == f.rel }

func (f loneFile) List(dir string) []string {
	var names []string
	if dir == "." {
		names = append(names, "Dockerfile") // any runtime may be pinned here
	}
	if path.Dir(f.rel) == dir {
		names = append(names, path.Base(f.rel))
	}
	slices.Sort(names)
	return names
}

// dialects is the libraries the lockfiles of dir hold at an old major version,
// whose files are named from t's root.
func dialects(t *Tree, dir string) []string {
	var out []string
	for _, c := range strings.Split(lang.ToolchainPreflightNote(folder{t, dir}), "; ") {
		if c == "" || runtimeClause(c) {
			continue
		}
		if dir != "." {
			c = strings.Replace(c, " (", " ("+dir+"/", 1)
		}
		out = append(out, c)
	}
	return out
}

// runtimeClause reports a clause on a runtime and not on a library.
func runtimeClause(c string) bool {
	for eco := lang.Ecosystem(1); eco.Name() != ""; eco++ {
		if strings.HasPrefix(c, eco.Name()+" floor ") || strings.HasPrefix(c, eco.Name()+" pins disagree (") {
			return true
		}
	}
	return false
}

// folder is the directory dir of t as a project, with no folder in it listed:
// a library's version is in a file at the top.
type folder struct {
	t   *Tree
	dir string
}

func (f folder) Read(rel string) ([]byte, bool) { return f.t.Read(path.Join(f.dir, rel)) }
func (f folder) Has(rel string) bool            { return f.t.Has(path.Join(f.dir, rel)) }

func (f folder) List(dir string) []string {
	if dir != "." {
		return nil
	}
	return f.t.List(f.dir)
}
