// Package toolchain holds what rashomon knows of each language's runtime: the
// files that pin its version, the constructs each version brought, the
// libraries whose major versions speak different dialects, and what a test
// run prints of the interpreter it ran on.
//
// It is pure. It opens no file: a caller hands it a Tree, and
// internal/toolchain is the one that reads a disk. Every word that names a
// language stays here, under internal/graph/lang (LANG-0), and package lang
// exposes the neutral half (toolchain_bridge.go). Every table is static data
// and every pattern compiles on its first use, never at init (RES-2).
package toolchain

import (
	"path"
	"strconv"
	"strings"
)

// Tree is the project a reader looks at, by slash paths relative to its root.
// Read is false for a file that is missing, not regular or over the reader's
// cap: each is "not known", never "empty".
type Tree interface {
	Read(rel string) ([]byte, bool)
	List(dir string) []string
	Has(rel string) bool
}

// Ecosystem is a language as its runtime is pinned.
type Ecosystem uint8

const (
	None Ecosystem = iota
	Python
	Go
	Node
	Java
	Kotlin
	Rust
	Cpp
	Ruby
	PHP
)

// Ecosystems is every ecosystem, in the order above.
func Ecosystems() []Ecosystem {
	return []Ecosystem{Python, Go, Node, Java, Kotlin, Rust, Cpp, Ruby, PHP}
}

// Name is the runtime's name as a note prints it. Kotlin's is Java: what is
// pinned is the JVM.
func (e Ecosystem) Name() string {
	switch e {
	case Python:
		return "Python"
	case Go:
		return "Go"
	case Node:
		return "Node.js"
	case Java, Kotlin:
		return "Java"
	case Rust:
		return "Rust"
	case Cpp:
		return "C++"
	case Ruby:
		return "Ruby"
	case PHP:
		return "PHP"
	}
	return ""
}

// EcosystemOf is the ecosystem of a source file, by its suffix.
func EcosystemOf(rel string) Ecosystem {
	switch strings.ToLower(path.Ext(rel)) {
	case ".py", ".pyi":
		return Python
	case ".go":
		return Go
	case ".js", ".mjs", ".cjs", ".jsx", ".ts", ".mts", ".cts", ".tsx":
		return Node
	case ".java":
		return Java
	case ".kt", ".kts":
		return Kotlin
	case ".rs":
		return Rust
	case ".cc", ".cpp", ".cxx", ".hh", ".hpp", ".hxx":
		return Cpp
	case ".rb":
		return Ruby
	case ".php":
		return PHP
	}
	return None
}

// Version is a version as a file states it. Parts is how many numbers it
// stated: "18" and "18.0" are different claims, the first saying nothing of
// the minor.
type Version struct {
	Major, Minor, Patch int
	Parts               uint8
}

// V is a version of the numbers given, at most three.
func V(n ...int) Version {
	var v Version
	for i, x := range n {
		switch i {
		case 0:
			v.Major = x
		case 1:
			v.Minor = x
		case 2:
			v.Patch = x
		}
		v.Parts = uint8(min(i+1, 3))
	}
	return v
}

// maxVersionDigits bounds one number of a version, so no file's digits
// overflow an int.
const maxVersionDigits = 5

// ParseVersion reads the version s starts with, past a leading "v", and false
// where it starts with none. What follows the numbers ("-slim", ".x") is
// passed over.
func ParseVersion(s string) (Version, bool) {
	s = strings.TrimLeft(strings.TrimSpace(s), "vV=")
	var v Version
	for v.Parts < 3 {
		n := 0
		for n < len(s) && s[n] >= '0' && s[n] <= '9' {
			n++
		}
		if n == 0 || n > maxVersionDigits {
			break
		}
		x, _ := strconv.Atoi(s[:n])
		switch v.Parts {
		case 0:
			v.Major = x
		case 1:
			v.Minor = x
		case 2:
			v.Patch = x
		}
		v.Parts++
		if s = s[n:]; !strings.HasPrefix(s, ".") {
			break
		}
		s = s[1:]
	}
	return v, v.Parts > 0
}

