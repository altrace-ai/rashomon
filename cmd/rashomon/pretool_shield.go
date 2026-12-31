package main

import (
	"bytes"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/harness"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/shield"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// What is enforced before a call (contract C4): a trusted spec rule the call
// would break is refused by default, the main agent's, a subagent's and claude
// -p's alike, and a command or an edit no later call takes back
// (internal/shield) is told to the agent, and refused where the person turned
// the shield on. The command line, the edit and the files it is judged by are
// read in memory for this one answer. What is kept is the refusal's rule_hit,
// which holds the rule's id and its source's digest, and a note's own steer
// line, which holds the rule and fixed words.

const (
	// maxShieldFile is the longest file read to judge a call: a dotenv file,
	// or a state, whose size follows the infrastructure it describes.
	maxShieldFile = 4 << 20
	// shieldLift ends a refusal: what the agent can do about it is ask.
	shieldLift = ". The person running this session turned the shield on, and only they can lift it, with rashomon shield off in a terminal of their own."
	// shieldSourceDigest is the source_digest of a shield finding's rule_hit:
	// no spec file declares it.
	shieldSourceDigest = "builtin:shield"
)

// shieldConcerns is the first look at every call, with no decode and no
// allocation: whether the shield could find anything in it.
func shieldConcerns(p *hookio.Payload) bool {
	return p != nil && shield.Hint(p.Value(hookio.ToolName), p.Value(hookio.ToolInput))
}

// pretoolConcerns is the first look for every regime that can refuse a call:
// what the shield could find, or a tool a spec's rule can name. It allocates
// nothing.
func pretoolConcerns(p *hookio.Payload) bool {
	if p == nil {
		return false
	}
	switch string(p.Value(hookio.ToolName)) {
	case `"Bash"`, `"Edit"`, `"MultiEdit"`, `"Write"`, `"NotebookEdit"`:
		return true
	}
	return isStrikeMCPHandoffBytes(p.Value(hookio.ToolName)) || shieldConcerns(p)
}

// pretoolAt is one call as every regime before it reads it: the payload's
// fields and the project they stand in.
type pretoolAt struct {
	hook.StopCall
	tool, agentID, root string
	toolUseID           string
	input               []byte
	id                  harness.Identity
	now                 time.Time
}

// pretoolEnforce is what the hook prints for a call a trusted rule or the
// shield names, nil for any other.
func pretoolEnforce(st *store.Store, p *hookio.Payload, id harness.Identity, now time.Time) []byte {
	at := pretoolAt{id: id, now: now}
	if p.Strs(hookio.Into(hookio.SessionID, &at.SessionID), hookio.Into(hookio.PromptID, &at.PromptID),
		hookio.Into(hookio.CWD, &at.CWD), hookio.Into(hookio.PermissionMode, &at.PermissionMode),
		hookio.Into(hookio.ToolName, &at.tool), hookio.Into(hookio.AgentID, &at.agentID),
		hookio.Into(hookio.ToolUseID, &at.toolUseID)) != nil || at.CWD == "" {
		return nil
	}
	at.input, at.root = p.Value(hookio.ToolInput), baseline.Key(at.CWD)
	if b := specDeny(st, &at); len(b) > 0 {
		return b
	}
	if b := pretoolStrikeDeny(st, &at); len(b) > 0 {
		return b
	}
	if raw := rawEditPath(at.tool, at.input); shieldConcerns(p) || (raw != "" && isSymlinkEdit(at.root, at.CWD, raw)) || bashNeedsShield(at.tool, at.input, at.root, at.CWD) {
		if b := shieldNote(st, &at); len(b) > 0 {
			return b
		}
	}
	return pretoolFenceNote(st, &at)
}

// pretoolContext is the steer context of the call under sp and env.
func (at *pretoolAt) pretoolContext(st *store.Store, sp *spec.Compiled, env hook.SteerEnv) steer.Context {
	c := at.StopCall
	if hook.PromptRecordScope(st) == store.RecordScopeV5 {
		c.Project = at.root
	}
	return hook.PreToolContextAt(st, sp, c, at.agentID, env)
}

// denied is the refusal of the call for v, nil where the policy
// (steer.DecideIntervention) refuses nothing. How certain v is, is the
// caller's to say: one that says nothing refuses nothing. Its rule_hit, under
// ruleID and at no landed seq, and the pretool_denied that names the call are
// durable before it prints (REC-34). One that could not be written does not let
// the call through: the refusal is what the person asked for, and the record
// only tells of it. An id over the cap is no key a declaration was kept under,
// so it leaves the rule_hit alone.
func (at *pretoolAt) denied(st *store.Store, client steer.Client, v steer.Violation, ruleID, sourceDigest, said, lift string) []byte {
	event := string(steer.EventPreToolUse)
	v.AgentID = at.agentID
	if steer.DecideIntervention(v, steer.StagePreTool, steer.CapsFor(event, client)) != steer.ActionPreToolDeny {
		return nil
	}
	out := steer.Output{SystemMessage: said, Decision: &steer.PreDecision{Ask: false, Reason: said + lift}}
	b, err := out.MarshalFor(event, client)
	if err != nil {
		return nil
	}
	_ = st.AppendRecord(at.SessionID, store.NewRuleHit(at.SessionID, event, ruleID, sourceDigest, 0, at.now.UnixMilli()))
	if at.toolUseID != "" && len(at.toolUseID) <= store.MaxIDBytes {
		_ = st.AppendRecord(at.SessionID, store.NewPretoolDenied(at.SessionID, at.toolUseID, ruleID, v.Source, sourceDigest, at.now.UnixMilli()))
	}
	_ = st.Flush()
	return b
}

// pretoolSeverity is the severity of dr before a call runs: a protected path is
// a hard control refused before the tool runs; every other rule is an
// obligation judged on the landed call and held at Stop.
func pretoolSeverity(dr *spec.DeclaredRule) steer.Severity {
	if dr.Rule.Kind == string(spec.ProtectPath) {
		return steer.SevHardControl
	}
	return steer.SevObligation
}

// specDeny is the refusal of a call a trusted rule names. The spec is read with
// no trust binding first: a call in a project with no such rule, or one none of
// them names, reads nothing of the record. Only a call one names has the run
// read, for whether this session wrote its own binding (hook.TrustRoot), and
// the spec read again under the answer. What the person said in a prompt is no
// rule here: it is read by a heuristic, and a heuristic refuses no call.
func specDeny(st *store.Store, at *pretoolAt) []byte {
	projectDir, managedDir := specDirs()
	sp := hook.DiscoverSpecIn(at.CWD, at.root, projectDir, managedDir, st.Root(), hook.TrustedRoot{})
	if sp == nil || !slices.ContainsFunc(sp.Rules, func(dr spec.DeclaredRule) bool {
		return dr.Rule.ID != "" && pretoolSeverity(&dr) == steer.SevHardControl
	}) {
		return nil
	}
	call := readPretoolCall(at)
	if len(call.broken(sp)) == 0 {
		return nil
	}
	env := steerEnv(at.id, at.now, st.Root())
	if env.Arm == steer.ArmOff {
		return nil
	}
	if run, err := st.ReadRunConsistent(at.SessionID, hook.SteerReadBudget); err == nil {
		sp = hook.DiscoverSpecAt(at.CWD, at.root, projectDir, managedDir, hook.TrustRoot(run, st.Root(), run.LastSeq()))
	}
	broken := call.broken(sp)
	if len(broken) == 0 {
		return nil
	}
	ctx := at.pretoolContext(st, sp, env)
	for _, dr := range broken {
		trust := sp.TrustOf(dr.Source)
		digest := dr.ID // an implied rule has no file: its slot names it ("builtin:task-file")
		if dr.Source >= 0 && dr.Source < len(sp.Sources) {
			digest = sp.Sources[dr.Source].Digest
		}
		said := "rashomon rule " + dr.Rule.ID + " refuses this call: " + strings.TrimRight(dr.Rule.Why, ". ")
		lift := ". The rule is in a spec the person running this session trusts, and only they can lift it."
		if dr.Source == spec.SourceImplied {
			lift = ". The rule is rashomon's own, and only the person running this session can make the change."
		}
		if dr.Rule.Alternative != "" {
			lift = ". Instead: " + strings.TrimRight(dr.Rule.Alternative, ". ") + lift
		}
		v := steer.Violation{RuleID: policyID(dr.Rule.ID), Source: steer.SourceSpec, Severity: pretoolSeverity(dr),
			Certainty: steer.CertDeterministic, Trusted: trust == spec.Trusted || trust == spec.Managed || trust == spec.Builtin}
		if b := at.denied(st, ctx.Client, v, dr.Rule.ID, digest, said, lift); len(b) > 0 {
			return b
		}
	}
	return nil
}

// policyID is a spec rule's id in the form a violation is named by
// (steer.ValidRuleID): a spec's id may hold a dot or an underscore, and one that
// reads as a secret still enforces its rule. The record holds the rule's own.
func policyID(id string) string {
	id = strings.NewReplacer(".", "-", "_", "-").Replace(id)
	if !steer.ValidRuleID(id) {
		return "spec-rule"
	}
	return id
}

// pretoolCall is what a call says it will do, read once for every rule: a
// shell line's commands, and the project's files it writes or moves by name.
type pretoolCall struct {
	cmds   []shape.Command
	writes []pretoolWrite
}

// pretoolWrite is one file a call will write and how, in protect_path's modes.
type pretoolWrite struct{ rel, mode string }

func readPretoolCall(at *pretoolAt) *pretoolCall {
	c := &pretoolCall{}
	if line, ok := shape.CommandLine(at.tool, at.input, store.MaxCommandBytes); ok {
		c.cmds, _ = shape.Commands(line)
		targets, _ := shape.WrittenPaths(at.tool, at.input)
		for _, name := range targets {
			c.write(at, name, true)
		}
		for _, src := range mvSources(c.cmds) {
			for _, rel := range allProjectRels(at.root, at.CWD, src) {
				if !slices.Contains(c.writes, pretoolWrite{rel, "delete"}) {
					c.writes = append(c.writes, pretoolWrite{rel, "delete"})
				}
			}
		}
		return c
	}
	if name := shape.DeclaredPath(at.tool, at.input); name != nil {
		c.write(at, *name, false)
	}
	return c
}

// mvSources are the non-flag source operands of any mv command in cmds: shape's
// WrittenPaths reports mv's destination, while moving a protected file away
// deletes it from its path.
func mvSources(cmds []shape.Command) []string {
	var out []string
	for _, cmd := range cmds {
		if len(cmd.Words) < 3 || path.Base(cmd.Words[0]) != "mv" {
			continue
		}
		var ops []string
		endFlags, targetFlag := false, false
		for i := 1; i < len(cmd.Words); i++ {
			w := cmd.Words[i]
			if !endFlags && w == "--" {
				endFlags = true
				continue
			}
			if !endFlags && strings.HasPrefix(w, "-") && w != "-" {
				if w == "-t" || w == "--target-directory" {
					targetFlag = true
					i++
				} else if strings.HasPrefix(w, "--target-directory=") {
					targetFlag = true
				} else if w == "-S" || w == "--suffix" {
					i++
				}
				continue
			}
			if i >= len(cmd.Expands) || !cmd.Expands[i] {
				ops = append(ops, w)
			}
		}
		if targetFlag {
			out = append(out, ops...)
		} else if len(ops) >= 2 {
			out = append(out, ops[:len(ops)-1]...)
		}
	}
	return out
}

// write adds the file name to what the call writes, where it is the project's.
func (c *pretoolCall) write(at *pretoolAt, name string, shell bool) {
	rels := allProjectRels(at.root, at.CWD, name)
	if len(rels) == 0 {
		return
	}
	for _, rel := range rels {
		w := pretoolWrite{rel, "modify"}
		info, err := os.Lstat(filepath.Join(at.root, filepath.FromSlash(rel)))
		switch {
		case shell && c.names("rm", name):
			w.mode = "delete"
		case err != nil:
			w.mode = "create"
		case shell && info.IsDir() && c.names("mkdir", name):
			continue // it is there already, and nothing in it changes
		}
		if !slices.Contains(c.writes, w) {
			c.writes = append(c.writes, w)
		}
	}
}

func allProjectRels(root, cwd, name string) []string {
	return shield.CollectProjectRels(
		func() (string, bool) { return projectRel(root, cwd, name) },
		func() (string, bool) {
			return shield.DeclaredProjectRel(root, resolveFilePath(root), cwd, baseline.Resolve(cwd), name)
		},
	)
}

// names reports a command of the line that runs program with name as a word.
func (c *pretoolCall) names(program, name string) bool {
	return slices.ContainsFunc(c.cmds, func(cmd shape.Command) bool {
		return len(cmd.Words) > 1 && path.Base(cmd.Words[0]) == program &&
			slices.ContainsFunc(cmd.Words[1:], func(w string) bool { return path.Base(w) == path.Base(name) })
	})
}

// broken is the hard controls of sp the call would break, in the spec's order:
// the protect_path rules (pretoolSeverity) that cover a file it writes.
func (c *pretoolCall) broken(sp *spec.Compiled) []*spec.DeclaredRule {
	if sp == nil {
		return nil
	}
	var out []*spec.DeclaredRule
	for i := range sp.Rules {
		dr := &sp.Rules[i]
		if dr.Rule.ID == "" || pretoolSeverity(dr) != steer.SevHardControl {
			continue
		}
		if slices.ContainsFunc(c.writes, func(w pretoolWrite) bool {
			return dr.Rule.Covers(w.rel) && (len(dr.Rule.Modes) == 0 || slices.Contains(dr.Rule.Modes, w.mode))
		}) {
			out = append(out, dr)
		}
	}
	return out
}

// projectRel is name, as a call run in cwd writes it, as a slash path in the
// project at root. Either may be spelled through a link the other resolves.
func projectRel(root, cwd, name string) (string, bool) {
	if root == "" || name == "" {
		return "", false
	}
	abs := name
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cwd, name)
	}
	fi, lerr := os.Lstat(abs)
	isSym := lerr == nil && fi.Mode()&os.ModeSymlink != 0
	var resolvedTarget string
	haveTarget := false
	if lerr == nil && !isSym {
		cleanAbs := filepath.Clean(abs)
		if r, err := filepath.EvalSymlinks(cleanAbs); err == nil {
			if r == cleanAbs && !strings.Contains(root, "..") {
				if rel, rerr := filepath.Rel(filepath.Clean(root), r); rerr == nil && rel != "." && filepath.IsLocal(rel) {
					return filepath.ToSlash(rel), true
				}
			}
			resolvedTarget, haveTarget = r, true
		}
	}
	if !haveTarget {
		resolvedTarget = resolveSymlinkTarget(abs)
	}
	resRoot := resolveFilePath(root)
	resCwd := resRoot
	if cwd != root {
		resCwd = baseline.Resolve(cwd)
	}
	return shield.ProjectRel(root, resRoot, cwd, resCwd, name, isSym, resolvedTarget)
}

