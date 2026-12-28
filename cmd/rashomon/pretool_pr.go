package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/harness"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// The note before a commit, a push or a pull request: the checks the record
// holds open, said once at the call that takes the work out of the session. It never stops
// the call. The command line and the pull request's words are read in memory
// for this one answer, and nothing keeps them.

// boundaryTextMax is the most of a pull request's words that is read.
const boundaryTextMax = 64 << 10

// atBoundary is the first look at every call, over the payload's bytes with no
// decode and no allocation: whether it may be a commit, a push or a pull
// request.
func atBoundary(p *hookio.Payload) bool {
	return p != nil && (bytes.Contains(p.Raw, []byte("gh pr ")) || bytes.Contains(p.Raw, []byte("pull_request")) ||
		bytes.Contains(p.Raw, []byte("git")) && (bytes.Contains(p.Raw, []byte(" push")) || bytes.Contains(p.Raw, []byte(" commit"))))
}

// printBoundary writes what is said before a call runs: the refusal of a
// trusted rule or of the shield, or the shield's note, else the note before a
// commit, a push or a pull request, where there is one. A hook prints one
// answer, and the first is of the call itself. Its error is always nil: an
// answer that cannot be made is not printed, and the call goes ahead.
func printBoundary(st *store.Store, p *hookio.Payload, id harness.Identity, stdout io.Writer) error {
	noteSubagentPreTool(st, p, time.Now())
	if pretoolConcerns(p) {
		if b := pretoolEnforce(st, p, id, time.Now()); len(b) > 0 {
			fmt.Fprintln(stdout, string(b))
			return nil
		}
	}
	if atBoundary(p) {
		if b := boundaryNote(st, p, id, time.Now()); len(b) > 0 {
			fmt.Fprintln(stdout, string(b))
		}
	}
	return nil
}

// boundaryNote is what the hook prints for a call that is a commit, a push or
// a pull request, nil for any other call and where the record holds no check open.
func boundaryNote(st *store.Store, p *hookio.Payload, id harness.Identity, now time.Time) []byte {
	var c hook.StopCall
	var tool, agentID string
	if p.Strs(hookio.Into(hookio.SessionID, &c.SessionID), hookio.Into(hookio.PromptID, &c.PromptID),
		hookio.Into(hookio.CWD, &c.CWD), hookio.Into(hookio.PermissionMode, &c.PermissionMode),
		hookio.Into(hookio.ToolName, &tool), hookio.Into(hookio.AgentID, &agentID)) != nil {
		return nil
	}
	b, ok := boundaryCall(tool, p.Value(hookio.ToolInput), c.CWD)
	if !ok || c.PromptID == "" || c.CWD == "" {
		return nil
	}
	root := baseline.Key(c.CWD)
	if hook.PromptRecordScope(st) == store.RecordScopeV5 {
		c.Project = root
	}
	run, err := st.ReadRunConsistent(sessionOf(p), hook.SteerReadBudget)
	if err != nil {
		return nil
	}
	env := steerEnv(id, now, st.Root())
	at := run.LastSeq()
	sp := hook.DiscoverSpec(c.CWD, env.ProjectDir, env.ManagedDir, hook.TrustRoot(run, st.Root(), at))
	ctx := hook.PreToolContextAt(st, sp, c, agentID, env)
	if withheld(&ctx) {
		return nil
	}
	var idx *verify.ProjectIndex
	if root != "" {
		idx, _ = verify.ReadIndex(verify.IndexPath(st.Root(), root))
	}
	pt := verify.Point{Kind: b.PointKind(), Seq: at, SessionID: c.SessionID, PromptID: &c.PromptID, StoreRoot: st.Root()}
	if agentID != "" {
		pt.AgentID = &agentID
	}
	b.Script = provenScripts(root, st.Key())
	found := verify.AtBoundary(run, idx, sp, st.Key(), root, pt, now, b)
	if len(found) == 0 {
		return nil
	}
	out := steer.Route(&ctx, found)
	// The line is durable before its note prints (REC-34).
	if st.Flush() != nil {
		return nil
	}
	// Route withheld any channel the client cannot carry, so an error here is
	// a contract break: print nothing.
	note, err := out.MarshalFor(string(steer.EventPreToolUse), ctx.Client)
	if err != nil {
		return nil
	}
	return note
}

