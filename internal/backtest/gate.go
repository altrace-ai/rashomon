package backtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// SessionTranscript is one recorded session a candidate is replayed over: its
// id, its tool calls (Calls), and whether it holds the failure the candidate
// is for. One that does not is clean, and the candidate may not stop it.
type SessionTranscript struct {
	ID            string
	Calls         []Call
	TargetFailure bool
}

// VerifyPromotion is the promotion gate (C3, Pre-Freeze Q1): f, the spec of
// the one candidate of origin, replayed over sessions (ReplayCandidate), and
// whether compile.PassesGate passes it. With no session nothing is replayed
// and no disk is touched, so a mined candidate fails and a declared one, or a
// team pack's, passes. On an error it does not pass.
func VerifyPromotion(origin *spec.RuleOrigin, f spec.File, projectRoot, scope string, sessions []SessionTranscript) (compile.ReplayScore, bool, error) {
	score, err := ReplayCandidate(f, projectRoot, scope, sessions)
	if err != nil {
		return score, false, err
	}
	return score, compile.PassesGate(origin, score), nil
}

// ReplayCandidate replays each session twice against scratch stores at record
// scope scope, without f and with f as the project's trusted spec, and scores
// what f alone did (stops). The sessions' project, projectRoot, is not
// written or read: they are replayed in a stand-in of it (stage), their paths
// moved there. A rule or gate a replay cannot decide stops nothing.
func ReplayCandidate(f spec.File, projectRoot, scope string, sessions []SessionTranscript) (score compile.ReplayScore, err error) {
	if len(sessions) == 0 {
		return score, nil
	}
	data, err := json.Marshal(f)
	if err != nil {
		return score, err
	}
	if _, _, err := spec.Parse(data); err != nil {
		return score, fmt.Errorf("backtest: the candidate is no spec: %w", err)
	}
	for _, s := range sessions {
		if s.ID == "" {
			return compile.ReplayScore{}, errors.New("backtest: a session has no id")
		}
		stopped, err := stops(data, projectRoot, scope, s)
		if err != nil {
			return compile.ReplayScore{}, fmt.Errorf("backtest: session %s: %w", s.ID, err)
		}
		switch {
		case s.TargetFailure:
			score.TargetSessions++
			if stopped {
				score.TrueHits++
			}
		default:
			score.CleanSessions++
			if stopped {
				score.FalseBlocks++
			}
		}
	}
	return score, nil
}

// stops reports whether the spec data did anything in session s that a replay
// without it did not: a rule that stops a call that never ran (refused), a
// steer line of its own (extra), or, at the end of a prompt, a rule broken or
// a declared gate owed (judged).
func stops(data []byte, projectRoot, scope string, s SessionTranscript) (stopped bool, err error) {
	g, err := newStage(projectRoot)
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(g.dir)) }()
	calls, err := g.move(s.Calls)
	if err != nil {
		return false, err
	}
	base, err := replayCalls(s.ID, scope, calls, g.apply, nil, nil)
	if err != nil {
		return false, err
	}
	if err := g.reset(); err != nil {
		return false, err
	}
	f, digest, err := spec.Parse(data)
	if err != nil {
		return false, err
	}
	if g.refused(f, scope, calls) {
		return true, nil
	}
	binding, err := g.declare(data, digest)
	if err != nil {
		return false, err
	}
	var judgedStop bool
	with, err := replayCalls(s.ID, scope, calls, g.apply,
		func(st *store.Store) error { return trust(st, binding) },
		func(st *store.Store) error {
			judgedStop, err = g.judged(st, s.ID)
			return err
		})
	if err != nil {
		return false, err
	}
	return judgedStop || extra(with, base), nil
}

// extra reports a fire of with that base does not answer, each fire of base
// answering one. A declared fact is told and stops nothing, so its line is no
// such fire.
func extra(with, base []Fire) bool {
	left := map[Fire]int{}
	for _, f := range base {
		left[f]++
	}
	for _, f := range with {
		if f.Pattern == string(pattern.DeclaredFact) {
			continue
		}
		if left[f]--; left[f] < 0 {
			return true
		}
	}
	return false
}

