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
	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
)

// graphDoctorUsage is the usage screen's graph doctor entry.
const graphDoctorUsage = `  rashomon graph doctor [--json] [DIR]
                               what the index at or above DIR (default the
                               working directory) holds and what it lacks:
                               whether it is at HEAD, its size against the
                               cap, units by language, files refused and
                               directories left out, source files no reader
                               claims (dot directories, node_modules, vendor,
                               dist and build are not looked in), the files
                               whose imports reach another file of the
                               repository, and the runtime versions, lockfiles
                               and environments found. --json prints it as one
                               JSON object. Exits 0 with no index or a stale
                               one; writes nothing

`

// doctorWalkCap is the most directory entries graph doctor's walk looks at;
// past it the counts of source files are of a part, and it says so.
const doctorWalkCap = 50000

// The states of an index, as index_status names them.
const (
	indexFresh      = "fresh"
	indexStale      = "stale"
	indexMissing    = "missing"
	indexUnreadable = "unreadable"
)

// doctorReport is what graph doctor found, as --json prints it.
type doctorReport struct {
	Root string `json:"root"`

	IndexPath     string            `json:"index_path,omitempty"`
	IndexStatus   string            `json:"index_status"`
	IndexError    string            `json:"index_error,omitempty"`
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

	Runtimes      []doctorRuntime `json:"runtimes"`
	Manifests     []string        `json:"manifests"`
	Lockfiles     []string        `json:"lockfiles"`
	EnvDirs       []string        `json:"env_dirs"`
	PreflightNote string          `json:"preflight_note,omitempty"`
}

// doctorUnits is how many units of one language the index holds.
type doctorUnits struct {
	Lang  string `json:"lang"`
	Units int    `json:"units"`
}

// doctorExt is the source files of one extension: how many the walk met, and
// how many of them no reader claims, with their bytes.
type doctorExt struct {
	Ext            string `json:"ext"`
	Files          int    `json:"files"`
	Unclaimed      int    `json:"unclaimed"`
	UnclaimedBytes int64  `json:"unclaimed_bytes"`
}

// doctorRuntime is what the project states of one runtime: the version code
// must run on and the file that says so, both empty where none does.
type doctorRuntime struct {
	Ecosystem     string      `json:"ecosystem"`
	Version       string      `json:"version,omitempty"`
	Source        string      `json:"source,omitempty"`
	Field         string      `json:"field,omitempty"`
	Edition       int         `json:"edition,omitempty"`
	EditionSource string      `json:"edition_source,omitempty"`
	Disagreements []doctorPin `json:"disagreements,omitempty"`
}

// doctorPin is one version one file states.
type doctorPin struct {
	Version string `json:"version"`
	Source  string `json:"source"`
	Field   string `json:"field,omitempty"`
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
	args, asJSON := takeFlag(args, "--json")
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			return fmt.Errorf("unknown argument %q", a)
		}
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
	if head, err := headCommit(r.Root); err == nil && head != noCommit {
		r.HeadCommit = head
	}
	reg, ecos := index.Wire(), doctorEcos{}
	if at != "" {
		r.readIndex(ecos)
	}
	if err := r.scan(reg, doctorWalkCap, ecos); err != nil {
		return err
	}
	r.readRuntimes(ecos)
	if asJSON {
		return writeIndented(stdout, r)
	}
	var b bytes.Buffer
	r.print(&b, reg)
	_, err = stdout.Write(b.Bytes())
	return err
}

// readIndex fills in what the index file and its records say. An index is
// fresh where it is at HEAD, or where neither names a commit, and stale where
// the two differ; edits not committed are not looked for.
func (r *doctorReport) readIndex(ecos doctorEcos) {
	r.IndexPath = graph.GraphFile
	if info, err := os.Stat(filepath.Join(r.Root, filepath.FromSlash(graph.GraphFile))); err == nil {
		age := max(time.Since(info.ModTime()), 0).Truncate(time.Second)
		r.AgeSeconds, r.Age = int64(age/time.Second), age.String()
		r.GraphBytes = info.Size()
		r.GraphPct = doctorPct(r.GraphBytes, r.MaxGraphBytes)
	}
	s, h, err := graph.LoadFile(r.Root)
	if err != nil {
		r.IndexStatus, r.IndexError = indexUnreadable, err.Error()
		return
	}
	r.IndexCommit, r.Producers = h.Rev.Commit, h.Producers
	r.CommitMatch = r.HeadCommit != "" && r.HeadCommit == r.IndexCommit
	r.IndexStatus = indexStale
	if r.CommitMatch || r.HeadCommit == "" && r.IndexCommit == noCommit {
		r.IndexStatus = indexFresh
	}
	r.RefusedFiles, r.LeftOutDirs = h.Refused, h.LeftOut
	r.RefusedSample = append(r.RefusedSample, h.RefusedFiles[:min(len(h.RefusedFiles), graph.MaxRefusedNamed)]...)
	r.LeftOutSample = append(r.LeftOutSample, h.LeftOutDirs[:min(len(h.LeftOutDirs), graph.MaxRefusedNamed)]...)
	r.readRecords(s, graph.RevCommit(h.Rev.Commit), ecos)
}

