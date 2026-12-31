package main

import (
	"bufio"
	"bytes"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
)

const (
	deltaScanBufBytes     = 64 << 10
	maxDeltaScanLineBytes = 4 << 20
)

var (
	cdRecOnce  sync.Once
	cdRecKeys  *jsonscan.KeySet
	cdEdgeOnce sync.Once
	cdEdgeKeys *jsonscan.KeySet
	cdAttrOnce sync.Once
	cdAttrKeys *jsonscan.KeySet
)

func cdRecordKeySet() *jsonscan.KeySet {
	cdRecOnce.Do(func() { cdRecKeys = jsonscan.NewKeySet("Node", "Edge") })
	return cdRecKeys
}

func cdEdgeKeySet() *jsonscan.KeySet {
	cdEdgeOnce.Do(func() { cdEdgeKeys = jsonscan.NewKeySet("Src", "Pred", "Dst", "Attrs") })
	return cdEdgeKeys
}

func cdAttrKeySet() *jsonscan.KeySet {
	cdAttrOnce.Do(func() { cdAttrKeys = jsonscan.NewKeySet("line", "argc", "sig", "contract_sig") })
	return cdAttrKeys
}

type deltaIndexHit struct {
	edge graph.Edge
	line int
	argc int
}

// lookupDeltaSites queries .rashomon/graph.ridx (zero-copy mmap View) when
// available, or streams .rashomon/graph.jsonl through a 64 KiB fixed-buffer
// SIMD-prefiltered jsonscan reader otherwise.
func lookupDeltaSites(root string, hdr graph.Header, editedRel string, deltas []engine.ContractDelta, editedFiles map[string]bool) []engine.ContractDelta {
	if len(deltas) == 0 {
		return nil
	}
	whole := lang.WholeIndex(root, hdr)
	if hdr.Ridx != "" {
		if rv, ok := openRidxOf(root, hdr); ok {
			out := populateSitesFromView(root, rv, graph.RevCommit(hdr.Rev.Commit), editedRel, deltas, editedFiles, whole)
			viewErr := rv.Err()
			_ = rv.Close()
			if viewErr == nil {
				return out
			}
		}
	}
	if hdr.Schema == graph.SchemaRidx {
		return nil
	}
	return populateSitesFromJSONL(root, editedRel, deltas, editedFiles, whole)
}

// openRidxOf opens the binary index under root for a few point reads
// (graph.OpenRidxLazy), false where hdr, the index's header, names none or the
// file there is not the one it names.
func openRidxOf(root string, hdr graph.Header) (*graph.RidxReader, bool) {
	if hdr.Ridx == "" {
		return nil, false
	}
	rv, err := graph.OpenRidxLazy(filepath.Join(root, filepath.FromSlash(graph.RidxFile)), graph.MaxRidxFileBytes)
	if err != nil {
		return nil, false
	}
	if rv.HeaderDigest() != hdr.Ridx || rv.Header().Rev.Commit != hdr.Rev.Commit {
		_ = rv.Close()
		return nil, false
	}
	return rv, true
}

func populateSitesFromView(root string, v graph.View, rev graph.Rev, editedRel string, deltas []engine.ContractDelta, editedFiles map[string]bool, whole bool) []engine.ContractDelta {
	var out []engine.ContractDelta
	for i := range deltas {
		d := deltas[i]
		d.WholeGraph = whole
		var sites []engine.CallerSite
		if d.Kind == engine.DeltaCollaborator {
			sites = viewCollabSites(v, rev, d.SubjectID, editedRel, editedFiles)
		} else {
			sites = viewCallerSites(v, rev, d, editedRel, editedFiles)
		}
		if len(sites) == 0 {
			continue
		}
		d.TotalSites = len(sites)
		for _, s := range sites {
			if s.EditedHere {
				d.EditedCnt++
			}
		}
		engine.SortCallerSites(sites)
		confirmTopSiteLines(root, d.SubjectID, d.Kind == engine.DeltaCollaborator, sites)
		d.Sites = sites
		out = append(out, d)
	}
	if graph.ViewErr(v) != nil {
		return nil
	}
	return out
}

