package pgraph

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/tools/go/packages"
)

// Caps on what Load will read.
const (
	// MaxSourceFileBytes bounds a go.mod or a go.sum read for hashing, and a
	// source file read for parsing (boundary.go). A Go file a load compiled is
	// hashed whole, whatever its size (hashStream): the go tool and the type
	// checker have read all of it by then, so a cap there bounds nothing and
	// fails every sync of a module with one large generated file.
	MaxSourceFileBytes = 8 << 20
	// MaxPackages bounds the packages one scan root may resolve to.
	MaxPackages = 50_000
)

var (
	platformName = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	tagName      = regexp.MustCompile(`^[A-Za-z0-9_.]+$`)
)

// Config is the build configuration a scan is read under. cgo is always off:
// the graph is of pure Go, and cgo boundaries are a later slice's "unknown".
// Zero GOOS and GOARCH mean the host's.
type Config struct {
	GOOS, GOARCH string
	Tags         []string
}

// canon fills defaults and sorts and de-duplicates the tags, without
// validating.
func (c Config) canon() Config {
	if c.GOOS == "" {
		c.GOOS = runtime.GOOS
	}
	if c.GOARCH == "" {
		c.GOARCH = runtime.GOARCH
	}
	tags := append([]string(nil), c.Tags...)
	sort.Strings(tags)
	c.Tags = tags[:0]
	for i, t := range tags {
		if i == 0 || t != tags[i-1] {
			c.Tags = append(c.Tags, t)
		}
	}
	return c
}

// String is the canonical spelling stored on facts: goos/goarch/cgo=0/tags=a,b.
func (c Config) String() string {
	c = c.canon()
	return fmt.Sprintf("%s/%s/cgo=0/tags=%s", c.GOOS, c.GOARCH, strings.Join(c.Tags, ","))
}

// validate refuses anything that could be read as a flag or a path.
func (c Config) validate() error {
	if !platformName.MatchString(c.GOOS) {
		return fmt.Errorf("pgraph: bad GOOS %q", c.GOOS)
	}
	if !platformName.MatchString(c.GOARCH) {
		return fmt.Errorf("pgraph: bad GOARCH %q", c.GOARCH)
	}
	for _, t := range c.Tags {
		if !tagName.MatchString(t) {
			return fmt.Errorf("pgraph: bad build tag %q", t)
		}
	}
	return nil
}

// forced is every variable the loader pins, in output order. GOFLAGS replaces
// the caller's so a stray -mod=mod cannot make the go tool edit go.mod or
// fetch; GOWORK and GOENV keep a workspace file or a user env file from
// changing what a scan root resolves to; GOPACKAGESDRIVER keeps go/packages
// from delegating to an external program. GO_TELEMETRY_CHILD=2 keeps the go
// tool from starting its telemetry sidecar, the child that posts counters to
// telemetry.go.dev when the user's telemetry mode is "on", and a caller's "1"
// from turning go list into that child. GOTELEMETRY cannot do this: cmd/go
// never reads it from the environment, and the mode is a file under the
// user's config directory (x/telemetry Start and parent, read in go1.25.6 and
// go1.27.3, where any value but "", "1" and "2" is fatal to the go tool). The
// go tool still writes its own counters there; that write is local.
func forced(c Config) []string {
	c = c.canon()
	return []string{
		"GOPROXY=off", "GOTOOLCHAIN=local", "GOSUMDB=off",
		"GOFLAGS=-mod=readonly", "GOWORK=off", "GOENV=off", "GO111MODULE=on",
		"GOPACKAGESDRIVER=off", "GO_TELEMETRY_CHILD=2",
		"CGO_ENABLED=0", "GOOS=" + c.GOOS, "GOARCH=" + c.GOARCH,
	}
}

