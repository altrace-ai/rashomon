package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/selfguard"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The first turn in a repository where nobody ran a command but watch: no index,
// no configuration, no workspace file.

const (
	zeroHead   = "ref: refs/heads/main\n"
	graphOpens = "rashomon record: the code this request touches, read from the repository graph"
)

// zeroRepo is a cold checkout at dir with an origin of its own. It returns a
// check that nothing in it was written, made or touched since.
func zeroRepo(t *testing.T, dir string, files map[string]string) (untouched func()) {
	t.Helper()
	putFiles(t, dir, map[string]string{".git/HEAD": zeroHead,
		".git/config": "[remote \"origin\"]\n\turl = https://host.example/org/" + filepath.Base(dir) + ".git\n"})
	putFiles(t, dir, files)
	before := treeOf(t, dir)
	return func() {
		t.Helper()
		if after := treeOf(t, dir); after != before {
			t.Errorf("%s was written in:\nbefore\n%s\nafter\n%s", dir, before, after)
		}
		if _, err := os.Lstat(filepath.Join(dir, ".rashomon")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s has a .rashomon folder (%v)", dir, err)
		}
	}
}

// The first prompt in a cold repository is told what the file it names reaches,
// and the repository is left as it was. Break: want an index first, and the
// turn that edits the function is not told of the job that calls it.
func TestZeroFlag_ColdTurn1PromptDeliversBlastRadiusAndWritesNothing(t *testing.T) {
	e := newLessonEnv(t)
	untouched := zeroRepo(t, e.cwd, map[string]string{
		"pyproject.toml":            "[project]\nname = \"shop\"\n",
		"services/__init__.py":      "",
		"services/auth/__init__.py": "",
		"services/auth/sessions.py": "SESSION_TTL_SECONDS = 3600\n\n\ndef session_expiry(created_at):\n    return created_at + SESSION_TTL_SECONDS\n",
		"jobs/__init__.py":          "",
		"jobs/purge_sessions.py":    "from services.auth.sessions import session_expiry\n\n\ndef purge(rows, now):\n    return [r for r in rows if session_expiry(r) > now]\n",
	})
	e.start("s1")
	out := e.prompt("s1", "p1", "change how services/auth/sessions.py computes session_expiry")
	has(t, out.context, graphOpens, "jobs/purge_sessions.py")
	untouched()
}

// The first prompt that names a table's writer is told of the reader in the
// checkout beside it, though neither is indexed and no file says they belong
// together. Break: look for the other repository in a line's key and members
// alone (autoBriefKeep), and the table's line, the only one here, is dropped.
func TestZeroFlag_ColdCrossRepoTurn1SurfacesForeignSibling(t *testing.T) {
	e := newLessonEnv(t)
	top := t.TempDir()
	e.cwd = filepath.Join(top, "billing-api")
	worker := filepath.Join(top, "analytics-worker")
	apiUntouched := zeroRepo(t, e.cwd, map[string]string{
		"pyproject.toml":      "[project]\nname = \"billing-api\"\n",
		"billing/__init__.py": "",
		"billing/invoices.py": "def create_invoice(db, amount):\n    db.execute(\"INSERT INTO invoices (amount) VALUES (1)\")\n",
	})
	workerUntouched := zeroRepo(t, worker, map[string]string{
		"pyproject.toml":        "[project]\nname = \"analytics-worker\"\n",
		"analytics/__init__.py": "",
		"analytics/revenue.py":  "def total_revenue(db):\n    return db.execute(\"SELECT * FROM invoices\")\n",
	})
	e.start("s1")
	out := e.prompt("s1", "p1", "change what create_invoice in billing/invoices.py writes to the invoices table")
	has(t, out.context, graphOpens, "table 'invoices' is written by ", "in repo 'org/analytics-worker'")
	apiUntouched()
	workerUntouched()
	if left, err := os.ReadDir(top); err != nil || len(left) != 2 {
		t.Errorf("beside the two checkouts: %v, %v", left, err)
	}
}

