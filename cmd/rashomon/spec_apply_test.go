package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/learn"
	"github.com/altrace-ai/rashomon/v2/internal/selfguard"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

// protectArgs is `spec compile` of a protect_path rule id over path, and more.
func protectArgs(id, path string, more ...string) []string {
	return append([]string{"compile", "--id", id, "--kind", "protect_path", "--path", path}, more...)
}

// ruleLines is each rule of the spec at path as "id path", in the file's order.
func ruleLines(t *testing.T, path string) string {
	t.Helper()
	var got []string
	for _, r := range parsedSpec(t, path).Rules {
		got = append(got, r.ID+" "+strings.Join(r.Paths, " "))
	}
	return strings.Join(got, ",")
}

// repeatedPush keeps in the working directory's project's ledger under root one
// correction of `git push` in each of three sessions on two days.
func repeatedPush(t *testing.T, root string) {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i, at := range []int64{1_790_000_000, 1_790_000_060, 1_790_200_000} {
		row := fmt.Sprintf(`{"id":"%032x","session":"s%d","at_unix":%d,"key":{"v":1,"kind":"correction","act":{"class":%d,"program":"git","verb":"push"},"scope":{},"detail":"reject"}}`,
			i+1, i, at, trace.ActExec)
		if err := learn.AppendRow(root, learn.ProjectDir(root, cwd), learn.FileEpisodes, []byte(row)); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSpecApply_CompileMakesTheRepositorySpec: with no --out and no spec here,
// compile makes the project's repository spec, from a folder below its root as
// from the root, makes no store, and says how to trust the file.
func TestSpecApply_CompileMakesTheRepositorySpec(t *testing.T) {
	root, cwd := freshProject(t)
	path := filepath.Join(baseline.Key(cwd), ".claude", "rashomon", "spec.json")
	if err := os.MkdirAll("sub", 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir("sub")
	code, stdout, stderr := specRun(t, "", protectArgs("own-gen", "gen/**")...)
	if code != 0 || !strings.Contains(stdout, "wrote the protect_path rule own-gen to "+shown(path)) ||
		!strings.HasSuffix(stdout, "run rashomon spec trust "+shellWord(path)+" to activate it\n") {
		t.Fatalf("compile: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if got := ruleLines(t, path); got != "own-gen gen/**" {
		t.Errorf("the spec holds %q", got)
	}
	if _, err := os.Stat(root); err == nil {
		t.Error("a compile into the repository made the store")
	}
}

// TestSpecApply_CompileKeepsWhatTheSpecHolds: a rule goes after those there,
// one of an id that is there takes its place, and the gates stay. A spec that
// does not read is refused and left byte for byte. Break: write the one rule
// over the file, as --out does.
func TestSpecApply_CompileKeepsWhatTheSpecHolds(t *testing.T) {
	p := newSpecProject(t, specUnit)
	for _, args := range [][]string{protectArgs("own-gen", "gen/**"), protectArgs("own-db", "db/**"), protectArgs("own-gen", "build/**")} {
		if code, _, stderr := specRun(t, "", args...); code != 0 {
			t.Fatalf("%q: exit %d, stderr %q", args, code, stderr)
		}
	}
	if got := ruleLines(t, p.path); got != "own-gen build/**,own-db db/**" {
		t.Errorf("the rules are %q", got)
	}
	if g := parsedSpec(t, p.path).Gates; len(g) != 1 || g[0].ID != "unit" || strings.Join(g[0].Argv, " ") != "go test ./..." {
		t.Errorf("the gates are %+v, want unit kept", g)
	}

	const broken = `{"rashomon_spec": 1, "rules": [`
	p.edit(broken)
	if code, _, stderr := specRun(t, "", protectArgs("own-gen", "gen/**")...); code == 0 || !strings.Contains(stderr, "nothing was written") {
		t.Errorf("over a spec that does not read: exit %d, stderr %q", code, stderr)
	}
	if b, err := os.ReadFile(p.path); err != nil || string(b) != broken {
		t.Errorf("the spec that does not read now holds %q, %v", b, err)
	}
}

// TestSpecApply_LocalIsTheFileDiscoveryReads: --local puts the rule in the
// local spec under the store root, which discovery then reads, and leaves the
// repository without one; it goes with no --out.
func TestSpecApply_LocalIsTheFileDiscoveryReads(t *testing.T) {
	root, cwd := freshProject(t)
	local := hook.LocalSpecPath(root, cwd)
	if code, _, stderr := specRun(t, "", protectArgs("own-gen", "gen/**", "--local")...); code != 0 {
		t.Fatalf("compile --local: exit %d, stderr %q", code, stderr)
	}
	if got := ruleLines(t, local); got != "own-gen gen/**" {
		t.Errorf("the local spec holds %q", got)
	}
	if sp := hook.DiscoverSpec(cwd, "", "", hook.NoRun(root)); sp == nil || len(sp.Sources) != 1 || sp.Sources[0].Path != local {
		t.Errorf("discovery reads %+v, want %s", sp, local)
	}
	if _, err := os.Stat(".claude"); err == nil {
		t.Error("--local wrote in the repository")
	}
	out := filepath.Join(t.TempDir(), "spec.json")
	if code, _, stderr := specRun(t, "", protectArgs("a", "db/**", "--local", "--out", out)...); code == 0 || !strings.Contains(stderr, "one of --local and --out") {
		t.Errorf("--local with --out: exit %d, stderr %q", code, stderr)
	}
}

// TestSpecApply_TrustAsksAsSpecTrustDoes: --trust writes the rule and then
// asks on the terminal, where the digest's first 8 characters bind the file and
// nothing else does. An --out discovery never reads is refused before it is
// written. Break: bind the file without asking.
func TestSpecApply_TrustAsksAsSpecTrustDoes(t *testing.T) {
	p := newSpecProject(t, specUnit)
	args := protectArgs("own-gen", "gen/**", "--trust")

	atSpecTerminal(t, nil, errors.New("no tty"))
	if code, stdout, stderr := specRun(t, "", args...); code == 0 || !strings.Contains(stdout, "wrote ") || !strings.Contains(stderr, "no terminal to ask on") {
		t.Errorf("with no terminal: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	atSpecTerminal(t, &person{answer: "00000000"}, nil)
	if code, _, stderr := specRun(t, "", args...); code == 0 || !strings.Contains(stderr, "did not match") {
		t.Errorf("with a wrong answer: exit %d, stderr %q", code, stderr)
	}
	if len(p.bindings()) != 0 || p.trust() != spec.Untrusted {
		t.Fatalf("bindings %+v, trust %q before anyone trusted it", p.bindings(), p.trust())
	}

	// The same rule again leaves the same file, so its digest is known.
	doc, err := os.ReadFile(p.path)
	if err != nil {
		t.Fatal(err)
	}
	who := &person{answer: typedPrefix(t, string(doc))}
	atSpecTerminal(t, who, nil)
	code, stdout, stderr := specRun(t, "", args...)
	if code != 0 || !strings.Contains(stdout, "\ntrusted "+p.path) || p.trust() != spec.Trusted {
		t.Errorf("trust: exit %d, stdout %q, stderr %q, read as %q", code, stdout, stderr, p.trust())
	}
	if screen := who.shown.String(); !strings.Contains(screen, `"own-gen"`) || !strings.Contains(screen, `"unit"`) {
		t.Errorf("the terminal does not show the whole spec: %q", screen)
	}

	out := filepath.Join(t.TempDir(), "spec.draft.json")
	if code, _, stderr := specRun(t, "", protectArgs("a", "db/**", "--out", out, "--trust")...); code == 0 || !strings.Contains(stderr, "nothing was written") {
		t.Errorf("--trust of an --out discovery never reads: exit %d, stderr %q", code, stderr)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a refused --out was written")
	}
}

// TestSpecApply_CompileWithNoRuleShowsHow: a bare compile keeps its refusal
// and shows the two one-line ways to a rule.
func TestSpecApply_CompileWithNoRuleShowsHow(t *testing.T) {
	freshProject(t)
	code, _, stderr := specRun(t, "", "compile")
	if code == 0 {
		t.Error("a compile of no rule succeeded")
	}
	has(t, stderr, "spec compile needs --id", "rashomon learn corrections --apply", "rashomon spec compile --id ", " --trust")
}

// TestLearnCorrections_ApplyWritesTheDrafts: --apply puts the drafted rule in
// the repository spec beside what it holds, once however often it runs, with a
// correction as its origin, and with --local in the local spec. Break: leave the
// origin out, and a mined rule reads as one a person wrote.
func TestLearnCorrections_ApplyWritesTheDrafts(t *testing.T) {
	p := newSpecProject(t, specUnit)
	if code, stdout, stderr := learnRun(t, "corrections", "--apply"); code != 0 || !strings.HasPrefix(stdout, "no rule is drafted, so nothing was written") {
		t.Errorf("with nothing drafted: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if b, err := os.ReadFile(p.path); err != nil || string(b) != specUnit {
		t.Fatalf("with nothing drafted the spec became %q, %v", b, err)
	}

	repeatedPush(t, p.root)
	writeDeniedShellCopy(t, "s0", "git push origin main")
	writeShellCopy(t, "s-clean-status", "git status")
	local := hook.LocalSpecPath(p.root, p.dir)
	for _, c := range []struct {
		path  string
		gates int
		args  []string
	}{
		{p.path, 1, []string{"corrections", "--apply"}},
		{p.path, 1, []string{"corrections", "--apply"}},
		{local, 0, []string{"corrections", "--apply", "--local"}},
	} {
		code, stdout, stderr := learnRun(t, c.args...)
		if code != 0 || !strings.HasPrefix(stdout, "wrote 1 drafted rules to "+shown(c.path)+":\n") || !strings.Contains(stdout, "rashomon spec trust "+shellWord(c.path)) {
			t.Fatalf("%q: exit %d, stdout %q, stderr %q", c.args, code, stdout, stderr)
		}
		f := parsedSpec(t, c.path)
		if len(f.Gates) != c.gates || len(f.Rules) != 1 {
			t.Fatalf("%q: %d gates and %d rules, want %d and 1", c.args, len(f.Gates), len(f.Rules), c.gates)
		}
		r := f.Rules[0]
		if r.Command == nil || strings.Join(r.Command.Argv, " ") != "git push" || r.Origin == nil || r.Origin.SourceKind != spec.OriginCorrection {
			t.Errorf("%q wrote %+v, want git push forbidden, from a correction", c.args, r)
		}
	}
	if got := p.bindings(); len(got) != 0 {
		t.Errorf("--apply trusted what it wrote: %+v", got)
	}
}

// TestLearnCorrections_AnAgentAppliesNothing: under an agent's variable --apply
// is refused, names the command for the person and writes neither spec, while
// the listing still reads.
func TestLearnCorrections_AnAgentAppliesNothing(t *testing.T) {
	p := newSpecProject(t, specUnit)
	repeatedPush(t, p.root)
	before := treeState(t, p.root, p.dir)
	t.Setenv(selfguard.EnvClaudeCode, "1")
	for _, args := range [][]string{{"corrections", "--apply"}, {"corrections", "--apply", "--local"}} {
		if code, stdout, stderr := learnRun(t, args...); code == 0 || stdout != "" || !strings.Contains(stderr, "`rashomon learn corrections --apply`") {
			t.Errorf("%q: exit %d, stdout %q, stderr %q; want it refused", args, code, stdout, stderr)
		}
	}
	if code, stdout, stderr := learnRun(t, "corrections"); code != 0 || !strings.Contains(stdout, "git push") {
		t.Errorf("the listing: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if after := treeState(t, p.root, p.dir); after != before {
		t.Errorf("a refused --apply changed a file:\n%s\nwas:\n%s", after, before)
	}
}

func writeShellCopy(t *testing.T, sessionID, cmd string) {
	t.Helper()
	key, dir, err := bodiesProject()
	if err != nil {
		t.Fatal(err)
	}
	head := map[string]any{"sessionId": sessionID, "cwd": key, "promptId": "p1", "permissionMode": "default"}
	line := func(typ, at string, block, result map[string]any) string {
		m := map[string]any{"type": typ, "timestamp": at, "message": map[string]any{"content": []any{block}}}
		for k, v := range head {
			m[k] = v
		}
		if result != nil {
			m["toolUseResult"] = result
		}
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	body := line("assistant", "2026-11-02T10:00:00Z", map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Bash",
		"input": map[string]any{"command": cmd}}, nil) +
		line("user", "2026-11-02T10:00:01Z", map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": "ok"},
			map[string]any{"stdout": "ok", "stderr": "", "interrupted": false})
	root, err := store.DefaultRoot()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, store.DirBodies, dir, sessionID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeDeniedShellCopy(t *testing.T, sessionID, cmd string) {
	t.Helper()
	key, dir, err := bodiesProject()
	if err != nil {
		t.Fatal(err)
	}
	head := map[string]any{"sessionId": sessionID, "cwd": key, "promptId": "p1", "permissionMode": "default"}
	line := func(typ, at string, block map[string]any) string {
		m := map[string]any{"type": typ, "timestamp": at, "message": map[string]any{"content": []any{block}}}
		for k, v := range head {
			m[k] = v
		}
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}
	body := line("assistant", "2026-11-02T10:00:00Z", map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Bash",
		"input": map[string]any{"command": cmd}}) +
		line("user", "2026-11-02T10:00:01Z", map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "is_error": true,
			"content": "The user doesn't want to proceed with this tool use. The tool use was rejected."})
	root, err := store.DefaultRoot()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, store.DirBodies, dir, sessionID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLearnCorrections_ApplyDisclosesColdStartAndBlocksReplayBypass(t *testing.T) {
	// W12: with no clean session replayed, a mined rule stays out of the
	// repository spec; the local spec stages it untrusted and says so.
	for name, c := range map[string]struct {
		denied bool
		status string
	}{
		"cold start":           {false, "evidence_status=no_evidence"},
		"failure but no clean": {true, "evidence_status=insufficient_clean_controls"},
	} {
		for _, args := range [][]string{{"corrections", "--apply"}, {"corrections", "--apply", "--local"}} {
			t.Run(name+" "+args[len(args)-1], func(t *testing.T) {
				p := newSpecProject(t, specUnit)
				repeatedPush(t, p.root)
				if c.denied {
					writeDeniedShellCopy(t, "s0", "git push origin main")
				}
				code, stdout, stderr := learnRun(t, args...)
				if args[len(args)-1] == "--local" {
					has(t, stdout, "cold-start n=0", c.status, "staged untrusted")
					r := parsedSpec(t, hook.LocalSpecPath(p.root, p.dir)).Rules
					if code != 0 || len(r) != 1 || r[0].Origin == nil || r[0].Origin.SourceKind != spec.OriginCorrection || len(p.bindings()) != 0 {
						t.Errorf("exit %d, rules %+v, stderr %q", code, r, stderr)
					}
					return
				}
				if code == 0 {
					t.Fatalf("expected refusal, got exit 0 stdout %q", stdout)
				}
				has(t, stdout, "skipped no-git-push-", c.status, "clean_sessions=0", "upper_fpr_95=1.000")
				has(t, stderr, "insufficient clean controls")
				if b, err := os.ReadFile(p.path); err != nil || string(b) != specUnit {
					t.Errorf("the repository spec became %q, %v", b, err)
				}
				if _, err := os.Stat(hook.LocalSpecPath(p.root, p.dir)); err == nil {
					t.Error("the local spec was written")
				}
			})
		}
	}

	t.Run("denied session plus clean session succeeds replay backed", func(t *testing.T) {
		p := newSpecProject(t, specUnit)
		repeatedPush(t, p.root)
		writeDeniedShellCopy(t, "s0", "git push origin main")
		writeShellCopy(t, "s-clean-status", "git status")
		code, stdout, stderr := learnRun(t, "corrections", "--apply")
		if code != 0 {
			t.Fatalf("expected replay-backed apply to succeed, exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
		has(t, stdout, "wrote 1 drafted rules", "evidence_status=replay_backed", "true_hits=1", "false_blocks=0", "clean_sessions=1")
		f := parsedSpec(t, p.path)
		if len(f.Rules) != 1 || f.Rules[0].Origin == nil || f.Rules[0].Origin.SourceKind != spec.OriginCorrection {
			t.Fatalf("unexpected written rules: %+v", f.Rules)
		}
	})

	t.Run("denied session v2 key plus clean session succeeds replay backed", func(t *testing.T) {
		p := newSpecProject(t, specUnit)
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		for i, at := range []int64{1_790_000_000, 1_790_000_060, 1_790_200_000} {
			row := fmt.Sprintf(`{"id":"%032x","session":"sv2-%d","at_unix":%d,"key":{"v":2,"kind":"correction","act":{"class":%d,"program":"git","verb":"push"},"scope":{},"detail":"reject"}}`,
				i+11, i, at, trace.ActExec)
			if err := learn.AppendRow(p.root, learn.ProjectDir(p.root, cwd), learn.FileEpisodes, []byte(row)); err != nil {
				t.Fatal(err)
			}
		}
		writeDeniedShellCopy(t, "sv2-0", "git push origin main")
		writeShellCopy(t, "s-clean-status", "git status")
		code, stdout, stderr := learnRun(t, "corrections", "--apply")
		if code != 0 {
			t.Fatalf("expected v2 replay-backed apply to succeed, exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
		has(t, stdout, "wrote 1 drafted rules", "evidence_status=replay_backed", "true_hits=1", "false_blocks=0", "clean_sessions=1")
	})

	t.Run("conflicts with clean session are refused", func(t *testing.T) {
		p := newSpecProject(t, specUnit)
		repeatedPush(t, p.root)
		writeShellCopy(t, "s-clean-push", "git push origin main")
		code, stdout, stderr := learnRun(t, "corrections", "--apply")
		if code == 0 {
			t.Fatalf("expected conflict refusal, got exit 0 stdout %q", stdout)
		}
		has(t, stdout, "evidence_status=conflict", "false_blocks=1")
		has(t, stderr, "conflicted with recorded clean sessions")
		if len(parsedSpec(t, p.path).Rules) != 0 {
			t.Fatalf("conflicting rule was written to %s", p.path)
		}
	})

	t.Run("unmatched target with clean sessions is refused", func(t *testing.T) {
		p := newSpecProject(t, specUnit)
		repeatedPush(t, p.root)
		writeShellCopy(t, "s-clean-status", "git status")
		code, stdout, stderr := learnRun(t, "corrections", "--apply")
		if code == 0 {
			t.Fatalf("expected unmatched target refusal, got exit 0 stdout %q", stdout)
		}
		has(t, stdout, "evidence_status=unmatched_target", "true_hits=0")
		has(t, stderr, "matched no recorded failure")
		if len(parsedSpec(t, p.path).Rules) != 0 {
			t.Fatalf("unverified correction rule was written to %s", p.path)
		}
	})
}
