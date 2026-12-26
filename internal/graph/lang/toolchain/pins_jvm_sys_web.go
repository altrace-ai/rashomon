package toolchain

import (
	"strings"
)

// javaPins reads the files that pin the JVM in dir, for Java and Kotlin.
func javaPins(t Tree, dir string, p *Pins) {
	dockerPins(t, dir, p, false, func(base, tag string) (Version, bool) {
		switch base {
		case "eclipse-temurin", "openjdk", "amazoncorretto":
		case "maven", "gradle":
			// maven:3.9-eclipse-temurin-17-alpine, gradle:8-jdk17: the JDK is
			// the number after its own name.
			jdk := ""
			for _, mark := range [...]string{"temurin-", "corretto-", "jdk-", "jdk"} {
				if _, after, ok := strings.Cut(tag, mark); ok {
					jdk = after
					break
				}
			}
			tag = jdk
		default:
			return Version{}, false
		}
		v, ok := ParseVersion(tag)
		return V(normal(Java, v).Major), ok
	})
	pomPins(t, at(dir, "pom.xml"), p)
	for _, name := range [...]string{"build.gradle", "build.gradle.kts"} {
		gradlePins(t, at(dir, name), p)
	}
	fileVersion(t, at(dir, ".java-version"), p, Local, "")
	if body, ok := t.Read(at(dir, ".sdkmanrc")); ok {
		if s, ok := keyed(string(body), "", "java"); ok {
			v, _ := ParseVersion(s)
			p.add(Local, normal(Java, v), at(dir, ".sdkmanrc"), "java")
		}
	}
}

// pomPins adds the compiler level a pom.xml states, by the first of its forms
// that holds a number: a value such as ${java.version} names another tag.
func pomPins(t Tree, src string, p *Pins) {
	body, ok := t.Read(src)
	if !ok {
		return
	}
	for _, tag := range [...]string{"maven.compiler.release", "release", "maven.compiler.source", "java.version", "source",
		"maven.compiler.target", "target"} {
		_, after, ok := strings.Cut(string(body), "<"+tag+">")
		if !ok {
			continue
		}
		if v, ok := ParseVersion(after); ok {
			p.add(Manifest, normal(Java, v), src, tag)
			return
		}
	}
}

// gradlePins adds each level a Gradle build states. An Android minSdk is an
// API level and no Java version, so it is on record and never a floor.
func gradlePins(t Tree, src string, p *Pins) {
	b, ok := t.Read(src)
	if !ok {
		return
	}
	body := lex(Java, b).text
	for _, k := range [...]struct {
		key  string
		kind PinKind
	}{{"languageVersion", Manifest}, {"jvmToolchain", Manifest}, {"sourceCompatibility", Manifest}, {"jvmTarget", Manifest}, {"minSdk", Advisory}} {
		_, after, ok := strings.Cut(string(body), k.key)
		if !ok {
			continue
		}
		line, _, _ := strings.Cut(after, "\n")
		// JavaVersion.VERSION_1_8 spells its point as an underscore.
		i := strings.IndexAny(line, "0123456789")
		if i < 0 {
			continue
		}
		if v, ok := ParseVersion(strings.ReplaceAll(line[i:], "_", ".")); ok {
			if k.kind != Advisory {
				v = normal(Java, v)
			}
			p.add(k.kind, v, src, k.key)
		}
	}
}

// rustPins reads the files that pin Rust in dir. The edition is no version of
// the compiler, so it is kept apart and decides only what an edition decides.
func rustPins(t Tree, dir string, p *Pins) {
	dockerPins(t, dir, p, false, func(base, tag string) (Version, bool) {
		v, ok := minorOf(ParseVersion(tag))
		return v, ok && base == "rust"
	})
	src := at(dir, "Cargo.toml")
	if b, ok := t.Read(src); ok {
		for _, section := range [...]string{"package", "workspace.package"} {
			if s, ok := keyed(string(b), section, "rust-version"); ok {
				v, _ := minorOf(ParseVersion(s))
				p.add(Manifest, v, src, "rust-version")
			}
			if s, ok := keyed(string(b), section, "edition"); ok && p.Edition == 0 {
				if v, ok := ParseVersion(s); ok {
					p.Edition, p.EditionSource = v.Major, src
				}
			}
		}
	}
	if b, ok := t.Read(at(dir, "rust-toolchain.toml")); ok {
		if s, ok := keyed(string(b), "toolchain", "channel"); ok {
			v, _ := minorOf(ParseVersion(s))
			p.add(Local, v, at(dir, "rust-toolchain.toml"), "channel")
		}
	}
	fileVersion(t, at(dir, "rust-toolchain"), p, Local, "")
}

