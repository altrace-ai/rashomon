package spotlight

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestExtractAnchors_GoAST(t *testing.T) {
	src := []byte(`package checkout

import (
	"context"
	"log"
	"log/slog"
	"strings"
)

type OrderSvc struct{}

func (s *OrderSvc) Charge(ctx context.Context, orderID string, attempts int) error {
	if strings.Contains(orderID, "test") {
		return nil
	}
	slog.InfoContext(ctx, "starting charge for order %s", "order_id", orderID)
	log.Printf("retrying payment gateway attempt=%d for %s", attempts, orderID)
	slog.Error("payment declined for " + orderID + " code=%d", "code", 402)
	return nil
}
`)
	anchors := ExtractAnchors("internal/checkout/service.go", src)
	if len(anchors) != 3 {
		t.Fatalf("got %d anchors, want 3: %+v", len(anchors), anchors)
	}
	for _, a := range anchors {
		if !strings.HasPrefix(a.ID, AnchorPrefix) || len(a.Hash) != 16 {
			t.Errorf("invalid anchor ID/hash: %+v", a)
		}
		if a.Func != "OrderSvc.Charge" {
			t.Errorf("Func = %q, want OrderSvc.Charge", a.Func)
		}
	}
	if anchors[0].Template != "starting charge for order <*>" || anchors[0].LevelHint != SevInfo {
		t.Errorf("anchor[0] = %+v", anchors[0])
	}
	if len(anchors[0].Fields) != 1 || anchors[0].Fields[0] != "order_id" {
		t.Errorf("anchor[0].Fields = %v, want [order_id]", anchors[0].Fields)
	}
	if anchors[1].Template != "retrying payment gateway attempt=<*> for <*>" {
		t.Errorf("anchor[1].Template = %q", anchors[1].Template)
	}
	if anchors[2].LevelHint != SevError || !strings.Contains(anchors[2].Template, "payment declined for <*>") {
		t.Errorf("anchor[2] = %+v", anchors[2])
	}

	// Determinism: same source yields identical contract:log:<hash> IDs.
	again := ExtractAnchors("internal/checkout/service.go", src)
	for i := range anchors {
		if anchors[i].ID != again[i].ID {
			t.Fatalf("non-deterministic hash at %d: %s vs %s", i, anchors[i].ID, again[i].ID)
		}
	}
}

func TestExtractAnchors_PolyglotTokenAST(t *testing.T) {
	src := []byte(`
// simulated non-Go service handlers
def process_batch(ctx, batch_id):
    logger.info(ctx, "batch %s queued with %d items", batch_id)
    logging.warning("queue depth exceeded threshold=%(limit)d")
    console.error("downstream timeout on shard ${shard}")
    tracing::error!("panic recovery on node {}", node_id)
`)
	anchors := ExtractAnchors("services/batch/worker.src", src)
	if len(anchors) != 4 {
		t.Fatalf("got %d anchors, want 4: %+v", len(anchors), anchors)
	}
	want := []struct {
		tmpl string
		sev  Severity
	}{
		{"batch <*> queued with <*> items", SevInfo},
		{"queue depth exceeded threshold=<*>", SevWarn},
		{"downstream timeout on shard <*>", SevError},
		{"panic recovery on node <*>", SevFatal},
	}
	// Note: tracing::error! classifies as SevError.
	want[3].sev = SevError
	for i, w := range want {
		if anchors[i].Template != w.tmpl || anchors[i].LevelHint != w.sev {
			t.Errorf("anchor[%d] = (%q, %v), want (%q, %v)", i, anchors[i].Template, anchors[i].LevelHint, w.tmpl, w.sev)
		}
		if !strings.HasPrefix(anchors[i].ID, AnchorPrefix) {
			t.Errorf("anchor[%d].ID = %q", i, anchors[i].ID)
		}
	}
}

// syntheticLogReader generates a deterministic 32-thread log stream of targetBytes
// without holding the entire log in memory.
type syntheticLogReader struct {
	targetBytes int64
	emitted     int64
	lineNum     int64
	buf         []byte
	off         int
}

func (s *syntheticLogReader) Read(p []byte) (int, error) {
	written := 0
	for written < len(p) {
		if s.off >= len(s.buf) {
			if s.emitted >= s.targetBytes {
				if written == 0 {
					return 0, io.EOF
				}
				return written, nil
			}
			s.nextLine()
		}
		n := copy(p[written:], s.buf[s.off:])
		s.off += n
		written += n
	}
	return written, nil
}