// boundaryCall reads a call as a commit, a push or a pull request. A line that
// commits and then pushes or opens a pull request is the latter: the note goes
// out once, for the step that takes the work furthest.
func boundaryCall(tool string, input json.RawMessage, cwd string) (verify.Boundary, bool) {
	if strings.HasPrefix(tool, "mcp__") {
		return mcpBoundary(tool, input)
	}
	line, ok := shape.CommandLine(tool, input, store.MaxCommandBytes)
	if !ok {
		return verify.Boundary{}, false
	}
	cmds, whole := shape.Commands(line)
	commit := false
	for _, c := range cmds {
		commit = commit || gitCommit(c.Words)
		if gitPush(c.Words) {
			return verify.Boundary{}, true
		}
		if ghPullRequest(c.Words) {
			return verify.Boundary{PullRequest: true, Text: pullRequestText(c, line, cwd)}, true
		}
	}
	if whole {
		return verify.Boundary{Commit: commit}, commit
	}
	// A line the reader stops in, as at the `$(cat <<'EOF'` a pull request's
	// body is often written with: the words at the start of a command.
	for _, words := range []string{"gh pr create", "gh pr edit"} {
		if startsCommand(line, words) {
			return verify.Boundary{PullRequest: true, Text: unquoted(line)}, true
		}
	}
	if startsCommand(line, "git push") {
		return verify.Boundary{}, true
	}
	commit = commit || startsCommand(line, "git commit ")
	return verify.Boundary{Commit: commit}, commit
}

var mcpPROnce struct {
	sync.Once
	keys *jsonscan.KeySet
}

func mcpPRKeys() *jsonscan.KeySet {
	mcpPROnce.Do(func() { mcpPROnce.keys = jsonscan.NewFoldKeySet("title", "body") })
	return mcpPROnce.keys
}

func mcpPRText(buf []byte, s jsonscan.Span) string {
	if s.Kind != jsonscan.String {
		return ""
	}
	b, _, err := jsonscan.Head(buf, s, boundaryTextMax, nil)
	if err != nil {
		return ""
	}
	return string(b)
}

// mcpBoundary is an MCP server's pull request tool that writes one.
func mcpBoundary(tool string, input json.RawMessage) (verify.Boundary, bool) {
	name := tool[strings.LastIndex(tool, "__")+2:]
	verb, rest, _ := strings.Cut(name, "_")
	if !strings.Contains(rest, "pull_request") || !slices.Contains([]string{"create", "update", "edit", "merge"}, verb) {
		return verify.Boundary{}, false
	}
	var spans [2]jsonscan.Span
	var title, body string
	if jsonscan.Top(input, mcpPRKeys(), spans[:]) == nil {
		title, body = mcpPRText(input, spans[0]), mcpPRText(input, spans[1])
	}
	return verify.Boundary{PullRequest: true, Text: capped(title + "\n\n" + body)}, true
}

// gitPush reports `git push`, past git's own options, that is no dry run.
func gitPush(words []string) bool {
	return verify.GitVerb(words) == "push" && !slices.Contains(words, "--dry-run") && !slices.Contains(words, "-n")
}

// gitCommit reports `git commit`, past git's own options, that is no dry run.
// A commit with -n (--no-verify) skips hooks and still counts as a commit.
func gitCommit(words []string) bool {
	if verify.GitVerb(words) != "commit" {
		return false
	}
	for _, w := range words {
		if w == "--dry-run" {
			return false
		}
	}
	return true
}

// ghPullRequest reports `gh pr create` and `gh pr edit`.
func ghPullRequest(words []string) bool {
	return len(words) > 2 && path.Base(words[0]) == "gh" && words[1] == "pr" && (words[2] == "create" || words[2] == "edit")
}

// pullRequestText is the title and body c's options carry, the body's file
// read where one is named. A value the shell expands is read from the line.
func pullRequestText(c shape.Command, line, cwd string) []byte {
	var text []string
	for i := 3; i < len(c.Words); i++ {
		option, value, joined := strings.Cut(c.Words[i], "=")
		at := i
		if !joined {
			if at++; at >= len(c.Words) {
				break
			}
			value = c.Words[at]
		}
		switch option {
		case "--title", "-t", "--body", "-b":
			if at < len(c.Expands) && c.Expands[at] {
				return unquoted(line)
			}
			// A body typed on one line writes its line ends as \n.
			text = append(text, strings.ReplaceAll(value, `\n`, "\n"))
		case "--body-file", "-F":
			text = append(text, bodyFile(value, cwd))
		default:
			continue
		}
		i = at
	}
	return capped(strings.Join(text, "\n\n"))
}

