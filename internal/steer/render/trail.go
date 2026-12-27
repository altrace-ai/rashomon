package render

// The rows about what the transcript's tail says of a check: a line an edit
// wrote that is a shortened copy of a printed line, a check that keeps failing
// with no pass between, and a CI check read as failing again after a push or
// still failing at a push or a pull request. Each states what was read, never
// an order (STR-14). The steer log keeps a form that names no file and no
// check.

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

// FailedAgainBinding is a script's third or later failure with no pass
// between: the calls it failed at, and, where each holds, the edit made
// twice between them and the shortened copy.
type FailedAgainBinding struct {
	Script slot.Path      `slot:"script"`
	Times  slot.Count     `slot:"times"`
	Calls  slot.Calls     `slot:"calls"`
	Again  slot.SameEdit  `slot:"again"`
	Near   slot.Shortened `slot:"near"`
}

// FailedAgainProgramBinding names the program where the script is not known.
type FailedAgainProgramBinding struct {
	Program slot.Program   `slot:"program"`
	Times   slot.Count     `slot:"times"`
	Calls   slot.Calls     `slot:"calls"`
	Again   slot.SameEdit  `slot:"again"`
	Near    slot.Shortened `slot:"near"`
}

// FailedAgainUnnamedBinding names neither.
type FailedAgainUnnamedBinding struct {
	Times slot.Count     `slot:"times"`
	Calls slot.Calls     `slot:"calls"`
	Again slot.SameEdit  `slot:"again"`
	Near  slot.Shortened `slot:"near"`
}

// CILoopBinding is a CI check read as failing at First and again at Again,
// with a push between. A record's form holds the empty name, here and below.
type CILoopBinding struct {
	Check slot.CheckName `slot:"check"`
	First slot.Count     `slot:"first"`
	Again slot.Count     `slot:"again"`
	Push  slot.PushAt    `slot:"push"`
}

// CILoopUnreadBinding is CILoopBinding where no line between the two reads
// could have read the run's log.
type CILoopUnreadBinding CILoopBinding

// CIAgainBinding is a CI check's third or later failing run since it was last
// read as passing.
type CIAgainBinding struct {
	Check slot.CheckName `slot:"check"`
	Times slot.Count     `slot:"times"`
	Calls slot.Calls     `slot:"calls"`
}

// CIAgainUnreadBinding is CIAgainBinding with no log read between the runs.
type CIAgainUnreadBinding CIAgainBinding

// CIPushBinding is a push with a CI check read as failing, edits since, and
// no log read since.
type CIPushBinding struct {
	Check slot.CheckName `slot:"check"`
	Seq   slot.Count     `slot:"seq"`
}

// CIPullBinding is a pull request with a CI check failing in its newest read.
// Failing is how many checks that read showed failing.
type CIPullBinding struct {
	Check   slot.CheckName `slot:"check"`
	Seq     slot.Count     `slot:"seq"`
	Failing slot.Count     `slot:"failing"`
}

const (
	nearCopyOf  = " the first {kept} characters of a {whole}-character line printed at call {seq}"
	failedAgain = " has failed {times} times with no passing run between them, at calls {calls}; " +
		"a file was written before each re-run.{again}{near}"
	ciLoop  = "rashomon record: {check} read as failing at call {first}, and again at call {again} after {push}; no read between them shows it passing."
	ciAgain = "rashomon record: {check} has read as failing {times} times, at calls {calls}, with a push before each new run " +
		"and no passing read between them."
	ciUnread = " No call between them read its log with gh run view."
)

// templatesTrail is templatesChecks' rows about the transcript's tail.
func templatesTrail() map[templateKey]template {
	rows := map[templateKey]template{}
	row := func(id pattern.ID, binding any, name, format string) {
		rows[templateKey{id, reflect.TypeOf(binding)}] = template{id: name, format: format}
	}
	fact, gate := pattern.DeclaredFact, pattern.SubtaskGate
	row(fact, NearCopyAddedBinding{}, "near-copy-added/v1",
		"rashomon record: a line added to {path} is"+nearCopyOf+"; no line of the file equals the whole line.")
	row(fact, NearCopyWrittenBinding{}, "near-copy-written/v1", "rashomon record: a line written to {path} is"+nearCopyOf+".")
	row(fact, NearCopyRecordBinding{}, "near-copy-record/v1", "rashomon record: a line of an edited file is"+nearCopyOf+".")
	row(fact, FailedAgainBinding{}, "failed-again/v1", "rashomon record: {script}"+failedAgain)
	row(fact, FailedAgainProgramBinding{}, "failed-again-program/v1", "rashomon record: a {program} check"+failedAgain)
	row(fact, FailedAgainUnnamedBinding{}, "failed-again-unnamed/v1", "rashomon record: a check"+failedAgain)
	row(fact, CILoopBinding{}, "ci-loop/v1", ciLoop)
	row(fact, CILoopUnreadBinding{}, "ci-loop-unread/v1", ciLoop+ciUnread)
	row(fact, CIAgainBinding{}, "ci-again/v1", ciAgain)
	row(fact, CIAgainUnreadBinding{}, "ci-again-unread/v1", ciAgain+ciUnread)
	row(gate, CIPushBinding{}, "ci-push/v1",
		"rashomon record: before this push: {check} read as failing at call {seq}; no call since then read its log with gh run view.")
	row(gate, CIPullBinding{}, "ci-pull/v1",
		"rashomon record: before this pull request: {check} read as failing at call {seq}, and no later read shows it passing. "+
			"Checks failing in that read: {failing}.")
	return rows
}
