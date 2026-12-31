package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The first turn in a Go service nobody indexed, with the Python client of its
// route checked out beside it: no .rashomon/graph.jsonl, no .pgraph, no
// workspace file.

const (
	coldGoPrompt  = "Add currency validation to Charge in internal/charge/charge.go"
	coldGoHandler = "Change what Handle in internal/api/handler.go answers"
	coldGoTerse   = "check status"
	// coldGoBudget is the wall clock a cold first prompt has, index, brief and
	// the session's files together.
	coldGoBudget = 450 * time.Millisecond
	// coldGoSpec is a rule the edits here never meet, so the session keeps a
	// conflict base and no rule's note stands beside the brief.
	coldGoSpec = `{"rashomon_spec": 1, "rules": [{"id": "frozen-migrations", "kind": "protect_path", "paths": ["internal/db/migrations/*.sql"], "why": "an applied migration is never edited", "hard_control": "h"}]}`

	coldGoCharge = "package charge\n\n// Charge takes amount, in cents.\nfunc Charge(amount int) int { return amount }\n"
	coldGoEdited = "package charge\n\n// Charge takes amount, in cents, of currency.\nfunc Charge(amount int) int {\n\tif amount < 0 {\n\t\treturn 0\n\t}\n\treturn amount\n}\n"
	coldGoUnit   = graph.ID("unit:go:internal/charge")
)

// coldGoRepos plants billing-go, a Go service whose Charge a file of its own
// package and its route's handler call, and checkout-py, which requests the
// route, side by side under one folder, the spec of the first trusted in the
// store at storeRoot. It returns both roots and a check that neither was
// written in since.
func coldGoRepos(t *testing.T, storeRoot string) (billing, checkout string, untouched func()) {
	t.Helper()
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	billing, checkout = filepath.Join(top, "billing-go"), filepath.Join(top, "checkout-py")
	cfBindSpecText(t, storeRoot, billing, coldGoSpec)
	goUntouched := zeroRepo(t, billing, map[string]string{
		"go.mod":                              "module example.test/billing\n\ngo 1.25\n",
		"internal/charge/charge.go":           coldGoCharge,
		"internal/charge/batch.go":            "package charge\n\n// Batch charges each of amounts.\nfunc Batch(amounts []int) int {\n\ttotal := 0\n\tfor _, a := range amounts {\n\t\ttotal += Charge(a)\n\t}\n\treturn total\n}\n",
		"internal/api/handler.go":             "package api\n\nimport (\n\t\"net/http\"\n\n\t\"example.test/billing/internal/charge\"\n)\n\n// Routes registers what the service serves.\nfunc Routes(mux *http.ServeMux) {\n\tmux.HandleFunc(\"POST /charge\", Handle)\n}\n\n// Handle charges one request.\nfunc Handle(w http.ResponseWriter, r *http.Request) {\n\tcharge.Charge(100)\n}\n",
		"internal/db/migrations/001_init.sql": "CREATE TABLE charges (id INTEGER PRIMARY KEY, amount_cents INTEGER);\n",
	})
	pyUntouched := zeroRepo(t, checkout, map[string]string{
		"pyproject.toml":  "[project]\nname = \"checkout-py\"\n",
		"app/__init__.py": "",
		"app/client.py":   "import json\nimport urllib.request\n\nbase = \"http://billing.internal\"\nbody = json.dumps({\"amount\": 100}).encode()\nreq = urllib.request.Request(base + \"/charge\", data=body, method=\"POST\")\n",
	})
	return billing, checkout, func() {
		t.Helper()
		goUntouched()
		pyUntouched()
		for _, dir := range []string{billing, checkout} {
			if _, err := os.Lstat(filepath.Join(dir, ".pgraph")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%s has a .pgraph folder (%v)", dir, err)
			}
		}
	}
}