func (s *syntheticLogReader) nextLine() {
	s.lineNum++
	s.off = 0
	tid := s.lineNum % 32
	switch {
	case s.lineNum == 500:
		s.buf = fmt.Appendf(s.buf[:0], "2026-12-29T10:00:01Z [tid=worker-03] INFO starting charge for order ord_100\n")
	case s.lineNum == 505:
		s.buf = fmt.Appendf(s.buf[:0], "2026-12-29T10:00:02Z [tid=worker-03] WARN circuit breaker half-open on shard 7\n")
	case s.lineNum == 510:
		s.buf = fmt.Appendf(s.buf[:0], "2026-12-29T10:00:03Z [tid=worker-03] FATAL ledger commit aborted for ord_100 key=sk-ant-api03-secretvalue1234567890abcdef\n")
	case s.lineNum == 1200 || s.lineNum == 1205:
		s.buf = fmt.Appendf(s.buf[:0], "2026-12-29T10:01:00Z [tid=worker-11] ERROR payment declined for ord_200 code=502\n")
	case s.lineNum == 2000:
		s.buf = fmt.Appendf(s.buf[:0], "2026-12-29T10:02:00Z [tid=worker-19] WARN retry budget low for tenant 88\n")
	case s.lineNum == 3000:
		s.buf = fmt.Appendf(s.buf[:0], "2026-12-29T10:03:00Z [tid=worker-25] DEBUG cache refresh completed in 4ms\n")
	default:
		s.buf = fmt.Appendf(s.buf[:0], "2026-12-29T10:00:00Z [tid=worker-%02d] INFO heartbeat ok seq=%d payload=0123456789abcdef0123456789abcdef0123456789abcdef\n", tid, s.lineNum)
	}
	s.emitted += int64(len(s.buf))
}

func TestDemuxLog_ArenaCapAnd50MB32Threads(t *testing.T) {
	if got := ArenaSizeBytes(); got > MaxArenaBytes {
		t.Fatalf("ArenaSizeBytes() = %d, exceeds MaxArenaBytes = %d", got, MaxArenaBytes)
	}
	src := []byte(`package main
import ("log"; "log/slog")
func run() {
	slog.Info("starting charge for order %s")
	slog.Warn("circuit breaker half-open on shard %d")
	slog.Error("payment declined for %s code=%d")
	slog.Warn("retry budget low for tenant %d")
	slog.Debug("cache refresh completed in %s")
}
func commit() {
	log.Fatal("ledger commit aborted for %s key=%s")
}
`)
	anchors := ExtractAnchors("cmd/pay/main.go", src)
	if len(anchors) != 6 {
		t.Fatalf("extracted %d anchors, want 6: %+v", len(anchors), anchors)
	}

	const streamSize = 50 << 20 // 50 MiB across 32 threads
	reader := &syntheticLogReader{targetBytes: streamSize}
	res, err := DemuxLog(reader, anchors)
	if err != nil {
		t.Fatalf("DemuxLog: %v", err)
	}
	if res.Stats.BytesProcessed < streamSize {
		t.Errorf("BytesProcessed = %d, want >= %d", res.Stats.BytesProcessed, streamSize)
	}
	if res.Stats.ArenaBytesUsed > MaxArenaBytes || res.Stats.ArenaCapBytes != MaxArenaBytes {
		t.Errorf("arena stats = %+v, cap=%d", res.Stats, MaxArenaBytes)
	}
	if res.Stats.ThreadsObserved != 32 {
		t.Errorf("ThreadsObserved = %d, want 32", res.Stats.ThreadsObserved)
	}
	if res.Stats.MatchedLines != 7 {
		t.Errorf("MatchedLines = %d, want 7", res.Stats.MatchedLines)
	}
	if len(res.Cards) != MaxFlowCards {
		t.Fatalf("got %d FlowCards, want <= %d (3)", len(res.Cards), MaxFlowCards)
	}
	// Card #1 must be the causal FATAL chain on worker-03 with 3 ordered steps!
	top := res.Cards[0]
	if top.Rank != 1 || top.ThreadID != "worker-03" || top.Severity != SevFatal {
		t.Errorf("top FlowCard = %+v", top)
	}
	if len(top.Steps) != 3 {
		t.Errorf("top FlowCard steps = %d, want 3: %+v", len(top.Steps), top.Steps)
	}
	if strings.Contains(top.SampleLine, "secretvalue1234567890abcdef") {
		t.Errorf("SampleLine leaked raw secret: %q", top.SampleLine)
	}
	if !strings.HasPrefix(top.RootAnchorID, AnchorPrefix) {
		t.Errorf("RootAnchorID = %q, want %s...", top.RootAnchorID, AnchorPrefix)
	}
	// Verify ranking strictly non-increasing and <= 3 cards.
	for i := 1; i < len(res.Cards); i++ {
		if res.Cards[i].Score > res.Cards[i-1].Score || res.Cards[i].Rank != i+1 {
			t.Errorf("cards out of order: %+v", res.Cards)
		}
	}
	var formatted bytes.Buffer
	if err := FormatFlowCards(&formatted, res); err != nil {
		t.Fatalf("FormatFlowCards: %v", err)
	}
	if !strings.Contains(formatted.String(), "contract:log:") {
		t.Errorf("formatted output missing contract:log: %s", formatted.String())
	}
}

