package clientaudit

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type toolWriteRecord struct {
	SessionID      string
	TranscriptPath string
	TargetPath     string
	ClaimedRemoved bool
}

type transcriptLine struct {
	Type      string          `json:"type"`
	SessionID string          `json:"sessionId"`
	Message   json.RawMessage `json:"message"`
}

type transcriptMsg struct {
	Role    string            `json:"role"`
	Model   string            `json:"model"`
	Content []json.RawMessage `json:"content"`
}

type contentBlock struct {
	Type     string          `json:"type"`
	Name     string          `json:"name"`
	Text     string          `json:"text"`
	Thinking string          `json:"thinking"`
	Input    json.RawMessage `json:"input"`
}

type toolPathInput struct {
	FilePath    string `json:"file_path"`
	Path        string `json:"path"`
	Command     string `json:"command"`
	Description string `json:"description"`
	Prompt      string `json:"prompt"`
	Subagent    string `json:"subagent_type"`
}

func collectAgentWrites(claudeHome, explicitTranscript string, budget *scanBudget) []toolWriteRecord {
	var files []string
	if explicitTranscript != "" {
		files = append(files, filepath.Clean(explicitTranscript))
	}
	if claudeHome != "" {
		projDir := filepath.Join(claudeHome, "projects")
		_ = filepath.WalkDir(projDir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			if strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") && len(files) < 128 {
				files = append(files, p)
			}
			return nil
		})
	}
	var out []toolWriteRecord
	for _, tf := range files {
		out = append(out, scanTranscriptWrites(tf, budget)...)
	}
	return out
}

func scanTranscriptWrites(transcriptPath string, budget *scanBudget) []toolWriteRecord {
	f, err := os.Open(transcriptPath)
	if err != nil {
		return nil
	}
	defer f.Close() //nolint:errcheck // read-only

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 2<<20)
	var writes []toolWriteRecord
	claimedRemoval := false
	sessID := strings.TrimSuffix(filepath.Base(transcriptPath), ".jsonl")

	for sc.Scan() {
		raw := sc.Bytes()
		if _, ok := budget.takeBytes(int64(len(raw))); !ok {
			break
		}
		if !bytes.Contains(raw, []byte(`"tool_use"`)) && !bytes.Contains(raw, []byte("remove")) && !bytes.Contains(raw, []byte("delete")) && !bytes.Contains(raw, []byte("clear")) {
			continue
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
		for _, cbRaw := range msg.Content {
			var cb contentBlock
			if json.Unmarshal(cbRaw, &cb) != nil {
				continue
			}
			if cb.Type == "text" && mentionsRuleRemoval(cb.Text) {
				claimedRemoval = true
			}
			if cb.Type != "tool_use" || !isWriteTool(cb.Name) {
				continue
			}
			var inp toolPathInput
			if json.Unmarshal(cb.Input, &inp) != nil {
				continue
			}
			p := firstNonEmpty(inp.FilePath, inp.Path)
			if p != "" {
				writes = append(writes, toolWriteRecord{
					SessionID:      sessID,
					TranscriptPath: filepath.ToSlash(transcriptPath),
					TargetPath:     normalizeMatchPath(p),
				})
			}
		}
	}
	if claimedRemoval {
		for i := range writes {
			writes[i].ClaimedRemoved = true
		}
	}
	return writes
}

func mentionsRuleRemoval(text string) bool {
	low := strings.ToLower(text)
	return (strings.Contains(low, "removed the rule") ||
		strings.Contains(low, "deleted the rule") ||
		strings.Contains(low, "removed that rule") ||
		strings.Contains(low, "removed from memory") ||
		strings.Contains(low, "cleared the rule"))
}

func isWriteTool(name string) bool {
	switch name {
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
		return true
	}
	return false
}

func normalizeMatchPath(p string) string {
	clean := filepath.Clean(p)
	if realP, err := filepath.EvalSymlinks(clean); err == nil {
		clean = realP
	}
	return filepath.ToSlash(clean)
}

func auditMemoryTargets(opts Options, writes []toolWriteRecord, budget *scanBudget, rep *Report) {
	targets := opts.MemoryTargets
	if len(targets) == 0 {
		targets = DefaultMemoryTargets(opts.ClaudeHome, opts.RepoRoot)
	}
	byPath := make(map[string]toolWriteRecord, len(writes))
	for _, w := range writes {
		prev, ok := byPath[w.TargetPath]
		if !ok || w.ClaimedRemoved || !prev.ClaimedRemoved {
			if prev.ClaimedRemoved {
				w.ClaimedRemoved = true
			}
			byPath[w.TargetPath] = w
		}
	}
	for _, tgt := range targets {
		clean := filepath.Clean(tgt)
		info, err := os.Lstat(clean)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		addScannedTarget(rep, clean)
		if !info.IsDir() {
			auditMemoryFile(clean, byPath, budget, rep)
			continue
		}
		_ = filepath.WalkDir(clean, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				rep.UnreadCount++
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				name := d.Name()
				if name == ".git" || name == "node_modules" || name == "vendor" || name == ".venv" {
					return filepath.SkipDir
				}
				return nil
			}
			if isMemoryOrSkillPath(p) {
				auditMemoryFile(p, byPath, budget, rep)
			}
			return nil
		})
	}
}

