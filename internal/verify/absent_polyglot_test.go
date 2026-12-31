package verify

import (
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// TestAbsentGate_CountsOnlyTheEditsTheGateIsOwed: a declared gate that never
// ran counts the edits its own runner could check and no other, as a gate
// that ran does. Break: count every relevant write in absentState again, and
// an edit of python/foo.py reads as an edit `mvn test` was never run after.
func TestAbsentGate_CountsOnlyTheEditsTheGateIsOwed(t *testing.T) {
	useLangTools(t)
	for _, tc := range []struct {
		name string
		argv []string
		file string
		owed bool
	}{
		{"python under mvn", []string{"mvn", "test"}, "python/foo.py", false},
		{"python under gradle", []string{"gradle", "test"}, "python/foo.py", false},
		{"java under mvn", []string{"mvn", "test"}, "src/main/java/A.java", true},
		{"scala under mvn", []string{"mvn", "test"}, "core/src/main/scala/A.scala", true},
		{"a frontend under mvn", []string{"mvn", "test"}, "ui/app.ts", true},
		{"python under go", []string{"go", "test", "./..."}, "python/foo.py", false},
		{"go under go", []string{"go", "test", "./..."}, "pkg/a.go", true},
		{"python under pytest", []string{"pytest"}, "python/foo.py", true},
		{"go under pytest", []string{"pytest"}, "pkg/a.go", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sp := dgSpec(spec.Trusted, dgGate("unit", tc.argv...))
			snap, _ := dgLedger(runOf(t, edit(1, tc.file)), sp, dgKey, dgPoint(10))
			g, ok := gateNamed(snap.Gates, "spec:unit")
			want, writes := EmptyRun, 0
			if tc.owed {
				want, writes = NeverRunAfterWrite, 1
			}
			if !ok || g.State != Absent || g.Reason != want || g.WritesSinceGreen != writes || (g.LastWrite != nil) != tc.owed {
				t.Errorf("after an edit of %s: %+v (present %v), want absent %s with %d writes", tc.file, g, ok, want, writes)
			}
		})
	}
}

// TestAbsentGate_TheCIsGateIsOwedAnEditInAnyLanguage: the CI runs its command
// on every change to the repository, so a Go edit owes the pytest a workflow
// names, inferred or taken from ci_commands; the same command read from
// pytest.ini, and an edit of a document, owe nothing. Break: ask the runner's
// language of a gate the CI runs.
func TestAbsentGate_TheCIsGateIsOwedAnEditInAnyLanguage(t *testing.T) {
	useLangTools(t)
	for _, tc := range []struct {
		from, file string
		argv       []string
		owed       bool
	}{
		{".github/workflows/ci.yml", "pkg/a.go", []string{"pytest", "-q"}, true},
		{".gitlab-ci.yml", "pkg/a.go", []string{"pytest"}, true},
		{".github/workflows/ci.yml", "python/foo.py", []string{"mvn", "test"}, true},
		{".github/workflows/ci.yml", "docs/a.md", []string{"pytest"}, false},
		{"pytest.ini", "pkg/a.go", []string{"pytest"}, false},
	} {
		g, _, ok := inferredGate(&InferredGate{Argv: tc.argv, From: tc.from, Declared: true}, dgKey, "")
		if !ok {
			t.Fatalf("%v is no gate", tc.argv)
		}
		path := tc.file
		got := absentState(&g, []write{{Seq: 1, Path: &path, Class: ClassOf(path)}}, nil, "", 10)
		if owed := got.Reason == NeverRunAfterWrite; owed != tc.owed {
			t.Errorf("%v from %s after an edit of %s: %+v, want owed %v", tc.argv, tc.from, tc.file, got, tc.owed)
		}
	}
	ci := dgGate("0", "pytest")
	ci.ID = "ci:0"
	snap, _ := dgLedger(runOf(t, edit(1, "pkg/a.go")), dgSpec(spec.Trusted, ci), dgKey, dgPoint(10))
	if g, ok := gateNamed(snap.Gates, "ci:0"); !ok || g.Reason != NeverRunAfterWrite {
		t.Errorf("a ci_commands gate after a Go edit: %+v (present %v), want never_run_after_write", g, ok)
	}
}

// TestRecording_ARunWhoseEveryCallWasDeniedIsComplete: PostToolUse does not
// fire for a call PreToolUse denied, so such a run has no execution and no
// post coverage record, and its start and call records say whether the hooks
// were in place. Break: read post records alone in coverageOf, and the
// session's claim checks are off for good; or drop one of deniedWhole's
// conditions, and the row that names it reads complete.
func TestRecording_ARunWhoseEveryCallWasDeniedIsComplete(t *testing.T) {
	start, call := verifiedAt(store.PhaseStart), verifiedAt(store.PhaseCall)
	absent := postCoverage(store.StateUnverified, strp(store.ReasonHookEntryAbsent), store.EntryAbsent, store.ProbeFresh)
	absent.Phase = store.PhaseCall
	unknown := verifiedAt(store.PhaseCall)
	unknown.Probe = store.ProbeUnknown
	for _, tc := range []struct {
		name   string
		cov    []store.Coverage
		open   bool // the second call has no terminal
		ran    bool // the first call went on to run
		want   Recording
		reason []string
	}{
		{name: "start and call", cov: []store.Coverage{start, call}, want: Complete},
		{name: "a call alone", cov: []store.Coverage{call}, want: Complete},
		{name: "an end alone", cov: []store.Coverage{verifiedAt(store.PhaseEnd)}, want: Incomplete, reason: []string{"coverage_unverified"}},
		{name: "one call's entry absent", cov: []store.Coverage{start, call, absent}, want: Incomplete, reason: []string{"coverage_unverified"}},
		{name: "one call's probe unknown", cov: []store.Coverage{start, unknown}, want: Incomplete, reason: []string{"coverage_unverified"}},
		{name: "a call still open", cov: []store.Coverage{start, call}, open: true, want: Incomplete, reason: []string{"declaration_without_outcome", "coverage_unverified"}},
		{name: "a call that ran", cov: []store.Coverage{start, call}, ran: true, want: Incomplete, reason: []string{"coverage_unverified"}},
		{name: "no coverage at all", want: Incomplete, reason: []string{"coverage_absent"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := edit(1, "pkg/a.go"), gateCall(2, "go-test", store.ExecOK)
			a.term, b.term = store.OutcomeOK, store.OutcomeOK
			r := runOf(t, a, b)
			if tc.ran {
				r.Executions = r.Executions[:1]
			} else {
				r.Executions = nil
			}
			if tc.open {
				r.Terminals = r.Terminals[:1]
			}
			r.Coverage = tc.cov
			wantRecording(t, r, 10, tc.want, tc.reason...)
		})
	}
}
