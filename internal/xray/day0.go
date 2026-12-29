package xray

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/gad"
	"github.com/altrace-ai/rashomon/v2/internal/gateinfer"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/harnessaudit"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/ui/graphview"
	"github.com/altrace-ai/rashomon/v2/internal/ui/pagetext"
)

// day0Setup is what the page of a project with no session offers to copy: the
// hooks of every agent on this machine, and the index they steer by.
const day0Setup = "rashomon watch --agent all --index"

// The most the page of no session lists of each kind.
const (
	day0Symbols   = 6
	day0Contracts = 8
	day0Folders   = 6
	// day0Walk bounds the entries scan reads in a project with no index.
	day0Walk = 4096
)

// Day0 is what a project's code says before any agent has worked in it.
type Day0 struct {
	GAD gad.Kind `json:"gad"`
	// Skipped is set in --sample mode when the directory walk was skipped so
	// the page never prints false "nothing found" claims about the repository.
	Skipped bool `json:"skipped,omitempty"`
	// Summary is what the index holds, nil with no index, where Folders are
	// what a look at the file names gives in its place.
	Summary *graphview.Summary `json:"summary,omitempty"`
	Folders []Folder           `json:"folders,omitempty"`
	Symbols []graphview.Symbol `json:"symbols,omitempty"`
	Routes  []string           `json:"routes,omitempty"`
	Tables  []string           `json:"tables,omitempty"`
	Gates   []graphview.Gate   `json:"gates,omitempty"`
	Setup   string             `json:"setup"`
	// Completeness is what the index covers and what it does not, there with
	// no index too. It is here alone and not in Summary as well, so that the
	// page holds it once.
	Completeness *graphview.Completeness `json:"completeness,omitempty"`
	// Security summarizes bounded, projectRoot-confined execution-boundary findings.
	Security *SecurityPosture `json:"security,omitempty"`
	// seen is what the look at the disk found, kept for the graph page.
	seen *graphview.Completeness
}

// SecurityPosture summarizes bounded, projectRoot-confined static
// execution-boundary findings from internal/harnessaudit.
type SecurityPosture struct {
	Failed             bool                   `json:"failed,omitempty"`
	MCPBaselineChecked bool                   `json:"mcpBaselineChecked"`
	FilesScanned       int                    `json:"filesScanned"`
	DirsScanned        int                    `json:"dirsScanned"`
	UnreadCount        int                    `json:"unreadCount"`
	Truncated          bool                   `json:"truncated,omitempty"`
	TotalFindings      int                    `json:"totalFindings"`
	Critical           int                    `json:"critical"`
	High               int                    `json:"high"`
	Medium             int                    `json:"medium"`
	Info               int                    `json:"info"`
	Sample             []harnessaudit.Finding `json:"sample,omitempty"`
}

// Folder is a directory and how many files of source it holds.
type Folder struct {
	Path  string `json:"path"`
	Files int    `json:"files"`
}

// BuildDay0 reads what the code at root says by itself: from g where there is
// an index, else from the names of its files. It is nil where root is no
// directory on this machine, as the root of made-up sessions is not.
func BuildDay0(root string, g Graph) *Day0 {
	return BuildDay0WithStore(root, g, "")
}

// BuildDay0WithStore builds Day0 and forwards storeRoot (and its read-only
// install key when present) into bounded harness auditing so MCP baseline
// drift checks stay active when a local Rashomon store exists.
func BuildDay0WithStore(root string, g Graph, storeRoot string) *Day0 {
	if g.sampleSkipWalk {
		d := &Day0{GAD: gad.KindG, Setup: day0Setup, Skipped: true}
		if g.Store != nil {
			f := graphview.FactsOf(g.Store, g.Rev, graphview.DepsOf(g.Store, g.Rev))
			d.Summary, d.Symbols = f.Summary(), f.TopSymbols(day0Symbols)
			routes, tables := f.Contracts("route"), f.Contracts("table")
			d.Routes, d.Tables = routes[:min(len(routes), day0Contracts)], tables[:min(len(tables), day0Contracts)]
		}
		return d
	}
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return nil
	}
	d := &Day0{GAD: gad.KindG, Setup: day0Setup, Gates: gatesOf(root), seen: scanCompleteness(root), Security: securityPostureOf(root, storeRoot)}
	f := graphview.FactsOf(g.Store, g.Rev, graphview.DepsOf(g.Store, g.Rev))
	d.Completeness = graphview.Complete(f, g.Header, d.seen)
	if g.Store == nil {
		d.Folders = scan(root)
		return d
	}
	d.Summary, d.Symbols = f.Summary(), f.TopSymbols(day0Symbols)
	routes, tables := f.Contracts("route"), f.Contracts("table")
	d.Routes, d.Tables = routes[:min(len(routes), day0Contracts)], tables[:min(len(tables), day0Contracts)]
	return d
}

