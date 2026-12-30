package gateout

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestHeadTailBuffer_LosslessUnderCap(t *testing.T) {
	b := NewHeadTailBuffer(1024)
	in := "first line\nmiddle line\nlast line\n"
	if _, err := b.WriteString(in); err != nil {
		t.Fatal(err)
	}
	if b.Truncated() || b.TotalBytes() != int64(len(in)) {
		t.Fatalf("Truncated=%v TotalBytes=%d, want false and %d", b.Truncated(), b.TotalBytes(), len(in))
	}
	if got := string(b.Bytes()); got != in {
		t.Errorf("Bytes() = %q, want %q", got, in)
	}
}

func TestHeadTailBuffer_PreservesOpeningAndTailOverCap(t *testing.T) {
	b := NewHeadTailBuffer(256)
	open := "--- FAIL: TestOpeningFailure (0.01s)\n    reason: expected 1 got 2\n"
	middle := strings.Repeat("verbose log line that fills the middle of the piped run\n", 40)
	tail := "FAIL\tgithub.com/example/pkg\t1.234s\nFAIL\n"

	for _, chunk := range []string{open, middle, tail} {
		if _, err := b.WriteString(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if !b.Truncated() {
		t.Fatal("expected Truncated() == true")
	}
	got := b.Bytes()
	if len(got) > 256 {
		t.Fatalf("len(Bytes()) = %d, exceeds cap 256", len(got))
	}
	s := string(got)
	if !strings.Contains(s, "--- FAIL: TestOpeningFailure (0.01s)") {
		t.Errorf("opening failure context lost:\n%s", s)
	}
	if !strings.Contains(s, "FAIL\tgithub.com/example/pkg\t1.234s") {
		t.Errorf("final failure tail summary lost:\n%s", s)
	}
}

func TestClassifyStream_OverOneMiBPipedTestLogs(t *testing.T) {
	noise := strings.Repeat("    logger.go:42: verbose debug output during test execution...\n", 30000) // ~1.95 MiB

	cases := []struct {
		name     string
		program  string
		open     string
		tail     string
		wantKind string
		wantPars string
	}{
		{
			name:     "go test opening fail_line plus tail FAIL summary over 1 MiB",
			program:  "go",
			open:     "=== RUN   TestImportant\n--- FAIL: TestImportant (0.02s)\n    important_test.go:19: boom\n",
			tail:     "FAIL\texample.com/mod/pkg\t4.321s\nFAIL\n",
			wantKind: "summary_fail",
			wantPars: "go",
		},
		{
			name:     "go test opening fail_line with passing tail elsewhere still detects fail_line",
			program:  "go",
			open:     "--- FAIL: TestEarlyPkg (0.01s)\nFAIL\texample.com/mod/early\t0.100s\n",
			tail:     "ok  \texample.com/mod/late\t0.200s\n",
			wantKind: "summary_fail",
			wantPars: "go",
		},
		{
			name:     "go test opening fail_line when tail only has ok package line",
			program:  "go",
			open:     "--- FAIL: TestEarlyOnly (0.01s)\n",
			tail:     "ok\texample.com/mod/late\t0.200s\n",
			wantKind: "fail_line",
			wantPars: "go",
		},
		{
			name:     "pytest opening failure plus final summary over 1 MiB",
			program:  "pytest",
			open:     "============================= test session starts ==============================\nFAILED tests/test_api.py::test_auth\n",
			tail:     "=========================== 1 failed, 200 passed in 3.14s ===========================\n",
			wantKind: "summary_fail",
			wantPars: "pytest",
		},
		{
			name:     "piped wrapper with opening jest signature and tail fail summary over 1 MiB",
			program:  Wrapper,
			open:     "PASS src/early.test.ts\n",
			tail:     "Tests: 1 failed, 99 passed, 100 total\n",
			wantKind: "summary_fail",
			wantPars: "jest",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			totalLen := len(tc.open) + len(noise) + len(tc.tail)
			if totalLen <= MaxScanBytes {
				t.Fatalf("premise: totalLen=%d <= MaxScanBytes=%d", totalLen, MaxScanBytes)
			}
			pr, pw := io.Pipe()
			go func() {
				_, _ = pw.Write([]byte(tc.open))
				_, _ = pw.Write([]byte(noise))
				_, _ = pw.Write([]byte(tc.tail))
				_ = pw.Close()
			}()
			got, err := ClassifyStream("test", tc.program, pr)
			if err != nil {
				t.Fatalf("ClassifyStream error: %v", err)
			}
			if got.Kind != tc.wantKind || got.Parser != tc.wantPars {
				t.Errorf("ClassifyStream = (%q, %q), want (%q, %q)", got.Kind, got.Parser, tc.wantKind, tc.wantPars)
			}
		})
	}
}

func TestClassifyStreamWithin_DeadlineExpiredReadsUnreadBudget(t *testing.T) {
	now := time.Unix(100, 0)
	out, err := ClassifyStreamWithin("test", "go", bytes.NewReader([]byte("ok\tpkg\t0.01s\n")), now.Add(-time.Millisecond), func() time.Time { return now })
	if err != nil {
		t.Fatal(err)
	}
	if out.Kind != "unread" || out.Reason == nil || *out.Reason != ReasonBudget {
		t.Errorf("got %+v, want unread/budget", out)
	}
}

func TestClassifyStream_DroppedMiddleFailureNeverReportsPass(t *testing.T) {
	noise := strings.Repeat("    verbose log line padding the middle of the multi-command wrapper\n", 10000) // ~690 KiB
	open := "ok  \texample.com/mod/a\t0.010s\n"
	midFail := "--- FAIL: TestHidden (0.01s)\nFAIL\texample.com/mod/b\t0.020s\nFAIL\n"
	tail := "ok  \texample.com/mod/c\t0.030s\n"
	full := open + noise + midFail + noise + tail
	if len(full) <= MaxScanBytes {
		t.Fatalf("premise: len=%d <= MaxScanBytes=%d", len(full), MaxScanBytes)
	}
	out, err := ClassifyStream("test", "go", strings.NewReader(full))
	if err != nil {
		t.Fatalf("ClassifyStream error: %v", err)
	}
	if out.Kind != "unread" || out.Reason == nil || *out.Reason != ReasonTooLarge {
		t.Errorf("ClassifyStream = %+v, want unread/too_large (must never turn dropped failure into pass)", out)
	}
}

func TestHeadTailBuffer_ExactCapCapPlusOneAndMultiWrap(t *testing.T) {
	t.Run("exact cap is lossless", func(t *testing.T) {
		b := NewHeadTailBuffer(32)
		in := "0123456789abcdef0123456789abcdef"
		if _, err := b.WriteString(in); err != nil {
			t.Fatal(err)
		}
		if b.Truncated() || string(b.Bytes()) != in {
			t.Fatalf("exact cap: Truncated=%v Bytes=%q, want false %q", b.Truncated(), string(b.Bytes()), in)
		}
	})

	t.Run("cap plus one marks truncated and respects cap", func(t *testing.T) {
		b := NewHeadTailBuffer(32)
		in := "line1\nline2\n0123456789abcdef\nend\n" // 33 bytes
		if _, err := b.WriteString(in); err != nil {
			t.Fatal(err)
		}
		if !b.Truncated() {
			t.Fatal("expected Truncated() == true at cap+1")
		}
		if got := b.Bytes(); len(got) > 32 {
			t.Errorf("len(Bytes()) = %d > 32", len(got))
		}
	})

	t.Run("exact line boundary preserves complete first tail line", func(t *testing.T) {
		b := NewHeadTailBuffer(32) // headCap=16, tailCap=16
		// Head: 16 bytes ending with '\n'.
		head := "head-line-00001\n"
		// Middle: ends with '\n' right before the final 16-byte tail.
		mid := "dropped-middle-line-1\ndropped-middle-line-2\n"
		tail := "FAIL\tpkg\t1.000s\n" // exactly 16 bytes
		if len(head) != 16 || len(tail) != 16 {
			t.Fatalf("premise: head=%d tail=%d", len(head), len(tail))
		}
		for _, chunk := range []string{head, mid, tail} {
			_, _ = b.WriteString(chunk)
		}
		got := string(b.Bytes())
		if !strings.Contains(got, tail) {
			t.Errorf("complete first tail line dropped on exact line boundary: got %q, want %q", got, tail)
		}
	})

	t.Run("multi-wrap keeps accurate beforeTail", func(t *testing.T) {
		b := NewHeadTailBuffer(20) // headCap=10, tailCap=10
		_, _ = b.WriteString("012345678\n")
		for i := 0; i < 15; i++ {
			_, _ = b.WriteString("abc\n")
		}
		// Write exact 10-byte tail preceded by '\n'.
		_, _ = b.WriteString("FAIL\tpkg!\n")
		got := string(b.Bytes())
		if !strings.Contains(got, "FAIL\tpkg!\n") {
			t.Errorf("multi-wrap lost complete tail line after newline: got %q", got)
		}
	})

	t.Run("mid-line tail whose only newline is last byte is dropped", func(t *testing.T) {
		b := NewHeadTailBuffer(20) // headCap=10, tailCap=10
		_, _ = b.WriteString("head12345\n")
		_, _ = b.WriteString("prefix-not-newline-before-tail")
		// Tail holds "ok pkg 1s\n" (10 bytes), preceded by 'l' (not '\n').
		_, _ = b.WriteString("ok pkg 1s\n")
		got := string(b.Bytes())
		if strings.Contains(got, "ok pkg 1s") {
			t.Errorf("partial tail line with only trailing newline was kept: got %q", got)
		}
	})

	t.Run("no-newline input drops mid-line tail fragment", func(t *testing.T) {
		b := NewHeadTailBuffer(20) // headCap=10, tailCap=10
		_, _ = b.WriteString("aaaaaaaaaa")
		_, _ = b.WriteString("bbbbbbbbbb")
		_, _ = b.WriteString("not a real FAIL")
		got := string(b.Bytes())
		if strings.Contains(got, "FAIL") {
			t.Errorf("mid-line fragment leaked into tail without newline: got %q", got)
		}
		if len(got) > 20 {
			t.Errorf("len=%d > 20", len(got))
		}
	})

	t.Run("multibyte UTF-8 never splits mid-rune", func(t *testing.T) {
		b := NewHeadTailBuffer(20) // headCap=10, tailCap=10; 3-byte runes cut mid-rune at 10
		_, _ = b.WriteString(strings.Repeat("€", 30))
		got := b.Bytes()
		if !utf8.Valid(got) {
			t.Errorf("Bytes() produced invalid UTF-8: %x", got)
		}
		if len(got) > 20 {
			t.Errorf("len=%d > 20", len(got))
		}
	})
}

func TestHeadTailBuffer_ClearAndGrowthZeroOldArrays(t *testing.T) {
	b := NewHeadTailBuffer(16384)
	_, _ = b.WriteString(strings.Repeat("S", 4096))
	// Keep a slice reference to the initial backing array of head before growth.
	oldHead := b.head[:cap(b.head)]
	// Force reallocation by writing past initial 4096 capacity.
	_, _ = b.WriteString(strings.Repeat("T", 4096))
	for i, v := range oldHead {
		if v != 0 {
			t.Fatalf("superseded backing array not zeroed at byte %d: got %#x", i, v)
		}
	}
	curHead := b.head[:cap(b.head)]
	b.Clear()
	for i, v := range curHead {
		if v != 0 {
			t.Fatalf("Clear did not zero backing array at byte %d: got %#x", i, v)
		}
	}
}

func TestHeadTailBuffer_ConcurrentSafety(t *testing.T) {
	b := NewHeadTailBuffer(256)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				_, _ = b.WriteString("concurrent line output\n")
				_ = b.Truncated()
				_ = b.TotalBytes()
				_ = b.Bytes()
			}
		}()
	}
	wg.Wait()
	if b.TotalBytes() == 0 {
		t.Error("expected non-zero TotalBytes after concurrent writes")
	}
	b.Clear()
}

