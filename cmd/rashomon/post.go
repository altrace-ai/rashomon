package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/directive"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/session"
	"github.com/altrace-ai/rashomon/v2/internal/harness"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/safe"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// cmdPost handles one PostToolUse invocation, under the same rule as hook: it
// is invoked by Claude Code and it always succeeds. Once the record is
// durable it runs the steer step and prints what the step returns, the one
// line it writes to stdout; a record that may be lost is not cited, so after
// a failed Flush the step does not run (card 2.3 R1).
//
// A declaration is a request. This is what closes it: the record that the call
// the agent asked for went on to run.
func cmdPost(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// Guarded whole, for the reason given in cmdHook.
	return guardedHook(stderr, func() error {
		hook.IgnoreBrokenPipe()
		sig := hook.WatchSignals()
		defer sig.Stop()

		payload, in, standDown, id := claudeHostGuard(stdin)
		if standDown {
			return nil
		}

		if checkPaused(args, in(), store.PhasePost, stderr) {
			return nil
		}

		st := openForHook(args, stderr)
		if st == nil {
			return nil
		}
		if standsDown(args, st, stderr) {
			return nil
		}

		p := hook.NewPost(st, time.Now)
		// Group commit, as in cmdHook.
		st.DeferDurability()
		// See cmdHook's own comment on payload != nil.
		captureErr := safe.Guard(func() error {
			if payload != nil {
				return p.CapturePayload(payload)
			}
			return p.Capture(in())
		})
		// As in cmdHook: Guard is for Close's panic, and a coverage record
		// Close did not write reads as its absence (H-10).
		_ = safe.Guard(func() error { p.Close(sig, captureErr); return nil })
		markFired(st, sessionOf(payload), postEvent(payload))
		if err := safe.Guard(p.Flush); err != nil {
			fmt.Fprintln(stderr, flushLostLine)
			return nil
		}
		env := steerEnv(id, time.Now(), st.Root())
		call, _ := p.Call()
		kind := postKindOf(call.Tool)
		switch kind {
		case postReads:
			env.Join, _ = blastDeltaJoin(st, p, env)
		case postActs:
			env.Join = editJoins(st, p, env)
		}
		// An approved lesson at its trigger ranks below both (learned-fact's
		// priority), as at the prompt (learn_deliver.go).
		transcript, _ := payloadTranscript(payload)
		foldPostQueued(st, payload, transcript)
		env.Join = append(env.Join, learnJoin(st, p, env, transcript)...)
		if kind == postActs {
			env.Join = append(env.Join, guardrailJoin(st, p, env)...)
			env.Join = append(env.Join, peerEditJoin(st, p, env, payload)...)
			env.Join = append(env.Join, directiveJoin(st, p, env)...)
		}
		if b := p.Steer(env); len(b) > 0 {
			fmt.Fprintln(stdout, string(b))
		}
		return nil
	})
}

// postKind is what a tool's post is asked: nothing of the project for a search,
// what depends on the lines for a read, and every check for a call that may have
// changed something.
type postKind uint8

const (
	postActs postKind = iota
	postReads
	postSearches
)

// postKindOf is tool's kind. A tool not named here may have changed something.
func postKindOf(tool string) postKind {
	switch tool {
	case "Grep", "Glob", "LS", "ToolSearch", "TodoWrite":
		return postSearches
	case "Read":
		return postReads
	}
	return postActs
}

// editJoins is what a call that may have changed code is told of it. A breaking
// change of a contract is told alone. Else the unit's brief is said where the
// session keeps one, and where it keeps none the dependents of the symbol
// edited are (blastDeltaJoin); with neither, unitBriefJoin reads the unit or
// counts its miss. Contract delta and conflict outrank unit brief by priority
// (card m2-seam1 D6).
func editJoins(st *store.Store, p *hook.Post, env hook.SteerEnv) []steer.Finding {
	var cdFound, about []steer.Finding
	if !p.IsInertEdit() {
		var breaking, told bool
		if cdFound, breaking = contractDeltaJoin(st, p, env); !breaking {
			kept := unitBriefKept(st, p)
			if kept {
				if about = unitBriefJoin(st, p, env); len(about) > 0 {
					cdFound = nil
				}
			}
			if len(about) == 0 {
				about, told = blastDeltaJoin(st, p, env)
				if !told && !kept {
					if about = unitBriefJoin(st, p, env); len(about) > 0 {
						cdFound = nil
					}
				}
			}
		}
	}
	return append(append(cdFound, conflictJoin(st, p, env)...), about...)
}

// foldPostQueued is foldQueuedDirectives after a tool call of the main
// agent's. A subagent's call names the subagent's own transcript, or the
// session's while its main agent waits, and nothing is queued to it.
func foldPostQueued(st *store.Store, payload *hookio.Payload, transcript string) {
	if payload == nil {
		return
	}
	if agentID, _ := payload.Str(hookio.AgentID); agentID != "" {
		return
	}
	promptID, _ := payload.Str(hookio.PromptID)
	cwd, _ := payload.Str(hookio.CWD)
	_ = safe.Guard(func() error {
		foldQueuedDirectives(st, sessionOf(payload), promptID, keyOf(cwd), transcript, time.Now())
		return nil
	})
}

