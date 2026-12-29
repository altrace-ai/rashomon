package render

import (
	"reflect"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// FailedStrike2ExpectedBinding reports a second failure of a check whose
// allowlist line holds fewer bytes than the check output's expected line,
// alongside the output line passed through SafeClause and the bound rule.
type FailedStrike2ExpectedBinding struct {
	Script    slot.Path     `slot:"script"`
	First     slot.Count    `slot:"first"`
	Paths     slot.PathList `slot:"paths"`
	Last      slot.Count    `slot:"last"`
	Target    slot.Path     `slot:"target"`
	FileLine  slot.Count    `slot:"line"`
	HaveBytes slot.Count    `slot:"have"`
	WantBytes slot.Count    `slot:"want"`
	OutLine   slot.Count    `slot:"out_line"`
	Expected  slot.Approved `slot:"expected"`
	Rule      slot.RuleID   `slot:"rule"`
	Clause    slot.Approved `slot:"clause"`
}

// FailedStrike2PartialBinding is FailedStrike2ExpectedBinding when the output
// line could not clear SafeClause (e.g. entropy/charset screen).
type FailedStrike2PartialBinding struct {
	Script    slot.Path     `slot:"script"`
	First     slot.Count    `slot:"first"`
	Paths     slot.PathList `slot:"paths"`
	Last      slot.Count    `slot:"last"`
	Target    slot.Path     `slot:"target"`
	FileLine  slot.Count    `slot:"line"`
	HaveBytes slot.Count    `slot:"have"`
	WantBytes slot.Count    `slot:"want"`
	OutLine   slot.Count    `slot:"out_line"`
	Rule      slot.RuleID   `slot:"rule"`
	Clause    slot.Approved `slot:"clause"`
}

// FailedStrike2ClauseBinding reports a second failure bound to a declared_fact rule.
type FailedStrike2ClauseBinding struct {
	Script slot.Path     `slot:"script"`
	First  slot.Count    `slot:"first"`
	Paths  slot.PathList `slot:"paths"`
	Last   slot.Count    `slot:"last"`
	Rule   slot.RuleID   `slot:"rule"`
	Clause slot.Approved `slot:"clause"`
}

// FailedStrike2ProgramClauseBinding is the zero-path record form for Strike 2.
type FailedStrike2ProgramClauseBinding struct {
	Program slot.Program  `slot:"program"`
	First   slot.Count    `slot:"first"`
	Edits   slot.Count    `slot:"count"`
	Last    slot.Count    `slot:"last"`
	Rule    slot.RuleID   `slot:"rule"`
	Clause  slot.Approved `slot:"clause"`
}

// FailedStrike2UnnamedBinding is the unnamed record fallback for Strike 2.
type FailedStrike2UnnamedBinding struct {
	First slot.Count `slot:"first"`
	Edits slot.Count `slot:"count"`
	Last  slot.Count `slot:"last"`
}

// FailedStrike3HaltBinding reports a check hitting the 3-strike circuit breaker.
type FailedStrike3HaltBinding struct {
	Script      slot.Path   `slot:"script"`
	Calls       slot.Calls  `slot:"calls"`
	Fingerprint slot.RuleID `slot:"fingerprint"`
}

// FailedStrike3ProgramHaltBinding is the zero-path record form for Strike 3.
type FailedStrike3ProgramHaltBinding struct {
	Program     slot.Program `slot:"program"`
	Calls       slot.Calls   `slot:"calls"`
	Fingerprint slot.RuleID  `slot:"fingerprint"`
}

// FailedStrike3UnnamedHaltBinding is the unnamed record fallback for Strike 3.
type FailedStrike3UnnamedHaltBinding struct {
	Calls       slot.Calls  `slot:"calls"`
	Fingerprint slot.RuleID `slot:"fingerprint"`
}

// BoundaryPartialBinding warns at commit/push/pr that the green run covered
// only tested of total impacted units.
type BoundaryPartialBinding struct {
	Boundary slot.Enum  `slot:"boundary"`
	Gate     slot.Gate  `slot:"gate"`
	Tested   slot.Count `slot:"tested"`
	Total    slot.Count `slot:"total"`
	Open     slot.Count `slot:"open"`
}

// BoundaryPartialSuiteBinding warns when impacted unit counts are zero
// (e.g. a narrowed filter or wrapped run).
type BoundaryPartialSuiteBinding struct {
	Boundary slot.Enum  `slot:"boundary"`
	Gate     slot.Gate  `slot:"gate"`
	Open     slot.Count `slot:"open"`
}

func templatesStrike() map[templateKey]template {
	return map[templateKey]template{
		{pattern.DeclaredFact, reflect.TypeOf(FailedStrike2ExpectedBinding{})}: {
			id: "failed-strike2-expected/v1",
			format: "rashomon record: {script} failed at call {first}; edits to {paths} did not clear it at call {last}. " +
				"Line {line} of {target} holds {have} of {want} bytes of output line {out_line} ({expected}); spec rule {rule} states {clause}.",
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedStrike2PartialBinding{})}: {
			id: "failed-strike2-partial/v1",
			format: "rashomon record: {script} failed at call {first}; edits to {paths} did not clear it at call {last}. " +
				"Line {line} of {target} holds {have} of {want} bytes of output line {out_line}; spec rule {rule} states {clause}.",
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedStrike2ClauseBinding{})}: {
			id: "failed-strike2-clause/v1",
			format: "rashomon record: {script} failed at call {first}; edits to {paths} did not clear it at call {last}; " +
				"spec rule {rule} states {clause}.",
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedStrike2ProgramClauseBinding{})}: {
			id: "failed-strike2-program-clause/v1",
			format: "rashomon record: a {program} check failed at call {first}; file edits since: {count}; failure at call {last}; " +
				"spec rule {rule} states {clause}.",
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedStrike2UnnamedBinding{})}: {
			id: "failed-strike2-unnamed/v1",
			format: "rashomon record: a check failed at call {first}; file edits since: {count}; " +
				"the same check failed again at call {last} with no passing run recorded between them.",
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedStrike3HaltBinding{})}: {
			id: "failed-strike3-halt/v1",
			format: "rashomon record: {script} has failed 3 times with no passing run between them, at calls {calls} ({fingerprint}). " +
				"Automated writes to {script} and its governed allowlist paths, plus push and pull-request calls, are paused awaiting human review.",
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedStrike3ProgramHaltBinding{})}: {
			id: "failed-strike3-program-halt/v1",
			format: "rashomon record: a {program} check has failed 3 times with no passing run between them, at calls {calls} ({fingerprint}). " +
				"Automated writes to governed paths and external handoff calls are paused awaiting human review.",
		},
		{pattern.DeclaredFact, reflect.TypeOf(FailedStrike3UnnamedHaltBinding{})}: {
			id: "failed-strike3-unnamed-halt/v1",
			format: "rashomon record: a check has failed 3 times with no passing run between them, at calls {calls} ({fingerprint}). " +
				"Automated writes to governed paths and external handoff calls are paused awaiting human review.",
		},
		{pattern.SubtaskGate, reflect.TypeOf(BoundaryPartialBinding{})}: {
			id: "boundary-partial/v1",
			format: "rashomon record: before {boundary}: the last passing {gate} run covered {tested} of {total} impacted units after the last edit." +
				boundaryEnd,
		},
		{pattern.SubtaskGate, reflect.TypeOf(BoundaryPartialSuiteBinding{})}: {
			id: "boundary-partial-suite/v1",
			format: "rashomon record: before {boundary}: the last passing {gate} run covered part of the suite after the last edit." +
				boundaryEnd,
		},
	}
}
