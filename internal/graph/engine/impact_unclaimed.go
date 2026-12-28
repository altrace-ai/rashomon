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
// order: one that builds into one program with n's language
// (lang.PeerUnclaimedExts), for a call or a reference. A need of every
// language, as a contract's is, has none.
func unclaimedGaps(h graph.Header, n need) []Gap {
	if len(h.Unclaimed) == 0 || n.lang == "" {
		return nil
	}
	if n.pred != graph.Calls && n.pred != graph.MayCall && n.pred != graph.References {
		return nil
	}
	peers := lang.PeerUnclaimedExts(n.lang)
	var out []Gap
	for _, u := range h.Unclaimed {
		if u.Files > 0 && slices.Contains(peers, u.Ext) {
			out = append(out, Gap{Pred: n.pred, Why: Unclaimed, Files: u.Files, Named: []string{u.Ext}})
		}
	}
	return out
}
