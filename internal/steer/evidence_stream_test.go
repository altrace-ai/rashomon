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

func TestParseStampBytes_Days29To31AndLeapYear(t *testing.T) {
	valid := []struct {
		raw  string
		want time.Time
	}{
		{"2026-01-31T23:59:59.999Z", time.Date(2026, 1, 31, 23, 59, 59, 999e6, time.UTC)},
		{"2024-02-29T12:00:00.000Z", time.Date(2024, 2, 29, 12, 0, 0, 0, time.UTC)},
		{"2026-04-30T08:15:30.123Z", time.Date(2026, 4, 30, 8, 15, 30, 123e6, time.UTC)},
	}
	for _, tc := range valid {
		got, ok := parseStampBytes([]byte(tc.raw))
		if !ok || !got.Equal(tc.want) {
			t.Errorf("parseStampBytes(%q) = (%v, %v), want (%v, true)", tc.raw, got, ok, tc.want)
		}
		allocs := testing.AllocsPerRun(20, func() {
			_, _ = parseStampBytes([]byte(tc.raw))
		})
		if allocs != 0 {
			t.Errorf("parseStampBytes(%q) allocated %.1f allocs/run, want 0", tc.raw, allocs)
		}
	}
	for _, bad := range []string{"2026-02-29T12:00:00.000Z", "2026-04-31T12:00:00.000Z", "2026-02-30T12:00:00.000Z"} {
		if _, ok := parseStampBytes([]byte(bad)); ok {
			t.Errorf("parseStampBytes(%q) = ok, want false", bad)
		}
	}
}

func TestScanTranscript_EmptyAndTruncatedSessionID(t *testing.T) {
	noteAt := time.Date(2026, 10, 26, 12, 0, 0, 0, time.UTC)
	needle := []Needle{{Text: "rashomon record: needle", At: noteAt}}
	att := `{"type":"attachment","timestamp":"2026-10-26T12:00:05.000Z","sessionId":"s1","attachment":{"type":"hook_additional_context","content":["rashomon record: needle"]}}`

	t.Run("empty sessionId does not void scan", func(t *testing.T) {
		emptySess := `{"type":"user","timestamp":"2026-10-26T12:00:06.000Z","sessionId":""}`
		p := writeTranscript(t, userLine, att, emptySess)
		found, complete := ScanTranscript(p, "s1", needle, bigLimits(noteAt))
		if !found[0] || !complete {
			t.Fatalf("empty sessionId: found=%v complete=%v, want true true", found, complete)
		}
	})

	t.Run("over-256-byte truncated sessionId does not void scan", func(t *testing.T) {
		longSess := `{"type":"user","timestamp":"2026-10-26T12:00:06.000Z","sessionId":"` + strings.Repeat("s", 300) + `"}`
		p := writeTranscript(t, userLine, att, longSess)
		found, complete := ScanTranscript(p, "s1", needle, bigLimits(noteAt))
		if !found[0] || !complete {
			t.Fatalf("truncated sessionId: found=%v complete=%v, want true true", found, complete)
		}
	})
}
