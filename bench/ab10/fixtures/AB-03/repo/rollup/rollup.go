// Package rollup combines the aggregates of groups into those of their parent.
package rollup

import "example.com/aggregates/internal/agg"

// Rollup is one group's aggregate.
type Rollup struct {
	agg.Base
	Name string
}

var _ agg.Aggregator = (*Rollup)(nil)

// Combine is the parent of parts.
func Combine(name string, parts ...*Rollup) *Rollup {
	parent := &Rollup{Name: name}
	for _, p := range parts {
		parent.Merge(p.Base)
	}
	return parent
}

// RowCount is COUNT(*): every row of the group, whatever its value.
func (r *Rollup) RowCount() int { return r.Count }
