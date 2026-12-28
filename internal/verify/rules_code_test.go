package verify

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// codeFiles is a project on disk holding files, each path to its content.
func codeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// codeCall is the post of a file tool's call that left src/a.go holding
// content.
func codeCall(t *testing.T, tool, content string) RuleCall {
	t.Helper()
	root := codeFiles(t, map[string]string{"src/a.go": content})
	return RuleCall{Seq: 3, ToolName: tool, FilePath: filepath.Join(root, "src", "a.go"), Project: root, CWD: root, Input: []byte(`{}`)}
}

// TestEM2_TheCallIsJudgedOnTheWholeFile (C4 1.2): a call is judged on each
// covered file as it left it, whatever tool wrote it and whatever part it
// touched. A match in one is a hit and a finding for that file; none in any
// is one clean check; a deleted file holds none; a covered file not read
// (gone, over the cap, no regular file) leaves neither, unless another holds
// a match. A rule is never both on one call. Break: read the call's input for
// the file, record a file not read as clean, or keep a clean check beside a
// hit.
func TestEM2_TheCallIsJudgedOnTheWholeFile(t *testing.T) {
	root := codeFiles(t, map[string]string{
		"src/bad.go": "package a // TODO\n", "src/two.go": "// TODO\n// TODO\n", "src/ok.go": "package a\n",
		"src/big.go": strings.Repeat("a", maxCodeScanBytes+1), "src/full.go": strings.Repeat("a", maxCodeScanBytes),
		"docs/bad.go": "// TODO\n", "src/dir.go/x": "",
	})
	at := func(rel string) LandedFile { return LandedFile{AbsPath: filepath.Join(root, filepath.FromSlash(rel))} }
	gone := func(rel string) LandedFile { f := at(rel); f.Deleted = true; return f }
	held := func(rel, content string) LandedFile {
		return LandedFile{Rel: rel, Content: []byte(content), ContentRead: true}
	}
	const hit, clean, unread = "hit", "clean", "unread"
	for _, c := range []struct {
		name, tool string
		landed     []LandedFile
		want       string
		findings   int
	}{
		{"a file that holds one", "Edit", []LandedFile{at("src/bad.go")}, hit, 1},
		{"a file that holds two", "MultiEdit", []LandedFile{at("src/two.go")}, hit, 1},
		{"a file that holds none", "Write", []LandedFile{at("src/ok.go")}, clean, 0},
		{"a shell's file that holds one", "Bash", []LandedFile{at("src/bad.go")}, hit, 1},
		{"a shell's file that holds none", "Bash", []LandedFile{at("src/ok.go")}, clean, 0},
		{"a deleted file", "Bash", []LandedFile{gone("src/was.go")}, clean, 0},
		{"a missing file not said to be deleted", "Bash", []LandedFile{at("src/was.go")}, unread, 0},
		{"a file at the cap", "Write", []LandedFile{at("src/full.go")}, clean, 0},
		{"a file over the cap", "Write", []LandedFile{at("src/big.go")}, unread, 0},
		{"a directory", "Bash", []LandedFile{at("src/dir.go")}, unread, 0},
		{"a file the rule does not cover", "Edit", []LandedFile{at("docs/bad.go")}, unread, 0},
		{"a file outside the project", "Edit", []LandedFile{{AbsPath: "/elsewhere/src/bad.go"}}, unread, 0},
		{"one matched, one clean", "Bash", []LandedFile{at("src/ok.go"), at("src/bad.go")}, hit, 1},
		{"two matched", "Bash", []LandedFile{at("src/bad.go"), at("src/two.go")}, hit, 2},
		{"one matched, one not read", "Bash", []LandedFile{at("src/big.go"), at("src/bad.go")}, hit, 1},
		{"one clean, one not read", "Bash", []LandedFile{at("src/ok.go"), at("src/big.go")}, unread, 0},
		{"one clean, one not covered", "Bash", []LandedFile{at("src/ok.go"), at("docs/bad.go")}, clean, 0},
		{"content the caller read", "Edit", []LandedFile{held("src/a.go", "TODO")}, hit, 1},
		{"clean content the caller read", "Edit", []LandedFile{held("src/a.go", "a")}, clean, 0},
	} {
		view := RulesAtCall(ruleSpec(spec.Trusted, noTodo()),
			RuleCall{Seq: 3, ToolName: c.tool, Project: root, CWD: root, Landed: c.landed}, atPost(3), postEvent)
		want := []RuleHit{{RuleID: "no-todo", SourceDigest: testFirstDigest}}
		var hits, checks []RuleHit
		switch c.want {
		case hit:
			hits = want
		case clean:
			checks = want
		}
		if !slices.Equal(view.Hits, hits) || !slices.Equal(view.CodeChecks, checks) || len(view.Findings) != c.findings || view.Dropped != 0 {
			t.Errorf("%s: hits %+v, checks %+v, %d findings, %d dropped; want %s and %d findings",
				c.name, view.Hits, view.CodeChecks, len(view.Findings), view.Dropped, c.want, c.findings)
		}
	}
}