func TestDemuxLog_ZeroPerLineAlloc(t *testing.T) {
	anchors := ExtractAnchors("svc.go", []byte(`package svc
import "log/slog"
func f() { slog.Error("failed job %s") }
`))
	a := new(demuxArena)
	a.compileAnchors(anchors)
	var tid [maxThreadIDLen]byte
	line := []byte("2026-12-29T10:00:00Z [tid=worker-01] ERROR failed job job-42")
	allocs := testing.AllocsPerRun(200, func() {
		n := extractThreadID(line, tid[:])
		tIdx := a.upsertThread(tid[:n], 1)
		sev, mask := scanLineFeatures(line)
		if idx, ok := a.matchAnchor(line, mask); ok {
			a.recordMatch(1, tIdx, sev, idx, line)
		}
	})
	if allocs != 0 {
		t.Errorf("per-line demux allocated %.1f times, want 0", allocs)
	}

	// Verify total heap allocations across a 5 MiB stream stay <= MaxArenaBytes.
	chunk := bytes.Repeat(append(append([]byte(nil), line...), '\n'), 1024)
	repReader := &repeatBytesReader{chunk: chunk, remaining: 5 << 20}
	var m1, m2 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m1)
	res, err := DemuxLog(repReader, anchors)
	if err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&m2)
	delta := int64(m2.TotalAlloc - m1.TotalAlloc)
	if delta > int64(MaxArenaBytes)+16*1024 {
		t.Errorf("TotalAlloc = %d bytes across 5 MiB stream (cards=%d), expected bounded <= %d", delta, len(res.Cards), MaxArenaBytes+16*1024)
	}
}

type repeatBytesReader struct {
	chunk     []byte
	off       int
	remaining int64
}

func (r *repeatBytesReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	if r.off >= len(r.chunk) {
		r.off = 0
	}
	n := len(p)
	if int64(n) > r.remaining {
		n = int(r.remaining)
	}
	if avail := len(r.chunk) - r.off; n > avail {
		n = avail
	}
	copy(p[:n], r.chunk[r.off:r.off+n])
	r.off += n
	r.remaining -= int64(n)
	return n, nil
}

func TestDemuxLog_EdgeCases(t *testing.T) {
	anchors := ExtractAnchors("svc.go", []byte(`package svc
import "log/slog"
func f() { slog.Error("json failure code=%d") }
`))
	// Empty stream.
	emptyRes, err := DemuxLog(strings.NewReader(""), anchors)
	if err != nil || len(emptyRes.Cards) != 0 || emptyRes.Stats.LinesProcessed != 0 {
		t.Fatalf("empty stream = %+v, err=%v", emptyRes, err)
	}

	// Over-long line (> 8 KiB) + JSON thread ID + > 128 threads eviction.
	var sb strings.Builder
	sb.WriteString(strings.Repeat("x", 12000))
	sb.WriteByte('\n')
	for i := 0; i < 150; i++ {
		fmt.Fprintf(&sb, `{"tid":"thr-%d","level":"INFO","msg":"noise"}`+"\n", i)
	}
	sb.WriteString(`{"tid":"thr-149","level":"ERROR","msg":"json failure code=503"}` + "\n")

	res, err := DemuxLog(strings.NewReader(sb.String()), anchors)
	if err != nil {
		t.Fatalf("DemuxLog edge cases: %v", err)
	}
	if res.Stats.LinesProcessed != 152 || res.Stats.MatchedLines != 1 || res.Stats.ThreadsObserved != 151 {
		t.Errorf("stats = %+v, want 152 lines, 1 matched, 151 threads observed", res.Stats)
	}
	if len(res.Cards) != 1 || res.Cards[0].ThreadID != "thr-149" {
		t.Errorf("cards = %+v, want thr-149", res.Cards)
	}
	if len(res.Cards[0].Steps) != 1 || res.Cards[0].Steps[0].Count != 1 {
		t.Errorf("single hit step count = %+v, want Count=1", res.Cards[0].Steps)
	}
}

