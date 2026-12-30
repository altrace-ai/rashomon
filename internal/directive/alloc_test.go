package directive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadQueuedPromptsFrom_16MiBAllocBudget(t *testing.T) {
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

	res := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			ts, end, err := ReadQueuedPromptsFrom(path, 0, 64<<20)
			if err != nil || len(ts) != 0 || end != int64(len(buf)) {
				b.Fatalf("ts=%d end=%d err=%v", len(ts), end, err)
			}
		}
	})
	allocBytes := res.AllocedBytesPerOp()
	t.Logf("ReadQueuedPromptsFrom 16 MiB: %d B/op (%d allocs/op)", allocBytes, res.AllocsPerOp())
	if allocBytes > 256<<10 {
		t.Fatalf("ReadQueuedPromptsFrom over 16 MiB allocated %d bytes, budget <= %d bytes (256 KiB)", allocBytes, 256<<10)
	}
}
