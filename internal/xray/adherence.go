package xray

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/recap"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

const maxXrayLogBytes = 4 << 20

// NoteTelemetry summarizes closed-loop AutoSteer adherence and prevented
// round-trips across sessions when a local Rashomon store exists.
type NoteTelemetry struct {
	Measured           bool `json:"measured"`
	Delivered          int  `json:"delivered"`
	Adhered            int  `json:"adhered"`
	Ignored            int  `json:"ignored"`
	AdherenceScore     int  `json:"adherenceScore"` // -1 when Adhered+Ignored == 0
	SilenceRatePct     int  `json:"silenceRatePct"`
	WitnessedPrevented int  `json:"witnessedPrevented"`
	HoldoutPrevented   *int `json:"holdoutPrevented,omitempty"`
}

var xrayRecKeysOnce struct {
	sync.Once
	decl  *jsonscan.KeySet
	shape *jsonscan.KeySet
	steer *jsonscan.KeySet
}

func xrayDeclKeys() *jsonscan.KeySet {
	xrayRecKeysOnce.Do(func() {
		xrayRecKeysOnce.decl = jsonscan.NewKeySet("type", "seq", "tool_use_id", "tool_name", "prompt_id", "outcome", "backgrounded", "shape")
		xrayRecKeysOnce.shape = jsonscan.NewKeySet("runner_kind")
		xrayRecKeysOnce.steer = jsonscan.NewKeySet("state", "suppressed_by", "pattern", "after_seq")
	})
	return xrayRecKeysOnce.decl
}

func xrayShapeKeys() *jsonscan.KeySet {
	xrayDeclKeys()
	return xrayRecKeysOnce.shape
}

func xraySteerKeys() *jsonscan.KeySet {
	xrayDeclKeys()
	return xrayRecKeysOnce.steer
}

// MeasureNoteTelemetry joins discovered sessions against existing storeRoot
// runs read-only. Returns AdherenceScore: -1 and Measured: false on Day-0.
func MeasureNoteTelemetry(ss []Session, storeRoot string) NoteTelemetry {
	out := NoteTelemetry{AdherenceScore: -1}
	if storeRoot == "" {
		return out
	}
	runsDir := filepath.Join(storeRoot, store.DirRuns)
	ents, err := os.ReadDir(runsDir)
	if err != nil {
		return out
	}
	var steerTaus, holdTaus []int
	totalCalls := 0
	for _, e := range ents {
		if !e.IsDir() || !sessionMatches(ss, e.Name()) {
			continue
		}
		runDir := filepath.Join(runsDir, e.Name())
		steerRaw, err := regfile.ReadCapped(filepath.Join(runDir, store.FileSteer), maxXrayLogBytes)
		if err != nil {
			continue
		}
		steerLines := splitNonEmptyLines(steerRaw)
		run := readMinimalRun(filepath.Join(runDir, store.FileRecords))
		totalCalls += len(run.Declarations)
		tel := recap.TelemetryOf(run, verify.StopView{}, steerLines, nil)
		out.Measured = true
		out.Delivered += tel.Delivered
		out.Adhered += tel.Adhered
		out.Ignored += tel.Ignored
		out.WitnessedPrevented += tel.PreventedCalls
		collectTauSamples(steerLines, run, &steerTaus, &holdTaus)
	}
	if out.Adhered+out.Ignored > 0 {
		out.AdherenceScore = (out.Adhered * 100) / (out.Adhered + out.Ignored)
	}
	if totalCalls > 0 {
		injected := min(out.Delivered, totalCalls)
		out.SilenceRatePct = ((totalCalls - injected) * 100) / totalCalls
	}
	if len(steerTaus) >= 5 && len(holdTaus) >= 5 {
		delta := computeHoldoutDelta(steerTaus, holdTaus)
		out.HoldoutPrevented = &delta
	}
	return out
}

func sessionMatches(ss []Session, dirName string) bool {
	if len(ss) == 0 || dirName == "" {
		return false
	}
	for i := range ss {
		id := strings.TrimSuffix(filepath.Base(ss[i].Path), filepath.Ext(ss[i].Path))
		if id != "" && (id == dirName || strings.HasPrefix(id, dirName) || strings.HasPrefix(dirName, id)) {
			return true
		}
	}
	return false
}

