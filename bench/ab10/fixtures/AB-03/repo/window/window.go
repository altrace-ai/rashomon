// Package window aggregates over the last rows of a stream.
package window

import "example.com/aggregates/internal/agg"

// Window is AVG(v) OVER (ROWS size-1 PRECEDING).
type Window struct {
	agg.Base
	size int
	rows []*float64
}

var _ agg.Aggregator = (*Window)(nil)

// New is a window of size rows.
func New(size int) *Window { return &Window{size: size} }

// Add takes one row and lets go of the oldest where the window is full.
func (w *Window) Add(v *float64) {
	w.rows = append(w.rows, v)
	if len(w.rows) > w.size {
		w.rows = w.rows[1:]
	}
	w.Base = agg.Base{}
	for _, r := range w.rows {
		w.Base.Add(r)
	}
}