// readRecords counts the index's units, files and imports.
func (r *doctorReport) readRecords(s *graph.Store, rev graph.Rev, ecos doctorEcos) {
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
	importing := map[graph.ID]bool{}
	for i := range edges {
		if e := &edges[i]; e.Pred == graph.Imports {
			r.ImportEdges++
			if strings.HasPrefix(string(e.Src), "file:") && !importing[e.Src] && importResolves(s, rev, e) {
				importing[e.Src] = true
			}
		}
	}
	r.FilesWithImports, r.TotalFiles = len(importing), r.IndexedFiles
	r.ImportPct = doctorPct(int64(r.FilesWithImports), int64(r.TotalFiles))
}

// importResolves is whether e, an import of a file the index holds, ends at
// something of the repository the index holds too. A reader ends an import at
// a unit or a file, which have nodes, or at a module, which has none and is
// known by the file that declares it; a module that only the importing file
// declares, or none, is no other file.
func importResolves(s *graph.Store, rev graph.Rev, e *graph.Edge) bool {
	if _, ok := s.Node(e.Src, rev); !ok {
		return false
	}
	if _, ok := s.Node(e.Dst, rev); ok {
		return e.Dst != e.Src
	}
	return slices.ContainsFunc(s.In(e.Dst, rev, graph.Declares), func(d graph.Edge) bool { return d.Src != e.Src })
}