// bodyFile is the text of the file a pull request's body is read from, "" for
// standard input and for what is no regular file (regfile.Open, which checks
// the file it opened and never waits on a named pipe).
func bodyFile(name, cwd string) string {
	if !filepath.IsAbs(name) {
		name = filepath.Join(cwd, name)
	}
	f, err := regfile.Open(name)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	b, _ := io.ReadAll(io.LimitReader(f, boundaryTextMax))
	return string(b)
}

func capped(s string) []byte { return []byte(s[:min(len(s), boundaryTextMax)]) }

// unquoted is a whole line as text: its double quotes are the shell's, and the
// claim reader passes over what a message quotes.
func unquoted(line string) []byte { return capped(strings.ReplaceAll(line, `"`, "\n")) }

// startsCommand reports words where a command can start in line: at its start,
// or past a separator, never inside another command's quoted text.
func startsCommand(line, words string) bool {
	for from := 0; ; {
		i := strings.Index(line[from:], words)
		if i < 0 {
			return false
		}
		before := strings.TrimRight(line[:from+i], " \t")
		if before == "" || strings.ContainsRune(";&|\n(", rune(before[len(before)-1])) {
			return true
		}
		from += i + len(words)
	}
}

// provenScripts names a recorded command by the project's script a plain run
// of which has its digest. The record holds no command line, and the digest is
// keyed, so the name is proven by making it again from the program the record
// does hold: a run with arguments has another digest and is not named. The
// files are listed once, at the first command asked for, and each command is
// answered once.
func provenScripts(root string, key []byte) func(program, digest string) string {
	return provenBy(root, key, func() []string { return checkScripts(root) }, isPlainRun)
}

// provenCheckScripts is provenScripts for the checks a turn ends with open,
// which it must not guess at: the files are scripts alone (repoCheckScripts),
// a command that only names a file is a run of none (isPlainCheckRun), and so
// is one that ran in another folder than the project's, where the same words
// name another file. A location not known ("") is not held against a run. gone
// is files the record says were removed: one that was a check still names the
// run of it.
func provenCheckScripts(root string, key []byte, gone ...string) func(program, digest, cwdDigest string) string {
	named := provenBy(root, key, func() []string { return repoCheckScripts(root, gone) }, isPlainCheckRun)
	rootCWD := ""
	return func(program, digest, cwdDigest string) string {
		if rootCWD == "" {
			rootCWD = shape.CWDDigest(key, root)
		}
		if cwdDigest != "" && cwdDigest != rootCWD {
			return ""
		}
		return named(program, digest)
	}
}

// provenBy is the answer both give: the first file of list, asked for once and
// only when a command is, that ran says the command is a plain run of. Nothing
// is read where no command is asked for.
func provenBy(root string, key []byte, list func() []string, ran func(root string, key []byte, program, file, digest string) bool) func(program, digest string) string {
	var files []string
	var memo map[string]string
	return func(program, digest string) string {
		if root == "" {
			return ""
		}
		if memo == nil {
			files, memo = list(), map[string]string{}
		}
		asked := program + "\x00" + digest
		name, ok := memo[asked]
		if !ok {
			if i := slices.IndexFunc(files, func(file string) bool {
				return ran(root, key, program, file, digest)
			}); i >= 0 {
				name = files[i]
			}
			memo[asked] = name
		}
		return name
	}
}

// isPlainRun reports digest as that of program running file with no arguments,
// from the project's folder or from anywhere after a cd to it.
func isPlainRun(root string, key []byte, program, file, digest string) bool {
	_, ok := plainRunShape(root, key, program, file, digest)
	return ok
}

// isPlainCheckRun is isPlainRun for a command that can be a check: the file
// itself, whatever its extension, or what runs a script (mayRunScript) on a
// line read as a launch. Another program, such as a linter, `cat` or `rm`, only names the file, and
// no digest is made for it.
func isPlainCheckRun(root string, key []byte, program, file, digest string) bool {
	base := path.Base(program)
	if base != path.Base(file) && !mayRunScript(base) {
		return false
	}
	s, ok := plainRunShape(root, key, program, file, digest)
	return ok && (s.HookLaunch() || base == path.Base(file) || base == "node" || base == "perl")
}

