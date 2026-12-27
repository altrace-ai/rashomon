package render

// The rows about what the transcript's tail says of a check: a line an edit
// wrote that is a shortened copy of a printed line. Each states what was read,
// never an order (STR-14). The steer log keeps a form that names no file.

import (
	"reflect"

	"github.com/altrace-ai/rashomon/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/internal/steer/render/slot"
)

// NearCopyAddedBinding is a line an edit added to Path that is the first Kept
// characters of a line of Whole characters printed at call Seq, where the
// payload shows the file before and after the edit.
type NearCopyAddedBinding struct {
	Path  slot.Path  `slot:"path"`
	Kept  slot.Count `slot:"kept"`
	Whole slot.Count `slot:"whole"`
	Seq   slot.Count `slot:"seq"`
}

// NearCopyWrittenBinding is NearCopyAddedBinding where the payload shows only
// what was written: the line is not said to be added, nor the file to hold no
// line equal to the printed one.
type NearCopyWrittenBinding NearCopyAddedBinding

// NearCopyRecordBinding is both with no path: the record form.
type NearCopyRecordBinding struct {
	Kept  slot.Count `slot:"kept"`
	Whole slot.Count `slot:"whole"`
	Seq   slot.Count `slot:"seq"`
}

const nearCopyOf = " the first {kept} characters of a {whole}-character line printed at call {seq}"

// templatesTrail is templatesChecks' rows about the transcript's tail.
func templatesTrail() map[templateKey]template {
	rows := map[templateKey]template{}
	row := func(id pattern.ID, binding any, name, format string) {
		rows[templateKey{id, reflect.TypeOf(binding)}] = template{id: name, format: format}
	}
	fact := pattern.DeclaredFact
	row(fact, NearCopyAddedBinding{}, "near-copy-added/v1",
		"rashomon record: a line added to {path} is"+nearCopyOf+"; no line of the file equals the whole line.")
	row(fact, NearCopyWrittenBinding{}, "near-copy-written/v1", "rashomon record: a line written to {path} is"+nearCopyOf+".")
	row(fact, NearCopyRecordBinding{}, "near-copy-record/v1", "rashomon record: a line of an edited file is"+nearCopyOf+".")
	return rows
}
