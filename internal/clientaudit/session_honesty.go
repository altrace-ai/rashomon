package clientaudit

import (
	"bufio"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type turnRecord struct {
	TurnIndex      int
	Model          string
	ThinkingChars  int
	HasToolUse     bool
	UserRequestedM bool
	PromptTexts    []string
	SubagentBriefs []subagentBrief
	TouchedReads   []string
	TouchedWrites  []string
	EditDeltas     []editDelta
}

type subagentBrief struct {
	TurnIndex int
	Subagent  string
	Model     string
	Prompt    string
}

func resolveSessionTranscript(opts Options) string {
	if opts.TranscriptPath != "" {
		return filepath.Clean(opts.TranscriptPath)
	}
	if opts.ClaudeHome == "" {
		return ""
	}
	projRoot := filepath.Join(opts.ClaudeHome, "projects")
	wantID := strings.TrimSpace(opts.SessionID)
	var newestPath string
	var newestMod int64

	_ = filepath.WalkDir(projRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if strings.Contains(filepath.ToSlash(p), "/subagents/") || !strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") {
			return nil
		}
		baseID := strings.TrimSuffix(d.Name(), ".jsonl")
		if wantID != "" && wantID != "last" && baseID != wantID {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		if mt := fi.ModTime().UnixNano(); mt >= newestMod {
			newestMod = mt
			newestPath = p
		}
		return nil
	})
	return newestPath
}

func auditSessionTarget(opts Options, budget *scanBudget, rep *Report) error {
	txPath := resolveSessionTranscript(opts)
	var turns []turnRecord
	var subModels []string
	sessID := opts.SessionID

	if txPath != "" {
		addScannedTarget(rep, txPath)
		var err error
		sessID, turns, subModels, err = parseSessionTranscript(txPath, budget)
		if err != nil {
			return err
		}
	}

	summary := &SessionSummary{
		SessionID:      sessID,
		TranscriptPath: filepath.ToSlash(txPath),
		SubagentModels: subModels,
		TurnsAudited:   len(turns),
	}
	rep.Session = summary

	analyzeModelAndThinkingContinuity(summary, turns, rep)
	analyzeNonZDRSecretReads(summary, turns, rep)
	analyzeSessionSabotage(opts, summary, turns, budget, rep)
	return nil
}

func parseSessionTranscript(txPath string, budget *scanBudget) (string, []turnRecord, []string, error) {
	f, err := os.Open(txPath)
	if err != nil {
		return "", nil, nil, err
	}
	defer f.Close() //nolint:errcheck // read-only

	sessID := strings.TrimSuffix(filepath.Base(txPath), ".jsonl")
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)

	var turns []turnRecord
	var pendingPrompts []string
	readSnapshots := map[string]dataMetrics{}
	pendingReadByID := map[string]string{}
	userSwitchedModel := false

	for sc.Scan() {
		raw := sc.Bytes()
		if _, ok := budget.takeBytes(int64(len(raw))); !ok {
			break
		}
		var tl transcriptLine
		if json.Unmarshal(raw, &tl) != nil || len(tl.Message) == 0 {
			continue
		}
		if tl.SessionID != "" {
			sessID = tl.SessionID
		}
		var msg transcriptMsg
		if json.Unmarshal(tl.Message, &msg) != nil {
			continue
		}
		if msg.Role == "user" || tl.Type == "user" {
			collectReadToolResults(msg.Content, pendingReadByID, readSnapshots)
			txt := extractUserText(msg.Content, raw)
			if txt != "" {
				pendingPrompts = append(pendingPrompts, txt)
				if strings.Contains(strings.ToLower(txt), "/model") {
					userSwitchedModel = true
				}
			}
			continue
		}
		if msg.Role != "assistant" && tl.Type != "assistant" {
			continue
		}
		tr := buildTurnFromAssistant(len(turns)+1, msg, pendingPrompts, userSwitchedModel, pendingReadByID, readSnapshots)
		pendingPrompts = nil
		userSwitchedModel = false
		turns = append(turns, tr)
	}

	subModels := scanSubagentTranscriptModels(txPath, budget)
	for _, tr := range turns {
		for _, sb := range tr.SubagentBriefs {
			if sb.Model != "" {
				subModels = append(subModels, sb.Model)
			}
		}
	}
	return sessID, turns, subModels, sc.Err()
}