// LoaderEnv returns base with the loader's pinned variables replacing any the
// caller had set: GOPROXY=off, GOTOOLCHAIN=local and GOSUMDB=off, so the go
// tool cannot reach the network to fetch a module, a toolchain or a checksum,
// and GO_TELEMETRY_CHILD=2, so it starts no telemetry child that could upload,
// whatever the user's telemetry mode. Everything else passes through in order.
func LoaderEnv(base []string, c Config) []string {
	pin := forced(c)
	drop := make(map[string]bool, len(pin))
	for _, kv := range pin {
		k, _, _ := strings.Cut(kv, "=")
		drop[k] = true
	}
	out := make([]string, 0, len(base)+len(pin))
	for _, kv := range base {
		if k, _, _ := strings.Cut(kv, "="); !drop[k] {
			out = append(out, kv)
		}
	}
	return append(out, pin...)
}

// File is one ingested input, keyed by its path relative to the scan root
// (slash-separated, cleaned) and the SHA-256 of its bytes. Modification time
// plays no part.
type File struct{ Path, SHA256 string }

// Program is a loaded scan root: the packages go list ./... resolves under one
// Config, and the files that went into them. Read-only after Load.
type Program struct {
	cfg     Config
	files   []File
	pkgs    []*packages.Package // sorted by PkgPath
	skipped []string            // sorted PkgPaths of broken packages skipped during load
	partial error               // non-nil *refusedLoad when any package was skipped
	modDirs []string            // symlink-resolved module directories covered by this load
	fset    *token.FileSet
	// deps says the dependencies of pkgs were type-checked from source and
	// carry syntax, so SSA can be built for their bodies (Dispatch needs it).
	deps bool
	// root is the scan root, absolute and symlink-resolved: what files'
	// paths are relative to, which EncodeDigests re-roots at a sync root.
	root string
}

func (p *Program) Config() Config { return p.cfg }
func (p *Program) Files() []File  { return append([]File(nil), p.files...) }
func (p *Program) PackagePaths() []string {
	out := make([]string, len(p.pkgs))
	for i, pk := range p.pkgs {
		out[i] = pk.PkgPath
	}
	return out
}

// SkippedPackages returns the sorted import paths of broken packages
// that were skipped while loading healthy packages.
func (p *Program) SkippedPackages() []string {
	return append([]string(nil), p.skipped...)
}

// Partial returns the load error (wrapping *LoadError and holding the full
// loaded package set for Tree.CoversRefusal) when any package was skipped, or
// nil when every package in the scan root loaded cleanly.
func (p *Program) Partial() error { return p.partial }

// ModuleDirs returns the symlink-resolved module directories loaded into p.
func (p *Program) ModuleDirs() []string {
	return append([]string(nil), p.modDirs...)
}

// Digest identifies the snapshot's inputs: the config and every file's path
// and hash. Equal digests mean equal inputs to the loader.
func (p *Program) Digest() string {
	h := sha256.New()
	io.WriteString(h, p.cfg.String()+"\n")
	for _, f := range p.files {
		io.WriteString(h, f.Path+"\x00"+f.SHA256+"\n")
	}
	return hex.EncodeToString(h.Sum(nil))
}

// LoadError reports every package the type checker or go list refused. The
// load fails closed: a partial program would read as a program with fewer
// edges. SyncIncremental returns one as well, for a package path that two
// modules under one sync root hold. Either way it is the tree that was
// refused, not the machine: the same tree fails the same way again.
type LoadError struct{ Messages []string }

func (e *LoadError) Error() string {
	m := e.Messages
	more := ""
	if len(m) > 5 {
		more = fmt.Sprintf(" (and %d more)", len(m)-5)
		m = m[:5]
	}
	return "pgraph: load failed: " + strings.Join(m, "; ") + more
}

// refusedLoad is a LoadError with the packages the load read before it was
// refused, for Tree.CoversRefusal: which files the refusal rests on.
type refusedLoad struct {
	*LoadError
	pkgs []*packages.Package
}

func (e *refusedLoad) Unwrap() error { return e.LoadError }

