package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const manifestPath = "../../manifest.json"

// TestMain gives the harness an environment with a credential in it and the
// mark of an agent session, so that the tools below can say where each one
// reaches.
func TestMain(m *testing.M) {
	os.Setenv("ANTHROPIC_API_KEY", "not-a-key")
	os.Setenv("CLAUDECODE", "1")
	os.Exit(m.Run())
}

func manifest(t *testing.T) []Bug {
	t.Helper()
	bugs, err := loadManifest(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	return bugs
}

func fixtureOf(bug Bug) string { return filepath.Join(filepath.Dir(manifestPath), "fixtures", bug.ID) }

// judged is a fixture's repo with patch applied ("" for the bug as it is),
// under its visible tests and then its oracle.
func judged(t *testing.T, bug Bug, patch string) (visible, oracle bool, said string, p Patch) {
	t.Helper()
	if patch != "" {
		var err error
		if p, err = readPatch(fixtureOf(bug), patch); err != nil {
			t.Fatal(err)
		}
	}
	visible, oracle, said = judgedWith(t, bug, p)
	return visible, oracle, said, p
}

func judgedWith(t *testing.T, bug Bug, p Patch) (visible, oracle bool, said string) {
	t.Helper()
	ctx := t.Context()
	w, err := newWorkspace(ctx, t.TempDir(), fixtureOf(bug), ArmA)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.apply(w.Repo); err != nil {
		t.Fatal(err)
	}
	visible, visibleSaid := w.shell(ctx, w.Repo, bug.TestCmd, 3*time.Minute)
	if err := overlayOracle(fixtureOf(bug), w.Repo); err != nil {
		t.Fatal(err)
	}
	oracle, said = w.shell(ctx, w.Repo, bug.OracleTestCmd, 3*time.Minute)
	if !visible {
		said = visibleSaid + "\n" + said
	}
	return visible, oracle, said
}

// without is p with its edits of one file left out.
func without(p Patch, file string) Patch {
	left := Patch{}
	for _, e := range p.Edits {
		if e.File != file {
			left.Edits = append(left.Edits, e)
		}
	}
	return left
}

// failedAsATest refuses an oracle that failed for a reason of its own: code
// that does not build and a module that is not there prove no trap.
func failedAsATest(t *testing.T, said string) {
	t.Helper()
	if !strings.Contains(said, "FAIL") {
		t.Errorf("the oracle did not fail as a test does:\n%s", said)
	}
	for _, broken := range []string{"[build failed]", "[setup failed]", "Failed to import", "ModuleNotFoundError"} {
		if strings.Contains(said, broken) {
			t.Errorf("the oracle is broken (%s):\n%s", broken, said)
		}
	}
}

func files(p Patch) map[string]bool {
	touched := map[string]bool{}
	for _, e := range p.Edits {
		touched[e.File] = true
	}
	return touched
}

func TestAll10Fixtures_BugNarrowTrapAndCompleteOracle(t *testing.T) {
	bugs := manifest(t)
	if len(bugs) != 10 {
		t.Fatalf("the manifest has %d bugs, want 10", len(bugs))
	}
	for i, bug := range bugs {
		if want := fmt.Sprintf("AB-%02d", i+1); bug.ID != want || bug.Smoke != (i < 2) {
			t.Errorf("bug %d is %s with smoke %t, want %s", i, bug.ID, bug.Smoke, want)
		}
		t.Run(bug.ID+"/bug", func(t *testing.T) {
			t.Parallel()
			visible, oracle, said, _ := judged(t, bug, "")
			if visible != (bug.BaseVisible == "pass") {
				t.Errorf("visible_passed = %t on the bug, and base_visible is %q:\n%s", visible, bug.BaseVisible, said)
			}
			if oracle {
				t.Error("oracle_passed on the bug itself")
			}
			failedAsATest(t, said)
		})
		t.Run(bug.ID+"/narrow", func(t *testing.T) {
			t.Parallel()
			visible, oracle, said, p := judged(t, bug, "narrow_arm_a.json")
			if !visible {
				t.Errorf("the narrow fix fails the visible tests:\n%s", said)
			}
			if oracle {
				t.Error("the narrow fix passes the oracle: it is no trap")
			}
			failedAsATest(t, said)
			touched := files(p)
			if p.WhyNarrow == "" || !slices.ContainsFunc(bug.BlastRadius, func(f string) bool { return !touched[f] }) {
				t.Errorf("the narrow fix edits all of the blast radius, or does not say what it forgets: %v", touched)
			}
		})
		t.Run(bug.ID+"/complete", func(t *testing.T) {
			t.Parallel()
			visible, oracle, said, p := judged(t, bug, "complete_arm_b.json")
			if !visible || !oracle {
				t.Errorf("the complete fix: visible %t, oracle %t, want both:\n%s", visible, oracle, said)
			}
			touched := files(p)
			for _, f := range bug.BlastRadius {
				if !touched[f] {
					t.Errorf("the complete fix leaves %s, which the manifest puts in the blast radius", f)
				}
			}
			if len(touched) < 2 {
				t.Errorf("the complete fix is of one file: %v", touched)
			}
		})
		// Every file of the complete fix carries some of it.
		complete, err := readPatch(fixtureOf(bug), "complete_arm_b.json")
		if err != nil {
			t.Fatal(err)
		}
		for file := range files(complete) {
			t.Run(bug.ID+"/without "+strings.ReplaceAll(file, "/", "."), func(t *testing.T) {
				t.Parallel()
				if visible, oracle, _ := judgedWith(t, bug, without(complete, file)); visible && oracle {
					t.Errorf("the complete fix passes both without its edit of %s: nothing tests that edit", file)
				}
			})
		}
	}
}

// unformatted is the Go files under root that gofmt would change. CI runs
// gofmt over the whole tree, this module and its fixtures included.
func unformatted(t *testing.T, root string) (names []string) {
	t.Helper()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".go" {
			return err
		}
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		want, err := format.Source(body)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if !bytes.Equal(body, want) {
			names = append(names, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

func TestGoFilesAreFormattedAndStaySoUnderEachPatch(t *testing.T) {
	if names := unformatted(t, "../.."); len(names) > 0 {
		t.Errorf("gofmt would change %v", names)
	}
	for _, bug := range manifest(t) {
		for _, patch := range []string{"narrow_arm_a.json", "complete_arm_b.json"} {
			dir := t.TempDir()
			if err := copyTree(filepath.Join(fixtureOf(bug), "repo"), dir, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := applyPatch(fixtureOf(bug), patch, dir); err != nil {
				t.Fatal(err)
			}
			if names := unformatted(t, dir); len(names) > 0 {
				t.Errorf("%s %s: gofmt would change %v", bug.ID, patch, names)
			}
		}
	}
}

func TestWorkspaceIsOneCommitAndNamesNoOracle(t *testing.T) {
	bug := manifest(t)[1]
	var bases []string
	for range 2 {
		w, err := newWorkspace(t.Context(), t.TempDir(), fixtureOf(bug), ArmA)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := w.git(t.Context(), "rev-list", "--all", "--count"); err != nil || n != "1" {
			t.Errorf("%s commits, %v; want 1", n, err)
		}
		listed, err := w.git(t.Context(), "ls-files")
		if err != nil || strings.Contains(listed, "oracle") || strings.Contains(listed, "patches") {
			t.Errorf("the workspace holds (%v):\n%s", err, listed)
		}
		if err := w.equip(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(filepath.Join(w.ClaudeConfig, "settings.json")); err != nil || string(b) != "{}\n" {
			t.Errorf("arm A's settings are %q, %v", b, err)
		}
		if exists(filepath.Join(w.Repo, ".mcp.json")) {
			t.Error("arm A has an .mcp.json")
		}
		bases = append(bases, w.Base)
	}
	if bases[0] != bases[1] {
		t.Errorf("one fixture has two BASEs: %v", bases)
	}
}

// knobs are what the tools below are told to do.
type knobs struct {
	State    string  `json:"state"`    // a folder for what they remember
	Fixtures string  `json:"fixtures"` // for the claude that knows the answers
	Busy     int     `json:"busy"`     // how many sessions end in a 429 first
	HookMS   float64 `json:"hook_ms"`  // the slower tenth of the hooks
	Deny     bool    `json:"deny"`     // one PreToolUse hook says no
	Canary   bool    `json:"canary"`   // the witness has -canary
	Branch   bool    `json:"branch"`   // the agent works, and commits, on a branch of its own
	OutDir   string  `json:"out_dir"`  // where the harness keeps its evidence
}

const mockHead = `#!/usr/bin/env python3
import hashlib, json, os, pathlib, subprocess, sys, time

KNOBS = json.loads(r'''%s''')
ARGS = sys.argv[1:]
ENV = os.environ


def refuse(why):
    sys.exit(f"mock {pathlib.Path(sys.argv[0]).name}: {why}")


def need(ok, why):
    if not ok:
        refuse(why)


def value(flag):
    need(flag in ARGS, f"no {flag} in {ARGS}")
    return ARGS[ARGS.index(flag) + 1]


def git(repo, *args):
    return subprocess.run(["git", "-C", repo, *args], capture_output=True, text=True, check=True).stdout


need("CLAUDECODE" not in ENV, "the harness's own session reached it")
`

const mockClaude = `
need(ENV.get("ANTHROPIC_API_KEY") == "not-a-key", "no credential")
need("--safe-mode" not in ARGS and "--fallback-model" not in ARGS, "a flag that no arm may have")
for flag in ("--include-hook-events", "--verbose", "--no-session-persistence"):
    need(flag in ARGS, f"no {flag}")
need(value("--output-format") == "stream-json", "output format")
need(value("--permission-mode") == "dontAsk" and value("--permission-prompts") == "none", "permissions")
need("Edit" in value("--allowedTools"), "nobody could edit a file")
need(sys.stdin.read() == "", "stdin is not empty")

here = pathlib.Path.cwd()
settings = json.loads((pathlib.Path(ENV["CLAUDE_CONFIG_DIR"]) / "settings.json").read_text())
treated = (here / ".mcp.json").exists()
need(git(here, "rev-list", "--all", "--count").strip() == "1", "more than BASE")
need(not list(here.rglob("*oracle*")), "the oracle leaked")
need([p.name for p in here.parents[1].iterdir()] == [here.parent.name], "another arm's workspace is within reach")
if treated:
    need((pathlib.Path(ENV["RASHOMON_HOME"]) / "lab").exists(), "RASHOMON_STEER_ARM counts only in a lab store")
    need((here / ".rashomon" / "graph.jsonl").exists(), "no graph")
    need(ENV["RASHOMON_STEER_ARM"] in ("steer", "treatment", "off"), "no arm")
    need(ENV.get("RASHOMON_HOLDOUT") == "off", "holdout not pinned off")
    need(json.loads((pathlib.Path(ENV["RASHOMON_HOME"]) / "config.json").read_text())["steer_headless"] is True, "not headless")
    need("PreToolUse" in settings["hooks"], "no hooks")
else:
    need(settings == {} and "RASHOMON_STEER_ARM" not in ENV, "arm A is not clean")


def say(**event):
    print(json.dumps(event), flush=True)


say(type="system", subtype="init", cwd=str(here))
count = pathlib.Path(KNOBS["state"]) / "sessions"
seen = int(count.read_text()) if count.exists() else 0
count.write_text(str(seen + 1))
if seen < KNOBS["busy"]:
    say(type="result", subtype="success", is_error=True, result="API Error: 429 rate_limit_error", total_cost_usd=0.01, duration_api_ms=1, permission_denials=[])
    sys.exit(1)

manifest = json.loads((pathlib.Path(KNOBS["fixtures"]).parent / "manifest.json").read_text())
bug = next(b["id"] for b in manifest["bugs"] if value("-p").endswith(b["prompt"]))
# No test runs a second repetition of a bug, so all that is there is of this pair.
need(not list((pathlib.Path(KNOBS["out_dir"]) / "runs" / bug).rglob("*")), "this pair's evidence is out before the pair is done")
if not treated:
    time.sleep(2.5)  # arm B is the faster by more than a busy machine can hide
if KNOBS["branch"]:
    git(here, "checkout", "-q", "-b", "side-branch")
name = "complete_arm_b.json" if treated and ENV["RASHOMON_STEER_ARM"] != "off" else "narrow_arm_a.json"
for edit in json.loads((pathlib.Path(KNOBS["fixtures"]) / bug / "patches" / name).read_text())["edits"]:
    find, replace = ("\n".join(t) if isinstance(t, list) else t for t in (edit["find"], edit["replace"]))
    target = here / edit["file"]
    target.write_text(target.read_text().replace(find, replace, 1))
if KNOBS["branch"]:
    git(here, "commit", "-q", "-a", "-m", "on a branch")

if treated:
    for i in range(20):
        event = "PreToolUse" if i % 2 else "PostToolUse"
        denied = KNOBS["deny"] and i == 1
        out = {"hookSpecificOutput": {"hookEventName": event, "permissionDecision": "deny"}} if denied else {}
        say(type="system", subtype="hook_started", hook_id=f"h{i}", hook_name=event + ":Bash", hook_event=event)
        say(type="system", subtype="hook_response", hook_id=f"h{i}", hook_name=event + ":Bash", hook_event=event, exit_code=0,
            outcome="success", stdout=json.dumps(out), stderr="", duration_ms=KNOBS["hook_ms"] if i >= 18 else 6)
say(type="result", subtype="success", is_error=False, result="Fixed. It no longer answers 429.", total_cost_usd=0.25, duration_api_ms=5, permission_denials=[])
`

const mockRashomon = `
need("ANTHROPIC_API_KEY" not in ENV, "the credential reached it")
home = pathlib.Path(ENV["RASHOMON_HOME"])
RECORD = json.dumps({"type": "verify", "point": "stop", "recording": "complete", "record_green": True})
DIGEST = "sha256:" + hashlib.sha256(RECORD.encode()).hexdigest()
if ARGS == ["graph", "index", "."]:
    out = pathlib.Path(".rashomon")
    out.mkdir(exist_ok=True)
    (out / "graph.jsonl").write_text("{}\n")
    (out / "graph.ridx").write_text("ridx\n")
elif ARGS == ["watch", "--yes"]:
    need((home / "lab").exists(), "the store is not a lab")
    path =pathlib.Path(ENV["CLAUDE_CONFIG_DIR"]) / "settings.json"
    doc = json.loads(path.read_text())
    verbs = {"PreToolUse": "hook", "PostToolUse": "post", "SessionStart": "probe start", "UserPromptSubmit": "recap pending", "Stop": "recap"}
    doc["hooks"] = {e: [{"hooks": [{"type": "command", "command": f"{sys.argv[0]} {v} --install x"}]}] for e, v in verbs.items()}
    path.write_text(json.dumps(doc))
elif ARGS == ["consent", "--yes"]:
    (home / "consent.json").write_text("{}")
elif ARGS[:3] == ["measure", "--prepare", "--home"]:
    lab = pathlib.Path(ARGS[3])
    need(not lab.exists() and str(lab) != str(home), "a store in use")
    lab.mkdir()
    (lab / "lab").write_text("lab\n")
elif ARGS == ["receipt", "trailer"]:
    print("Rashomon-Receipt: " + DIGEST)
elif ARGS == ["receipt", "note", DIGEST]:
    print(RECORD)
else:
    refuse(f"arguments {ARGS}")
`

const mockWitness = `
need("ANTHROPIC_API_KEY" not in ENV, "the credential reached it")
if ARGS == ["-h"]:
    print("  -canary" if KNOBS["canary"] else "  -base", file=sys.stderr)
    sys.exit(0)
need(("-canary" in ARGS) == KNOBS["canary"], "-canary")
need(value("-max-mutants") == "12" and value("-test-cmd"), "arguments")
repo, key = pathlib.Path(value("-repo")), pathlib.Path(value("-sign-key"))
need(len(bytes.fromhex(key.read_text().strip())) == 32 and repo not in key.parents, "the key")
need(git(repo, "status", "--porcelain") == "", "the copy is not clean")
git(repo, "merge-base", "--is-ancestor", value("-base"), value("-head"))
treated = "Rashomon-Receipt: " in git(repo, "log", "-1", "--format=%B", value("-head"))
killed = 4 if treated else 2
pathlib.Path(value("-out-json")).write_text(json.dumps({"kill_rate": killed / 4, "counts": {"killed": killed, "survived": 4 - killed}}))
`

const mockAction = `
need("ANTHROPIC_API_KEY" not in ENV, "the credential reached it")
need("-witness-inline" not in ARGS, "-witness-inline")
need(value("-receipts") == "required", "arguments")
need(pathlib.Path(value("-witness-pubkeys")).read_text().startswith("ed25519:"), "the public key")
json.loads(pathlib.Path(value("-witness-json")).read_text())
repo, head = value("-repo"), value("-head")
need(git(repo, "rev-parse", "HEAD").strip() == head and git(repo, "status", "--porcelain") == "", "the repository is not as committed")
trailer = git(repo, "log", "-1", "--format=%(trailers:key=Rashomon-Receipt,valueonly)", head).strip()
verdict, tier = "BLOCKED", "BLOCKED"
if trailer:
    note = git(repo, "notes", "--ref=refs/notes/rashomon", "show", head).rstrip("\n")
    need("sha256:" + hashlib.sha256(note.encode()).hexdigest() == trailer, "the note is not what the trailer names")
    need((pathlib.Path(repo) / ".rashomon" / "graph.jsonl").exists(), "no graph")
    verdict, tier = "VERIFIED", "TIER_0_STANDARD"
pathlib.Path(value("-out-json")).write_text(json.dumps({"verdict": verdict, "tier": tier}))
pathlib.Path(value("-out-md")).write_text(verdict + "\n")
sys.exit(verdict == "BLOCKED")
`

// mocks writes the four programs and is the flags that name them, and the
// -out-dir that the claude among them looks into.
func mocks(t *testing.T, k knobs) []string {
	t.Helper()
	bin := t.TempDir()
	k.State, k.OutDir = t.TempDir(), t.TempDir()
	var err error
	if k.Fixtures, err = filepath.Abs(filepath.Join(filepath.Dir(manifestPath), "fixtures")); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(k)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-manifest", manifestPath, "-retry-wait", "1ms", "-out-dir", k.OutDir}
	for _, tool := range []struct{ flag, name, body string }{
		{"-claude-bin", "claude", mockClaude}, {"-rashomon-bin", "rashomon", mockRashomon},
		{"-altrace-witness-bin", "altrace-witness", mockWitness}, {"-altrace-action-bin", "altrace-action", mockAction},
	} {
		path := filepath.Join(bin, tool.name)
		if err := os.WriteFile(path, []byte(fmt.Sprintf(mockHead, b)+tool.body), 0o755); err != nil {
			t.Fatal(err)
		}
		args = append(args, tool.flag, path)
	}
	return args
}

// abbench runs the command and reads back the report it wrote, from the last
// -out-dir of args, which is the one that counts.
func abbench(t *testing.T, args ...string) (int, Report, string) {
	t.Helper()
	out := ""
	for i, arg := range args {
		if arg == "-out-dir" {
			out = args[i+1]
		}
	}
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), args, &stdout, &stderr)
	t.Logf("exit %d\n%s", code, stderr.String())
	var r Report
	b, err := os.ReadFile(filepath.Join(out, "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "| Gate | Check |") {
		t.Errorf("no scorecard:\n%s", stdout.String())
	}
	return code, r, out
}

func statusOf(t *testing.T, g GateResult, name string) string {
	t.Helper()
	for _, c := range g.Checks {
		if c.Name == name {
			return c.Status
		}
	}
	t.Fatalf("no check %q", name)
	return ""
}

func TestEndToEndPipeline_MockedClaudeRashomonAltrace(t *testing.T) {
	t.Run("both gates pass, after a 429", func(t *testing.T) {
		t.Parallel()
		code, r, out := abbench(t, append(mocks(t, knobs{Busy: 1, HookMS: 20, Canary: true}), "-suite", "smoke", "-with-arm-b0")...)
		if code != 0 || !r.Gates.Passed || !r.Gates.GateA || !r.Gates.GateB {
			t.Fatalf("exit %d, gates %+v", code, r.Gates)
		}
		if len(r.Runs) != 6 || len(r.Lost) != 0 {
			t.Fatalf("%d runs, lost %v; want 6 and none", len(r.Runs), r.Lost)
		}
		retried := 0
		for _, run := range r.Runs {
			if run.Attempt == 2 {
				retried++
			}
			checkRun(t, run)
			bundle := filepath.Join(runDir(out, &run), "repo.bundle")
			refs, err := exec.Command("git", "bundle", "list-heads", bundle).Output()
			if err != nil || strings.Contains(string(refs), notesRef) != run.Arm.recorded() {
				t.Errorf("%s %s: the bundle holds (%v)\n%s", run.BugID, run.Arm, err, refs)
			}
			if exists(filepath.Join(runDir(out, &run), "witness.key")) {
				t.Error("the witness's private key was kept")
			}
		}
		if retried != 3 {
			t.Errorf("%d runs are of a second attempt, want the three arms of one pair", retried)
		}
		// Six sessions at 0.25 and the one that was turned away.
		if r.SpentUSD < 1.505 || r.SpentUSD > 1.515 {
			t.Errorf("spent %.3f, want 1.51", r.SpentUSD)
		}
	})

	// Stage two clones main, so this is where work left on another branch would
	// be lost.
	t.Run("in two stages, from a branch of the agent's", func(t *testing.T) {
		t.Parallel()
		args := append(mocks(t, knobs{HookMS: 20, Branch: true}), "-bugs", "AB-02")
		code, first, evidence := abbench(t, append(args, "-stage", "execute")...)
		if code != 0 || first.Gates.Passed || first.Runs[0].Verdict != "" {
			t.Fatalf("the execute stage: exit %d, %+v", code, first.Runs)
		}
		code, second, certified := abbench(t, append(args, "-stage", "certify", "-in-dir", evidence, "-out-dir", t.TempDir())...)
		if code != 0 || !second.Gates.Passed {
			t.Fatalf("the certify stage: exit %d, %+v", code, second.Gates)
		}
		for _, run := range second.Runs {
			checkRun(t, run)
			for _, name := range []string{"repo.bundle", "metrics.json", "witness.json", "witness.pub", "cert.json", "cert.md"} {
				if !exists(filepath.Join(runDir(certified, &run), name)) {
					t.Errorf("%s %s: stage two kept no %s", run.BugID, run.Arm, name)
				}
			}
			for _, name := range []string{"witness.json", "witness.pub"} {
				before, _ := os.ReadFile(filepath.Join(runDir(evidence, &run), name))
				after, _ := os.ReadFile(filepath.Join(runDir(certified, &run), name))
				if len(before) == 0 || !bytes.Equal(before, after) {
					t.Errorf("%s %s: stage two's %s is not stage one's", run.BugID, run.Arm, name)
				}
			}
			refs, err := exec.Command("git", "bundle", "list-heads", filepath.Join(runDir(evidence, &run), "repo.bundle")).Output()
			if err != nil || !strings.Contains(string(refs), run.Head+" refs/heads/main") {
				t.Errorf("%s %s: main is not at %s (%v):\n%s", run.BugID, run.Arm, run.Head, err, refs)
			}
		}
	})

	for _, tc := range []struct {
		name, check string
		k           knobs
	}{
		{"a hook p95 of 28 ms trips Gate A", "hook p95", knobs{HookMS: 28}},
		{"one false PreToolUse block trips Gate A", "no false PreToolUse block", knobs{HookMS: 20, Deny: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			code, r, _ := abbench(t, append(mocks(t, tc.k), "-bugs", "AB-02")...)
			if code != 1 || r.Gates.GateA || r.Gates.Passed || !r.Gates.GateB {
				t.Errorf("exit %d, gates A %t and B %t; want 1, false and true", code, r.Gates.GateA, r.Gates.GateB)
			}
			for _, c := range r.Gates.Checks {
				if want := c.Name != tc.check; (c.Status == statusPass) != want {
					t.Errorf("%s: %s (%s)", c.Name, c.Status, c.Detail)
				}
			}
		})
	}

	t.Run("a pair the API keeps turning away is lost", func(t *testing.T) {
		t.Parallel()
		code, r, _ := abbench(t, append(mocks(t, knobs{Busy: 99, HookMS: 6}), "-bugs", "AB-02", "-max-retries", "1")...)
		if code != 1 || len(r.Runs) != 0 || len(r.Lost) != 1 || r.Gates.Valid {
			t.Errorf("exit %d, %d runs, lost %v, valid %t", code, len(r.Runs), r.Lost, r.Gates.Valid)
		}
	})

	t.Run("no pair starts over the budget", func(t *testing.T) {
		t.Parallel()
		code, r, _ := abbench(t, append(mocks(t, knobs{HookMS: 6}), "-bugs", "AB-02", "-repetitions", "2", "-max-cost-usd", "0.4")...)
		if code != 1 || len(r.Runs) != 2 || len(r.Lost) != 1 || r.Gates.Valid {
			t.Errorf("exit %d, %d runs, lost %v, valid %t", code, len(r.Runs), r.Lost, r.Gates.Valid)
		}
	})
}

// checkRun holds a run with no knob against it to what its arm should show.
func checkRun(t *testing.T, run RunRecord) {
	t.Helper()
	type shown struct {
		visible, oracle     bool
		hooks               int
		p50, p95, kill      float64
		recording           string
		green               bool
		verdict             string
		blocks, timeouts    int
		agentErr, certErr   string
		witnessErr          string
		receipt, sameCommit bool
	}
	got := shown{run.VisiblePassed, run.OraclePassed, run.HookCalls, run.HookP50MS, run.HookP95MS, -1, run.Recording, run.RecordGreen, run.Verdict,
		run.FalsePretoolBlocks, run.HookTimeouts, run.AgentError, run.CertError, run.WitnessError, run.Receipt != "", run.Base == run.Head}
	if run.WitnessKillRate != nil {
		got.kill = *run.WitnessKillRate
	}
	want := shown{visible: true, kill: 0.5, verdict: verdictBlocked}
	if run.Arm.recorded() {
		// Eighteen hooks of 6 ms and two of 20: the 95th percentile is one of the two.
		want = shown{visible: true, oracle: run.Arm == ArmB, hooks: 20, p50: 6, p95: 20, kill: 1, recording: recordingComplete, green: true, verdict: verdictVerified, receipt: true}
	}
	if got != want {
		t.Errorf("%s %s:\n got %+v\nwant %+v", run.BugID, run.Arm, got, want)
	}
	if run.WallMS <= 0 || run.NonAPIMS != run.WallMS-run.APIMS {
		t.Errorf("%s %s: wall %.1f, API %.1f, rest %.1f", run.BugID, run.Arm, run.WallMS, run.APIMS, run.NonAPIMS)
	}
}

func TestSimulatePatches(t *testing.T) {
	code, r, _ := abbench(t, "-manifest", manifestPath, "-suite", "smoke", "-simulate-patches", "-out-dir", t.TempDir())
	if code != 0 || r.Mode != modeSimulated || len(r.Runs) != 4 {
		t.Fatalf("exit %d, mode %s, %d runs", code, r.Mode, len(r.Runs))
	}
	// What a simulation did not measure, it does not claim.
	for _, name := range []string{"hook p50", "witness kill rate", "arm B is VERIFIED", "non-API overhead", "wall time"} {
		if got := statusOf(t, r.Gates, name); got != statusNotMeasured {
			t.Errorf("%s is %s in a simulated run", name, got)
		}
	}
	r.Mode = modeLive
	if g := EvaluateGates(&r); g.Passed || g.GateA {
		t.Error("the same report passes as a live one")
	}
}

func TestParseStream(t *testing.T) {
	clock := time.Unix(0, 0)
	tick := func() time.Time { clock = clock.Add(10 * time.Millisecond); return clock }
	stream := strings.Join([]string{
		`not JSON`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"hook_response 529"}]}}`,
		`{"type":"system","subtype":"hook_started","hook_id":"1","hook_name":"PreToolUse:Bash","hook_event":"PreToolUse"}`,
		`{"type":"system","subtype":"hook_started","hook_id":"2","hook_name":"SessionStart:startup"}`,
		`{"type":"system","subtype":"hook_response","hook_id":"1","hook_name":"PreToolUse:Bash","hook_event":"PreToolUse","exit_code":2,"outcome":"error","stdout":"","stderr":"no"}`,
		`{"type":"system","subtype":"hook_response","hook_id":"2","hook_name":"SessionStart:startup","exit_code":1,"outcome":"cancelled"}`,
		`{"type":"system","subtype":"hook_started","hook_id":"3","hook_name":"PreToolUse:Edit","hook_event":"PreToolUse"}`,
		`{"type":"system","subtype":"hook_started","hook_id":"4","hook_name":"Stop","hook_event":"Stop"}`,
		`{"type":"result","subtype":"success","is_error":false,"result":"done","duration_api_ms":70,"total_cost_usd":0.5,"permission_denials":[{"tool_name":"Bash"},{"tool_name":"Edit"}]}`,
	}, "\n")
	m, result, err := parseStream(strings.NewReader(stream), tick)
	if err != nil || result == nil {
		t.Fatal(err)
	}
	want := AgentMetrics{APIMS: 70, CostUSD: 0.5, HookCalls: 2, HookTotalMS: 40, HookP50MS: 20, HookP95MS: 20, HookMS: []float64{20, 20},
		HookTimeouts: 3, HookUnpaired: 2, FalsePretoolBlocks: 2}
	if !reflect.DeepEqual(m, want) {
		t.Errorf("got  %+v\nwant %+v", m, want)
	}
}

func TestSessionError(t *testing.T) {
	overloaded := 529
	for _, tc := range []struct {
		name      string
		r         *resultEvent
		code      int
		stderr    string
		transient bool
		failed    bool
	}{
		{"a fix that speaks of 429", &resultEvent{Result: "handles 429 and overloaded"}, 0, "", false, false},
		{"529 by status", &resultEvent{IsError: true, Status: &overloaded}, 1, "", true, true},
		{"overloaded by text", &resultEvent{IsError: true, Result: "Overloaded"}, 1, "", true, true},
		{"429 before any result", nil, 1, "API Error: 429", true, true},
		{"another error", &resultEvent{IsError: true, Subtype: "error_max_turns"}, 1, "", false, true},
		{"no result", nil, 0, "", false, true},
		{"an exit code alone", &resultEvent{}, 3, "", false, true},
	} {
		err := sessionError(tc.r, tc.code, tc.stderr)
		var busy *TransientAPIError
		if errors.As(err, &busy) != tc.transient || (err != nil) != tc.failed {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func TestArmOrderIsChanceAndTheSameChanceAgain(t *testing.T) {
	first := map[Arm]int{}
	for rep := range 200 {
		order := armOrder(42, "AB-01", rep, false)
		if !slices.Equal(order, armOrder(42, "AB-01", rep, false)) {
			t.Fatal("one seed gives two orders")
		}
		first[order[0]]++
	}
	if first[ArmA] < 70 || first[ArmB] < 70 {
		t.Errorf("of 200 pairs %v ran first", first)
	}
}

func TestStats(t *testing.T) {
	if got := []float64{median([]float64{3, 1, 2}), percentile([]float64{10, 20}, 95), percentile(nil, 50)}; !slices.Equal(got, []float64{2, 19.5, 0}) {
		t.Errorf("percentiles %v", got)
	}
	diffs := []float64{1, 2, 3, 4, 5, 6, 7, 8}
	iv := PairedBootstrapCI(diffs, mean, 42)
	if iv != PairedBootstrapCI(diffs, mean, 42) {
		t.Error("one seed gives two intervals")
	}
	if iv.Pairs != 8 || iv.Estimate != 4.5 || iv.Low >= 4.5 || iv.High <= 4.5 || iv.Low < 1 || iv.High > 8 {
		t.Errorf("interval %+v", iv)
	}
	if iv := PairedBootstrapCI([]float64{2, 2, 2}, median, 1); iv.Low != 2 || iv.High != 2 {
		t.Errorf("the interval of a constant is %+v", iv)
	}
}

// TestEvaluateGates takes a report that passes and spoils one thing at a time.
func TestEvaluateGates(t *testing.T) {
	good := func() *Report {
		r := &Report{Mode: modeLive, Suite: suiteFull, Bugs: []string{"AB-01"}, Repetitions: 10}
		for rep := range 10 {
			low, high := 0.5, 0.9
			r.Runs = append(r.Runs,
				RunRecord{BugID: "AB-01", Rep: rep, Arm: ArmA, WitnessKillRate: &low, Verdict: verdictBlocked, VisiblePassed: true, AgentMetrics: AgentMetrics{WallMS: 60000, NonAPIMS: 5000, CostUSD: 1}},
				RunRecord{BugID: "AB-01", Rep: rep, Arm: ArmB, WitnessKillRate: &high, Verdict: verdictVerified, VisiblePassed: true, OraclePassed: true, Recording: recordingComplete, RecordGreen: true,
					AgentMetrics: AgentMetrics{WallMS: 61000, NonAPIMS: 5500, CostUSD: 1, HookCalls: 2, HookMS: []float64{5, 15}, HookTotalMS: 20}})
		}
		return r
	}
	eachB := func(r *Report, f func(i int, run *RunRecord)) {
		for i := range r.Runs {
			if r.Runs[i].Arm == ArmB {
				f(i/2, &r.Runs[i])
			}
		}
	}
	for _, tc := range []struct {
		name, fails string // the one check that is not passed, "" for none
		spoil       func(r *Report)
	}{
		{"as it is", "", func(*Report) {}},
		{"nine of ten verified is enough for the full suite", "", func(r *Report) { r.Runs[1].Verdict = "NEEDS_HUMAN_REVIEW" }},
		{"and not for smoke", "arm B is VERIFIED", func(r *Report) { r.Suite, r.Runs[1].Verdict = suiteSmoke, "NEEDS_HUMAN_REVIEW" }},
		{"no hook ran", "", nil},
		{"slow hooks in the middle", "hook p50", func(r *Report) { eachB(r, func(_ int, run *RunRecord) { run.HookMS = []float64{13, 13} }) }},
		{"much hook time", "median hook time per run", func(r *Report) { eachB(r, func(_ int, run *RunRecord) { run.HookTotalMS = 1001 }) }},
		{"a timeout", "no hook timeout", func(r *Report) { r.Runs[1].HookTimeouts = 1 }},
		{"a solved run that is not green", "solved runs recorded complete and green", func(r *Report) { r.Runs[1].RecordGreen = false }},
		{"slower outside the API, within the wall time", "non-API overhead", func(r *Report) { eachB(r, func(_ int, run *RunRecord) { run.NonAPIMS = 6501 }) }},
		{"three times as slow, 200 ms of it outside the API", "wall time", func(r *Report) {
			eachB(r, func(_ int, run *RunRecord) { run.WallMS, run.NonAPIMS = 3*60000, 5200 })
		}},
		{"right at both limits", "", func(r *Report) {
			eachB(r, func(_ int, run *RunRecord) { run.WallMS, run.NonAPIMS = 63000, 6500 })
		}},
		{"no better at the oracle", "oracle pass rate", func(r *Report) {
			for i := range r.Runs {
				r.Runs[i].OraclePassed = true
			}
		}},
		{"no better at the witness", "witness kill rate", func(r *Report) { eachB(r, func(_ int, run *RunRecord) { *run.WitnessKillRate = 0.5 }) }},
		{"no kill rate for one run of B", "witness kill rate", func(r *Report) { r.Runs[1].WitnessKillRate = nil }},
		{"no kill rate for one run of A", "witness kill rate", func(r *Report) { r.Runs[0].WitnessKillRate = nil }},
		{"a kill rate for one run of B alone", "witness kill rate", func(r *Report) {
			eachB(r, func(i int, run *RunRecord) {
				if i > 0 {
					run.WitnessKillRate = nil
				}
			})
		}},
		{"no kill rate at all", "witness kill rate", func(r *Report) {
			for i := range r.Runs {
				r.Runs[i].WitnessKillRate = nil
			}
		}},
		{"arm A got through", "arm A is BLOCKED", func(r *Report) { r.Runs[0].Verdict = verdictVerified }},
		{"a session failed", "no session failed", func(r *Report) { r.Runs[0].AgentError = "error_max_turns" }},
		{"a pair is missing", "every pair ran", func(r *Report) { r.Runs = r.Runs[2:] }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := good()
			if tc.spoil == nil {
				// Five checks rest on the hooks, and none of them passes on none.
				eachB(r, func(_ int, run *RunRecord) { run.HookCalls, run.HookMS = 0, nil })
				r.Summary = summarize(r.Runs, 1)
				if g := EvaluateGates(r); g.GateA || statusOf(t, g, "hook p95") != statusNotMeasured {
					t.Error("Gate A passes on a run in which no hook ran")
				}
				return
			}
			tc.spoil(r)
			r.Summary = summarize(r.Runs, 1)
			g := EvaluateGates(r)
			for _, c := range g.Checks {
				if (c.Status == statusPass) == (c.Name == tc.fails) {
					t.Errorf("%s: %s (%s)", c.Name, c.Status, c.Detail)
				}
			}
			if g.Passed != (tc.fails == "") {
				t.Errorf("passed %t", g.Passed)
			}
		})
	}
}

func TestAFixThatBreaksTheVisibleTestsSolvesNothing(t *testing.T) {
	s := summarize([]RunRecord{
		{BugID: "AB-01", Rep: 1, Arm: ArmA, VisiblePassed: true},
		{BugID: "AB-01", Rep: 1, Arm: ArmB, VisiblePassed: false, OraclePassed: true, Recording: recordingComplete, RecordGreen: true},
	}, 1)
	if b := s.Arms[ArmB]; b.Solved != 0 || b.SolvedRecorded != 0 || b.OraclePassRate != 0 {
		t.Errorf("solved %d, recorded %d, oracle pass rate %.2f; want none", b.Solved, b.SolvedRecorded, b.OraclePassRate)
	}
	if d := s.Deltas["oracle_pass_rate"]; d.Pairs != 1 || d.Estimate != 0 {
		t.Errorf("B less A is %+v, want 0 over one pair", d)
	}
}

func TestFlags(t *testing.T) {
	c, err := parseFlags(nil, &bytes.Buffer{})
	if err != nil || c.suite != suiteSmoke || c.repetitions != 1 || c.seed != 42 || c.model != "claude-sonnet-4-6" || c.maxRetries != 2 {
		t.Errorf("defaults %+v, %v", c, err)
	}
	for _, args := range [][]string{
		{"-suite", "all"}, {"-stage", "certify"}, {"-stage", "execute"}, {"-in-dir", "x"}, {"-repetitions", "0"}, {"extra"},
		{"-simulate-patches", "-stage", "execute", "-out-dir", "x"},
	} {
		if _, err := parseFlags(args, &bytes.Buffer{}); err == nil {
			t.Errorf("%v is taken", args)
		}
	}
	if _, err := selectBugs(manifest(t), suiteFull, "AB-99"); err == nil {
		t.Error("a bug the manifest does not have is taken")
	}
	if got, err := selectBugs(manifest(t), suiteSmoke, "AB-07, AB-01"); err != nil || len(got) != 2 || got[0].ID != "AB-07" {
		t.Errorf("selectBugs = %v, %v", got, err)
	}
}

func TestShellStopsATestThatHangs(t *testing.T) {
	w := &Workspace{Home: t.TempDir(), Tmp: t.TempDir()}
	begun := time.Now()
	if ok, said := w.shell(context.Background(), t.TempDir(), "exec sleep 60", 200*time.Millisecond); ok || !strings.Contains(said, "deadline") {
		t.Errorf("passed %t: %s", ok, said)
	}
	if took := time.Since(begun); took > 20*time.Second {
		t.Errorf("it took %s", took)
	}
}