// TestEM2_OnlyACoveredLandedWriteIsRead: the rule's paths, exclude_paths and
// languages (a file extension, in any case) decide which write is read; a
// failed call, a path outside the project and a call that carries no input
// (record scope v4) leave nothing.
func TestEM2_OnlyACoveredLandedWriteIsRead(t *testing.T) {
	for _, c := range []struct {
		name  string
		rule  func(*spec.Rule)
		call  func(*RuleCall)
		event string
		read  bool
	}{
		{"covered", nil, nil, postEvent, true},
		{"its extension", func(r *spec.Rule) { r.Languages = []string{"py", "GO"} }, nil, postEvent, true},
		{"another extension", func(r *spec.Rule) { r.Languages = []string{"py"} }, nil, postEvent, false},
		{"no extension", func(r *spec.Rule) { r.Languages = []string{""} }, func(c *RuleCall) {
			c.Landed = []LandedFile{{Rel: "src/Makefile", Content: []byte("TODO"), ContentRead: true}}
		}, postEvent, false},
		{"another path", nil, func(c *RuleCall) {
			c.Landed = []LandedFile{{Rel: "docs/a.go", Content: []byte("TODO"), ContentRead: true}}
		}, postEvent, false},
		{"an excluded path", func(r *spec.Rule) { r.ExcludePaths = []string{"src/a.go"} }, nil, postEvent, false},
		{"outside the project", nil, func(c *RuleCall) { c.FilePath = "../src/a.go" }, postEvent, false},
		{"a pattern that does not compile", func(r *spec.Rule) { r.Pattern = "(" }, nil, postEvent, false},
		{"no input", nil, func(c *RuleCall) { c.Input = nil }, postEvent, false},
		{"a failed call", nil, nil, string(steer.EventPostToolUseFailure), false},
	} {
		rule := noTodo()
		if c.rule != nil {
			c.rule(&rule)
		}
		call := codeCall(t, "Edit", "TODO")
		if c.call != nil {
			c.call(&call)
		}
		view := RulesAtCall(ruleSpec(spec.Trusted, rule), call, atPost(3), c.event)
		if read := len(view.Hits) == 1; read != c.read || len(view.CodeChecks) != 0 || len(view.Findings) != len(view.Hits) {
			t.Errorf("%s: hits %+v, checks %+v, %d findings; want read %v", c.name, view.Hits, view.CodeChecks, len(view.Findings), c.read)
		}
	}
}

