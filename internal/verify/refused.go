package verify

import (
	"cmp"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// refusedSHA is the sha, by its address, of a write whose call the hook itself
// refused before it ran (refusedCalls): it changed no file, so its path is no
// part of a run's tree by it. It is never read, as unrunSHA is not.
var refusedSHA string

// refusedCalls is the ids of the calls the hook refused before they ran, nil
// where the record names none. A pretool_denied names its call, each for its own
// id where no execution of it is in picked. A refusal written before that kind is
// read by position (refusedByPosition), and a run that an upgrade fell in the
// middle of holds both, so both are asked. A refusal read both ways is one: the
// position names a call only where no other can be meant.
func refusedCalls(run *store.Run, picked map[string]*store.Execution) map[string]bool {
	var refused map[string]bool
	for i := range run.PretoolDenied {
		id := run.PretoolDenied[i].ToolUseID
		if id == "" || picked[id] != nil {
			continue
		}
		if refused == nil {
			refused = make(map[string]bool, len(run.PretoolDenied))
		}
		refused[id] = true
	}
	refused = refusedByPosition(run, picked, refused)
	if len(refused) == 0 {
		return nil
	}
	return refused
}

// refusedByPosition is the calls the refusals' rule_hits name. A
// refusal's rule_hit names no call: it is
// at PreToolUse with no landed seq, and the hook that wrote it had just written
// its call's declaration and then its terminal. So it is the refusal of the
// last call declared before it, where that call's terminal is the last one
// before it too and no execution of the call is in picked. Hooks at once may
// interleave their records: where any call declared before that one never ran
// either, and no refusal is its own, either may be the one refused and neither
// is named, whatever ran between them. A call not named stays one that never
// ran and nothing says why (unrunSHA), which reads unknown.
func refusedByPosition(run *store.Run, picked map[string]*store.Execution, refused map[string]bool) map[string]bool {
	var hits []*store.SpecEvent
	for i := range run.SpecEvents {
		h := &run.SpecEvents[i]
		if h.Reason == store.SpecEventRuleHit && h.Event == string(steer.EventPreToolUse) && h.LandedSeq == 0 && h.Seq != nil {
			hits = append(hits, h)
		}
	}
	if len(hits) == 0 {
		return refused
	}
	slices.SortFunc(hits, func(a, b *store.SpecEvent) int { return cmp.Compare(*a.Seq, *b.Seq) })
	if len(run.PretoolDenied) > 0 {
		var pds []*store.PretoolDenied
		for i := range run.PretoolDenied {
			if run.PretoolDenied[i].Seq != nil {
				pds = append(pds, &run.PretoolDenied[i])
			}
		}
		slices.SortFunc(pds, func(a, b *store.PretoolDenied) int { return cmp.Compare(*a.Seq, *b.Seq) })
		for _, pd := range pds {
			for j := len(hits) - 1; j >= 0; j-- {
				h := hits[j]
				if *h.Seq < *pd.Seq &&
					(pd.RuleID == "" || h.RuleID == "" || pd.RuleID == h.RuleID) &&
					(pd.SourceDigest == "" || h.SourceDigest == "" || pd.SourceDigest == h.SourceDigest) {
					hits = slices.Delete(hits, j, j+1)
					break
				}
			}
		}
		if len(hits) == 0 {
			return refused
		}
	}
	if refused == nil {
		refused = make(map[string]bool, len(hits))
	}
	open := func(d *store.Declaration) bool { return picked[d.ToolUseID] == nil && !refused[d.ToolUseID] }
	openBefore := func(seq int64) bool {
		for i := range run.Declarations {
			if d := &run.Declarations[i]; d.Seq < seq && open(d) {
				return true
			}
		}
		return false
	}
	for _, h := range hits {
		at := *h.Seq
		d := declaredBefore(run, at)
		if d == nil || !open(d) || terminalBefore(run, at) != d.ToolUseID || openBefore(d.Seq) {
			continue
		}
		refused[d.ToolUseID] = true
	}
	return refused
}

// declaredBefore is run's last declaration below seq, nil for none.
func declaredBefore(run *store.Run, seq int64) *store.Declaration {
	var last *store.Declaration
	for i := range run.Declarations {
		if d := &run.Declarations[i]; d.Seq < seq && (last == nil || d.Seq > last.Seq) {
			last = d
		}
	}
	return last
}

// terminalBefore is the id of the call run's last ordered terminal below seq
// closes, "" for none.
func terminalBefore(run *store.Run, seq int64) string {
	id, last := "", int64(-1)
	for i := range run.Terminals {
		if t := &run.Terminals[i]; t.Seq != nil && *t.Seq < seq && *t.Seq > last {
			id, last = t.ToolUseID, *t.Seq
		}
	}
	return id
}
