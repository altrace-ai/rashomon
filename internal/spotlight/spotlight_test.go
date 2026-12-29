package spotlight

import (
	"bytes"
	"fmt"
	"io"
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
	if res.Stats.LinesProcessed != 152 || res.Stats.MatchedLines != 1 {
		t.Errorf("stats = %+v, want 152 lines, 1 matched", res.Stats)
	}
	if len(res.Cards) != 1 || res.Cards[0].ThreadID != "thr-149" {
		t.Errorf("cards = %+v, want thr-149", res.Cards)
	}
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
	anchors := []Anchor{
		buildAnchor("a.go", 1, "", "log.Fatal", "%s: %s", SevFatal, nil),
		buildAnchor("a.go", 2, "", "log.Fatal", "request completed: %s", SevFatal, nil),
	}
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
		many[i] = buildAnchor("noise.go", i+1, "", "slog.Debug", "noise debug entry", SevDebug, nil)
	}
	target := buildAnchor("high\x1b]0;title\x07.go", 99, "", "slog.Error", "\x1b[31mpayment timeout\x1b[0m for %s", SevError, nil)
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
}
