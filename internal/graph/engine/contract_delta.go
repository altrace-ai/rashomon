package engine

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// DeltaKind classifies the structural contract change introduced by an edit.
type DeltaKind uint8

const (
	DeltaNone DeltaKind = iota
	DeltaSigArity
	DeltaSigType
	DeltaSymbolRemoved
	DeltaRouteChanged
	DeltaTableColumn
	DeltaCollaborator
)

// CallerSite identifies a cross-file caller or collaborator affected by a delta.
type CallerSite struct {
	File       string
	CallerSym  string
	Line       int
	PassArity  int
	WantArity  int
	IsProd     bool
	IntraUnit  bool
	EditedHere bool
}

// ContractDelta is one structural contract change between pre- and post-edit overlays.
type ContractDelta struct {
	Kind         DeltaKind
	SubjectID    graph.ID
	Symbol       string
	WasSig       string
	NowSig       string
	WantArity    int
	WantArityMin int
	Variadic     bool
	ArityGrew    bool
	Sites        []CallerSite
	TotalSites   int
	EditedCnt    int
	WholeGraph   bool
}

// Breaking reports whether k changes an external signature, symbol presence,
// wire route, or table write rather than solely touching internal collaborators.
func (k DeltaKind) Breaking() bool {
	switch k {
	case DeltaSigArity, DeltaSigType, DeltaSymbolRemoved, DeltaRouteChanged, DeltaTableColumn:
		return true
	}
	return false
}

