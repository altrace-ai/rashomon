package toolchain

import (
	"bytes"
	"path"
	"strings"
)

// overlay is a Tree with one file's bytes replaced: the project as it was
// before a call, or as it would be.
type overlay struct {
	Tree
	rel  string
	body []byte
}

func (o overlay) Read(rel string) ([]byte, bool) {
	if rel == o.rel {
		return o.body, true
	}
	return o.Tree.Read(rel)
}

// Pinning is the ecosystems whose version the file rel may state, none for a
// file that states no version. It is what a caller asks before it reads
// anything.
func Pinning(rel string) []Ecosystem {
	base := path.Base(rel)
	switch base {
	case "Dockerfile", "Containerfile", ".gitlab-ci.yml":
		return Ecosystems()
	case "pyproject.toml", "setup.py", "setup.cfg", "runtime.txt", "tox.ini", ".python-version":
		return []Ecosystem{Python}
	case "go.mod":
		return []Ecosystem{Go}
	case "package.json", ".nvmrc", ".node-version":
		return []Ecosystem{Node}
	case "pom.xml", "build.gradle", "build.gradle.kts", ".java-version", ".sdkmanrc":
		return []Ecosystem{Java}
	case "Cargo.toml", "rust-toolchain", "rust-toolchain.toml":
		return []Ecosystem{Rust}
	case "CMakeLists.txt", "Makefile":
		return []Ecosystem{Cpp}
	case "Gemfile", ".ruby-version":
		return []Ecosystem{Ruby}
	case "composer.json":
		return []Ecosystem{PHP}
	}
	switch {
	case strings.HasSuffix(base, ".gemspec"):
		return []Ecosystem{Ruby}
	case path.Dir(rel) == ".github/workflows":
		return Ecosystems()
	}
	return nil
}

// before is the file as it was before the change, its new texts put back to
// the old ones, false where that cannot be known: a file written whole, or a
// text no longer in it once and in one place.
func (ch Change) before() ([]byte, bool) {
	if ch.Whole || len(ch.From) != len(ch.To) || len(ch.To) == 0 {
		return nil, false
	}
	body := ch.Src
	for i := len(ch.To) - 1; i >= 0; i-- {
		to := []byte(ch.To[i])
		if len(to) == 0 || bytes.Count(body, to) != 1 {
			return nil, false
		}
		body = bytes.Replace(body, to, []byte(ch.From[i]), 1)
	}
	return body, true
}

// ScanPin is the pin a landed change raised: a version the file states for
// what the code runs on, supports or is tested on that was lower before the
// call. Since is the new version and Floor the one it replaced. Raising the
// floor makes any mismatch with it go away, so it is the one edit that can
// hide the others.
func ScanPin(t Tree, ch Change) (Note, bool) {
	ecos := Pinning(ch.Rel)
	if len(ecos) == 0 || len(ch.Src) == 0 || len(ch.Src) > MaxSource {
		return Note{}, false
	}
	old, ok := ch.before()
	if !ok {
		return Note{}, false
	}
	for _, eco := range ecos {
		was := stated(overlay{t, ch.Rel, old}, eco, ch.Rel)
		now := stated(overlay{t, ch.Rel, ch.Src}, eco, ch.Rel)
		for _, w := range was {
			for _, n := range now {
				if n.Kind != w.Kind || n.Field != w.Field || n.Version.Compare(w.Version) <= 0 {
					continue
				}
				return Note{Class: PinRaised, Runtime: eco.Name(), Since: n.Version.String(), Floor: w.Version.String(), Source: ch.Rel}, true
			}
		}
	}
	return Note{}, false
}

// stated is the lowest pin of each field that the file rel states of eco: a
// matrix that gained a newer version raised nothing.
func stated(t Tree, eco Ecosystem, rel string) []Pin {
	dir := path.Dir(rel)
	if dir == ".github/workflows" {
		dir = "."
	}
	var out []Pin
next:
	for _, p := range pinsIn(t, eco, dir).All {
		if p.Source != rel || p.Kind == Advisory {
			continue
		}
		for i := range out {
			if out[i].Kind == p.Kind && out[i].Field == p.Field {
				if p.Version.Compare(out[i].Version) < 0 {
					out[i] = p
				}
				continue next
			}
		}
		out = append(out, p)
	}
	return out
}

// upgradeWords are how a request for a newer runtime is put. A stem stands
// for its forms.
var upgradeWords = [...]string{"upgrad", "bump", "migrat", "moderni", "raise the", "drop support", "drop python", "newer version", "latest version",
	"minimum version", "require at least", "move to", "switch to", "update the runtime", "update to"}

// UpgradeIntent reports whether a request asks for the pin to move: by a word
// for it, or by naming the version it moved to, by its minor at least.
func UpgradeIntent(text, to string) bool {
	if v, ok := ParseVersion(to); ok {
		to = v.Short().String()
	}
	low := strings.ToLower(text)
	for _, w := range upgradeWords {
		if i := strings.Index(low, w); i >= 0 && (i == 0 || !isWord(low[i-1])) {
			return true
		}
	}
	for i := 0; to != ""; {
		n := strings.Index(low[i:], to)
		if n < 0 {
			break
		}
		from, end := i+n, i+n+len(to)
		if (from == 0 || low[from-1] != '.' && !isDigit(low[from-1])) && (end == len(low) || !isDigit(low[end])) {
			return true
		}
		i = end
	}
	return false
}
