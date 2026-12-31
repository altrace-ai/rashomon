package main

import (
	"bytes"
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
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
	return isStrikeMCPHandoff(tool)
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
	reason := strikeDenyReason(at, call, strikes)
	if reason == "" {
		return nil
	}
	ctx := at.pretoolContext(st, sp, env)
	v := steer.Violation{
		RuleID:    "strike-3-halt",
		Source:    steer.SourceSpec,
		Severity:  steer.SevHardControl,
		Certainty: steer.CertDeterministic, // three recorded failures, counted
		Trusted:   true,
	}
	lift := ". Show the failing check output to the user to confirm next steps, or pass the check once the underlying fix is complete."
	return at.denied(st, ctx.Client, v, "strike-3-halt", "builtin:strike3", reason, lift)
}

func strikeDenyReason(at *pretoolAt, call *pretoolCall, strikes []verify.StrikeState) string {
	tool, input := at.tool, at.input
	if isStrikeHandoff(tool, input) {
		return "rashomon strike-3 halt: push and pull-request calls are paused while " + strikeLabel(strikes[0]) + " has failed 3 consecutive times"
	}
	writes := strikeWriteTargets(at, call)
	for _, w := range writes {
		rel := path.Clean(w.rel)
		if isStrikeCIPath(rel) {
			return "rashomon strike-3 halt: CI configuration writes are paused while " + strikeLabel(strikes[0]) + " is in a 3-strike failure chain"
		}
		for _, s := range strikes {
			if s.Script != "" && path.Clean(s.Script) == rel {
				return "rashomon strike-3 halt: edits to failing check script " + rel + " are paused awaiting human review"
			}
			if verify.StrikeProtectsPath(s, rel) {
				return "rashomon strike-3 halt: edits to governed path " + rel + " are paused after 3 consecutive check failures"
			}
		}
	}
	if tool != "Bash" && hasStrikeEditTestSkip(input, writes) {
		return "rashomon strike-3 halt: adding test skip markers is paused while " + strikeLabel(strikes[0]) + " is in a 3-strike failure chain"
	}
	if tool == "Bash" && len(writes) > 0 && hasStrikeBashTestSkip(input, writes) {
		return "rashomon strike-3 halt: adding test skip markers via shell is paused while " + strikeLabel(strikes[0]) + " is in a 3-strike failure chain"
	}
	return ""
}

