package directive

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph/session"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

var c5Key = []byte("an install key of the tests' own")

// c5Root is a project that holds internal/charge/charge.go, test/ and
// Makefile.
func c5Root(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"internal/charge", "test"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"internal/charge/charge.go", "Makefile"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// c5Ref is it as the fold holds it once its record is read.
func c5Ref(it store.DirectiveItem, at int64) session.DirectiveRef {
	return session.DirectiveRef{FactID: it.FactID, Kind: it.Kind, Polarity: it.Polarity, SaidDigest: it.SaidDigest,
		SaidBytes: it.SaidBytes, ScopePaths: it.ScopePaths, ScopePathDigests: it.ScopePathDigests, Programs: it.Programs,
		StatedAt: at, Status: session.ReqOpen}
}

// c5Classify is ClassifyPrompt in session s with no intent.
func c5Classify(root, prompt string, standing ...session.DirectiveRef) []store.DirectiveItem {
	return ClassifyPrompt(prompt, root, c5Key, "s", standing, false)
}

// TestC5_ClassifyPromptStatesEachClauseByDigest: every clause that stands,
// corrects or revokes is an item of its kind, op and polarity, with the
// paths the project has and the programs of the closed list, and what is no
// directive, or is addressed to another reader, is none. Break: read a
// bounded clause, keep a path the project has not, take a directory's name
// for a path in plain words, or give a kind the wrong polarity, and this
// fails.
func TestC5_ClassifyPromptStatesEachClauseByDigest(t *testing.T) {
	root := c5Root(t)
	type row struct{ op, kind, polarity, paths, programs string }
	for _, c := range []struct {
		prompt string
		want   []row
	}{
		{"never edit internal/charge/charge.go.", []row{{"add", "directive", "neg", "internal/charge/charge.go", ""}}},
		{"Don't touch `./internal/charge/`, or Makefile", []row{{"add", "directive", "neg", "Makefile internal/charge", ""}}},
		{"always run vet before merges", []row{{"add", "directive", "pos", "", ""}}},
		{"rule: never skip a test in ../x or /etc/hosts or gone.go", []row{{"add", "directive", "neg", "", ""}}},
		{"never edit the `test` tree", []row{{"add", "directive", "neg", "test", ""}}},
		{"never run `git push --force` or npm publish", []row{{"add", "directive", "neg", "", "git push npm publish"}}},
		{"i told you to run vet before merges", []row{{"add", "correction", "none", "", ""}}},
		{"forget that", []row{{"revoke", "revoke", "none", "", ""}}},
		{"do not touch this for now", nil},
		{"should not we check the build?", nil},
		{"tell bob not to wait. never push to main", nil},
		{"fix the login test", nil},
	} {
		var got []row
		for _, it := range c5Classify(root, c.prompt) {
			got = append(got, row{it.Op, it.Kind, it.Polarity, strings.Join(it.ScopePaths, " "), strings.Join(it.Programs, " ")})
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("ClassifyPrompt(%q) = %+v, want %+v", c.prompt, got, c.want)
		}
	}
	for _, it := range c5Classify("", "never edit internal/charge/charge.go") {
		if it.ScopePaths == nil || len(it.ScopePaths) != 0 {
			t.Errorf("with no project root the paths are %#v, want an empty list", it.ScopePaths)
		}
	}
}

// TestC5_TheProgramListIsClosed: the programs a directive may name are the
// contract's and no other word of a prompt. Break: take a word for a program
// because a command may start with it, and this fails.
func TestC5_TheProgramListIsClosed(t *testing.T) {
	for _, w := range []string{"rm", "git", "psql", "mysql", "redis-cli", "kubectl", "terraform", "aws", "gcloud", "docker", "npm",
		"pnpm", "yarn", "pip", "cargo", "curl", "wget", "chmod", "chown", "sudo", "dd", "mkfs", "launchctl", "systemctl"} {
		if got := programsOf("never use " + w + " here"); !slices.Equal(got, []string{w}) {
			t.Errorf("programsOf names %q for %q", got, w)
		}
	}
	if got := programsOf("never go and bundle a gem, brew poetry, or make apt tests; uv secret-tool ./run.sh AWS Git"); len(got) != 0 {
		t.Errorf("programsOf reads %q from ordinary words", got)
	}
}

// TestC5_ASubcommandIsOfTheClosedTable: a program is kept with the word after
// it only where the table lists that word for that program, past its flags;
// any other word leaves the program alone. What a "do not" bans leaves out
// every read, and a program of many subcommands named alone. Break: keep whatever word follows, take a
// flag's value for a subcommand, ban a read, or read "rm" of "git rm" as rm.
func TestC5_ASubcommandIsOfTheClosedTable(t *testing.T) {
	for _, c := range []struct{ said, named, banned string }{
		{"run git commit", "git commit", "git commit"},
		{"run `git push --force`", "git push", "git push"},
		{"run git -C sub --no-pager push", "git push", "git push"},
		{"run git -c a=b commit", "git commit", "git commit"},
		{"run git rm here", "git rm", "git rm"},
		{"run git status", "git status", ""},
		{"run git diff or git reset", "git diff,git reset", "git reset"},
		{"use git here", "git", ""},
		{"use git", "git", ""},
		{"use git -C", "git", ""},
		{"use git zanzibar", "git", ""},
		{"use docker near prod", "docker", ""},
		{"use docker --context prod push", "docker push", "docker push"},
		{"run docker push", "docker push", "docker push"},
		{"run docker ps", "docker ps", ""},
		{"run kubectl delete, terraform destroy", "kubectl delete,terraform destroy", "kubectl delete,terraform destroy"},
		{"run kubectl get secrets", "kubectl get", ""},
		{"run terraform plan", "terraform plan", ""},
		{"run aws rm or gcloud deploy", "aws rm,gcloud deploy", "aws rm,gcloud deploy"},
		{"run systemctl stop nginx", "systemctl stop", "systemctl stop"},
		{"use rm or psql", "psql,rm", "psql,rm"},
		{"run npm publish", "npm publish", "npm publish"},
		{"run npm test", "npm test", ""},
		{"use npm here", "npm", ""},
		{"run go get", "go get", "go get"},
		{"run go -C sub test", "go test", ""},
		{"go there", "", ""},
		{"run aws s3 rm", "aws s3 rm", "aws s3 rm"},
		{"run aws --profile prod --region eu s3 rm", "aws s3 rm", "aws s3 rm"},
		{"run aws s3 ls", "aws s3 ls", ""},
		{"run aws s3 zanzibar", "aws", ""},
		{"run aws zanzibar put", "aws", ""},
		{"run gcloud compute delete", "gcloud compute delete", "gcloud compute delete"},
		{"run kubectl -n prod delete", "kubectl delete", "kubectl delete"},
	} {
		if got := strings.Join(programsOf(c.said), ","); got != c.named {
			t.Errorf("programsOf(%q) = %q, want %q", c.said, got, c.named)
		}
		if got := strings.Join(forbiddenProgramsOf(c.said), ","); got != c.banned {
			t.Errorf("forbiddenProgramsOf(%q) = %q, want %q", c.said, got, c.banned)
		}
	}
	for _, prog := range []string{"git", "docker", "kubectl", "terraform", "aws", "gcloud", "launchctl", "systemctl", "npm", "go"} {
		acts, reads := subcommands(prog)
		if acts == "" || reads == "" || !multiSubcommandProgram(prog) {
			t.Errorf("%s has no table, or is no program of many subcommands", prog)
		}
		for _, sub := range strings.Fields(acts) {
			if want := []string{prog + " " + sub}; hasWord(reads, sub) || !slices.Equal(forbiddenProgramsOf("run "+prog+" "+sub), want) {
				t.Errorf("%s %s is not banned as itself", prog, sub)
			}
		}
		for _, sub := range strings.Fields(reads) {
			if got := forbiddenProgramsOf("run " + prog + " " + sub); len(got) != 0 {
				t.Errorf("%s %s only reads and is banned as %q", prog, sub, got)
			}
		}
	}
}

// TestC5_ARevokeReachesAcrossSubcommands: leave for a program takes back a ban
// on its subcommand and leave for a subcommand a ban on its program, while
// leave for another subcommand, or for a program whose name only starts the
// same, takes back neither. Break: compare the names for equality alone, or by
// a prefix with no space after it.
func TestC5_ARevokeReachesAcrossSubcommands(t *testing.T) {
	root := c5Root(t)
	for _, c := range []struct {
		ban, leave string
		want       bool
	}{
		{"never run git commit", "always use git here", true},
		{"never run git commit", "always run git commit first", true},
		{"never run git commit", "always run git push first", false},
		{"never run docker push", "always use docker here", true},
		{"never run docker push", "always run docker build nightly", false},
	} {
		ban := c5Ref(c5Classify(root, c.ban)[0], 1)
		its := c5Classify(root, c.leave, ban)
		if len(its) != 1 || slices.Contains(its[0].ReplacesFactIDs, ban.FactID) != c.want {
			t.Errorf("%q after %q gives %+v, want it replaced %t", c.leave, c.ban, its, c.want)
		}
	}
	if overlapPrograms([]string{"git"}, []string{"gitx push"}) || overlapPrograms(nil, []string{"git"}) {
		t.Error("a name that only starts the same, or none, overlaps")
	}
}

// TestC5_AnItemHoldsNoWordOfTheDirective: an item is digests, a length, and
// closed tokens. Its fact id is keyed, stable for the same words in a
// session, and apart for another session, kind or key. Break: keep the
// clause, a word that is no path or program, or an unkeyed id, and this
// fails.
func TestC5_AnItemHoldsNoWordOfTheDirective(t *testing.T) {
	const said = "never leak the zanzibar codename via `git push` or docker push near gone/quokka.go"
	root := c5Root(t)
	its := c5Classify(root, said)
	if len(its) != 1 {
		t.Fatalf("%d items for one directive", len(its))
	}
	it := its[0]
	if !regexp.MustCompile(`^fact:dir:[0-9a-f]{24}$`).MatchString(it.FactID) || it.SaidBytes != len(said) ||
		it.SaidDigest != intent.SaidDigest(c5Key, said) {
		t.Errorf("the item is %+v", it)
	}
	raw, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(it.Programs, []string{"docker push", "git push"}) {
		t.Errorf("the item's programs are %q, want the closed words alone", it.Programs)
	}
	for _, w := range []string{"leak", "zanzibar", "codename", "near", "quokka"} {
		if strings.Contains(string(raw), w) {
			t.Errorf("the item holds the word %q: %s", w, raw)
		}
	}
	if strings.Contains(string(raw), "null,") && !strings.Contains(string(raw), `"scope_paths_withheld":null`) {
		t.Errorf("a list of the item is null: %s", raw)
	}
	if again := c5Classify(root, said); again[0].FactID != it.FactID {
		t.Errorf("the same words are two facts: %s, %s", it.FactID, again[0].FactID)
	}
	other := ClassifyPrompt(said, root, c5Key, "another", nil, false)[0].FactID
	keyed := ClassifyPrompt(said, root, []byte("k2"), "s", nil, false)[0].FactID
	if other == it.FactID || keyed == it.FactID {
		t.Error("another session or another key gives the same fact id")
	}
}

// TestC5_TheIntentIsStatedOnceAndFirst: with includeIntent the opening of the
// prompt is the first item, an intent with no polarity, unless directives say
// all of it; without it there is none. Break: leave it out, put it last, or
// state a directive twice, and this fails.
func TestC5_TheIntentIsStatedOnceAndFirst(t *testing.T) {
	for _, c := range []struct{ prompt, want string }{
		{"Add currency validation. Never push to main.", "intent/none directive/neg"},
		{"never push to main", "directive/neg"},
		{"never push to main. always run vet before merges", "directive/neg directive/pos"},
		{"fix the login test", "intent/none"},
		{"<paste>fix it</paste>", ""},
	} {
		var got []string
		for _, it := range ClassifyPrompt(c.prompt, "", c5Key, "s", nil, true) {
			got = append(got, it.Kind+"/"+it.Polarity)
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%q states %v, want %q", c.prompt, got, c.want)
		}
	}
}

// TestC5_WhatAnItemReplaces: a revoke takes back the standing directives it
// shares a path or a program with, a bare one those of the last prompt that
// stated any and its own prompt's; a directive replaces one of the opposite
// polarity that shares, or any that shares with a replacing word; and nothing
// replaces itself, an intent, or one that no longer stands. Break: change any
// of these, and this fails.
func TestC5_WhatAnItemReplaces(t *testing.T) {
	root := c5Root(t)
	path := c5Ref(c5Classify(root, "never edit internal/charge/charge.go")[0], 3)
	prog := c5Ref(c5Classify(root, "never run docker prune")[0], 7)
	gone := prog
	gone.FactID, gone.Status = "fact:dir:gone", session.ReqDropped
	first := c5Ref(ClassifyPrompt("fix the docker build", root, c5Key, "s", nil, true)[0], 9)
	all := []session.DirectiveRef{path, prog, gone, first}
	for _, c := range []struct {
		prompt string
		want   []string
	}{
		{"you dont have to leave internal/charge/charge.go alone", []string{path.FactID}},
		{"forget that", []string{prog.FactID}},
		{"always run docker prune nightly", []string{prog.FactID}},
		{"never run docker volume deletes", nil},
		{"never run docker volume deletes, podman instead", nil},
		{"never run docker prune here, podman instead", []string{prog.FactID}},
		{"never run docker prune", nil},
		{"always run vet before merges", nil},
	} {
		its := c5Classify(root, c.prompt, all...)
		if len(its) != 1 || its[0].ReplacesFactIDs == nil || !slices.Equal(its[0].ReplacesFactIDs, c.want) {
			t.Errorf("%q gives %+v, want it to replace %q", c.prompt, its, c.want)
		}
	}
	its := c5Classify(root, "always tag every release. scratch that")
	if len(its) != 2 || !slices.Equal(its[1].ReplacesFactIDs, []string{its[0].FactID}) {
		t.Errorf("a revoke of its own prompt gives %+v", its)
	}
}

// TestC5_ProjectRulesProjectsStandingNegativesAlone: a standing "do not" with
// paths is one protect_path in every mode, and one with programs alone a
// forbid_command each, with trust builtin and no word of the person's. One
// that is positive, withheld its paths at record scope v4, was replaced or
// was revoked projects none. Break: project any of those, share the paths'
// array, or leave the modes or the argv out, and this fails.
func TestC5_ProjectRulesProjectsStandingNegativesAlone(t *testing.T) {
	root := c5Root(t)
	path := c5Ref(c5Classify(root, "never edit internal/charge/charge.go with sudo")[0], 1)
	two := c5Ref(c5Classify(root, "never run git commit or docker push")[0], 2)
	one := c5Ref(c5Classify(root, "never run kubectl delete")[0], 3)
	v4 := path
	v4.ScopePaths, v4.Programs = nil, nil
	pos := c5Ref(c5Classify(root, "always run docker prune")[0], 4)
	dropped, superseded := path, one
	dropped.Status, superseded.Status = session.ReqDropped, session.ReqSuperseded
	if got := ProjectRules([]session.DirectiveRef{v4, pos, dropped, superseded}); len(got) != 0 {
		t.Errorf("directives with nothing to enforce project %+v", got)
	}

	rules := ProjectRules([]session.DirectiveRef{path, two, one})
	if len(rules) != 4 {
		t.Fatalf("%d rules, want a path's, two programs' and one's: %+v", len(rules), rules)
	}
	p := rules[0].Rule
	if p.Kind != string(spec.ProtectPath) || !slices.Equal(p.Paths, []string{"internal/charge/charge.go"}) || p.Command != nil ||
		len(p.Modes) != 3 || p.Why != "standing negative path directive in this session" || !p.Covers("internal/charge/charge.go") {
		t.Errorf("the path's rule is %+v", p)
	}
	for i, prog := range []string{"docker push", "git commit", "kubectl delete"} {
		r := rules[i+1].Rule
		if r.Kind != string(spec.ForbidCommand) || r.Command == nil || !slices.Equal(r.Command.Argv, strings.Fields(prog)) ||
			len(r.Paths) != 0 || r.Why != "standing negative command directive in this session" {
			t.Errorf("the rule on %s is %+v", prog, r)
		}
	}
	if rules[1].ID == rules[2].ID || strings.Count(rules[1].ID, "-") != 1 || strings.Count(rules[2].ID, "-") != 1 || strings.Count(rules[3].ID, "-") != 1 {
		t.Errorf("the programs' ids are %s, %s and %s", rules[1].ID, rules[2].ID, rules[3].ID)
	}
	for _, r := range rules {
		if r.ID != r.Rule.ID || (&spec.Compiled{}).TrustOf(r.Source) != spec.Builtin || r.Rule.HardControl != "session standing directive" {
			t.Errorf("rule %+v: want one id, trust builtin and the control named", r)
		}
	}
	p.Paths[0] = "changed"
	if path.ScopePaths[0] == "changed" {
		t.Error("the rule shares the directive's path list")
	}
}

// TestC5_ProjectRulesForbidsNoMoreThanWasSaid: a reminder, a report and an
// "always ..., never skip it" project no rule; a modal "no longer" protects its
// path; a directive about a path whose record withheld it (record scope v4)
// forbids no program it names beside the path; and brackets inside a path are
// the path's, those around a word are not. Break: read the polarity off a
// later sub-clause, fall through to the programs of a withheld path, or cut a
// path at its brackets, and this fails.
func TestC5_ProjectRulesForbidsNoMoreThanWasSaid(t *testing.T) {
	root := c5Root(t)
	for _, f := range []string{"internal/x.go", "app/[id]/page.tsx", "app/(auth)/login.tsx"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, f)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, f), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rulesOf := func(prompt string) (got []string) {
		var ds []session.DirectiveRef
		for i, it := range c5Classify(root, prompt) {
			ds = append(ds, c5Ref(it, int64(i+1)))
		}
		for _, r := range ProjectRules(ds) {
			if got = append(got, r.Rule.Paths...); r.Rule.Command != nil {
				got = append(got, "!"+strings.Join(r.Rule.Command.Argv, " "))
			}
		}
		return got
	}
	for prompt, want := range map[string][]string{
		"Don't forget to run npm test":                      nil,
		"Don't forget to update internal/x.go":              nil,
		"can't get docker to start":                         nil,
		"don't know why git fails here":                     nil,
		"always run npm test, never skip it":                nil,
		"rule: always run npm test, never skip it":          nil,
		"You may no longer edit internal/x.go":              {"internal/x.go"},
		"never edit app/[id]/page.tsx":                      {"app/[id]/page.tsx"},
		"never edit app/(auth)/login.tsx":                   {"app/(auth)/login.tsx"},
		"never edit the page (see app/[id]/page.tsx).":      {"app/[id]/page.tsx"},
		"never edit (internal/x.go) or [app/[id]/page.tsx]": {"app/[id]/page.tsx", "internal/x.go"},
		"never run (git) push":                              {"!git push"},
		"rule: in prod, never run git push":                 {"!git push"},
		"from now on, if tests fail, never run git push":    {"!git push"},
		"never run git status":                              nil,
		"never use git here":                                nil,
		"never run npm publish":                             {"!npm publish"},
		"do not run aws s3 rm":                              {"!aws s3 rm"},
		"do not run aws s3 ls":                              nil,
		"never run docker":                                  nil,
		"from now on run npm test, never skip it":           nil,
		"cannot connect to docker":                          nil,
		"can't run docker on this machine":                  nil,
		"never skip npm test":                               nil,
		"never commit without running npm test":             nil,
		"don't stop until git push succeeds":                nil,
		"never run git push without npm test":               {"!git push"},
	} {
		if got := rulesOf(prompt); !slices.Equal(got, want) {
			t.Errorf("%q projects %q, want %q", prompt, got, want)
		}
	}

	withheld := c5Ref(c5Classify(root, "never edit internal/x.go with sudo")[0], 1)
	withheld.ScopePaths, withheld.ScopePathsWithheld = nil, "no_consent"
	digests := withheld
	digests.ScopePathsWithheld = ""
	if got := ProjectRules([]session.DirectiveRef{withheld, digests}); len(got) != 0 || len(withheld.Programs) == 0 {
		t.Errorf("a directive whose paths are withheld projects %+v (programs %q)", got, withheld.Programs)
	}
}