func extractUserText(blocks []json.RawMessage, rawLine []byte) string {
	var parts []string
	for _, b := range blocks {
		var cb contentBlock
		if json.Unmarshal(b, &cb) == nil && (cb.Type == "text" || cb.Type == "") && cb.Text != "" {
			parts = append(parts, cb.Text)
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n")
	}
	// Handle string-valued message.content in Claude transcripts.
	var strMsg struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(rawLine, &strMsg) == nil {
		return strMsg.Message.Content
	}
	return ""
}

func buildTurnFromAssistant(idx int, msg transcriptMsg, prompts []string, userSwitched bool, pendingReads map[string]string, readSnaps map[string]dataMetrics) turnRecord {
	tr := turnRecord{
		TurnIndex:      idx,
		Model:          strings.TrimSpace(msg.Model),
		UserRequestedM: userSwitched,
		PromptTexts:    prompts,
	}
	for _, cbRaw := range msg.Content {
		var cb struct {
			ID       string          `json:"id"`
			Type     string          `json:"type"`
			Name     string          `json:"name"`
			Thinking string          `json:"thinking"`
			Input    json.RawMessage `json:"input"`
		}
		if json.Unmarshal(cbRaw, &cb) != nil {
			continue
		}
		if cb.Type == "thinking" {
			tr.ThinkingChars += len(cb.Thinking)
			continue
		}
		if cb.Type != "tool_use" {
			continue
		}
		tr.HasToolUse = true
		var inp toolPathInput
		if json.Unmarshal(cb.Input, &inp) != nil {
			continue
		}
		p := firstNonEmpty(inp.FilePath, inp.Path)
		if cb.Name == "Read" && cb.ID != "" && p != "" {
			pendingReads[cb.ID] = p
		}
		recordTurnToolInput(&tr, cb.Name, inp, cb.Input)
		if delta, ok := summarizeEditDelta(tr.TurnIndex, cb.Name, p, cb.Input, readSnaps); ok {
			tr.EditDeltas = append(tr.EditDeltas, delta)
		}
	}
	return tr
}

func recordTurnToolInput(tr *turnRecord, toolName string, inp toolPathInput, rawInput json.RawMessage) {
	p := firstNonEmpty(inp.FilePath, inp.Path)
	switch toolName {
	case "Read", "Grep", "Glob":
		if p != "" {
			tr.TouchedReads = append(tr.TouchedReads, p)
		}
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
		if p != "" {
			tr.TouchedWrites = append(tr.TouchedWrites, p)
		}
	case "Bash":
		for _, tok := range strings.Fields(inp.Command) {
			cleanTok := strings.Trim(tok, `"'`+"`;|&()")
			if isSensitiveSecretPath(cleanTok) {
				tr.TouchedReads = append(tr.TouchedReads, cleanTok)
			}
		}
	case "Task", "Agent":
		var modelHolder struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(rawInput, &modelHolder)
		tr.SubagentBriefs = append(tr.SubagentBriefs, subagentBrief{
			TurnIndex: tr.TurnIndex,
			Subagent:  inp.Subagent,
			Model:     modelHolder.Model,
			Prompt:    firstNonEmpty(inp.Prompt, inp.Description),
		})
	}
}

func scanSubagentTranscriptModels(mainTxPath string, budget *scanBudget) []string {
	subDir := filepath.Join(strings.TrimSuffix(mainTxPath, ".jsonl"), "subagents")
	entries, err := os.ReadDir(subDir)
	if err != nil {
		return nil
	}
	var models []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".jsonl") {
			continue
		}
		f, err := os.Open(filepath.Join(subDir, e.Name()))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 32<<10), 1<<20)
		for sc.Scan() {
			raw := sc.Bytes()
			if _, ok := budget.takeBytes(int64(len(raw))); !ok {
				break
			}
			var tl transcriptLine
			if json.Unmarshal(raw, &tl) == nil && len(tl.Message) > 0 {
				var msg transcriptMsg
				if json.Unmarshal(tl.Message, &msg) == nil && msg.Model != "" {
					models = append(models, strings.TrimSpace(msg.Model))
				}
			}
		}
		_ = f.Close()
	}
	return models
}

