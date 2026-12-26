package toolchain

import (
	"bytes"
	"path"
	"slices"
	"strings"
)

// Witness is the runtime a test run was on, as the run itself said it: by a
// banner it printed, or by the interpreter its command named. It holds a
// closed name and digits, never a word of the output.
type Witness struct {
	Eco     Ecosystem
	Version Version
}

// Found reports a witness that names a version.
func (w Witness) Found() bool { return w.Eco != None && w.Version.Parts > 0 }

// maxBannerLines bounds the lines read for a banner, which a runner prints
// before its tests.
const maxBannerLines = 64

// banners are the words a runtime's version follows, at the start of a line
// or, where mid is set, anywhere in it.
var banners = [...]struct {
	eco  Ecosystem
	mark string
	mid  bool
}{
	{Python, " -- Python ", true}, // pytest: platform linux -- Python 3.8.18, pytest-7.4.0
	{Python, "Python ", false},
	{Node, "Node.js v", false},
	{Node, "node v", false},
	{Go, "go version go", false},
	{Ruby, "ruby ", false},
	{PHP, "Runtime:       PHP ", false}, // PHPUnit
	{PHP, "PHP ", false},
	{Rust, "rustc ", false},
	{Java, `openjdk version "`, false},
	{Java, `java version "`, false},
	{Java, "Java version: ", false},
}

// Banner is the runtime the head of a test run's output names, by the first
// line that names one with a minor.
func Banner(out []byte) (Witness, bool) {
	n := 0
	for line := range bytes.Lines(out) {
		if n++; n > maxBannerLines {
			break
		}
		line = bytes.TrimSpace(line)
		for _, b := range banners {
			_, after, ok := bytes.Cut(line, []byte(b.mark))
			if !ok || !b.mid && !bytes.HasPrefix(line, []byte(b.mark)) || len(after) == 0 || !isDigit(after[0]) {
				continue
			}
			if v, ok := minorOf(ParseVersion(string(after[:min(len(after), 24)]))); ok {
				return Witness{b.eco, normal(b.eco, v)}, true
			}
		}
		// `node --version && npm test` prints a line that is a version alone.
		if len(line) > 1 && line[0] == 'v' && isDigit(line[1]) {
			if v, ok := ParseVersion(string(line[:min(len(line), 24)])); ok && v.Parts == 3 && "v"+v.String() == string(line) {
				return Witness{Node, v}, true
			}
		}
	}
	return Witness{}, false
}

// Named is the runtime a test command names: python3.8 -m pytest,
// .venv/bin/pytest, uv run --python 3.8, tox -e py38, nvm exec 18, cargo
// +1.65. words is one simple command, its program first, run in the
// directory dir of t. False is a command that leaves the version to the
// machine.
func Named(t Tree, dir string, words []string) (Witness, bool) {
	if len(words) == 0 {
		return Witness{}, false
	}
	prog := words[0]
	base, args := path.Base(prog), words[1:]
	if v, ok := interpreter(base); ok {
		return v, true
	}
	if env := path.Dir(path.Dir(prog)); path.Base(path.Dir(prog)) == "bin" && !path.IsAbs(prog) {
		if v, ok := VenvVersion(t, at(dir, env)); ok {
			return Witness{Python, v}, true
		}
	}
	found := func(e Ecosystem, s string) (Witness, bool) {
		v, ok := ParseVersion(s)
		return Witness{e, v}, ok
	}
	switch base {
	case "uv":
		if s, ok := option(args, "--python", "-p"); ok {
			return found(Python, strings.TrimPrefix(s, "python"))
		}
		if v, ok := VenvVersion(t, at(dir, venvDirs[0])); ok && len(args) > 0 && args[0] == "run" {
			return Witness{Python, v}, true
		}
	case "poetry":
		if v, ok := VenvVersion(t, at(dir, venvDirs[0])); ok && len(args) > 0 && args[0] == "run" {
			return Witness{Python, v}, true
		}
	case "tox":
		if s, ok := option(args, "-e", "--env"); ok {
			v := pyTag(strings.SplitN(s, "-", 2)[0])
			return Witness{Python, v}, v.Parts > 0 && !strings.Contains(s, ",")
		}
	case "nvm", "fnm":
		if s, ok := option(args, "--using"); ok {
			return found(Node, s)
		}
		if len(args) > 1 && args[0] == "exec" {
			return found(Node, args[1])
		}
	case "cargo":
		if len(args) > 0 && strings.HasPrefix(args[0], "+") {
			return found(Rust, args[0][1:])
		}
	}
	return Witness{}, false
}

// interpreter is the version a program's own name carries: python3.8,
// python2, php8.1, ruby3.2.
func interpreter(base string) (Witness, bool) {
	for _, x := range [...]struct {
		eco  Ecosystem
		name string
	}{{Python, "python"}, {PHP, "php"}, {Ruby, "ruby"}} {
		after, ok := strings.CutPrefix(base, x.name)
		if !ok {
			continue
		}
		if x.eco == Python && after == "2" {
			return Witness{Python, V(2, 7)}, true
		}
		if v, ok := minorOf(ParseVersion(after)); ok && isDigit(after[0]) {
			return Witness{x.eco, v}, true
		}
	}
	return Witness{}, false
}