func splitNonEmptyLines(raw []byte) [][]byte {
	var out [][]byte
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		if line = bytes.TrimSpace(line); len(line) > 0 {
			out = append(out, line)
		}
	}
	return out
}

func readMinimalRun(path string) *store.Run {
	run := &store.Run{}
	raw, err := regfile.ReadCapped(path, maxXrayLogBytes)
	if err != nil {
		return run
	}
	for _, line := range splitNonEmptyLines(raw) {
		var sp [8]jsonscan.Span
		if jsonscan.Top(line, xrayDeclKeys(), sp[:]) != nil || sp[0].Kind != jsonscan.String {
			continue
		}
		typ, _ := jsonscan.DecodeString(line, sp[0])
		switch typ {
		case store.TypeDeclaration:
			seq := parseIntSpan(line, sp[1])
			uid, _ := jsonscan.DecodeString(line, sp[2])
			tool, _ := jsonscan.DecodeString(line, sp[3])
			var pid *string
			if sp[4].Kind == jsonscan.String {
				v, _ := jsonscan.DecodeString(line, sp[4])
				pid = &v
			}
			d := store.Declaration{Seq: seq, ToolUseID: uid, ToolName: tool, PromptID: pid}
			if sp[7].Kind == jsonscan.Object {
				var sh [1]jsonscan.Span
				if jsonscan.Field(line, sp[7], xrayShapeKeys(), sh[:]) == nil && sh[0].Kind == jsonscan.String {
					rk, _ := jsonscan.DecodeString(line, sh[0])
					d.Shape.RunnerKind = &rk
				}
			}
			run.Declarations = append(run.Declarations, d)
		case store.TypeExecution:
			uid, _ := jsonscan.DecodeString(line, sp[2])
			outc, _ := jsonscan.DecodeString(line, sp[5])
			bg := sp[6].Kind == jsonscan.True
			run.Executions = append(run.Executions, store.Execution{ToolUseID: uid, Outcome: outc, Backgrounded: bg})
		}
	}
	return run
}

func parseIntSpan(raw []byte, s jsonscan.Span) int64 {
	if s.Kind != jsonscan.Number {
		return 0
	}
	v, _ := strconv.ParseInt(string(s.Raw(raw)), 10, 64)
	return v
}

func collectTauSamples(lines [][]byte, run *store.Run, steerTaus, holdTaus *[]int) {
	execOK := map[string]bool{}
	for i := range run.Executions {
		if run.Executions[i].Outcome == store.ExecOK {
			execOK[run.Executions[i].ToolUseID] = true
		}
	}
	for _, raw := range lines {
		var sp [4]jsonscan.Span
		if jsonscan.Top(raw, xraySteerKeys(), sp[:]) != nil {
			continue
		}
		state, _ := jsonscan.DecodeString(raw, sp[0])
		supp, _ := jsonscan.DecodeString(raw, sp[1])
		after := parseIntSpan(raw, sp[3])
		tau := callsUntilOK(run, execOK, after)
		if state == "delivered" {
			*steerTaus = append(*steerTaus, tau)
		} else if supp == "holdout" || supp == "arm_off" {
			*holdTaus = append(*holdTaus, tau)
		}
	}
}

func callsUntilOK(run *store.Run, execOK map[string]bool, afterSeq int64) int {
	n := 0
	for i := range run.Declarations {
		d := &run.Declarations[i]
		if d.Seq <= afterSeq {
			continue
		}
		n++
		if n >= 25 || (execOK[d.ToolUseID] && d.Shape.RunnerKind != nil) {
			return n
		}
	}
	return min(n, 25)
}

func computeHoldoutDelta(steerTaus, holdTaus []int) int {
	sumS, sumH := 0, 0
	for _, v := range steerTaus {
		sumS += v
	}
	for _, v := range holdTaus {
		sumH += v
	}
	meanS := float64(sumS) / float64(len(steerTaus))
	meanH := float64(sumH) / float64(len(holdTaus))
	if meanH <= meanS {
		return 0
	}
	return int(float64(len(steerTaus)) * (meanH - meanS))
}
