package acceptance

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
)

// lv2Client is the hooks' environment: a terminal's Claude Code at a version
// every note's floor admits. stAgent, 2.1.280, is under the floor of a Stop's
// (2.1.354), so with it no Stop could ever hold. RASHOMON_HOLDOUT is emptied
// and never "off": off would hide the 0% default that Steps 2 and 9a are for.
var lv2Client = []string{"AI_AGENT=claude-code_2-1-400_harness", "CI=", "CLAUDE_PROJECT_DIR=", "RASHOMON_HOLDOUT="}

func lv2Write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func lv2Read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// ran runs one command that is no rashomon, in dir, and returns its exit code
// and what it said on both streams, and on stdout alone.
func (w *lv2World) ran(dir, stdin, name string, args ...string) (code int, both, stdout string) {
	w.t.Helper()
	var out, all bytes.Buffer
	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Stdin = dir, strings.NewReader(stdin)
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=", "PYTHONDONTWRITEBYTECODE=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=dev", "GIT_COMMITTER_NAME=dev", "GIT_AUTHOR_EMAIL=dev@example.com", "GIT_COMMITTER_EMAIL=dev@example.com")
	cmd.Stdout, cmd.Stderr = &out, &all
	if err := cmd.Run(); err != nil && cmd.ProcessState == nil {
		w.t.Fatalf("starting %s: %v", name, err)
	}
	return cmd.ProcessState.ExitCode(), out.String() + all.String(), out.String()
}

// must is ran's stdout, and any exit but 0 ends the step.
func (w *lv2World) must(dir, stdin, name string, args ...string) string {
	w.t.Helper()
	code, both, stdout := w.ran(dir, stdin, name, args...)
	if code != 0 {
		w.t.Fatalf("%s %v in %s: exit %d\n%s", filepath.Base(name), args, filepath.Base(dir), code, both)
	}
	return strings.TrimRight(stdout, "\n")
}

func (w *lv2World) git(dir string, args ...string) string {
	w.t.Helper()
	return w.must(dir, "", "git", args...)
}

// lv2Session is one Claude Code session as its hooks see it.
type lv2Session struct {
	w          *lv2World
	e          *env
	id, prompt string
	transcript string
	calls      int
	last       string // the uuid of the transcript's last row
}

// session opens a session: its transcript's path and its SessionStart.
func (w *lv2World) session(e *env, id string) *lv2Session {
	w.t.Helper()
	s := &lv2Session{w: w, e: e, id: id, transcript: filepath.Join(e.configDir, "projects", "billing-go", id+".jsonl")}
	lv2Write(w.t, s.transcript, "")
	s.probe("start", map[string]any{"source": "startup"})
	return s
}

func (s *lv2Session) payload(event string, extra map[string]any) string {
	s.w.t.Helper()
	p := map[string]any{"hook_event_name": event, "session_id": s.id, "transcript_path": s.transcript, "cwd": s.w.a, "permission_mode": "default"}
	if s.prompt != "" {
		p["prompt_id"] = s.prompt
	}
	for k, v := range extra {
		p[k] = v
	}
	b, err := json.Marshal(p)
	if err != nil {
		s.w.t.Fatal(err)
	}
	return string(b)
}

// lv2Out is what a hook prints for Claude Code.
type lv2Out struct {
	Specific struct {
		Context  string `json:"additionalContext"`
		Decision string `json:"permissionDecision"`
		Reason   string `json:"permissionDecisionReason"`
	} `json:"hookSpecificOutput"`
}

// command is one hook's process, not started yet.
func (s *lv2Session) command(payload string, verb ...string) *exec.Cmd {
	s.w.t.Helper()
	return s.e.command(payload, lv2Client, append(verb, s.e.installArgs()...)...)
}

func (s *lv2Session) parse(r result, verb string) lv2Out {
	s.w.t.Helper()
	if r.exitCode != 0 {
		s.w.t.Fatalf("%s: exit %d, stderr %q", verb, r.exitCode, r.stderr)
	}
	var out lv2Out
	if r.stdout != "" {
		if err := json.Unmarshal([]byte(r.stdout), &out); err != nil {
			s.w.t.Fatalf("%s printed %q, which is not one JSON object: %v", verb, r.stdout, err)
		}
	}
	return out
}

func (s *lv2Session) run(payload string, verb ...string) lv2Out {
	s.w.t.Helper()
	return s.parse(s.e.wait(s.command(payload, verb...)), strings.Join(verb, " "))
}