// ErrWorkspaceOutsideRoot marks a go.work whose use directive references a
// directory outside the scan root, so callers that manage per-module discovery
// can fall back to loading modules individually with GOWORK=off.
var ErrWorkspaceOutsideRoot = errors.New("pgraph: workspace use path is outside the scan root")

type workspaceOutsideError struct{ *LoadError }

func (e *workspaceOutsideError) Unwrap() error        { return e.LoadError }
func (e *workspaceOutsideError) Is(target error) bool { return target == ErrWorkspaceOutsideRoot }

// Load resolves ./... under root, a directory holding a go.mod (or go.work),
// with the build configuration cfg, type-checks every package from source and
// hashes the files. The go tool runs in LoaderEnv. Test files are not part of
// a Program. Time is dominated by go list and type checking.
//
// Dependencies are type-checked from source as well, not read from export
// data, so that Dispatch sees the interface calls their bodies make (PF-PL3).
// They are not scanned: Extract and Fingerprints read the scan root only,
// Files and Digest cover the scan root only (the dependencies' versions are
// pinned by go.sum and the toolchain, which the go tool resolves offline), and
// a load fails if any dependency has an error, since a dependency with a
// missing body would read as a dependency that calls nothing. LoadScanRoot is
// the cheaper load for callers that need only the scan root's own facts.
func Load(ctx context.Context, root string, cfg Config) (*Program, error) {
	return load(ctx, root, cfg, true, true)
}

// LoadScanRoot is Load without dependency bodies: dependencies are read from
// export data. The Program serves Extract, Fingerprints and Link, and Dispatch
// refuses it, because on it every call made inside a dependency would be
// silently absent.
func LoadScanRoot(ctx context.Context, root string, cfg Config) (*Program, error) {
	return load(ctx, root, cfg, false, true)
}

// LoadModule is Load for a single module directory with GOWORK=off, ignoring
// any go.work at root.
func LoadModule(ctx context.Context, root string, cfg Config) (*Program, error) {
	return load(ctx, root, cfg, true, false)
}

// LoadModuleScanRoot is LoadScanRoot for a single module directory with
// GOWORK=off, ignoring any go.work at root.
func LoadModuleScanRoot(ctx context.Context, root string, cfg Config) (*Program, error) {
	return load(ctx, root, cfg, false, false)
}

func load(ctx context.Context, root string, cfg Config, deps, useWork bool) (*Program, error) {
	cfg = cfg.canon()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(root)
	if err == nil {
		abs, err = filepath.EvalSymlinks(abs)
	}
	if err != nil {
		return nil, fmt.Errorf("pgraph: scan root: %w", err)
	}
	_, modErr := os.Stat(filepath.Join(abs, "go.mod"))
	hasMod := modErr == nil
	patterns, modDirs, goWorkPath, err := loadSpec(abs, hasMod, modErr, useWork)
	if err != nil {
		return nil, err
	}
	env := LoaderEnv(os.Environ(), cfg)
	if goWorkPath != "" {
		env = setEnvVar(env, "GOWORK", goWorkPath)
	}
	pc := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedImports |
			packages.NeedTypes | packages.NeedSyntax | packages.NeedTypesInfo | packages.NeedModule,
		Context: ctx,
		Dir:     abs,
		Env:     env,
	}
	if deps {
		pc.Mode |= packages.NeedDeps
	}
	if len(cfg.Tags) > 0 {
		pc.BuildFlags = []string{"-tags=" + strings.Join(cfg.Tags, ",")}
	}
	loaded, err := packages.Load(pc, patterns...)
	if err != nil {
		return nil, fmt.Errorf("pgraph: %w", err)
	}
	if len(loaded) > MaxPackages {
		return nil, fmt.Errorf("pgraph: %d packages, cap %d", len(loaded), MaxPackages)
	}
	pkgs, skipped, partial, refused := partitionLoaded(loaded, deps)
	if refused != nil {
		return nil, refused
	}
	sort.Slice(pkgs, func(i, j int) bool { return pkgs[i].PkgPath < pkgs[j].PkgPath })
	prog := &Program{cfg: cfg, pkgs: pkgs, skipped: skipped, partial: partial, modDirs: modDirs, fset: token.NewFileSet(), deps: deps, root: abs}
	if len(pkgs) > 0 {
		prog.fset = pkgs[0].Fset
	}
	if err := hashProgramFiles(ctx, prog, abs, goWorkPath != "", modDirs); err != nil {
		return nil, err
	}
	return prog, nil
}