// coldGoEdit lands the edit of Charge in the checkout the session works in
// and runs the real post entry on it, returning what the post printed.
func coldGoEdit(t *testing.T, e *lessonEnv, session, useID string) string {
	t.Helper()
	return coldGoEditUnder(t, e, session, "p1", useID)
}

// coldGoEditUnder is coldGoEdit under the prompt id given: a prompt is told
// two notes of the graph's and no more, so an edit that is to be told one
// after its prompt was told two runs under a prompt of its own.
func coldGoEditUnder(t *testing.T, e *lessonEnv, session, promptID, useID string) string {
	t.Helper()
	file := filepath.Join(e.cwd, "internal", "charge", "charge.go")
	if err := os.WriteFile(file, []byte(coldGoEdited), 0o644); err != nil {
		t.Fatal(err)
	}
	in := benchJSON(t, map[string]any{"session_id": session, "transcript_path": benchTranscript, "cwd": e.cwd, "permission_mode": "default",
		"hook_event_name": "PostToolUse", "prompt_id": promptID, "tool_name": "Edit", "tool_use_id": useID,
		"tool_input":    map[string]any{"file_path": file, "old_string": "{ return amount }", "new_string": "{ ... }"},
		"tool_response": map[string]any{"stdout": "", "stderr": "", "interrupted": false, "isImage": false}})
	var out, stderr bytes.Buffer
	if code := cmdPost([]string{install.Marker, e.installID}, bytes.NewReader(in), &out, &stderr); code != exitOK || stderr.Len() != 0 {
		t.Fatalf("post %s: exit %d, stderr %q", useID, code, stderr.String())
	}
	return out.String()
}

// coldGoSteer is the session's steer lines: how many are the legacy callers
// note's, and the keys of the unit briefs delivered.
func coldGoSteer(t *testing.T, e *lessonEnv, session string) (blast int, briefs []string) {
	t.Helper()
	st, err := store.OpenExisting(e.root)
	if err != nil {
		t.Fatal(err)
	}
	raw, _, _ := st.ReadSteer(session)
	for _, b := range raw {
		var l steer.Line
		if err := json.Unmarshal(b, &l); err != nil {
			t.Fatal(err)
		}
		switch {
		case l.Pattern == string(pattern.BlastRadius):
			blast++
		case l.Pattern == string(pattern.TaskPreflight) && strings.HasPrefix(l.Key, unitBriefKeyPrefix) && l.State == steer.LineStateDelivered:
			briefs = append(briefs, l.Key)
		}
	}
	return blast, briefs
}

