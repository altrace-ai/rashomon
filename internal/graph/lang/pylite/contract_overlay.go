package pylite

import (
	"strings"
	"unicode"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// ContractOverlay returns Overlay records enriched with normalized parameter
// types, defaults, and return types in Attrs["contract_sig"], plus table/contract
// edges for in-memory two-sided AST contract-delta diffing.
func (r Resolver) ContractOverlay(rel string, content []byte, base graph.Rev, seq int64) ([]graph.Record, error) {
	s, ok, err := r.read(rel, content)
	if err != nil || !ok {
		return nil, err
	}
	src := string(content)
	s.tables = append(ormTables(src), sqlTables(src)...)
	s.contracts = contracts(src)
	s.extra = scanPyQueuesFlags(src)
	rev := graph.RevOverlay(base.Commit, seq)
	t := newTable(r, []scanned{s})
	recs := r.write(s, t, rev, 0.9, 0.7, 0.4, true)
	_, byKey := symbols(s.f.defs, s.u.Path, s.mod)
	csigs := make(map[graph.ID]string, len(s.f.defs))
	for _, d := range s.f.defs {
		if d.csig != "" {
			csigs[byKey[d.key()]] = d.csig
		}
	}
	for i := range recs {
		if recs[i].Node != nil && recs[i].Node.Kind == "sym" {
			if cs := csigs[recs[i].Node.ID]; cs != "" {
				recs[i].Node.Attrs["contract_sig"] = cs
			}
		}
	}
	recs = append(recs, contractRecords(s, contractBases([]scanned{s}), rev)...)
	recs = append(recs, pyExtraRecords(s, rev, graph.Prov{Extractor: provExtractor, Version: provVersion})...)
	return recs, nil
}

func contractParam(name, raw string) string {
	ann := rawContractAnn(raw)
	out := name
	if ann != "" {
		out += ": " + ann
	}
	if strings.Contains(raw, "=") {
		out += "="
	}
	return out
}

func rawContractAnn(p string) string {
	k := strings.IndexAny(p, ":=")
	if k < 0 || p[k] == '=' {
		return ""
	}
	a := p[k+1:]
	if eqs := assignEqs(a); len(eqs) > 0 {
		a = a[:eqs[0]]
	}
	return cleanSigType(a)
}

func cleanSigType(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case r == '<':
			b.WriteByte('[')
			space = false
		case r == '>':
			b.WriteByte(']')
			space = false
		case unicode.IsSpace(r):
			if !space && b.Len() > 0 {
				b.WriteByte(' ')
				space = true
			}
		case r == ',' || r == '.' || r == '_' || r == '[' || r == ']' || r == '(' || r == ')' || unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			space = false
		}
	}
	return strings.TrimSpace(b.String())
}

func formatContractSig(params []string, tail string) string {
	sig := "(" + strings.Join(params, ", ") + ")"
	if _, ret, ok := strings.Cut(tail, "->"); ok {
		if r := cleanSigType(ret); r != "" {
			sig += " : " + r
		}
	}
	if len(sig) > 96 {
		sig = sig[:96]
	}
	return sig
}