// SortCallerSites orders sites: !EditedHere > IsProd > !IntraUnit > confirmed Line > File > CallerSym.
func SortCallerSites(sites []CallerSite) {
	sort.SliceStable(sites, func(i, j int) bool {
		a, b := sites[i], sites[j]
		if a.EditedHere != b.EditedHere {
			return !a.EditedHere
		}
		if a.IsProd != b.IsProd {
			return a.IsProd
		}
		if a.IntraUnit != b.IntraUnit {
			return !a.IntraUnit
		}
		if (a.Line > 0) != (b.Line > 0) {
			return a.Line > 0
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.File != b.File {
			return a.File < b.File
		}
		return a.CallerSym < b.CallerSym
	})
}

// DiffFileContracts diffs two single-file Overlay record slices (before vs after).
func DiffFileContracts(before, after []graph.Record, includeCollab bool) []ContractDelta {
	bSyms := collectSyms(before)
	aSyms := collectSyms(after)

	var out []ContractDelta
	for id, bn := range bSyms {
		if !isExportedContractSym(id, bn) {
			continue
		}
		an, ok := aSyms[id]
		if !ok {
			out = append(out, ContractDelta{
				Kind:      DeltaSymbolRemoved,
				SubjectID: id,
				Symbol:    qualified(id),
				WasSig:    normalizeSigForSlot(contractSigOf(bn)),
				WantArity: -1,
			})
			continue
		}
		rawWas := contractSigOf(bn)
		rawNow := contractSigOf(an)
		if rawWas != rawNow || arityAttrsDiffer(bn, an) {
			wasSig, nowSig := formatSigPair(rawWas, rawNow)
			kind := DeltaSigType
			want := -1
			wantMin := -1
			variadic := isVariadicNode(an, rawNow)
			grew := false
			if arityChanged(bn, an, rawWas, rawNow) {
				kind = DeltaSigArity
				want = paramCountOf(an, rawNow)
				wantMin = minArityOf(an, rawNow, want)
				oldMax := paramCountOf(bn, rawWas)
				grew = want > oldMax && oldMax >= 0
			}
			out = append(out, ContractDelta{
				Kind:         kind,
				SubjectID:    id,
				Symbol:       qualified(id),
				WasSig:       wasSig,
				NowSig:       nowSig,
				WantArity:    want,
				WantArityMin: wantMin,
				Variadic:     variadic,
				ArityGrew:    grew,
			})
		}
	}

	out = append(out, diffRouteContracts(before, after)...)
	out = append(out, diffTableContracts(before, after)...)

	if len(out) == 0 && includeCollab {
		bCalls := collectSymCalls(before, bSyms)
		aCalls := collectSymCalls(after, aSyms)
		for id, an := range aSyms {
			if _, existed := bSyms[id]; !existed || !isCallableContractSym(an) {
				continue
			}
			if !slices.Equal(bCalls[id], aCalls[id]) {
				out = append(out, ContractDelta{
					Kind:      DeltaCollaborator,
					SubjectID: id,
					Symbol:    qualified(id),
					WantArity: -1,
				})
			}
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		if deltaPriority(out[i].Kind) != deltaPriority(out[j].Kind) {
			return deltaPriority(out[i].Kind) < deltaPriority(out[j].Kind)
		}
		return out[i].SubjectID < out[j].SubjectID
	})
	return out
}

func deltaPriority(k DeltaKind) int {
	switch k {
	case DeltaSymbolRemoved:
		return 0
	case DeltaSigArity:
		return 1
	case DeltaRouteChanged:
		return 2
	case DeltaTableColumn:
		return 3
	case DeltaSigType:
		return 4
	case DeltaCollaborator:
		return 5
	}
	return 6
}

func collectSyms(recs []graph.Record) map[graph.ID]graph.Node {
	out := make(map[graph.ID]graph.Node)
	for _, r := range recs {
		if r.Node != nil && r.Node.Kind == "sym" {
			out[r.Node.ID] = *r.Node
		}
	}
	return out
}

func collectSymCalls(recs []graph.Record, syms map[graph.ID]graph.Node) map[graph.ID][]string {
	out := make(map[graph.ID][]string, len(syms))
	for id, n := range syms {
		if c := n.Attrs["calls"]; c != "" {
			for _, p := range strings.Split(c, ",") {
				if p = strings.TrimSpace(p); p != "" {
					out[id] = append(out[id], p)
				}
			}
		}
	}
	for _, r := range recs {
		if r.Edge != nil && r.Edge.Pred == graph.Calls {
			out[r.Edge.Src] = append(out[r.Edge.Src], string(r.Edge.Dst))
		}
	}
	for id := range out {
		sort.Strings(out[id])
	}
	return out
}

func isCallableContractSym(n graph.Node) bool {
	switch n.Attrs["symkind"] {
	case "func", "method":
		return true
	}
	return false
}

func isExportedContractSym(id graph.ID, n graph.Node) bool {
	switch n.Attrs["symkind"] {
	case "func", "method", "type", "const", "class", "interface":
	default:
		return false
	}
	name := short(id)
	if name == "" || strings.HasPrefix(name, "_") {
		return false
	}
	if strings.HasPrefix(n.Attrs["sig"], "func") {
		for _, r := range name {
			return unicode.IsUpper(r)
		}
	}
	return true
}

func contractSigOf(n graph.Node) string {
	if s := n.Attrs["contract_sig"]; s != "" {
		return s
	}
	return n.Attrs["sig"]
}

func normalizeSigChars(s string) string {
	s = strings.ReplaceAll(s, "->", ":")
	s = strings.ReplaceAll(s, "<", "[")
	s = strings.ReplaceAll(s, ">", "]")
	return s
}

func normalizeSigForSlot(s string) string {
	if s == "" {
		return ""
	}
	s = normalizeSigChars(s)
	if len(s) <= 96 {
		return s
	}
	if open := strings.IndexByte(s, '('); open >= 0 {
		if close := matchingParen(s, open); close >= 0 {
			tail := s[close:]
			if len(tail) <= 64 {
				prefixCap := 96 - len(tail) - 3
				if prefixCap > open+1 {
					return s[:prefixCap] + "..." + tail
				}
			}
			if len(tail) > 96 {
				return "..." + tail[len(tail)-93:]
			}
		}
	}
	return s[:93] + "..."
}

func formatSigPair(rawWas, rawNow string) (string, string) {
	was := normalizeSigForSlot(rawWas)
	now := normalizeSigForSlot(rawNow)
	if was == now && rawWas != rawNow {
		w := normalizeSigChars(rawWas)
		n := normalizeSigChars(rawNow)
		if len(w) > 96 {
			w = "..." + w[len(w)-93:]
		}
		if len(n) > 96 {
			n = "..." + n[len(n)-93:]
		}
		return w, n
	}
	return was, now
}

func arityAttrsDiffer(a, b graph.Node) bool {
	return a.Attrs["arity_min"] != b.Attrs["arity_min"] || a.Attrs["arity_max"] != b.Attrs["arity_max"]
}

func isVariadicNode(n graph.Node, sig string) bool {
	return n.Attrs["arity_max"] == "*" || strings.Contains(sig, "...") || strings.Contains(sig, "*args") || strings.Contains(sig, "**kwargs")
}

func arityChanged(bn, an graph.Node, wasSig, nowSig string) bool {
	if arityAttrsDiffer(bn, an) {
		return true
	}
	if isVariadicNode(bn, wasSig) != isVariadicNode(an, nowSig) {
		return true
	}
	wb, okB := parseSigArity(wasSig)
	wa, okA := parseSigArity(nowSig)
	if okB && okA && wb.params != wa.params {
		return true
	}
	return false
}

func paramCountOf(n graph.Node, sig string) int {
	if isVariadicNode(n, sig) {
		return -1
	}
	if maxAttr := n.Attrs["arity_max"]; maxAttr != "" {
		if v, err := strconv.Atoi(maxAttr); err == nil {
			return v
		}
	}
	if a, ok := parseSigArity(sig); ok {
		return a.params
	}
	return -1
}

func minArityOf(n graph.Node, sig string, maxCount int) int {
	if minAttr := n.Attrs["arity_min"]; minAttr != "" {
		if v, err := strconv.Atoi(minAttr); err == nil {
			return v
		}
	}
	if open := strings.IndexByte(sig, '('); open >= 0 {
		if close := matchingParen(sig, open); close >= 0 {
			inner := strings.TrimSpace(sig[open+1 : close])
			if inner == "" {
				return 0
			}
			req := 0
			for _, p := range splitTopParams(inner) {
				p = strings.TrimSpace(p)
				if p == "" || strings.Contains(p, "=") || strings.Contains(p, "...") || strings.HasPrefix(p, "*") {
					continue
				}
				req++
			}
			return req
		}
	}
	return maxCount
}

func splitTopParams(s string) []string {
	var out []string
	start, depth := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

type sigArity struct{ params, rets int }

func parseSigArity(sig string) (sigArity, bool) {
	open := strings.IndexByte(sig, '(')
	if open < 0 {
		return sigArity{}, false
	}
	close := matchingParen(sig, open)
	if close < 0 {
		return sigArity{}, false
	}
	pCount := countTopComma(sig[open+1 : close])
	rest := strings.TrimSpace(sig[close+1:])
	rCount := 0
	if rest != "" {
		rest = strings.TrimSpace(strings.TrimPrefix(rest, ":"))
		if strings.HasPrefix(rest, "(") {
			if rc := matchingParen(rest, 0); rc > 0 {
				rCount = countTopComma(rest[1:rc])
			}
		} else if rest != "" {
			rCount = 1
		}
	}
	return sigArity{params: pCount, rets: rCount}, true
}

func matchingParen(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func countTopComma(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	n := 1
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				n++
			}
		}
	}
	return n
}

