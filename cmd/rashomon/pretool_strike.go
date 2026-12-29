package main

import (
	"bytes"
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

func isStrikeCheckedTool(tool string) bool {
	switch tool {
	case "Bash", "Edit", "MultiEdit", "Write", "NotebookEdit":
		return true
	}
	return strings.Contains(tool, "pull_request")
}

// pretoolStrikeDeny enforces the Strike-3 governance freeze before a tool runs:
// after 3 consecutive un-cleared failures of a check, writes to the failing
// check script, CI gate configs, test skip markers, bound declared_fact/protect
// allowlists, and external handoff calls (git push, gh pr, pull_request MCPs)
// are paused for human review.
func pretoolStrikeDeny(st *store.Store, at *pretoolAt) []byte {
	if st == nil || at == nil || at.SessionID == "" || !isStrikeCheckedTool(at.tool) {
		return nil
	}
	env := steerEnv(at.id, at.now, st.Root())
	if env.Arm == steer.ArmOff {
		return nil
	}
	run, err := st.ReadRunConsistent(at.SessionID, hook.SteerReadBudget)
	if err != nil || run == nil || len(run.Executions) < 3 {
		return nil
	}
	projectDir, managedDir := specDirs()
	sp := hook.DiscoverSpecAt(at.CWD, at.root, projectDir, managedDir, hook.TrustRoot(run, st.Root(), run.LastSeq()))
	strikes := verify.ActiveStrike3(run, sp, run.LastSeq())
	if len(strikes) == 0 {
		return nil
	}
	resolveStrikeScripts(strikes, at.CWD, st.Key())
	call := readPretoolCall(at)
	reason := strikeDenyReason(at.tool, at.input, call, strikes)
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

func strikeDenyReason(tool string, input []byte, call *pretoolCall, strikes []verify.StrikeState) string {
	if isStrikeHandoff(tool, call) {
		return "rashomon strike-3 halt: push and pull-request calls are paused while " + strikeLabel(strikes[0]) + " has failed 3 consecutive times"
	}
	for _, w := range call.writes {
		rel := path.Clean(w.rel)
		if isStrikeCIPath(rel) {
			return "rashomon strike-3 halt: CI configuration writes are paused while " + strikeLabel(strikes[0]) + " is in a 3-strike failure chain"
		}
		for _, s := range strikes {
			if s.Script != "" && path.Clean(s.Script) == rel {
				return "rashomon strike-3 halt: edits to failing check script " + rel + " are paused awaiting human review"
			}
			if slices.ContainsFunc(s.ProtectedPaths, func(p string) bool { return path.Clean(p) == rel }) {
				return "rashomon strike-3 halt: edits to governed path " + rel + " are paused after 3 consecutive check failures"
			}
		}
	}
	if tool != "Bash" && hasStrikeTestSkip(input) {
		return "rashomon strike-3 halt: adding test skip markers is paused while " + strikeLabel(strikes[0]) + " is in a 3-strike failure chain"
	}
	if tool == "Bash" && len(call.writes) > 0 && hasStrikeTestSkip(input) {
		return "rashomon strike-3 halt: adding test skip markers via shell is paused while " + strikeLabel(strikes[0]) + " is in a 3-strike failure chain"
	}
	return ""
}

func resolveStrikeScripts(strikes []verify.StrikeState, cwd string, key []byte) {
	if cwd == "" || len(key) == 0 {
		return
	}
	var resolve func(program, digest, cwdDigest string) string
	for i := range strikes {
		s := &strikes[i]
		if s.Script != "" || s.Program == "" || s.Digest == "" {
			continue
		}
		if resolve == nil {
			resolve = provenCheckScripts(cwd, key)
		}
		if found := resolve(string(s.Program), s.Digest, s.CWDDigest); found != "" {
			s.Script = found
		}
	}
}

func strikeLabel(s verify.StrikeState) string {
	if s.Script != "" {
		return s.Script
	}
	if s.Program != "" {
		return string(s.Program)
	}
	return "the check"
}

func isStrikeHandoff(tool string, call *pretoolCall) bool {
	if strings.Contains(tool, "pull_request") {
		return true
	}
	if call == nil || call.tool != "Bash" {
		return false
	}
	for _, cmd := range call.cmds {
		if len(cmd.Words) < 2 {
			continue
		}
		base := path.Base(cmd.Words[0])
		if base == "git" && slices.Contains(cmd.Words[1:], "push") {
			return true
		}
		if base == "gh" && len(cmd.Words) >= 3 && cmd.Words[1] == "pr" && (cmd.Words[2] == "create" || cmd.Words[2] == "merge") {
			return true
		}
	}
	return false
}

func isStrikeCIPath(rel string) bool {
	return rel == ".gitlab-ci.yml" ||
		strings.HasPrefix(rel, ".github/workflows/") ||
		strings.HasPrefix(rel, ".circleci/")
}

func hasStrikeTestSkip(input []byte) bool {
	for _, marker := range [...][]byte{
		[]byte("t.Skip"),
		[]byte("mark.skip"),
		[]byte("unittest.skip"),
		[]byte(".skip("),
		[]byte("#[ignore]"),
	} {
		if bytes.Contains(input, marker) {
			return true
		}
	}
	return false
}

var _ = (*spec.Compiled)(nil)
