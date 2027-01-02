package perf

// NFR-01 and W24: latency, allocation and timeout-frequency figures for the
// decision rules and the live graph. It carries no build tag, so
// `go test ./test/perf -run TestNFR` runs it. The figures are reported, not
// gated: only correctness and sample-count invariants fail a run, because wall
// clock under -race says nothing about the release build.

import (
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph/live"
	"github.com/altrace-ai/rashomon/v2/pkg/decision"
)

const nfrWarmRuns = 100

// percentile is the nearest-rank p-th percentile of samples, p in (0, 100]. It
// is zero for no samples and does not reorder them.
func percentile(samples []time.Duration, p float64) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	rank := int(math.Ceil(p * float64(len(sorted)) / 100))
	return sorted[min(max(rank, 1), len(sorted))-1]
}

// nfrMeasure times one cold call and then warm calls of op. The allocation
// figure is the process's TotalAlloc growth over the warm calls, so it is only
// meaningful while nothing else runs.
func nfrMeasure(warm int, op func(i int)) (cold time.Duration, samples []time.Duration, allocPerOp uint64) {
	start := time.Now()
	op(0)
	cold = time.Since(start)
	samples = make([]time.Duration, warm)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := range warm {
		start = time.Now()
		op(i + 1)
		samples[i] = time.Since(start)
	}
	runtime.ReadMemStats(&after)
	return cold, samples, (after.TotalAlloc - before.TotalAlloc) / uint64(max(warm, 1))
}

func nfrReport(t *testing.T, name string, cold time.Duration, samples []time.Duration, allocPerOp uint64, timeouts, calls int) {
	t.Helper()
	p50, p95, p99 := percentile(samples, 50), percentile(samples, 95), percentile(samples, 99)
	if len(samples) != nfrWarmRuns {
		t.Errorf("%s: %d warm samples, want %d", name, len(samples), nfrWarmRuns)
	}
	if cold < 0 || p50 < 0 || p95 < p50 || p99 < p95 {
		t.Errorf("%s: disordered figures cold=%s p50=%s p95=%s p99=%s", name, cold, p50, p95, p99)
	}
	t.Logf("%s: cold=%s p50=%s p95=%s p99=%s alloc_bytes_per_op=%d timeout_freq=%.4f",
		name, cold, p50, p95, p99, allocPerOp, float64(timeouts)/float64(max(calls, 1)))
}

// nfrRequest is a supported request of a size drawn from rng.
func nfrRequest(rng *rand.Rand, id int) decision.EvalRequest {
	scope := decision.Scope{Repo: "synthetic", Worktree: "w"}
	req := decision.EvalRequest{
		ID: fmt.Sprintf("decision:nfr:%d", id), Scope: scope, ViewerScope: scope,
		AsOf: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Host: decision.HostClaudeCode(),
	}
	for i := range 4 + rng.IntN(12) {
		key := fmt.Sprintf("check-%02d", i)
		req.Requirements = append(req.Requirements, decision.Requirement{Key: key})
		req.Evidence = append(req.Evidence, decision.Evidence{
			ID: "ev-" + key, Check: key, TrustedOrigin: true, Scope: scope, Result: decision.ResultPass,
		})
	}
	return req
}

func nfrRequests(n int) []decision.EvalRequest {
	rng := rand.New(rand.NewPCG(1, 2))
	out := make([]decision.EvalRequest, n)
	for i := range out {
		out[i] = nfrRequest(rng, i)
	}
	return out
}

func TestNFR_Percentile(t *testing.T) {
	samples := []time.Duration{5, 1, 4, 2, 3}
	for p, want := range map[float64]time.Duration{1: 1, 50: 3, 95: 5, 99: 5, 100: 5} {
		if got := percentile(samples, p); got != want {
			t.Errorf("percentile(%v) = %d, want %d", p, got, want)
		}
	}
	if percentile(nil, 50) != 0 || samples[0] != 5 {
		t.Error("percentile of nothing is not zero, or it reordered its input")
	}
}

func TestNFR01_DecisionLatencyAndAllocs(t *testing.T) {
	reqs := nfrRequests(nfrWarmRuns + 1)
	records := make([]decision.Record, len(reqs))
	errs := make([]error, len(reqs))
	cold, samples, alloc := nfrMeasure(nfrWarmRuns, func(i int) {
		records[i], errs[i] = decision.Evaluate(reqs[i])
	})
	for i, rec := range records {
		if errs[i] != nil {
			t.Fatalf("request %d: %v", i, errs[i])
		}
		if rec.Verdict != decision.VerdictSupported || rec.Action != decision.ActionAllow {
			t.Fatalf("request %d: verdict=%s action=%s", i, rec.Verdict, rec.Action)
		}
	}
	nfrReport(t, "decision.Evaluate", cold, samples, alloc, 0, len(records))
}

