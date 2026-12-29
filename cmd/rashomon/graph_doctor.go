package main

import (
	"bytes"
	"cmp"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/harnessaudit"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
	"github.com/altrace-ai/rashomon/v2/internal/vulnreach"
)

// doctorWalkCap is the most directory entries graph doctor's walk looks at;
// past it the counts of source files are of a part, and it says so.
const doctorWalkCap = 50000

// The states of an index, as index_status names them. One is unknown where
// it loaded and the repository's HEAD could not be read to compare.
const (
	indexFresh      = "fresh"
	indexStale      = "stale"
	indexUnknown    = "unknown"
	indexMissing    = "missing"
	indexUnreadable = "unreadable"
)

// doctorReport is what graph doctor found, as --json prints it.
type doctorReport struct {
	Root string `json:"root"`

	IndexPath     string            `json:"index_path,omitempty"`
	IndexStatus   string            `json:"index_status"`
	IndexError    string            `json:"index_error,omitempty"` // why it is unreadable or unknown
	IndexCommit   string            `json:"index_commit,omitempty"`
	HeadCommit    string            `json:"head_commit"`
	CommitMatch   bool              `json:"commit_match"`
	AgeSeconds    int64             `json:"index_age_seconds"`
	Age           string            `json:"index_age,omitempty"`
	GraphBytes    int64             `json:"graph_file_bytes"`
	MaxGraphBytes int64             `json:"max_graph_file_bytes"`
	GraphPct      float64           `json:"graph_file_pct"`
	Producers     map[string]string `json:"producers,omitempty"`

	TotalUnits  int           `json:"total_units"`
	TotalNodes  int           `json:"total_nodes"`
	TotalEdges  int           `json:"total_edges"`
	UnitsByLang []doctorUnits `json:"units_by_lang"`

	IndexedFiles  int             `json:"indexed_files"`
	RefusedFiles  int             `json:"refused_files"`
	RefusedSample []graph.Refusal `json:"refused_sample"`
	LeftOutDirs   int             `json:"left_out_dirs"`
	LeftOutSample []graph.LeftDir `json:"left_out_sample"`

	SourceFiles    int         `json:"total_source_files"`
	UnclaimedFiles int         `json:"unclaimed_source_files"`
	UnclaimedExts  []doctorExt `json:"unclaimed_exts"`
	ScanTruncated  bool        `json:"scan_truncated"`
	ScanUnread     int         `json:"scan_unread"`

	ImportEdges      int     `json:"import_edges"`
	FilesWithImports int     `json:"files_with_imports"`
	TotalFiles       int     `json:"total_files"`
	ImportPct        float64 `json:"import_connectivity_pct"`

	Runtimes      []doctorRuntime       `json:"runtimes"`
	Manifests     []string              `json:"manifests"`
	Lockfiles     []string              `json:"lockfiles"`
	EnvDirs       []string              `json:"env_dirs"`
	PreflightNote string                `json:"preflight_note,omitempty"`
	Security      *doctorSecurityReport `json:"security,omitempty"`
}

type doctorSecurityReport struct {
	HarnessFindings      []harnessaudit.Finding     `json:"harness_findings,omitempty"`
	HarnessTruncated     bool                       `json:"harness_truncated,omitempty"`
	HarnessUnread        int                        `json:"harness_unread,omitempty"`
	HarnessUnreadReasons []string                   `json:"harness_unread_reasons,omitempty"`
	Stage0Hits           []vulnreach.Stage0Hit      `json:"stage0_hits,omitempty"`
	IndexComplete        bool                       `json:"index_complete"`
	IndexReason          string                     `json:"index_reason,omitempty"`
	Advisories           []vulnreach.AdvisoryResult `json:"advisories,omitempty"`
	OpenVEX              *vulnreach.Document        `json:"openvex,omitempty"`
}

type doctorSecurityOpts struct {
	enabled    bool
	approveMCP bool
	advisories []string
	openvex    bool
	openvexOut string
}

