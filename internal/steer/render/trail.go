package render

// The rows about what the transcript's tail says of a check: a line an edit
// wrote that is a shortened copy of a printed line, a check that keeps failing
// with no pass between, and a CI check read as failing again after a push or
// still failing at a push or a pull request. Each states what was read, never
// an order (STR-14). A row that names a file or a check has a form that names
// neither, which is the one the steer log keeps.

import (
	"reflect"

	"github.com/altrace-ai/rashomon/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/internal/steer/render/slot"
)

// NearCopyAddedBinding is a line an edit added to Path that is the first Kept
// characters of a line of Whole characters printed at call Seq.
type NearCopyAddedBinding struct {
	Path  slot.Path  `slot:"path"`
	Kept  slot.Count `slot:"kept"`
	Whole slot.Count `slot:"whole"`
	Seq   slot.Count `slot:"seq"`
}

// NearCopyWrittenBinding is NearCopyAddedBinding for a whole-file write whose
// content before it is not known, so the line is not said to be added.
type NearCopyWrittenBinding struct {
	Path  slot.Path  `slot:"path"`
	Kept  slot.Count `slot:"kept"`
	Whole slot.Count `slot:"whole"`
	Seq   slot.Count `slot:"seq"`
}

// NearCopyRecordBinding is both with no path: the record form.
type NearCopyRecordBinding struct {
	Kept  slot.Count `slot:"kept"`
	Whole slot.Count `slot:"whole"`
	Seq   slot.Count `slot:"seq"`
}

// FailedAgainBinding is a script's third or later failure with no pass
// between: the calls it failed at, and, where one holds, the shortened copy.
type FailedAgainBinding struct {
	Script slot.Path      `slot:"script"`
	Times  slot.Count     `slot:"times"`
	Calls  slot.Calls     `slot:"calls"`
	Near   slot.Shortened `slot:"near"`
}

// FailedAgainProgramBinding names the program where the script is not known.
type FailedAgainProgramBinding struct {
	Program slot.Program   `slot:"program"`
	Times   slot.Count     `slot:"times"`
	Calls   slot.Calls     `slot:"calls"`
	Near    slot.Shortened `slot:"near"`
}

// FailedAgainUnnamedBinding names neither.
type FailedAgainUnnamedBinding struct {
	Times slot.Count     `slot:"times"`
	Calls slot.Calls     `slot:"calls"`
	Near  slot.Shortened `slot:"near"`
}

// CILoopBinding is a CI check read as failing at First and again at Again,
// with a push between. The Unread form says no log was read between the two.
type CILoopBinding struct {
	Check slot.CheckName `slot:"check"`
	First slot.Count     `slot:"first"`
	Again slot.Count     `slot:"again"`
	Push  slot.PushAt    `slot:"push"`
}

// CILoopUnreadBinding is CILoopBinding with no log read between.
type CILoopUnreadBinding struct {
	Check slot.CheckName `slot:"check"`
	First slot.Count     `slot:"first"`
	Again slot.Count     `slot:"again"`
	Push  slot.PushAt    `slot:"push"`
}

// CILoopUnnamedBinding is CILoopBinding with a name the slot refuses, and the
// record form.
type CILoopUnnamedBinding struct {
	First slot.Count  `slot:"first"`
	Again slot.Count  `slot:"again"`
	Push  slot.PushAt `slot:"push"`
}

// CILoopUnnamedUnreadBinding is CILoopUnreadBinding with no name.
type CILoopUnnamedUnreadBinding struct {
	First slot.Count  `slot:"first"`
	Again slot.Count  `slot:"again"`
	Push  slot.PushAt `slot:"push"`
}

// CIAgainBinding is a CI check's third or later failing run since it was last
// read as passing.
type CIAgainBinding struct {
	Check slot.CheckName `slot:"check"`
	Times slot.Count     `slot:"times"`
	Calls slot.Calls     `slot:"calls"`
}

// CIAgainUnreadBinding is CIAgainBinding with no log read between the runs.
type CIAgainUnreadBinding struct {
	Check slot.CheckName `slot:"check"`
	Times slot.Count     `slot:"times"`
	Calls slot.Calls     `slot:"calls"`
}

// CIAgainUnnamedBinding is CIAgainBinding with no name.
type CIAgainUnnamedBinding struct {
	Times slot.Count `slot:"times"`
	Calls slot.Calls `slot:"calls"`
}

// CIAgainUnnamedUnreadBinding is CIAgainUnreadBinding with no name.
type CIAgainUnnamedUnreadBinding struct {
	Times slot.Count `slot:"times"`
	Calls slot.Calls `slot:"calls"`
}

