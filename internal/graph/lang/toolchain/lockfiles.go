package toolchain

import (
	"path"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
)

// Resolved is the version a lockfile gives the package name for the file rel,
// from the nearest directory above it whose lockfile holds it, and that
// lockfile. A range in a manifest resolves nothing, and a lockfile that holds
// two majors of a package does not say which one the file gets.
func Resolved(t Tree, eco Ecosystem, rel, name string) (Version, string, bool) {
	dir := path.Dir(rel)
	for range maxClimb {
		for _, l := range lockfiles(t, eco, dir) {
			body, ok := t.Read(l.src)
			if !ok {
				continue
			}
			if v, ok := oneMajor(l.read(body, name)); ok {
				return v, l.src, true
			}
		}
		if dir == "." || dir == "/" {
			break
		}
		dir = path.Dir(dir)
	}
	return Version{}, "", false
}

// oneMajor is the lowest of vs where they share a major.
func oneMajor(vs []Version) (Version, bool) {
	if len(vs) == 0 {
		return Version{}, false
	}
	low := vs[0]
	for _, v := range vs[1:] {
		if v.Major != low.Major {
			return Version{}, false
		}
		if v.Compare(low) < 0 {
			low = v
		}
	}
	return low, low.Parts > 0
}

// lockfile is a file that resolves versions and how it is read.
type lockfile struct {
	src  string
	read func(body []byte, name string) []Version
}

// lockfiles is what resolves eco's packages in dir, the most exact first.
func lockfiles(t Tree, eco Ecosystem, dir string) []lockfile {
	switch eco {
	case Python:
		out := []lockfile{{at(dir, "uv.lock"), tomlLock}, {at(dir, "poetry.lock"), tomlLock}, {at(dir, "pdm.lock"), tomlLock}, {at(dir, "Pipfile.lock"), pipfileLock}}
		for _, f := range t.List(dir) {
			if strings.HasPrefix(f, "requirements") && strings.HasSuffix(f, ".txt") {
				out = append(out, lockfile{at(dir, f), requirements})
			}
		}
		return out
	case Node:
		return []lockfile{{at(dir, "package-lock.json"), npmLock}, {at(dir, "pnpm-lock.yaml"), pnpmLock}, {at(dir, "yarn.lock"), yarnLock}, {at(dir, "bun.lock"), bunLock}}
	case Java, Kotlin:
		return []lockfile{{at(dir, "pom.xml"), pomBoot}, {at(dir, "build.gradle"), gradleBoot}, {at(dir, "build.gradle.kts"), gradleBoot}}
	}
	return nil
}

// tomlLock reads the [[package]] tables of uv.lock, poetry.lock and pdm.lock.
func tomlLock(body []byte, name string) []Version {
	var out []Version
	in := false
	for line := range strings.Lines(string(body)) {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "["):
			in = false
		case strings.HasPrefix(line, "name = "):
			in = strings.EqualFold(scalar(line[len("name = "):]), name)
		case in && strings.HasPrefix(line, "version = "):
			if v, ok := ParseVersion(scalar(line[len("version = "):])); ok {
				out = append(out, v)
			}
			in = false
		}
	}
	return out
}

func pipfileLock(body []byte, name string) []Version {
	for _, group := range [...]string{"default", "develop"} {
		if s, ok := jsonText(body, group, name, "version"); ok {
			if v, ok := ParseVersion(s); ok {
				return []Version{v}
			}
		}
	}
	return nil
}

// requirements reads the exact pins of a requirements file: `name==1.2`, an
// extra in brackets passed over.
func requirements(body []byte, name string) []Version {
	var out []Version
	for line := range strings.Lines(string(body)) {
		pkg, ver, ok := strings.Cut(line, "==")
		if !ok {
			continue
		}
		pkg, _, _ = strings.Cut(pkg, "[")
		if !strings.EqualFold(strings.TrimSpace(pkg), name) {
			continue
		}
		if v, ok := ParseVersion(ver); ok {
			out = append(out, v)
		}
	}
	return out
}

// npmLock reads the version at the root of node_modules, the one a source
// file of the package gets.
func npmLock(body []byte, name string) []Version {
	if !jsonscan.ValueSpan(body).Present() {
		return nil
	}
	s, ok := jsonText(body, "packages", "node_modules/"+name, "version")
	if !ok {
		s, ok = jsonText(body, "dependencies", name, "version")
	}
	if v, parsed := ParseVersion(s); ok && parsed {
		return []Version{v}
	}
	return nil
}

// pnpmLock reads the version each importer of pnpm-lock.yaml resolved: a key
// of the package's name with a version under it, or on its line before
// version 6 of the format.
func pnpmLock(body []byte, name string) []Version {
	var out []Version
	in := -1
	for line := range strings.Lines(string(body)) {
		text := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if text == "packages:" || text == "snapshots:" {
			break
		}
		k, v, ok := strings.Cut(text, ":")
		switch {
		case !ok:
		case in >= 0 && indent > in:
			if k == "version" {
				if v, ok := ParseVersion(scalar(v)); ok {
					out = append(out, v)
				}
			}
			continue
		case strings.Trim(k, `'"`) == name:
			in = indent
			if v, ok := ParseVersion(scalar(v)); ok {
				out = append(out, v)
			}
			continue
		}
		in = -1
	}
	return out
}

// yarnLock reads the entries of either format of yarn.lock.
func yarnLock(body []byte, name string) []Version {
	var out []Version
	in := false
	for line := range strings.Lines(string(body)) {
		if line[0] != ' ' {
			in = false
			for _, key := range strings.Split(strings.TrimRight(line, ":\n"), ",") {
				in = in || strings.HasPrefix(strings.Trim(key, `" `), name+"@")
			}
			continue
		}
		if after, ok := strings.CutPrefix(strings.TrimSpace(line), "version"); ok && in {
			if v, ok := ParseVersion(scalar(strings.TrimLeft(after, ": "))); ok {
				out = append(out, v)
			}
			in = false
		}
	}
	return out
}

// bunLock reads `"name": ["name@1.2.3", ...` of bun.lock.
func bunLock(body []byte, name string) []Version {
	_, after, ok := strings.Cut(string(body), `"`+name+`": ["`+name+"@")
	if !ok {
		return nil
	}
	if v, ok := ParseVersion(after); ok {
		return []Version{v}
	}
	return nil
}

// pomBoot is the Spring Boot version a pom.xml states: its parent's, or its
// bill of materials'.
func pomBoot(body []byte, name string) []Version {
	for _, artifact := range [...]string{name + "-starter-parent", name + "-dependencies"} {
		_, after, ok := strings.Cut(string(body), "<artifactId>"+artifact+"</artifactId>")
		if !ok {
			continue
		}
		after, _, _ = strings.Cut(after, "</parent>")
		if _, v, ok := strings.Cut(after, "<version>"); ok {
			if v, ok := ParseVersion(v); ok {
				return []Version{v}
			}
		}
	}
	return nil
}

// gradleBoot is the Spring Boot plugin's version in a Gradle build.
func gradleBoot(body []byte, _ string) []Version {
	_, after, ok := strings.Cut(string(body), "org.springframework.boot")
	if !ok {
		return nil
	}
	line, _, _ := strings.Cut(after, "\n")
	if _, v, ok := strings.Cut(line, "version"); ok {
		if v, ok := ParseVersion(strings.Trim(v, ` "'(`)); ok {
			return []Version{v}
		}
	}
	return nil
}
