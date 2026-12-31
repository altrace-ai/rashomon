package render

// The blast-delta note: at an edit to a symbol, the files outside its own that
// the repository graph shows depending on it, and the test files associated
// with it. A row for each half alone states only what the graph holds. The
// record row holds counts only, so the steer line carries no name.

import (
	"reflect"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// BlastDeltaBinding is the note with both halves: the dependent sites and the
// associated test files.
type BlastDeltaBinding struct {
	Symbol slot.Ident    `slot:"symbol"`
	File   slot.Path     `slot:"file"`
	Sites  slot.SiteList `slot:"sites"`
	Tests  slot.PathSet  `slot:"tests"`
}

// BlastDeltaProdOnlyBinding is the note where the graph names no test file.
type BlastDeltaProdOnlyBinding struct {
	Symbol slot.Ident    `slot:"symbol"`
	File   slot.Path     `slot:"file"`
	Sites  slot.SiteList `slot:"sites"`
}

// BlastDeltaTestsOnlyBinding is the note where the graph names no dependent
// site outside the file.
type BlastDeltaTestsOnlyBinding struct {
	Symbol slot.Ident   `slot:"symbol"`
	File   slot.Path    `slot:"file"`
	Tests  slot.PathSet `slot:"tests"`
}

// BlastDeltaRecordBinding is the note's record form: the two counts.
type BlastDeltaRecordBinding struct {
	Prod  slot.Count `slot:"prod"`
	Tests slot.Count `slot:"tests"`
}

// templatesBlastDelta is the blast-delta note's rows. Each states what the
// graph holds, never an order (STR-14).
func templatesBlastDelta() map[templateKey]template {
	return map[templateKey]template{
		{pattern.BlastRadius, reflect.TypeOf(BlastDeltaBinding{})}: {
			id:     "blast-delta/v1",
			format: "rashomon record: symbol {symbol} in {file} has cross-file dependents at {sites}; associated test files: {tests}.",
		},
		{pattern.BlastRadius, reflect.TypeOf(BlastDeltaProdOnlyBinding{})}: {
			id:     "blast-delta-prod/v1",
			format: "rashomon record: symbol {symbol} in {file} has cross-file dependents at {sites}.",
		},
		{pattern.BlastRadius, reflect.TypeOf(BlastDeltaTestsOnlyBinding{})}: {
			id:     "blast-delta-tests/v1",
			format: "rashomon record: symbol {symbol} in {file} is covered by associated test files: {tests}.",
		},
		{pattern.BlastRadius, reflect.TypeOf(BlastDeltaRecordBinding{})}: {
			id: "blast-delta-record/v1",
			format: "rashomon record: the repository graph names {prod} cross-file dependent sites and {tests} associated test files " +
				"for the touched symbol.",
		},
	}
}