func TestP1_8_TrailingAndInteriorNewlineTemplates(t *testing.T) {
	src := []byte(`package pay
import "log"
func f(id string, err error) {
	log.Printf("payment failed for %s\n", id)
	log.Printf("disk flush failed for %s\ndetails: %v\n", id, err)
}
`)
	anchors := ExtractAnchors("pay/worker.go", src)
	if len(anchors) != 2 {
		t.Fatalf("got %d anchors, want 2: %+v", len(anchors), anchors)
	}
	logs := strings.Join([]string{
		"2026-12-29T10:00:01Z [tid=w1] ERROR payment failed for ord_9",
		"2026-12-29T10:00:02Z [tid=w2] ERROR disk flush failed for vol_3",
	}, "\n") + "\n"
	res, err := DemuxLog(strings.NewReader(logs), anchors)
	if err != nil {
		t.Fatalf("DemuxLog: %v", err)
	}
	if res.Stats.MatchedLines != 2 {
		t.Errorf("MatchedLines = %d, want 2 (newline templates must match)", res.Stats.MatchedLines)
	}
}

func TestP1_9_NearEmptyTemplatesAndExplicitLineSeverityWins(t *testing.T) {
	src := []byte(`package srv
import ("errors"; "fmt"; "log/slog")
func f(a string, err error) error {
	_ = fmt.Errorf("%s: %w", a, err)
	_ = errors.New("not a log call")
	slog.Error("server ready for traffic")
	return nil
}
`)
	anchors := ExtractAnchors("srv/main.go", src)
	if len(anchors) != 1 {
		t.Fatalf("got %d anchors, want 1 (fmt.Errorf and errors.New excluded): %+v", len(anchors), anchors)
	}
	// Inject a manual near-empty anchor (": ") to verify compileAnchors rejects it too.
	anchors = append(anchors, Anchor{
		ID:        AnchorPrefix + "deadbeef00000001",
		Template:  "<*>: <*>",
		LevelHint: SevError,
		Segments:  []string{": "},
	})
	logs := strings.Join([]string{
		"2026-12-29T10:00:01Z [tid=t1] INFO server: healthy",
		"2026-12-29T10:00:02Z [tid=t2] INFO server ready for traffic",
		"2026-12-29T10:00:03Z [tid=t3] server ready for traffic",
	}, "\n") + "\n"
	res, err := DemuxLog(strings.NewReader(logs), anchors)
	if err != nil {
		t.Fatalf("DemuxLog: %v", err)
	}
	if res.Stats.MatchedLines != 2 {
		t.Fatalf("MatchedLines = %d, want 2 (near-empty anchor must not match)", res.Stats.MatchedLines)
	}
	byTID := map[string]FlowCard{}
	for _, c := range res.Cards {
		byTID[c.ThreadID] = c
	}
	if byTID["t2"].Severity != SevInfo || byTID["t2"].ErrorCount != 0 {
		t.Errorf("explicit INFO line was promoted to %v (errors=%d)", byTID["t2"].Severity, byTID["t2"].ErrorCount)
	}
	if byTID["t3"].Severity != SevError || byTID["t3"].ErrorCount != 1 {
		t.Errorf("line without explicit severity should inherit anchor SevError, got %+v", byTID["t3"])
	}
}

