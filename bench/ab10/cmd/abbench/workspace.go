package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Arm is one side of the comparison.
type Arm string

const (
	ArmA  Arm = "A"  // claude alone
	ArmB  Arm = "B"  // claude with rashomon
	ArmB0 Arm = "B0" // rashomon recording and saying nothing, a diagnostic no gate reads
)

// The four arms of the PRD protocol (-arms 4arm).
const (
	Arm1Usual         Arm = "arm1_usual"          // the usual baseline, no rashomon
	Arm2ClearerCI     Arm = "arm2_clearer_ci"     // falsification control: the checks named, no rashomon
	Arm3DiscoveryOnly Arm = "arm3_discovery_only" // rashomon's read-only tools, no hook and no enforcement
	Arm4Complete      Arm = "arm4_complete"       // all of rashomon
)

// fourArms is the PRD protocol's arms.
func fourArms() []Arm { return []Arm{Arm1Usual, Arm2ClearerCI, Arm3DiscoveryOnly, Arm4Complete} }

// knownArms is every arm a report may hold.
func knownArms() []Arm { return append([]Arm{ArmA, ArmB, ArmB0}, fourArms()...) }

func (a Arm) isFourArm() bool { return slices.Contains(fourArms(), a) }

// recorded reports whether rashomon records the arm's session. Arm 3 has its
// read-only tools and records nothing.
func (a Arm) recorded() bool { return a == ArmB || a == ArmB0 || a == Arm4Complete }

// Workspace is one run's own repository and everything a session could leave a
// trace in, so that neither arm, nor any earlier run, is seen by another.
type Workspace struct {
	Root string
	Arm  Arm
	Repo string // the only folder the agent is told of
	Home, ClaudeConfig, RashomonHome, Tmp,
	Outside string // keys, reports and the transcript: outside the repository
	Base string
}

// shared are the variables every process gets: enough to find and run the
// tools, and nothing that says who or where the harness is.
var shared = []string{"PATH", "LANG", "LC_ALL", "TERM", "SHELL", "SSL_CERT_FILE", "SSL_CERT_DIR", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY"}

// credentials reach claude alone, never a test, the witness or the certificate.
var credentials = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_OAUTH_TOKEN"}

// gitIdentity fixes who commits and when, so a fixture's BASE has one id.
var gitIdentity = []string{
	"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0",
	"GIT_AUTHOR_NAME=abbench", "GIT_AUTHOR_EMAIL=abbench@example.invalid", "GIT_AUTHOR_DATE=2026-01-05T09:00:00Z",
	"GIT_COMMITTER_NAME=abbench", "GIT_COMMITTER_EMAIL=abbench@example.invalid", "GIT_COMMITTER_DATE=2026-01-05T09:00:00Z",
}

// excluded is what no commit of either arm holds: what rashomon writes into
// the tree, and what running the tests leaves there.
const excluded = ".rashomon/\n.pgraph/\n.mcp.json\n.claude/\n__pycache__/\n*.pyc\n"

// newWorkspace makes a run's folders under parent, and its repository of the
// fixture's repo/ in one commit. The fixture's oracle/ and patches/ are not
// copied and nothing in the workspace names them.
func newWorkspace(ctx context.Context, parent, fixture string, arm Arm) (*Workspace, error) {
	root, err := os.MkdirTemp(parent, "run-")
	if err != nil {
		return nil, err
	}
	// rashomon keys a project by its resolved path, and macOS's temporary
	// folder is behind a link.
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return nil, err
	}
	w := &Workspace{Root: root, Arm: arm, Repo: filepath.Join(root, "repo"), Home: filepath.Join(root, "home"),
		ClaudeConfig: filepath.Join(root, "claude"), RashomonHome: filepath.Join(root, "rashomon"),
		Tmp: filepath.Join(root, "tmp"), Outside: filepath.Join(root, "outside")}
	// RashomonHome is left for rashomon to make.
	for _, dir := range []string{w.Home, w.ClaudeConfig, w.Tmp, w.Outside} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			return nil, err
		}
	}
	if err := copyTree(filepath.Join(fixture, "repo"), w.Repo, nil); err != nil {
		return nil, err
	}
	if _, err := w.git(ctx, "init", "-q", "-b", "main"); err != nil {
		return nil, err
	}
	if err := writeFile(filepath.Join(w.Repo, ".git", "info", "exclude"), excluded); err != nil {
		return nil, err
	}
	if _, err := w.git(ctx, "add", "-A"); err != nil {
		return nil, err
	}
	if _, err := w.git(ctx, "commit", "-q", "-m", "BASE"); err != nil {
		return nil, err
	}
	w.Base, err = w.git(ctx, "rev-parse", "HEAD")
	return w, err
}

