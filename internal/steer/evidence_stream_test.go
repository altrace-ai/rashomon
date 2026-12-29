package steer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScanTranscript_KeyOrderRepeatedAndCutContent(t *testing.T) {
	noteAt := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	needle := []Needle{{Text: "rashomon record: needle", At: noteAt}}

	t.Run("attachment before timestamp and sessionId", func(t *testing.T) {
		line := `{"attachment":{"content":["rashomon record: needle"],"type":"hook_additional_context"},"timestamp":"2026-10-26T12:00:05.000Z","sessionId":"s1","type":"attachment"}`
		p := writeTranscript(t, userLine, line)
		found, complete := ScanTranscript(p, "s1", needle, bigLimits(noteAt))
		if !found[0] || !complete {
			t.Fatalf("found=%v complete=%v, want true true", found, complete)
		}
	})

	t.Run("repeated content key clears prior match", func(t *testing.T) {
		line := `{"type":"attachment","timestamp":"2026-10-26T12:00:05.000Z","sessionId":"s1","attachment":{"type":"hook_additional_context","content":["rashomon record: needle"],"content":["replacement"]}}`
		p := writeTranscript(t, userLine, line)
		found, complete := ScanTranscript(p, "s1", needle, bigLimits(noteAt))
		if found[0] || !complete {
			t.Fatalf("found=%v complete=%v, want false true", found, complete)
		}
	})

	t.Run("content cut at capture limit is unreadable never absent", func(t *testing.T) {
		huge := strings.Repeat("a", maxEvidenceContent+1024)
		line := `{"type":"attachment","timestamp":"2026-10-26T12:00:05.000Z","sessionId":"s1","attachment":{"type":"hook_additional_context","content":["` + huge + `"]}}`
		p := writeTranscript(t, userLine, line)
		found, complete := ScanTranscript(p, "s1", needle, bigLimits(noteAt))
		if found[0] || complete {
			t.Fatalf("found=%v complete=%v, want false false (unreadable)", found, complete)
		}
	})
}

func TestScanTranscript_16MiBAllocBudget(t *testing.T) {
	const targetSize = 16 << 20
	const step = 1 << 20
	stamp := "2026-10-26T12:00:05.000Z"
	fill := func(n int, kind string) []byte {
		head := `{"type":"user","sessionId":"s1","timestamp":"` + stamp + `","message":{"role":"user","content":"` + kind
		tail := `"}}` + "\n"
		return []byte(head + strings.Repeat("x", n-len(head)-len(tail)) + tail)
	}
	buf := make([]byte, 0, targetSize)
	for k := 0; len(buf) < targetSize; k++ {
		var line []byte
		switch {
		case k%1000 == 500:
			line = fill(step, "held ")
		case k%1000 == 501:
			line = fill(step+1, "over ")
		default:
			line = fill(2048, "")
		}
		if rest := targetSize - len(buf); len(line) > rest {
			if line = fill(max(rest, 200), "last "); rest < 200 {
				line = []byte(strings.Repeat("\n", rest))
			}
		}
		buf = append(buf, line...)
	}
	path := filepath.Join(t.TempDir(), "t16.jsonl")
	if err := os.WriteFile(path, buf, 0o600); err != nil {
		t.Fatal(err)
	}
	needles := []Needle{{Text: "rashomon record: absent", At: time.Date(2026, 10, 26, 11, 59, 0, 0, time.UTC)}}
	lim := ScanLimits{MaxBytes: 16 << 20, MaxLine: 1 << 20}

	res := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			found, complete := ScanTranscript(path, "s1", needles, lim)
			if found[0] || !complete {
				b.Fatalf("found=%v complete=%v", found, complete)
			}
		}
	})
	allocBytes := res.AllocedBytesPerOp()
	t.Logf("ScanTranscript 16 MiB: %d B/op (%d allocs/op)", allocBytes, res.AllocsPerOp())
	if allocBytes > 256<<10 {
		t.Fatalf("ScanTranscript over 16 MiB allocated %d bytes, budget <= %d bytes (256 KiB)", allocBytes, 256<<10)
	}
}