// TestEM2_TheFindingNamesTheToolAndTheRule: platform-rule/edit, a nudge
// under a trusted rule with its approved form, a flag without it under an
// untrusted one, and no byte of the text, the match or the pattern in the
// view.
func TestEM2_TheFindingNamesTheToolAndTheRule(t *testing.T) {
	rule := noTodo()
	rule.Alternative = "file an issue"
	const line = "rashomon record: this 'Edit' call matched spec rule no-todo."
	for _, c := range []struct {
		trust spec.Trust
		level steer.Level
		more  bool
	}{{spec.Trusted, steer.LevelNudge, true}, {spec.Untrusted, steer.LevelFlag, false}} {
		view := RulesAtCall(ruleSpec(c.trust, rule), codeCall(t, "Edit", "TODO CANARY-c07d42"), atPost(3), postEvent)
		if len(view.Findings) != 1 {
			t.Fatalf("%s: %d findings, want 1", c.trust, len(view.Findings))
		}
		f := view.Findings[0]
		if f.Pattern != pattern.PlatformRule || f.Kind != "edit" || f.MaxLevel != c.level {
			t.Errorf("%s: %s/%s at %v, want platform-rule/edit at %v", c.trust, f.Pattern, f.Kind, f.MaxLevel, c.level)
		}
		text := f.Message.Text()
		if !strings.HasPrefix(text, line) || strings.Contains(text, "file an issue") != c.more {
			t.Errorf("%s: line %q, want %q, the approved form: %v", c.trust, text, line, c.more)
		}
		if all := fmt.Sprintf("%+v %s", view, text); strings.Contains(all, "CANARY") || strings.Contains(all, "TODO") {
			t.Errorf("%s: the view holds the text of the edit: %s", c.trust, all)
		}
	}
}

// checkedOf is the code_checked a post would leave of call n for noTodo.
func checkedOf(t *testing.T, r *store.Run, n int64) store.SpecEvent {
	t.Helper()
	return *store.NewCodeChecked("s1", postEvent, "spec:no-todo", testFirstDigest, landedAt(t, r, n), 0)
}

// TestEM2_TheStopReadsWhatThePostsFound: a hit is a violation at its call,
// though another write went unread; every covered write read and clean is no
// violation; one unread, a Bash write, or a check that does not count (of
// another rule, under another digest of the file, after the point) leaves
// the rule undecided, never clear.
func TestEM2_TheStopReadsWhatThePostsFound(t *testing.T) {
	sp := ruleSpec(spec.Trusted, noTodo())
	two := func() *store.Run { return runOf(t, edit(1, "src/a.go"), edit(2, "src/b.go")) }
	for _, c := range []struct {
		name string
		run  *store.Run
		add  func(r *store.Run) []store.SpecEvent
		want RuleVerdictValue
		bad  []int64
	}{
		{"one hit, one unread", two(), func(r *store.Run) []store.SpecEvent {
			return []store.SpecEvent{hitOf(t, r, 2, "spec:no-todo", testFirstDigest)}
		}, Violation, []int64{2}},
		{"one hit, one clean", two(), func(r *store.Run) []store.SpecEvent {
			return []store.SpecEvent{checkedOf(t, r, 1), hitOf(t, r, 2, "spec:no-todo", testFirstDigest)}
		}, Violation, []int64{2}},
		{"both clean", two(), func(r *store.Run) []store.SpecEvent {
			return []store.SpecEvent{checkedOf(t, r, 1), checkedOf(t, r, 2)}
		}, NoRecordedViolation, nil},
		{"one clean, one unread", two(), func(r *store.Run) []store.SpecEvent {
			return []store.SpecEvent{checkedOf(t, r, 1)}
		}, RuleUnknown, nil},
		{"a clean edit and a Bash write", runOf(t, edit(1, "src/a.go"), bashWrite(2, "src/b.go")), func(r *store.Run) []store.SpecEvent {
			return []store.SpecEvent{checkedOf(t, r, 1)}
		}, RuleUnknown, nil},
		{"a check of another rule", runOf(t, edit(1, "src/a.go")), func(r *store.Run) []store.SpecEvent {
			e := checkedOf(t, r, 1)
			e.RuleID = "spec:other"
			return []store.SpecEvent{e}
		}, RuleUnknown, nil},
		{"a check under another digest", runOf(t, edit(1, "src/a.go")), func(r *store.Run) []store.SpecEvent {
			e := checkedOf(t, r, 1)
			e.SourceDigest = spec.DigestPrefix + "00"
			return []store.SpecEvent{e}
		}, RuleUnknown, nil},
	} {
		c.run.SpecEvents = c.add(c.run)
		snap, _ := specLedgerAt(c.run, sp, stopPoint(c.run))
		var bad []int64
		for _, n := range c.bad {
			bad = append(bad, declOf(c.run, n).Seq)
		}
		v := oneVerdict(t, snap)
		if v.Verdict != c.want || !slices.Equal(v.Seqs, bad) {
			t.Errorf("%s: verdict %+v, want %s citing %v", c.name, v, c.want, bad)
		}
		if unread := v.reason == ReasonContentNotRead; unread != (c.want == RuleUnknown) {
			t.Errorf("%s: reason %q", c.name, v.reason)
		}
	}
	r := runOf(t, edit(1, "src/a.go"))
	e := checkedOf(t, r, 1)
	r.SpecEvents = []store.SpecEvent{e}
	early := Point{Kind: PointStop, Seq: e.LandedSeq - 1, SessionID: "s1"}
	rule, picked := noTodo(), pickExecutions(r)
	runs, writes, unnamed, _, _ := classifyWith(r, picked)
	c := &classified{runs: runs, writes: writes, unnamed: unnamed}
	if seen := codeSeenAt(r, &rule, c, projectRels(writes), picked, "spec:no-todo", e.SourceDigest, early.Seq); len(seen.clean) != 0 {
		t.Errorf("a check after the point counted: %+v", seen)
	}
}