func resolveSymlinkTarget(abs string) string {
	if r, err := filepath.EvalSymlinks(filepath.Clean(abs)); err == nil {
		return r
	}
	return shield.ResolveSymlinkTarget(abs, nil, resolveFilePath, func(cur string) (string, bool) {
		if fi, err := os.Lstat(cur); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			link, rerr := os.Readlink(cur)
			return link, rerr == nil
		}
		return "", false
	})
}

// pretoolEditChange is the file an edit names and the texts its input says it
// replaces and writes, false for a tool that is no edit of text. Nothing is
// read from disk.
func pretoolEditChange(root, cwd, tool string, input []byte) (lang.LandedChange, bool) {
	var sp [5]jsonscan.Span
	if jsonscan.Top(input, editKeySet(), sp[:]) != nil {
		return lang.LandedChange{}, false
	}
	rel, ok := projectRel(root, cwd, spanText(input, sp[0]))
	if !ok {
		return lang.LandedChange{}, false
	}
	ch := lang.LandedChange{Rel: rel, Whole: tool == "Write"}
	switch {
	case ch.Whole && sp[3].Kind == jsonscan.String:
		ch.To = []string{spanText(input, sp[3])}
	case tool == "Edit" && (sp[1].Kind == jsonscan.String || sp[2].Kind == jsonscan.String):
		ch.From, ch.To = []string{spanText(input, sp[1])}, []string{spanText(input, sp[2])}
	case tool == "MultiEdit" && sp[4].Kind == jsonscan.Array:
		_ = jsonscan.Elements(input, sp[4], func(el jsonscan.Span) bool {
			var pair [2]jsonscan.Span
			if jsonscan.Field(input, el, pairKeySet(), pair[:]) == nil {
				ch.From, ch.To = append(ch.From, spanText(input, pair[0])), append(ch.To, spanText(input, pair[1]))
			}
			return true
		})
	}
	return ch, len(ch.To) > 0
}

