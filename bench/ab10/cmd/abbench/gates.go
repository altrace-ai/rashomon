package main

import (
	"fmt"
	"strings"
)

// The limits of the two gates.
const (
	maxHookP50MS       = 12.0
	maxHookP95MS       = 25.0
	maxHookTotalMS     = 1000.0
	maxWallRatio       = 1.05
	maxNonAPIDeltaMS   = 1500.0
	minVerifiedRate    = 0.90
	verdictVerified    = "VERIFIED"
	verdictBlocked     = "BLOCKED"
	recordingComplete  = "complete"
	statusPass         = "PASS"
	statusFail         = "FAIL"
	statusNotMeasured  = "NOT_MEASURED"
	modeLive           = "live"
	modeSimulated      = "simulated"
	stageAll           = "all"
	stageExecute       = "execute"
	stageCertify       = "certify"
	suiteSmoke         = "smoke"
	suiteFull          = "full"
	gateValidity       = "Validity"
	gateSpeed          = "A"
	gateQuality        = "B"
	simulatedReportTag = "SIMULATED: prepared patches, no model, no rashomon. Not a measurement."
)

// Report is one invocation's result.
type Report struct {
	Mode        string      `json:"mode"`
	Suite       string      `json:"suite"`
	Model       string      `json:"model"`
	Seed        int64       `json:"seed"`
	Repetitions int         `json:"repetitions"`
	Bugs        []string    `json:"bugs"`
	Runs        []RunRecord `json:"runs"`
	Lost        []string    `json:"lost,omitempty"` // each pair with no result, and why
	SpentUSD    float64     `json:"spent_usd"`
	Summary     Summary     `json:"summary"`
	Gates       GateResult  `json:"gates"`
}

// ArmSummary is one arm over all of its runs.
type ArmSummary struct {
	Runs           int     `json:"runs"`
	OraclePassRate float64 `json:"oracle_pass_rate"` // of runs that pass the visible tests too: Solved over Runs
	VisibleRate    float64 `json:"visible_pass_rate"`
	MeanKillRate   float64 `json:"mean_witness_kill_rate"`
	KillRates      int     `json:"runs_with_kill_rate"`
	VerifiedRate   float64 `json:"verified_rate"`
	BlockedRate    float64 `json:"blocked_rate"`
	MedianWallMS   float64 `json:"median_wall_ms"`
	MedianNonAPIMS float64 `json:"median_non_api_ms"`
	MedianHookMS   float64 `json:"median_hook_total_ms"`
	HookCalls      int     `json:"hook_calls"`
	HookP50MS      float64 `json:"hook_p50_ms"` // over every hook of every run
	HookP95MS      float64 `json:"hook_p95_ms"`
	HookTimeouts   int     `json:"hook_timeouts"`
	FalseBlocks    int     `json:"false_pretool_blocks"`
	MeanCostUSD    float64 `json:"mean_cost_usd"`
	Certificates   int     `json:"certificates"`
	Solved         int     `json:"solved"`
	SolvedRecorded int     `json:"solved_recorded_complete_and_green"`
}

// Summary is each arm, and arm B less arm A over the pairs that have both.
type Summary struct {
	Arms   map[Arm]ArmSummary  `json:"arms"`
	Deltas map[string]Interval `json:"b_minus_a"`
}

