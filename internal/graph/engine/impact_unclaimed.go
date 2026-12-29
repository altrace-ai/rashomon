package engine

import (
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
)

// Unclaimed is the cause of a gap whose files no reader of this build claims:
// Files counts the files of one extension, and Named holds that extension and
// no path.
const Unclaimed Cause = "unclaimed"

// unclaimedGaps is a gap for each extension the header counts unclaimed files
// of (graph.Header.Unclaimed) that can hold a use n names, in the header's
// order. A call or a reference can be in one that builds into one program
// with n's language (lang.PeerUnclaimedExts). A use of a contract or a table,
// a need of every language, can be in any of them.
func unclaimedGaps(h graph.Header, n need) []Gap {
	if len(h.Unclaimed) == 0 {
		return nil
	}
	joint := n.lang == ""
	if joint && !jointPred(n.pred) {
		return nil
	}
	if !joint && n.pred != graph.Calls && n.pred != graph.MayCall && n.pred != graph.References {
		return nil
	}
	peers := lang.PeerUnclaimedExts(n.lang)
	var out []Gap
	for _, u := range h.Unclaimed {
		if u.Files > 0 && (joint || slices.Contains(peers, u.Ext)) {
			out = append(out, Gap{Pred: n.pred, Why: Unclaimed, Files: u.Files, Named: []string{u.Ext}})
		}
	}
	return out
}

// jointPred is whether p joins a file of any language to a contract or a
// table.
func jointPred(p graph.Pred) bool {
	switch p {
	case graph.Consumes, graph.Subscribes, graph.Reads, graph.Writes, graph.Exposes, graph.Publishes, graph.Migrates:
		return true
	}
	return false
}