// spanText is a JSON string's text, "" for a value that is none.
func spanText(buf []byte, s jsonscan.Span) string {
	if s.Kind != jsonscan.String {
		return ""
	}
	text, _ := jsonscan.DecodeString(buf, s)
	return text
}

// shieldNote is what the hook prints for a call the shield names, nil for any
// other.
func shieldNote(st *store.Store, at *pretoolAt) []byte {
	f, rel, ok := shieldFinding(at.tool, at.input, at.CWD, at.root)
	if !ok {
		return nil
	}
	env := steerEnv(at.id, at.now, st.Root())
	if env.Arm == steer.ArmOff {
		return nil
	}
	// A file with one bad value still says what its other keys are: a mistyped
	// edit_marks does not lift a shield the person turned on.
	if cfg, err := store.ReadConfig(st.Root()); (err == nil || errors.Is(err, store.ErrConfigUnreadable)) && cfg.ShieldOn() {
		ctx := at.pretoolContext(st, nil, env)
		return shieldDeny(st, at, f, ctx.Client)
	}
	return shieldWarn(st, at, env, f, rel)
}

// shieldFinding is what the shield finds in a call, and the edited file's path
// in the project, "" for a command.
func shieldFinding(tool string, input []byte, cwd, root string) (f shield.Finding, rel string, ok bool) {
	if line, isCommand := shape.CommandLine(tool, input, store.MaxCommandBytes); isCommand {
		if f, ok = shield.Command(line, baseline.Resolve(cwd), root, readForShield); ok {
			return f, "", true
		}
		return checkBashWrittenTargets(tool, input, line, cwd, root)
	}
	if tool == "Bash" {
		return shield.Finding{Rule: shield.RuleExec, Clause: "command exceeds size cap or cannot be decoded; boundary not verified"}, "", true
	}
	ch, inProj := pretoolEditChange(root, cwd, tool, input)
	if !inProj {
		if raw := rawEditPath(tool, input); raw != "" {
			home, _ := os.UserHomeDir()
			if hostPath, escaped := shield.EditHostTarget(home, cwd, raw, resolveSymlinkTarget); escaped {
				f, ok = shield.EditHost(hostPath)
				return f, hostPath, ok
			}
		}
		return shield.Finding{}, "", false
	}
	b, readOK := readForShield(filepath.Join(root, filepath.FromSlash(ch.Rel)))
	before, after := shield.EditDiffHunks(b, readOK, ch.Whole, ch.From, ch.To, editReplaceAllFlags(tool, input, len(ch.To)))
	f, ok = shield.Edit(ch.Rel, before, after)
	return f, ch.Rel, ok
}

