package platform

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

// MaxFamilies caps the packages one Read gives a family. The rest are
// counted in ReadResult.More, and the ledger owes one unknown row for
// them, so a session that wrote a thousand packages costs the same as one
// that wrote sixty-four.
const MaxFamilies = 64

// maxDirEntries bounds the entries Read lists of a package's directory to
// find a test file: past it, a directory with none among them reads as
// having none, so its package is never met.
const maxDirEntries = 4096

// LogState is what Read found of the pgraph log. The words are the ledger's
// own (verify.LogState), which this package does not import: cmd's
// platformReadWithin hands a ReadResult to verify by converting each.
type LogState string

const (
	// LogNone: no log at the project root, so no package is judged.
	LogNone LogState = "none"
	// LogRead: the log was read whole.
	LogRead LogState = "read"
	// LogUnreadable: a log is there and could not be read whole (an unknown
	// header, over its byte cap, a malformed record, not a regular file).
	LogUnreadable LogState = "unreadable"
	// LogTimedOut: the read passed the crash guard, or RunView.Deadline.
	LogTimedOut LogState = "timed_out"
)

// FactsState is what the pgraph log says of one package's facts, in the
// ledger's words (verify.FactsState).
type FactsState string

const (
	// FactsKnown: the log holds the package and every file of it the sync's
	// digests list, and every .go file of it the run wrote, reads as the sync
	// read it; Hash is its family hash.
	FactsKnown FactsState = "known"
	// FactsStale: the log holds the package and a file of it reads otherwise,
	// is not listed, cannot be read, or lies past the hash cap; no Hash.
	FactsStale FactsState = "stale"
	// FactsNew: the log was read and holds no such package.
	FactsNew FactsState = "new"
	// FactsUntracked: the run wrote a file of the package that no build
	// configuration the log tracks compiles (PF-PL12); no Hash.
	FactsUntracked FactsState = "untracked_config"
	// FactsBoundary: the package calls through package reflect, or holds a
	// file that imports "C" (PF-PL11); no Hash.
	FactsBoundary FactsState = "call_boundary"
	// FactsUnknown: there is no log.
	FactsUnknown FactsState = "unknown"
)

// PackageFamily is one Go package the run's writes touched, as Read read it.
// Package is its import path (Go's rule, D132); Dir and ModuleDir are the
// package's directory and its go.mod's, project-relative and slash-separated,
// "." for the project root; Hash is the hex SHA-256 of its live facts, set
// only where Facts is FactsKnown. Tests says a _test.go file is in Dir now.
// UntrackedFiles is the written files no tracked build configuration
// compiles, project-relative and sorted, set only where Facts is
// FactsUntracked. Boundary is the kinds of call boundary in the package,
// "reflect", "cgo" or both joined by a comma, and BoundaryFiles the files
// that make the cgo one, project-relative and sorted.
type PackageFamily struct {
	Package, Dir, ModuleDir string
	Facts                   FactsState
	Hash                    string
	Tests                   bool
	UntrackedFiles          []string
	Boundary                string
	BoundaryFiles           []string
}

// Family is the string a ledger row's id digests, as verify.PlatformFamily's
// Family spells it: the package and its hash, or the package and the word for
// why there is none.
func (f PackageFamily) Family() string {
	if f.Facts == FactsKnown {
		return f.Package + "@" + f.Hash
	}
	return f.Package + "@" + string(f.Facts)
}

// ReadResult is what Read read: the log's state, one family per package up
// to MaxFamilies, sorted by Package, never nil (none where the log was
// unreadable or timed out), and how many packages the cap left out.
// TrackedConfigs is the build configurations the log holds facts under, in
// pgraph's spelling (goos/goarch/cgo=0/tags=a,b), sorted; none where the log
// was not read.
type ReadResult struct {
	Log            LogState
	Families       []PackageFamily
	More           int
	TrackedConfigs []string
}