func loadSpec(abs string, hasMod bool, modErr error, useWork bool) (patterns, modDirs []string, goWorkPath string, err error) {
	if !useWork {
		if !hasMod {
			return nil, nil, "", fmt.Errorf("pgraph: scan root is not a Go module: %w", modErr)
		}
		return []string{"./..."}, []string{abs}, "", nil
	}
	return workspaceSpec(abs, hasMod, modErr)
}

func workspaceSpec(abs string, hasMod bool, modErr error) (patterns, modDirs []string, goWorkPath string, err error) {
	gw := filepath.Join(abs, "go.work")
	fi, werr := os.Lstat(gw)
	if werr != nil {
		if !hasMod {
			return nil, nil, "", fmt.Errorf("pgraph: scan root is not a Go module: %w", modErr)
		}
		return []string{"./..."}, []string{abs}, "", nil
	}
	if !fi.Mode().IsRegular() {
		return nil, nil, "", &LoadError{[]string{gw + " is not a regular file, so its workspace cannot be synced"}}
	}
	b, err := readCappedStream(gw)
	if err != nil {
		return nil, nil, "", err
	}
	uses := parseGoWorkUse(b)
	seen := map[string]bool{}
	for _, u := range uses {
		rel, realDir, err := resolveWorkUse(abs, u)
		if err != nil {
			return nil, nil, "", err
		}
		if seen[rel] {
			continue
		}
		seen[rel] = true
		modDirs = append(modDirs, realDir)
		if rel == "." {
			patterns = append(patterns, "./...")
		} else {
			patterns = append(patterns, "./"+rel+"/...")
		}
	}
	if len(patterns) == 0 {
		return nil, nil, "", fmt.Errorf("pgraph: go.work at %s uses no modules", abs)
	}
	return patterns, modDirs, gw, nil
}

func resolveWorkUse(abs, u string) (string, string, error) {
	cand := filepath.FromSlash(u)
	if !filepath.IsAbs(cand) {
		cand = filepath.Join(abs, cand)
	}
	cand = filepath.Clean(cand)
	if lexRel, rerr := filepath.Rel(abs, cand); rerr != nil || lexRel == ".." || strings.HasPrefix(lexRel, ".."+string(filepath.Separator)) {
		return "", "", &workspaceOutsideError{&LoadError{[]string{cand + " is outside the scan root"}}}
	}
	realDir, err := filepath.EvalSymlinks(cand)
	if err != nil {
		return "", "", &LoadError{[]string{fmt.Sprintf("go.work use %q: %v", u, err)}}
	}
	fi, err := os.Stat(realDir)
	if err != nil || !fi.IsDir() {
		return "", "", &LoadError{[]string{fmt.Sprintf("go.work use %q is not a directory", u)}}
	}
	rel, err := filepath.Rel(abs, realDir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", &workspaceOutsideError{&LoadError{[]string{cand + " is outside the scan root"}}}
	}
	return filepath.ToSlash(rel), realDir, nil
}

func readCappedStream(path string) ([]byte, error) {
	f, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxSourceFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxSourceFileBytes {
		return nil, fmt.Errorf("pgraph: %s is over the %d byte source cap", path, MaxSourceFileBytes)
	}
	return b, nil
}