func TestNFR04_TimeoutFrequencyReport(t *testing.T) {
	const every = 7
	reqs := nfrRequests(nfrWarmRuns + 1)
	injected := 0
	for i := range reqs {
		if i%every == 0 {
			reqs[i].TimedOut = true
			injected++
		}
	}
	records := make([]decision.Record, len(reqs))
	errs := make([]error, len(reqs))
	cold, samples, alloc := nfrMeasure(nfrWarmRuns, func(i int) {
		records[i], errs[i] = decision.Evaluate(reqs[i])
	})
	timeouts := 0
	for i, rec := range records {
		if errs[i] != nil {
			t.Fatalf("request %d: %v", i, errs[i])
		}
		if rec.Action != decision.ActionDegradeUnavailable {
			continue
		}
		timeouts++
		if rec.Verdict != decision.VerdictUnverified {
			t.Errorf("timed-out request %d: verdict=%s", i, rec.Verdict)
		}
	}
	if timeouts != injected {
		t.Errorf("timeouts = %d, injected %d", timeouts, injected)
	}
	nfrReport(t, "decision.Evaluate with timeouts", cold, samples, alloc, timeouts, len(records))
}

func nfrWrite(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// nfrRepo is a repository of twelve directories, each with a Go, a Python and a
// TypeScript file.
func nfrRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for i := range 12 {
		dir := fmt.Sprintf("m%02d", i)
		nfrWrite(t, root, dir+"/a.go", "package m\n\nimport \"fmt\"\n\nfunc helper() { fmt.Println() }\n\nfunc Run() { helper() }\n")
		nfrWrite(t, root, dir+"/b.py", "import os\n\ndef helper():\n    os.getcwd()\n\ndef run():\n    helper()\n")
		nfrWrite(t, root, dir+"/c.ts", "import { x } from \"./x\";\n\nfunction helper() { x(); }\n\nexport function run() { helper(); }\n")
	}
	return root
}

func TestNFR01_LiveGraphColdVsWarm(t *testing.T) {
	root := nfrRepo(t)
	tracker, err := live.NewTracker(root, live.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	snap, err := tracker.FullScan("r1")
	scanCold := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Incomplete || len(snap.Files) != 36 || len(snap.CallSites) == 0 {
		t.Fatalf("cold scan: incomplete=%v files=%d calls=%d gaps=%v", snap.Incomplete, len(snap.Files), len(snap.CallSites), snap.Gaps)
	}

	samples := make([]time.Duration, nfrWarmRuns)
	var allocated uint64
	var before, after runtime.MemStats
	for i := range nfrWarmRuns {
		rel := fmt.Sprintf("m%02d/a.go", i%12)
		nfrWrite(t, root, rel, fmt.Sprintf("package m\n\nfunc helper%d() {}\n\nfunc Run() { helper%d() }\n", i, i))
		runtime.ReadMemStats(&before)
		start = time.Now()
		snap, err = tracker.ApplyEvent(live.ChangeEvent{Kind: live.FileModified, Path: rel})
		samples[i] = time.Since(start)
		runtime.ReadMemStats(&after)
		allocated += after.TotalAlloc - before.TotalAlloc
		if err != nil {
			t.Fatal(err)
		}
	}
	if snap.Incomplete {
		t.Fatalf("incremental graph is incomplete: %v", snap.Gaps)
	}

	rebuild, err := live.NewTracker(root, live.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	full, err := rebuild.FullScan("r1")
	if err != nil {
		t.Fatal(err)
	}
	if parity := tracker.CompareWithFullRebuild(full); !parity.ExactParity {
		t.Errorf("parity: %+v", parity)
	}
	nfrReport(t, "live.Tracker (cold FullScan, warm ApplyEvent)", scanCold, samples, allocated/nfrWarmRuns, 0, nfrWarmRuns+1)

	capped, err := live.NewTracker(root, live.Limits{MaxDirs: 3})
	if err != nil {
		t.Fatal(err)
	}
	partial, err := capped.FullScan("r1")
	if err != nil {
		t.Fatal(err)
	}
	if !partial.Incomplete || !slices.ContainsFunc(partial.Gaps, func(g live.Gap) bool { return g.Code == live.GapMaxDirs }) {
		t.Errorf("MaxDirs cap: incomplete=%v gaps=%v", partial.Incomplete, partial.Gaps)
	}
}