// Compare orders v and w by the numbers both state, so 18 against 18.3 is 0:
// a file that names no minor does not say which it has.
func (v Version) Compare(w Version) int {
	a, b := [3]int{v.Major, v.Minor, v.Patch}, [3]int{w.Major, w.Minor, w.Patch}
	for i := range min(v.Parts, w.Parts) {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// String is the version as it was stated.
func (v Version) String() string {
	switch v.Parts {
	case 0:
		return ""
	case 1:
		return strconv.Itoa(v.Major)
	case 2:
		return strconv.Itoa(v.Major) + "." + strconv.Itoa(v.Minor)
	}
	return strconv.Itoa(v.Major) + "." + strconv.Itoa(v.Minor) + "." + strconv.Itoa(v.Patch)
}

// Short is the version to its minor, the part a runtime's name carries.
func (v Version) Short() Version {
	if v.Parts > 2 {
		v.Patch, v.Parts = 0, 2
	}
	return v
}

// PinKind is what a file's version speaks for.
type PinKind uint8

const (
	// Deploy is where the code runs: a Dockerfile's image, a platform's
	// runtime file.
	Deploy PinKind = iota + 1
	// Manifest is the floor the project declares it supports.
	Manifest
	// CI is a version the project tests on.
	CI
	// Tool is a linter's or type checker's target, read only where no pin
	// above states one: a formatter's old target is no promise of support.
	Tool
	// Local is a developer's version file or environment, read last.
	Local
	// Advisory is on record and never a floor: an Android minSdk, a tsconfig
	// target.
	Advisory
)

// Pin is one version one file states.
type Pin struct {
	Kind    PinKind
	Version Version
	// Source is the file, relative to the root; Field is the key in it.
	Source, Field string
}

// Pins is what a project's files state of one runtime, for one directory.
type Pins struct {
	Eco Ecosystem
	All []Pin
	// Edition is a Rust crate's edition, 0 for none stated, and EditionSource
	// the file that states it.
	Edition       int
	EditionSource string
}

func (p *Pins) add(kind PinKind, v Version, source, field string) {
	if v.Parts > 0 {
		p.All = append(p.All, Pin{Kind: kind, Version: v, Source: source, Field: field})
	}
}

// lowest is the lowest pin of one kind.
func (p Pins) lowest(kind PinKind) (Pin, bool) {
	var low Pin
	for _, x := range p.All {
		if x.Kind != kind {
			continue
		}
		if c := x.Version.Compare(low.Version); low.Kind == 0 || c < 0 || c == 0 && x.Version.Parts > low.Version.Parts {
			low = x
		}
	}
	return low, low.Kind != 0
}

// EffectiveFloor is the version code must run on: the lowest of the deploy
// pin, the manifest's floor and the lowest version of the CI matrix, and only
// where none of the three is stated, a tool's target and then a local file.
func (p Pins) EffectiveFloor() (Pin, bool) {
	var floor Pin
	for _, k := range []PinKind{Deploy, Manifest, CI} {
		if x, ok := p.lowest(k); ok && (floor.Kind == 0 || x.Version.Compare(floor.Version) < 0) {
			floor = x
		}
	}
	if floor.Kind != 0 {
		return floor, true
	}
	if x, ok := p.lowest(Tool); ok {
		return x, true
	}
	return p.lowest(Local)
}

// Disagreements is each pin whose major or minor is not the effective
// floor's, in the order the files were read.
func (p Pins) Disagreements() []Pin {
	floor, ok := p.EffectiveFloor()
	if !ok {
		return nil
	}
	var out []Pin
	for _, x := range p.All {
		if x.Kind != Advisory && x.Version.Short().Compare(floor.Version.Short()) != 0 {
			out = append(out, x)
		}
	}
	return out
}

// conflict is two pins that cannot both be right: what the project declares
// and a version it is deployed or tested on that is older, or the floor and a
// tool's or a local version that is older. A version above the floor is none,
// since a project may run or test on more than the least it supports.
func (p Pins) conflict(floor Pin) (above, below Pin, ok bool) {
	low := floor.Version.Short()
	if m, ok := p.lowest(Manifest); ok && m.Version.Short().Compare(low) > 0 {
		return m, floor, true
	}
	for _, d := range p.Disagreements() {
		if d.Version.Short().Compare(low) < 0 {
			return floor, d, true
		}
	}
	return above, below, false
}

// Constraint is what p's pins say that is worth knowing before an edit: two
// that conflict, or a floor that is old. It is "" where they are current.
func (p Pins) Constraint() string {
	floor, ok := p.EffectiveFloor()
	if !ok {
		return ""
	}
	if above, below, ok := p.conflict(floor); ok {
		return p.Eco.Name() + " pins disagree (" + above.Source + " " + above.Version.String() + " vs " +
			below.Source + " " + below.Version.String() + ")"
	}
	if IsLegacyFloor(p.Eco, floor.Version) {
		return p.Eco.Name() + " floor " + floor.Version.String() + " (" + floor.Source + ")"
	}
	return ""
}

// Of is the lowest pin of kind, false for none.
func (p Pins) Of(kind PinKind) (Pin, bool) { return p.lowest(kind) }

// maxClimb bounds the directories ReadPins looks in above a file.
const maxClimb = 12

// ReadPins is the pins of eco that apply to the file rel: those of the
// nearest directory above it that states any, since a monorepo's package
// answers to its own manifest. The CI's versions are the root's, so they join
// only a root's pins.
func ReadPins(t Tree, eco Ecosystem, rel string) Pins {
	dir := path.Dir(rel)
	near := Pins{Eco: eco}
	for range maxClimb {
		p := pinsIn(t, eco, dir)
		if near.Edition == 0 {
			near.Edition, near.EditionSource = p.Edition, p.EditionSource
		}
		if _, ok := p.EffectiveFloor(); ok || dir == "." || dir == "/" {
			p.Edition, p.EditionSource = near.Edition, near.EditionSource
			return p
		}
		dir = path.Dir(dir)
	}
	return near
}

// pinsIn is the pins the files of one directory state.
func pinsIn(t Tree, eco Ecosystem, dir string) Pins {
	p := Pins{Eco: eco}
	switch eco {
	case Python:
		pythonPins(t, dir, &p)
	case Go:
		goPins(t, dir, &p)
	case Node:
		nodePins(t, dir, &p)
	case Java, Kotlin:
		javaPins(t, dir, &p)
	case Rust:
		rustPins(t, dir, &p)
	case Cpp:
		cppPins(t, dir, &p)
	case Ruby:
		rubyPins(t, dir, &p)
	case PHP:
		phpPins(t, dir, &p)
	}
	if dir == "." {
		ciPins(t, eco, &p)
	}
	return p
}

// at is name in dir.
func at(dir, name string) string {
	if dir == "." || dir == "" {
		return name
	}
	return dir + "/" + name
}

// LowerBound is the lowest version a constraint admits: `>=3.8,<4`, `^18 ||
// >=20`, `~> 3.1`, `3.10.*`. An alternative with no lower bound (`<4`, `*`)
// makes the whole constraint state none.
func LowerBound(constraint string) (Version, bool) {
	var low Version
	for _, alt := range strings.Split(constraint, "||") {
		v, ok := lowerOf(alt)
		if !ok {
			return Version{}, false
		}
		if low.Parts == 0 || v.Compare(low) < 0 {
			low = v
		}
	}
	return low, low.Parts > 0
}

// lowerOf is the highest lower bound of one alternative's comparators.
func lowerOf(alt string) (Version, bool) {
	alt, _, _ = strings.Cut(alt, " - ") // npm's hyphen range starts at its floor
	var low Version
	for i := 0; i < len(alt); {
		start := i
		for i < len(alt) && strings.IndexByte("<>=~^! ,\t", alt[i]) >= 0 {
			i++
		}
		op := alt[start:i]
		word := i
		for i < len(alt) && strings.IndexByte("<>=~^! ,\t", alt[i]) < 0 {
			i++
		}
		if i == word {
			continue
		}
		v, ok := ParseVersion(alt[word:i])
		if !ok || strings.ContainsAny(op, "<!") {
			continue
		}
		if low.Parts == 0 || v.Compare(low) > 0 {
			low = v
		}
	}
	return low, low.Parts > 0
}

// dockerPins adds the version of the image that carries one of bases. final
// asks for the last stage's own image, for a runtime the code needs where it
// runs; without it the last stage that names a base answers, since a compiled
// language's builder is often followed by an image with no runtime at all.
func dockerPins(t Tree, dir string, p *Pins, final bool, tag func(base, tag string) (Version, bool)) {
	for _, name := range []string{"Dockerfile", "Containerfile"} {
		src := at(dir, name)
		body, ok := t.Read(src)
		if !ok {
			continue
		}
		images := dockerImages(string(body))
		for i := len(images) - 1; i >= 0; i-- {
			base, tagged, _ := strings.Cut(images[i], ":")
			tagged, _, _ = strings.Cut(tagged, "@")
			if v, ok := tag(path.Base(base), tagged); ok {
				p.add(Deploy, v, src, "FROM")
				break
			}
			if final {
				break
			}
		}
	}
}

// dockerImages is the image of each stage of a Dockerfile, a stage built from
// an earlier one resolved to that one's image and an ARG with a default
// substituted.
func dockerImages(body string) []string {
	args, stages := map[string]string{}, map[string]string{}
	var images []string
	for line := range strings.Lines(body) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch strings.ToUpper(f[0]) {
		case "ARG":
			if k, v, ok := strings.Cut(f[1], "="); ok {
				args[k] = strings.Trim(v, `"'`)
			}
		case "FROM":
			f = f[1:]
			for len(f) > 1 && strings.HasPrefix(f[0], "--") {
				f = f[1:]
			}
			image := expandArgs(f[0], args)
			if from, ok := stages[strings.ToLower(image)]; ok {
				image = from
			}
			if len(f) >= 3 && strings.EqualFold(f[1], "as") {
				stages[strings.ToLower(f[2])] = image
			}
			images = append(images, image)
		}
	}
	return images
}

// expandArgs is s with ${NAME}, ${NAME:-default} and $NAME replaced by the
// ARG defaults read so far.
func expandArgs(s string, args map[string]string) string {
	i := strings.IndexByte(s, '$')
	if i < 0 {
		return s
	}
	rest := s[i+1:]
	if inner, ok := strings.CutPrefix(rest, "{"); ok {
		name, after, closed := strings.Cut(inner, "}")
		if !closed {
			return s
		}
		name, def, _ := strings.Cut(name, ":-")
		if v, ok := args[name]; ok {
			def = v
		}
		return s[:i] + def + expandArgs(after, args)
	}
	n := 0
	for n < len(rest) && isWord(rest[n]) {
		n++
	}
	return s[:i] + args[rest[:n]] + expandArgs(rest[n:], args)
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isWord(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// keyed is the value of the first line of body, inside section where one is
// asked for, that sets key: TOML and INI alike, its quotes and any comment
// after it dropped.
func keyed(body, section, key string) (string, bool) {
	in := section == ""
	for line := range strings.Lines(body) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			in = section == "" || strings.Trim(line, "[] ") == section
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !in || !ok || strings.Trim(k, " \t\"'") != key {
			continue
		}
		return scalar(v), true
	}
	return "", false
}

// scalar is a value with its quotes, or a comment after it, dropped.
func scalar(v string) string {
	v = strings.TrimSpace(v)
	if v != "" && (v[0] == '"' || v[0] == '\'') {
		if end := strings.IndexByte(v[1:], v[0]); end >= 0 {
			return v[1 : 1+end]
		}
	}
	v, _, _ = strings.Cut(v, " #")
	return strings.TrimSpace(v)
}