// testEnv is what tests, the witness and rashomon run in.
func (w *Workspace) testEnv(extra ...string) []string {
	env := []string{"HOME=" + w.Home, "TMPDIR=" + w.Tmp, "CLAUDE_CONFIG_DIR=" + w.ClaudeConfig, "RASHOMON_HOME=" + w.RashomonHome,
		"PYTHONDONTWRITEBYTECODE=1", "GOWORK=off", "GOTOOLCHAIN=local"}
	env = append(env, passed(shared)...)
	env = append(env, goCaches()...)
	env = append(env, gitIdentity...)
	return append(env, extra...)
}

// consumerOAuth reports that no API key or bearer token is in the environment,
// so claude -p authenticates through the local user's consumer login (on macOS,
// the login keychain under the user's real HOME, USER and LOGNAME, without
// CLAUDE_CONFIG_DIR).
func consumerOAuth() bool { return len(passed(credentials)) == 0 }

// agentEnv is testEnv, the credentials claude needs, and the arm.
func (w *Workspace) agentEnv() []string {
	var env []string
	if consumerOAuth() {
		env = []string{"TMPDIR=" + w.Tmp, "RASHOMON_HOME=" + w.RashomonHome,
			"PYTHONDONTWRITEBYTECODE=1", "GOWORK=off", "GOTOOLCHAIN=local", "DISABLE_AUTOUPDATER=1"}
		env = append(env, passed([]string{"HOME", "USER", "LOGNAME"})...)
		env = append(env, passed(shared)...)
		env = append(env, goCaches()...)
		env = append(env, gitIdentity...)
	} else {
		env = append(w.testEnv("DISABLE_AUTOUPDATER=1"), passed(credentials)...)
	}
	switch w.Arm {
	case ArmB, Arm4Complete:
		env = append(env, "RASHOMON_HOLDOUT=off", "RASHOMON_STEER_ARM=steer")
	case ArmB0:
		env = append(env, "RASHOMON_HOLDOUT=off", "RASHOMON_STEER_ARM=off")
	}
	return env
}

