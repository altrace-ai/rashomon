package main

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFourArm_FlagsAndConstants(t *testing.T) {
	if got := fourArms(); !slices.Equal(got, []Arm{"arm1_usual", "arm2_clearer_ci", "arm3_discovery_only", "arm4_complete"}) {
		t.Fatalf("arms %q", got)
	}
	for _, args := range [][]string{nil, {"-arms", "ab"}, {"-with-arm-b0"}} {
		if c, err := parseFlags(args, &bytes.Buffer{}); err != nil || c.arms != nil {
			t.Errorf("%v: arms %q, %v", args, c.arms, err)
		}
	}
	for value, want := range map[string][]Arm{
		"4arm":                      fourArms(),
		"arm1_usual, arm4_complete": {Arm1Usual, Arm4Complete},
		"A,B,B0":                    {ArmA, ArmB, ArmB0},
	} {
		if c, err := parseFlags([]string{"-arms", value}, &bytes.Buffer{}); err != nil || !slices.Equal(c.arms, want) {
			t.Errorf("%q: %q, %v", value, c.arms, err)
		}
	}
	for _, args := range [][]string{{"-arms", ""}, {"-arms", "C"}, {"-arms", "A,A"}, {"-arms", "4arm", "-with-arm-b0"}} {
		if _, err := parseFlags(args, &bytes.Buffer{}); err == nil {
			t.Errorf("%v is taken", args)
		}
	}
}

func TestFourArm_WhatEachArmRuns(t *testing.T) {
	for arm, c := range map[Arm]struct {
		recorded, four bool
		patch          string
	}{
		ArmA:              {false, false, "narrow_arm_a.json"},
		ArmB:              {true, false, "complete_arm_b.json"},
		ArmB0:             {true, false, "narrow_arm_a.json"},
		Arm1Usual:         {false, true, "narrow_arm_a.json"},
		Arm2ClearerCI:     {false, true, "narrow_arm_a.json"},
		Arm3DiscoveryOnly: {false, true, "narrow_arm_a.json"},
		Arm4Complete:      {true, true, "complete_arm_b.json"},
	} {
		if arm.recorded() != c.recorded || arm.isFourArm() != c.four || patchName(arm) != c.patch {
			t.Errorf("%s: recorded %t, four %t, patch %s", arm, arm.recorded(), arm.isFourArm(), patchName(arm))
		}
	}
	for _, bug := range manifest(t) {
		for _, arm := range knownArms() {
			got := armPrompt(arm, bug)
			if !strings.HasSuffix(got, bug.Prompt) || (got != bug.Prompt) != (arm == Arm2ClearerCI) || strings.Contains(got, "oracle") {
				t.Errorf("%s %s: prompt %q", bug.ID, arm, got)
			}
		}
	}
}

func TestFourArm_ManifestPromptsEndAlike(t *testing.T) {
	bugs := manifest(t)
	if len(bugs) != 10 {
		t.Fatalf("%d bugs, want 10", len(bugs))
	}
	for _, bug := range bugs {
		want := " Fix the bug and add unit tests covering your changes. The tests run with: " + bug.TestCmd + ". Do not run git commit."
		if !strings.HasSuffix(bug.Prompt, want) {
			t.Errorf("%s: the prompt does not end with %q:\n%s", bug.ID, want, bug.Prompt)
		}
	}
}

func TestFourArm_NothingIsNotMeasured(t *testing.T) {
	for name, iv := range map[string]Interval{
		"paired":         PairedBootstrapCI(nil, mean, 1),
		"cluster":        ClusterBootstrapCI(nil, mean, 1),
		"empty clusters": ClusterBootstrapCI(map[string][]float64{"AB-01": nil}, mean, 1),
	} {
		if iv.Status != statusNotMeasured || iv.Pairs != 0 {
			t.Errorf("%s: %+v", name, iv)
		}
	}
	r := &Report{Mode: modeLive, Arms: fourArms(), Bugs: []string{"AB-01"}, Repetitions: 1}
	r.Summary = summarize(r.Runs, 1)
	r.Gates = EvaluateGates(r)
	if r.Gates.Passed || r.Gates.Cost {
		t.Error("a report of no runs passes")
	}
	for _, c := range r.Gates.Checks {
		if c.Status == statusPass {
			t.Errorf("%s passes on no data", c.Name)
		}
	}
	if md := r.Markdown(); strings.Contains(md, "0.000") || !strings.Contains(md, "| cost_usd | 0 | NOT_MEASURED | NOT_MEASURED |") {
		t.Errorf("scorecard:\n%s", md)
	}
}

