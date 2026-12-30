package main

import (
	"cmp"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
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
	case r.IndexStatus == indexUnknown:
		fmt.Fprintf(w, "  commit: %s, and whether HEAD is another is unknown\n  error: %s\n", shown(r.IndexCommit), shown(r.IndexError))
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
	if hasOmittedUnits(r.LeftOutSample) {
		refreshCmd := "rashomon graph index --refresh"
		if index.FromSource(graph.Header{Producers: r.Producers}) {
			refreshCmd += " " + flagSource
		}
		if !sameDir(r.Root, cwd) {
			refreshCmd += " " + pathWord(r.Root)
		}
		next = append(next, "discover and add unconfigured project units: "+refreshCmd)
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
