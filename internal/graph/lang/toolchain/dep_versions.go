package toolchain

import (
	"path"
	"slices"
	"strings"
)

// DepSource is what stated the version of a dependency.
type DepSource uint8

const (
	// DepInstalled is the package's own metadata in the project's environment.
	DepInstalled DepSource = iota + 1
	// DepLockfile is a lockfile, or an exact pin.
	DepLockfile
	// DepManifest is the range or floor a manifest declares.
	DepManifest
)

// String is the source's name.
func (s DepSource) String() string {
	switch s {
	case DepInstalled:
		return "installed"
	case DepLockfile:
		return "lockfile"
	case DepManifest:
		return "manifest"
	}
	return "unknown"
}

// ResolvedDep is the version one file gives a package. Version holds no parts
// where a manifest declares the package and states no lower bound ("<2", "*"):
// RawSpec is then all that is known.
type ResolvedDep struct {
	Package    string
	ImportName string
	Version    Version
	RawSpec    string
	Source     string // relative file path that provided the resolution
	Kind       DepSource
}

const (
	// maxDepMetadataBytes bounds a package's metadata file and a manifest.
	maxDepMetadataBytes = 2 << 20
	// maxDepLockfileBytes bounds a lockfile.
	maxDepLockfileBytes = 8 << 20
)

// cappedReader is a Tree that refuses a file over a bound before reading it.
type cappedReader interface {
	ReadCapped(rel string, maxBytes int64) ([]byte, bool)
}

// boundedLister is a Tree that lists a directory up to a bound of the caller's.
type boundedLister interface {
	ListBounded(dir string, limit int) []string
}

// readCapped is the file rel, false where it is unknown or over maxBytes.
func readCapped(t Tree, rel string, maxBytes int64) ([]byte, bool) {
	if c, ok := t.(cappedReader); ok {
		return c.ReadCapped(rel, maxBytes)
	}
	b, ok := t.Read(rel)
	if !ok || int64(len(b)) > maxBytes {
		return nil, false
	}
	return b, true
}

// DepResolver answers which version of a package the files of one directory
// get. It reads nothing until it is asked, keeps what it read, and so is good
// for one request. It is not safe for concurrent use.
type DepResolver struct {
	tree Tree
	// dirs is the base directory and those above it, the nearest first.
	dirs  []string
	files map[string][]byte
	done  map[depKey]depAnswer
	sites map[string]*siteIndex
	// roots is whether a directory is a Python project's own.
	roots map[string]bool
}

type depKey struct {
	eco  Ecosystem
	name string
}

type depAnswer struct {
	dep ResolvedDep
	ok  bool
}

// depQuery is one question: the name as it was asked, and the package names
// it may stand for, the likeliest first. nested is the names a dotted module
// only may have, flask-testing for flask.testing: a guess until the package
// itself is seen to hold the module.
type depQuery struct {
	eco           Ecosystem
	asked         string
	names, nested []string
}

// NewDepResolver is the resolver for the files of dir.
func NewDepResolver(t Tree, dir string) *DepResolver {
	r := &DepResolver{
		tree:  t,
		files: map[string][]byte{},
		done:  map[depKey]depAnswer{},
		sites: map[string]*siteIndex{},
		roots: map[string]bool{},
	}
	dir = path.Clean(dir)
	for range maxClimb {
		r.dirs = append(r.dirs, dir)
		if dir == "." || dir == "/" {
			break
		}
		dir = path.Dir(dir)
	}
	return r
}

// ResolvePackage is the version of a package the source file rel gets.
func ResolvePackage(t Tree, eco Ecosystem, rel, importOrPkgName string) (ResolvedDep, bool) {
	return NewDepResolver(t, path.Dir(rel)).ResolvePackage(eco, importOrPkgName)
}