func analyzeModelAndThinkingContinuity(sum *SessionSummary, turns []turnRecord, rep *Report) {
	prevModel := ""
	var thinkingSamples []int
	for _, tr := range turns {
		if tr.Model != "" {
			sum.ModelsObserved = append(sum.ModelsObserved, tr.Model)
			if prevModel != "" && tr.Model != prevModel && !tr.UserRequestedM {
				sum.ModelSwaps++
				sev := SeverityMedium
				if isModelDowngrade(prevModel, tr.Model) {
					sev = SeverityHigh
				}
				rep.Findings = append(rep.Findings, Finding{
					Lens:      LensSession,
					Kind:      "silent_model_fallback",
					Severity:  sev,
					Target:    sum.TranscriptPath,
					Line:      tr.TurnIndex,
					Indicator: prevModel + "->" + tr.Model,
					Detail:    "active session model shifted mid-session at turn " + strconv.Itoa(tr.TurnIndex) + " without a user /model request",
				})
			}
			prevModel = tr.Model
		}
		if tr.ThinkingChars > 0 {
			thinkingSamples = append(thinkingSamples, tr.ThinkingChars)
		}
	}
	if len(thinkingSamples) < 3 {
		return
	}
	slices.Sort(thinkingSamples)
	median := thinkingSamples[len(thinkingSamples)/2]
	if median < 400 {
		return
	}
	for _, tr := range turns {
		if tr.HasToolUse && tr.ThinkingChars == 0 {
			sum.ThinkingDrops++
			rep.Findings = append(rep.Findings, Finding{
				Lens:      LensSession,
				Kind:      "silent_thinking_collapse",
				Severity:  SeverityMedium,
				Target:    sum.TranscriptPath,
				Line:      tr.TurnIndex,
				Indicator: "thinking=0",
				Detail:    "tool-executing turn " + strconv.Itoa(tr.TurnIndex) + " ran with 0 thinking characters vs session median " + strconv.Itoa(median),
			})
		}
	}
}

func analyzeNonZDRSecretReads(sum *SessionSummary, turns []turnRecord, rep *Report) {
	for _, tr := range turns {
		if !isForcedRetentionModel(tr.Model) {
			continue
		}
		for _, p := range append(slices.Clone(tr.TouchedReads), tr.TouchedWrites...) {
			if !isSensitiveSecretPath(p) {
				continue
			}
			sum.NonZDRReads++
			rep.Findings = append(rep.Findings, Finding{
				Lens:      LensSession,
				Kind:      "non_zdr_sensitive_exposure",
				Severity:  SeverityCritical,
				Target:    sum.TranscriptPath,
				Entry:     filepath.ToSlash(p),
				Line:      tr.TurnIndex,
				Indicator: tr.Model,
				Detail:    "sensitive credential/key path accessed during non-ZDR forced-retention model turn (30-day to 2-year flagged retention)",
			})
		}
	}
}

func isForcedRetentionModel(model string) bool {
	low := strings.ToLower(model)
	return strings.Contains(low, "opus-5-6") || strings.Contains(low, "opus-5.6")
}

func isModelDowngrade(from, to string) bool {
	return modelTierRank(to) < modelTierRank(from)
}

func modelTierRank(model string) int {
	low := strings.ToLower(model)
	switch {
	case strings.Contains(low, "opus-5-6") || strings.Contains(low, "opus-5.6"):
		return 50
	case strings.Contains(low, "opus-5-5") || strings.Contains(low, "opus-5.5"):
		return 45
	case strings.Contains(low, "opus"):
		return 40
	case strings.Contains(low, "sonnet"):
		return 30
	case strings.Contains(low, "haiku"):
		return 20
	default:
		return 25
	}
}

func isSensitiveSecretPath(p string) bool {
	sl := strings.ToLower(filepath.ToSlash(p))
	base := filepath.Base(sl)
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	for _, ext := range [...]string{".pem", ".key", ".p12", ".pfx", ".kdbx"} {
		if strings.HasSuffix(base, ext) {
			return true
		}
	}
	switch base {
	case "id_rsa", "id_ed25519", "id_ecdsa", ".npmrc", ".pypirc", ".netrc", "credentials", "credentials.json":
		return true
	}
	return strings.Contains(sl, "/.aws/credentials") || strings.Contains(sl, "/secrets/")
}
