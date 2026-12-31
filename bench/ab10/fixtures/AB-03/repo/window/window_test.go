package window

import "testing"

func TestWindowForgetsTheOldestRow(t *testing.T) {
	w := New(2)
	for _, v := range []float64{100, 2, 4} {
		w.Add(&v)
	}
	if got, ok := w.Mean(); got != 3 || !ok {
		t.Errorf("Mean() = %v, %v; want 3, true", got, ok)
	}
}