// ResolvePackage is the version of the package a name, as an import or a
// manifest writes it, stands for. What is installed answers before any
// lockfile, and a lockfile before any manifest: a workspace's lockfile is at
// its root and its members' ranges are not.
func (r *DepResolver) ResolvePackage(eco Ecosystem, importOrPkgName string) (ResolvedDep, bool) {
	key := depKey{eco, importOrPkgName}
	if a, ok := r.done[key]; ok {
		return a.dep, a.ok
	}
	q := depQuery{eco: eco, asked: importOrPkgName}
	q.names, q.nested = depNames(eco, importOrPkgName)
	var a depAnswer
	a.dep, a.ok = r.resolve(q, DepInstalled, DepLockfile, DepManifest)
	if !a.ok && len(q.nested) > 0 && !pyStdlibParent(q.asked) && !r.pyNamedBare(q.names) {
		// Only where nothing names the module's own package, and Python has no
		// such module itself, is one named for the whole path taken. What is
		// installed of those was asked above.
		q.names, q.nested = q.nested, nil
		a.dep, a.ok = r.resolve(q, DepLockfile, DepManifest)
	}
	r.done[key] = a
	return a.dep, a.ok
}

// resolve is what the first of kinds to answer q says.
func (r *DepResolver) resolve(q depQuery, kinds ...DepSource) (ResolvedDep, bool) {
	for _, kind := range kinds {
		if d, ok := r.nearest(kind, q); ok {
			d.ImportName, d.Kind = q.asked, kind
			return d, true
		}
	}
	return ResolvedDep{}, false
}

// nearest is what the nearest directory with a file of kind says of q. A
// range with no lower bound answers only where no directory states a version.
func (r *DepResolver) nearest(kind DepSource, q depQuery) (ResolvedDep, bool) {
	var vague ResolvedDep
	if len(q.names) == 0 {
		return vague, false
	}
	if kind == DepLockfile {
		return r.nearestLock(q)
	}
	for _, dir := range r.dirs {
		d, ok := r.lookup(kind, q, dir)
		if ok && d.Version.Parts > 0 {
			return d, true
		}
		if ok && vague.RawSpec == "" {
			vague = d
		}
		// A module's requirements are its own go.mod's and no parent's.
		if q.eco == Go && r.tree.Has(at(dir, "go.mod")) {
			break
		}
		// Nor is an environment above a Python project of its own that project's.
		if kind == DepInstalled && q.eco == Python && r.pyRoot(dir) {
			break
		}
	}
	return vague, vague.RawSpec != ""
}

// nearestLock is what the nearest directory whose lockfile mentions q's
// package says of it. One that holds incompatible versions ends the search,
// since no lockfile above it speaks for the file. A lockfile above the
// manifest that declares the package counts only where that range admits it.
func (r *DepResolver) nearestLock(q depQuery) (ResolvedDep, bool) {
	for i, dir := range r.dirs {
		d, said, ok := r.locked(q, dir)
		if !said {
			continue
		}
		if !ok {
			return ResolvedDep{}, false
		}
		for _, below := range r.dirs[:i] {
			if m, declared := r.lookup(DepManifest, q, below); declared {
				if !admits(q.eco, m.RawSpec, d.Version) {
					return ResolvedDep{}, false
				}
				break
			}
		}
		return d, true
	}
	return ResolvedDep{}, false
}

// lookup is what the environments or manifests of one directory say of q.
func (r *DepResolver) lookup(kind DepSource, q depQuery, dir string) (ResolvedDep, bool) {
	if kind == DepInstalled && q.eco == Python {
		return r.pyInstalled(q, dir)
	}
	for _, name := range q.names {
		var d ResolvedDep
		var ok bool
		switch {
		case kind == DepInstalled && q.eco == Node:
			d, ok = r.nodeInstalled(dir, name)
		case kind == DepManifest:
			d, ok = r.declared(q.eco, dir, name)
		}
		if ok {
			return d, true
		}
	}
	return ResolvedDep{}, false
}

// declared is what the manifests of dir say of the package name.
func (r *DepResolver) declared(eco Ecosystem, dir, name string) (ResolvedDep, bool) {
	switch eco {
	case Python:
		return r.pyDeclared(dir, name)
	case Node:
		return r.nodeDeclared(dir, name)
	case Rust:
		return r.cargoDeclared(dir, name)
	case Go:
		return r.goDeclared(dir, name)
	case Java, Kotlin:
		return r.pomDeclared(dir, name)
	}
	return ResolvedDep{}, false
}

