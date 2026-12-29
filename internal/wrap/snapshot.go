package wrap

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/gad"
	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/verify"
)

// SnapshotVersion is the schema version of Snapshot and VerifyReceipt.
const SnapshotVersion = 1

// maxMarkFileBytes caps per-file reads during universal edit-mark scanning.
const maxMarkFileBytes = 4 << 20

var (
	// ErrUnknownAgent reports an agent name outside SupportedAgents.
	ErrUnknownAgent = errors.New("wrap: unknown agent")
	// ErrAgentMismatch reports --agent disagreeing with the snapshot's agent.
	ErrAgentMismatch = errors.New("wrap: agent mismatch")
	// ErrBadSnapshot reports a snapshot JSON payload that cannot be parsed or
	// whose schema version is unsupported.
	ErrBadSnapshot = errors.New("wrap: invalid snapshot")
)

// SupportedAgents returns the non-hook agent names supported by snapshot/verify.
func SupportedAgents() []string {
	return []string{"cursor", "codex", "antigravity", "windsurf", "aider"}
}

// ValidAgent reports whether name is a supported non-hook agent name.
func ValidAgent(name string) bool {
	return slices.Contains(SupportedAgents(), name)
}

// Snapshot captures a pre-turn tree reading, universal marker counts, and the
// trusted rules/rows active before the turn started. Keep it local and
// ephemeral: Tree holds per-file digests for diffing on the same machine.
type Snapshot struct {
	V           int                   `json:"v"`
	Agent       string                `json:"agent"`
	Repo        string                `json:"repo,omitempty"`
	Head        string                `json:"head,omitempty"`
	At          int64                 `json:"at"`
	TreeDigest  string                `json:"tree_digest"`
	Tree        Tree                  `json:"tree"`
	Marks       map[string]MarkCounts `json:"marks,omitempty"`
	MarksUnread map[string]bool       `json:"marks_unread,omitempty"`
	Spec        *spec.Compiled        `json:"spec,omitempty"`
	Rows        []knowledge.Row       `json:"rows,omitempty"`
	Withheld    string                `json:"withheld,omitempty"`
	Seal        string                `json:"seal"`
}

// MarshalJSON quotes Marks and MarksUnread keys as ASCII so non-UTF-8 paths
// round-trip identically to Tree.
func (s Snapshot) MarshalJSON() ([]byte, error) {
	type plain Snapshot
	p := plain(s)
	p.Marks = quoted(s.Marks)
	p.MarksUnread = quoted(s.MarksUnread)
	return json.Marshal(p)
}

// UnmarshalJSON reverses MarshalJSON for Marks and MarksUnread keys.
func (s *Snapshot) UnmarshalJSON(b []byte) error {
	type plain Snapshot
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	var err1, err2 error
	p.Marks, err1 = unquoted(p.Marks)
	p.MarksUnread, err2 = unquoted(p.MarksUnread)
	*s = Snapshot(p)
	return errors.Join(err1, err2)
}

// VerifyReceipt is the tamper-evident post-turn verification output produced by
// VerifySnapshot. Per-file digests are omitted (only whole-tree digests appear).
type VerifyReceipt struct {
	V               int               `json:"v"`
	Agent           string            `json:"agent"`
	Session         string            `json:"session"`
	BeforeHead      string            `json:"before_head,omitempty"`
	AfterHead       string            `json:"after_head,omitempty"`
	BeforeDigest    string            `json:"before_digest"`
	AfterDigest     string            `json:"after_digest"`
	BeforeAt        int64             `json:"before_at"`
	AfterAt         int64             `json:"after_at"`
	SealValid       bool              `json:"seal_valid"`
	SpecTampered    bool              `json:"spec_tampered,omitempty"`
	Withheld        string            `json:"withheld,omitempty"`
	Changes         []Change          `json:"changes"`
	EditMarks       []EditMarkDelta   `json:"edit_marks,omitempty"`
	Tampered        bool              `json:"tampered"`
	MarksIncomplete bool              `json:"marks_incomplete,omitempty"`
	TreeIncomplete  bool              `json:"tree_incomplete,omitempty"`
	RuleViolations  []gad.Observation `json:"rule_violations,omitempty"`
	UnknownRules    []gad.Observation `json:"unknown_rules,omitempty"`
	PartialRules    []gad.Observation `json:"partial_rules,omitempty"`
	Limits          []string          `json:"limits,omitempty"`
	ReceiptDigest   string            `json:"receipt_digest"`
}