func parseDoctorFlags(args []string) (rest []string, asJSON bool, sec doctorSecurityOpts, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json":
			asJSON = true
		case a == "--security":
			sec.enabled = true
		case a == "--approve-mcp":
			sec.enabled, sec.approveMCP = true, true
		case a == "--advisories", strings.HasPrefix(a, "--advisories="):
			val, hasEq := strings.CutPrefix(a, "--advisories=")
			if !hasEq {
				if i+1 >= len(args) {
					return nil, false, sec, fmt.Errorf("--advisories needs a value")
				}
				i++
				val = args[i]
			}
			if val == "" {
				return nil, false, sec, fmt.Errorf("--advisories needs a value")
			}
			sec.enabled = true
			sec.advisories = append(sec.advisories, val)
		case a == "--openvex-out":
			sec.enabled, sec.openvex = true, true
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				if fi, serr := os.Stat(args[i+1]); args[i+1] == "-" || serr != nil || !fi.IsDir() {
					sec.openvexOut = args[i+1]
					i++
				}
			}
		case strings.HasPrefix(a, "--openvex-out="):
			sec.enabled, sec.openvex = true, true
			if val := strings.TrimPrefix(a, "--openvex-out="); val != "-" {
				sec.openvexOut = val
			}
		case strings.HasPrefix(a, "-"):
			return nil, false, sec, fmt.Errorf("unknown argument %q", a)
		default:
			rest = append(rest, a)
		}
	}
	return rest, asJSON, sec, nil
}

// doctorEco is one runtime the project has a sign of, and a source file of it
// ("" where the sign is a manifest alone).
type doctorEco struct {
	eco    lang.Ecosystem
	sample string
}

// doctorEcos is the runtimes found, by printed name: two languages on one
// runtime state one version between them.
type doctorEcos map[string]doctorEco

// see adds eco with sample, a source file's slash path. The first file below
// the root is the one kept: the root's own pins are read without one.
func (d doctorEcos) see(eco lang.Ecosystem, sample string) {
	name := eco.Name()
	if name == "" {
		return
	}
	had, ok := d[name]
	if !ok || had.sample == "" || !strings.Contains(had.sample, "/") && strings.Contains(sample, "/") {
		d[name] = doctorEco{eco: eco, sample: sample}
	}
}

// graphDoctor is `rashomon graph doctor`: what the index at or above DIR holds
// and lacks, read from the index, the tree beside it and the project's own
// version files. It is a report, so an index that is missing, stale or does
// not load is a line of it and not an error; only arguments it does not take
// and a DIR it cannot read are. It writes nothing.
func graphDoctor(args []string, stdout io.Writer) error {
	args, asJSON, secOpts, err := parseDoctorFlags(args)
	if err != nil {
		return err
	}
	dir, err := oneDir("graph doctor", args)
	if err != nil {
		return err
	}
	f, err := regfile.OpenDir(dir)
	if err != nil {
		return fmt.Errorf("graph doctor: %q is not a directory this process can read", dir)
	}
	_ = f.Close()

	at := graph.FindIndex(dir)
	r := doctorReport{Root: cmp.Or(at, dir), IndexStatus: indexMissing, MaxGraphBytes: graph.MaxGraphFileBytes,
		UnitsByLang: []doctorUnits{}, RefusedSample: []graph.Refusal{}, LeftOutSample: []graph.LeftDir{},
		UnclaimedExts: []doctorExt{}, Runtimes: []doctorRuntime{}, Manifests: []string{}, Lockfiles: []string{}, EnvDirs: []string{}}
	head, headErr := headCommit(r.Root)
	if headErr == nil && head != noCommit {
		r.HeadCommit = head
	}
	reg, ecos := index.Wire(), doctorEcos{}
	if at != "" {
		r.readIndex(headErr, ecos)
	}
	if err := r.scan(reg, doctorWalkCap, ecos); err != nil {
		return err
	}
	r.readRuntimes(ecos)
	if secOpts.enabled {
		wroteOut, err := r.runSecurity(secOpts, asJSON, stdout)
		if err != nil || wroteOut {
			return err
		}
	}
	if asJSON {
		return writeIndented(stdout, r)
	}
	var b bytes.Buffer
	r.print(&b, reg)
	if r.Security != nil {
		printDoctorSecurity(&b, r.Security)
	}
	_, err = stdout.Write(b.Bytes())
	return err
}

