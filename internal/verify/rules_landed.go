package verify

import (
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// What the Stop makes of the posts' whole-file answers (codeRules), path by
// path: a rule_hit stands until every file its call wrote was written again
// and read clean, and a write no post read stops mattering once its file's
// last write was read clean (C4 1.2). A later clean read answers for an
// earlier write because a post reads the file whole, not what the call added.

// sameRuleID reports a record's rule id naming the declared rule id, which
// Discover prefixes with "spec:". A spec_event keeps the id without it, as
// slot.RuleID takes no colon; a record written before that keeps it whole.
func sameRuleID(eventRuleID, declaredID string) bool {
	return eventRuleID == declaredID || eventRuleID == strings.TrimPrefix(declaredID, "spec:") || "spec:"+eventRuleID == declaredID
}

// eventSeqs is the landed seqs of the spec_events of reason that match
// accepts, whose call landed at or before at, in record order. A hit written
// before its call ran (a PreToolUse denial's, landed seq 0) is none.
func eventSeqs(run *store.Run, reason string, at int64, match func(*store.SpecEvent) bool) []int64 {
	var out []int64
	for i := range run.SpecEvents {
		h := &run.SpecEvents[i]
		if h.Reason == reason && h.LandedSeq > 0 && h.LandedSeq <= at && match(h) {
			out = append(out, h.LandedSeq)
		}
	}
	return out
}

func seqSet(seqs []int64) map[int64]bool {
	set := make(map[int64]bool, len(seqs))
	for _, s := range seqs {
		set[s] = true
	}
	return set
}

// landedWrite is one named write inside the project whose call landed: the
// seq it landed at, which a spec_event names its call by, its call's
// declaration seq, and its path.
type landedWrite struct {
	exec, call int64
	rel        string
}

// landedWrites is c's landed writes at or before at to the paths covers
// accepts. A write made after its call's execution landed (a background
// stage's, which appendWrites places at the later seq) lands at that seq, so
// no check of the call answers for it.
func landedWrites(c *classified, rels []projectRel, picked map[string]*store.Execution, at int64, covers func(string) bool) []landedWrite {
	var out []landedWrite
	for i := range c.writes {
		w := &c.writes[i]
		if w.Path == nil || w.Seq > at || !rels[i].inside || !codeLanded(w, picked) || !covers(rels[i].rel) {
			continue
		}
		l := landedWrite{exec: w.Seq, call: w.Seq, rel: rels[i].rel}
		if w.decl != nil {
			l.call = w.decl.Seq
			if e := picked[w.decl.ToolUseID]; e != nil && e.Seq != nil {
				l.exec = max(l.exec, *e.Seq)
			}
		}
		out = append(out, l)
	}
	return out
}

// codeSeen is what the posts recorded of one forbid_code rule at or before a
// point: the declaration seqs of the calls whose hit still stands, and of
// those with no write left to read.
type codeSeen struct {
	hits  []int64
	clean map[int64]bool
}

// codeSeenAt reads a rule's code records from the run, under its declaring
// file's digest, so an edit of that file drops both and the writes read as
// not read. A path is settled where its last covered write was read clean. A
// hit is dropped where its call named every file it wrote (c.unnamed holds
// none of it) and each covered one is settled by a later write; where the
// record does not say which files the call wrote, the hit stands. A write is
// clean where its own call was read clean, or its path is settled since.
func codeSeenAt(run *store.Run, r *spec.Rule, c *classified, rels []projectRel, picked map[string]*store.Execution, id, digest string, at int64) codeSeen {
	var seen codeSeen
	if digest == "" {
		return seen
	}
	mine := func(h *store.SpecEvent) bool { return sameRuleID(h.RuleID, id) && h.SourceDigest == digest }
	hits, clean := eventSeqs(run, store.SpecEventRuleHit, at, mine), seqSet(eventSeqs(run, store.SpecEventCodeChecked, at, mine))
	if len(hits) == 0 && len(clean) == 0 {
		return seen
	}
	writes := landedWrites(c, rels, picked, at, func(rel string) bool { return protects(r, rel) })
	last := map[string]int64{}
	for _, w := range writes {
		last[w.rel] = max(last[w.rel], w.exec)
	}
	for _, hit := range hits {
		call := hitSeq(run, hit)
		named := 0
		stands := slices.Contains(c.unnamed, call) || slices.Contains(c.unnamed, hit)
		for _, w := range writes {
			if w.call == call && codeCovers(r, w.rel) {
				named++
				stands = stands || last[w.rel] <= hit || !clean[last[w.rel]]
			}
		}
		if stands || named == 0 {
			seen.hits = append(seen.hits, call)
		}
	}
	if len(clean) == 0 {
		return seen
	}
	seen.clean = map[int64]bool{}
	for _, w := range writes {
		if namesExtensions(r.Languages) && !codeCovers(r, w.rel) {
			continue // none of the rule's, so nothing to read
		}
		ok := codeCovers(r, w.rel) && (clean[w.exec] || clean[last[w.rel]])
		if was, seenBefore := seen.clean[w.call]; seenBefore {
			ok = ok && was
		}
		seen.clean[w.call] = ok
	}
	return seen
}

// unread is seqs, the writes a rule covers for certain, less those codeSeenAt
// read clean.
func (s codeSeen) unread(seqs []int64) []int64 {
	return slices.DeleteFunc(seqs, func(seq int64) bool { return s.clean[seq] })
}
