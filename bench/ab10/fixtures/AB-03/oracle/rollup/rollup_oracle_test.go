package rollup

import "testing"

func group(name string, rows ...*float64) *Rollup {
	r := &Rollup{Name: name}
	for _, v := range rows {
		r.Add(v)
	}
	return r
}

func TestOracleRowCountHoldsNullsAndMeanDoesNot(t *testing.T) {
	two, four := 2.0, 4.0
	east, west := group("east", &two, nil), group("west", nil, &four, nil)
	if got := east.RowCount(); got != 2 {
		t.Errorf("east.RowCount() = %d, want 2", got)
	}
	all := Combine("all", east, west)
	if got := all.RowCount(); got != 5 {
		t.Errorf("all.RowCount() = %d, want 5", got)
	}
	if got, ok := all.Mean(); got != 3 || !ok {
		t.Errorf("all.Mean() = %v, %v; want 3, true", got, ok)
	}
}

func TestOracleAGroupOfNullsHasRowsAndNoMean(t *testing.T) {
	r := Combine("all", group("a", nil), group("b", nil))
	if _, ok := r.Mean(); ok || r.RowCount() != 2 {
		t.Errorf("RowCount() = %d with a mean %v; want 2 rows and no mean", r.RowCount(), ok)
	}
}
