// Package agg holds the state that every aggregate shares.
package agg

// Aggregator is what the planner drives. A nil value is a SQL NULL.
type Aggregator interface {
	Add(v *float64)
	Mean() (float64, bool)
}

// Base is embedded by every aggregate.
type Base struct {
	Count int
	Sum   float64
}

// Add takes one row's value.
func (b *Base) Add(v *float64) {
	b.Count++
	if v != nil {
		b.Sum += *v
	}
}

// Merge takes the rows another Base has taken.
func (b *Base) Merge(o Base) {
	b.Count += o.Count
	b.Sum += o.Sum
}

// Mean is AVG(v), and false where there is no value to average.
func (b *Base) Mean() (float64, bool) {
	if b.Count == 0 {
		return 0, false
	}
	return b.Sum / float64(b.Count), true
}