// payloadTranscript is the payload's transcript_path, "" with no payload or
// none in it.
func payloadTranscript(payload *hookio.Payload) (string, bool) {
	if payload == nil {
		return "", false
	}
	s, err := payload.Str(hookio.TranscriptPath)
	return s, err == nil && s != ""
}

// openPostView opens the index under root for a post's few lookups: the binary
// index, and where the repository has none, the records of a small one. An
// index of another shape is not read at a post.
func openPostView(root string) (graph.View, graph.Header, bool) {
	path := filepath.Join(root, filepath.FromSlash(graph.GraphFile))
	hdr, err := graph.ReadIndexHeader(path)
	if err != nil || hdr.Rev.Commit == "" {
		return nil, hdr, false
	}
	if hdr.Ridx != "" || hdr.Schema == graph.SchemaRidx {
		rv, ok := openRidxOf(root, hdr)
		if !ok {
			return nil, hdr, false
		}
		return rv, hdr, true
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() > blastRecordsMax {
		return nil, hdr, false
	}
	s, hdr, err := graph.LoadFile(root)
	if err != nil {
		return nil, hdr, false
	}
	return s, hdr, true
}

// unitBriefKept reports whether the session keeps a brief of the unit the call
// landed in.
func unitBriefKept(st *store.Store, p *hook.Post) bool {
	e, ok := p.LandedGoEdit()
	if !ok || st == nil {
		return false
	}
	unit, ok := e.Unit()
	if !ok {
		return false
	}
	_, err := os.Lstat(filepath.Join(graph.UnitBriefDir(st.Root(), e.Session), graph.UnitBriefFileName(e.Root, unit)))
	return err == nil
}

// directiveJoin tells the agent of a call that goes against what the person
// asked to stand in this session (directive.ProjectRules). It is advice at the
// post and blocks nothing: the refusal, where there is one, is PreToolUse's.
func directiveJoin(st *store.Store, p *hook.Post, env hook.SteerEnv) []steer.Finding {
	if st == nil || p == nil {
		return nil
	}
	cf, ok := p.Call()
	if !ok || cf.Failed || cf.Interrupted || cf.Session == "" {
		return nil
	}
	call := verify.RuleCall{Seq: cf.Seq, ToolName: cf.Tool, CWD: cf.Cwd, ToolUseID: cf.ToolUseID}
	switch cf.Tool {
	case "Bash":
		call.Command, _ = shape.CommandLine(cf.Tool, cf.Input, store.MaxCommandBytes)
	case "Edit", "MultiEdit", "Write", "NotebookEdit":
		if name := shape.DeclaredPath(cf.Tool, cf.Input); name != nil {
			call.FilePath = *name
		}
	}
	if call.Command == "" && call.FilePath == "" || p.Unheard(env) || !directiveHeard(env, cf.AgentID) {
		return nil
	}
	rules := directive.ProjectRules(session.LoadFrontier(st, cf.Session).Directives)
	if len(rules) == 0 {
		return nil
	}
	call.Project = baseline.Key(cf.Cwd)
	at := verify.Point{Seq: cf.Seq, SessionID: cf.Session, StoreRoot: st.Root()}
	if cf.AgentID != "" {
		at.AgentID = &cf.AgentID
	}
	view := verify.RulesAtCall(&spec.Compiled{Trust: spec.Builtin, Rules: rules}, call, at, string(steer.EventPostToolUse))
	var out []steer.Finding
	for _, f := range view.Findings {
		if f.Pattern == pattern.PlatformRule || f.Pattern == pattern.Integrity {
			f.MaxLevel, f.StopForm = steer.LevelNudge, steer.StopFormNone
			out = append(out, f)
		}
	}
	return out
}

// directiveHeard reports whether the policy sends a standing directive's note at
// this post, over the channels the client carries there.
func directiveHeard(env hook.SteerEnv, agentID string) bool {
	version, source := steer.ClientVersion(env.AIAgent)
	can := steer.CapsFor(string(steer.EventPostToolUse), steer.Client{Version: version, Source: source,
		MirrorInBand: env.MirrorInBand, Subagent: agentID != "",
		ClaudeHarness: env.HarnessID == string(harness.ClaudeCode) || env.HarnessID == string(harness.ClaudeCodePresumed)})
	v := steer.Violation{RuleID: "session-directive", Source: "directive", Certainty: steer.CertHeuristic,
		Severity: steer.SevAdvisory, Trusted: true, AgentID: agentID}
	return steer.DecideIntervention(v, steer.StagePostTool, can) == steer.ActionAdvisoryNudge
}

// lineRange is an inclusive 1-based line interval [from, to] in the current file.
type lineRange struct{ from, to int }

// goDeclSpans parses cur as Go source when a resolver's overlay omits line/end
// attributes, returning qualified declaration name -> [startLine, endLine].
func goDeclSpans(cur []byte) map[string][2]int {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", cur, 0)
	if err != nil || f == nil {
		return nil
	}
	out := make(map[string][2]int, len(f.Decls))
	span := func(pos, end token.Pos) [2]int {
		return [2]int{fset.PositionFor(pos, false).Line, fset.PositionFor(end, false).Line}
	}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name == nil {
				continue
			}
			name := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) > 0 {
				recv := goRecvTypeName(d.Recv.List[0].Type)
				if recv == "" {
					continue
				}
				name = recv + "." + name
			}
			out[name] = span(d.Pos(), d.End())
		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				for _, sp := range d.Specs {
					ts, ok := sp.(*ast.TypeSpec)
					if !ok || ts.Name == nil {
						continue
					}
					if len(d.Specs) == 1 {
						out[ts.Name.Name] = span(d.Pos(), d.End())
					} else {
						out[ts.Name.Name] = span(ts.Pos(), ts.End())
					}
				}
			case token.CONST, token.VAR:
				for _, sp := range d.Specs {
					vs, ok := sp.(*ast.ValueSpec)
					if !ok {
						continue
					}
					s := span(vs.Pos(), vs.End())
					if len(d.Specs) == 1 {
						s = span(d.Pos(), d.End())
					}
					for _, id := range vs.Names {
						if id != nil && id.Name != "_" {
							out[id.Name] = s
						}
					}
				}
			}
		}
	}
	return out
}