// TakeSnapshot reads the working tree, marker counts, and active rules without
// spawning subprocesses (TRU-40) or writing to disk (TRU-23).
func TakeSnapshot(o Options, agent, withheld string) (Snapshot, error) {
	if !ValidAgent(agent) {
		return Snapshot{}, fmt.Errorf("%w: %q (want one of %s)", ErrUnknownAgent, agent, strings.Join(SupportedAgents(), ", "))
	}
	root, err := validatedRoot(o.Root)
	if err != nil {
		return Snapshot{}, err
	}
	o.Root = root
	w := newWatch(o, head(root))
	t := w.read(root, o.Skip, o.Limits.orDefault(), o.now())
	marks, unreadMarks := scanTreeMarks(root, t, maxMarkFileBytes)
	snap := Snapshot{
		V:           SnapshotVersion,
		Agent:       agent,
		Repo:        o.Repo,
		Head:        t.Head,
		At:          t.At,
		TreeDigest:  t.Digest(),
		Tree:        t,
		Marks:       marks,
		MarksUnread: unreadMarks,
		Spec:        o.Spec,
		Rows:        o.Rows,
		Withheld:    withheld,
	}
	snap.Seal, err = digestStruct(snap)
	if err != nil {
		return Snapshot{}, err
	}
	return snap, nil
}

// VerifySeal reports whether snap.Seal matches the SHA-256 of snap with Seal cleared.
func (s Snapshot) VerifySeal() bool {
	if s.Seal == "" {
		return false
	}
	want := s.Seal
	s.Seal = ""
	got, err := digestStruct(s)
	return err == nil && got == want
}

// ParseSnapshot decodes and structurally validates a Snapshot JSON payload.
func ParseSnapshot(data []byte) (Snapshot, error) {
	var s Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return Snapshot{}, fmt.Errorf("%w: %w", ErrBadSnapshot, err)
	}
	if s.V != SnapshotVersion {
		return Snapshot{}, fmt.Errorf("%w: unsupported version %d", ErrBadSnapshot, s.V)
	}
	if s.Tree.Files == nil {
		s.Tree.Files = map[string]File{}
	}
	if s.Tree.Dirs == nil {
		s.Tree.Dirs = map[string]int64{}
	}
	return s, nil
}

// VerifySnapshot compares the current working tree against snap using the
// snapshot's own frozen rules/rows (matching wrap.Open). If expectedSeal is
// non-empty it must match snap.Seal. If o.Spec or o.Repo diverges from snap,
// SpecTampered is flagged.
func VerifySnapshot(o Options, snap Snapshot, agent, expectedSeal, postWithheld string) (VerifyReceipt, error) {
	if agent == "" {
		agent = snap.Agent
	}
	if !ValidAgent(agent) {
		return VerifyReceipt{}, fmt.Errorf("%w: %q (want one of %s)", ErrUnknownAgent, agent, strings.Join(SupportedAgents(), ", "))
	}
	if snap.Agent != "" && agent != snap.Agent {
		return VerifyReceipt{}, fmt.Errorf("%w: requested %q, snapshot is for %q", ErrAgentMismatch, agent, snap.Agent)
	}
	root, err := validatedRoot(o.Root)
	if err != nil {
		return VerifyReceipt{}, err
	}
	sealValid := snap.VerifySeal() && (expectedSeal == "" || expectedSeal == snap.Seal)
	repoMismatch := snap.Repo != "" && o.Repo != "" && snap.Repo != o.Repo
	specTampered := repoMismatch || trustedRuleDigest(snap.Spec) != trustedRuleDigest(o.Spec)
	frozen := Options{Root: root, Repo: snap.Repo, Session: o.Session, Spec: snap.Spec, Rows: snap.Rows, Skip: o.Skip, Lang: o.Lang, Conflicts: o.Conflicts, Limits: o.Limits, Now: o.Now}
	w := newWatch(frozen, snap.Tree.Head)
	after := w.read(root, frozen.Skip, frozen.Limits.orDefault(), frozen.now())
	after.At = max(after.At, snap.Tree.At)
	afterMarks, afterUnread := scanTreeMarks(root, after, maxMarkFileBytes)
	mergedUnread := mergeBoolMaps(snap.MarksUnread, afterUnread)
	changes := diff(snap.Tree, after)
	if changes == nil {
		changes = []Change{}
	}
	deltas := DiffMarks(snap.Marks, afterMarks, mergedUnread, changes)
	tampered := slices.ContainsFunc(deltas, func(d EditMarkDelta) bool { return d.Tampered })
	marksIncomplete := slices.ContainsFunc(deltas, func(d EditMarkDelta) bool { return d.Unsure })
	rd := reading{by: gad.ByDisk, point: atDone, changes: changes, gaps: gaps(snap.Tree, after), cut: cmp.Or(snap.Tree.Cut, after.Cut), start: 1, stop: 2}
	violations, unknowns, partials := partitionObs(w.judge(rd))
	withheld := combineWithheld(snap.Withheld, postWithheld)
	limits := snapshotLimits(sealValid, expectedSeal != "", specTampered, repoMismatch, rd.cut, unread(snap.Tree, after), len(mergedUnread))
	receipt := VerifyReceipt{
		V: SnapshotVersion, Agent: agent, Session: o.Session,
		BeforeHead: snap.Tree.Head, AfterHead: after.Head,
		BeforeDigest: snap.Tree.Digest(), AfterDigest: after.Digest(),
		BeforeAt: snap.Tree.At, AfterAt: after.At,
		SealValid: sealValid, SpecTampered: specTampered, Withheld: withheld,
		Changes: changes, EditMarks: deltas, Tampered: tampered,
		MarksIncomplete: marksIncomplete,
		TreeIncomplete:  rd.cut != "",
		RuleViolations:  violations, UnknownRules: unknowns, PartialRules: partials,
		Limits: limits,
	}
	receipt.ReceiptDigest, err = digestStruct(receipt)
	return receipt, err
}