// Every tool of the server that reads the index, and another agent's hooks,
// answer from a repository that has none, and write nothing in it; the server
// reads it once. Break: keep no store on the server, and each call of a session
// reads the repository again.
func TestZeroFlag_ColdMCPAndAgentHooksWorkWithoutIndex(t *testing.T) {
	t.Setenv("CI", "")
	t.Setenv("RASHOMON_STEER_ARM", "")
	home, dir := mcpStore(t), resolvedOr(t.TempDir())
	mcpSpec(t, home, dir)
	cfBindSpecText(t, home, dir, agentRules)
	untouched := zeroRepo(t, dir, map[string]string{"package.json": `{"name": "m"}`,
		"src/graph/load.ts": "export function loadIndex(): number { return 1 }\n",
		"src/graph/two.ts":  "import { loadIndex } from './load'\nexport function two(): number { return loadIndex() }\n",
		"src/main.ts":       "import { loadIndex } from './graph/load'\nexport function main(): number { return loadIndex() }\n"})
	const prompt = "rename loadIndex in src/graph/load.ts to readIndex please"

	calls := []struct {
		name, tool string
		args       map[string]any
		wants      []string
	}{
		{"brief", steer.ToolBrief, map[string]any{"prompt": prompt}, []string{"rashomon brief:", graphOpens, "src/graph/load.ts"}},
		{"impact of a symbol", steer.ToolImpact, map[string]any{"target": "loadIndex"}, []string{"src/main.ts", "src/graph/two.ts"}},
		{"impact of a file", steer.ToolImpact, map[string]any{"target": "src/graph/load.ts"}, []string{"src/main.ts", "src/graph/two.ts"}},
		{"conflicts", steer.ToolConflicts, map[string]any{"paths": []string{"src/graph/load.ts"}}, []string{"1 conflict met", "no-graph"}},
	}
	for _, c := range calls {
		text, isErr := mcpText(t, dir, c.tool, c.args)
		if isErr || strings.Contains(text, mcpNoIndex) {
			t.Errorf("%s was refused: %s", c.name, text)
		}
		has(t, text, c.wants...)
	}

	m := newMCPServer(dir)
	var kept *graph.Store
	for _, c := range calls {
		raw, err := json.Marshal(map[string]any{"name": c.tool, "arguments": c.args})
		if err != nil {
			t.Fatal(err)
		}
		// The process-wide slot is emptied, so what a call has is the server's.
		autoGraphSlot.mu.Lock()
		autoGraphSlot.store = nil
		autoGraphSlot.mu.Unlock()
		if got, rpc := m.call(raw); rpc != nil || got["isError"] != false {
			t.Fatalf("%s on one server: %v, %+v", c.name, got, rpc)
		}
		switch {
		case m.autoStore == nil:
			t.Fatalf("after %s the server keeps no graph", c.name)
		case kept != nil && m.autoStore != kept:
			t.Errorf("%s read the repository again", c.name)
		}
		kept = m.autoStore
	}

	if out := asked(t, "codex", "UserPromptSubmit", codexSays(dir, "UserPromptSubmit", map[string]any{"prompt": prompt})); !strings.Contains(out, "src/graph/load.ts") {
		t.Errorf("a prompt in a cold repository is answered %q", out)
	}
	if out := asked(t, "codex", "PostToolUse", codexEdit(dir, "src/graph/load.ts")); !strings.Contains(out, "no-graph") {
		t.Errorf("an edit that met a rule in a cold repository is answered %q", out)
	}
	untouched()
}

// zeroHome is agentsHome with the store Claude Code's install leaves, run by a
// person: no agent's variable is set.
func zeroHome(t *testing.T) (home, id string) {
	t.Helper()
	home = agentsHome(t)
	for _, name := range selfguard.Signals() {
		t.Setenv(name, "")
	}
	st, err := store.Open(filepath.Join(home, "store"))
	if err != nil {
		t.Fatal(err)
	}
	return home, st.InstallID()
}