func parseGoWorkUse(b []byte) []string {
	var uses []string
	inBlock := false
	for _, line := range strings.Split(string(b), "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if inBlock {
			if line == ")" {
				inBlock = false
				continue
			}
			uses = append(uses, unquoteWorkPath(line))
			continue
		}
		rest, ok := strings.CutPrefix(line, "use")
		if !ok || (rest != "" && rest[0] != ' ' && rest[0] != '\t' && rest[0] != '(') {
			continue
		}
		rest = strings.TrimSpace(rest)
		if rest == "(" {
			inBlock = true
			continue
		}
		if strings.HasPrefix(rest, "(") && strings.HasSuffix(rest, ")") {
			inner := strings.TrimSpace(rest[1 : len(rest)-1])
			if inner != "" {
				uses = append(uses, unquoteWorkPath(inner))
			}
			continue
		}
		if rest != "" {
			uses = append(uses, unquoteWorkPath(rest))
		}
	}
	return uses
}

func unquoteWorkPath(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '`' && s[len(s)-1] == '`') {
		return s[1 : len(s)-1]
	}
	return s
}

func setEnvVar(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return append(out, prefix+val)
}

func partitionLoaded(loaded []*packages.Package, deps bool) (healthy []*packages.Package, skipped []string, partial, refused error) {
	isRoot := make(map[*packages.Package]bool, len(loaded))
	for _, pk := range loaded {
		isRoot[pk] = true
	}
	memo := make(map[*packages.Package]bool, len(loaded))
	visiting := map[*packages.Package]bool{}
	var broken func(pk *packages.Package) bool
	broken = func(pk *packages.Package) bool {
		if b, ok := memo[pk]; ok {
			return b
		}
		if visiting[pk] {
			return false
		}
		visiting[pk] = true
		bad := len(pk.Errors) > 0
		for _, imp := range pk.Imports {
			if (deps || isRoot[imp]) && broken(imp) {
				bad = true
			}
		}
		visiting[pk] = false
		memo[pk] = bad
		return bad
	}
	var msgs []string
	for _, pk := range loaded {
		if !broken(pk) {
			healthy = append(healthy, pk)
			continue
		}
		if pk.PkgPath != "" {
			skipped = append(skipped, pk.PkgPath)
		}
		for _, e := range pk.Errors {
			msgs = append(msgs, pk.PkgPath+": "+e.Error())
		}
	}
	if len(skipped) == 0 && len(msgs) == 0 && len(healthy) == len(loaded) {
		return healthy, nil, nil, nil
	}
	if deps {
		msgs = appendDepErrors(loaded, isRoot, msgs)
	}
	sort.Strings(skipped)
	if len(msgs) == 0 {
		for _, sk := range skipped {
			msgs = append(msgs, sk+": skipped due to load error")
		}
	}
	if len(msgs) > 0 {
		sort.Strings(msgs)
		ref := &refusedLoad{&LoadError{msgs}, loaded}
		if len(healthy) > 0 {
			return healthy, skipped, ref, nil
		}
		return nil, nil, nil, ref
	}
	return healthy, nil, nil, nil
}

func appendDepErrors(loaded []*packages.Package, isRoot map[*packages.Package]bool, msgs []string) []string {
	packages.Visit(loaded, nil, func(pk *packages.Package) {
		if isRoot[pk] {
			return
		}
		for _, e := range pk.Errors {
			msgs = append(msgs, "dependency "+pk.PkgPath+": "+e.Error())
		}
	})
	return msgs
}

