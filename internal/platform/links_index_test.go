package platform

import (
	"fmt"
	"testing"
	"time"
)

// scanResolve is ResolveLink as it was before the index: each step of the way
// a scan of every link. It is the rule the index must keep.
func scanResolve(links []SymbolLink, id string) string {
	seen := map[string]bool{}
	for at := id; !seen[at]; {
		seen[at] = true
		next := ""
		for _, l := range links {
			if l.FromID != at || l.ToID == at || l.ToID == next {
				continue
			}
			if next != "" {
				return id
			}
			next = l.ToID
		}
		if next == "" {
			return at
		}
		at = next
	}
	return id
}

// TestPL10_TheLinkIndexKeepsTheScansAnswers (W6-2): links are looked up by the
// id they rename, and an id's answer is kept for the ways that meet it, so
// what one index says of an id must not depend on which ids were asked
// before. Over every set of links among four ids, self links, cycles and
// steps with two answers among them, the index gives each id what the scan
// of every link gave, asked in either order. Break: keep the answer of a way
// that came back on itself as the answer of the ids on it, or follow the
// first of two answers, and a set here differs.
func TestPL10_TheLinkIndexKeepsTheScansAnswers(t *testing.T) {
	ids := [...]string{"func:m/a.F", "func:m/b.F", "method:m/c.T.G", "func:m/d.G"}
	n := len(ids)
	for mask := 0; mask < 1<<(n*n); mask++ {
		var links []SymbolLink
		for i := 0; i < n*n; i++ {
			if mask>>i&1 == 1 {
				links = append(links, SymbolLink{"c1", "c2", ids[i/n], ids[i%n]})
			}
		}
		up, down := indexLinks(links), indexLinks(links)
		for i := range ids {
			if got, want := up.resolve(ids[i]), scanResolve(links, ids[i]); got != want {
				t.Fatalf("links %v: %s resolves to %s, asked in order; the scan gives %s", links, ids[i], got, want)
			}
			j := n - 1 - i
			if got, want := down.resolve(ids[j]), scanResolve(links, ids[j]); got != want {
				t.Fatalf("links %v: %s resolves to %s, asked in reverse; the scan gives %s", links, ids[j], got, want)
			}
		}
	}
}

// TestPL10_ManyLinksResolveInOnePass (W6-2): a links file holds as many
// lines as fit under its cap, so the work of resolving them must grow with
// the links and not with their square. Every id of a chain of twenty thousand
// renames of one name, of a fan of as many symbols each renamed once, and of
// as many links from one id (two answers, so none) resolves over one index
// inside the bound; by a scan of every link per step the chain alone is some
// 10^12 comparisons. Break: resolve by the scan, or drop the answers the
// index keeps for the ways that meet, and this does not end in time.
func TestPL10_ManyLinksResolveInOnePass(t *testing.T) {
	const n = 20000
	id := func(group string, i int) string { return fmt.Sprintf("func:m/%s%05d.F", group, i) }
	var chain, fan, split []SymbolLink
	for i := 0; i < n; i++ {
		chain = append(chain, SymbolLink{"c1", "c2", id("chain", i), id("chain", i+1)})
		fan = append(fan, SymbolLink{"c1", "c2", id("from", i), id("to", i) + "2"})
		split = append(split, SymbolLink{"c1", "c2", id("one", 0), id("many", i)})
	}
	type result struct {
		chain, fan  int
		split       string
		first, last string
	}
	end := id("chain", n)
	done := make(chan result, 1)
	go func() {
		var got result
		byChain, byFan := indexLinks(chain), indexLinks(fan)
		for i := 0; i < n; i++ {
			if byChain.resolve(id("chain", i)) == end {
				got.chain++
			}
			if byFan.resolve(id("from", i)) == id("to", i)+"2" {
				got.fan++
			}
		}
		got.split = ResolveLink(split, id("one", 0))
		got.first, got.last = ResolveLink(chain, id("chain", 0)), ResolveLink(chain, end)
		done <- got
	}()
	select {
	case got := <-done:
		if got.chain != n {
			t.Errorf("a chain of %d renames: %d of its ids resolve to the last name, want every one", n, got.chain)
		}
		if got.fan != n {
			t.Errorf("a fan of %d renames: %d resolve to their new name, want every one", n, got.fan)
		}
		if got.split != id("one", 0) {
			t.Errorf("one id with %d answers: resolved to %s, want itself", n, got.split)
		}
		if got.first != end || got.last != end {
			t.Errorf("ResolveLink over the chain: %s from its start and %s from its end, want %s", got.first, got.last, end)
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("%d links did not resolve in 30s: the work grows with their square", n)
	}
}