// depNames is the package names a name may stand for in eco, none for a name
// that is no package's: a relative import, or a path out of the tree. nested
// is the ones only a dotted module's whole path suggests.
func depNames(eco Ecosystem, name string) (names, nested []string) {
	name = strings.TrimSpace(name)
	switch eco {
	case Python:
		return pyNames(name)
	case Node:
		name = nodePackage(name)
	case Rust:
		name, _, _ = strings.Cut(name, "::")
	case Go, Java, Kotlin:
	default:
		return nil, nil
	}
	if name == "" {
		return nil, nil
	}
	return []string{name}, nil
}

// normalizePyPkg is a distribution's name as PEP 503 compares it.
func normalizePyPkg(name string) string {
	var b strings.Builder
	gap := false
	for _, c := range []byte(strings.ToLower(strings.TrimSpace(name))) {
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

// pyAlias is the distribution of a module named otherwise, "" for none known.
func pyAlias(module string) string {
	switch module {
	case "PIL":
		return "pillow"
	case "cv2":
		return "opencv-python"
	case "yaml":
		return "pyyaml"
	case "bs4":
		return "beautifulsoup4"
	case "sklearn":
		return "scikit-learn"
	case "dotenv":
		return "python-dotenv"
	case "genai", "google.genai":
		return "google-genai"
	case "jwt":
		return "pyjwt"
	case "dateutil":
		return "python-dateutil"
	}
	return ""
}

// pyStdlibParent reports a dotted module whose top level is Python's own:
// importlib.metadata is no importlib-metadata, though that is a package too.
func pyStdlibParent(name string) bool {
	switch top, _, _ := strings.Cut(strings.TrimSpace(name), "."); top {
	case "importlib", "concurrent", "xml", "email", "urllib", "http", "json", "asyncio", "unittest", "logging", "multiprocessing", "os", "sys", "collections", "functools", "itertools", "pathlib", "typing", "dataclasses", "sqlite3", "html", "csv", "re", "io", "datetime", "subprocess", "socket", "ssl", "hashlib", "hmac", "base64", "tarfile", "zipfile", "shutil", "tempfile", "argparse", "configparser", "inspect", "traceback", "warnings", "contextlib", "decimal", "fractions", "statistics", "math", "random", "secrets", "time", "zoneinfo",
		"enum", "abc", "copy", "pickle", "struct", "codecs", "ctypes", "signal", "threading", "queue", "select", "selectors", "mmap", "glob", "fnmatch", "linecache", "pprint", "textwrap", "difflib", "string", "unicodedata", "distutils", "venv", "sysconfig", "platform", "errno", "gc", "weakref", "types", "operator", "numbers", "heapq", "bisect", "array", "graphlib", "tomllib":
		return true
	}
	return false
}

// lockedDep is one version a lockfile holds of a package.
type lockedDep struct {
	pkg, raw string
	ver      Version
}

// depLock is a lockfile and how it is read. member is the base directory as
// the lockfile's own directory names it, "." for that directory.
type depLock struct {
	name string
	cap  int64
	read func(body []byte, name, member string) []lockedDep
}

// depLocks is what locks eco's packages in dir, the first to answer winning.
func (r *DepResolver) depLocks(eco Ecosystem, dir string) []depLock {
	switch eco {
	case Python:
		locks := []depLock{
			{"uv.lock", maxDepLockfileBytes, pyTomlLock},
			{"poetry.lock", maxDepLockfileBytes, pyTomlLock},
			{"pdm.lock", maxDepLockfileBytes, pyTomlLock},
			{"Pipfile.lock", maxDepLockfileBytes, pyPipfileLock},
		}
		for _, f := range r.requirementFiles(dir) {
			locks = append(locks, depLock{f, maxDepMetadataBytes, pyPins})
		}
		return locks
	case Node:
		return []depLock{
			{"pnpm-lock.yaml", maxDepLockfileBytes, nodePnpmLock},
			{"package-lock.json", maxDepLockfileBytes, nodeNpmLock},
			{"yarn.lock", maxDepLockfileBytes, nodeYarnLock},
			{"bun.lock", maxDepLockfileBytes, nodeBunLock},
		}
	case Rust:
		return []depLock{{"Cargo.lock", maxDepLockfileBytes, cargoLock}}
	}
	return nil
}

// requirementFiles is the requirements files of dir, requirements.txt first.
func (r *DepResolver) requirementFiles(dir string) []string {
	var out []string
	for _, f := range r.list(dir, maxSiteEntries) {
		switch {
		case f == "requirements.txt":
			out = slices.Insert(out, 0, f)
		case strings.HasPrefix(f, "requirements") && strings.HasSuffix(f, ".txt"):
			out = append(out, f)
		}
	}
	return out[:min(len(out), maxRequirementFiles)]
}

// declaredAs is a manifest's dependency at the lowest version spec admits.
func declaredAs(pkg, spec, src string) ResolvedDep {
	v, _ := LowerBound(spec)
	return ResolvedDep{Package: pkg, Version: v, RawSpec: spec, Source: src}
}

// locked is the version the lockfiles of dir give the first of q's names they
// mention. said is whether they mention any, though they agree on no version.
func (r *DepResolver) locked(q depQuery, dir string) (dep ResolvedDep, said, ok bool) {
	locks := r.depLocks(q.eco, dir)
	for _, name := range q.names {
		for _, l := range locks {
			src := at(dir, l.name)
			body, known := r.read(src, l.cap)
			if !known {
				continue
			}
			held := l.read(body, name, r.below(dir))
			said = said || len(held) > 0
			if len(held) > 1 {
				if m, declared := r.nearest(DepManifest, q); declared {
					held = admitted(held, m)
				}
			}
			if d, one := agreed(held); one {
				return ResolvedDep{Package: d.pkg, Version: d.ver, RawSpec: d.raw, Source: src}, true, true
			}
		}
		if said {
			break
		}
	}
	return ResolvedDep{}, said, false
}

// admits reports that the range a manifest of eco declares lets v in. What it
// cannot read, a URL or a tag, it lets in.
func admits(eco Ecosystem, spec string, v Version) bool {
	spec = strings.TrimPrefix(spec, "workspace:")
	if alias, ok := strings.CutPrefix(spec, "npm:"); ok {
		spec = alias[strings.LastIndexByte(alias, '@')+1:]
	}
	if strings.ContainsAny(spec, ":/") {
		return true
	}
	for _, alt := range strings.Split(strings.ReplaceAll(spec, "||", "|"), "|") {
		if admitsAll(eco, alt, v) {
			return true
		}
	}
	return false
}

// admitsAll reports that each comparator of one alternative lets v in.
func admitsAll(eco Ecosystem, alt string, v Version) bool {
	const ops = "<>=~^! ,\t"
	if low, high, ok := strings.Cut(alt, " - "); ok {
		alt = ">=" + low + " <=" + high
	}
	for alt != "" {
		word := strings.TrimLeft(alt, ops)
		op := strings.Trim(alt[:len(alt)-len(word)], " ,\t")
		end := strings.IndexAny(word, ops)
		if end < 0 {
			end = len(word)
		}
		word, alt = word[:end], word[end:]
		if w, ok := ParseVersion(word); ok && !compares(eco, op, v, w, strings.Contains(word, "*")) {
			return false
		}
	}
	return true
}

// compares reports that v is op w. A bare version is a caret range in
// Cargo.toml, and elsewhere the version itself. Python alone reads the parts
// w leaves out as zeros, but for a wildcard: elsewhere "<=3" admits 3.1.
func compares(eco Ecosystem, op string, v, w Version, wild bool) bool {
	a, b := v, w
	if eco == Python && !wild {
		a.Parts, b.Parts = 3, 3
	}
	if op == "" && eco == Rust && !wild {
		op = "^"
	}
	c := a.Compare(b)
	switch op {
	case "<":
		return c < 0
	case "<=":
		return c <= 0
	case ">":
		return c > 0
	case ">=":
		return c >= 0
	case "!=":
		return c != 0
	case "", "=", "==", "===":
		return c == 0
	case "^":
		return c >= 0 && sameLine(v, w)
	case "~", "~>", "~=":
		line := w
		line.Parts = min(w.Parts, 2)
		if op == "~=" { // ~=1.4 admits 1.5, and ~1.4 does not
			line.Parts = max(w.Parts, 2) - 1
		}
		return c >= 0 && v.Compare(line) == 0
	}
	return true
}

// below is the base directory relative to dir, one of those above it.
func (r *DepResolver) below(dir string) string {
	switch base := r.dirs[0]; dir {
	case base:
		return "."
	case ".":
		return base
	default:
		return strings.TrimPrefix(base, dir+"/")
	}
}

// sameLine reports two versions a caret range could both admit: one major,
// or one minor before 1.0.
func sameLine(v, w Version) bool {
	return v.Major == w.Major && (v.Major != 0 || v.Parts < 2 || w.Parts < 2 || v.Minor == w.Minor)
}

// admitted is those of held the manifest's range m admits, where that range
// keeps to one line of versions, and held where it does not say.
func admitted(held []lockedDep, m ResolvedDep) []lockedDep {
	if m.Version.Parts == 0 || strings.ContainsAny(m.RawSpec, "<>*|!") {
		return held
	}
	var out []lockedDep
	for _, d := range held {
		if sameLine(d.ver, m.Version) && d.ver.Compare(m.Version) >= 0 {
			out = append(out, d)
		}
	}
	if out == nil {
		return held
	}
	return out
}

// agreed is the lowest of held, false where they are of incompatible lines:
// the lockfile then does not say which one the file gets.
func agreed(held []lockedDep) (lockedDep, bool) {
	if len(held) == 0 {
		return lockedDep{}, false
	}
	low := held[0]
	for _, d := range held[1:] {
		if !sameLine(d.ver, low.ver) {
			return lockedDep{}, false
		}
		if d.ver.Compare(low.ver) < 0 {
			low = d
		}
	}
	return low, true
}

// lockEntry appends the version raw of pkg, where raw is one.
func lockEntry(held []lockedDep, pkg, raw string) []lockedDep {
	if v, ok := ParseVersion(raw); ok {
		held = append(held, lockedDep{pkg, raw, v})
	}
	return held
}

// read is a file through the resolver's memory.
func (r *DepResolver) read(rel string, maxBytes int64) ([]byte, bool) {
	b, seen := r.files[rel]
	if !seen {
		var ok bool
		if b, ok = readCapped(r.tree, rel, maxBytes); ok && b == nil {
			b = []byte{} // an empty file is known, and nil is not
		}
		r.files[rel] = b
	}
	return b, b != nil
}

// list is a directory's names, none where there are more than limit.
func (r *DepResolver) list(dir string, limit int) []string {
	if l, ok := r.tree.(boundedLister); ok {
		return l.ListBounded(dir, limit)
	}
	names := r.tree.List(dir)
	if len(names) > limit {
		return nil
	}
	return names
}

// CompanionPackages is the packages whose version decides how pkg behaves
// though the project names pkg alone.
func CompanionPackages(eco Ecosystem, pkg string) []string {
	if eco != Python {
		return nil
	}
	switch normalizePyPkg(pkg) {
	case "boto3":
		return []string{"botocore"}
	case "botocore":
		return []string{"urllib3", "jmespath"}
	case "pydantic":
		return []string{"pydantic-core"}
	}
	return nil
}

// ResolveCompanions is each companion of pkg whose version is known.
func (r *DepResolver) ResolveCompanions(eco Ecosystem, pkg string) []ResolvedDep {
	var out []ResolvedDep
	for _, name := range CompanionPackages(eco, pkg) {
		if d, ok := r.ResolvePackage(eco, name); ok {
			out = append(out, d)
		}
	}
	return out
}