// scan walks the tree for source files and counts those no reader claims. It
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
		ext := strings.ToLower(path.Ext(rel))
		if !e.Type().IsRegular() || !lang.IsSourceExt(ext) {
			return nil
		}
		ecos.see(lang.EcosystemOf(rel), rel)
		x := exts[ext]
		if x == nil {
			x = &doctorExt{Ext: ext}
			exts[ext] = x
		}
		x.Files++
		r.SourceFiles++
		if _, claimed := reg.For(top, rel); !claimed {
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

// print writes the report for a person: a section for each question, then
// what to do about what is missing. Every word read from the repository or
// its index is printed by shown.
func (r *doctorReport) print(w io.Writer, reg *lang.Registry) {
	fmt.Fprintf(w, "graph doctor: %s\n", shown(r.Root))
	r.printIndex(w, reg)
	fmt.Fprintf(w, "\nsource files on disk: %d, %d with no reader\n", r.SourceFiles, r.UnclaimedFiles)
	for _, x := range r.UnclaimedExts {
		fmt.Fprintf(w, "  %s: %d of %d with no reader, %d bytes\n", shown(x.Ext), x.Unclaimed, x.Files, x.UnclaimedBytes)
	}
	if r.ScanTruncated {
		fmt.Fprintf(w, "  stopped after %d entries: these counts are of a part of the tree\n", doctorWalkCap)
	}
	if r.ScanUnread > 0 {
		fmt.Fprintf(w, "  %d dir(s) could not be read, so are not counted\n", r.ScanUnread)
	}
	r.printRuntimes(w)
	r.printNext(w)
}

// printIndex writes the index's state and, where it loaded, what it holds.
func (r *doctorReport) printIndex(w io.Writer, reg *lang.Registry) {
	fmt.Fprintf(w, "\nindex: %s\n", r.IndexStatus)
	if r.IndexStatus == indexMissing {
		return
	}
	fmt.Fprintf(w, "  file: %s, %d of %d bytes (%.1f%%), written %s ago\n", r.IndexPath, r.GraphBytes, r.MaxGraphBytes, r.GraphPct, r.Age)
	if r.IndexStatus == indexUnreadable {
		fmt.Fprintf(w, "  error: %s\n", shown(r.IndexError))
		return
	}
	switch {
	case r.CommitMatch:
		fmt.Fprintf(w, "  commit: %s, the same as HEAD; edits not committed are not compared\n", shown(r.IndexCommit))
	case r.HeadCommit != "":
		fmt.Fprintf(w, "  commit: %s, and HEAD is %s\n", shown(r.IndexCommit), shown(r.HeadCommit))
	case r.IndexCommit == noCommit:
		fmt.Fprintln(w, "  commit: none to compare, so only its age says how old it is")
	default:
		fmt.Fprintf(w, "  commit: %s, and no HEAD could be read\n", shown(r.IndexCommit))
	}
	for _, l := range slices.Sorted(maps.Keys(r.Producers)) {
		fmt.Fprintf(w, "  reader: %s by %s\n", shown(reg.Name(l)), shown(r.Producers[l]))
	}
	fmt.Fprintf(w, "\nunits: %d (%d nodes, %d edges)\n", r.TotalUnits, r.TotalNodes, r.TotalEdges)
	for _, u := range r.UnitsByLang {
		fmt.Fprintf(w, "  %s: %d\n", shown(reg.Name(u.Lang)), u.Units)
	}
	fmt.Fprintf(w, "\nfiles: %d indexed, %d refused, %d dir(s) left out\n", r.IndexedFiles, r.RefusedFiles, r.LeftOutDirs)
	for _, f := range r.RefusedSample {
		at := shown(f.Path)
		if f.Line > 0 {
			at = fmt.Sprintf("%s:%d", at, f.Line)
		}
		fmt.Fprintf(w, "  refused %s: %s\n", at, shown(f.Reason))
	}
	doctorMore(w, r.RefusedFiles-len(r.RefusedSample), "refused")
	for _, d := range r.LeftOutSample {
		fmt.Fprintf(w, "  left out %s/: %s\n", shown(d.Path), shown(d.Why))
	}
	doctorMore(w, r.LeftOutDirs-len(r.LeftOutSample), "left out")
	fmt.Fprintf(w, "\nimports: %d of %d file(s) (%.1f%%) import another part of the repository, %d edge(s)\n",
		r.FilesWithImports, r.TotalFiles, r.ImportPct, r.ImportEdges)
}

// doctorMore writes how many more there are than were named, where any are.
func doctorMore(w io.Writer, n int, what string) {
	if n > 0 {
		fmt.Fprintf(w, "  and %d more %s\n", n, what)
	}
}

// printRuntimes writes the versions the project states and the files and
// folders its dependencies are pinned in.
func (r *doctorReport) printRuntimes(w io.Writer) {
	fmt.Fprintln(w, "\nruntimes and dependency pins:")
	if len(r.Runtimes)+len(r.Manifests)+len(r.Lockfiles)+len(r.EnvDirs) == 0 {
		fmt.Fprintln(w, "  none found")
	}
	for _, rt := range r.Runtimes {
		if rt.Version == "" {
			fmt.Fprintf(w, "  %s: no version stated\n", shown(rt.Ecosystem))
		} else {
			fmt.Fprintf(w, "  %s %s (%s)\n", shown(rt.Ecosystem), shown(rt.Version), shown(rt.Source))
		}
		if rt.Edition > 0 {
			fmt.Fprintf(w, "    edition %d (%s)\n", rt.Edition, shown(rt.EditionSource))
		}
		for _, d := range rt.Disagreements {
			fmt.Fprintf(w, "    disagrees: %s (%s)\n", shown(d.Version), shown(d.Source))
		}
	}
	for _, l := range []struct {
		what  string
		names []string
	}{{"manifests", r.Manifests}, {"lockfiles", r.Lockfiles}, {"environments", r.EnvDirs}} {
		if len(l.names) > 0 {
			fmt.Fprintf(w, "  %s: %s\n", l.what, shown(strings.Join(l.names, ", ")))
		}
	}
	if r.PreflightNote != "" {
		fmt.Fprintf(w, "  note: %s\n", shown(r.PreflightNote))
	}
}

// printNext writes one line for each thing found wrong that the person can
// act on or should allow for, and nothing where there is none.
func (r *doctorReport) printNext(w io.Writer) {
	cwd, _ := os.Getwd()
	again := "rashomon graph index"
	if index.FromSource(graph.Header{Producers: r.Producers}) {
		again += " " + flagSource
	}
	if !sameDir(r.Root, cwd) {
		again += " " + pathWord(r.Root)
	}
	var next []string
	switch r.IndexStatus {
	case indexMissing:
		next = append(next, cmp.Or(indexHint(r.Root, cwd), "no project the index reads was found here"))
	case indexStale:
		next = append(next, "bring the index to HEAD: "+again)
	case indexUnreadable:
		next = append(next, "write the index again: "+again)
	}
	if r.RefusedFiles > 0 {
		next = append(next, "what a refused file declares or uses is in no answer: read those files yourself")
	}
	if r.UnclaimedFiles > 0 {
		next = append(next, "a use in a file with no reader is not seen: search those files by text before you trust a count of 0")
	}
	if len(next) > 0 {
		fmt.Fprintf(w, "\nnext:\n  %s\n", strings.Join(next, "\n  "))
	}
}

// skippedLines prints one line for each kind of directory Build's walk
// skipped by name, dot directories, node_modules and __pycache__ in that
// order, and none for a kind it skipped none of (index.Skipped says which
// dot directories are not counted).
func skippedLines(w io.Writer, s index.Skipped) {
	for _, k := range []struct {
		n    int
		what string
	}{
		{s.Dot, "dir(s) whose name starts with a dot"},
		{s.NodeModules, "node_modules dir(s)"},
		{s.PyCache, "__pycache__ dir(s)"},
	} {
		if k.n > 0 {
			fmt.Fprintf(w, "skipped %d %s\n", k.n, k.what)
		}
	}
}

// knowRowsWritten is how many rows the import wrote, over every source.
func knowRowsWritten(rep knowledge.Report) int {
	n := 0
	for _, s := range rep.Sources {
		n += s.Rows
	}
	return n
}
