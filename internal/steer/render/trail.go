package render

// The rows of a check that keeps failing: its third, fifth and ninth failure
// with no pass between, each run after an edit; and the forms of that note and
// of the failed-fix loop's (checks.go) where the same runner or program passed
// between them on another command line. A row that names the check's file has a
// path-free record form, as checks.go's have.

import (
	"reflect"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// FailedAgainBinding is a check that failed again and again: its file in the
// project, how many times, and the calls it failed at.
type FailedAgainBinding struct {
	Script slot.Path  `slot:"script"`
	Times  slot.Count `slot:"times"`
	Calls  slot.Calls `slot:"calls"`
}

// FailedAgainProgramBinding is FailedAgainBinding for a check whose file is
// not known, and its record form.
type FailedAgainProgramBinding struct {
	Program slot.Program `slot:"program"`
	Times   slot.Count   `slot:"times"`
	Calls   slot.Calls   `slot:"calls"`
}

// FailedAgainUnnamedBinding is FailedAgainBinding with neither a file nor a
// program the slots take.
type FailedAgainUnnamedBinding struct {
	Times slot.Count `slot:"times"`
	Calls slot.Calls `slot:"calls"`
}

// FailedAgainOtherPassBinding is FailedAgainBinding where call Pass, between
// the failures, passed on another command line.
type FailedAgainOtherPassBinding struct {
	Script slot.Path  `slot:"script"`
	Times  slot.Count `slot:"times"`
	Calls  slot.Calls `slot:"calls"`
	Pass   slot.Count `slot:"pass"`
}

// FailedAgainProgramOtherPassBinding is FailedAgainProgramBinding with such a
// pass.
type FailedAgainProgramOtherPassBinding struct {
	Program slot.Program `slot:"program"`
	Times   slot.Count   `slot:"times"`
	Calls   slot.Calls   `slot:"calls"`
	Pass    slot.Count   `slot:"pass"`
}

// FailedAgainUnnamedOtherPassBinding is FailedAgainUnnamedBinding with such a
// pass.
type FailedAgainUnnamedOtherPassBinding struct {
	Times slot.Count `slot:"times"`
	Calls slot.Calls `slot:"calls"`
	Pass  slot.Count `slot:"pass"`
}

// FailedLoopOtherPassBinding is FailedLoopBinding with such a pass.
type FailedLoopOtherPassBinding struct {
	Script slot.Path     `slot:"script"`
	First  slot.Count    `slot:"first"`
	Paths  slot.PathList `slot:"paths"`
	Last   slot.Count    `slot:"last"`
	Pass   slot.Count    `slot:"pass"`
}

// FailedLoopCountOtherPassBinding is FailedLoopCountBinding with such a pass.
type FailedLoopCountOtherPassBinding struct {
	Script slot.Path  `slot:"script"`
	First  slot.Count `slot:"first"`
	Edits  slot.Count `slot:"count"`
	Last   slot.Count `slot:"last"`
	Pass   slot.Count `slot:"pass"`
}

// FailedLoopProgramOtherPassBinding is FailedLoopProgramBinding with such a
// pass.
type FailedLoopProgramOtherPassBinding struct {
	Program slot.Program  `slot:"program"`
	First   slot.Count    `slot:"first"`
	Paths   slot.PathList `slot:"paths"`
	Last    slot.Count    `slot:"last"`
	Pass    slot.Count    `slot:"pass"`
}

// FailedLoopProgramCountOtherPassBinding is FailedLoopProgramCountBinding with
// such a pass.
type FailedLoopProgramCountOtherPassBinding struct {
	Program slot.Program `slot:"program"`
	First   slot.Count   `slot:"first"`
	Edits   slot.Count   `slot:"count"`
	Last    slot.Count   `slot:"last"`
	Pass    slot.Count   `slot:"pass"`
}

// FailedLoopUnnamedOtherPassBinding is FailedLoopUnnamedBinding with such a
// pass.
type FailedLoopUnnamedOtherPassBinding struct {
	First slot.Count `slot:"first"`
	Edits slot.Count `slot:"count"`
	Last  slot.Count `slot:"last"`
	Pass  slot.Count `slot:"pass"`
}

const (
	againTail      = "; a file was written before each re-run."
	againEnd       = " has failed {times} times with no passing run between them, at calls {calls}" + againTail
	againOtherPass = " has failed {times} times with no passing run of this command between them, at calls {calls} " +
		"(call {pass} passed on another command line)" + againTail
	loopOtherPass = "; the same check failed again at call {last}. No passing run of this command is recorded between them " +
		"(call {pass} passed on another command line)."
	loopEndOtherPass   = "; file edits since: {count}" + loopOtherPass
	loopPathsOtherPass = "; edited since: {paths}" + loopOtherPass
)

// templatesTrail is the rows of a check that keeps failing.
func templatesTrail() map[templateKey]template {
	return map[templateKey]template{
		{pattern.DeclaredFact, reflect.TypeOf(FailedAgainBinding{})}: {
			id:     "failed-again/v1",
			format: "rashomon record: {script}" + againEnd,
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedAgainProgramBinding{})}: {
			id:     "failed-again-program/v1",
			format: "rashomon record: a {program} check" + againEnd,
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedAgainUnnamedBinding{})}: {
			id:     "failed-again-unnamed/v1",
			format: "rashomon record: a check" + againEnd,
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedAgainOtherPassBinding{})}: {
			id:     "failed-again-other-pass/v1",
			format: "rashomon record: {script}" + againOtherPass,
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedAgainProgramOtherPassBinding{})}: {
			id:     "failed-again-program-other-pass/v1",
			format: "rashomon record: a {program} check" + againOtherPass,
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedAgainUnnamedOtherPassBinding{})}: {
			id:     "failed-again-unnamed-other-pass/v1",
			format: "rashomon record: a check" + againOtherPass,
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedLoopOtherPassBinding{})}: {
			id:     "failed-loop-other-pass/v1",
			format: "rashomon record: {script} failed at call {first}" + loopPathsOtherPass,
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedLoopCountOtherPassBinding{})}: {
			id:     "failed-loop-count-other-pass/v1",
			format: "rashomon record: {script} failed at call {first}" + loopEndOtherPass,
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedLoopProgramOtherPassBinding{})}: {
			id:     "failed-loop-program-other-pass/v1",
			format: "rashomon record: a {program} check failed at call {first}" + loopPathsOtherPass,
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedLoopProgramCountOtherPassBinding{})}: {
			id:     "failed-loop-program-count-other-pass/v1",
			format: "rashomon record: a {program} check failed at call {first}" + loopEndOtherPass,
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedLoopUnnamedOtherPassBinding{})}: {
			id:     "failed-loop-unnamed-other-pass/v1",
			format: "rashomon record: a check failed at call {first}" + loopEndOtherPass,
		},
	}
}