func viewCallerSites(v graph.View, rev graph.Rev, d engine.ContractDelta, editedRel string, editedFiles map[string]bool) []engine.CallerSite {
	in := v.In(d.SubjectID, rev, graph.Calls, graph.MayCall, graph.Consumes, graph.Subscribes, graph.Reads, graph.References,
		graph.Pred("inherits"), graph.Pred("implements"))
	var sites []engine.CallerSite
	seen := map[string]bool{}
	for _, e := range in {
		file := declaringFileInView(v, rev, e.Src)
		if file == "" || file == editedRel {
			continue
		}
		callerSym := shortID(e.Src)
		if strings.HasPrefix(string(e.Src), "file:") {
			callerSym = ""
		}
		line, _ := strconv.Atoi(e.Attrs["line"])
		argc := -1
		if rawArgc, ok := e.Attrs["argc"]; ok {
			if n, err := strconv.Atoi(rawArgc); err == nil {
				argc = n
			}
		}
		k := file + "|" + callerSym + "|" + strconv.Itoa(line)
		if seen[k] {
			continue
		}
		seen[k] = true
		sites = append(sites, engine.CallerSite{
			File:       file,
			CallerSym:  callerSym,
			Line:       line,
			PassArity:  argc,
			WantArity:  d.WantArity,
			IsProd:     !isTestRelPath(file),
			IntraUnit:  sameDirUnit(file, editedRel),
			EditedHere: editedFiles[file],
		})
	}
	return sites
}

func viewCollabSites(v graph.View, rev graph.Rev, subj graph.ID, editedRel string, editedFiles map[string]bool) []engine.CallerSite {
	outEdges := v.Out(subj, rev, graph.Calls, graph.MayCall, graph.References)
	var sites []engine.CallerSite
	seen := map[string]bool{}
	for _, e := range outEdges {
		file := declaringFileInView(v, rev, e.Dst)
		if file == "" || file == editedRel {
			continue
		}
		peerSym := shortID(e.Dst)
		line, _ := strconv.Atoi(e.Attrs["line"])
		k := file + "|" + peerSym + "|" + strconv.Itoa(line)
		if seen[k] {
			continue
		}
		seen[k] = true
		sites = append(sites, engine.CallerSite{
			File:       file,
			CallerSym:  peerSym,
			Line:       line,
			PassArity:  -1,
			WantArity:  -1,
			IsProd:     !isTestRelPath(file),
			IntraUnit:  sameDirUnit(file, editedRel),
			EditedHere: editedFiles[file],
		})
	}
	return sites
}

func declaringFileInView(v graph.View, rev graph.Rev, id graph.ID) string {
	s := string(id)
	if strings.HasPrefix(s, "file:") {
		return strings.TrimPrefix(s, "file:")
	}
	for _, e := range v.In(id, rev, graph.Declares) {
		if strings.HasPrefix(string(e.Src), "file:") {
			return strings.TrimPrefix(string(e.Src), "file:")
		}
	}
	return ""
}

func populateSitesFromJSONL(root, editedRel string, deltas []engine.ContractDelta, editedFiles map[string]bool, whole bool) []engine.ContractDelta {
	jsonlPath := filepath.Join(root, filepath.FromSlash(graph.GraphFile))
	f, err := regfile.Open(jsonlPath)
	if err != nil {
		return nil
	}
	defer f.Close() //nolint:errcheck // read only

	limit := min(len(deltas), 4)
	want := make(map[graph.ID]bool, limit)
	subjBytes := make([][]byte, limit)
	for i := 0; i < limit; i++ {
		want[deltas[i].SubjectID] = true
		subjBytes[i] = []byte(string(deltas[i].SubjectID))
	}
	inHits := make(map[graph.ID][]deltaIndexHit)
	outHits := make(map[graph.ID][]deltaIndexHit)
	needFile := make(map[graph.ID]bool)

	r := bufio.NewReaderSize(f, deltaScanBufBytes)
	first := true
	for {
		line, err := readLineFull(r)
		if errors.Is(err, errLineTooLong) {
			first = false
			continue
		}
		if len(line) > 0 {
			if first {
				first = false
			} else if containsAnyBytes(line, subjBytes) {
				collectJSONLEdge(line, want, inHits, outHits, needFile)
			}
		}
		if err != nil {
			break
		}
	}

	declFiles := resolveDeclFilesJSONL(jsonlPath, needFile)
	var out []engine.ContractDelta
	for i := 0; i < limit; i++ {
		d := deltas[i]
		d.WholeGraph = whole
		var sites []engine.CallerSite
		if d.Kind == engine.DeltaCollaborator {
			sites = jsonlHitsToSites(outHits[d.SubjectID], true, d.WantArity, editedRel, editedFiles, declFiles)
		} else {
			sites = jsonlHitsToSites(inHits[d.SubjectID], false, d.WantArity, editedRel, editedFiles, declFiles)
		}
		if len(sites) == 0 {
			continue
		}
		d.TotalSites = len(sites)
		for _, s := range sites {
			if s.EditedHere {
				d.EditedCnt++
			}
		}
		engine.SortCallerSites(sites)
		confirmTopSiteLines(root, d.SubjectID, d.Kind == engine.DeltaCollaborator, sites)
		d.Sites = sites
		out = append(out, d)
	}
	return out
}