func TestClassifyStream_TruncatedMiddleNeverEmitsSummaryPass(t *testing.T) {
	pad := strings.Repeat("    verbose log line that fills head and tail buffers cleanly...\n", 10000) // ~650 KiB > MaxScanBytes/2
	open := "=== RUN   TestPassA\n--- PASS: TestPassA (0.01s)\n" + pad
	middle := "--- FAIL: TestHiddenInMiddle (0.01s)\nFAIL\texample.com/mod/mid\t0.10s\n" + pad
	tail := "ok  \texample.com/mod/pkg\t0.123s\nPASS\n"

	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte(open))
		_, _ = pw.Write([]byte(middle))
		_, _ = pw.Write([]byte(tail))
		_ = pw.Close()
	}()
	got, err := ClassifyStream("test", "go", pr)
	if err != nil {
		t.Fatalf("ClassifyStream error: %v", err)
	}
	if got.Kind == "summary_pass" || got.Kind == KindPrintedPass {
		t.Fatalf("truncated stream emitted pass despite dropped middle: %+v", got)
	}
	if got.Kind != "unread" || got.Reason == nil || *got.Reason != ReasonTooLarge {
		t.Errorf("got %+v, want unread/%s", got, ReasonTooLarge)
	}
}

func TestHeadTailBuffer_UTF8BoundaryPreserved(t *testing.T) {
	b := NewHeadTailBuffer(16)
	_, _ = b.WriteString(strings.Repeat("€", 10)) // 30 bytes, no newlines
	got := b.Bytes()
	if !utf8.Valid(got) {
		t.Errorf("Bytes() split UTF-8 rune: %x", got)
	}
}

type zeroProgressReader struct{}

func (zeroProgressReader) Read([]byte) (int, error) { return 0, nil }

func TestClassifyStreamWithin_ZeroProgressAndNilClock(t *testing.T) {
	if _, err := ClassifyStreamWithin("test", "go", zeroProgressReader{}, time.Time{}, nil); !errors.Is(err, io.ErrNoProgress) {
		t.Fatalf("zeroProgressReader got %v, want io.ErrNoProgress", err)
	}
	out, err := ClassifyStreamWithin("test", "go", strings.NewReader("ok\tpkg\t0.01s\n"), time.Now().Add(-time.Second), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.Kind != "unread" || out.Reason == nil || *out.Reason != ReasonBudget {
		t.Errorf("nil clock past deadline got %+v, want unread/budget", out)
	}
}