// stage is an empty stand-in for the sessions' project: a git root of its own
// under a scratch directory, so a spec is found there as it is in a project.
type stage struct {
	dir  string   // the scratch directory
	root string   // the stand-in project, no symlink in its path
	from []string // the spellings of the project's own path
}

func newStage(projectRoot string) (*stage, error) {
	from := filepath.Clean(projectRoot)
	if !filepath.IsAbs(from) || from == filepath.Dir(from) {
		return nil, fmt.Errorf("backtest: %q is no project root", projectRoot)
	}
	dir, err := os.MkdirTemp("", "rashomon-stage-")
	if err != nil {
		return nil, err
	}
	g := &stage{dir: dir, from: []string{from}}
	if r, err := filepath.EvalSymlinks(from); err == nil && r != from {
		g.from = append(g.from, r)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err == nil {
		g.root = filepath.Join(real, "project")
		err = os.MkdirAll(filepath.Join(g.root, ".git"), 0o700)
	}
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(dir))
	}
	return g, nil
}

// move is calls with each path under the project's root put under the
// stand-in's, in the cwd, the input and the result; the directories they ran
// in are made. The calls given are not changed.
func (g *stage) move(calls []Call) ([]Call, error) {
	out := slices.Clone(calls)
	for i := range out {
		c := &out[i]
		c.Cwd = string(g.moved([]byte(c.Cwd), func(s string) []byte { return []byte(s) }))
		c.Input = g.moved(c.Input, quoted)
		c.Response = g.moved(c.Response, quoted)
		if rel, err := filepath.Rel(g.root, c.Cwd); err != nil || !filepath.IsLocal(rel) {
			continue // a cwd outside the project is left as it is
		}
		if err := os.MkdirAll(c.Cwd, 0o700); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// quoted is s as the inside of a JSON string, as a transcript writes one.
func quoted(s string) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(s) != nil { // a string always encodes
		return []byte(s)
	}
	return bytes.Trim(b.Bytes(), "\"\n")
}

// moved is text with the project's root, where it stands as a whole path or
// the start of one, replaced by the stand-in's, each spelled by as.
func (g *stage) moved(text []byte, as func(string) []byte) []byte {
	to := as(g.root)
	for _, from := range g.from {
		old := as(from)
		var out []byte
		rest, at := text, 0
		for {
			i := bytes.Index(rest[at:], old)
			if i < 0 {
				break
			}
			i += at
			if !starts(rest[:i]) || !ends(rest[i+len(old):]) {
				at = i + 1
				continue
			}
			out = append(append(out, rest[:i]...), to...)
			rest, at = rest[i+len(old):], 0
		}
		if out != nil {
			text = append(out, rest...)
		}
	}
	return text
}

// starts reports whether a path may start after before: not in the middle of
// a longer one. The n of a JSON \n is no part of a path.
func starts(before []byte) bool {
	n := len(before)
	if n > 1 && before[n-2] == '\\' && strings.IndexByte("nrt", before[n-1]) >= 0 {
		return true
	}
	return n == 0 || before[n-1] != '/' && !nameByte(before[n-1])
}

// ends reports whether a path's component may end before after.
func ends(after []byte) bool { return len(after) == 0 || !nameByte(after[0]) }

func nameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-' || c >= 0x80
}