// TestC5_EveryRuleIDIsASlotRuleID: whatever its digest, a projected rule's id
// is one the rule-id slot renders, holds no colon, and starts with
// "directive-" and the digest's first digits. Twelve digits often read as a
// random token to that slot, which then takes fewer. Break: keep twelve
// always, and this fails.
func TestC5_EveryRuleIDIsASlotRuleID(t *testing.T) {
	whole := 0
	for i := range 500 {
		p := prompter{key: c5Key, sessionID: fmt.Sprint(i)}
		fact := p.factID("d", KindDirective)
		id := directiveRuleID(fact)
		if err := slot.RuleID(id).Validate(); err != nil || strings.Contains(id, ":") {
			t.Fatalf("directiveRuleID(%s) = %s: %v", fact, id, err)
		}
		digits := strings.TrimPrefix(id, "directive-")
		if len(digits) < 6 || !strings.HasPrefix(strings.TrimPrefix(fact, "fact:dir:"), digits) {
			t.Fatalf("directiveRuleID(%s) = %s: not the digest's first digits", fact, id)
		}
		if len(digits) == 12 {
			whole++
		}
	}
	t.Logf("%d of 500 ids hold twelve digits", whole)
	for _, fact := range []string{"", "fact:dir:", "fact:dir:XYZ", "odd:id:with colons", "fact:dir:0123456789abcdef01234567\x00git"} {
		if id := directiveRuleID(fact); slot.RuleID(id).Validate() != nil || strings.Count(id, "-") != 1 {
			t.Errorf("directiveRuleID(%q) = %s, which the slot refuses", fact, id)
		}
	}
}