// mayRunScript reports a program that runs the file its first word names.
func mayRunScript(base string) bool {
	switch base {
	case "sh", "bash", "zsh", "dash", "ksh", "node", "perl":
		return true
	}
	return strings.HasPrefix(base, "pyt")
}

// plainRunShape is the shape of the plain run of file by program that has
// digest, false for none.
func plainRunShape(root string, key []byte, program, file, digest string) (shape.Shape, bool) {
	for _, line := range plainRuns(program, file) {
		for _, l := range []string{line, "cd " + root + " && " + line} {
			in, err := json.Marshal(map[string]string{"command": l})
			if err != nil {
				continue
			}
			if s := shape.Derive("Bash", in, key); s.Digest == digest {
				return s, true
			}
		}
	}
	return shape.Shape{}, false
}

// repoCheckScripts is the script files in the places a project keeps its
// checks, and those of gone that were in a folder of scripts. A file in such a
// folder is a script by an extension that is not a document's or data's
// (isNonScriptExt), or with none by its first two bytes; one in the project's
// own folder by its first two bytes alone (rootScripts). bin is not among the
// places: what it holds is built, or is the program itself.
func repoCheckScripts(root string, gone []string) []string {
	var out []string
	dirs := []string{"scripts", "script", "tools", "ci"}
	for _, dir := range dirs {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if len(out) == checkScriptsMax {
				return out
			}
			file, ext := path.Join(dir, e.Name()), path.Ext(e.Name())
			if e.Type().IsRegular() && (ext != "" && !isNonScriptExt(ext) || ext == "" && hasShebang(filepath.Join(root, file))) {
				out = append(out, file)
			}
		}
	}
	out = append(out, rootScripts(root)...)
	for _, file := range gone {
		if slices.Contains(dirs, path.Dir(file)) && !isNonScriptExt(path.Ext(file)) && !slices.Contains(out, file) {
			out = append(out, file)
		}
	}
	return out[:min(len(out), checkScriptsMax)]
}

// rootEntriesMax and rootOpensMax bound what rootScripts looks at: the files
// of the project's own folder, and those of them it opens.
const (
	rootEntriesMax = 32
	rootOpensMax   = 16
)

// rootScripts is the files of the project's own folder whose first two bytes
// name an interpreter, the one sign read there, since anything may stand in it.
func rootScripts(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	seen, opened := 0, 0
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		if seen == rootEntriesMax || opened == rootOpensMax {
			break
		}
		seen++
		if isNonScriptExt(path.Ext(e.Name())) {
			continue
		}
		opened++
		if hasShebang(filepath.Join(root, e.Name())) {
			out = append(out, e.Name())
		}
	}
	return out
}

// isNonScriptExt reports the extension of a document or of data, which no
// interpreter runs.
func isNonScriptExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".json", ".md", ".txt", ".yaml", ".yml", ".toml", ".xml", ".csv", ".ini", ".cfg", ".conf", ".lock", ".html", ".css",
		".sql", ".svg", ".png", ".jpg", ".gif", ".golden", ".sum", ".mod", ".log":
		return true
	}
	return false
}

// hasShebang reports a file whose first two bytes name an interpreter.
func hasShebang(name string) bool {
	f, err := regfile.Open(name)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var head [2]byte
	_, err = io.ReadFull(f, head[:])
	return err == nil && string(head[:]) == "#!"
}

// checkScriptsMax bounds the files provenScripts and provenCheckScripts digest.
const checkScriptsMax = 64

// checkScripts is the files in the places a project keeps its checks.
func checkScripts(root string) []string {
	var out []string
	for _, dir := range []string{"scripts", "script", "tools", "ci", "bin", "."} {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if len(out) == checkScriptsMax {
				return out
			}
			if e.Type().IsRegular() {
				out = append(out, path.Join(dir, e.Name()))
			}
		}
	}
	return out
}

// plainRuns is the ways program runs file with no arguments: as the file
// itself, or as what reads it.
func plainRuns(program, file string) []string {
	own := "./" + file
	if path.Base(program) == path.Base(file) {
		return []string{own, file}
	}
	return []string{program + " " + file, program + " " + own}
}
