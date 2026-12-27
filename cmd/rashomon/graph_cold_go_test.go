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
	file := filepath.Join(e.cwd, "internal", "charge", "charge.go")
	if err := os.WriteFile(file, []byte(coldGoEdited), 0o644); err != nil {
		t.Fatal(err)
	}
	in := benchJSON(t, map[string]any{"session_id": session, "transcript_path": benchTranscript, "cwd": e.cwd, "permission_mode": "default",
		"hook_event_name": "PostToolUse", "prompt_id": "p1", "tool_name": "Edit", "tool_use_id": useID,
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
// Two things the engine decides and this does not ask of it. A brief reaches
// two steps from what the request names (engine.Depth): from Charge's file
// that is Charge and its callers, and the route its caller serves is a step
// further, so the request for Charge is not told of the client though the
// index holds it as the route's end (index's
// TestProvider_AColdServiceMeetsTheClientBesideItAtTheirRoute). And a unit's
// brief names the callers outside the unit (engine.UnitBrief): the caller in
// Charge's own package is in the prompt's brief and not in the edit's.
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
	has(t, out.context, graphOpens, "internal/charge/batch.go", "internal/api/handler.go")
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

	// A session whose first prompt names nothing.
	if err := os.WriteFile(filepath.Join(billing, "internal", "charge", "charge.go"), []byte(coldGoCharge), 0o644); err != nil {
		t.Fatal(err)
	}
	e.start("s2")
	e.prompt("s2", "p1", coldGoTerse)
	for what, name := range map[string]string{"index head": head, "conflict base": base, "brief of " + string(coldGoUnit): unit} {
		if data, ok := coldGoKept(t, e, "s2", name); !ok || len(data) == 0 {
			t.Errorf("after a prompt that names nothing the session keeps no %s", what)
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
