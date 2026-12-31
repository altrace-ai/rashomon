package agg

import "testing"

func num(v float64) *float64 { return &v }

func TestMean(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows []*float64
		want float64
		ok   bool
	}{
		{"values", []*float64{num(2), num(4)}, 3, true},
		{"a NULL is not averaged", []*float64{num(2), nil, num(4)}, 3, true},
		{"only NULLs", []*float64{nil, nil}, 0, false},
		{"no rows", nil, 0, false},
	} {
		var b Base
		for _, r := range tc.rows {
			b.Add(r)
		}
		if got, ok := b.Mean(); got != tc.want || ok != tc.ok {
			t.Errorf("%s: Mean() = %v, %v; want %v, %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}