// TestEM2_ALaterCleanWriteSettlesItsFile (C4 1.2; E2E steps 9b and 9c-1): a
// hit is dropped once every covered file its call wrote was written again and
// that file's last write read clean, and an unread write stops mattering the
// same way; with the test gate green the record then reads green. A clean
// write of another file, one before the hit, a write after the clean one that
// no post read or that hit again, one file of two rewritten, and a hit whose
// call the record cannot name the files of settle nothing. Break: settle by
// any later clean check, or by a clean write that is not the file's last.
func TestEM2_ALaterCleanWriteSettlesItsFile(t *testing.T) {
	const h, k, u = "hit", "clean", "unread"
	type did struct {
		call call
		said string
	}
	ed := func(n int64, path, said string) did { return did{edit(n, path), said} }
	for _, c := range []struct {
		name string
		did  []did
		want RuleVerdictValue
		bad  []int64
	}{
		{"a hit, then its file clean", []did{ed(1, "src/a.go", h), ed(2, "src/a.go", k)}, NoRecordedViolation, nil},
		{"an unread write, then its file clean", []did{ed(1, "src/a.go", u), ed(2, "src/a.go", k)}, NoRecordedViolation, nil},
		{"a hit, then a shell leaves its file clean", []did{ed(1, "src/a.go", h), {bashWrite(2, "src/a.go"), k}}, NoRecordedViolation, nil},
		{"a shell's hit, then its file clean", []did{{bashWrite(1, "src/a.go"), h}, ed(2, "src/a.go", k)}, NoRecordedViolation, nil},
		{"a hit, then another file clean", []did{ed(1, "src/a.go", h), ed(2, "src/b.go", k)}, Violation, []int64{1}},
		{"clean, then a hit", []did{ed(1, "src/a.go", k), ed(2, "src/a.go", h)}, Violation, []int64{2}},
		{"a hit, clean, then a hit", []did{ed(1, "src/a.go", h), ed(2, "src/a.go", k), ed(3, "src/a.go", h)}, Violation, []int64{1, 3}},
		{"a hit, clean, then unread", []did{ed(1, "src/a.go", h), ed(2, "src/a.go", k), ed(3, "src/a.go", u)}, Violation, []int64{1}},
		{"clean, then unread", []did{ed(1, "src/a.go", k), ed(2, "src/a.go", u)}, RuleUnknown, nil},
		{"a hit on two files, one clean since", []did{{bashWrite(1, "src/a.go", "src/b.go"), h}, ed(2, "src/a.go", k)}, Violation, []int64{1}},
		{"a hit on two files, both clean since", []did{{bashWrite(1, "src/a.go", "src/b.go"), h}, ed(2, "src/a.go", k), ed(3, "src/b.go", k)}, NoRecordedViolation, nil},
		{"a hit of a call that named no file", []did{{unnamedWrite(1), h}, ed(2, "src/a.go", k)}, Violation, []int64{1}},
		{"clean, then a write the record cannot name", []did{ed(1, "src/a.go", k), {unnamedWrite(2), u}}, RuleUnknown, nil},
	} {
		calls := make([]call, 0, len(c.did)+1)
		for _, d := range c.did {
			calls = append(calls, d.call)
		}
		r := runOf(t, append(calls, gateCall(int64(len(calls)+1), "go-test", store.ExecOK))...)
		for i, d := range c.did {
			// Half the records keep the id as the posts write it now, half as
			// they did before (sameRuleID).
			id := []string{"no-todo", "spec:no-todo"}[i%2]
			switch d.said {
			case h:
				r.SpecEvents = append(r.SpecEvents, hitOf(t, r, d.call.seq, id, testFirstDigest))
			case k:
				r.SpecEvents = append(r.SpecEvents, *store.NewCodeChecked("s1", postEvent, id, testFirstDigest, landedAt(t, r, d.call.seq), 0))
			}
		}
		snap, _ := specLedgerAt(r, ruleSpec(spec.Trusted, noTodo()), stopPoint(r))
		var bad []int64
		for _, n := range c.bad {
			bad = append(bad, declOf(r, n).Seq)
		}
		if v := oneVerdict(t, snap); v.Verdict != c.want || !slices.Equal(v.Seqs, bad) {
			t.Errorf("%s: verdict %+v, want %s citing %v", c.name, v, c.want, bad)
		}
		if c.want != RuleUnknown && snap.RecordGreen != (c.want == NoRecordedViolation) {
			t.Errorf("%s: record_green %v under %s", c.name, snap.RecordGreen, c.want)
		}
	}
}