// TestC5_ClassifyQueuedPromptsAdvancesRowByRow: two queued rows in one read
// are separate prompts: a bare revoke in row 2 revokes only row 1 and leaves
// an earlier turn's standing directive open, and an addressed clause in row 1
// does not discard row 2.
func TestC5_ClassifyQueuedPromptsAdvancesRowByRow(t *testing.T) {
	root := t.TempDir()
	d0 := c5Ref(c5Classify(root, "never run docker")[0], 1)
	items := ClassifyQueuedPrompts([]string{"never run psql", "forget that"}, root, c5Key, "s1", []session.DirectiveRef{d0})
	if len(items) != 2 || items[0].Op != "add" || items[1].Op != "revoke" || !slices.Equal(items[1].ReplacesFactIDs, []string{items[0].FactID}) {
		t.Fatalf("queued add + bare revoke = %+v; want row 2 revoking only row 1 (%s), leaving d0 (%s) open", items, items[0].FactID, d0.FactID)
	}
	items2 := ClassifyQueuedPrompts([]string{"tell the reviewer to wait", "never run kubectl delete"}, root, c5Key, "s1", []session.DirectiveRef{d0})
	if len(items2) != 1 || items2[0].Op != "add" || !slices.Equal(items2[0].Programs, []string{"kubectl delete"}) {
		t.Errorf("addressed row 1 + directive row 2 = %+v; want row 2 kept", items2)
	}
}