// cppPins reads the files that set the C++ standard in dir.
func cppPins(t Tree, dir string, p *Pins) {
	if b, ok := t.Read(at(dir, "CMakeLists.txt")); ok {
		src := at(dir, "CMakeLists.txt")
		for _, key := range [...]string{"CXX_STANDARD ", "cxx_std_"} {
			for body := string(b); ; {
				_, after, ok := strings.Cut(body, key)
				if !ok {
					break
				}
				p.add(Manifest, cppStandard(strings.TrimSpace(after)), src, strings.TrimSpace(key))
				body = after
			}
		}
	}
	for _, name := range [...]string{"Makefile", "compile_commands.json", "build/compile_commands.json"} {
		b, ok := t.Read(at(dir, name))
		if !ok {
			continue
		}
		for _, flag := range [...]string{"-std=c++", "-std=gnu++"} {
			if _, after, ok := strings.Cut(string(b), flag); ok {
				p.add(Manifest, cppStandard(after), at(dir, name), "-std")
			}
		}
	}
}

// cppStandard is the standard s starts with, a draft's name read as the
// standard it became.
func cppStandard(s string) Version {
	if len(s) < 2 {
		return Version{}
	}
	switch s[:2] {
	case "98", "03":
		return V(3)
	case "0x", "11":
		return V(11)
	case "1y", "14":
		return V(14)
	case "1z", "17":
		return V(17)
	case "2a", "20":
		return V(20)
	case "2b", "23":
		return V(23)
	case "2c", "26":
		return V(26)
	}
	return Version{}
}

// rubyPins reads the files that pin Ruby in dir.
func rubyPins(t Tree, dir string, p *Pins) {
	dockerPins(t, dir, p, false, func(base, tag string) (Version, bool) {
		v, ok := minorOf(ParseVersion(tag))
		return v, ok && base == "ruby"
	})
	if b, ok := t.Read(at(dir, "Gemfile")); ok {
		for line := range strings.Lines(string(b)) {
			after, ok := strings.CutPrefix(strings.TrimSpace(line), "ruby ")
			if !ok {
				continue
			}
			var low Version
			for _, c := range strings.Split(after, ",") {
				if v, ok := minorOf(LowerBound(scalar(c))); ok && low.Parts == 0 {
					low = v
				}
			}
			p.add(Manifest, low, at(dir, "Gemfile"), "ruby")
		}
	}
	if b, ok := t.Read(at(dir, "Gemfile.lock")); ok {
		if _, after, ok := strings.Cut(string(b), "RUBY VERSION"); ok {
			v, _ := minorOf(ParseVersion(strings.TrimPrefix(strings.TrimSpace(after), "ruby ")))
			p.add(Local, v, at(dir, "Gemfile.lock"), "RUBY VERSION")
		}
	}
	for _, name := range t.List(dir) {
		if !strings.HasSuffix(name, ".gemspec") {
			continue
		}
		if b, ok := t.Read(at(dir, name)); ok {
			if s, ok := gemspecFloor(string(b)); ok {
				p.add(Manifest, s, at(dir, name), "required_ruby_version")
			}
		}
	}
	fileVersion(t, at(dir, ".ruby-version"), p, Local, "ruby-")
}

// gemspecFloor is the required_ruby_version of a gemspec, whose value is a
// string or a Gem::Requirement around one.
func gemspecFloor(body string) (Version, bool) {
	_, after, ok := strings.Cut(body, "required_ruby_version")
	if !ok {
		return Version{}, false
	}
	line, _, _ := strings.Cut(after, "\n")
	i := strings.IndexAny(line, `"'`)
	if i < 0 {
		return Version{}, false
	}
	return minorOf(LowerBound(scalar(line[i:])))
}

