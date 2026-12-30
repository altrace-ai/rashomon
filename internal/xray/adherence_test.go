package xray

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/store"
)

func TestXray_MeasureNoteTelemetryDay0AndMultiSession(t *testing.T) {
	// Day-0 safety: missing or empty store returns Measured=false, AdherenceScore=-1.
	day0 := MeasureNoteTelemetry(nil, "")
	if day0.Measured || day0.AdherenceScore != -1 || day0.HoldoutPrevented != nil {
		t.Fatalf("unexpected Day-0 telemetry: %+v", day0)
	}
	day0Dir := MeasureNoteTelemetry(nil, filepath.Join(t.TempDir(), "nonexistent"))
	if day0Dir.Measured || day0Dir.AdherenceScore != -1 {
		t.Fatalf("nonexistent store gave Measured=%v score=%d", day0Dir.Measured, day0Dir.AdherenceScore)
	}

	// Build a temporary store with steer.ndjson and records.jsonl.
	root := t.TempDir()
	runDir := filepath.Join(root, store.DirRuns, "sess-alpha")
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	steerBody := `{"id":"s1","state":"delivered","pattern":"contract-delta","kind":"contract-delta","event":"PostToolUse","after_seq":1,"model_text":"update caller","slots":{"sites":["a.go"]}}` + "\n" +
		`{"id":"s2","state":"suppressed","suppressed_by":"holdout","pattern":"stale-evidence","kind":"stale","event":"PostToolUse","after_seq":2}` + "\n"
	recBody := `{"type":"declaration","seq":1,"tool_use_id":"t1","tool_name":"Edit","prompt_id":"p1"}` + "\n" +
		`{"type":"execution","tool_use_id":"t1","outcome":"ok","backgrounded":false}` + "\n" +
		`{"type":"declaration","seq":2,"tool_use_id":"t2","tool_name":"Edit","prompt_id":"p1"}` + "\n" +
		`{"type":"execution","tool_use_id":"t2","outcome":"ok","backgrounded":false}` + "\n"
	if err := os.WriteFile(filepath.Join(runDir, store.FileSteer), []byte(steerBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir, store.FileRecords), []byte(recBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// P1-48: empty session list must NOT match unrelated runs in a populated store (Day-0 stays Measured=false).
	empty := MeasureNoteTelemetry(nil, root)
	if empty.Measured || empty.AdherenceScore != -1 {
		t.Fatalf("empty session list matched populated store: %+v", empty)
	}

	tel := MeasureNoteTelemetry([]Session{{Path: "/tmp/sess-alpha.jsonl"}}, root)
	if !tel.Measured || tel.Delivered != 1 || tel.Adhered != 1 || tel.AdherenceScore != 100 || tel.WitnessedPrevented != 2 {
		t.Fatalf("MeasureNoteTelemetry = %+v, want Measured=true Delivered=1 Adhered=1 Score=100 Prevented=2", tel)
	}
	// Holdout delta requires >=5 steer and >=5 holdout samples, so nil here.
	if tel.HoldoutPrevented != nil {
		t.Fatalf("HoldoutPrevented = %v under small N, want nil", *tel.HoldoutPrevented)
	}
}