func (s *lv2Session) probe(phase string, extra map[string]any) string {
	s.w.t.Helper()
	return s.run(s.payload("Session"+strings.ToUpper(phase[:1])+phase[1:], extra), "probe", phase).Specific.Context
}

// row appends one row to the transcript, chained to the last. A boundary has
// no parent, as Claude Code writes one.
func (s *lv2Session) row(fields map[string]any) {
	s.w.t.Helper()
	s.calls++
	id := fmt.Sprintf("%s-row-%d", s.id, s.calls)
	fields["uuid"], fields["parentUuid"], fields["sessionId"] = id, any(s.last), s.id
	if s.last == "" || fields["subtype"] == "compact_boundary" {
		fields["parentUuid"] = nil
	}
	s.last = id
	b, err := json.Marshal(fields)
	if err != nil {
		s.w.t.Fatal(err)
	}
	f, err := os.OpenFile(s.transcript, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		s.w.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		s.w.t.Fatal(err)
	}
}

// turn starts a turn: the prompt's row in the transcript, under the origin
// that says a person typed it, and the payload of its UserPromptSubmit.
func (s *lv2Session) turn(id, text string) string {
	s.w.t.Helper()
	s.prompt = id
	s.row(map[string]any{"type": "user", "promptId": id, "origin": map[string]any{"kind": "human"}, "message": map[string]any{"role": "user", "content": text}})
	return s.payload("UserPromptSubmit", map[string]any{"prompt": text})
}

// say is a turn's prompt sent through its hook, and what the agent is told.
func (s *lv2Session) say(id, text string) string {
	s.w.t.Helper()
	return s.run(s.turn(id, text), "recap", "pending").Specific.Context
}

// stop ends the turn on last and returns what keeps the agent working, ""
// where it is let go.
func (s *lv2Session) stop(last string) string {
	s.w.t.Helper()
	return s.run(s.payload("Stop", map[string]any{"stop_hook_active": false, "last_assistant_message": last}), "recap").Specific.Context
}

// tool is the fields of one call by actor, "" for the main agent. A subagent
// has its parent's prompt id and a transcript of its own.
func (s *lv2Session) tool(actor, tool string, input map[string]any) map[string]any {
	s.calls++
	p := map[string]any{"tool_name": tool, "tool_input": input, "tool_use_id": fmt.Sprintf("toolu_%s_%d", s.id, s.calls)}
	if actor != "" {
		p["agent_id"], p["agent_type"] = actor, "general-purpose"
		p["transcript_path"] = filepath.Join(strings.TrimSuffix(s.transcript, ".jsonl"), "subagents", actor+".jsonl")
	}
	return p
}

// attempt is a PreToolUse alone: what a call that is refused comes to.
func (s *lv2Session) attempt(actor, tool string, input map[string]any) lv2Out {
	s.w.t.Helper()
	return s.run(s.payload("PreToolUse", s.tool(actor, tool, input)), "hook")
}

// call is a whole tool call: the hook before it, the act itself, done for
// real, and the hook after it. It returns what each hook told the agent.
func (s *lv2Session) call(actor, tool string, input map[string]any, act func() (response map[string]any, failed string)) (pre, post string) {
	s.w.t.Helper()
	fields := s.tool(actor, tool, input)
	before := s.run(s.payload("PreToolUse", fields), "hook")
	if before.Specific.Decision == "deny" {
		s.w.t.Fatalf("%s %v was refused: %s", tool, input, before.Specific.Reason)
	}
	response, failed := act()
	event := "PostToolUse"
	fields["tool_response"], fields["duration_ms"] = response, 40
	if failed != "" {
		event = "PostToolUseFailure"
		delete(fields, "tool_response")
		fields["error"], fields["is_interrupt"] = failed, false
	}
	return before.Specific.Context, s.run(s.payload(event, fields), "post").Specific.Context
}

// edit is an Edit of path in billing-go that replaces was, once.
func (s *lv2Session) edit(actor, path, was, now string) (pre, post string) {
	s.w.t.Helper()
	file := filepath.Join(s.w.a, path)
	return s.call(actor, "Edit", map[string]any{"file_path": file, "old_string": was, "new_string": now}, func() (map[string]any, string) {
		body := lv2Read(s.w.t, file)
		if n := strings.Count(body, was); n != 1 {
			s.w.t.Fatalf("premise: %s holds the text to replace %d times:\n%s", path, n, was)
		}
		lv2Write(s.w.t, file, strings.Replace(body, was, now, 1))
		return map[string]any{"filePath": file, "oldString": was, "newString": now}, ""
	})
}