const maxSecuritySample = 8

func severityRank(s harnessaudit.Severity) int {
	switch s {
	case harnessaudit.SeverityCritical:
		return 0
	case harnessaudit.SeverityHigh:
		return 1
	case harnessaudit.SeverityMedium:
		return 2
	default:
		return 3
	}
}

// securityPostureOf runs bounded, projectRoot-confined static auditing
// (TestCRIT4) without blocking on non-regular files (NeverHolds). Symlinked
// roots are resolved before auditing; scan failures return Failed: true rather
// than silently dropping the security panel.
func securityPostureOf(root, storeRoot string) *SecurityPosture {
	if root == "" {
		return nil
	}
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return &SecurityPosture{Failed: true}
	}
	hOpts := harnessaudit.Options{}
	if storeRoot != "" {
		hOpts.StoreRoot = storeRoot
		if key, kerr := store.ReadKey(storeRoot); kerr == nil {
			hOpts.StoreKey = key
		}
	} else if stRoot, serr := store.DefaultRoot(); serr == nil {
		if st, oerr := store.OpenExisting(stRoot); oerr == nil {
			hOpts.StoreRoot, hOpts.StoreKey = st.Root(), st.Key()
		}
	}
	rep, err := harnessaudit.Run(real, hOpts)
	if err != nil {
		return &SecurityPosture{Failed: true}
	}
	sp := &SecurityPosture{
		MCPBaselineChecked: rep.MCPBaselineChecked,
		FilesScanned:       rep.FilesScanned,
		DirsScanned:        rep.DirsScanned,
		UnreadCount:        rep.UnreadCount,
		Truncated:          rep.Truncated,
		TotalFindings:      len(rep.Findings),
	}
	ranked := slices.Clone(rep.Findings)
	for _, f := range ranked {
		switch f.Severity {
		case harnessaudit.SeverityCritical:
			sp.Critical++
		case harnessaudit.SeverityHigh:
			sp.High++
		case harnessaudit.SeverityMedium:
			sp.Medium++
		default:
			sp.Info++
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		return severityRank(ranked[i].Severity) < severityRank(ranked[j].Severity)
	})
	for _, f := range ranked[:min(len(ranked), maxSecuritySample)] {
		sp.Sample = append(sp.Sample, harnessaudit.Finding{
			Kind:     pagetext.Clean(f.Kind, 48),
			Severity: f.Severity,
			Path:     pagetext.Clean(f.Path, 120),
			Line:     f.Line,
			Detail:   pagetext.Clean(f.Detail, 160),
		})
	}
	return sp
}

// gatesOf is the command that tests the project at root, read from its own
// files (gateinfer.Infer), none where they name none. Nothing is run.
func gatesOf(root string) []graphview.Gate {
	in, ok := gateinfer.Infer(root, index.Wire().TestNames()...)
	if !ok {
		return nil
	}
	command := strings.Join(in.Argv, " ")
	if in.Dir != "" {
		command = "cd " + in.Dir + " && " + command
	}
	return []graphview.Gate{{Command: pagetext.Clean(command, 120), From: pagetext.Clean(in.From, 80), Declared: in.Declared, Dir: in.Dir}}
}

// scan is the folders under root, two levels deep, that hold the most source,
// by the names of the files alone. It reads day0Walk entries at most, so of a
// large tree it is a part, and it goes through no link and into no folder of
// what the project did not write.
func scan(root string) []Folder {
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	count, left := map[string]int{}, day0Walk
	_ = filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error { // what cannot be read is not counted
		if left--; left < 0 {
			return fs.SkipAll
		}
		if err != nil {
			return nil
		}
		if e.IsDir() {
			if n := e.Name(); p != root && (strings.HasPrefix(n, ".") || n == "node_modules" || n == "vendor" || n == "dist" || n == "build") {
				return fs.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil || !e.Type().IsRegular() || !lang.IsSourceExt(strings.ToLower(filepath.Ext(p))) {
			return nil
		}
		parts := strings.Split(filepath.ToSlash(path.Dir(filepath.ToSlash(rel))), "/")
		count[strings.Join(parts[:min(len(parts), 2)], "/")]++
		return nil
	})
	var out []Folder
	for p, n := range count {
		out = append(out, Folder{Path: pagetext.Clean(p, 80), Files: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Files != out[j].Files {
			return out[i].Files > out[j].Files
		}
		return out[i].Path < out[j].Path
	})
	return out[:min(len(out), day0Folders)]
}
