package engine

import (
	"maps"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
)

// Diff is what changed for a set of files between Base and Rev: Files are
// the files' ids and Touched the units that contain them; Decls are the
// records present at Rev and absent at Base, Removed the reverse, both
// decided by identity alone (a node's id, an edge's key), so a record
// changed in place is in neither (P2 ruling 3: the index and an overlay
// spell one declaration differently). Base is the revision DiffOf read
// against, for the detectors that compare a record with its base version;
// a Diff built by hand leaves it zero, which admits no record, so they
// compare nothing.
type Diff struct {
	Rev     graph.Rev
	Base    graph.Rev
	Touched []graph.ID
	Files   []graph.ID
	Decls   []graph.Record
	Removed []graph.Record
}

// DiffOf is the diff of files between base and cur. A file's records are
// its outgoing edges and the symbols it declares with theirs, read at each
// revision and compared by identity. Files is the input sorted and unique;
// Touched is the units that contain the files through Contains at cur, or
// at base for a file gone at cur; Decls and Removed are sorted by
// identity.
func DiffOf(g Reader, base, cur graph.Rev, files []graph.ID) Diff {
	fs := slices.Compact(slices.Sorted(slices.Values(files)))
	at, was := recordsAt(g, cur, fs), recordsAt(g, base, fs)
	units := map[graph.ID]bool{}
	for _, f := range fs {
		in := g.In(f, cur, graph.Contains)
		if len(in) == 0 {
			in = g.In(f, base, graph.Contains)
		}
		for _, e := range in {
			units[e.Src] = true
		}
	}
	return Diff{Rev: cur, Base: base, Files: fs, Touched: slices.Sorted(maps.Keys(units)),
		Decls: onlyIn(at, was), Removed: onlyIn(was, at)}
}

// recordsAt is the files' records at rev keyed by identity: "n" and the id
// for a node, "e" and the key for an edge.
func recordsAt(g Reader, rev graph.Rev, files []graph.ID) map[string]graph.Record {
	out := map[string]graph.Record{}
	edge := func(e graph.Edge) { out["e\x00"+e.Key()] = graph.Record{Edge: &e} }
	for _, f := range files {
		for _, e := range g.Out(f, rev) {
			edge(e)
			if e.Pred != graph.Declares {
				continue
			}
			if n, ok := g.Node(e.Dst, rev); ok {
				out["n\x00"+string(n.ID)] = graph.Record{Node: &n}
				for _, se := range g.Out(n.ID, rev) {
					edge(se)
				}
			}
		}
	}
	return out
}

// onlyIn is a's records whose identity b lacks, in identity order.
func onlyIn(a, b map[string]graph.Record) []graph.Record {
	var out []graph.Record
	for _, k := range slices.Sorted(maps.Keys(a)) {
		if _, ok := b[k]; !ok {
			out = append(out, a[k])
		}
	}
	return out
}

// SpecRulesFor is the rules a check over the index reads: the spec's boundary,
// protect_path and decision rules from a source whose trust spec.RuleTrust
// keeps (an untrusted repository's rule is withheld; a source out of the spec's
// range is untrusted rather than a panic). AppliesTo is resolved at rev: a
// global id of the repository rid keeps its local id when the node exists at
// rev (R9: the engine compares AppliesTo raw, so a rule in the documented
// global form would never fire unlocalised); a global id of another repository
// and an absent node are dropped, never matched by name (graph/global.go); a
// local-form id passes through unchanged. Each rule is a copy, so sp is not
// changed. Pure: the caller reads the spec (hook.DiscoverSpec). The plan check
// (cmd/rashomon/plan.go), the steer of W-M2.4 and the J3 judge all take their
// rules from this one function.
func SpecRulesFor(sp *spec.Compiled, g Reader, rid string, rev graph.Rev) []spec.Rule {
	if sp == nil {
		return nil
	}
	var out []spec.Rule
	for _, d := range sp.Rules {
		k := spec.RuleKind(d.Rule.Kind)
		if k != spec.Boundary && k != spec.ProtectPath && k != spec.Decision {
			continue
		}
		if d.Source == spec.SourceImplied || d.Source >= 0 && d.Source < len(sp.Sources) && spec.RuleTrust(sp.TrustOf(d.Source)) {
			out = append(out, resolved(d.Rule, g, rid, rev))
		}
	}
	return out
}

// resolved is a copy of r with AppliesTo resolved, as SpecRulesFor states.
func resolved(r spec.Rule, g Reader, rid string, rev graph.Rev) spec.Rule {
	ids := r.AppliesTo
	r.From, r.To, r.AppliesTo = slices.Clone(r.From), slices.Clone(r.To), nil
	r.Paths, r.ExcludePaths = slices.Clone(r.Paths), slices.Clone(r.ExcludePaths)
	for _, a := range ids {
		repo, local, ok := graph.SplitGlobal(graph.ID(a))
		if !ok {
			r.AppliesTo = append(r.AppliesTo, a)
			continue
		}
		if repo != rid {
			continue
		}
		if _, held := g.Node(local, rev); held {
			r.AppliesTo = append(r.AppliesTo, string(local))
		}
	}
	return r
}

// underPaths is whether a pattern of r.Paths matches rel, a project-relative
// path, and no pattern of r.ExcludePaths does (case-exact: spec.MatchExclude).
func underPaths(r spec.Rule, rel string) bool {
	return slices.ContainsFunc(r.Paths, func(p string) bool { return spec.MatchPath(p, rel) }) && !slices.ContainsFunc(r.ExcludePaths, func(p string) bool { return spec.MatchExclude(p, rel) })
}

// SHIM-DELETE-AT-LANE6: cross-lane forwarding shims for Lanes 1/4/6 callers.
type Rule = spec.Rule

func RuleTrust(t spec.Trust) bool { return spec.RuleTrust(t) }

func RulesFor(sp *spec.Compiled, rows []knowledge.Row, g Reader, rid string, rev graph.Rev) []spec.Rule {
	out := SpecRulesFor(sp, g, rid, rev)
	rs, _ := knowledge.Rules(rows)
	for _, r := range rs {
		if !slices.ContainsFunc(out, func(x spec.Rule) bool { return x.ID == r.ID }) {
			out = append(out, resolved(r, g, rid, rev))
		}
	}
	return out
}