// create is a Write of a new file in billing-go.
func (s *lv2Session) create(actor, path, body string) {
	s.w.t.Helper()
	file := filepath.Join(s.w.a, path)
	s.call(actor, "Write", map[string]any{"file_path": file, "content": body}, func() (map[string]any, string) {
		lv2Write(s.w.t, file, body)
		return map[string]any{"type": "create", "filePath": file, "content": body}, ""
	})
}

// bash runs line for real and gives the hooks its real output, so that no
// gate here is green on this file's word. wants is whether it should succeed.
func (s *lv2Session) bash(actor, line string, wants bool) (post string) {
	s.w.t.Helper()
	_, post = s.call(actor, "Bash", map[string]any{"command": line}, func() (map[string]any, string) {
		code, both, _ := s.w.ran(s.w.a, "", "sh", "-c", line)
		if (code == 0) != wants {
			s.w.t.Fatalf("premise: %q exits %d\n%s", line, code, both)
		}
		if code != 0 {
			return nil, fmt.Sprintf("Exit code %d\n%s", code, both)
		}
		return map[string]any{"stdout": both, "stderr": "", "interrupted": false}, ""
	})
	return post
}

// of is the session's ordered records of one type.
func (s *lv2Session) of(typ string) []record {
	s.w.t.Helper()
	return recordsOfType(s.e.read(s.id, "records.ndjson"), typ)
}

func lv2Num(r record, key string) int64 {
	v, ok := nested(r, key)
	n, isNum := v.(float64)
	if !ok || !isNum {
		return -1
	}
	return int64(n)
}

// ruleSeqs is the landed_seq of each spec_event of the rule with the reason:
// "rule_hit" or "code_checked". A refusal before the call has 0 there. The
// record's own seq is the store's and is never 0.
func (s *lv2Session) ruleSeqs(reason, rule string) []int64 {
	s.w.t.Helper()
	var out []int64
	for _, r := range s.of("spec_event") {
		if r.str("reason") == reason && r.str("rule_id") == rule {
			out = append(out, lv2Num(r, "landed_seq"))
		}
	}
	return out
}

// lv2Given says whether the agent was given a steer line. The state alone does
// not: a line held back has state "delivered" too, and delivery "holdout".
func lv2Given(l record) bool {
	return l.str("state") == "delivered" && l.str("delivery") == "delivered"
}

// lv2Opening says whether l is of the preflight at the session's first prompt:
// no call is recorded yet.
func lv2Opening(l record) bool {
	return l.str("pattern") == string(pattern.TaskPreflight) && lv2Num(l, "after_seq") == 0
}

// delivered fails unless the first prompt's preflight was given and carries the
// rule, and no line of the session that carries it was held back. There is no
// held_back key: see lv2Given.
func (s *lv2Session) delivered(rule, words string) {
	s.w.t.Helper()
	given := false
	for _, l := range s.e.read(s.id, "steer.ndjson") {
		id, _ := nested(l, "facts.rule_id")
		if id != rule && !strings.Contains(l.str("model_text"), words) {
			continue
		}
		given = given || lv2Given(l) && lv2Opening(l)
		if l.str("delivery") == "holdout" || l.str("notice") == "holdout" {
			s.w.t.Errorf("%s: rule %s was held back: %s", s.id, rule, l.raw)
		}
	}
	if !given {
		s.w.t.Errorf("%s: no preflight delivered at the first prompt carries rule %s (%q)", s.id, rule, words)
	}
}

// checkpoint is the session's last verify record.
func (s *lv2Session) checkpoint() record {
	s.w.t.Helper()
	all := s.of("verify")
	if len(all) == 0 {
		s.w.t.Fatalf("%s has no verify checkpoint", s.id)
	}
	return all[len(all)-1]
}

// lv2Unresolved is the checks a checkpoint holds open.
func lv2Unresolved(cp record) []string {
	v, _ := nested(cp, "integrity.unresolved")
	list, _ := v.([]any)
	var out []string
	for _, x := range list {
		out = append(out, record{fields: x.(map[string]any)}.str("check"))
	}
	return out
}

// gatesMet fails unless there is a required gate and each is green on the tree
// as it stands.
func (w *lv2World) gatesMet(cp record) {
	w.t.Helper()
	gates, _ := cp.fields["gates"].([]any)
	required := 0
	for _, x := range gates {
		g := record{fields: x.(map[string]any)}
		if g.fields["required"] != true {
			continue
		}
		required++
		if bound, _ := nested(g, "tree.bound"); g.str("state") != "green" || bound != "met" {
			w.t.Errorf("gate %q is %q, bound %v, want green and met", g.str("gate"), g.str("state"), bound)
		}
	}
	if required == 0 {
		w.t.Errorf("the checkpoint has no required gate: %v", gates)
	}
}