// phpPins reads the files that pin PHP in dir.
func phpPins(t Tree, dir string, p *Pins) {
	dockerPins(t, dir, p, false, func(base, tag string) (Version, bool) {
		v, ok := minorOf(ParseVersion(tag))
		return v, ok && base == "php"
	})
	src := at(dir, "composer.json")
	body, ok := readJSON(t, src)
	if !ok {
		return
	}
	if s, ok := jsonText(body, "require", "php"); ok {
		// Composer reads one bar as it reads two.
		v, _ := LowerBound(strings.ReplaceAll(strings.ReplaceAll(s, "||", "|"), "|", "||"))
		p.add(Manifest, v, src, "require.php")
	}
	if s, ok := jsonText(body, "config", "platform", "php"); ok {
		v, _ := ParseVersion(s)
		p.add(Manifest, v, src, "config.platform.php")
	}
}

// ciKey is the setup action's version key for an ecosystem, and the image a
// CI job names for it.
func ciKey(e Ecosystem) (key, image string) {
	switch e {
	case Python:
		return "python-version", "python"
	case Go:
		return "go-version", "golang"
	case Node:
		return "node-version", "node"
	case Java, Kotlin:
		return "java-version", "eclipse-temurin"
	case Rust:
		return "toolchain", "rust"
	case Ruby:
		return "ruby-version", "ruby"
	case PHP:
		return "php-versions", "php"
	}
	return "", ""
}

// maxWorkflows is how many workflow files are read, in the order Tree lists
// them.
const maxWorkflows = 16

// ciPins adds each version the project's CI tests on.
func ciPins(t Tree, eco Ecosystem, p *Pins) {
	key, image := ciKey(eco)
	if key == "" {
		return
	}
	add := func(src string, vs []Version) {
		for _, v := range vs {
			if eco != Node && eco != Java && eco != Kotlin && v.Parts < 2 {
				continue
			}
			p.add(CI, normal(eco, v), src, key)
		}
	}
	const dir = ".github/workflows"
	n := 0
	for _, name := range t.List(dir) {
		if !strings.HasSuffix(name, ".yml") && !strings.HasSuffix(name, ".yaml") {
			continue
		}
		if n++; n > maxWorkflows {
			break
		}
		if b, ok := t.Read(dir + "/" + name); ok {
			add(dir+"/"+name, yamlVersions(string(b), key, true))
			if eco == PHP {
				add(dir+"/"+name, yamlVersions(string(b), "php-version", true))
			}
		}
	}
	if b, ok := t.Read(".gitlab-ci.yml"); ok {
		for line := range strings.Lines(string(b)) {
			if after, ok := strings.CutPrefix(strings.TrimLeft(line, " \t-"), "image:"); ok {
				if tag, ok := strings.CutPrefix(scalar(after), image+":"); ok {
					if v, ok := ParseVersion(tag); ok {
						add(".gitlab-ci.yml", []Version{v})
					}
				}
			}
		}
	}
}

// yamlVersions is the versions the key of a workflow holds: a scalar, a flow
// list, or the block list under it. A value of ${{ matrix.NAME }} is read
// from the matrix's own key, once.
func yamlVersions(body, key string, follow bool) []Version {
	var out []Version
	listed := -1
	for line := range strings.Lines(body) {
		text, _, _ := strings.Cut(line, " #")
		indent := len(text) - len(strings.TrimLeft(text, " "))
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		item, isItem := strings.CutPrefix(text, "- ")
		if listed >= 0 {
			if v, ok := ParseVersion(scalar(item)); isItem && ok && indent >= listed {
				out = append(out, v)
				continue
			}
			listed = -1
		}
		k, value, ok := strings.Cut(strings.TrimSpace(item), ":")
		if !ok || strings.Trim(k, `"'`) != key {
			continue
		}
		value = strings.TrimSpace(value)
		switch {
		case value == "":
			listed = indent
		case strings.Contains(value, "${{"):
			_, name, ok := strings.Cut(value, "matrix.")
			n := 0
			for n < len(name) && (isWord(name[n]) || name[n] == '-') {
				n++
			}
			if ok && follow && name[:n] != key {
				out = append(out, yamlVersions(body, name[:n], false)...)
			}
		default:
			for _, x := range strings.Split(strings.Trim(value, "[]"), ",") {
				if v, ok := LowerBound(scalar(x)); ok {
					out = append(out, v)
				}
			}
		}
	}
	return out
}