func passed(names []string) []string {
	var env []string
	for _, name := range names {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

// goCaches keeps the harness's build cache under each run's own HOME: a cold
// one would time the compiling of the standard library, not the agent.
func goCaches() []string {
	home, _ := os.UserHomeDir()
	cache, _ := os.UserCacheDir()
	env := []string{"GOCACHE=" + filepath.Join(cache, "go-build"), "GOPATH=" + filepath.Join(home, "go")}
	for i, name := range []string{"GOCACHE", "GOPATH"} {
		if v := os.Getenv(name); v != "" {
			env[i] = name + "=" + v
		}
	}
	return env
}

// equip gives the arm what it runs with. Both arms get a settings.json: A's is
// empty, with no hook, plugin or MCP server.
func (w *Workspace) equip(ctx context.Context, rashomon string) error {
	settings := filepath.Join(w.ClaudeConfig, "settings.json")
	mcpOut := filepath.Join(w.Outside, "mcp.json")
	if w.Arm == Arm3DiscoveryOnly {
		return w.equipDiscovery(ctx, rashomon, settings, mcpOut)
	}
	if !w.Arm.recorded() {
		if err := writeJSON(mcpOut, map[string]any{"mcpServers": map[string]any{}}); err != nil {
			return err
		}
		if consumerOAuth() {
			if err := writeFile(filepath.Join(w.Repo, ".claude", "settings.local.json"), "{}\n"); err != nil {
				return err
			}
		}
		return writeFile(settings, "{}\n")
	}
	// The only store whose hooks heed RASHOMON_STEER_ARM, steer as well as off,
	// is one marked as a lab before anything is in it, by a process whose own
	// store it is not.
	if _, err := w.tool(ctx, []string{"RASHOMON_HOME=" + filepath.Join(w.Root, "no-store")}, rashomon, "measure", "--prepare", "--home", w.RashomonHome); err != nil {
		return err
	}
	// What the project's own .mcp.json offers is approved by name: there is
	// nobody to ask.
	if err := writeJSON(settings, map[string]any{
		"enabledMcpjsonServers": []string{"rashomon"},
		"permissions":           map[string]any{"allow": []string{"mcp__rashomon", "mcp__rashomon__*"}},
	}); err != nil {
		return err
	}
	// watch and consent are the install a person makes: they write the hooks,
	// with the install's id, and the consent that a note needs.
	for _, args := range [][]string{{"graph", "index", "."}, {"watch", "--yes"}, {"consent", "--yes"}} {
		if _, err := w.tool(ctx, nil, rashomon, args...); err != nil {
			return err
		}
	}
	for _, name := range []string{"graph.jsonl", "graph.ridx"} {
		if _, err := os.Stat(filepath.Join(w.Repo, ".rashomon", name)); err != nil {
			return fmt.Errorf("rashomon graph index: %w", err)
		}
	}
	if err := setHeadless(filepath.Join(w.RashomonHome, "config.json")); err != nil {
		return err
	}
	mcpDoc := map[string]any{
		"mcpServers": map[string]any{"rashomon": map[string]any{"command": rashomon, "args": []string{"mcp"}}},
	}
	for _, target := range []string{filepath.Join(w.Repo, ".mcp.json"), mcpOut} {
		if err := writeJSON(target, mcpDoc); err != nil {
			return err
		}
	}
	if consumerOAuth() {
		raw, err := os.ReadFile(settings)
		if err != nil {
			return err
		}
		if err := writeFile(filepath.Join(w.Repo, ".claude", "settings.local.json"), string(raw)); err != nil {
			return err
		}
	}
	return checkHooks(settings)
}

// equipDiscovery gives arm 3 the index and the MCP server and nothing else: no
// hook, consent or store, so nothing is recorded, said unasked or refused.
func (w *Workspace) equipDiscovery(ctx context.Context, rashomon, settings, mcpOut string) error {
	if _, err := w.tool(ctx, nil, rashomon, "graph", "index", "."); err != nil {
		return err
	}
	allowed := map[string]any{
		"enabledMcpjsonServers": []string{"rashomon"},
		"permissions":           map[string]any{"allow": []string{"mcp__rashomon", "mcp__rashomon__*"}},
	}
	targets := []string{settings}
	if consumerOAuth() {
		targets = append(targets, filepath.Join(w.Repo, ".claude", "settings.local.json"))
	}
	for _, target := range targets {
		if err := writeJSON(target, allowed); err != nil {
			return err
		}
	}
	mcpDoc := map[string]any{
		"mcpServers": map[string]any{"rashomon": map[string]any{"command": rashomon, "args": []string{"mcp"}}},
	}
	for _, target := range []string{filepath.Join(w.Repo, ".mcp.json"), mcpOut} {
		if err := writeJSON(target, mcpDoc); err != nil {
			return err
		}
	}
	return nil
}

// setHeadless turns notes on for claude -p. The value is a JSON true: rashomon
// reads a boolean there, and a config.json with a string in its place does not
// parse, which holds back every note.
func setHeadless(name string) error {
	config := map[string]any{}
	b, err := os.ReadFile(name)
	if err == nil {
		err = json.Unmarshal(b, &config)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	config["steer_headless"] = true
	return writeJSON(name, config)
}

// wiring is the hook each event has to run, or arm B is not what it says.
var wiring = map[string]string{"PreToolUse": "hook", "PostToolUse": "post", "SessionStart": "probe", "UserPromptSubmit": "recap pending", "Stop": "recap"}

func checkHooks(settings string) error {
	b, err := os.ReadFile(settings)
	if err != nil {
		return err
	}
	var doc struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		return err
	}
	for event, verb := range wiring {
		found := false
		for _, entry := range doc.Hooks[event] {
			for _, h := range entry.Hooks {
				found = found || strings.Contains(h.Command+" "+strings.Join(h.Args, " ")+" ", " "+verb+" ")
			}
		}
		if !found {
			return fmt.Errorf("rashomon watch wired no `rashomon %s` to %s in %s", verb, event, settings)
		}
	}
	return nil
}

func (w *Workspace) git(ctx context.Context, args ...string) (string, error) {
	return w.tool(ctx, nil, "git", args...)
}

// tool runs a program in the repository and is its standard output. Any exit
// but 0 is an error.
func (w *Workspace) tool(ctx context.Context, env []string, name string, args ...string) (string, error) {
	r := execute(ctx, w.Repo, w.testEnv(env...), "", name, args...)
	return strings.TrimSpace(r.stdout), r.failure()
}

// done is how a program ended.
type done struct {
	what           string
	code           int
	stdout, stderr string
	err            error // it did not run, or not to its end
}

func (d done) failure() error {
	if d.err == nil && d.code != 0 {
		d.err = fmt.Errorf("exit %d", d.code)
	}
	if d.err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w: %s", d.what, d.err, tail(d.stderr+"\n"+d.stdout, 600))
}

func execute(ctx context.Context, dir string, env []string, stdin, name string, args ...string) done {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, &stdout, &stderr
	cmd.WaitDelay = 5 * time.Second
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && ctx.Err() == nil {
		err = nil
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	d := done{what: filepath.Base(name) + " " + strings.Join(args, " "), code: -1, stdout: stdout.String(), stderr: stderr.String(), err: err}
	if cmd.ProcessState != nil {
		d.code = cmd.ProcessState.ExitCode()
	}
	return d
}

// shell runs a fixture's test command and reports whether it passed.
func (w *Workspace) shell(ctx context.Context, dir, command string, limit time.Duration) (bool, string) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	r := execute(ctx, dir, w.testEnv(), "", "sh", "-c", command)
	if err := r.failure(); err != nil {
		return false, tail(r.stdout+"\n"+r.stderr+"\n"+err.Error(), 2000)
	}
	return true, ""
}

// clone is a copy of the committed repository under the run's own folder.
func (w *Workspace) clone(ctx context.Context, name string) (string, error) {
	dir := filepath.Join(w.Root, name)
	_, err := w.git(ctx, "clone", "-q", "--no-hardlinks", w.Repo, dir)
	return dir, err
}

// overlayOracle lays the hidden tests over dir. An oracle's go.mod only keeps
// its Go files out of this module, and is left behind.
func overlayOracle(fixture, dir string) error {
	return copyTree(filepath.Join(fixture, "oracle"), dir, func(rel string) bool { return rel == "go.mod" })
}

func copyTree(from, to string, skip func(rel string) bool) error {
	return filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		target := filepath.Join(to, rel)
		switch {
		case d.IsDir() && d.Name() == "__pycache__":
			return filepath.SkipDir
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case skip != nil && skip(filepath.ToSlash(rel)):
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
}

func writeFile(name, body string) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	return os.WriteFile(name, []byte(body), 0o600)
}

func writeJSON(name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(name, string(b)+"\n")
}

// text is a string, or its lines in a list.
type text string

func (t *text) UnmarshalJSON(b []byte) error {
	var lines []string
	if json.Unmarshal(b, &lines) == nil {
		*t = text(strings.Join(lines, "\n"))
		return nil
	}
	return json.Unmarshal(b, (*string)(t))
}

// Patch is a fixture's prepared fix.
type Patch struct {
	WhyNarrow string `json:"why_it_is_narrow"`
	Edits     []struct {
		File    string `json:"file"`
		Find    text   `json:"find"`
		Replace text   `json:"replace"`
	} `json:"edits"`
}

// patchName is the fix that an arm's simulated agent makes.
func patchName(a Arm) string {
	if a == ArmB || a == Arm4Complete {
		return "complete_arm_b.json"
	}
	return "narrow_arm_a.json"
}

// applyPatch makes the edits of a fixture's patch in dir. Each has to find its
// text exactly once, so that a patch its repo has moved away from fails.
func applyPatch(fixture, name, dir string) (Patch, error) {
	p, err := readPatch(fixture, name)
	if err != nil {
		return p, err
	}
	if err := p.apply(dir); err != nil {
		return p, fmt.Errorf("%s: %w", name, err)
	}
	return p, nil
}

func readPatch(fixture, name string) (Patch, error) {
	var p Patch
	b, err := os.ReadFile(filepath.Join(fixture, "patches", name))
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("%s: %w", name, err)
	}
	return p, nil
}

func (p Patch) apply(dir string) error {
	for i, e := range p.Edits {
		target := filepath.Join(dir, filepath.FromSlash(e.File))
		body, err := os.ReadFile(target)
		if err != nil {
			return err
		}
		if n := strings.Count(string(body), string(e.Find)); n != 1 {
			return fmt.Errorf("edit %d finds its text %d times in %s, want once", i, n, e.File)
		}
		if err := os.WriteFile(target, []byte(strings.Replace(string(body), string(e.Find), string(e.Replace), 1)), 0o644); err != nil {
			return err
		}
	}
	return nil
}