func resolveDeclFilesJSONL(jsonlPath string, needFile map[graph.ID]bool) map[graph.ID]string {
	out := make(map[graph.ID]string, len(needFile))
	var syms [][]byte
	for id := range needFile {
		if strings.HasPrefix(string(id), "file:") {
			out[id] = strings.TrimPrefix(string(id), "file:")
			continue
		}
		syms = append(syms, []byte(string(id)))
	}
	if len(syms) == 0 {
		return out
	}
	f, err := regfile.Open(jsonlPath)
	if err != nil {
		return out
	}
	defer f.Close() //nolint:errcheck // read only
	declPat := []byte(`"declares"`)
	r := bufio.NewReaderSize(f, deltaScanBufBytes)
	for {
		line, err := readLineFull(r)
		if errors.Is(err, errLineTooLong) {
			continue
		}
		if len(line) > 0 && bytes.Contains(line, declPat) && containsAnyBytes(line, syms) {
			var rec [2]jsonscan.Span
			if jsonscan.Top(line, cdRecordKeySet(), rec[:]) == nil && rec[1].Kind == jsonscan.Object {
				var es [4]jsonscan.Span
				eb := rec[1].Raw(line)
				if jsonscan.Top(eb, cdEdgeKeySet(), es[:]) == nil {
					src, err1 := decodeStr(eb, es[0])
					pred, err2 := decodeStr(eb, es[1])
					dst, err3 := decodeStr(eb, es[2])
					if err1 == nil && err2 == nil && err3 == nil && pred == string(graph.Declares) {
						did := graph.ID(dst)
						if needFile[did] && strings.HasPrefix(src, "file:") {
							out[did] = strings.TrimPrefix(src, "file:")
						}
					}
				}
			}
		}
		if err != nil {
			break
		}
	}
	return out
}