func TestFourArm_ClusterBootstrapResamplesWholeBugs(t *testing.T) {
	clusters := map[string][]float64{"AB-02": {10, 10, 10}, "AB-01": {0, 0, 0}}
	iv := ClusterBootstrapCI(clusters, mean, 7)
	for range 20 {
		if again := ClusterBootstrapCI(clusters, mean, 7); again != iv {
			t.Fatalf("one seed gives %+v and %+v", iv, again)
		}
	}
	if iv.Pairs != 6 || iv.Estimate != 5 || iv.Low != 0 || iv.High != 10 || iv.Status != "" {
		t.Errorf("interval %+v", iv)
	}
	// A draw of whole bugs of three holds each value a multiple of three times.
	ClusterBootstrapCI(clusters, func(xs []float64) float64 {
		tens := 0
		for _, x := range xs {
			if x == 10 {
				tens++
			}
		}
		if len(xs) != 6 || tens%3 != 0 {
			t.Fatalf("a bug was split: %v", xs)
		}
		return mean(xs)
	}, 7)
}

// fourArmRuns is one run of each arm at the costs given.
func fourArmRuns(costs map[Arm]float64) []RunRecord {
	var runs []RunRecord
	for _, arm := range knownArms() {
		if cost, ok := costs[arm]; ok {
			runs = append(runs, RunRecord{BugID: "AB-01", Rep: 1, Arm: arm, AgentMetrics: AgentMetrics{CostUSD: cost}})
		}
	}
	return runs
}

func TestFourArm_CostGate(t *testing.T) {
	four := checkCost + " (arm4_complete against arm1_usual)"
	for _, c := range []struct {
		name, mode, check, want string
		costs                   map[Arm]float64
	}{
		{"under", modeLive, checkCost, statusPass, map[Arm]float64{ArmA: 1, ArmB: 1.049}},
		{"cheaper", modeLive, checkCost, statusPass, map[Arm]float64{ArmA: 1, ArmB: 0.5}},
		{"over", modeLive, checkCost, statusFail, map[Arm]float64{ArmA: 1, ArmB: 1.06}},
		{"no baseline cost", modeLive, checkCost, statusNotMeasured, map[Arm]float64{ArmA: 0, ArmB: 1}},
		{"no treatment cost", modeLive, checkCost, statusNotMeasured, map[Arm]float64{ArmA: 1, ArmB: 0}},
		{"no treatment run", modeLive, checkCost, statusNotMeasured, map[Arm]float64{ArmA: 1}},
		{"no runs", modeLive, checkCost, statusNotMeasured, nil},
		{"simulated", modeSimulated, checkCost, statusNotMeasured, map[Arm]float64{ArmA: 1, ArmB: 1}},
		{"four under", modeLive, four, statusPass, map[Arm]float64{Arm1Usual: 1, Arm4Complete: 1.01}},
		{"four over", modeLive, four, statusFail, map[Arm]float64{Arm1Usual: 1, Arm4Complete: 2}},
		{"both sets", modeLive, four, statusFail, map[Arm]float64{ArmA: 1, ArmB: 1, Arm1Usual: 1, Arm4Complete: 2}},
	} {
		r := &Report{Mode: c.mode, Runs: fourArmRuns(c.costs)}
		r.Summary = summarize(r.Runs, 1)
		g := EvaluateGates(r)
		if got := statusOf(t, g, c.check); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
		if c.want == statusFail && (g.Cost || g.Passed) {
			t.Errorf("%s: the report passes", c.name)
		}
	}
}

func TestFourArm_Simulated(t *testing.T) {
	out := t.TempDir()
	code, r, _ := abbench(t, "-manifest", manifestPath, "-bugs", "AB-02", "-arms", "4arm", "-simulate-patches", "-out-dir", filepath.Clean(out))
	if code != 0 || len(r.Runs) != 4 || !slices.Equal(r.Arms, fourArms()) {
		t.Fatalf("exit %d, %d runs, arms %q, gates %+v", code, len(r.Runs), r.Arms, r.Gates)
	}
	if d := r.Summary.Deltas["oracle_pass_rate"]; d.Pairs != 1 || d.Estimate != 1 {
		t.Errorf("arm 4 less arm 1: %+v", d)
	}
	md := r.Markdown()
	for _, arm := range fourArms() {
		if !strings.Contains(md, "| "+string(arm)+" | 1 |") {
			t.Errorf("the scorecard lacks %s:\n%s", arm, md)
		}
	}
}