func TestP1_10_FullFlowTableDoesNotMergeOrEvictWrongly(t *testing.T) {
	anchors := ExtractAnchors("svc.go", []byte(`package svc
import "log/slog"
func f() {
	slog.Error("database query failed on shard %d")
	slog.Debug("cache lookup missed for key %s")
	slog.Info("background sweep completed in %dms")
}
`))
	var sb strings.Builder
	for i := 0; i < 64; i++ {
		fmt.Fprintf(&sb, "2026-12-29T10:00:00Z [tid=err-%02d] ERROR database query failed on shard %d\n", i, i)
	}
	// 65th thread DEBUG must NOT merge into an existing ERROR thread's card.
	sb.WriteString("2026-12-29T10:00:01Z [tid=dbg-65] DEBUG cache lookup missed for key k1\n")
	// 66th thread INFO must NOT evict an existing ERROR flow.
	sb.WriteString("2026-12-29T10:00:02Z [tid=inf-66] INFO background sweep completed in 4ms\n")

	res, err := DemuxLog(strings.NewReader(sb.String()), anchors)
	if err != nil {
		t.Fatalf("DemuxLog: %v", err)
	}
	if len(res.Cards) != MaxFlowCards {
		t.Fatalf("got %d cards, want %d", len(res.Cards), MaxFlowCards)
	}
	for _, c := range res.Cards {
		if !strings.HasPrefix(c.ThreadID, "err-") || c.Severity != SevError {
			t.Errorf("unexpected card evicted/merged: %+v", c)
		}
		if c.HitCount != 1 || len(c.Steps) != 1 || c.Steps[0].Count != 1 {
			t.Errorf("card %s had foreign line merged: hits=%d steps=%+v", c.ThreadID, c.HitCount, c.Steps)
		}
	}
}

type zeroNoProgressReader struct{}

func (zeroNoProgressReader) Read([]byte) (int, error) { return 0, nil }