func editReplaceAllFlags(tool string, input []byte, count int) []bool {
	flags := make([]bool, count)
	if !bytes.Contains(input, []byte(`"replace_all"`)) {
		return flags
	}
	if tool == "Edit" {
		if v, err := jsonscan.Lookup(input, jsonscan.ValueSpan(input), "replace_all"); err == nil && v.Kind == jsonscan.True {
			for i := range flags {
				flags[i] = true
			}
		}
	} else if tool == "MultiEdit" {
		if edits, err := jsonscan.Lookup(input, jsonscan.ValueSpan(input), "edits"); err == nil && edits.Kind == jsonscan.Array {
			i := 0
			_ = jsonscan.Elements(input, edits, func(el jsonscan.Span) bool {
				if v, verr := jsonscan.Lookup(input, el, "replace_all"); verr == nil && v.Kind == jsonscan.True && i < len(flags) {
					flags[i] = true
				}
				i++
				return true
			})
		}
	}
	return flags
}

func rawEditPath(tool string, input []byte) string {
	var sp [5]jsonscan.Span
	if tool == "Bash" || jsonscan.Top(input, editKeySet(), sp[:]) != nil {
		return ""
	}
	return spanText(input, sp[0])
}

func isSymlinkEdit(root, cwd, raw string) bool {
	home, _ := os.UserHomeDir()
	exp := filepath.FromSlash(lang.ExpandHostPath(home, cwd, raw))
	return shield.HasSymlinkComponent(exp, []string{root, resolveFilePath(root), cwd, home}, func(p string) bool {
		fi, err := os.Lstat(p)
		return err == nil && fi.Mode()&os.ModeSymlink != 0
	})
}