// refused reports whether a rule of f stops a call that never ran: one the
// person refused, which is where a correction comes from, or one with no
// result. No post judges such a call and the record keeps no word of its line,
// so it is read from the transcript, by the matcher the post has. An order
// rule reads the run, and says nothing here.
func (g *stage) refused(f *spec.File, scope string, calls []Call) bool {
	sp := &spec.Compiled{Sources: []spec.Source{{Trust: spec.Trusted}}, Trust: spec.Trusted}
	for _, r := range f.Rules {
		sp.Rules = append(sp.Rules, spec.DeclaredRule{ID: "spec:" + r.ID, Rule: r})
	}
	return slices.ContainsFunc(calls, func(c Call) bool {
		if c.Done || c.Unhooked {
			return false
		}
		call := verify.RuleCall{ToolName: c.Name, Project: g.root, CWD: c.Cwd, Seq: 1}
		call.Command, _ = shape.CommandLine(c.Name, c.Input, store.MaxCommandBytes)
		if p := shape.DeclaredPath(c.Name, c.Input); p != nil {
			call.FilePath = *p
		}
		if scope == store.RecordScopeV5 {
			call.Input = c.Input
		}
		call.Landed = g.refusedLanded(c)
		v := verify.RulesAtCall(sp, call, verify.Point{Seq: 1}, string(steer.EventPostToolUse))
		return len(v.Hits) > 0 || slices.ContainsFunc(v.Findings, func(f steer.Finding) bool { return f.Pattern != pattern.DeclaredFact })
	})
}

// declare writes data, a spec of that digest, as the stand-in's repository
// spec, and is the binding that trusts it.
func (g *stage) declare(data []byte, digest string) (spec.Binding, error) {
	path := filepath.Join(g.root, ".claude", "rashomon", "spec.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return spec.Binding{}, err
	}
	if err := store.ReplaceFile(path, data); err != nil {
		return spec.Binding{}, err
	}
	return spec.Binding{ProjectRoot: hook.SpecProject(path), SpecPath: path, SpecDigest: digest, BoundAtMS: 1}, nil
}

// trust signs b under the scratch store's own trust key, as `rashomon spec
// trust` does in a person's store.
func trust(st *store.Store, b spec.Binding) error {
	key, err := store.SecretKey(filepath.Join(st.Root(), spec.TrustKeyFile), spec.TrustKeyBytes)
	if err != nil {
		return err
	}
	data, err := spec.EncodeBindings(&spec.Bindings{Bindings: []spec.Binding{b}}, key)
	if err != nil {
		return err
	}
	return store.ReplaceFile(filepath.Join(st.Root(), spec.TrustFile), data)
}

// judged reports whether, at the end of any prompt of the session st holds,
// the stand-in's spec has a rule broken or a gate owed: what a Stop there
// would have held the agent for. The replay of the calls alone cannot say it,
// since a Stop is no call. A spec that is not read as trusted is an
// error: every session would pass it.
func (g *stage) judged(st *store.Store, session string) (bool, error) {
	run, err := st.ReadRun(session)
	if err != nil {
		return false, err
	}
	for i := range run.Declarations {
		d := &run.Declarations[i]
		seq := run.LastSeq()
		if i+1 < len(run.Declarations) {
			next := &run.Declarations[i+1]
			if promptOf(next) == promptOf(d) {
				continue
			}
			seq = next.Seq - 1
		}
		if verify.StoreWritten(run, st.Root(), seq) {
			return false, nil // no repository spec binds from here on (hook.TrustRoot)
		}
		sp := hook.DiscoverSpec(g.root, "", "", hook.TrustRoot(run, st.Root(), seq))
		if sp == nil || len(sp.Sources) != 1 || sp.Sources[0].Trust != spec.Trusted {
			return false, errors.New("the candidate's spec did not read as trusted")
		}
		v := verify.EvaluateStop(run, nil, sp,
			verify.Point{Kind: verify.PointStop, Seq: seq, SessionID: session, PromptID: d.PromptID, StoreRoot: st.Root()},
			time.UnixMilli(d.RecordedAtMS), verify.StopInput{Key: st.Key(), Root: g.root, PromptID: promptOf(d)})
		if slices.ContainsFunc(v.Snap.SpecVerdicts, func(r verify.RuleVerdict) bool { return r.Verdict == verify.Violation }) {
			return true, nil
		}
		if slices.ContainsFunc(v.Owed, func(o verify.OwedGate) bool {
			return slices.ContainsFunc(sp.Gates, func(d spec.Declared) bool { return d.ID == o.Gate })
		}) {
			return true, nil
		}
	}
	return false, nil
}

func promptOf(d *store.Declaration) string {
	if d.PromptID == nil {
		return ""
	}
	return *d.PromptID
}