// option is the value of the first of names args sets, as its own word, after
// an equals sign, or joined to a short name.
func option(args []string, names ...string) (string, bool) {
	for i, a := range args {
		for _, n := range names {
			if a == n && i+1 < len(args) {
				return args[i+1], true
			}
			if v, ok := strings.CutPrefix(a, n+"="); ok {
				return v, true
			}
			if v, ok := strings.CutPrefix(a, n); ok && len(n) == 2 && v != "" {
				return v, true
			}
		}
	}
	return "", false
}

// ScanRun is a passing test run on a runtime the project does not pin: below
// its floor, of another major, or none of the versions it names exactly. A
// range such as >=3.8 names no version exactly, so a newer minor inside it is
// no mismatch. dir is the directory the run was in. Construct is empty and
// Rewrite the same tests on the pinned runtime.
func ScanRun(t Tree, dir string, w Witness) (Note, bool) {
	if !w.Found() {
		return Note{}, false
	}
	pins := ReadPins(t, w.Eco, at(dir, "x"))
	pin, ok := pins.EffectiveFloor()
	if !ok {
		return Note{}, false
	}
	saw := w.Version.Short()
	wrong := saw.Compare(pin.Version.Short()) < 0 || w.Eco == Python && saw.Major != pin.Version.Major
	if !wrong {
		if pin, ok = inexact(pins, saw); !ok {
			return Note{}, false
		}
	}
	want := pin.Version.Short()
	return Note{Class: WrongRuntime, Runtime: w.Eco.Name(), Since: saw.String(), Floor: want.String(), Source: pin.Source,
		Rewrite: Rerun(t, dir, w.Eco, want)}, true
}

// inexact is the pin that names a version exactly where none of its kind
// names saw: where the code runs first, then what its CI tests, then a
// developer's version file.
func inexact(pins Pins, saw Version) (Pin, bool) {
	for _, k := range []PinKind{Deploy, CI, Local} {
		low, ok := pins.Of(k)
		if !ok {
			continue
		}
		for _, p := range pins.All {
			if p.Kind == k && p.Version.Short().Compare(saw) == 0 {
				return Pin{}, false
			}
		}
		return low, true
	}
	return Pin{}, false
}

// Rerun is the project's tests on the version want of a runtime, by the
// means its files show it has, and the plainest one where they show none.
func Rerun(t Tree, dir string, eco Ecosystem, want Version) string {
	v := want.String()
	switch eco {
	case Python:
		return rerunPython(t, dir, want)
	case Go:
		if want.Compare(Version{1, 21, 0, 2}) >= 0 {
			v += ".0" // from 1.21 a release's name has all three numbers
		}
		return "GOTOOLCHAIN=go" + v + " go test ./..."
	case Node:
		return "nvm exec " + v + " npm test"
	case Rust:
		return "cargo +" + v + " test"
	case PHP:
		return "php" + v + " vendor/bin/phpunit"
	case Ruby:
		return "mise exec ruby@" + v + " -- bundle exec rake test"
	case Java, Kotlin:
		if t.Has(at(dir, "pom.xml")) {
			return "mise exec java@" + v + " -- mvn test"
		}
		return "mise exec java@" + v + " -- ./gradlew test"
	case Cpp:
		return "ctest"
	}
	return ""
}

func rerunPython(t Tree, dir string, want Version) string {
	for _, env := range venvDirs {
		if v, ok := VenvVersion(t, at(dir, env)); ok && v.Compare(want) == 0 {
			return env + "/bin/python -m pytest"
		}
	}
	if b, ok := t.Read(at(dir, "tox.ini")); ok {
		for _, v := range toxVersions(string(b)) {
			if v.Compare(want) == 0 {
				return "tox -e py" + strings.ReplaceAll(v.Short().String(), ".", "")
			}
		}
	}
	if t.Has(at(dir, "uv.lock")) {
		return "uv run --python " + want.String() + " pytest"
	}
	return "python" + want.String() + " -m pytest"
}

// python3 is where Python 2's syntax and its interpreter end.
var python3 = Version{3, 0, 0, 2}

// TestCommand is argv, a test command read from a project's files, as the
// project's own environment runs it: the environment's pytest, or its
// manager's, or Python 2's where the project's floor is below 3. A command
// that is not one of the defaults this replaces is returned as it is, since a
// project that wrote its command meant it.
func TestCommand(t Tree, dir string, argv []string) []string {
	if !slices.Equal(argv, []string{"pytest"}) && !slices.Equal(argv, []string{"python3", "-m", "pytest"}) {
		return argv
	}
	floor, pinned := ReadPins(t, Python, at(dir, "x")).EffectiveFloor()
	two := pinned && floor.Version.Compare(python3) < 0
	for _, env := range venvDirs {
		if !t.Has(at(dir, env+"/bin/pytest")) {
			continue
		}
		// An environment of the other major is not the project's.
		if v, ok := VenvVersion(t, at(dir, env)); !ok || !pinned || v.Major == floor.Version.Major {
			return []string{env + "/bin/pytest"}
		}
	}
	switch {
	case two:
		return []string{"python2.7", "-m", "pytest"}
	case t.Has(at(dir, "uv.lock")):
		return []string{"uv", "run", "pytest"}
	case t.Has(at(dir, "poetry.lock")):
		return []string{"poetry", "run", "pytest"}
	}
	return argv
}
