package treesit

// maxCppAsymConds bounds the conditionals of one file whose branches leave its
// brackets apart. Past it the file is left as it is, and refused where its
// brackets do not pair.
const maxCppAsymConds = 512

// cppBlankNode is what a choice of branches blanks: its own spans and those of
// the two choices it joins. It is never changed once made, so choices share
// what they have in common and joining two costs the same however much each
// blanks. nil blanks nothing.
type cppBlankNode struct {
	spans       []cppSpan
	left, right *cppBlankNode
}

func blankCpp(spans ...cppSpan) *cppBlankNode {
	if len(spans) == 0 {
		return nil
	}
	return &cppBlankNode{spans: spans}
}

func joinBlanksCpp(a, b *cppBlankNode) *cppBlankNode {
	switch {
	case a == nil:
		return b
	case b == nil:
		return a
	}
	return &cppBlankNode{left: a, right: b}
}

// collect is every span under n, each read once.
func (n *cppBlankNode) collect() []cppSpan {
	var all []cppSpan
	for todo := []*cppBlankNode{n}; len(todo) > 0; {
		at := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if at != nil {
			all = append(all, at.spans...)
			todo = append(todo, at.right, at.left)
		}
	}
	return all
}

// othersCpp is, for each branch, what choosing it blanks: every directive line
// and every other branch. The branches before one and those after it are each
// one node more than their neighbour's, so the whole costs a node a branch.
func othersCpp(n cppCondNode) []*cppBlankNode {
	span := func(b cppCondBranch) *cppBlankNode {
		if !b.real || b.span.to <= b.span.from {
			return nil
		}
		return blankCpp(b.span)
	}
	out := make([]*cppBlankNode, len(n.branches))
	before := blankCpp(n.dirs...)
	for i, b := range n.branches {
		out[i] = before
		before = joinBlanksCpp(before, span(b))
	}
	var after *cppBlankNode
	for i := len(n.branches) - 1; i >= 0; i-- {
		out[i] = joinBlanksCpp(out[i], after)
		after = joinBlanksCpp(span(n.branches[i]), after)
	}
	return out
}

type cppBranchOpt struct {
	delta  cppDelta
	score  int
	blanks *cppBlankNode
}

// asymCondsCpp counts the conditionals among items, and in their live
// branches, that are not symmetric.
func asymCondsCpp(items []cppCondNode) int {
	n := 0
	for _, it := range items {
		if !it.isCond || isSymmetricCond(it) {
			continue
		}
		n++
		for _, b := range it.branches {
			if !b.dead {
				n += asymCondsCpp(b.items)
			}
		}
	}
	return n
}

func isSymmetricCond(n cppCondNode) bool {
	if !n.isCond {
		return true
	}
	for _, b := range n.branches {
		if b.dead {
			continue
		}
		for _, sub := range b.items {
			if sub.isCond && !isSymmetricCond(sub) || !sub.isCond && !sub.delta.zero() {
				return false
			}
		}
	}
	return true
}

func optionsOfCond(n cppCondNode) []cppBranchOpt {
	if isSymmetricCond(n) {
		return []cppBranchOpt{{}}
	}
	type key struct{ b, p, k, mb, mp, mk int }
	best := map[key]cppBranchOpt{}
	var order []key
	others := othersCpp(n)
	for idx, br := range n.branches {
		if br.dead {
			continue
		}
		subOpts := optionsOfSeq(br.items)
		baseScore := 0
		if br.real {
			baseScore = 10
			if idx == 0 {
				baseScore = 11
			}
		}
		for _, so := range subOpts {
			k := key{so.delta.brace, so.delta.paren, so.delta.brack, so.delta.minBrace, so.delta.minParen, so.delta.minBrack}
			cand := cppBranchOpt{
				delta:  so.delta,
				score:  baseScore + so.score,
				blanks: joinBlanksCpp(others[idx], so.blanks),
			}
			if prev, exists := best[k]; !exists {
				best[k] = cand
				order = append(order, k)
			} else if cand.score > prev.score {
				best[k] = cand
			}
		}
	}
	out := make([]cppBranchOpt, 0, min(len(order), 8))
	for _, k := range order {
		out = append(out, best[k])
		if len(out) == 8 {
			break
		}
	}
	return out
}

func combineCppDelta(a, b cppDelta) cppDelta {
	return cppDelta{
		brace:    a.brace + b.brace,
		paren:    a.paren + b.paren,
		brack:    a.brack + b.brack,
		minBrace: min(a.minBrace, a.brace+b.minBrace),
		minParen: min(a.minParen, a.paren+b.minParen),
		minBrack: min(a.minBrack, a.brack+b.minBrack),
	}
}