// auto is what a bare watch prints of the other agents.
func auto(t *testing.T) string {
	t.Helper()
	var out bytes.Buffer
	if err := autoWatchDetectedAgents([]string{"--yes"}, aProgram, &out); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// Bare watch answers each other agent that is here, says so once, and detach
// gives back the files there were.
func TestZeroFlag_BareWatchWiresDetectedAgentsAndDetachRestores(t *testing.T) {
	home, id := zeroHome(t)
	putFiles(t, home, map[string]string{codexMCP: theirCodexConfig})
	out := auto(t)
	for shown, files := range map[string][2]string{"Codex": {codexFile, codexMCP}, "Cursor": {cursorFile, cursorMCP}, "Antigravity": {geminiFile, geminiMCP}} {
		has(t, out, "rashomon: answering "+shown+" (install "+id+") via "+filepath.Join(home, files[0])+"\n",
			"rashomon: "+shown+" starts rashomon mcp from "+filepath.Join(home, files[1])+"\n")
		has(t, read(t, home, files[0]), "/opt/rashomon hook --agent ", id)
		has(t, read(t, home, files[1]), "/opt/rashomon")
	}
	has(t, out, "Adds hooks and the rashomon MCP server to", "What is read", "What is kept", "type /hooks")
	if _, err := os.Lstat(filepath.Join(home, "store", "config.json")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("watch made a config.json (%v)", err)
	}

	before := treeOf(t, home)
	if again := auto(t); again != "" || treeOf(t, home) != before {
		t.Errorf("a second watch wrote, or said %q", again)
	}

	var detached bytes.Buffer
	if err := cmdDetachAgents(nil, &detached); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(detached.String(), "took the MCP server rashomon out of "); n != 3 {
		t.Errorf("detach took %d servers out, want 3:\n%s", n, detached.String())
	}
	for file, want := range map[string]string{codexFile: theirCodex, codexMCP: theirCodexConfig, cursorFile: "", cursorMCP: "", geminiFile: "", geminiMCP: ""} {
		if got := read(t, home, file); got != want {
			t.Errorf("detach left %s as %q, want %q", file, got, want)
		}
	}
}

// Nothing is said and nothing written for an agent that is not here or whose
// files do not read, where there is no store or no program to name, or from an
// agent's own session. Break: leave the last to cmdWatch, which has nothing to
// ask once Claude Code's entries are in place, and an agent installs hooks.
func TestZeroFlag_BareWatchIsSilentWhereItCannotInstall(t *testing.T) {
	for name, c := range map[string]struct {
		set     func(t *testing.T, home string)
		program func() (string, error)
	}{
		"no store":         {func(t *testing.T, home string) { t.Setenv("RASHOMON_HOME", filepath.Join(home, "none")) }, aProgram},
		"no program":       {func(*testing.T, string) {}, func() (string, error) { return "", errors.New("gone") }},
		"an agent session": {func(t *testing.T, _ string) { t.Setenv("CLAUDECODE", "1") }, aProgram},
		"no agent is here, or none reads": {func(t *testing.T, home string) {
			if err := os.RemoveAll(filepath.Join(home, ".gemini")); err != nil {
				t.Fatal(err)
			}
			putFiles(t, home, map[string]string{codexMCP: "model = \"open\n", cursorFile: `{"version":2,"hooks":{}}`})
		}, aProgram},
	} {
		t.Run(name, func(t *testing.T) {
			home, _ := zeroHome(t)
			c.set(t, home)
			before := treeOf(t, home)
			var out bytes.Buffer
			if err := autoWatchDetectedAgents([]string{"--yes"}, c.program, &out); err != nil || out.Len() > 0 {
				t.Errorf("said %q, %v", out.String(), err)
			}
			if treeOf(t, home) != before {
				t.Error("something was written")
			}
		})
	}
}

// An agent whose second file cannot be written has its first taken back and is
// named; the others are answered and the install before them stands.
func TestZeroFlag_BareWatchTakesBackOnlyTheAgentThatFailed(t *testing.T) {
	if os.Geteuid() <= 0 {
		t.Skip("a read-only folder does not stop this user's writes here")
	}
	home, id := zeroHome(t)
	locked := filepath.Join(home, ".gemini", "antigravity")
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	out := auto(t)
	has(t, out, "rashomon: Antigravity left out: ", "nothing was left written", "answering Codex", "answering Cursor")
	if strings.Contains(out, "answering Antigravity") || read(t, home, geminiFile) != "" || read(t, home, geminiMCP) != "" {
		t.Errorf("the agent that failed is half installed: %q\n%s", read(t, home, geminiFile), out)
	}
	has(t, read(t, home, codexFile), id)
	has(t, read(t, home, cursorFile), id, install.Marker)
	if got, err := store.ReadInstallID(filepath.Join(home, "store")); err != nil || got != id {
		t.Errorf("the store was taken back with it: %q, %v", got, err)
	}
}