func bashNeedsShield(tool string, input []byte, root, cwd string) bool {
	if tool != "Bash" {
		return false
	}
	if len(input) > store.MaxCommandBytes {
		return true
	}
	home, _ := os.UserHomeDir()
	targets, _ := shape.WrittenPaths(tool, input)
	return shield.AnyTargetSymlink(targets, home, cwd, []string{root, resolveFilePath(root), cwd, home}, func(p string) bool {
		fi, err := os.Lstat(p)
		return err == nil && fi.Mode()&os.ModeSymlink != 0
	})
}

func checkBashWrittenTargets(tool string, input []byte, line, cwd, root string) (shield.Finding, string, bool) {
	targets, _ := shape.WrittenPaths(tool, input)
	home, _ := os.UserHomeDir()
	return shield.CheckWrittenTargets(targets, line,
		func(t string) (string, bool) { return projectRel(root, cwd, t) },
		func(t string) (string, bool) { return shield.EditHostTarget(home, cwd, t, resolveSymlinkTarget) },
	)
}

// readForShield is the shield's reader (shield.Reader): a regular file, whole,
// and never a wait on a named pipe.
func readForShield(path string) ([]byte, bool) {
	b, err := regfile.ReadCapped(path, maxShieldFile)
	return b, err == nil
}