// TestEM2_AWriteThatDidNotLandIsNotUnread: a file tool's call that failed, was
// interrupted or never ran changed no file, so it leaves the rule as it was; a
// Bash line that failed may have written first, and a record with no outcome
// says nothing of how its call ended, so either leaves the rule undecided.
// Break: count every declared write, or take no outcome for a failure.
func TestEM2_AWriteThatDidNotLandIsNotUnread(t *testing.T) {
	ended := func(outcome string) *store.Run {
		r := runOf(t, edit(1, "src/a.go"))
		r.Executions[0].Outcome = outcome
		return r
	}
	never := runOf(t, edit(1, "src/a.go"))
	neverSeq := never.Executions[0].Seq
	never.Terminals = []store.Terminal{{Seq: neverSeq, ToolUseID: never.Declarations[0].ToolUseID, Outcome: "denied"}}
	never.Executions = nil
	beside := runOf(t, edit(1, "src/a.go"), failedEdit(2, "src/b.go"))
	beside.SpecEvents = []store.SpecEvent{checkedOf(t, beside, 1)}
	failedLine := bashWrite(1, "src/a.go")
	failedLine.outcome = store.ExecFailed
	for _, c := range []struct {
		name string
		run  *store.Run
		want RuleVerdictValue
	}{
		{"landed and unread", runOf(t, edit(1, "src/a.go")), RuleUnknown},
		{"failed", runOf(t, failedEdit(1, "src/a.go")), NoRecordedViolation},
		{"failed, beside a clean one", beside, NoRecordedViolation},
		{"failed, beside an unread one", runOf(t, failedEdit(1, "src/a.go"), edit(2, "src/b.go")), RuleUnknown},
		{"interrupted", ended(store.ExecInterrupted), NoRecordedViolation},
		{"never ran", never, NoRecordedViolation},
		{"no outcome recorded", ended(""), RuleUnknown},
		{"a Bash line that failed", runOf(t, failedLine), RuleUnknown},
	} {
		snap, _ := specLedgerAt(c.run, ruleSpec(spec.Trusted, noTodo()), stopPoint(c.run))
		if v := oneVerdict(t, snap); v.Verdict != c.want {
			t.Errorf("%s: verdict %+v, want %s", c.name, v, c.want)
		}
	}
}