func goRecvTypeName(expr ast.Expr) string {
	for expr != nil {
		switch t := expr.(type) {
		case *ast.Ident:
			return t.Name
		case *ast.StarExpr:
			expr = t.X
		case *ast.ParenExpr:
			expr = t.X
		case *ast.IndexExpr:
			expr = t.X
		case *ast.IndexListExpr:
			expr = t.X
		default:
			return ""
		}
	}
	return ""
}

// changedRanges returns disjoint 1-based inclusive line intervals in now that
// differ from was (nil when bytes.Equal(was, now)). Multi-hunk edits keep each
// changed hunk separate rather than spanning untouched functions in between.
func changedRanges(was, now []byte) []lineRange {
	if bytes.Equal(was, now) {
		return nil
	}
	a, b := splitDiffLines(was), splitDiffLines(now)
	if len(b) == 0 {
		return nil
	}
	head := 0
	for head < len(a) && head < len(b) && bytes.Equal(a[head], b[head]) {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && bytes.Equal(a[len(a)-1-tail], b[len(b)-1-tail]) {
		tail++
	}
	aMid, bMid := a[head:len(a)-tail], b[head:len(b)-tail]
	if len(aMid) == 0 && len(bMid) == 0 {
		return []lineRange{{len(b), len(b)}}
	}
	pairs, ok := myersMatches(aMid, bMid, 512)
	if !ok {
		from := min(head+1, len(b))
		return []lineRange{{from, max(from, len(b)-tail)}}
	}
	var raw []lineRange
	prevA, prevB := -1, -1
	emitGap := func(nextA, nextB int) {
		switch {
		case nextB > prevB+1:
			raw = append(raw, lineRange{head + prevB + 2, head + nextB})
		case nextA > prevA+1:
			pos := min(max(head+nextB+1, 1), len(b))
			raw = append(raw, lineRange{pos, pos})
		}
		prevA, prevB = nextA, nextB
	}
	for _, p := range pairs {
		emitGap(p[0], p[1])
	}
	emitGap(len(aMid), len(bMid))
	var out []lineRange
	for _, r := range raw {
		if n := len(out); n > 0 && r.from <= out[n-1].to {
			out[n-1].to = max(out[n-1].to, r.to)
		} else {
			out = append(out, r)
		}
	}
	return out
}

func splitDiffLines(p []byte) [][]byte {
	if len(p) == 0 {
		return nil
	}
	return bytes.Split(bytes.TrimSuffix(p, []byte{'\n'}), []byte{'\n'})
}

func myersMatches(a, b [][]byte, maxD int) ([][2]int, bool) {
	n, m := len(a), len(b)
	if n == 0 || m == 0 {
		return nil, true
	}
	limit := min(n+m, maxD)
	off := n + m
	v := make([]int, 2*off+1)
	var trace [][]int
	foundD := -1
	for d := 0; d <= limit; d++ {
		snap := make([]int, 2*d+1)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && bytes.Equal(a[x], b[y]) {
				x++
				y++
			}
			v[off+k] = x
			snap[k+d] = x
			if x >= n && y >= m {
				foundD = d
				break
			}
		}
		trace = append(trace, snap)
		if foundD >= 0 {
			break
		}
	}
	if foundD < 0 {
		return nil, false
	}
	var rev [][2]int
	x, y := n, m
	for d := foundD; d > 0; d-- {
		prev := trace[d-1]
		k := x - y
		var prevK int
		if k == -d || (k != d && prev[k-1+(d-1)] < prev[k+1+(d-1)]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := prev[prevK+(d-1)]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x--
			y--
			rev = append(rev, [2]int{x, y})
		}
		x, y = prevX, prevY
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, [2]int{x, y})
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev, true
}