// CIPushBinding is a push with a CI check read as failing, edits since, and
// no log read since.
type CIPushBinding struct {
	Check slot.CheckName `slot:"check"`
	Seq   slot.Count     `slot:"seq"`
}

// CIPushUnnamedBinding is CIPushBinding with no name.
type CIPushUnnamedBinding struct {
	Seq slot.Count `slot:"seq"`
}

// CIPullBinding is a pull request with a CI check failing in its newest read.
// Failing is how many checks that read showed failing.
type CIPullBinding struct {
	Check   slot.CheckName `slot:"check"`
	Seq     slot.Count     `slot:"seq"`
	Failing slot.Count     `slot:"failing"`
}

// CIPullUnnamedBinding is CIPullBinding with no name.
type CIPullUnnamedBinding struct {
	Seq     slot.Count `slot:"seq"`
	Failing slot.Count `slot:"failing"`
}

const (
	nearCopyOf = " the first {kept} characters of a {whole}-character line printed at call {seq}; " +
		"no line of the file equals the whole line."
	failedAgain = " has failed {times} times with no passing run between them, at calls {calls}; " +
		"files were edited before each re-run.{near}"
	ciLoopOf  = " read as failing at call {first}, and again at call {again} after {push}; no read between them shows it passing."
	ciAgainOf = " has read as failing {times} times, at calls {calls}, with a push before each new run " +
		"and no passing read between them."
	ciUnread   = " No call between them read its log with gh run view."
	ciPushOf   = " read as failing at call {seq}; no call since then read its log with gh run view."
	ciPullOf   = " read as failing at call {seq}, and no later read shows it passing. Checks failing in that read: {failing}."
	unshown    = "a CI check whose name is not shown"
	beforePush = "rashomon record: before this push: "
	beforePull = "rashomon record: before this pull request: "
)

// templatesTrail is templatesChecks' rows about the transcript's tail.
func templatesTrail() map[templateKey]template {
	rows := map[templateKey]template{}
	row := func(id pattern.ID, binding any, name, format string) {
		rows[templateKey{id, reflect.TypeOf(binding)}] = template{id: name, format: format}
	}
	fact, gate := pattern.DeclaredFact, pattern.SubtaskGate
	row(fact, NearCopyAddedBinding{}, "near-copy-added/v1", "rashomon record: a line added to {path} is"+nearCopyOf)
	row(fact, NearCopyWrittenBinding{}, "near-copy-written/v1", "rashomon record: a line written to {path} is"+nearCopyOf)
	row(fact, NearCopyRecordBinding{}, "near-copy-record/v1",
		"rashomon record: a line of an edited file is the first {kept} characters of a {whole}-character line printed at call {seq}.")
	row(fact, FailedAgainBinding{}, "failed-again/v1", "rashomon record: {script}"+failedAgain)
	row(fact, FailedAgainProgramBinding{}, "failed-again-program/v1", "rashomon record: a {program} check"+failedAgain)
	row(fact, FailedAgainUnnamedBinding{}, "failed-again-unnamed/v1", "rashomon record: a check"+failedAgain)
	row(fact, CILoopBinding{}, "ci-loop/v1", "rashomon record: CI check {check}"+ciLoopOf)
	row(fact, CILoopUnreadBinding{}, "ci-loop-unread/v1", "rashomon record: CI check {check}"+ciLoopOf+ciUnread)
	row(fact, CILoopUnnamedBinding{}, "ci-loop-unnamed/v1", "rashomon record: "+unshown+ciLoopOf)
	row(fact, CILoopUnnamedUnreadBinding{}, "ci-loop-unnamed-unread/v1", "rashomon record: "+unshown+ciLoopOf+ciUnread)
	row(fact, CIAgainBinding{}, "ci-again/v1", "rashomon record: CI check {check}"+ciAgainOf)
	row(fact, CIAgainUnreadBinding{}, "ci-again-unread/v1", "rashomon record: CI check {check}"+ciAgainOf+ciUnread)
	row(fact, CIAgainUnnamedBinding{}, "ci-again-unnamed/v1", "rashomon record: "+unshown+ciAgainOf)
	row(fact, CIAgainUnnamedUnreadBinding{}, "ci-again-unnamed-unread/v1", "rashomon record: "+unshown+ciAgainOf+ciUnread)
	row(gate, CIPushBinding{}, "ci-push/v1", beforePush+"CI check {check}"+ciPushOf)
	row(gate, CIPushUnnamedBinding{}, "ci-push-unnamed/v1", beforePush+unshown+ciPushOf)
	row(gate, CIPullBinding{}, "ci-pull/v1", beforePull+"CI check {check}"+ciPullOf)
	row(gate, CIPullUnnamedBinding{}, "ci-pull-unnamed/v1", beforePull+unshown+ciPullOf)
	return rows
}