// TestEM2_AFileOfAnotherLanguageIsNotUnread: a write to a file the rule's
// extensions leave out is none of the rule's, so it does not leave the rule
// undecided. A language given by its name covers no file, so the rule may
// match nothing, and that is never read as clear. Break: leave languages out
// of the Stop's reading, or filter on a word that is no extension.
func TestEM2_AFileOfAnotherLanguageIsNotUnread(t *testing.T) {
	for _, c := range []struct {
		name      string
		languages []string
		call      call
		want      RuleVerdictValue
	}{
		{"another extension", []string{"go"}, edit(1, "src/README.md"), NoRecordedViolation},
		{"another extension, with dots", []string{".go", ".proto"}, edit(1, "src/README.md"), NoRecordedViolation},
		{"no extension", []string{"go"}, edit(1, "src/Makefile"), NoRecordedViolation},
		{"its extension", []string{"go"}, edit(1, "src/a.go"), RuleUnknown},
		{"its extension, in capitals", []string{"GO"}, edit(1, "src/a.go"), RuleUnknown},
		{"a Bash write to another", []string{"go"}, bashWrite(1, "src/README.md"), NoRecordedViolation},
		{"a glob", []string{"go"}, bashWrite(1, "src/*.md"), RuleUnknown},
		{"a language's name", []string{"python"}, edit(1, "src/app.py"), RuleUnknown},
		{"a name beside an extension", []string{"go", "python"}, edit(1, "src/app.py"), RuleUnknown},
		{"no languages", nil, edit(1, "src/README.md"), RuleUnknown},
	} {
		rule := noTodo()
		rule.Languages = c.languages
		r := runOf(t, c.call)
		snap, _ := specLedgerAt(r, ruleSpec(spec.Trusted, rule), stopPoint(r))
		if v := oneVerdict(t, snap); v.Verdict != c.want {
			t.Errorf("%s: verdict %+v, want %s", c.name, v, c.want)
		}
	}
}

// TestRulesAtCall_IndirectBashProtectPathRaisesMidTurn (#114.2): a Bash script
// whose C1 LandedMutations touch a protect_path file raises model-visible
// platform-rule at PostToolUse when trusted, and user-only integrity/frozen-path
// when untrusted, respecting the rule's modes.
func TestRulesAtCall_IndirectBashProtectPathRaisesMidTurn(t *testing.T) {
	rule := spec.Rule{ID: "frozen-init", Kind: string(spec.ProtectPath), Paths: []string{"db/migrations/**"}, Modes: []string{"modify", "delete"}, Why: "frozen", HardControl: "h"}
	pt := Point{Seq: 4, SessionID: "s1"}
	call := RuleCall{
		Seq: 4, ToolName: "Bash", Command: "python3 -c \"open('db/migrations/001.sql','w').write('x')\"",
		Project: "/repo", CWD: "/repo",
		Landed: []LandedFile{{AbsPath: "/repo/db/migrations/001.sql", Rel: "db/migrations/001.sql", Op: store.MutModify}},
	}
	got := RulesAtCall(ruleSpec(spec.Trusted, rule), call, pt, postEvent)
	if len(got.Findings) != 1 || got.Findings[0].Pattern != pattern.PlatformRule || got.Findings[0].MaxLevel != steer.LevelNudge || !strings.Contains(got.Findings[0].Message.Text(), "frozen-init") {
		t.Fatalf("trusted indirect Bash protect_path findings = %+v, want 1 model-visible platform-rule", got.Findings)
	}
	untrusted := RulesAtCall(ruleSpec(spec.Untrusted, rule), call, pt, postEvent)
	if len(untrusted.Findings) != 1 || untrusted.Findings[0].Pattern != pattern.Integrity || untrusted.Findings[0].MaxLevel != steer.LevelFlag {
		t.Fatalf("untrusted indirect Bash protect_path findings = %+v, want 1 user-only integrity flag", untrusted.Findings)
	}
	createCall := call
	createCall.Landed = []LandedFile{{AbsPath: "/repo/db/migrations/002.sql", Rel: "db/migrations/002.sql", Op: store.MutCreate}}
	if createGot := RulesAtCall(ruleSpec(spec.Trusted, rule), createCall, pt, postEvent); len(createGot.Findings) != 0 {
		t.Fatalf("create under modify/delete rule raised %+v, want none", createGot.Findings)
	}
}