// Read is the ledger verb's and the Stop's view of the platform graph for
// the run's writes: one family per Go package a written .go file belongs
// to (Go's rule, D132), sorted by Package, at most MaxFamilies. The log and
// digests are read only as the pair pgraph's walk file names by sha256
// (walk.go); any other pair, and a log with no walk file beside it, reads
// LogUnreadable.
// With no log (LogPath "", or gone by the time it is opened) every family
// is FactsUnknown and none is judged. A log read whole gives each package
// FactsKnown and its Hash where the sync's digests vouch for its files
// (fresh), FactsStale where they do not, and FactsNew where the log holds
// no such package; each such family also says whether its directory holds
// a test file. Ahead of those three, a package with a written file that no
// build configuration of the log compiles is FactsUntracked, held by the log
// or not, and names those files (buildcfg.go, PF-PL12); after it, one whose
// own code calls through package reflect, or that holds a file importing "C",
// is FactsBoundary, held or not (boundary.go, PF-PL11). A log that cannot be
// read whole, or is no regular file, is LogUnreadable, and one held past the crash guard (or RunView.Deadline)
// LogTimedOut, as is one whose packages' files are not hashed, or not looked at
// for an import of "C", by then, each with no family: never a partial answer. A path that is
// no .go file, or in no package, names none, and so does every path when
// Root is "": a relative path would be read against the process's
// directory.
func Read(run RunView) ReadResult {
	out := ReadResult{Log: LogNone, Families: []PackageFamily{}}
	if run.Root == "" {
		return out
	}
	locs, written := writtenPackages(run)
	pkgs := make([]string, 0, len(locs))
	for pkg := range locs {
		pkgs = append(pkgs, pkg)
	}
	slices.Sort(pkgs)
	if len(pkgs) > MaxFamilies {
		out.More, pkgs = len(pkgs)-MaxFamilies, pkgs[:MaxFamilies]
	}
	if len(pkgs) == 0 {
		return out
	}
	hashes := map[string]string{}
	var dg *digests
	var cfgs []buildConfig
	seen := &configCounts{}
	var until context.Context // the deadline of a read with a log, which alone looks at the packages
	if run.LogPath != "" {
		var paths []string
		for _, pkg := range pkgs {
			paths = append(paths, written[pkg]...)
		}
		guard := deadline
		if run.Deadline > 0 {
			guard = run.Deadline
		}
		ctx, cancel := context.WithTimeout(context.Background(), guard)
		defer cancel()
		until = ctx
		// The walk file first, then the log, then the digests: each is
		// checked against the one walk file read, so a sync that renames
		// either between the reads makes the pair read unknown. A walk file
		// that vouches for no pair ends the read before the log is opened, and
		// with no walk file a log is looked for and never read (vouchedImpact).
		vouched, verr := readVouch(run.Root)
		if verr != nil {
			return ReadResult{Log: LogUnreadable, Families: []PackageFamily{}}
		}
		fams, err := vouchedImpact(ctx, run, paths, vouched, seen)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case errors.Is(err, context.DeadlineExceeded):
			return ReadResult{Log: LogTimedOut, Families: []PackageFamily{}}
		case err != nil:
			return ReadResult{Log: LogUnreadable, Families: []PackageFamily{}}
		default:
			out.Log = LogRead
		}
		for _, f := range fams {
			hashes[f.Package] = f.Hash
		}
		if out.Log == LogRead {
			var err error
			dg, err = readDigests(run.Root)
			dg.within(ctx)
			if err != nil || dg.sum != vouched.digests {
				return ReadResult{Log: LogUnreadable, Families: []PackageFamily{}}
			}
			cfgs = seen.tracked()
			for _, c := range cfgs {
				out.TrackedConfigs = append(out.TrackedConfigs, c.name)
			}
		}
	}
	hashed := 0
	for _, pkg := range pkgs {
		l := locs[pkg]
		f := PackageFamily{Package: pkg, Dir: l.dir, ModuleDir: l.modDir, Facts: FactsUnknown}
		if out.Log == LogRead {
			f.Tests = hasTests(run.Root, l.dir)
			f.UntrackedFiles = untracked(run.Root, written[pkg], cfgs)
			var err error
			if f.Boundary, f.BoundaryFiles, err = packageBoundary(until, run.Root, l.dir, seen.within(pkg)); err != nil {
				return ReadResult{Log: LogTimedOut, Families: []PackageFamily{}}
			}
			h, held := hashes[pkg]
			switch {
			case len(f.UntrackedFiles) > 0:
				f.Facts = FactsUntracked
			case f.Boundary != "":
				f.Facts = FactsBoundary
			case !held:
				f.Facts = FactsNew
			case fresh(run.Root, dg, pkg, written[pkg], &hashed):
				f.Facts, f.Hash = FactsKnown, h
			default:
				f.Facts = FactsStale
			}
		}
		out.Families = append(out.Families, f)
	}
	if dg.timedOut() {
		return ReadResult{Log: LogTimedOut, Families: []PackageFamily{}}
	}
	return out
}

// vouchedImpact is the families of paths from the log of run that v vouches
// for. With no walk file nothing vouches for a log: one that is there is
// errNotVouched and none of it is read, and none there is fs.ErrNotExist.
func vouchedImpact(ctx context.Context, run RunView, paths []string, v vouch, seen *configCounts) ([]Family, error) {
	if !v.on {
		f, err := openUnder(run.Root, run.LogPath)
		if err != nil {
			return nil, err
		}
		f.Close() //nolint:errcheck // read-only
		return nil, errNotVouched
	}
	return impactVouched(ctx, run.Root, run.LogPath, paths, MaxLogBytes, v.log, seen)
}

// writtenPackages is where each package that a .go file run wrote belongs to is
// (Go's rule, D132), and the files written of each, by its import path.
func writtenPackages(run RunView) (locs map[string]pkgLoc, written map[string][]string) {
	mods := map[string]goMod{}
	locs, written = map[string]pkgLoc{}, map[string][]string{}
	for _, p := range run.WrittenPaths {
		if !strings.HasSuffix(p, ".go") {
			continue
		}
		if l := locate(run.Root, p, mods); l.pkg != "" {
			locs[l.pkg] = l
			written[l.pkg] = append(written[l.pkg], p)
		}
	}
	return locs, written
}

// hasTests reports a regular file named *_test.go among the first
// maxDirEntries entries of the directory dir names under root. A path that
// is not a directory has none: regfile.OpenDir opens without blocking and
// refuses it, so a named pipe at the path cannot hold the read (M5).
func hasTests(root, dir string) bool {
	d, err := regfile.OpenDir(filepath.Join(root, filepath.FromSlash(dir)))
	if err != nil {
		return false
	}
	defer d.Close()
	es, _ := d.ReadDir(maxDirEntries)
	return slices.ContainsFunc(es, func(e fs.DirEntry) bool {
		return e.Type().IsRegular() && strings.HasSuffix(e.Name(), "_test.go")
	})
}