func (r *doctorReport) runSecurity(opts doctorSecurityOpts, asJSON bool, stdout io.Writer) (bool, error) {
	openFn := openStoreForRead
	if opts.approveMCP {
		openFn = openStore
	}
	var hOpts harnessaudit.Options
	if st, err := openFn(); err == nil {
		hOpts.StoreRoot, hOpts.StoreKey, hOpts.ApproveMCP = st.Root(), st.Key(), opts.approveMCP
	}
	hRep, err := harnessaudit.Run(r.Root, hOpts)
	if err != nil {
		return false, err
	}
	vRep, err := vulnreach.Analyze(vulnreach.Options{
		Root:          r.Root,
		AdvisoryFiles: opts.advisories,
		HarnessReport: &hRep,
	})
	if err != nil {
		return false, err
	}
	r.Security = &doctorSecurityReport{
		HarnessFindings:      hRep.Findings,
		HarnessTruncated:     hRep.Truncated,
		HarnessUnread:        hRep.UnreadCount,
		HarnessUnreadReasons: hRep.UnreadReasons,
		Stage0Hits:           vRep.Stage0Hits,
		IndexComplete:        vRep.Index.Complete,
		IndexReason:          vRep.Index.Reason,
		Advisories:           vRep.Results,
		OpenVEX:              &vRep.VEX,
	}
	if !opts.openvex {
		return false, nil
	}
	vexBytes, err := vulnreach.MarshalVEX(vRep.VEX)
	if err != nil {
		return false, err
	}
	if opts.openvexOut != "" && opts.openvexOut != "-" {
		return false, writeShareFile(opts.openvexOut, vexBytes)
	}
	if asJSON {
		return false, nil
	}
	_, err = stdout.Write(vexBytes)
	return true, err
}

func printDoctorSecurity(w io.Writer, sec *doctorSecurityReport) {
	fmt.Fprintf(w, "\nsecurity:\n  harness findings: %d\n", len(sec.HarnessFindings))
	if sec.HarnessTruncated || sec.HarnessUnread > 0 {
		fmt.Fprintf(w, "  harness scan incomplete: truncated=%v unread=%d\n", sec.HarnessTruncated, sec.HarnessUnread)
	}
	for _, f := range sec.HarnessFindings {
		fmt.Fprintf(w, "    [%s] %s %s: %s\n", shown(string(f.Severity)), shown(f.Kind), shown(f.Path), shown(f.Detail))
	}
	fmt.Fprintf(w, "  stage0 startup/install hooks: %d\n", len(sec.Stage0Hits))
	fmt.Fprintf(w, "  advisories evaluated: %d (index complete=%v)\n", len(sec.Advisories), sec.IndexComplete)
	for _, a := range sec.Advisories {
		fmt.Fprintf(w, "    %s: %s (%s)\n", shown(a.Advisory.ID), shown(string(a.Status)), shown(a.Stage))
	}
}

// readIndex fills in what the index file and its records say. An index is
// fresh where it is at HEAD, or where neither names a commit, and stale where
// the two differ; edits not committed are not looked for. With headErr, a
// refused read of a repository that is there, it is neither.
func (r *doctorReport) readIndex(headErr error, ecos doctorEcos) {
	r.IndexPath = graph.GraphFile
	if info, err := os.Stat(filepath.Join(r.Root, filepath.FromSlash(graph.GraphFile))); err == nil {
		age := max(time.Since(info.ModTime()), 0).Truncate(time.Second)
		r.AgeSeconds, r.Age = int64(age/time.Second), age.String()
		r.GraphBytes = info.Size()
		r.GraphPct = doctorPct(r.GraphBytes, r.MaxGraphBytes)
	}
	s, h, err := graph.LoadView(r.Root)
	if err != nil {
		r.IndexStatus, r.IndexError = indexUnreadable, err.Error()
		return
	}
	defer graph.CloseView(s) //nolint:errcheck // read only
	if rx, ok := s.(*graph.RidxReader); ok {
		if derr := rx.VerifyContentDigest(); derr != nil {
			r.IndexStatus, r.IndexError = indexUnreadable, derr.Error()
			return
		}
		if h.Schema == graph.SchemaRidx {
			if rinfo, serr := os.Stat(filepath.Join(r.Root, filepath.FromSlash(graph.RidxFile))); serr == nil {
				r.GraphBytes = rinfo.Size()
				r.MaxGraphBytes = graph.MaxRidxFileBytes
				r.GraphPct = doctorPct(r.GraphBytes, r.MaxGraphBytes)
			}
		}
	}
	r.IndexCommit, r.Producers = h.Rev.Commit, h.Producers
	r.CommitMatch = r.HeadCommit != "" && r.HeadCommit == r.IndexCommit
	switch {
	case headErr != nil:
		r.IndexStatus, r.IndexError = indexUnknown, "HEAD could not be read: "+headErr.Error()
	case r.CommitMatch || r.HeadCommit == "" && r.IndexCommit == noCommit:
		r.IndexStatus = indexFresh
	default:
		r.IndexStatus = indexStale
	}
	r.RefusedFiles, r.LeftOutDirs = h.Refused, h.LeftOut
	r.RefusedSample = append(r.RefusedSample, h.RefusedFiles[:min(len(h.RefusedFiles), graph.MaxRefusedNamed)]...)
	r.LeftOutSample = append(r.LeftOutSample, h.LeftOutDirs[:min(len(h.LeftOutDirs), graph.MaxRefusedNamed)]...)
	r.readRecords(s, graph.RevCommit(h.Rev.Commit), ecos)
}