// VerifyDigest reports whether ReceiptDigest matches the SHA-256 of the receipt
// with ReceiptDigest cleared.
func (r VerifyReceipt) VerifyDigest() bool {
	if r.ReceiptDigest == "" {
		return false
	}
	want := r.ReceiptDigest
	r.ReceiptDigest = ""
	got, err := digestStruct(r)
	return err == nil && got == want
}

func partitionObs(all []gad.Observation) (broken, unknown, partial []gad.Observation) {
	for _, obs := range all {
		switch obs.Verdict {
		case gad.Broken:
			broken = append(broken, obs)
		case gad.Unknown:
			unknown = append(unknown, obs)
		default:
			if obs.Partial {
				partial = append(partial, obs)
			}
		}
	}
	return broken, unknown, partial
}

func trustedRuleDigest(sp *spec.Compiled) string {
	if sp == nil {
		return ""
	}
	var rules []string
	for _, d := range sp.Rules {
		if d.Source >= 0 && d.Source < len(sp.Sources) && spec.RuleTrust(sp.TrustOf(d.Source)) {
			if b, err := json.Marshal(d.Rule); err == nil {
				rules = append(rules, string(b))
			}
		}
	}
	if len(rules) == 0 {
		return ""
	}
	slices.Sort(rules)
	sum := sha256.Sum256([]byte(strings.Join(rules, "\n")))
	return hex.EncodeToString(sum[:])
}

func combineWithheld(before, after string) string {
	switch {
	case before == "":
		return after
	case after == "" || before == after:
		return before
	default:
		return before + "; post-turn: " + after
	}
}

func validatedRoot(root string) (string, error) {
	real, err := rootOf(root)
	if err != nil {
		return "", err
	}
	home, _ := os.UserHomeDir()
	if h, err := filepath.EvalSymlinks(home); err == nil {
		home = h
	}
	if why := baseline.WideRoot(real, home); why != "" {
		return "", fmt.Errorf("%w: %s %s", ErrRoot, real, why)
	}
	return real, nil
}

func scanTreeMarks(root string, t Tree, most int64) (marks map[string]MarkCounts, unread map[string]bool) {
	for rel, f := range t.Files {
		if !f.Mode.IsRegular() || verify.ClassOf(rel) == verify.ClassGenerated {
			continue
		}
		if f.Digest == "" || f.Digest == special || f.Size > most {
			if isTestLikePath(rel) {
				if unread == nil {
					unread = map[string]bool{}
				}
				unread[rel] = true
			}
			continue
		}
		b, err := regfile.ReadNoLink(filepath.Join(root, filepath.FromSlash(rel)), most)
		if err != nil {
			if isTestLikePath(rel) {
				if unread == nil {
					unread = map[string]bool{}
				}
				unread[rel] = true
			}
			continue
		}
		if c := CountMarks(rel, b); !c.empty() {
			if marks == nil {
				marks = map[string]MarkCounts{}
			}
			marks[rel] = c
		}
	}
	return marks, unread
}

func mergeBoolMaps(a, b map[string]bool) map[string]bool {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := make(map[string]bool, len(a)+len(b))
	for k, v := range a {
		if v {
			out[k] = true
		}
	}
	for k, v := range b {
		if v {
			out[k] = true
		}
	}
	return out
}

func snapshotLimits(sealValid, hasExternalSeal, specTampered, repoMismatch bool, cut string, unreadCount, unreadMarks int) []string {
	out := []string{
		"Tree diffs see filesystem state only: edits reverted before verify do not show.",
		"No command journal is captured without shell shims or lifecycle hooks.",
		"Mark scanning strips comment lines and trailing // comments; removed test/assertion lines are reconciled by exact normalized line hash.",
	}
	if !hasExternalSeal {
		out = append(out, "No external --seal supplied; an embedded SHA-256 cannot detect an attacker who edited and re-sealed the snapshot file.")
	}
	if !sealValid {
		out = append(out, "Snapshot seal check failed: the pre-turn snapshot may have been modified.")
	}
	if repoMismatch {
		out = append(out, "Repository identity changed between snapshot and verify.")
	}
	if specTampered {
		out = append(out, "Active trusted rule set changed between snapshot and verify; judged against frozen snapshot rules.")
	}
	if cut != "" {
		out = append(out, "Tree reading was cut short ("+cut+").")
	}
	if unreadCount > 0 {
		out = append(out, count(unreadCount, "file")+" not read for content; changes there are tracked by size, mode, and time.")
	}
	if unreadMarks > 0 {
		out = append(out, count(unreadMarks, "test file")+" exceeded the mark-scan limit or could not be read; marked unsure instead of tampered.")
	}
	return out
}

func digestStruct(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	d := sha256.Sum256(b)
	return hex.EncodeToString(d[:]), nil
}