// coldGoKept is the session's file of that name, which must be one of the
// unit-brief directory's own names; its bytes, and whether it is there.
func coldGoKept(t *testing.T, e *lessonEnv, session, name string) ([]byte, bool) {
	t.Helper()
	if !graph.IsUnitBriefFileName(name) {
		t.Fatalf("%q is no unit-brief file name", name)
	}
	data, err := os.ReadFile(filepath.Join(graph.UnitBriefDir(e.root, session), name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return data, err == nil
}

// TestColdGoTurn1_SingleAndCrossRepoBriefAndArtifacts: the first prompt in a
// Go service with no index is told, inside its budget, who calls the function
// it names, in the function's own package and across it; the session keeps
// the index head, the conflict base and the unit's brief, each under a
// unit-brief name, and nothing is written in either checkout. A first prompt
// that names the route's handler is told which file of the checkout beside it
// requests the route. The first edit of the file is then given the unit's
// brief from the session's files, read by the head with no index on disk, and
// no callers note of the old kind. A first prompt that names nothing keeps
// the head, the base and the briefs all the same, and an edit in a unit whose
// brief is gone has it read again.
//
// A unit's brief names the callers outside the unit (engine.UnitBrief): the
// caller in Charge's own package is in the prompt's brief and not in the
// edit's, whereas the first prompt naming Charge reaches Charge's callers and
// the route its handler serves into the sibling Python client.
//
// Break: discard a brief read from Go source with no other repository beside
// it (autoBriefKeep), and the prompt is told nothing; keep the session's
// files only where the prompt names code, and the terse session has none.
func TestColdGoTurn1_SingleAndCrossRepoBriefAndArtifacts(t *testing.T) {
	e := newLessonEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-310_harness")
	billing, _, untouched := coldGoRepos(t, e.root)
	e.cwd = billing
	head, base, unit := graph.IndexHeadFileName(billing), graph.ConflictBaseFileName(billing), graph.UnitBriefFileName(billing, coldGoUnit)

	e.start("s1")
	began := time.Now()
	out := e.prompt("s1", "p1", coldGoPrompt)
	if took := time.Since(began); took > coldGoBudget {
		t.Errorf("the cold first prompt took %v, over %v", took, coldGoBudget)
	}
	has(t, out.context, graphOpens, "internal/charge/batch.go", "internal/api/handler.go", "app/client.py", "org/checkout-py")
	// The route's handler named, the brief reaches the route and the file of
	// the checkout beside this one that requests it.
	e.start("s3")
	has(t, e.prompt("s3", "p1", coldGoHandler).context, graphOpens, "internal/api/handler.go", "app/client.py", "org/checkout-py")
	untouched()
	raw, ok := coldGoKept(t, e, "s1", head)
	if h, auto, read := index.ScanIndexHead(raw); !ok || !read || !auto || h.Repo == "" || h.Rev.Commit != noCommit || h.Producers["go"] == "" {
		t.Errorf("the index head (kept %v) reads as %+v, built %v, ok %v: %s", ok, h, auto, read, raw)
	}
	for what, name := range map[string]string{"conflict base": base, "brief of " + string(coldGoUnit): unit} {
		if data, ok := coldGoKept(t, e, "s1", name); !ok || len(data) == 0 {
			t.Errorf("the session keeps no %s", what)
		}
	}

	said := coldGoEdit(t, e, "s1", "toolu_cold_1")
	has(t, said, "internal/api/handler.go", "Handle")
	blast, briefs := coldGoSteer(t, e, "s1")
	if blast != 0 || len(briefs) != 1 {
		t.Errorf("the first edit left %d callers notes and the unit briefs %v, want none and one", blast, briefs)
	}
	if again := coldGoEdit(t, e, "s1", "toolu_cold_2"); strings.Contains(again, "internal/api/handler.go") {
		t.Errorf("the second edit in the unit was given the brief again: %q", again)
	}
	if _, err := os.Lstat(filepath.Join(billing, ".rashomon")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the checkout has a .rashomon folder after its edits (%v)", err)
	}

	// A session whose first prompt names nothing does not build a cold Turn-0
	// index; once a prompt names an existing repo file, the cold artifacts are kept.
	if err := os.WriteFile(filepath.Join(billing, "internal", "charge", "charge.go"), []byte(coldGoCharge), 0o644); err != nil {
		t.Fatal(err)
	}
	e.start("s2")
	e.prompt("s2", "p0", coldGoTerse)
	if _, ok := coldGoKept(t, e, "s2", head); ok {
		t.Errorf("a pure prose prompt with no repo path built a cold index head")
	}
	e.prompt("s2", "p1", coldGoPrompt)
	for what, name := range map[string]string{"index head": head, "conflict base": base, "brief of " + string(coldGoUnit): unit} {
		if data, ok := coldGoKept(t, e, "s2", name); !ok || len(data) == 0 {
			t.Errorf("after a prompt naming a repo file the session keeps no %s", what)
		}
	}
	// The unit's brief gone, the post reads the unit from the index again; a
	// read the budget cut short is a miss, and the next edit reads once more.
	if err := os.Remove(filepath.Join(graph.UnitBriefDir(e.root, "s2"), unit)); err != nil {
		t.Fatal(err)
	}
	said = ""
	for i := 0; i < 5 && !strings.Contains(said, "internal/api/handler.go"); i++ {
		said = coldGoEdit(t, e, "s2", fmt.Sprintf("toolu_cold_s2_%d", i))
	}
	has(t, said, "internal/api/handler.go", "Handle")
	if blast, briefs := coldGoSteer(t, e, "s2"); blast != 0 || len(briefs) != 1 {
		t.Errorf("the terse session's edits left %d callers notes and the unit briefs %v, want none and one", blast, briefs)
	}
}

// coldGoWide plants billing-go as a service of fourteen packages, its spec
// trusted in the store at storeRoot, and returns its root. Eight of the
// packages (a0 to a7) sort before every other, so they are the units a prompt
// that names nothing keeps the briefs of (index.FirstUnits), and a1 calls a0,
// so a0 has one to keep. Charge is called from internal/api, Post of
// internal/ledger from internal/settle, and Tax of internal/tax, a package of
// two files, from internal/quote.
func coldGoWide(t *testing.T, storeRoot string) string {
	t.Helper()
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	billing := filepath.Join(top, "billing-go")
	cfBindSpecText(t, storeRoot, billing, coldGoSpec)
	const mod = "example.test/billing/internal/"
	files := map[string]string{
		"go.mod":                    "module example.test/billing\n\ngo 1.25\n",
		"internal/charge/charge.go": coldGoCharge,
		"internal/api/handler.go":   "package api\n\nimport \"" + mod + "charge\"\n\n// Handle charges one request.\nfunc Handle() int { return charge.Charge(100) }\n",
		"internal/ledger/ledger.go": coldGoLedger,
		"internal/settle/post.go":   "package settle\n\nimport \"" + mod + "ledger\"\n\n// Settle posts what a day took.\nfunc Settle(total int) int { return ledger.Post(total) }\n",
		"internal/tax/tax.go":       "package tax\n\n// Tax is the tax on amount.\nfunc Tax(amount int) int { return amount / 10 }\n",
		"internal/tax/rate.go":      coldGoRate,
		"internal/quote/quote.go":   "package quote\n\nimport \"" + mod + "tax\"\n\n// Quote is amount with its tax.\nfunc Quote(amount int) int { return amount + tax.Tax(amount) }\n",
	}
	for i := range 8 {
		files[fmt.Sprintf("internal/a%d/a%d.go", i, i)] = fmt.Sprintf("package a%d\n\n// Step%d is one step.\nfunc Step%d() int { return %d }\n", i, i, i, i)
	}
	files["internal/a1/a1.go"] = "package a1\n\nimport \"" + mod + "a0\"\n\n// Step1 is the step after Step0.\nfunc Step1() int { return a0.Step0() + 1 }\n"
	zeroRepo(t, billing, files)
	return billing
}

const (
	coldGoLedger = "package ledger\n\n// Post writes amount to the ledger.\nfunc Post(amount int) int { return amount }\n"
	coldGoRate   = "package tax\n\n// Rate is the rate, in percent.\nfunc Rate() int { return 10 }\n"
	// coldGoRefund is the caller of Charge the second commit adds.
	coldGoRefund = "package refund\n\nimport \"example.test/billing/internal/charge\"\n\n// Refund charges the amount back.\nfunc Refund(amount int) int { return charge.Charge(-amount) }\n"
)

// coldGoShell runs the two hook entries of one shell line around what the line
// does to the checkout (do), under a prompt of its own, and returns what its
// post printed: the call's PreToolUse keeps what the files it names were, so
// its post knows which of them it changed, made or deleted.
func coldGoShell(t *testing.T, e *lessonEnv, session, id, line string, do func()) string {
	t.Helper()
	body := map[string]any{"session_id": session, "transcript_path": benchTranscript, "cwd": e.cwd, "permission_mode": "default",
		"hook_event_name": "PreToolUse", "prompt_id": "p_" + id, "tool_name": "Bash", "tool_use_id": "toolu_" + id,
		"tool_input": map[string]any{"command": line}}
	var out, stderr bytes.Buffer
	if code := hookOnly([]string{install.Marker, e.installID}, bytes.NewReader(benchJSON(t, body)), &stderr); code != exitOK {
		t.Fatalf("hook %s: exit %d, stderr %q", id, code, stderr.String())
	}
	do()
	body["hook_event_name"] = "PostToolUse"
	body["tool_response"] = map[string]any{"stdout": "", "stderr": "", "interrupted": false, "isImage": false}
	if code := cmdPost([]string{install.Marker, e.installID}, bytes.NewReader(benchJSON(t, body)), &out, &stderr); code != exitOK || stderr.Len() != 0 {
		t.Fatalf("post %s: exit %d, stderr %q", id, code, stderr.String())
	}
	return out.String()
}

// coldGoUntil runs post, a call's post by its attempt, until it prints want,
// at most five times, and returns what the last printed: a read of the
// checkout the budget between two calls cut short is a miss, and the next
// call in the unit reads once more.
func coldGoUntil(want string, post func(attempt int) string) string {
	said := ""
	for i := 0; i < 5 && !strings.Contains(said, want); i++ {
		said = post(i)
	}
	return said
}

// TestColdGoTurn1_StaleAfterCommitMultiUnitDeleteAndFramedStart: three things
// a session in a Go service with no index is still told.
//
// A commit made mid-session: the next request, whatever it names and whatever
// the session has run, keeps the head at the new commit, and the first edit
// in a unit whose kept brief is of the commit before is told who calls the
// unit as the checkout is now, a caller the commit added among them. Break:
// keep the session's files at its first request alone (preflightNote), or
// count the old brief as a stale miss (landedUnitBrief), and the edit is told
// nothing, or what was true a commit ago.
//
// A shell line that writes in two units, and one that deletes a file: each
// unit the line landed in is told once, the second at the line's next run,
// and a unit that lost a file is a unit written in. Break: read the first
// unit alone, or pass over a deleted file (otherLandedUnits), and the second
// unit and the one the file left are never told.
//
// A session whose first fire held only a host frame, and which then ran a
// tool: its first typed request keeps the head, the conflict base and the
// briefs. Break: keep them only before any recorded call, and the session has
// none for good.
func TestColdGoTurn1_StaleAfterCommitMultiUnitDeleteAndFramedStart(t *testing.T) {
	e := newLessonEnv(t)
	t.Setenv("AI_AGENT", "claude-code_2-1-310_harness")
	billing := coldGoWide(t, e.root)
	e.cwd = billing
	head, base := graph.IndexHeadFileName(billing), graph.ConflictBaseFileName(billing)
	unit := graph.UnitBriefFileName(billing, coldGoUnit)
	one, two := strings.Repeat("c0ffee01", 5), strings.Repeat("c0ffee02", 5)
	headAt := func(session string) string {
		t.Helper()
		raw, _ := coldGoKept(t, e, session, head)
		h, _, _ := index.ScanIndexHead(raw)
		return h.Rev.Commit
	}

	// A commit made mid-session.
	putFiles(t, billing, map[string]string{".git/refs/heads/main": one + "\n"})
	e.start("s1")
	has(t, e.prompt("s1", "p1", coldGoPrompt).context, graphOpens, "internal/api/handler.go")
	if at := headAt("s1"); at != one[:12] {
		t.Fatalf("the head after the first prompt is at %q, want %q", at, one[:12])
	}
	e.call("s1", "p1", "toolu_s1_ls")
	putFiles(t, billing, map[string]string{".git/refs/heads/main": two + "\n", "internal/refund/refund.go": coldGoRefund})
	e.prompt("s1", "p2", "check status of go.mod")
	if at := headAt("s1"); at != two[:12] {
		t.Errorf("the head after a commit and a request is at %q, want %q", at, two[:12])
	}
	if sc, _, err := readUnitBrief(filepath.Join(graph.UnitBriefDir(e.root, "s1"), unit)); err != nil || sc.Rev != one[:12] {
		t.Fatalf("witness: the brief kept for %s is at %q (%v), want the first commit's, %q", coldGoUnit, sc.Rev, err, one[:12])
	}
	said := coldGoUntil("internal/refund/refund.go", func(i int) string {
		return coldGoEditUnder(t, e, "s1", fmt.Sprintf("p_stale_%d", i), fmt.Sprintf("toolu_stale_%d", i))
	})
	has(t, said, "internal/api/handler.go", "Handle", "internal/refund/refund.go", "Refund")
	if blast, briefs := coldGoSteer(t, e, "s1"); blast != 0 || len(briefs) != 1 {
		t.Errorf("the edit after the commit left %d callers notes and the unit briefs %v, want none and one", blast, briefs)
	}

	// A shell line that writes in two units, and one that deletes a file.
	e.start("s2")
	e.prompt("s2", "p0", coldGoTerse)
	if _, kept := coldGoKept(t, e, "s2", head); kept {
		t.Fatal("witness: a pure prose prompt with no repo path built a cold index head")
	}
	e.prompt("s2", "p1", "check status of go.mod")
	if _, kept := coldGoKept(t, e, "s2", unit); kept {
		t.Fatalf("witness: a prompt that names nothing kept a brief for %s, which is not among the first units", coldGoUnit)
	}
	write := func(rel, text string, attempt int) {
		t.Helper()
		putFiles(t, billing, map[string]string{rel: text + fmt.Sprintf("\n// written %d times over\n", attempt+1)})
	}
	const both = "cp /tmp/charge.go internal/charge/charge.go && cp /tmp/ledger.go internal/ledger/ledger.go"
	shell := func(tag, line string, do func(attempt int)) func(int) string {
		return func(i int) string {
			return coldGoShell(t, e, "s2", fmt.Sprintf("%s_%d", tag, i), line, func() { do(i) })
		}
	}
	said = coldGoUntil("internal/api/handler.go", shell("both", both, func(i int) {
		write("internal/charge/charge.go", coldGoEdited, i)
		write("internal/ledger/ledger.go", coldGoLedger, i)
	}))
	has(t, said, "internal/api/handler.go", "Handle")
	said = coldGoUntil("internal/settle/post.go", shell("again", both, func(i int) {
		write("internal/charge/charge.go", coldGoEdited, 10+i)
		write("internal/ledger/ledger.go", coldGoLedger, 10+i)
	}))
	has(t, said, "internal/settle/post.go", "Settle")
	if strings.Contains(said, "internal/api/handler.go") {
		t.Errorf("the line's second run was told of the unit its first was told of: %q", said)
	}
	rate := filepath.Join(billing, "internal", "tax", "rate.go")
	said = coldGoUntil("internal/quote/quote.go", func(i int) string {
		putFiles(t, billing, map[string]string{"internal/tax/rate.go": coldGoRate})
		return shell("rm", "rm internal/tax/rate.go && cp /tmp/charge.go internal/charge/charge.go", func(i int) {
			if err := os.Remove(rate); err != nil {
				t.Fatal(err)
			}
			write("internal/charge/charge.go", coldGoEdited, 20+i)
		})(i)
	})
	has(t, said, "internal/quote/quote.go", "Quote")
	if blast, briefs := coldGoSteer(t, e, "s2"); blast != 0 || len(briefs) != 3 {
		t.Errorf("the shell lines left %d callers notes and the unit briefs %v, want none and one for each of three units", blast, briefs)
	}

	// A first fire that held only a host frame, then a tool, then a request.
	e.start("s3")
	e.prompt("s3", "p1", "<task-notification>\n<task-id>t1</task-id>\n<status>completed</status>\n</task-notification>")
	if _, kept := coldGoKept(t, e, "s3", head); kept {
		t.Fatal("witness: a fire that holds only a host frame kept the index head")
	}
	e.call("s3", "p1", "toolu_s3_ls")
	e.prompt("s3", "p2", "check status of go.mod")
	first := graph.UnitBriefFileName(billing, "unit:go:internal/a0")
	for what, name := range map[string]string{"index head": head, "conflict base": base, "brief of unit:go:internal/a0": first} {
		if data, ok := coldGoKept(t, e, "s3", name); !ok || len(data) == 0 {
			t.Errorf("after a host frame, a tool and a typed request the session keeps no %s", what)
		}
	}
}

// TestHeldView_ReadsAsHoldKnowledgeLeavesTheStore: the view a prompt reads an
// index through holds what hook.HoldKnowledge deletes from a store, row for
// row, and reports the same hold, with the store it reads left whole. The
// specimen index holds knowledge rows: with nothing trusted each is held, and
// with the person's trust they are read. Break: let the view show an
// untrusted row's applies_to edge, and its edges are not the held store's.
func TestHeldView_ReadsAsHoldKnowledgeLeavesTheStore(t *testing.T) {
	lines := func(nodes []graph.Node, edges []graph.Edge) []string {
		var out []string
		for _, n := range nodes {
			out = append(out, fmt.Sprintf("node %+v", n))
		}
		for _, e := range edges {
			out = append(out, fmt.Sprintf("edge %+v", e))
		}
		slices.Sort(out)
		return out
	}
	for _, trusted := range []bool{false, true} {
		t.Run(fmt.Sprintf("trusted=%v", trusted), func(t *testing.T) {
			dir, storeRoot := t.TempDir(), t.TempDir()
			graphProject(t, dir)
			if trusted {
				trustIndexed(t, storeRoot, dir)
			}
			root := graph.FindIndex(filepath.Join(dir, "services", "auth"))
			load := func() (*graph.Store, graph.Rev) {
				s, h, err := graph.LoadFile(root)
				if err != nil {
					t.Fatal(err)
				}
				return s, graph.RevCommit(h.Rev.Commit)
			}
			repo := func() string { return baseline.Key(root) }
			trust := func() *hook.KnowBindings {
				b, err := hook.ReadKnowBindings(storeRoot)
				if err != nil {
					return &hook.KnowBindings{}
				}
				return b
			}
			shared, rev := load()
			whole := lines(shared.Nodes(rev), shared.Edges(rev))
			view, got := heldView(shared, rev, repo, knowRowsAt(root), trust)
			if after := lines(shared.Nodes(rev), shared.Edges(rev)); !slices.Equal(after, whole) {
				t.Error("the view's store was written")
			}
			held, _ := load()
			want := hook.HoldKnowledge(held, rev, repo, knowRowsAt(root), trust)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("the view reports the hold\n%+v\nwant HoldKnowledge's\n%+v", got, want)
			}
			if !want.Any || trusted == (len(want.Held)+len(want.Changed) > 0) {
				t.Fatalf("witness: trusted %v holds %v and %v", trusted, want.Held, want.Changed)
			}
			if g, w := lines(view.Nodes(rev), view.Edges(rev)), lines(held.Nodes(rev), held.Edges(rev)); !slices.Equal(g, w) {
				t.Errorf("the view reads %d records, the held store %d:\n%s\nwant\n%s", len(g), len(w), strings.Join(g, "\n"), strings.Join(w, "\n"))
			}
			for _, id := range want.Held {
				if _, ok := view.Node(id, rev); ok || len(view.Out(id, rev)) != 0 {
					t.Errorf("the view reads the held row %s", id)
				}
				if _, ok := shared.Node(id, rev); !ok {
					t.Errorf("the shared store lost the row %s", id)
				}
			}
		})
	}
}