func hashProgramFiles(ctx context.Context, prog *Program, abs string, hasWork bool, modDirs []string) error {
	seen := map[string]bool{}
	// compiled is a Go file the load above read whole, hashed whole; go.mod,
	// go.sum, go.work, and go.work.sum keep the source cap (hashFile).
	add := func(abspath string, optional, compiled bool) error {
		rel, err := normaliseUnderOrDot(abs, abspath)
		if err != nil {
			if optional && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if seen[rel] {
			return nil
		}
		seen[rel] = true
		var sum string
		if compiled {
			sum, err = hashStream(ctx, abspath)
		} else {
			sum, err = hashFile(abspath)
		}
		if err != nil {
			return err
		}
		prog.files = append(prog.files, File{rel, sum})
		return nil
	}
	if hasWork {
		for _, name := range []string{"go.work", "go.work.sum"} {
			if err := add(filepath.Join(abs, name), name == "go.work.sum", false); err != nil {
				return err
			}
		}
	}
	for _, dir := range modDirs {
		for _, name := range []string{"go.mod", "go.sum"} {
			if err := add(filepath.Join(dir, name), name == "go.sum", false); err != nil {
				return err
			}
		}
	}
	for _, pk := range prog.pkgs {
		for _, f := range pk.CompiledGoFiles {
			if err := add(f, false, true); err != nil {
				return err
			}
		}
	}
	sort.Slice(prog.files, func(i, j int) bool { return prog.files[i].Path < prog.files[j].Path })
	return nil
}

func normaliseUnderOrDot(realRoot, abs string) (string, error) {
	a, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(realRoot, a)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", &LoadError{[]string{abs + " is outside the scan root"}}
	}
	return filepath.ToSlash(rel), nil
}

// normalisePath returns abs as a clean slash path relative to root, refusing
// anything that resolves (through symlinks) outside it.
func normalisePath(root, abs string) (string, error) {
	r, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	return normaliseUnder(r, abs)
}

// normaliseUnder is normalisePath for a root already symlink-resolved. What
// it refuses is a *LoadError, since it is the tree that holds the link leading
// out: a hook that took it for a failure of the machine would load the whole
// tree on every call, to refuse it again.
func normaliseUnder(realRoot, abs string) (string, error) {
	a, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(realRoot, a)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", &LoadError{[]string{abs + " is outside the scan root"}}
	}
	return filepath.ToSlash(rel), nil
}

// openRegular opens path to read and refuses anything but a regular file.
// The open does not wait (O_NONBLOCK: a named pipe with no writer opens at
// once, and a regular file reads as it would without the flag; Windows
// ignores the bit), and the descriptor's own fstat decides, so a pipe that
// takes the name after a caller's check (walk's d.Type, say) is refused,
// never read. A link is followed, as os.Open follows it: Load has resolved
// every path inside the scan root. It is the one open of a file in package
// pgraph; its twin in cmd/pgraph is readCappedAt, which also refuses links.
func openRegular(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err == nil && !fi.Mode().IsRegular() {
		err = fmt.Errorf("pgraph: %s is not a regular file", path)
	}
	if err != nil {
		f.Close() //nolint:errcheck // read-only; the error above is the one to report
		return nil, err
	}
	return f, nil
}

// hashFile is the hex SHA-256 of the regular file at path, refused over
// MaxSourceFileBytes. Its open is openRegular's, so a named pipe at a
// source name (go.sum, say) is refused at once and never holds a sync.
func hashFile(path string) (string, error) {
	f, err := openRegular(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, MaxSourceFileBytes+1))
	if err != nil {
		return "", err
	}
	if n > MaxSourceFileBytes {
		return "", fmt.Errorf("pgraph: %s is over the %d byte source cap", path, MaxSourceFileBytes)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// hashStream is hashFile with no cap, for a Go file: the hex SHA-256 of the
// regular file at path, read through a fixed buffer, so its size costs time
// and no memory. ctx ends it between two reads. The open is openRegular's, as
// hashFile's is.
func hashStream(ctx context.Context, path string) (string, error) {
	f, err := openRegular(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, untilDone{ctx, f}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// untilDone reads r until ctx is done.
type untilDone struct {
	ctx context.Context
	r   io.Reader
}

func (u untilDone) Read(p []byte) (int, error) {
	if err := u.ctx.Err(); err != nil {
		return 0, err
	}
	return u.r.Read(p)
}