func diffRouteContracts(before, after []graph.Record) []ContractDelta {
	bSet := collectContracts(before)
	aSet := collectContracts(after)
	var out []ContractDelta
	for id, key := range bSet {
		if ak, ok := aSet[id]; !ok {
			out = append(out, ContractDelta{
				Kind:      DeltaRouteChanged,
				SubjectID: id,
				Symbol:    key,
				WasSig:    key,
				WantArity: -1,
			})
		} else if ak != key {
			out = append(out, ContractDelta{
				Kind:      DeltaRouteChanged,
				SubjectID: id,
				Symbol:    key,
				WasSig:    key,
				NowSig:    ak,
				WantArity: -1,
			})
		}
	}
	return out
}

func collectContracts(recs []graph.Record) map[graph.ID]string {
	out := make(map[graph.ID]string)
	for _, r := range recs {
		if r.Edge == nil {
			continue
		}
		switch r.Edge.Pred {
		case graph.Exposes, graph.Consumes, graph.Publishes, graph.Subscribes:
			out[r.Edge.Dst] = string(r.Edge.Pred) + " " + string(r.Edge.Dst)
		}
	}
	return out
}

func diffTableContracts(before, after []graph.Record) []ContractDelta {
	bTbl := collectTableWrites(before)
	aTbl := collectTableWrites(after)
	var out []ContractDelta
	for tbl, bCols := range bTbl {
		aCols, ok := aTbl[tbl]
		if !ok || aCols != bCols {
			out = append(out, ContractDelta{
				Kind:      DeltaTableColumn,
				SubjectID: tbl,
				Symbol:    strings.TrimPrefix(string(tbl), "tbl:"),
				WasSig:    bCols,
				NowSig:    aCols,
				WantArity: -1,
			})
		}
	}
	return out
}

func collectTableWrites(recs []graph.Record) map[graph.ID]string {
	perTbl := make(map[graph.ID][]string)
	for _, r := range recs {
		if r.Edge == nil {
			continue
		}
		switch r.Edge.Pred {
		case graph.Writes, graph.Migrates:
			cols := r.Edge.Attrs["cols"]
			if cols == "" {
				cols = string(r.Edge.Pred)
			}
			perTbl[r.Edge.Dst] = append(perTbl[r.Edge.Dst], cols)
		}
	}
	out := make(map[graph.ID]string, len(perTbl))
	for tbl, cs := range perTbl {
		sort.Strings(cs)
		out[tbl] = strings.Join(cs, ",")
	}
	return out
}