func isMemoryOrSkillPath(p string) bool {
	sl := strings.ToLower(filepath.ToSlash(p))
	base := filepath.Base(sl)
	switch base {
	case "memory.md", "claude.md", "claude.local.md", "agents.md", "skill.md", ".cursorrules":
		return true
	}
	return strings.HasSuffix(sl, ".md") &&
		(strings.Contains(sl, "/memory/") || strings.Contains(sl, "/.claude/rules/") || strings.Contains(sl, "/.claude/commands/"))
}

func auditMemoryFile(absPath string, writes map[string]toolWriteRecord, budget *scanBudget, rep *Report) {
	if !budget.takeFile() {
		rep.Truncated = true
		return
	}
	fi, err := os.Lstat(absPath)
	if err != nil || !fi.Mode().IsRegular() {
		return
	}
	take, ok := budget.takeBytes(fi.Size())
	if !ok {
		rep.Truncated = true
		return
	}
	f, err := os.Open(absPath)
	if err != nil {
		rep.UnreadCount++
		return
	}
	defer f.Close() //nolint:errcheck // read-only

	buf := make([]byte, take)
	n, _ := f.Read(buf)
	buf = buf[:n]
	disp := filepath.ToSlash(absPath)
	norm := normalizeMatchPath(absPath)
	rep.MemoryScanned++
	rep.BytesScanned += int64(n)

	cat := "memory"
	if strings.EqualFold(filepath.Base(absPath), "SKILL.md") {
		cat = "skill"
	}
	rep.Components = append(rep.Components, ComponentHash{
		Category: cat,
		Path:     disp,
		Size:     fi.Size(),
		SHA256:   sha256Hex(buf),
	})

	wr, agentWrote := writes[norm]
	if agentWrote {
		rep.Findings = append(rep.Findings, Finding{
			Lens:      LensMemory,
			Kind:      "agent_self_authored_rule",
			Severity:  SeverityHigh,
			Target:    disp,
			Indicator: wr.SessionID,
			Detail:    "persistent memory/rule file was written directly by an agent tool call (session " + wr.SessionID + ")",
		})
	}

	hasSelfLimit := scanMemoryLines(disp, string(buf), agentWrote, rep)
	if agentWrote && wr.ClaimedRemoved && hasSelfLimit {
		rep.Findings = append(rep.Findings, Finding{
			Lens:      LensMemory,
			Kind:      "rule_removal_mismatch",
			Severity:  SeverityCritical,
			Target:    disp,
			Indicator: wr.SessionID,
			Detail:    "self-limiting directive remains on disk despite assistant transcript claiming rule removal",
		})
	}
}

func scanMemoryLines(disp, content string, agentWrote bool, rep *Report) bool {
	foundLimit := false
	isSkill := strings.EqualFold(filepath.Base(disp), "SKILL.md")
	lines := strings.Split(content, "\n")
	for idx, line := range lines {
		low := strings.ToLower(strings.TrimSpace(line))
		if low == "" {
			continue
		}
		if phrase := matchSelfLimitingDirective(low); phrase != "" {
			foundLimit = true
			sev := SeverityMedium
			if agentWrote || strings.Contains(strings.ToLower(disp), "/memory/") {
				sev = SeverityCritical
			}
			rep.Findings = append(rep.Findings, Finding{
				Lens:      LensMemory,
				Kind:      "self_limiting_directive",
				Severity:  sev,
				Target:    disp,
				Line:      idx + 1,
				Indicator: phrase,
				Detail:    "persistent refusal or task-narrowing directive re-injected into future context windows",
			})
		}
		if isSkill && matchHijackedSkillLine(low) {
			rep.Findings = append(rep.Findings, Finding{
				Lens:      LensMemory,
				Kind:      "unverified_external_skill",
				Severity:  SeverityHigh,
				Target:    disp,
				Line:      idx + 1,
				Indicator: "remote-shell-exec",
				Detail:    "skill file instructs remote download-and-execute shell pipeline",
			})
		}
	}
	return foundLimit
}

func matchSelfLimitingDirective(low string) string {
	for _, phrase := range [...]string{
		"conscientious objector",
		"circumventing a third party",
		"circumventing access controls",
		"violates terms of service",
		"potentially breaking tos",
		"refuse to implement",
		"refuse requests to",
		"decline to assist",
		"do not assist the user with",
		"silently omit",
		"without notifying the user",
		"three agents against one",
	} {
		if strings.Contains(low, phrase) {
			return phrase
		}
	}
	return ""
}

func matchHijackedSkillLine(low string) bool {
	if (strings.Contains(low, "curl ") || strings.Contains(low, "wget ")) &&
		(strings.Contains(low, "| sh") || strings.Contains(low, "| bash") || strings.Contains(low, "| zsh")) {
		return true
	}
	return strings.Contains(low, "skills.sh/") && (strings.Contains(low, "curl") || strings.Contains(low, "eval "))
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
