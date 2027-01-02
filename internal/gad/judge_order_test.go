package gad

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
)

func permutations[T any](in []T) [][]T {
	if len(in) <= 1 {
		return [][]T{slices.Clone(in)}
	}
	var out [][]T
	for i := range in {
		rest := slices.Concat(in[:i], in[i+1:])
		for _, p := range permutations(rest) {
			out = append(out, append([]T{in[i]}, p...))
		}
	}
	return out
}

func TestJudgeOrderInvariantKnowledgeDedupe(t *testing.T) {
	base := know(FollowLeave)
	base.Paths = []string{"a.go"}
	vary := func(f func(*Knowledge)) Knowledge {
		k := base
		k.Paths = slices.Clone(base.Paths)
		f(&k)
		return k
	}
	cases := map[string][]Knowledge{
		"kind":     {base, vary(func(k *Knowledge) { k.Kind = "gate" })},
		"tier":     {base, vary(func(k *Knowledge) { k.Tier = Inferred })},
		"source":   {base, vary(func(k *Knowledge) { k.Source = "another producer" })},
		"rev":      {base, vary(func(k *Knowledge) { k.Rev = "c2" })},
		"claim":    {base, vary(func(k *Knowledge) { k.Claim = "keep it" })},
		"follow":   {base, vary(func(k *Knowledge) { k.Follow = FollowChange })},
		"enforced": {base, vary(func(k *Knowledge) { k.Enforced = true })},
		"paths":    {base, vary(func(k *Knowledge) { k.Paths = []string{"b.go"} })},
		"several": {base,
			vary(func(k *Knowledge) { k.Source = "z" }),
			vary(func(k *Knowledge) { k.Rev = "c9" }),
			vary(func(k *Knowledge) { k.Claim = "c" })},
	}
	for name, known := range cases {
		var want []byte
		reversed := slices.Clone(known)
		slices.Reverse(reversed)
		for _, p := range append(permutations(known), reversed) {
			in := Session{Known: p, Told: []Exposure{told(3)}, Saw: []Observation{saw(5, Broken)}}
			got, err := json.Marshal(Judge(one(in), Options{}))
			if err != nil {
				t.Fatal(err)
			}
			if want == nil {
				want = got
			} else if !bytes.Equal(got, want) {
				t.Errorf("%s: the report depends on row order:\n%s\n%s", name, want, got)
			}
		}
	}
}

// TestJudgeOrderInvariantEqualSeq: lines, acts, cuts and readings that share a
// seq come out the same in any order.
func TestJudgeOrderInvariantEqualSeq(t *testing.T) {
	known := []Knowledge{know(FollowLeave)}
	lines := []Exposure{told(3), with(told(3), func(e *Exposure) { e.Seen = SeenThere }),
		with(told(3), func(e *Exposure) { e.Digest = "e" })}
	acts := []Act{{Seq: 4, Touches: []Touch{{Row: row, How: Wrote}}}, {Seq: 4}}
	losses := []Loss{{Seq: 6, Form: "compact"}, {Seq: 6, Form: "clear"}}
	seen := []Observation{saw(8, Broken), sawWith(saw(8, Broken), func(o *Observation) { o.Subject = "other.go" })}
	var want []byte
	for _, l := range permutations(lines) {
		for _, a := range permutations(acts) {
			for _, c := range permutations(losses) {
				for _, o := range permutations(seen) {
					in := Session{Known: known, Told: l, Acts: a, Losses: c, Saw: o}
					got, err := json.Marshal(Judge(one(in), Options{K: 1}))
					if err != nil {
						t.Fatal(err)
					}
					if want == nil {
						want = got
					} else if !bytes.Equal(got, want) {
						t.Fatalf("the report depends on input order:\n%s\n%s", want, got)
					}
				}
			}
		}
	}
}
