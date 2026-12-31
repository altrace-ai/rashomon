package lang

import (
	"bytes"
	"encoding/binary"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/wiregraph"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// What an index must be before the units an edit reaches are read from it as
// all of them (ScopeEdges): written by the readers this build has, at the
// commit the work tree is on. An index short of either may lack an edge the
// code has now, so a unit it does not name is not known to be out of reach.

// minCommit is the fewest digits an index's header names a commit by, and
// maxGitPointer the most read of a .git file or a commondir file.
const (
	minCommit              = 12
	maxGitPointer          = 4 << 10
	maxGitIndexBytes       = 16 << 20
	maxCleanCheckFiles     = 20000
	maxCleanCheckFileBytes = 8 << 20
)

// CurrentProducer reports whether prod, as an index's header names it, is
// what this build's reader of the language key writes. The strings are
// written out here because the readers import this package; a test in package
// index holds them to what each registered reader states.
func CurrentProducer(langKey, prod string) bool {
	switch langKey {
	case "go":
		return prod == "pgraph/v2" || prod == "gosource/v3"
	case "py":
		return prod == "pylite/18"
	case "ts", "rust", "java", "php", "ruby", "cpp", "scala", "kotlin", "proto":
		return prod == "scip/3+treesit/7" || prod == "treesit/7"
	case "contracts":
		return prod == "wire/v3"
	}
	return false
}

// RemoteCallsRead reports whether an index read the files of a repository for
// who serves and who calls the remote method whose contract is n, so that a
// file of a language that pass knows (ReadsRemoteCalls) with no edge to n has
// no use of it. The pass says so by having written n, or by its name among the
// header's producers; one a bound cut short read some of the files alone.
func RemoteCallsRead(h graph.Header, n graph.Node) bool {
	for _, d := range h.LeftOutDirs {
		if d.Why == graph.WireCut {
			return false
		}
	}
	return strings.HasPrefix(string(n.ID), "contract:rpc:") &&
		(n.Prov.Extractor == "wiregraph-proto" || CurrentProducer("contracts", h.Producers["contracts"]))
}

// ReadsRemoteCalls reports whether that pass reads the file at rel, by its
// language.
func ReadsRemoteCalls(rel string) bool { return wiregraph.ReadsRPC(rel) }

// IsCrossLanguageSchema reports whether langKey is a schema language whose
// declared types are referenced across languages via the wire pass.
func IsCrossLanguageSchema(langKey string) bool { return langKey == "proto" }

// ProtoTypesRead reports whether the wire pass read the repository's files
// for references to the types declared in protoFile without being cut short.
func ProtoTypesRead(h graph.Header, protoFile graph.Node) bool {
	for _, d := range h.LeftOutDirs {
		if d.Why == graph.WireCut {
			return false
		}
	}
	return protoFile.Attrs["wire_types"] == "read" || CurrentProducer("contracts", h.Producers["contracts"])
}

// ReadsProtoTypes reports whether the wire pass reads the file at rel for
// references to types a .proto file declares.
func ReadsProtoTypes(rel string) bool { return wiregraph.ReadsProtoTypes(rel) }

// ProducersCurrent reports a header that names at least one producer, and
// none but current ones.
func ProducersCurrent(producers map[string]string) bool {
	for langKey, prod := range producers {
		if !CurrentProducer(langKey, prod) {
			return false
		}
	}
	return len(producers) > 0
}

// HeadMatchesCommit reports whether the work tree at base is on the commit an
// index was built at. A header names a commit by its first digits, so
// indexCommit is matched as the head of the whole hash; one too short to be a
// commit's, as the name of no commit is, matches none. Neither does a base
// that is no work tree's root, or whose HEAD names no commit.
func HeadMatchesCommit(base, indexCommit string) bool {
	if len(indexCommit) < minCommit {
		return false
	}
	gitDir, common, ok := gitDirsAt(base)
	if !ok {
		return false
	}
	_, commit := GitHead(gitDir, common)
	return len(commit) >= 40 && isHex(commit) && strings.HasPrefix(commit, indexCommit)
}

// WorkTreeClean reports whether tracked files in base match HEAD byte-for-byte
// and no untracked dependency manifests or lockfiles exist in the work tree.
// Fails closed (false) if the repository or git index cannot be verified.
func WorkTreeClean(base string) bool {
	gitDir, common, ok := gitDirsAt(base)
	if !ok {
		return false
	}
	idxRaw, err := regfile.ReadCapped(filepath.Join(gitDir, "index"), maxGitIndexBytes)
	if err != nil {
		return false
	}
	entries, ok := parseGitIndexEntries(idxRaw)
	if !ok || len(entries) > maxCleanCheckFiles {
		return false
	}
	readHEAD, closeHEAD := LastCommit(gitDir, common)
	defer closeHEAD()
	tracked := make(map[string]bool, len(entries))
	for _, e := range entries {
		tracked[e.path] = true
		if e.mode&0o170000 == 0o160000 {
			continue // gitlink submodule
		}
		headData, inHead := readHEAD(e.path)
		if !inHead {
			return false
		}
		p := filepath.Join(base, filepath.FromSlash(e.path))
		if e.mode&0o170000 == 0o120000 {
			linkTarget, err := os.Readlink(p)
			if err != nil || linkTarget != string(headData) {
				return false
			}
			continue
		}
		diskData, err := regfile.ReadNoLink(p, maxCleanCheckFileBytes)
		if err != nil || !bytes.Equal(headData, diskData) {
			return false
		}
	}
	return !hasUntrackedDepManifest(base, tracked)
}

type gitIndexEntry struct {
	path string
	mode uint32
}

func parseGitIndexEntries(data []byte) ([]gitIndexEntry, bool) {
	if len(data) < 32 || string(data[:4]) != "DIRC" {
		return nil, false
	}
	ver := binary.BigEndian.Uint32(data[4:8])
	if ver < 2 || ver > 4 {
		return nil, false
	}
	count := int(binary.BigEndian.Uint32(data[8:12]))
	if count < 0 || count > maxCleanCheckFiles {
		return nil, false
	}
	off := 12
	var prev string
	out := make([]gitIndexEntry, 0, count)
	for range count {
		entryStart := off
		if off+62 > len(data) {
			return nil, false
		}
		mode := binary.BigEndian.Uint32(data[off+24 : off+28])
		flags := binary.BigEndian.Uint16(data[off+60 : off+62])
		off += 62
		if ver >= 3 && flags&0x4000 != 0 {
			if off+2 > len(data) {
				return nil, false
			}
			off += 2
		}
		var name string
		if ver == 4 {
			strip, nextOff, ok := readGitVarint(data, off)
			if !ok || strip > len(prev) {
				return nil, false
			}
			off = nextOff
			nul := bytes.IndexByte(data[off:], 0)
			if nul < 0 {
				return nil, false
			}
			name = prev[:len(prev)-strip] + string(data[off:off+nul])
			off += nul + 1
		} else {
			nul := bytes.IndexByte(data[off:], 0)
			if nul < 0 {
				return nil, false
			}
			name = string(data[off : off+nul])
			off += nul + 1
			pad := (8 - ((off - entryStart) % 8)) % 8
			if off+pad > len(data) {
				return nil, false
			}
			off += pad
		}
		prev = name
		out = append(out, gitIndexEntry{path: name, mode: mode})
	}
	return out, true
}

func readGitVarint(data []byte, off int) (int, int, bool) {
	if off >= len(data) {
		return 0, 0, false
	}
	c := int(data[off])
	off++
	val := c & 0x7f
	for c&0x80 != 0 {
		if off >= len(data) || val > (1<<24) {
			return 0, 0, false
		}
		val++
		c = int(data[off])
		off++
		val = (val << 7) | (c & 0x7f)
	}
	return val, off, true
}

func hasUntrackedDepManifest(base string, tracked map[string]bool) bool {
	found := false
	visited := 0
	_ = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil || found {
			return nil
		}
		if p == base {
			return nil
		}
		relOS, err := filepath.Rel(base, p)
		if err != nil {
			return nil
		}
		rel := filepath.ToSlash(relOS)
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == ".rashomon" || name == "node_modules" || name == ".venv" || name == "venv" || name == "vendor" {
				return filepath.SkipDir
			}
			if strings.Count(rel, "/") >= 3 {
				return filepath.SkipDir
			}
			return nil
		}
		visited++
		if visited > 4000 {
			return filepath.SkipAll
		}
		if isDepManifestOrLock(d.Name()) && !tracked[rel] {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

func isDepManifestOrLock(base string) bool {
	if IsDirectManifestSource(base) {
		return true
	}
	switch base {
	case "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock",
		"uv.lock", "poetry.lock", "pdm.lock", "Pipfile.lock", "Cargo.lock", "go.sum":
		return true
	}
	return false
}

// IsDirectManifestSource reports whether rel names a direct dependency manifest
// (as opposed to a transitive lockfile like package-lock.json or uv.lock).
func IsDirectManifestSource(rel string) bool {
	base := path.Base(strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/"))
	switch base {
	case "package.json", "pyproject.toml", "setup.cfg", "Pipfile",
		"Cargo.toml", "go.mod", "pom.xml", "build.gradle", "build.gradle.kts",
		"Gemfile", "composer.json":
		return true
	}
	return strings.HasPrefix(base, "requirements") && strings.HasSuffix(base, ".txt")
}

// PackageImportAliases returns candidate graph package node names that an OSV
// registry package name may correspond to in ecoName (LANG-0 safe home).
func PackageImportAliases(ecoName, pkgName string) []string {
	pkg := strings.TrimSpace(pkgName)
	if pkg == "" {
		return nil
	}
	out := []string{pkg}
	add := func(s string) {
		if s == "" {
			return
		}
		for _, cur := range out {
			if cur == s {
				return
			}
		}
		out = append(out, s)
	}
	switch ecoName {
	case "Python":
		norm := normPyDistName(pkg)
		add(norm)
		add(strings.ReplaceAll(norm, "-", "_"))
		for _, mod := range pyDistToImportModules(norm) {
			add(mod)
		}
	case "Rust":
		add(strings.ReplaceAll(pkg, "-", "_"))
	case "PHP":
		add(strings.ReplaceAll(pkg, "/", `\`))
	case "Java":
		if group, _, ok := strings.Cut(pkg, ":"); ok && group != "" {
			add(group)
			parts := strings.Split(group, ".")
			if len(parts) >= 3 {
				add(strings.Join(parts[:3], "."))
			}
			if len(parts) >= 2 {
				add(strings.Join(parts[:2], "."))
			}
		}
	}
	return out
}

func normPyDistName(s string) string {
	var b strings.Builder
	gap := false
	for _, c := range []byte(strings.ToLower(strings.TrimSpace(s))) {
		if c == '-' || c == '_' || c == '.' {
			gap = true
			continue
		}
		if gap && b.Len() > 0 {
			b.WriteByte('-')
		}
		gap = false
		b.WriteByte(c)
	}
	return b.String()
}

func pyDistToImportModules(norm string) []string {
	switch norm {
	case "pyyaml":
		return []string{"yaml"}
	case "pillow":
		return []string{"PIL"}
	case "opencv-python", "opencv-python-headless", "opencv-contrib-python":
		return []string{"cv2"}
	case "beautifulsoup4":
		return []string{"bs4"}
	case "scikit-learn":
		return []string{"sklearn"}
	case "python-dotenv":
		return []string{"dotenv"}
	case "google-genai":
		return []string{"genai", "google"}
	case "pyjwt":
		return []string{"jwt"}
	case "python-dateutil":
		return []string{"dateutil"}
	case "pycryptodome", "pycryptodomex":
		return []string{"Crypto", "Cryptodome"}
	case "pyopenssl":
		return []string{"OpenSSL"}
	case "psycopg2-binary":
		return []string{"psycopg2"}
	case "python-jose":
		return []string{"jose"}
	case "python-magic":
		return []string{"magic"}
	case "mysqlclient":
		return []string{"MySQLdb"}
	case "attrs":
		return []string{"attr", "attrs"}
	case "pymupdf":
		return []string{"fitz"}
	case "ruamel-yaml":
		return []string{"ruamel"}
	}
	return nil
}

// PackagePURL builds a canonical Package URL (pkg:<type>/<name>[@<ver>]) for ecoName.
func PackagePURL(ecoName, pkgName, version string) string {
	name := strings.TrimSpace(pkgName)
	if name == "" {
		return ""
	}
	var typ string
	switch ecoName {
	case "Python":
		typ = "pypi"
		name = normPyDistName(name)
	case "Go":
		typ = "golang"
	case "Rust":
		typ = "cargo"
	case "Java":
		typ = "maven"
		if g, a, ok := strings.Cut(name, ":"); ok {
			name = g + "/" + a
		}
	case "Ruby":
		typ = "gem"
	case "PHP":
		typ = "composer"
		name = strings.ReplaceAll(name, `\`, "/")
	default:
		if strings.HasPrefix(ecoName, "Node") {
			typ = "npm"
		} else {
			typ = "generic"
		}
	}
	purl := "pkg:" + typ + "/" + name
	if v := strings.TrimSpace(version); v != "" {
		purl += "@" + v
	}
	return purl
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

// gitDirsAt is the git directory of the work tree at base, and the one that
// holds its refs: base's .git, or where that is a file the directory its
// "gitdir: " line names, and what that directory's commondir file names, else
// itself. A path on another host is never opened.
func gitDirsAt(base string) (gitDir, common string, ok bool) {
	gitDir = filepath.Join(base, ".git")
	fi, err := os.Stat(gitDir)
	if err != nil {
		return "", "", false
	}
	if !fi.IsDir() {
		b, err := regfile.ReadCapped(gitDir, maxGitPointer)
		at, named := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir: ")
		if err != nil || !named {
			return "", "", false
		}
		if gitDir, ok = gitPathFrom(base, at); !ok {
			return "", "", false
		}
	}
	at := filepath.Join(gitDir, "commondir")
	if _, err := os.Lstat(at); err != nil {
		return gitDir, gitDir, os.IsNotExist(err)
	}
	b, err := regfile.ReadCapped(at, maxGitPointer)
	if err != nil {
		return "", "", false
	}
	common, ok = gitPathFrom(gitDir, strings.TrimSpace(string(b)))
	return gitDir, common, ok
}

// gitPathFrom is the path at, which a git file in dir names, from dir.
func gitPathFrom(dir, at string) (string, bool) {
	if at == "" || strings.HasPrefix(at, "//") || strings.HasPrefix(at, `\\`) {
		return "", false
	}
	if !filepath.IsAbs(at) {
		at = filepath.Join(dir, at)
	}
	return at, true
}