func collectJSONLEdge(line []byte, want map[graph.ID]bool, inHits, outHits map[graph.ID][]deltaIndexHit, needFile map[graph.ID]bool) {
	var rec [2]jsonscan.Span
	if jsonscan.Top(line, cdRecordKeySet(), rec[:]) != nil || rec[1].Kind != jsonscan.Object {
		return
	}
	eb := rec[1].Raw(line)
	var es [4]jsonscan.Span
	if jsonscan.Top(eb, cdEdgeKeySet(), es[:]) != nil {
		return
	}
	src, err1 := decodeStr(eb, es[0])
	pred, err2 := decodeStr(eb, es[1])
	dst, err3 := decodeStr(eb, es[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return
	}
	p := graph.Pred(pred)
	if !isContractPred(p) {
		return
	}
	lineNo, argc := 0, -1
	if es[3].Kind == jsonscan.Object {
		ab := es[3].Raw(eb)
		var as [4]jsonscan.Span
		if jsonscan.Top(ab, cdAttrKeySet(), as[:]) == nil {
			if s, err := decodeStr(ab, as[0]); err == nil {
				lineNo, _ = strconv.Atoi(s)
			}
			if s, err := decodeStr(ab, as[1]); err == nil {
				if n, err := strconv.Atoi(s); err == nil {
					argc = n
				}
			}
		}
	}
	hit := deltaIndexHit{edge: graph.Edge{Src: graph.ID(src), Pred: p, Dst: graph.ID(dst)}, line: lineNo, argc: argc}
	if want[hit.edge.Dst] {
		inHits[hit.edge.Dst] = append(inHits[hit.edge.Dst], hit)
		needFile[hit.edge.Src] = true
	}
	if want[hit.edge.Src] && (p == graph.Calls || p == graph.MayCall || p == graph.References) {
		outHits[hit.edge.Src] = append(outHits[hit.edge.Src], hit)
		needFile[hit.edge.Dst] = true
	}
}

func jsonlHitsToSites(hits []deltaIndexHit, collab bool, wantArity int, editedRel string, editedFiles map[string]bool, declFiles map[graph.ID]string) []engine.CallerSite {
	var sites []engine.CallerSite
	seen := map[string]bool{}
	for _, h := range hits {
		id := h.edge.Src
		if collab {
			id = h.edge.Dst
		}
		file := declFiles[id]
		if skipDeltaCallerFile(file, editedRel) {
			continue
		}
		sym := shortID(id)
		if strings.HasPrefix(string(id), "file:") {
			sym = ""
		}
		k := file + "|" + sym + "|" + strconv.Itoa(h.line)
		if seen[k] {
			continue
		}
		seen[k] = true
		sites = append(sites, engine.CallerSite{
			File:       file,
			CallerSym:  sym,
			Line:       h.line,
			PassArity:  h.argc,
			WantArity:  wantArity,
			IsProd:     !isTestRelPath(file),
			IntraUnit:  sameDirUnit(file, editedRel),
			EditedHere: editedFiles[file],
		})
	}
	return sites
}

func confirmTopSiteLines(root string, subj graph.ID, collab bool, sites []engine.CallerSite) {
	bare := shortID(subj)
	for i := 0; i < len(sites) && i < 3; i++ {
		if sites[i].Line <= 0 {
			continue
		}
		tok := bare
		if collab && sites[i].CallerSym != "" {
			tok = sites[i].CallerSym
		}
		if tok == "" {
			continue
		}
		b, err := regfile.ReadCapped(filepath.Join(root, filepath.FromSlash(sites[i].File)), 1<<20)
		if err != nil {
			continue
		}
		sites[i].Line = confirmLineNear(b, tok, sites[i].Line, 5)
	}
}

func confirmLineNear(src []byte, tok string, hint, radius int) int {
	lines := strings.Split(string(src), "\n")
	if hint >= 1 && hint <= len(lines) && strings.Contains(lines[hint-1], tok) {
		return hint
	}
	for d := 1; d <= radius; d++ {
		if idx := hint - 1 - d; idx >= 0 && idx < len(lines) && strings.Contains(lines[idx], tok) {
			return idx + 1
		}
		if idx := hint - 1 + d; idx >= 0 && idx < len(lines) && strings.Contains(lines[idx], tok) {
			return idx + 1
		}
	}
	return 0
}

func skipDeltaCallerFile(file, editedRel string) bool {
	return file == "" || file == editedRel
}

func isContractPred(p graph.Pred) bool {
	switch p {
	case graph.Calls, graph.MayCall, graph.Consumes, graph.Subscribes, graph.Reads, graph.References,
		graph.Pred("inherits"), graph.Pred("implements"):
		return true
	}
	return false
}

var errLineTooLong = errors.New("line too long")

func readLineFull(r *bufio.Reader) ([]byte, error) {
	frag, err := r.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		return frag, err
	}
	full := append([]byte(nil), frag...)
	overflow := len(full) > maxDeltaScanLineBytes
	for err == bufio.ErrBufferFull {
		frag, err = r.ReadSlice('\n')
		if !overflow {
			if len(full)+len(frag) > maxDeltaScanLineBytes {
				overflow = true
				full = nil
			} else {
				full = append(full, frag...)
			}
		}
	}
	if overflow {
		if err != nil {
			return nil, err
		}
		return nil, errLineTooLong
	}
	return full, err
}

func containsAnyBytes(line []byte, needles [][]byte) bool {
	for _, n := range needles {
		if bytes.Contains(line, n) {
			return true
		}
	}
	return false
}

var errNotString = errors.New("not string")

func decodeStr(buf []byte, sp jsonscan.Span) (string, error) {
	if sp.Kind != jsonscan.String {
		return "", errNotString
	}
	return jsonscan.DecodeString(buf, sp)
}