// readRecords counts the index's units, files and imports.
func (r *doctorReport) readRecords(s graph.View, rev graph.Rev, ecos doctorEcos) {
	nodes, edges := s.Nodes(rev), s.Edges(rev)
	r.TotalNodes, r.TotalEdges = len(nodes), len(edges)
	units := map[string]int{}
	for i := range nodes {
		id := string(nodes[i].ID)
		if rel, ok := strings.CutPrefix(id, "file:"); ok {
			r.IndexedFiles++
			ecos.see(lang.EcosystemOf(rel), rel)
		} else if rest, ok := strings.CutPrefix(id, "unit:"); ok {
			l, _, _ := strings.Cut(rest, ":")
			units[l]++
			r.TotalUnits++
		}
	}
	for l, n := range units {
		r.UnitsByLang = append(r.UnitsByLang, doctorUnits{Lang: l, Units: n})
	}
	slices.SortFunc(r.UnitsByLang, func(a, b doctorUnits) int {
		return cmp.Or(cmp.Compare(b.Units, a.Units), cmp.Compare(a.Lang, b.Lang))
	})
	importing, ends := map[graph.ID]bool{}, map[graph.ID]importEnd{}
	for i := range edges {
		e := &edges[i]
		if e.Pred != graph.Imports {
			continue
		}
		r.ImportEdges++
		if !strings.HasPrefix(string(e.Src), "file:") || importing[e.Src] {
			continue
		}
		if _, held := s.Node(e.Src, rev); !held {
			continue
		}
		end, ok := ends[e.Dst]
		if !ok {
			end = importEndOf(s, rev, e.Dst)
			ends[e.Dst] = end
		}
		if end.reachedFrom(e.Src) {
			importing[e.Src] = true
		}
	}
	r.FilesWithImports, r.TotalFiles = len(importing), r.IndexedFiles
	r.ImportPct = doctorPct(int64(r.FilesWithImports), int64(r.TotalFiles))
}

// importEnd is what the index holds at the end of an import. A reader ends
// an import at a unit or a file, which have nodes, or at a module, which has
// none and is known by the files that declare it.
type importEnd struct {
	only graph.ID // the one thing it is: the node, or the module's one declarer
	many bool     // the module has more than one declarer
}

// importEndOf is the end of the imports of dst. It walks every edge into
// dst, so it is asked once for each dst and not once for each import.
func importEndOf(s graph.View, rev graph.Rev, dst graph.ID) importEnd {
	if n, ok := s.Node(dst, rev); ok && n.Kind != "pkg" {
		return importEnd{only: dst}
	}
	var end importEnd
	for _, d := range s.In(dst, rev, graph.Declares) {
		if end.only == "" {
			end.only = d.Src
		} else if d.Src != end.only {
			end.many = true
			break
		}
	}
	return end
}

// reachedFrom is whether an import by src ends at something of the
// repository the index holds other than src: a module that only src
// declares, or none does, is no other file.
func (end importEnd) reachedFrom(src graph.ID) bool {
	return end.many || end.only != "" && end.only != src
}