// names fails for each group of words of which text holds none: a group is the
// spellings one fact may be told in.
func (w *lv2World) names(where, text string, groups ...[]string) {
	w.t.Helper()
	for _, g := range groups {
		if !slices.ContainsFunc(g, func(s string) bool { return strings.Contains(text, s) }) {
			w.t.Errorf("%s names none of %q:\n%s", where, g, text)
		}
	}
}

// oneRule fails unless text is a spec whose one rule is Step 8's, its "<="
// said in words, since a note's clause is read by a model and not a compiler.
func (w *lv2World) oneRule(where, text string) {
	w.t.Helper()
	var f struct {
		Rules []struct {
			ID     string `json:"id"`
			Kind   string `json:"kind"`
			Clause string `json:"clause"`
		} `json:"rules"`
	}
	if err := json.Unmarshal([]byte(text), &f); err != nil || len(f.Rules) != 1 {
		w.t.Fatalf("%s holds %d rules, want one: %v\n%s", where, len(f.Rules), err, text)
	}
	r := f.Rules[0]
	if r.ID != lv2AmountRule || r.Kind != "forbid_code" || !strings.Contains(r.Clause, "AmountCents at most 0") || strings.Contains(r.Clause, "<=") {
		w.t.Fatalf("%s holds the rule %+v", where, r)
	}
}