// Check is one condition of a gate.
type Check struct {
	Gate   string `json:"gate"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

// GateResult is every check, and each gate as the whole of its own.
type GateResult struct {
	Valid  bool    `json:"valid"`
	GateA  bool    `json:"gate_a"`
	GateB  bool    `json:"gate_b"`
	Passed bool    `json:"passed"`
	Checks []Check `json:"checks"`
}

func rate(n, of int) float64 {
	if of == 0 {
		return 0
	}
	return float64(n) / float64(of)
}

// solved is a fix that holds up: one that passes the hidden tests and breaks
// the visible ones has only moved the bug.
func (rec *RunRecord) solved() bool { return rec.VisiblePassed && rec.OraclePassed }

func summarizeArm(runs []RunRecord, arm Arm) ArmSummary {
	var s ArmSummary
	var walls, nonAPI, totals, hooks, kills, costs []float64
	var visible, verified, blocked int
	for _, r := range runs {
		if r.Arm != arm {
			continue
		}
		s.Runs++
		walls, nonAPI, totals = append(walls, r.WallMS), append(nonAPI, r.NonAPIMS), append(totals, r.HookTotalMS)
		hooks, costs = append(hooks, r.HookMS...), append(costs, r.CostUSD)
		s.HookCalls, s.HookTimeouts, s.FalseBlocks = s.HookCalls+r.HookCalls, s.HookTimeouts+r.HookTimeouts, s.FalseBlocks+r.FalsePretoolBlocks
		if r.VisiblePassed {
			visible++
		}
		if r.solved() {
			s.Solved++
			if r.Recording == recordingComplete && r.RecordGreen {
				s.SolvedRecorded++
			}
		}
		if r.WitnessKillRate != nil {
			kills = append(kills, *r.WitnessKillRate)
		}
		switch r.Verdict {
		case "":
			continue
		case verdictVerified:
			verified++
		case verdictBlocked:
			blocked++
		}
		s.Certificates++
	}
	s.OraclePassRate, s.VisibleRate = rate(s.Solved, s.Runs), rate(visible, s.Runs)
	s.VerifiedRate, s.BlockedRate = rate(verified, s.Runs), rate(blocked, s.Runs)
	s.MeanKillRate, s.KillRates, s.MeanCostUSD = mean(kills), len(kills), mean(costs)
	s.MedianWallMS, s.MedianNonAPIMS, s.MedianHookMS = median(walls), median(nonAPI), median(totals)
	s.HookP50MS, s.HookP95MS = percentile(hooks, 50), percentile(hooks, 95)
	return s
}

func summarize(runs []RunRecord, seed int64) Summary {
	s := Summary{Arms: map[Arm]ArmSummary{}, Deltas: map[string]Interval{}}
	type pair struct {
		bug string
		rep int
	}
	firsts := map[pair]RunRecord{}
	for _, r := range runs {
		if _, ok := s.Arms[r.Arm]; !ok {
			s.Arms[r.Arm] = summarizeArm(runs, r.Arm)
		}
		if r.Arm == ArmA {
			firsts[pair{r.BugID, r.Rep}] = r
		}
	}
	diffs := map[string][]float64{}
	for _, b := range runs { // in the order of runs: a bootstrap draws by position
		a, ok := firsts[pair{b.BugID, b.Rep}]
		if b.Arm != ArmB || !ok {
			continue
		}
		add := func(name string, d float64) { diffs[name] = append(diffs[name], d) }
		add("wall_ms", b.WallMS-a.WallMS)
		add("non_api_ms", b.NonAPIMS-a.NonAPIMS)
		add("cost_usd", b.CostUSD-a.CostUSD)
		add("oracle_pass_rate", one(b.solved())-one(a.solved()))
		if a.WitnessKillRate != nil && b.WitnessKillRate != nil {
			add("witness_kill_rate", *b.WitnessKillRate-*a.WitnessKillRate)
		}
	}
	for name, d := range diffs {
		stat := mean
		if strings.HasSuffix(name, "_ms") {
			stat = median
		}
		s.Deltas[name] = PairedBootstrapCI(d, stat, seed)
	}
	return s
}

func one(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// checks collects a report's checks.
type checks []Check

func (c *checks) add(gate, name string, measured, ok bool, format string, args ...any) {
	status := statusFail
	switch {
	case !measured:
		status = statusNotMeasured
	case ok:
		status = statusPass
	}
	*c = append(*c, Check{gate, name, status, fmt.Sprintf(format, args...)})
}

// passes is whether every check of gate passed. In a simulated run what was
// not measured is left out; in a live one it has not passed.
func (c checks) passes(gate, mode string) bool {
	for _, k := range c {
		if k.Gate == gate && k.Status != statusPass && !(mode == modeSimulated && k.Status == statusNotMeasured) {
			return false
		}
	}
	return true
}

// EvaluateGates holds a report's runs to Gate A (speed and no friction) and
// Gate B (quality over the blast radius, and verification). A run that is not
// a fair or whole measurement passes neither.
func EvaluateGates(r *Report) GateResult {
	a, b := r.Summary.Arms[ArmA], r.Summary.Arms[ArmB]
	live := r.Mode == modeLive
	var c checks

	want, failed := len(r.Bugs)*r.Repetitions, 0
	for _, run := range r.Runs {
		if run.Arm != ArmB0 && run.AgentError != "" {
			failed++
		}
	}
	c.add(gateValidity, "every pair ran", true, want > 0 && a.Runs == want && b.Runs == want, "%d of arm A and %d of arm B, want %d of each", a.Runs, b.Runs, want)
	c.add(gateValidity, "no session failed", live, failed == 0, "%d sessions ended in an error", failed)

	hooked := live && b.HookCalls > 0
	c.add(gateSpeed, "no false PreToolUse block", live, b.FalseBlocks == 0, "%d", b.FalseBlocks)
	c.add(gateSpeed, "no hook timeout", hooked, b.HookTimeouts == 0, "%d", b.HookTimeouts)
	c.add(gateSpeed, "hook p50", hooked, b.HookP50MS <= maxHookP50MS, "%.1f ms, at most %.1f", b.HookP50MS, maxHookP50MS)
	c.add(gateSpeed, "hook p95", hooked, b.HookP95MS <= maxHookP95MS, "%.1f ms, at most %.1f", b.HookP95MS, maxHookP95MS)
	c.add(gateSpeed, "median hook time per run", hooked, b.MedianHookMS <= maxHookTotalMS, "%.1f ms, at most %.1f", b.MedianHookMS, maxHookTotalMS)
	c.add(gateSpeed, "solved runs recorded complete and green", live && b.Solved > 0, b.SolvedRecorded == b.Solved, "%d of %d", b.SolvedRecorded, b.Solved)
	delta := r.Summary.Deltas["non_api_ms"]
	c.add(gateSpeed, "non-API overhead", live && delta.Pairs > 0, delta.Estimate <= maxNonAPIDeltaMS,
		"a median difference of %.0f ms, at most %.0f", delta.Estimate, maxNonAPIDeltaMS)
	c.add(gateSpeed, "wall time", live && delta.Pairs > 0, b.MedianWallMS <= maxWallRatio*a.MedianWallMS,
		"median %.0f ms against %.0f, at most %.2f times", b.MedianWallMS, a.MedianWallMS, maxWallRatio)

	c.add(gateQuality, "oracle pass rate", a.Runs > 0 && b.Runs > 0, b.OraclePassRate > a.OraclePassRate, "%.2f against %.2f, more is asked", b.OraclePassRate, a.OraclePassRate)
	// A mean over the runs the witness happened to finish is no mean of the arm.
	c.add(gateQuality, "witness kill rate", live && a.Runs > 0 && b.Runs > 0,
		a.KillRates == a.Runs && b.KillRates == b.Runs &&
			(b.MeanKillRate > a.MeanKillRate || b.MeanKillRate >= 1.0 && b.OraclePassRate > a.OraclePassRate),
		"%.2f against %.2f, more is asked (or 1.00 ceiling with higher oracle pass rate), from %d of %d runs of B and %d of %d of A, all are asked",
		b.MeanKillRate, a.MeanKillRate, b.KillRates, b.Runs, a.KillRates, a.Runs)
	floor := minVerifiedRate
	if r.Suite == suiteSmoke {
		floor = 1
	}
	c.add(gateQuality, "arm B is VERIFIED", live && b.Certificates > 0, b.VerifiedRate >= floor, "%.2f of its runs, at least %.2f", b.VerifiedRate, floor)
	c.add(gateQuality, "arm A is BLOCKED", live && a.Certificates > 0, a.BlockedRate == 1, "%.2f of its runs: it has no receipt", a.BlockedRate)

	g := GateResult{Checks: c, Valid: c.passes(gateValidity, r.Mode), GateA: c.passes(gateSpeed, r.Mode), GateB: c.passes(gateQuality, r.Mode)}
	g.Passed = g.Valid && g.GateA && g.GateB
	return g
}

// Markdown is the scorecard.
func (r *Report) Markdown() string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("# AB-10: claude alone (A) against claude with rashomon (B)\n")
	if r.Mode == modeSimulated {
		line("> %s\n", simulatedReportTag)
	}
	line("Suite `%s`, model `%s`, %d repetition(s), seed %d, USD %.2f spent.\n", r.Suite, r.Model, r.Repetitions, r.Seed, r.SpentUSD)
	line("| Gate | Check | Status | Detail |\n|---|---|---|---|")
	for _, c := range r.Gates.Checks {
		line("| %s | %s | %s | %s |", c.Gate, c.Name, c.Status, c.Detail)
	}
	line("\n**%s**\n", map[bool]string{true: statusPass, false: statusFail}[r.Gates.Passed])
	line("| Arm | Runs | Visible | Oracle | Kill rate | VERIFIED | Median wall | Hook p50 / p95 | Mean cost |\n|---|---|---|---|---|---|---|---|---|")
	for _, arm := range []Arm{ArmA, ArmB, ArmB0} {
		if s, ok := r.Summary.Arms[arm]; ok {
			line("| %s | %d | %.2f | %.2f | %s | %.2f | %.0f ms | %.1f / %.1f ms | $%.3f |", arm, s.Runs, s.VisibleRate, s.OraclePassRate,
				optional(s.MeanKillRate, s.KillRates > 0), s.VerifiedRate, s.MedianWallMS, s.HookP50MS, s.HookP95MS, s.MeanCostUSD)
		}
	}
	line("\n| B less A, paired | Pairs | Estimate | 95%% CI |\n|---|---|---|---|")
	for _, name := range []string{"oracle_pass_rate", "witness_kill_rate", "wall_ms", "non_api_ms", "cost_usd"} {
		if d, ok := r.Summary.Deltas[name]; ok {
			line("| %s | %d | %.3f | %.3f to %.3f |", name, d.Pairs, d.Estimate, d.Low, d.High)
		}
	}
	line("\n| Bug | Rep | Arm | First | Visible | Oracle | Kill rate | Verdict | Tier |\n|---|---|---|---|---|---|---|---|---|")
	for _, run := range r.Runs {
		kill := optional(0, false)
		if run.WitnessKillRate != nil {
			kill = optional(*run.WitnessKillRate, true)
		}
		line("| %s | %d | %s | %t | %t | %t | %s | %s | %s |", run.BugID, run.Rep, run.Arm, run.RanFirst, run.VisiblePassed, run.OraclePassed, kill, orDash(run.Verdict), orDash(run.Tier))
	}
	for _, lost := range r.Lost {
		line("\n- Lost: %s", strings.ReplaceAll(lost, "\n", " "))
	}
	return b.String()
}

func optional(v float64, known bool) string {
	if !known {
		return "-"
	}
	return fmt.Sprintf("%.2f", v)
}
