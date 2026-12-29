package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Values shaped like secrets, joined here so no whole one stands in the file.
const (
	toolsAWSKey = "AK" + "IAQ7ZXCVBNM2345LKJ"
	toolsAPIKey = "sk-" + "ant-api03-Qx7Rv2Lm9Tz4Wk8Yb3Nc6Hd1"
)

// toolsLine is one transcript line of blocks, with more of its own keys.
func toolsLine(t *testing.T, typ string, content any, more map[string]any) string {
	t.Helper()
	m := map[string]any{"type": typ, "sessionId": "s1", "cwd": "/work/proj", "timestamp": "2026-11-02T10:00:00Z",
		"message": map[string]any{"role": typ, "content": content}}
	for k, v := range more {
		m[k] = v
	}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

func toolsUse(id, name string, input map[string]any) map[string]any {
	return map[string]any{"type": "tool_use", "id": id, "name": name, "input": input}
}

func toolsResult(id string, failed bool, content any) []any {
	return []any{map[string]any{"type": "tool_result", "tool_use_id": id, "is_error": failed, "content": content}}
}

// toolsTranscript is a session whose every word of prose, the person's, the
// agent's or a file's, starts PROSE.
func toolsTranscript(t *testing.T) string {
	t.Helper()
	return strings.Join([]string{
		toolsLine(t, "user", "PROSE-prompt fix the thing", map[string]any{"promptId": "p-7", "permissionMode": "acceptEdits"}),
		toolsLine(t, "assistant", []any{
			map[string]any{"type": "thinking", "thinking": "PROSE-thought", "signature": "PROSE-sig"},
			map[string]any{"type": "text", "text": "PROSE-answer"},
			toolsUse("r1", "Read", map[string]any{"file_path": "/work/proj/a.txt"})}, nil),
		toolsLine(t, "user", toolsResult("r1", false, "PROSE-file"), map[string]any{"toolUseResult": map[string]any{"file": map[string]any{"content": "PROSE-file"}}}),
		toolsLine(t, "assistant", []any{toolsUse("b1", "Bash", map[string]any{"command": "PGPASSWORD=hunter2 psql -c 'select 1'", "description": "PROSE-described"})}, nil),
		toolsLine(t, "user", toolsResult("b1", false, "PROSE-shown"), map[string]any{"toolUseResult": map[string]any{
			"stdout": "key " + toolsAWSKey + "\n1 row", "stderr": "", "interrupted": false}}),
		toolsLine(t, "assistant", []any{toolsUse("w1", "Write", map[string]any{"file_path": "/work/proj/c.json", "content": "{\n  \"api_key\": \"zebra-value\"\n}\n"})}, nil),
		toolsLine(t, "user", toolsResult("w1", false, "PROSE-written"), nil),
		toolsLine(t, "assistant", []any{toolsUse("b2", "Bash", map[string]any{"command": "deploy --with " + toolsAPIKey})}, nil),
		toolsLine(t, "user", toolsResult("b2", true, toolRejected+" the user said:\nPROSE-refusal"), map[string]any{"toolUseResult": "PROSE-refusal"}),
		toolsLine(t, "assistant", []any{toolsUse("t1", "Task", map[string]any{"prompt": "PROSE-delegated", "subagent_type": "x", "auth": map[string]any{"token": 12345}})}, nil),
		toolsLine(t, "assistant", []any{toolsUse("side", "Bash", map[string]any{"command": "PROSE-side"})}, map[string]any{"isSidechain": true}),
		"not json PROSE-torn\n",
	}, "")
}

// TestBodiesTools_NoProseAndNoSecretIsKept: the copy holds the calls, their
// ends, and the prompt's id from the line it left out. It holds no word anyone
// said, no file read, and no secret. Break: copy a line's other keys too.
func TestBodiesTools_NoProseAndNoSecretIsKept(t *testing.T) {
	var out bytes.Buffer
	n, err := FilterToolsOnly(&out, strings.NewReader(toolsTranscript(t)), 1<<20)
	if err != nil || n != int64(out.Len()) {
		t.Fatalf("FilterToolsOnly = %d, %v for %d bytes", n, err, out.Len())
	}
	got := out.String()
	for _, w := range []string{"PROSE", "hunter2", toolsAWSKey, toolsAPIKey, "zebra-value", "12345", "thinking", "signature"} {
		if strings.Contains(got, w) {
			t.Errorf("the copy holds %q:\n%s", w, got)
		}
	}
	for _, w := range []string{`"/work/proj/a.txt"`, "[redacted] psql -c 'select 1'", `key [redacted]\n1 row`, "deploy --with [redacted]", `"/work/proj/c.json"`, `"content":"` + toolRejected + `"`} {
		if !strings.Contains(got, w) {
			t.Errorf("the copy lacks %q:\n%s", w, got)
		}
	}
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(lines) != 9 {
		t.Errorf("%d lines kept, want the 9 of a call or a result", len(lines))
	}
	for _, l := range lines {
		var k struct{ SessionID, PromptID, PermissionMode string }
		if err := json.Unmarshal([]byte(l), &k); err != nil || k.SessionID != "s1" || k.PromptID != "p-7" || k.PermissionMode != "acceptEdits" {
			t.Errorf("a line reads %+v, %v; want the prompt's id and mode carried: %s", k, err, l)
		}
	}
}

// TestBodiesTools_TextIsRedactedBeforeItIsCut: an output keeps its end and an
// error its start, each within its limit, and a secret at the cut is gone and
// not halved. Break: cut first.
func TestBodiesTools_TextIsRedactedBeforeItIsCut(t *testing.T) {
	long := strings.Repeat("line of output\n", 4000)
	if got := keptText(long+"FAIL summary", maxToolOutput, true); len(got) > maxToolOutput || !strings.HasSuffix(got, "FAIL summary") || !strings.HasPrefix(got, "line of") {
		t.Errorf("an output of %d bytes is cut to %d, starting %.20q", len(long), len(got), got)
	}
	if got := keptText("Exit code 2\n"+long, maxToolError, false); len(got) > maxToolError || !strings.HasPrefix(got, "Exit code 2\n") {
		t.Errorf("an error is cut to %d, starting %.20q", len(got), got)
	}
	pad := strings.Repeat("x ", maxToolError/2-4)
	if got := keptText(pad+toolsAWSKey, maxToolError, false); strings.Contains(got, toolsAWSKey[:8]) {
		t.Errorf("a secret at the cut left its start: %q", got[len(got)-20:])
	}
}

// toolsBodies is a store whose project keeps tools-only copies, at a cap.
func toolsBodies(t *testing.T, maxBytes int64) *Store {
	t.Helper()
	return rc14Store(t, &BodiesSetting{MaxBytes: maxBytes, Projects: []string{rc14Key}, ToolsOnlyProjects: []string{rc14Key}})
}

// TestBodiesTools_TheCapHoldsWhatIsKept: a transcript over the cap whose calls
// fit is copied, by CopyBody and SaveBodyCopy alike. One whose calls do not fit
// is refused with no copy evicted and nothing left in flight. Break: hold the
// transcript's own size to the cap, or evict before the filter has run.
func TestBodiesTools_TheCapHoldsWhatIsKept(t *testing.T) {
	const limit = 8 << 10
	st := toolsBodies(t, limit)
	now := time.Now()
	raw := toolsLine(t, "user", strings.Repeat("PROSE ", 4<<10), nil) + toolsTranscript(t)
	if len(raw) <= limit {
		t.Fatal("premise: the transcript must be over the cap")
	}
	for name, keep := range map[string]func(string, string, string, string, time.Time) (bool, error){"s-old": st.CopyBody, "s-save": st.SaveBodyCopy} {
		if wrote, err := keep(name, rc14Source(t, []byte(raw)), rc14Key, rc14Dir, now.Add(-time.Hour)); !wrote || err != nil {
			t.Fatalf("%s = %v, %v; want the calls copied", name, wrote, err)
		}
		b, err := os.ReadFile(rc14Body(st, rc14Dir, name))
		if err != nil || bytes.Contains(b, []byte("PROSE")) || !bytes.Contains(b, []byte("tool_use")) {
			t.Fatalf("%s holds %.80q, %v", name, b, err)
		}
	}

	big := toolsLine(t, "assistant", []any{toolsUse("w", "Write", map[string]any{"file_path": "/work/proj/b", "content": strings.Repeat("ab ", limit)})}, nil)
	if wrote, err := st.CopyBody("s-big", rc14Source(t, []byte(big)), rc14Key, rc14Dir, now); wrote || !errors.Is(err, ErrBodyOverCap) {
		t.Errorf("calls over the cap = %v, %v; want false, ErrBodyOverCap", wrote, err)
	}
	entries, err := os.ReadDir(filepath.Join(st.Root(), DirBodies, rc14Dir))
	if err != nil || len(entries) != 2 {
		t.Errorf("after the refusal the directory holds %v, %v; want the two copies alone", entries, err)
	}
}

// TestBodiesTools_TheOldestGoesForWhatIsKept: a tools-only copy that fits only
// without the oldest evicts that one.
func TestBodiesTools_TheOldestGoesForWhatIsKept(t *testing.T) {
	raw := []byte(toolsTranscript(t))
	var b bytes.Buffer
	n, err := FilterToolsOnly(&b, bytes.NewReader(raw), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	st := toolsBodies(t, 2*n+n/2)
	now := time.Now()
	for i, s := range []string{"s1", "s2", "s3"} {
		if wrote, err := st.CopyBody(s, rc14Source(t, raw), rc14Key, rc14Dir, now.Add(time.Duration(i)*time.Minute)); !wrote || err != nil {
			t.Fatalf("%s: %v, %v", s, wrote, err)
		}
	}
	for s, want := range map[string]bool{"s1": false, "s2": true, "s3": true} {
		if _, err := os.Stat(rc14Body(st, rc14Dir, s)); (err == nil) != want {
			t.Errorf("%s is there: %v, want %v", s, err == nil, want)
		}
	}
}

// TestBodiesTools_ABareSwitchKeepsTheWholeCopy: a project listed for copies and
// not for tools-only ones, beside one that is, keeps its transcript byte for
// byte; one listed for tools-only ones alone keeps no copy.
func TestBodiesTools_ABareSwitchKeepsTheWholeCopy(t *testing.T) {
	raw := []byte(toolsTranscript(t))
	st := rc14Store(t, &BodiesSetting{MaxBytes: 1 << 20, Projects: []string{rc14Key, "/work/other"}, ToolsOnlyProjects: []string{"/work/other"}})
	if wrote, err := st.CopyBody("s1", rc14Source(t, raw), rc14Key, rc14Dir, time.Now()); !wrote || err != nil {
		t.Fatalf("CopyBody = %v, %v", wrote, err)
	}
	if b, err := os.ReadFile(rc14Body(st, rc14Dir, "s1")); err != nil || !bytes.Equal(b, raw) {
		t.Errorf("the copy is not the transcript: %.80q, %v", b, err)
	}

	st = rc14Store(t, &BodiesSetting{MaxBytes: 1 << 20, ToolsOnlyProjects: []string{rc14Key}})
	if wrote, err := st.CopyBody("s1", rc14Source(t, raw), rc14Key, rc14Dir, time.Now()); wrote || err != nil {
		t.Errorf("tools-only alone copied: %v, %v", wrote, err)
	}
	rc14NoBodies(t, st)
}
