package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

const (
	wireServer = "package api\n\ntype User struct {\n\tID int `json:\"id\"`\n\tEmail string `json:\"email\"`\n\tUserName string `json:\"user_name\"`\n}\n"
	wireClient = "export interface User {\n  id: number\n  email: string\n  user_name: string\n}\n"
	wireOld    = "`json:\"user_name\"`"
	wireNew    = "`json:\"userName\"`"
)

// wirePost lands the rename on api/user.go and runs the steer step with what
// wireRedirect finds joined to it, as cmdPost joins a guardrail's finding: the
// finding, and the line the agent is given.
func wirePost(t *testing.T, s *planSession, useID string) (steer.Finding, bool, string) {
	t.Helper()
	shieldPut(t, s, "api/user.go", strings.Replace(wireServer, wireOld, wireNew, 1))
	in, err := json.Marshal(map[string]any{"file_path": filepath.Join(s.project, "api", "user.go"), "old_string": wireOld, "new_string": wireNew})
	if err != nil {
		t.Fatal(err)
	}
	head := newBenchHead("PostToolUse")
	head.CWD = s.project
	body := benchJSON(t, benchToolPayload{benchHead: head, PromptID: "prompt-1", ToolName: "Edit", ToolInput: in, ToolUseID: useID, ToolResponse: json.RawMessage(`{}`)})
	payload, _, down, id := claudeHostGuard(bytes.NewReader(body))
	if down {
		t.Fatal("premise: the host guard stood down")
	}
	st, err := store.Open(s.root)
	if err != nil {
		t.Fatal(err)
	}
	sig := hook.WatchSignals()
	defer sig.Stop()
	p := hook.NewPost(st, time.Now)
	p.Close(sig, p.CapturePayload(payload))
	if err := p.Flush(); err != nil {
		t.Fatal(err)
	}
	call, ok := p.Call()
	if !ok {
		t.Fatal("premise: the call did not land")
	}
	root := baseline.Key(call.Cwd)
	ch, ok := extractLandedChange(root, call.Cwd, call.Tool, call.Input)
	if !ok {
		t.Fatal("premise: no landed change")
	}
	lines, _, _ := st.ReadSteer(call.Session)
	f, ok := wireRedirect(st, p, call, root, ch, lines)
	env := steerEnv(id, time.Now(), st.Root())
	if ok {
		env.Join = []steer.Finding{f}
	}
	return f, ok, string(p.Steer(env))
}

// TestWireRedirect_NamesTheReaderOnceAndKeepsNoPath: the agent is told which
// line still reads the old key, once for a key, and under record scope v4 the
// steer log has neither a path nor the key.
func TestWireRedirect_NamesTheReaderOnceAndKeepsNoPath(t *testing.T) {
	for _, scope := range []string{store.RecordScopeV4, store.RecordScopeV5} {
		s := shieldSession(t, scope)
		shieldPut(t, s, "web/user.ts", wireClient)
		_, ok, out := wirePost(t, s, "toolu_w1")
		if !ok || !strings.Contains(out, "wire-renamed") || !strings.Contains(out, "json key user_name renamed to userName; web/user.ts:4 still has user_name") {
			t.Fatalf("%s: %v, the agent was given %q", scope, ok, out)
		}
		log, err := os.ReadFile(s.steerPath())
		if err != nil || !bytes.Contains(log, []byte("wire-renamed")) {
			t.Fatalf("%s: the steer log has no line of the note: %v", scope, err)
		}
		if scope == store.RecordScopeV4 {
			for _, kept := range []string{"user.ts", "user.go", "user_name", "userName"} {
				if bytes.Contains(log, []byte(kept)) {
					t.Errorf("the v4 steer log has %q:\n%s", kept, log)
				}
			}
		}
		if f, ok, _ := wirePost(t, s, "toolu_w2"); ok {
			t.Errorf("%s: told again: %+v", scope, f)
		}
	}
}

func TestWireRedirect_IsSilentWithNoReader(t *testing.T) {
	s := shieldSession(t, store.RecordScopeV4)
	if f, ok, _ := wirePost(t, s, "toolu_w1"); ok {
		t.Errorf("with no reader it said %+v", f)
	}
}

// A clause is said as written or not at all: with the reader's place where a
// clause can carry it, without it where it cannot, and never with a word the
// sanitizer put in.
func TestWireClause_IsNeverRewritten(t *testing.T) {
	note := lang.WireNote{Class: 1, Kind: "json", Key: "user_name", To: "userName", Reader: lang.WireSite{Path: "web/user.ts", Line: 4}}
	if got, ok := wireClause(note); !ok || !strings.Contains(got, "web/user.ts:4") {
		t.Errorf("%q, %v; want the reader's place", got, ok)
	}
	note.Reader.Path = "web/[id]/user.ts"
	if got, ok := wireClause(note); !ok || strings.Contains(got, "id/user") || !strings.Contains(got, "another file still has user_name") {
		t.Errorf("%q, %v; want it with no place", got, ok)
	}
	note.Key = "system"
	if got, ok := wireClause(note); ok {
		t.Errorf("a banned word was said as %q", got)
	}
}

// TestWireTrees_ReadsOnlyCheckoutsBeside: the workspace names the repositories
// searched, and a path that leads out of the directory above it, by its
// spelling or by a link, is not one.
func TestWireTrees_ReadsOnlyCheckoutsBeside(t *testing.T) {
	top, outside := t.TempDir(), t.TempDir()
	root, beside := filepath.Join(top, "app"), filepath.Join(top, "web")
	for _, d := range []string{root, beside, outside} {
		putFiles(t, d, map[string]string{".git/HEAD": "ref: refs/heads/main\n"})
	}
	if err := os.Symlink(outside, filepath.Join(top, "link")); err != nil {
		t.Skip(err)
	}
	putFiles(t, top, map[string]string{"plain/a.txt": "no repository\n"})
	putFiles(t, root, map[string]string{".rashomon/workspace.json": `{"schema": 1, "repos": [
		{"path": "."}, {"path": "../web"}, {"path": "../link"}, {"path": "../plain"}, {"path": "../none"},
		{"path": "../../` + filepath.Base(outside) + `"}, {"path": 7}, {"rid": "x"}]}`})
	key := baseline.Key(root)
	trees := wireTrees(key)
	if len(trees) != 2 || trees[0] != (lang.WireTree{Dir: key}) || trees[1] != (lang.WireTree{Label: "web", Dir: baseline.Key(beside)}) {
		t.Errorf("read %+v; want the project and web", trees)
	}
	putFiles(t, root, map[string]string{".rashomon/workspace.json": `{"repos": [`})
	if trees := wireTrees(key); len(trees) != 1 {
		t.Errorf("a file that is no JSON gave %+v", trees)
	}
}