// shieldDeny is the refusal of a call. The steer switch and the notes' consent
// do not hold it back: the person asked for it by a switch of its own. Neither
// does the client's channel: Claude Code holds a call that is refused whoever
// made it and whatever its version (Ruling 2B).
func shieldDeny(st *store.Store, at *pretoolAt, f shield.Finding, client steer.Client) []byte {
	v := steer.Violation{RuleID: f.Rule, Source: steer.SourceShield, Severity: steer.SevHardControl,
		Certainty: steer.CertDeterministic, Trusted: true}
	return at.denied(st, client, v, f.Rule, shieldSourceDigest, "rashomon shield: "+f.Clause, shieldLift)
}

// shieldWarn is the note beside a call that goes ahead, routed as every note
// is: one a prompt for one key, within the budget, and none where the notes are
// off. Its key is the rule's, which starts "shield-".
func shieldWarn(st *store.Store, at *pretoolAt, env hook.SteerEnv, f shield.Finding, rel string) []byte {
	if at.PromptID == "" {
		return nil
	}
	run, err := st.ReadRunConsistent(at.SessionID, hook.SteerReadBudget)
	if err != nil {
		return nil
	}
	seq := run.LastSeq()
	sp := hook.DiscoverSpec(at.CWD, env.ProjectDir, env.ManagedDir, hook.TrustRoot(run, st.Root(), seq))
	ctx := at.pretoolContext(st, sp, env)
	if withheld(&ctx) {
		return nil
	}
	key := f.Rule + "-" + intent.PathDigest(st.Key(), rel+"\n"+f.Clause)
	note, ok := buildGuardrailFinding(hook.CallFacts{Seq: seq, AgentID: at.agentID}, false, "", f.Rule, f.Clause, key)
	if !ok {
		return nil
	}
	out := steer.Route(&ctx, []steer.Finding{note})
	// The line is durable before its note prints (REC-34).
	if st.Flush() != nil {
		return nil
	}
	b, err := out.MarshalFor(string(steer.EventPreToolUse), ctx.Client)
	if err != nil {
		return nil
	}
	return b
}
