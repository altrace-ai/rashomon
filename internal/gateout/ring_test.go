package gateout

import (
	"bytes"
	"io"
	"strings"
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