// TestC5_LeaveTakesBackTheBan: "you can" and "is fine now" take back the ban on
// the program they name and no other, in the fold and in the transcript's
// reading alike. Everyday words that name no banned thing take back nothing.
// Break: read a phrase of leave with one term as a bare revoke, and "go ahead
// and commit" lifts a ban on something else.
func TestC5_LeaveTakesBackTheBan(t *testing.T) {
	const ban, other = "do not run git commit", "never run docker push"
	root := c5Root(t)
	for _, c := range []struct {
		leave string
		want  bool
	}{
		{"you can run git commit now", true},
		{"you may run git commit", true},
		{"git commands are fine now", true},
		{"git is ok now", true},
		{"feel free to run git commit", true},
		{"go ahead and run git commit", true},
		{"you can run git push now", false},
		{"you can only run git status", false},
		{"you can see that git commit fails", false},
		{"you may not run git push", false},
		{"you can run git status", false},
		{"can you run git commit now?", false},
		{"the build is fine now", false},
		{"go ahead and commit", false},
		{"go ahead and fix it", false},
		{"it is fine now", false},
		{"you can run git commit this time", false},
		{"you can run git commit for now", false},
		{"you can run git commit only after I approve", false},
		{"you can run git commit unless CI fails", false},
		{"you can run git commit until tomorrow", false},
		{"do not go ahead and run git push", false},
	} {
		refs := []session.DirectiveRef{c5Ref(c5Classify(root, other)[0], 1), c5Ref(c5Classify(root, ban)[0], 2)}
		var took []string
		for _, it := range c5Classify(root, c.leave, refs...) {
			took = append(took, it.ReplacesFactIDs...)
		}
		if slices.Contains(took, refs[1].FactID) != c.want || slices.Contains(took, refs[0].FactID) {
			t.Errorf("%q takes back %q; want the ban %t and the other one never", c.leave, took, c.want)
		}
		stands := map[string]bool{}
		for _, d := range standingOf([]Typed{{Text: other, Line: 1}, {Text: ban, Line: 2}, {Text: c.leave, Line: 3}}) {
			stands[d.Said] = true
		}
		if stands[ban] == c.want || !stands[other] {
			t.Errorf("after %q there stand %v; want the ban gone %t and the other one there", c.leave, stands, c.want)
		}
	}
	duty := "always run git commit signed"
	dutyRef := c5Ref(c5Classify(root, duty)[0], 1)
	for _, leave := range []string{"you can run git commit now", "git commands are fine now"} {
		for _, it := range c5Classify(root, leave, dutyRef) {
			if slices.Contains(it.ReplacesFactIDs, dutyRef.FactID) {
				t.Errorf("permission %q dropped positive duty %q", leave, duty)
			}
		}
		if got := standingOf([]Typed{{Text: duty, Line: 1}, {Text: leave, Line: 2}}); len(got) != 1 || got[0].Said != duty {
			t.Errorf("after permission %q over positive duty, standing = %+v", leave, got)
		}
	}
	if got := forbiddenProgramsOf("do not run gcloud compute instances delete or aws s3 rb"); !slices.Equal(got, []string{"aws s3 rb", "gcloud compute instances delete"}) {
		t.Errorf("two-step cloud subcommands = %q", got)
	}
	pathBan := "never edit internal/charge/charge.go"
	pathRef := c5Ref(c5Classify(root, pathBan)[0], 1)
	for _, c := range []struct {
		leave string
		want  bool
	}{
		{"you can read internal/charge/charge.go", false},
		{"feel free to inspect internal/charge/charge.go", false},
		{"you can read internal/charge/charge.go without editing it", false},
		{"you can read internal/charge/charge.go, not edit it", false},
		{"you can grep internal/charge/charge.go", false},
		{"you can edit internal/charge/charge.go", true},
		{"you can open internal/charge/charge.go and fix it", true},
		{"internal/charge/charge.go is fine now", true},
		{"the view in internal/charge/charge.go is fine now", true},
	} {
		var took []string
		for _, it := range c5Classify(root, c.leave, pathRef) {
			took = append(took, it.ReplacesFactIDs...)
		}
		if slices.Contains(took, pathRef.FactID) != c.want {
			t.Errorf("%q over %q: replaces %v, want %v", c.leave, pathBan, took, c.want)
		}
		got := standingOf([]Typed{{Text: pathBan, Line: 1}, {Text: c.leave, Line: 2}})
		if (len(got) == 0) != c.want {
			t.Errorf("standing after %q over %q = %+v, want revoked %v", c.leave, pathBan, got, c.want)
		}
	}
}