// scan walks the tree for source files, those a reader claims and those of an
// extension known for source, and counts the ones no reader claims. It
// follows no link, goes into no directory doctorSkips names nor one a
// language's rule leaves out of an index (lang.Leaver), and stops after limit
// entries. A directory it cannot list below the root is counted and passed.
func (r *doctorReport) scan(reg *lang.Registry, limit int, ecos doctorEcos) error {
	top, err := filepath.EvalSymlinks(r.Root) // WalkDir goes into no link, the root's own included
	if err != nil {
		return err
	}
	leavers, exts, seen := reg.Leavers(), map[string]*doctorExt{}, 0
	err = filepath.WalkDir(top, func(p string, e fs.DirEntry, err error) error {
		switch {
		case p == top:
			return err
		case err != nil:
			r.ScanUnread++
			return fs.SkipDir
		}
		if seen++; seen > limit {
			r.ScanTruncated = true
			return fs.SkipAll
		}
		rel, err := filepath.Rel(top, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if e.IsDir() {
			if doctorSkips(e.Name()) || slices.ContainsFunc(leavers, func(l lang.Leaver) bool { _, out := l.LeftOut(top, rel); return out }) {
				return fs.SkipDir
			}
			return nil
		}
		if !e.Type().IsRegular() {
			return nil
		}
		ecos.see(lang.EcosystemOf(rel), rel) // a file of a runtime is a sign of it, counted below or not
		ext := strings.ToLower(path.Ext(rel))
		_, claimed := reg.For(top, rel)
		if !claimed && !lang.IsSourceExt(ext) {
			return nil
		}
		x := exts[ext]
		if x == nil {
			x = &doctorExt{Ext: ext}
			exts[ext] = x
		}
		x.Files++
		r.SourceFiles++
		if !claimed {
			x.Unclaimed++
			r.UnclaimedFiles++
			if info, err := e.Info(); err == nil {
				x.UnclaimedBytes += info.Size()
			}
		}
		return nil
	})
	for _, x := range exts {
		if x.Unclaimed > 0 {
			r.UnclaimedExts = append(r.UnclaimedExts, *x)
		}
	}
	slices.SortFunc(r.UnclaimedExts, func(a, b doctorExt) int {
		return cmp.Or(cmp.Compare(b.Unclaimed, a.Unclaimed), cmp.Compare(a.Ext, b.Ext))
	})
	return err
}

// doctorSkips is whether graph doctor's walk leaves out a directory by its
// name: one that starts with a dot, and those that hold other people's code
// or a build's output.
func doctorSkips(name string) bool {
	switch name {
	case "node_modules", "__pycache__", "vendor", "dist", "build":
		return true
	}
	return strings.HasPrefix(name, ".")
}

// readRuntimes fills in the root's manifests, lockfiles and environments, and
// for each runtime the tree has a sign of the version the project states:
// the root's, or, where the root states none, the one that applies to one
// source file of it. A runtime with neither a version nor a source file is
// left out, since a container file is a sign of every one of them.
func (r *doctorReport) readRuntimes(ecos doctorEcos) {
	tree := toolchain.Open(r.Root)
	for _, name := range tree.List(".") {
		info, err := os.Lstat(filepath.Join(r.Root, name))
		if err != nil {
			continue
		}
		if info.IsDir() {
			if name == ".venv" || name == "venv" || name == "node_modules" {
				r.EnvDirs = append(r.EnvDirs, name)
			}
			continue
		}
		pinned := lang.PinningEcosystems(name)
		for _, eco := range pinned {
			ecos.see(eco, "")
		}
		switch lower := strings.ToLower(name); {
		case !info.Mode().IsRegular():
		case strings.HasSuffix(lower, ".lock") || strings.Contains(lower, "-lock.") || strings.Contains(lower, ".lock."):
			r.Lockfiles = append(r.Lockfiles, name)
		case len(pinned) > 0:
			r.Manifests = append(r.Manifests, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(ecos)) {
		eco := ecos[name]
		pins := lang.ReadRuntimePins(tree, eco.eco, "x") // any name at the root reads the root's pins
		floor, stated := pins.EffectiveFloor()
		if !stated && eco.sample != "" {
			pins = lang.ReadRuntimePins(tree, eco.eco, eco.sample)
			floor, stated = pins.EffectiveFloor()
		}
		if !stated && pins.Edition == 0 && eco.sample == "" {
			continue
		}
		rt := doctorRuntime{Ecosystem: name, Version: floor.Version.String(), Source: floor.Source, Field: floor.Field,
			Edition: pins.Edition, EditionSource: pins.EditionSource}
		for _, d := range pins.Disagreements() {
			rt.Disagreements = append(rt.Disagreements, doctorPin{Version: d.Version.String(), Source: d.Source, Field: d.Field})
		}
		r.Runtimes = append(r.Runtimes, rt)
	}
	r.PreflightNote = lang.ToolchainPreflightNote(tree)
}

// doctorPct is part of whole in percent, to one decimal, 0 of nothing.
func doctorPct(part, whole int64) float64 {
	if whole == 0 {
		return 0
	}
	return math.Round(1000*float64(part)/float64(whole)) / 10
}