func optionsOfSeq(items []cppCondNode) []cppBranchOpt {
	cur := []cppBranchOpt{{}}
	type key struct{ b, p, k, mb, mp, mk int }
	for _, it := range items {
		var step []cppBranchOpt
		if !it.isCond {
			step = []cppBranchOpt{{delta: it.delta}}
		} else {
			step = optionsOfCond(it)
		}
		if len(step) == 0 {
			return nil
		}
		nextMap := map[key]cppBranchOpt{}
		var order []key
		for _, c := range cur {
			for _, s := range step {
				d := combineCppDelta(c.delta, s.delta)
				if d.brace > maxCppBracketCap || d.brace < -maxCppBracketCap ||
					d.paren > maxCppBracketCap || d.paren < -maxCppBracketCap ||
					d.brack > maxCppBracketCap || d.brack < -maxCppBracketCap {
					continue
				}
				k := key{d.brace, d.paren, d.brack, d.minBrace, d.minParen, d.minBrack}
				cand := cppBranchOpt{
					delta:  d,
					score:  c.score + s.score,
					blanks: joinBlanksCpp(c.blanks, s.blanks),
				}
				if prev, ok := nextMap[k]; !ok {
					nextMap[k] = cand
					order = append(order, k)
				} else if cand.score > prev.score {
					nextMap[k] = cand
				}
			}
		}
		cur = cur[:0]
		for _, k := range order {
			cur = append(cur, nextMap[k])
			if len(cur) == 12 {
				break
			}
		}
		if len(cur) == 0 {
			return nil
		}
	}
	return cur
}

type cppDPState struct{ b, p, k int16 }

type cppBack struct {
	prev   cppDPState
	blanks *cppBlankNode
}

func solveCppCondSeq(items []cppCondNode) ([]cppSpan, bool, bool) {
	if asymCondsCpp(items) > maxCppAsymConds {
		return nil, false, false
	}
	var steps [][]cppBranchOpt
	hasAsym := false
	for _, it := range items {
		if !it.isCond {
			steps = append(steps, []cppBranchOpt{{delta: it.delta}})
			continue
		}
		if isSymmetricCond(it) {
			continue
		}
		hasAsym = true
		opts := optionsOfCond(it)
		if len(opts) == 0 {
			return nil, false, false
		}
		steps = append(steps, opts)
	}
	if !hasAsym {
		return nil, false, false
	}
	cur := map[cppDPState]int{{0, 0, 0}: 0}
	curOrder := []cppDPState{{0, 0, 0}}
	trace := make([]map[cppDPState]cppBack, len(steps))
	for idx, opts := range steps {
		next := map[cppDPState]int{}
		var nextOrder []cppDPState
		back := map[cppDPState]cppBack{}
		for _, st := range curOrder {
			sc := cur[st]
			for _, o := range opts {
				if int(st.b)+o.delta.minBrace < 0 || int(st.p)+o.delta.minParen < 0 || int(st.k)+o.delta.minBrack < 0 {
					continue
				}
				nb, np, nk := int(st.b)+o.delta.brace, int(st.p)+o.delta.paren, int(st.k)+o.delta.brack
				if nb < 0 || np < 0 || nk < 0 || nb > maxCppBracketCap || np > maxCppBracketCap || nk > maxCppBracketCap {
					continue
				}
				nst := cppDPState{int16(nb), int16(np), int16(nk)}
				nsc := sc + o.score
				if prevSc, exists := next[nst]; !exists || nsc > prevSc {
					if !exists {
						if len(next) >= maxCppDPStates {
							continue
						}
						nextOrder = append(nextOrder, nst)
					}
					next[nst] = nsc
					back[nst] = cppBack{prev: st, blanks: o.blanks}
				}
			}
		}
		if len(next) == 0 {
			return nil, false, false
		}
		cur, curOrder = next, nextOrder
		trace[idx] = back
	}
	zero := cppDPState{0, 0, 0}
	if _, ok := cur[zero]; !ok {
		return nil, false, false
	}
	var chosen *cppBlankNode
	st := zero
	for idx := len(steps) - 1; idx >= 0; idx-- {
		b := trace[idx][st]
		chosen = joinBlanksCpp(b.blanks, chosen)
		st = b.prev
	}
	all := chosen.collect()
	return all, len(all) > 0, true
}