func TestP2_SpotlightRegressions(t *testing.T) {
	// P2-S2: CRITICAL and TRACE severities are detected.
	if got := detectSeverity([]byte("2026-12-29 CRITICAL disk full")); got != SevFatal {
		t.Errorf("detectSeverity(CRITICAL) = %v, want SevFatal", got)
	}
	if got := detectSeverity([]byte("2026-12-29 TRACE entering handler")); got != SevDebug {
		t.Errorf("detectSeverity(TRACE) = %v, want SevDebug", got)
	}

	// P2-S3: Anchors past 512 are counted in AnchorsDropped, and ExtractDir skips tests/docs.
	many := make([]Anchor, 522)
	for i := range many {
		tmpl := fmt.Sprintf("unique static anchor message number %04d", i)
		a, ok := buildAnchor("f.go", i+1, "", "slog.Info", tmpl, SevInfo, nil)
		if !ok {
			t.Fatalf("buildAnchor %d failed", i)
		}
		many[i] = a
	}
	dropRes, err := DemuxLog(strings.NewReader(""), many)
	if err != nil {
		t.Fatalf("DemuxLog many anchors: %v", err)
	}
	if dropRes.Stats.AnchorsLoaded != maxAnchors || dropRes.Stats.AnchorsDropped != 10 {
		t.Errorf("anchor stats = loaded:%d dropped:%d, want 512/10", dropRes.Stats.AnchorsLoaded, dropRes.Stats.AnchorsDropped)
	}

	// P2-S3: ExtractDir skips _test.go and .md docs.
	dir := t.TempDir()
	writeFile := func(rel, body string) {
		t.Helper()
		p := dir + "/" + rel
		if err := writeTestFile(p, body); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("svc.go", "package p\nimport \"log/slog\"\nfunc f() { slog.Error(\"production error on shard %d\") }\n")
	writeFile("svc_test.go", "package p\nimport \"testing\"\nfunc TestX(t *testing.T) { t.Fatalf(\"unit test assertion failure %d\", 1) }\n")
	writeFile("README.md", "Example: `logger.error(\"documentation example failure\")`\n")
	dirAnchors, err := ExtractDir(dir)
	if err != nil {
		t.Fatalf("ExtractDir: %v", err)
	}
	if len(dirAnchors) != 1 || dirAnchors[0].File != "svc.go" {
		t.Errorf("ExtractDir anchors = %+v, want only svc.go", dirAnchors)
	}

	// P2-S4: Go slog.Log(ctx, level, "msg") and log.Error(err, "msg").
	goSrc := []byte(`package p
import ("context"; "log/slog")
type logr interface{ Error(error, string, ...any) }
func f(ctx context.Context, err error, log logr) {
	slog.Log(ctx, slog.LevelError, "connection pool exhausted for %s", "db", "main")
	log.Error(err, "reconcile loop aborted for %s", "key", "k1")
}
`)
	goAnchors := ExtractAnchors("p/svc.go", goSrc)
	if len(goAnchors) != 2 {
		t.Fatalf("Go slog.Log + log.Error got %d anchors, want 2: %+v", len(goAnchors), goAnchors)
	}
	if goAnchors[0].LevelHint != SevError || goAnchors[1].LevelHint != SevError {
		t.Errorf("unexpected level hints: %+v", goAnchors)
	}

	// P2-S4: Python f-strings and calls following // or # inside strings.
	pySrc := []byte(`
url = "https://example.com/v1"; logger.warn("retrying upstream request to %s")
color = "#ff00aa"; logger.error(f"invalid palette entry {name} for tenant {tid}")
`)
	pyAnchors := ExtractAnchors("p/worker.py", pySrc)
	if len(pyAnchors) != 2 {
		t.Fatalf("f-string + string-with-comment-chars got %d anchors, want 2: %+v", len(pyAnchors), pyAnchors)
	}
	if !strings.Contains(pyAnchors[1].Template, "invalid palette entry <*> for tenant <*>") {
		t.Errorf("f-string template = %q", pyAnchors[1].Template)
	}

	// P2-S5: Sample secret starting near byte 150 is redacted before display clipping,
	// and ThreadID is redacted and stripped of ANSI escapes.
	secAnchors := ExtractAnchors("s.go", []byte(`package s
import "log/slog"
func f() { slog.Error("upstream webhook failed for account") }
`))
	pad := strings.Repeat("a", 65)
	secLine := fmt.Sprintf("2026-12-29T10:00:00Z [tid=\x1b[31mworker-9\x1b[0m] ERROR upstream webhook failed for account %s sk-ant-api03-secretvalue1234567890abcdef\n", pad)
	secRes, err := DemuxLog(strings.NewReader(secLine), secAnchors)
	if err != nil || len(secRes.Cards) != 1 {
		t.Fatalf("DemuxLog secret sample: res=%+v err=%v", secRes, err)
	}
	if strings.Contains(secRes.Cards[0].SampleLine, "sk-ant") || strings.Contains(secRes.Cards[0].SampleLine, "secretvalue") {
		t.Errorf("SampleLine leaked split secret: %q", secRes.Cards[0].SampleLine)
	}
	if secRes.Cards[0].ThreadID != "worker-9" {
		t.Errorf("ThreadID = %q, want ANSI-stripped worker-9", secRes.Cards[0].ThreadID)
	}
	tidSecLine := "2026-12-29T10:00:00Z [tid=sk-ant-api03-secretvalue1234567890abcdef] ERROR upstream webhook failed for account x\n"
	tidSecRes, err := DemuxLog(strings.NewReader(tidSecLine), secAnchors)
	if err != nil || len(tidSecRes.Cards) != 1 {
		t.Fatalf("DemuxLog secret tid: res=%+v err=%v", tidSecRes, err)
	}
	if strings.Contains(tidSecRes.Cards[0].ThreadID, "secretvalue") {
		t.Errorf("ThreadID leaked secret: %q", tidSecRes.Cards[0].ThreadID)
	}

	// P2-S6: Reader returning (0, nil) forever returns io.ErrNoProgress instead of hanging.
	if _, err := DemuxLog(zeroNoProgressReader{}, secAnchors); err != io.ErrNoProgress {
		t.Errorf("zeroNoProgressReader err = %v, want io.ErrNoProgress", err)
	}
}

func writeTestFile(path, body string) error {
	return os.WriteFile(path, []byte(body), 0o600)
}

type zeroNilReader int

func (z *zeroNilReader) Read([]byte) (int, error) {
	*z++
	return 0, nil
}

func TestSpotlight_Remediations(t *testing.T) {
	// P1-45: %q and %t printf verbs must normalize cleanly without eating following text.
	tmpl, segs := NormalizeTemplate("unknown %q ok=%t 50% target")
	if tmpl != "unknown <*> ok=<*> 50% target" {
		t.Errorf("NormalizeTemplate = %q, want %q", tmpl, "unknown <*> ok=<*> 50% target")
	}
	if len(segs) != 3 || segs[0] != "unknown " || segs[1] != " ok=" || segs[2] != " 50% target" {
		t.Errorf("segs = %q", segs)
	}

	// P1-44 + P1-46 + P2-43:
	// - clientid=sk-... must not match tid=
	// - ANSI/control bytes and secrets in tid= must be sanitized
	// - 1-byte punctuation anchors must not match arbitrary lines
	// - INFO line with Fatal anchor hint must not escalate to FATAL
	// - err=nil must not escalate INFO to ERROR
	// - first hit must have HitCount=1 and Steps[0].Count=1
	a1, _ := buildAnchor("a.go", 1, "", "log.Fatal", "%s: %s", SevFatal, nil)
	a2, _ := buildAnchor("a.go", 2, "", "log.Fatal", "request completed: %s", SevFatal, nil)
	anchors := []Anchor{a1, a2}
	logLines := strings.Join([]string{
		"2026-12-29T10:00:00Z [clientid=sk-ant-api03-secretvalue1234567890abcdef] INFO request completed: ok err=nil",
		"2026-12-29T10:00:01Z [tid=\x1b[31mworker-9\x1b[0m] INFO request completed: done",
	}, "\n") + "\n"
	res, err := DemuxLog(strings.NewReader(logLines), anchors)
	if err != nil {
		t.Fatalf("DemuxLog: %v", err)
	}
	if len(res.Cards) != 2 {
		t.Fatalf("got %d cards, want 2: %+v", len(res.Cards), res.Cards)
	}
	for _, c := range res.Cards {
		if c.Severity != SevInfo {
			t.Errorf("card %q escalated severity to %s, want INFO", c.ThreadID, c.Severity)
		}
		if strings.Contains(c.ThreadID, "sk-ant-") || strings.Contains(c.ThreadID, "\x1b") {
			t.Errorf("ThreadID leaked secret or ANSI escape: %q", c.ThreadID)
		}
		if c.HitCount != 1 || len(c.Steps) != 1 || c.Steps[0].Count != 1 {
			t.Errorf("first hit double-counted: hit=%d steps=%+v", c.HitCount, c.Steps)
		}
	}

	// P2-43: (0, nil) reader must return io.ErrNoProgress rather than spinning.
	var zr zeroNilReader
	if _, err := DemuxLog(&zr, anchors); err != io.ErrNoProgress {
		t.Errorf("zero-read DemuxLog err = %v, want io.ErrNoProgress", err)
	}

	// Pass 2 spotlight P2s:
	// 1. ERROR: nil pointer dereference & ERROR: null object must stay SevError (not nil-field SevUnknown).
	// 2. Anchor indices > 65535 must not wrap uint16 to index 0.
	// 3. Raw ANSI/OSC terminal escape bytes in anchor template/file must be stripped in cards & CLI output.
	if got := detectSeverity([]byte("2026-12-29 ERROR: nil pointer dereference")); got != SevError {
		t.Errorf("ERROR: nil pointer severity = %s, want ERROR", got)
	}
	if got := detectSeverity([]byte("2026-12-29 ERROR: null reference in worker")); got != SevError {
		t.Errorf("ERROR: null reference severity = %s, want ERROR", got)
	}
	many := make([]Anchor, 65540)
	for i := range many {
		many[i], _ = buildAnchor("noise.go", i+1, "", "slog.Debug", "noise debug entry", SevDebug, nil)
	}
	target, _ := buildAnchor("high\x1b]0;title\x07.go", 99, "", "slog.Error", "\x1b[31mpayment timeout\x1b[0m for %s", SevError, nil)
	many[65539] = target
	resHigh, err := DemuxLog(strings.NewReader("2026-12-29 [tid=w1] ERROR \x1b[31mpayment timeout\x1b[0m for ord-7\n"), many)
	if err != nil {
		t.Fatalf("DemuxLog >65k anchors: %v", err)
	}
	if len(resHigh.Cards) != 1 || resHigh.Cards[0].RootAnchorID != target.ID {
		t.Fatalf("anchor >65535 wrapped or missed: %+v (want %s)", resHigh.Cards, target.ID)
	}
	c := resHigh.Cards[0]
	var out bytes.Buffer
	if err := FormatFlowCards(&out, resHigh); err != nil {
		t.Fatalf("FormatFlowCards: %v", err)
	}
	if strings.ContainsAny(c.Summary+c.RootFile+c.Steps[0].Template+out.String(), "\x1b\x07") {
		t.Errorf("raw terminal escape leaked from anchor text: card=%+v out=%q", c, out.String())
	}

	// Pass 5 regressions (R4-1..5, R4-9):
	// R4-1: requestid=abc123 tid=w7 must capture w7 (not abc123).
	// R4-2: SGR \x1b[1;31mworker-1 must keep worker-1 cleanly without splitting on ';'.
	// R4-3: severity-ranked 512 anchor cap keeps FATAL/ERROR anchors when >512 INFO anchors precede them,
	//       and FormatFlowCards surfaces AnchorsDropped.
	// R4-4: INFO ... err=nil stays INFO (not SevError).
	// R4-5: ANSI-split secret in sample/tid is sanitized before Redact so secret is redacted.
	// R4-9: \xc2\x07\x9b invalid UTF-8 bytes + BEL must not coalesce into \xc2\x9b (C1 CSI).
	ranked := make([]Anchor, 515)
	for i := 0; i < 512; i++ {
		ranked[i], _ = buildAnchor("info.go", i+1, "", "slog.Info", fmt.Sprintf("ordinary info entry %04d", i), SevInfo, nil)
	}
	errAnch, _ := buildAnchor("err.go", 42, "", "slog.Error", "critical downstream failure on %s", SevError, nil)
	ranked[512] = errAnch
	ranked[513], _ = buildAnchor("info2.go", 1, "", "slog.Info", "extra trailing info alpha", SevInfo, nil)
	ranked[514], _ = buildAnchor("info3.go", 2, "", "slog.Info", "extra trailing info beta", SevInfo, nil)
	p5Logs := strings.Join([]string{
		"2026-12-29T10:00:00Z [requestid=abc123 tid=\x1b[1;31mworker-1\x1b[0m] INFO ordinary info entry 0000 err=nil",
		"2026-12-29T10:00:01Z [tid=w7] ERROR critical downstream failure on shard-9 token=sk-ant-api03-secret\x1b[0mvalue1234567890abcdef",
		"2026-12-29T10:00:02Z [tid=\x1b[1;31mw8\x1b[0m] INFO ordinary info entry 0001 err=nil",
	}, "\n") + "\n"
	p5Res, err := DemuxLog(strings.NewReader(p5Logs), ranked)
	if err != nil {
		t.Fatalf("DemuxLog Pass 5: %v", err)
	}
	if p5Res.Stats.AnchorsDropped != 3 {
		t.Errorf("AnchorsDropped = %d, want 3", p5Res.Stats.AnchorsDropped)
	}
	var foundErr, foundWorker1, foundW8 bool
	for _, card := range p5Res.Cards {
		if card.RootAnchorID == errAnch.ID && card.ThreadID == "w7" {
			foundErr = true
			if strings.Contains(card.SampleLine, "secretvalue1234567890abcdef") {
				t.Errorf("R4-5 ANSI-split secret leaked: %q", card.SampleLine)
			}
		}
		if card.ThreadID == "worker-1" {
			foundWorker1 = true
			if card.Severity != SevInfo {
				t.Errorf("R4-4 err=nil escalated INFO card to %s", card.Severity)
			}
		}
		if card.ThreadID == "w8" {
			foundW8 = true
			if card.Severity != SevInfo {
				t.Errorf("R4-4 err=nil escalated INFO card to %s", card.Severity)
			}
		}
		if card.ThreadID == "abc123" || card.ThreadID == "" {
			t.Errorf("R4-1/R4-2 bad ThreadID %q", card.ThreadID)
		}
	}
	if !foundErr {
		t.Errorf("R4-3 ERROR anchor after 512 INFO anchors was dropped: %+v", p5Res.Cards)
	}
	if !foundWorker1 || !foundW8 {
		t.Errorf("R4-1/R4-2 SGR thread workers missing from cards (worker1=%v w8=%v): %+v", foundWorker1, foundW8, p5Res.Cards)
	}
	var cliOut bytes.Buffer
	if err := FormatFlowCards(&cliOut, p5Res); err != nil {
		t.Fatalf("FormatFlowCards: %v", err)
	}
	if !strings.Contains(cliOut.String(), "3 anchors dropped") {
		t.Errorf("R4-3 FormatFlowCards hid AnchorsDropped: %q", cliOut.String())
	}
	san := sanitizeTerminal("ok-\xc2\x07\x9b31m-done")
	if strings.Contains(san, "\xc2\x9b") || strings.ContainsAny(san, "\xc2\x9b\x07") {
		t.Errorf("R4-9 sanitizeTerminal joined invalid UTF-8 into C1 CSI: %q", []byte(san))
	}
}
