package main

import (
	"path/filepath"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/harness"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/shield"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The shield before a call: a command or an edit no later call takes back
// (internal/shield) is told to the agent, and refused where the person turned
// the shield on. The command line, the edit and the files it is judged by are
// read in memory for this one answer. A note's own steer line is all that is
// kept, and it holds the rule and fixed words.

const (
	// shieldKeyPrefix is apart from guardrailKeyPrefix: a finding here does not
	// spend the session's three redirects.
	shieldKeyPrefix = "shield:"
	// maxShieldFile is the longest file read to judge a call: a dotenv file,
	// or a state, whose size follows the infrastructure it describes.
	maxShieldFile = 4 << 20
	// shieldLift ends a refusal: what the agent can do about it is ask.
	shieldLift = ". The person running this session turned the shield on, and only they can lift it, with rashomon shield off in a terminal of their own."
)

// shieldConcerns is the first look at every call, with no decode and no
// allocation: whether the shield could find anything in it.
func shieldConcerns(p *hookio.Payload) bool {
	return p != nil && shield.Hint(p.Value(hookio.ToolName), p.Value(hookio.ToolInput))
}

// shieldNote is what the hook prints for a call the shield names, nil for any
// other.
func shieldNote(st *store.Store, p *hookio.Payload, id harness.Identity, now time.Time) []byte {
	var c hook.StopCall
	var tool, agentID string
	if p.Strs(hookio.Into(hookio.SessionID, &c.SessionID), hookio.Into(hookio.PromptID, &c.PromptID),
		hookio.Into(hookio.CWD, &c.CWD), hookio.Into(hookio.PermissionMode, &c.PermissionMode),
		hookio.Into(hookio.ToolName, &tool), hookio.Into(hookio.AgentID, &agentID)) != nil || c.CWD == "" {
		return nil
	}
	root := baseline.Key(c.CWD)
	f, rel, ok := shieldFinding(tool, p.Value(hookio.ToolInput), c.CWD, root)
	if !ok {
		return nil
	}
	if hook.PromptRecordScope(st) == store.RecordScopeV5 {
		c.Project = root
	}
	env := steerEnv(id, now, st.Root())
	if env.Arm == steer.ArmOff {
		return nil
	}
	if cfg, err := store.ReadConfig(st.Root()); err == nil && cfg.ShieldOn() {
		ctx := hook.PreToolContextAt(st, nil, c, agentID, env)
		return shieldDeny(f, ctx.Client)
	}
	return shieldWarn(st, p, c, agentID, env, f, rel)
}

// shieldFinding is what the shield finds in a call, and the edited file's path
// in the project, "" for a command.
func shieldFinding(tool string, input []byte, cwd, root string) (f shield.Finding, rel string, ok bool) {
	if line, isCommand := shape.CommandLine(tool, input, store.MaxCommandBytes); isCommand {
		f, ok = shield.Command(line, baseline.Resolve(cwd), root, readForShield)
		return f, "", ok
	}
	ch, ok := extractLandedChange(root, cwd, tool, input)
	if !ok {
		return shield.Finding{}, "", false
	}
	before := ch.From
	if ch.Whole {
		// A Write replaces the whole file, which is still the old one here. One
		// that is not there yet replaces nothing.
		b, _ := readForShield(filepath.Join(root, filepath.FromSlash(ch.Rel)))
		before = []string{string(b)}
	}
	f, ok = shield.Edit(ch.Rel, before, ch.To)
	return f, ch.Rel, ok
}

// readForShield is the shield's reader (shield.Reader): a regular file, whole,
// and never a wait on a named pipe.
func readForShield(path string) ([]byte, bool) {
	b, err := regfile.ReadCapped(path, maxShieldFile)
	return b, err == nil
}

// shieldDeny is the refusal of a call. The steer switch and the notes' consent
// do not hold it back: the person asked for it by a switch of its own. The
// client's channel does, as it does every answer the agent reads: where no
// probe has verified it (a subagent's call, a session nobody watches, an older
// client) MarshalFor refuses the output and the call goes ahead.
func shieldDeny(f shield.Finding, client steer.Client) []byte {
	reason := "rashomon shield: " + f.Clause
	out := steer.Output{SystemMessage: reason, Decision: &steer.PreDecision{Ask: false, Reason: reason + shieldLift}}
	b, err := out.MarshalFor(string(steer.EventPreToolUse), client)
	if err != nil {
		return nil
	}
	return b
}

// shieldWarn is the note beside a call that goes ahead, routed as every note
// is: one a prompt for one key, within the budget, and none where the notes are
// off.
func shieldWarn(st *store.Store, p *hookio.Payload, c hook.StopCall, agentID string, env hook.SteerEnv, f shield.Finding, rel string) []byte {
	if c.PromptID == "" {
		return nil
	}
	run, err := st.ReadRunConsistent(sessionOf(p), hook.SteerReadBudget)
	if err != nil {
		return nil
	}
	at := run.LastSeq()
	sp := hook.DiscoverSpec(c.CWD, env.ProjectDir, env.ManagedDir, hook.TrustRoot(run, st.Root(), at))
	ctx := hook.PreToolContextAt(st, sp, c, agentID, env)
	if withheld(&ctx) {
		return nil
	}
	key := shieldKeyPrefix + f.Rule + ":" + intent.PathDigest(st.Key(), rel+"\n"+f.Clause)
	note, ok := buildGuardrailFinding(st, hook.CallFacts{Seq: at, AgentID: agentID}, false, "", f.Rule, f.Clause, key)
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