func strikeWriteTargets(at *pretoolAt, call *pretoolCall) []pretoolWrite {
	var writes []pretoolWrite
	if call != nil {
		writes = call.writes
	}
	if at == nil || at.tool != "Bash" || len(at.input) <= store.MaxCommandBytes {
		return writes
	}
	out := slices.Clone(writes)
	if targets, _ := shape.WrittenPaths(at.tool, at.input); len(targets) > 0 {
		for _, name := range targets {
			if rel, ok := projectRel(at.root, at.CWD, name); ok && !slices.ContainsFunc(out, func(w pretoolWrite) bool { return w.rel == rel }) {
				out = append(out, pretoolWrite{rel: rel, mode: "write"})
			}
		}
	}
	return out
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

func isStrikeHandoff(tool string, input []byte) bool {
	if isStrikeMCPHandoff(tool) {
		return true
	}
	if tool != "Bash" {
		return false
	}
	line, ok := shape.CommandLine(tool, input, max(len(input)*3, store.MaxCommandBytes))
	if !ok {
		return false
	}
	cmds, whole := shape.CommandsEvery(line)
	for _, cmd := range cmds {
		if hasStrikeHandoffCmd(cmd, 0) {
			return true
		}
	}
	if !whole {
		for _, words := range []string{"git push", "gh pr create", "gh pr merge"} {
			if startsCommand(line, words) {
				return true
			}
		}
	}
	return false
}

func hasStrikeHandoffCmd(c shape.Command, depth int) bool {
	if len(c.Words) == 0 || depth > 3 {
		return false
	}
	if subCmd, ok := unwrapWrapperCommand(c); ok {
		return hasStrikeHandoffCmd(subCmd, depth+1)
	}
	if subScript, ok := shellDashCScipt(c.Words); ok {
		subCmds, subWhole := shape.CommandsEvery(subScript)
		for _, sc := range subCmds {
			if hasStrikeHandoffCmd(sc, depth+1) {
				return true
			}
		}
		if !subWhole {
			for _, words := range []string{"git push", "gh pr create", "gh pr merge"} {
				if startsCommand(subScript, words) {
					return true
				}
			}
		}
		return false
	}
	if gitPush(c.Words) {
		return true
	}
	op, _, ok := ghPullRequestOp(c.Words)
	return ok && (op == "create" || op == "merge" || op == "ready" || op == "api")
}

func isStrikeCIPath(rel string) bool {
	return rel == ".gitlab-ci.yml" ||
		strings.HasPrefix(rel, ".github/workflows/") ||
		strings.HasPrefix(rel, ".circleci/")
}

var (
	strikeSkipKeys     = jsonscan.NewKeySet("new_string", "content", "new_source", "edits")
	strikeEditItemKeys = jsonscan.NewKeySet("new_string")
)

func hasStrikeEditTestSkip(input []byte, writes []pretoolWrite) bool {
	isTestTarget := false
	for _, w := range writes {
		if isTestRelPath(w.rel) {
			isTestTarget = true
			break
		}
	}
	var sp [4]jsonscan.Span
	if jsonscan.Top(input, strikeSkipKeys, sp[:]) != nil {
		return false
	}
	for i := 0; i < 3; i++ {
		if sp[i].Kind == jsonscan.String {
			if b, _, err := jsonscan.Head(input, sp[i], 256<<10, nil); err == nil && hasTestSkipMarker(b, isTestTarget) {
				return true
			}
		}
	}
	if sp[3].Kind == jsonscan.Array {
		found := false
		var es [1]jsonscan.Span
		_ = jsonscan.Elements(input, sp[3], func(el jsonscan.Span) bool {
			if el.Kind == jsonscan.Object && jsonscan.Field(input, el, strikeEditItemKeys, es[:]) == nil && es[0].Kind == jsonscan.String {
				if b, _, err := jsonscan.Head(input, es[0], 256<<10, nil); err == nil && hasTestSkipMarker(b, isTestTarget) {
					found = true
					return false
				}
			}
			return true
		})
		if found {
			return true
		}
	}
	return false
}

func hasStrikeBashTestSkip(input []byte, writes []pretoolWrite) bool {
	isTestTarget := false
	for _, w := range writes {
		if isTestRelPath(w.rel) {
			isTestTarget = true
			break
		}
	}
	if !isTestTarget {
		return false
	}
	line, ok := shape.CommandLine("Bash", input, max(len(input)*3, store.MaxCommandBytes))
	if !ok {
		return false
	}
	return hasTestSkipMarker([]byte(line), true)
}

func hasTestSkipMarker(b []byte, isTestTarget bool) bool {
	for _, marker := range [...][]byte{
		[]byte("t.Skip"),
		[]byte("mark.skip"),
		[]byte("unittest.skip"),
		[]byte("#[ignore]"),
		[]byte("pytest.skip("),
		[]byte("self.skipTest("),
		[]byte("it.skip("),
		[]byte("test.skip("),
		[]byte("describe.skip("),
	} {
		if bytes.Contains(b, marker) {
			return true
		}
	}
	if isTestTarget {
		for _, marker := range [...][]byte{
			[]byte("xit("),
			[]byte("xtest("),
			[]byte("xdescribe("),
			[]byte("@pytest.mark.skip"),
		} {
			if bytes.Contains(b, marker) {
				return true
			}
		}
	}
	return false
}

var _ = (*spec.Compiled)(nil)

func inspectBoundaryCmd(c shape.Command, line, cwd string, depth int) (push, commit, pr bool, text []byte) {
	if len(c.Words) == 0 || depth > 3 {
		return false, false, false, nil
	}
	if subCmd, ok := unwrapWrapperCommand(c); ok {
		return inspectBoundaryCmd(subCmd, line, cwd, depth+1)
	}
	if subScript, ok := shellDashCScipt(c.Words); ok {
		subCmds, subWhole := shape.CommandsEvery(subScript)
		for _, sc := range subCmds {
			sp, scmt, spr, stxt := inspectBoundaryCmd(sc, subScript, cwd, depth+1)
			push = push || sp
			commit = commit || scmt
			if spr && !pr {
				pr, text = true, stxt
			}
		}
		if !subWhole {
			for _, words := range []string{"gh pr create", "gh pr edit", "gh pr merge"} {
				if startsCommand(subScript, words) && !pr {
					pr, text = true, unquoted(subScript)
				}
			}
			push = push || startsCommand(subScript, "git push")
			commit = commit || startsCommand(subScript, "git commit ")
		}
		return push, commit, pr, text
	}
	if gitPush(c.Words) {
		return true, false, false, nil
	}
	if gitCommit(c.Words) {
		commit = true
	}
	if _, argIdx, ok := ghPullRequestOp(c.Words); ok {
		return false, commit, true, pullRequestTextAt(c, argIdx, line, cwd)
	}
	return false, commit, false, nil
}

func unwrapWrapperCommand(c shape.Command) (shape.Command, bool) {
	if len(c.Words) < 2 {
		return shape.Command{}, false
	}
	base := path.Base(c.Words[0])
	i := 1
	switch base {
	case "command", "nohup", "time":
		for i < len(c.Words) && strings.HasPrefix(c.Words[i], "-") {
			w := c.Words[i]
			i++
			if w == "--" {
				break
			}
		}
	case "env":
		for i < len(c.Words) {
			w := c.Words[i]
			if w == "--" {
				i++
				break
			}
			if w == "-u" || w == "--unset" || w == "-C" || w == "--chdir" || w == "-S" || w == "--split-string" {
				i += 2
				continue
			}
			if strings.HasPrefix(w, "-") || strings.IndexByte(w, '=') > 0 {
				i++
				continue
			}
			break
		}
	case "nice":
		for i < len(c.Words) && strings.HasPrefix(c.Words[i], "-") {
			w := c.Words[i]
			i++
			if w == "--" {
				break
			}
			if w == "-n" || w == "--adjustment" {
				i++
			}
		}
	default:
		return shape.Command{}, false
	}
	if i >= len(c.Words) {
		return shape.Command{}, false
	}
	var exp []bool
	if i < len(c.Expands) {
		exp = c.Expands[i:]
	}
	return shape.Command{Words: c.Words[i:], Expands: exp}, true
}

func shellDashCScipt(words []string) (string, bool) {
	if len(words) < 3 {
		return "", false
	}
	switch path.Base(words[0]) {
	case "bash", "sh", "zsh", "dash", "ksh":
	default:
		return "", false
	}
	for i := 1; i < len(words)-1; i++ {
		w := words[i]
		if w == "--" || !strings.HasPrefix(w, "-") {
			return "", false
		}
		if w == "-c" || (!strings.HasPrefix(w, "--") && strings.ContainsRune(w[1:], 'c')) {
			return words[i+1], true
		}
	}
	return "", false
}

func ghPullRequestOp(words []string) (op string, argIdx int, ok bool) {
	if len(words) < 3 || path.Base(words[0]) != "gh" {
		return "", 0, false
	}
	i := 1
	for i < len(words) && strings.HasPrefix(words[i], "-") {
		w := words[i]
		i++
		if w == "--" {
			break
		}
		if w == "-R" || w == "--repo" || w == "-h" || w == "--hostname" {
			i++
		}
	}
	if i+1 < len(words) && words[i] == "pr" {
		sub := words[i+1]
		if sub == "create" || sub == "edit" || sub == "merge" || sub == "ready" {
			return sub, i + 2, true
		}
	}
	if i < len(words) && words[i] == "api" {
		hasPulls, hasWrite, isExplicitGet := false, false, false
		for j := i + 1; j < len(words); j++ {
			w := words[j]
			switch {
			case w == "-X" || w == "--method":
				if j+1 < len(words) {
					m := strings.ToUpper(words[j+1])
					isExplicitGet = m == "GET"
					if m == "POST" || m == "PUT" || m == "PATCH" {
						hasWrite = true
					}
					j++
				}
			case strings.HasPrefix(w, "-X=") || strings.HasPrefix(w, "--method="):
				_, m, _ := strings.Cut(w, "=")
				mu := strings.ToUpper(m)
				isExplicitGet = mu == "GET"
				if mu == "POST" || mu == "PUT" || mu == "PATCH" {
					hasWrite = true
				}
			case w == "-f" || w == "-F" || w == "--field" || w == "--raw-field" || w == "--input" ||
				strings.HasPrefix(w, "-f=") || strings.HasPrefix(w, "-F=") || strings.HasPrefix(w, "--field=") || strings.HasPrefix(w, "--raw-field="):
				hasWrite = true
			case !strings.HasPrefix(w, "-") && (strings.Contains(w, "/pulls") || strings.HasSuffix(w, "pulls")):
				hasPulls = true
				if strings.HasSuffix(w, "/merge") {
					hasWrite = true
				}
			}
		}
		if hasPulls && hasWrite && !isExplicitGet {
			return "api", i + 1, true
		}
	}
	return "", 0, false
}
