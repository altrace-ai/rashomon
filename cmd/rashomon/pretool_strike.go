package main

import (
	"encoding/json"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// strikeReadBudget gives Strike-3 (a hard control) a generous read budget
// independent of the advisory SteerReadBudget.
const (
	strikeReadBudget       = 32 << 20
	maxStrikeSubshellDepth = 2
	maxStrikeEditReadBytes = 256 << 10
)

var strikeMCPHandoffKeywords = [...]string{
	"pull_request",
	"merge_request",
	"push_files",
	"git_push",
	"push_branch",
	"merge_branch",
	"create_pr",
	"merge_pr",
	"create_mr",
	"merge_mr",
}

func isStrikeMCPHandoff(tool string) bool {
	low := strings.ToLower(tool)
	for _, kw := range strikeMCPHandoffKeywords {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

// isStrikeMCPHandoffBytes is the zero-allocation byte-slice form of
// isStrikeMCPHandoff used by pretoolConcerns on the PreToolUse fast path.
func isStrikeMCPHandoffBytes(tool []byte) bool {
	for _, kw := range strikeMCPHandoffKeywords {
		if containsFoldASCII(tool, kw) {
			return true
		}
	}
	return false
}

func containsFoldASCII(haystack []byte, needle string) bool {
	n := len(needle)
	if n == 0 || len(haystack) < n {
		return false
	}
	for i := 0; i <= len(haystack)-n; i++ {
		match := true
		for j := 0; j < n; j++ {
			b := haystack[i+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != needle[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

func isStrikeCheckedTool(tool string) bool {
	switch tool {
	case "Bash", "Edit", "MultiEdit", "Write", "NotebookEdit":
		return true
	}
	return isStrikeMCPHandoff(tool)
}

// pretoolStrikeDeny enforces the Strike-3 governance freeze before a tool runs:
// after 3 consecutive un-cleared failures of a check, writes to the failing
// check script, CI gate configs, test skip markers, bound declared_fact/protect
// allowlists, and external handoff calls (git push, gh pr/api, handoff MCPs)
// are paused for human review.
func pretoolStrikeDeny(st *store.Store, at *pretoolAt) []byte {
	if st == nil || at == nil || at.SessionID == "" || !isStrikeCheckedTool(at.tool) {
		return nil
	}
	env := steerEnv(at.id, at.now, st.Root())
	if env.Arm == steer.ArmOff {
		return nil
	}
	run, err := st.ReadRunConsistent(at.SessionID, strikeReadBudget)
	if err != nil || run == nil || len(run.Executions) < 3 {
		return nil
	}
	projectDir, managedDir := specDirs()
	sp := hook.DiscoverSpecAt(at.CWD, at.root, projectDir, managedDir, hook.TrustRoot(run, st.Root(), run.LastSeq()))
	strikes := verify.ActiveStrike3(run, sp, run.LastSeq())
	if len(strikes) == 0 {
		return nil
	}
	resolveStrikeScripts(strikes, at.root, at.CWD, st.Key())
	call := readPretoolCall(at)
	reason := strikeDenyReason(at, call, strikes)
	if reason == "" {
		return nil
	}
	ctx := at.pretoolContext(st, sp, env)
	v := steer.Violation{
		RuleID:   "strike-3-halt",
		Source:   steer.SourceSpec,
		Severity: steer.SevHardControl,
		Trusted:  true,
	}
	lift := ". Resolve the failing check with a human reviewer or reset the chain by passing it."
	return at.denied(st, ctx.Client, v, "strike-3-halt", "builtin:strike3", reason, lift)
}

func strikeDenyReason(at *pretoolAt, call *pretoolCall, strikes []verify.StrikeState) string {
	if isStrikeHandoff(at.tool, call) {
		return "rashomon strike-3 halt: push and pull-request calls are paused while " + strikeLabel(strikes[0]) + " has failed 3 consecutive times"
	}
	writes, unreadable := strikeAllWrites(at, call)
	for _, rel := range writes {
		rel = path.Clean(rel)
		if verify.IsGateConfig(rel) {
			return "rashomon strike-3 halt: CI configuration writes are paused while " + strikeLabel(strikes[0]) + " is in a 3-strike failure chain"
		}
		for _, s := range strikes {
			if s.Script != "" && path.Clean(s.Script) == rel {
				return "rashomon strike-3 halt: edits to failing check script " + safeStrikePath(rel, "the failing check script") + " are paused awaiting human review"
			}
			if verify.StrikeProtectsPath(s, rel) {
				return "rashomon strike-3 halt: edits to governed path " + safeStrikePath(rel, "the governed path") + " are paused after 3 consecutive check failures of " + strikeLabel(s)
			}
		}
	}
	if unreadable && call != nil && strikeUnreadableLineTouchesProtected(call.line, strikes) {
		return "rashomon strike-3 halt: unreadable shell write targeting a governed or CI path is paused while " + strikeLabel(strikes[0]) + " is in a 3-strike failure chain"
	}
	if strikeAddsTestSkip(at, call, writes) {
		return "rashomon strike-3 halt: adding test skip markers is paused while " + strikeLabel(strikes[0]) + " is in a 3-strike failure chain"
	}
	return ""
}

func resolveStrikeScripts(strikes []verify.StrikeState, root, cwd string, key []byte) {
	if cwd == "" || len(key) == 0 {
		for i := range strikes {
			if strikes[i].Script != "" {
				if rel, ok := projectRel(root, cwd, strikes[i].Script); ok {
					strikes[i].Script = path.Clean(rel)
				}
			}
		}
		return
	}
	var resolve func(program, digest, cwdDigest string) string
	for i := range strikes {
		s := &strikes[i]
		if s.Script == "" && s.Program != "" && s.Digest != "" {
			if resolve == nil {
				resolve = provenCheckScripts(cwd, key)
			}
			if found := resolve(string(s.Program), s.Digest, s.CWDDigest); found != "" {
				s.Script = found
			}
		}
		if s.Script != "" {
			if rel, ok := projectRel(root, cwd, s.Script); ok {
				s.Script = path.Clean(rel)
			}
		}
	}
}

func safeStrikePath(rel, fallback string) string {
	p := slot.Path(filepath.ToSlash(rel))
	if p.Validate() == nil {
		return string(p)
	}
	return fallback
}

func strikeLabel(s verify.StrikeState) string {
	if s.Script != "" {
		if p := slot.Path(filepath.ToSlash(s.Script)); p.Validate() == nil {
			return string(p)
		}
	}
	if s.Program != "" {
		if s.Program.Validate() == nil {
			return string(s.Program)
		}
		if san, ok := render.SanitizeClause(string(s.Program)); ok && san != "" {
			return string(san)
		}
	}
	return "the check"
}

// strikeAllWrites collects project-relative written paths from call.writes plus
// any `-c` subshell bodies in a Bash command. unreadable is true if outer or
// subshell command parsing stopped early.
func strikeAllWrites(at *pretoolAt, call *pretoolCall) (writes []string, unreadable bool) {
	if call == nil {
		return nil, false
	}
	for _, w := range call.writes {
		if !slices.Contains(writes, w.rel) {
			writes = append(writes, w.rel)
		}
	}
	if call.tool != "Bash" || call.line == "" {
		return writes, false
	}
	cmds, ok := collectStrikeCommands(call.line, 0)
	unreadable = !ok
	for _, cmd := range cmds {
		body, isSub := shape.ShellSubCommand(cmd)
		if !isSub || body == "" {
			continue
		}
		raw, err := json.Marshal(struct {
			Command string `json:"command"`
		}{Command: body})
		if err != nil {
			continue
		}
		targets, _ := shape.WrittenPaths("Bash", raw)
		for _, name := range targets {
			if rel, inside := projectRel(at.root, at.CWD, name); inside && !slices.Contains(writes, rel) {
				writes = append(writes, rel)
			}
		}
	}
	return writes, unreadable
}

func collectStrikeCommands(line string, depth int) (all []shape.Command, whole bool) {
	cmds, ok := shape.CommandsPastAssignments(line)
	whole = ok
	for _, cmd := range cmds {
		all = append(all, cmd)
		if depth >= maxStrikeSubshellDepth {
			continue
		}
		if body, isSub := shape.ShellSubCommand(cmd); isSub {
			subCmds, subOK := collectStrikeCommands(body, depth+1)
			if !subOK {
				whole = false
			}
			all = append(all, subCmds...)
		}
	}
	return all, whole
}

func isStrikeHandoff(tool string, call *pretoolCall) bool {
	if isStrikeMCPHandoff(tool) {
		return true
	}
	if call == nil || call.tool != "Bash" {
		return false
	}
	cmds, whole := collectStrikeCommands(call.line, 0)
	for _, cmd := range cmds {
		if isStrikeHandoffCommand(cmd) {
			return true
		}
	}
	if !whole && rawLineMentionsHandoff(call.line) {
		return true
	}
	return false
}

func rawLineMentionsHandoff(line string) bool {
	low := strings.ToLower(line)
	if strings.Contains(low, "push") {
		return true
	}
	for _, tok := range []string{"gh ", "\tgh ", ";gh ", "|gh ", "&gh ", "'gh ", `"gh `} {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return strings.HasPrefix(strings.TrimSpace(low), "gh ")
}

func isStrikeHandoffCommand(cmd shape.Command) bool {
	if len(cmd.Words) < 2 {
		return false
	}
	base := path.Base(cmd.Words[0])
	switch base {
	case "git":
		sub := strikeGitSubcommand(cmd.Words[1:])
		return sub == "push"
	case "gh":
		return isStrikeGHHandoff(cmd.Words[1:])
	}
	return false
}

// strikeGitSubcommand returns the git subcommand past git's own global options,
// so `git -C repo push` returns "push" while `git stash push` returns "stash"
// and `git log --grep push` returns "log".
func strikeGitSubcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		w := args[i]
		if !strings.HasPrefix(w, "-") {
			return w
		}
		switch w {
		case "-C", "-c", "--git-dir", "--work-tree", "--namespace", "--exec-path", "--config-env":
			i++
		}
	}
	return ""
}

func isStrikeGHHandoff(args []string) bool {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		w := args[i]
		i++
		if w == "-R" || w == "--repo" || w == "--hostname" || w == "-H" {
			i++
		}
	}
	if i >= len(args) {
		return false
	}
	switch args[i] {
	case "pr":
		if i+1 >= len(args) {
			return false
		}
		switch args[i+1] {
		case "create", "merge", "ready", "edit", "review", "reopen":
			return true
		}
	case "api":
		return isGHAPIMutatingHandoff(args[i+1:])
	}
	return false
}

func isGHAPIMutatingHandoff(args []string) bool {
	hasPullOrRef := false
	mutating := false
	for i := 0; i < len(args); i++ {
		w := args[i]
		low := strings.ToLower(w)
		if strings.Contains(low, "/pulls") || strings.Contains(low, "/merges") || strings.Contains(low, "/git/refs") {
			hasPullOrRef = true
		}
		switch {
		case w == "-X" || w == "--method":
			if i+1 < len(args) {
				i++
				m := strings.ToUpper(args[i])
				if m == "POST" || m == "PUT" || m == "PATCH" || m == "DELETE" {
					mutating = true
				}
			}
		case strings.HasPrefix(w, "-X"), strings.HasPrefix(w, "--method="):
			u := strings.ToUpper(w)
			if strings.Contains(u, "POST") || strings.Contains(u, "PUT") || strings.Contains(u, "PATCH") || strings.Contains(u, "DELETE") {
				mutating = true
			}
		case w == "-f" || w == "-F" || w == "--raw-field" || w == "--field" || w == "--input":
			mutating = true
		}
	}
	return hasPullOrRef && mutating
}

func strikeUnreadableLineTouchesProtected(line string, strikes []verify.StrikeState) bool {
	low := strings.ToLower(line)
	for _, ci := range [...]string{".github/workflows", ".gitlab-ci", ".circleci", ".buildkite"} {
		if strings.Contains(low, ci) {
			return true
		}
	}
	for _, s := range strikes {
		if s.Script != "" && strings.Contains(line, s.Script) {
			return true
		}
		for _, p := range s.ProtectedPaths {
			if p != "" && strings.Contains(line, p) {
				return true
			}
		}
	}
	return false
}

var strikeTestSkipMarkers = [...]string{
	"t.Skip",
	"mark.skip",
	"unittest.skip",
	"#[ignore]",
	"test.skip(",
	"it.skip(",
	"describe.skip(",
	"xit(",
	"xdescribe(",
	"xtest(",
	"@Disabled",
	"@Ignore",
	"pytest.skip(",
}

func countStrikeSkipMarkers(text string) int {
	total := 0
	for _, m := range strikeTestSkipMarkers {
		total += strings.Count(text, m)
	}
	return total
}

func strikeAddsTestSkip(at *pretoolAt, call *pretoolCall, writes []string) bool {
	if at.tool != "Bash" {
		ch, ok := pretoolEditChange(at.root, at.CWD, at.tool, at.input)
		if !ok || ch.Rel == "" || !isTestRelPath(ch.Rel) {
			return false
		}
		was := strings.Join(ch.From, "\n")
		if ch.Whole && was == "" && at.root != "" {
			if existing, err := regfile.ReadCapped(filepath.Join(at.root, filepath.FromSlash(ch.Rel)), maxStrikeEditReadBytes); err == nil {
				was = string(existing)
			}
		}
		now := strings.Join(ch.To, "\n")
		return countStrikeSkipMarkers(now) > countStrikeSkipMarkers(was)
	}
	if call == nil || call.line == "" || len(writes) == 0 {
		return false
	}
	if !slices.ContainsFunc(writes, isTestRelPath) {
		return false
	}
	return countStrikeSkipMarkers(call.line) > 0
}

var _ = (*spec.Compiled)(nil)