// backtested replays the rule in file over e's own sessions and fails unless
// it would have stopped no clean one. A machine with none passes (Q1).
func (w *lv2World) backtested(e *env, file string) {
	w.t.Helper()
	r := e.run("", nil, lv2Backtest(file)...)
	var out struct {
		FalseBlocks *int `json:"false_blocks"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &out); err != nil || r.exitCode != 0 || out.FalseBlocks == nil || *out.FalseBlocks != 0 {
		w.t.Fatalf("backtest of %s: exit %d, %q, %s", filepath.Base(file), r.exitCode, r.stdout, r.stderr)
	}
}

// lv2Pack is a team pack's members in the order its digest is over
// (internal/graph/knowledge/teampack.go), of rules alone.
type lv2Pack struct {
	Schema    int             `json:"schema"`
	Repo      string          `json:"repo"`
	ExpiresAt string          `json:"expires_at"`
	Digest    string          `json:"digest"`
	Rows      []knowledge.Row `json:"rows"`
	Spec      *spec.File      `json:"spec"`
	Artifacts []struct{}      `json:"artifacts"`
}

// sealPack writes to path the pack `altrace-teampack promote` makes of the spec
// at draft: each rule approved from now for the longest an approval may last,
// and the whole sealed. It stands in where there is no altrace, and rashomon's
// own verifier has to take it.
func (w *lv2World) sealPack(draft, path string) {
	w.t.Helper()
	f, _, err := spec.Parse([]byte(lv2Read(w.t, draft)))
	if err != nil {
		w.t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	from, until := now.Format(time.RFC3339), now.Add(knowledge.MaxPackTTL).Format(time.RFC3339)
	for i := range f.Rules {
		var o spec.RuleOrigin
		if had := f.Rules[i].Origin; had != nil {
			o = *had
		}
		o.SourceKind, o.ValidFrom, o.InvalidAt = cmp.Or(o.SourceKind, spec.OriginDiagnose), from, until
		f.Rules[i].Origin = &o
	}
	p := lv2Pack{Schema: knowledge.Schema, Repo: "github.com/acme/billing-go", ExpiresAt: until, Rows: []knowledge.Row{}, Spec: f, Artifacts: []struct{}{}}
	body, err := json.Marshal(p) // the digest is over the pack with none
	if err != nil {
		w.t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	p.Digest = "sha256:" + hex.EncodeToString(sum[:])
	if body, err = json.Marshal(p); err != nil {
		w.t.Fatal(err)
	}
	if _, _, err := knowledge.ParsePackSpecFor(body, time.Now(), p.Repo); err != nil {
		w.t.Fatalf("the pack sealed here does not verify: %v", err)
	}
	lv2Write(w.t, path, string(body)+"\n")
}

// trustLocal binds the spec at path to billing-go in e's store. env.trust
// takes the project from the spec's own folder, and an imported spec is under
// the store. `rashomon spec trust` asks at a terminal, which no test has.
func (w *lv2World) trustLocal(e *env, path string) {
	w.t.Helper()
	_, digest, err := spec.Parse([]byte(lv2Read(w.t, path)))
	if err != nil {
		w.t.Fatal(err)
	}
	b, err := spec.ReadBindings(spec.OSFS{}, e.home)
	if err != nil {
		w.t.Fatal(err)
	}
	project := hook.SpecProject(filepath.Join(w.a, ".claude", "rashomon", "spec.json"))
	b.Bind(spec.Binding{ProjectRoot: project, SpecPath: path, SpecDigest: digest, BoundAtMS: 1})
	if err := hook.WriteSpecBindings(e.home, b); err != nil {
		w.t.Fatal(err)
	}
}

// commit commits everything in billing-go. With receipted it names Session 2's
// checkpoint and puts that record in the note.
func (w *lv2World) commit(message string, receipted bool) string {
	w.t.Helper()
	w.git(w.a, "add", "-A")
	args := []string{"commit", "-q", "-m", message}
	if receipted {
		args = append(args, "-m", w.s2Trailer)
	}
	w.git(w.a, args...)
	if receipted {
		w.must(w.a, w.s2Receipt+"\n", "git", "notes", "--ref=refs/notes/rashomon", "add", "-F", "-", "HEAD")
	}
	return w.git(w.a, "rev-parse", "HEAD")
}

// lv2Cert is as much of a certificate as the steps judge.
type lv2Cert struct {
	Verdict  string   `json:"verdict"`
	Tier     string   `json:"tier"`
	TierGaps []string `json:"tier_gaps"`
	Reasons  []struct {
		Text string `json:"text"`
	} `json:"reasons"`
	Blast struct {
		Read       bool             `json:"read"`
		Current    bool             `json:"current"`
		Downstream []map[string]any `json:"downstream"`
		CrossOwner []map[string]any `json:"cross_owner"`
	} `json:"G_blast_radius"`
	Receipts []struct {
		State       string `json:"state"`
		RecordGreen bool   `json:"record_green"`
	} `json:"A_receipts"`
}

// certified indexes billing-go at HEAD, has the witness judge base..HEAD, and
// returns the certificate of it. The index is made of what pgraph proved: read
// from the source alone it has no call, and then nothing crosses an owner.
func (w *lv2World) certified(base string, extra ...string) (int, lv2Cert) {
	w.t.Helper()
	h156Sync(w.t, w.a)
	if r := w.clean.run("", nil, "graph", "index", w.a); r.exitCode != 0 {
		w.t.Fatalf("graph index: exit %d, %s%s", r.exitCode, r.stdout, r.stderr)
	}
	dir := w.t.TempDir()
	report, out := filepath.Join(dir, "witness.json"), filepath.Join(dir, "certificate.json")
	w.must(w.a, "", filepath.Join(w.bin, "altrace-witness"), "-base", base, "-max-mutants", "40", "-test-cmd", "go test -count=1 ./...", "-out-json", report)
	var wit struct {
		Counts struct {
			Survived int `json:"survived"`
		} `json:"counts"`
		Generated int   `json:"generated"`
		Mutants   []any `json:"mutants"`
		Unmutated int   `json:"unmutated_lines"`
	}
	if err := json.Unmarshal([]byte(lv2Read(w.t, report)), &wit); err != nil {
		w.t.Fatal(err)
	}
	if wit.Counts.Survived != 0 || wit.Unmutated != 0 || wit.Generated != len(wit.Mutants) {
		w.t.Errorf("premise: the witness is not complete and clean: %+v", wit)
	}
	args := append([]string{"-base", base, "-witness-json", report, "-out-json", out}, extra...)
	code, both, _ := w.ran(w.a, "", filepath.Join(w.bin, "altrace-action"), args...)
	if code != 0 && code != 1 {
		w.t.Fatalf("altrace-action %v: exit %d, no certificate\n%s", args, code, both)
	}
	var c lv2Cert
	if err := json.Unmarshal([]byte(lv2Read(w.t, out)), &c); err != nil {
		w.t.Fatal(err)
	}
	return code, c
}

// judged fails unless the certificate came to exactly this.
func (w *lv2World) judged(code int, c lv2Cert, wantCode int, verdict, tier string) {
	w.t.Helper()
	if code != wantCode || c.Verdict != verdict || c.Tier != tier {
		w.t.Errorf("exit %d, %s, %s; want exit %d, %s, %s\nreasons %+v\ngaps %q", code, c.Verdict, c.Tier, wantCode, verdict, tier, c.Reasons, c.TierGaps)
	}
}
