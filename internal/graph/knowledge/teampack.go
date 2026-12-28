package knowledge

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/secretshape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// A team pack is the file that carries the rules one person approved to the
// rest of a team (PF-HD7). A team-pack builder writes it and this
// file reads it, for `rashomon graph knowledge import` and, through
// internal/learn, for `rashomon learn import`: one verifier, so the two
// cannot disagree about which packs are good.
//
// The digest shows that a pack was not altered by accident. It is not a
// signature: whoever edits a pack can compute it again. So nothing in a pack
// is approved by being in one; its rows are held until a person trusts them.
const (
	// TeamPackFile is the base name a repository keeps its pack under.
	TeamPackFile = "team-pack.json"
	// MaxPackTTL is the longest an approval may last.
	MaxPackTTL = 90 * 24 * time.Hour
	// packSkew is how far ahead of this one the approving machine's clock may
	// be. It widens the upper bound alone: an expired pack gets no grace.
	packSkew = 5 * time.Minute
)

// teamPack is the file, its members in the producer's order: the digest is
// over the encoding, so the order is part of the format. Spec is the gates and
// rules the pack carries (C3); a pack without one is encoded as it was before a
// pack could hold it.
type teamPack struct {
	Schema    int            `json:"schema"`
	Repo      string         `json:"repo"`
	Tier      string         `json:"tier,omitempty"`
	ExpiresAt string         `json:"expires_at,omitempty"`
	Digest    string         `json:"digest"`
	Rows      []Row          `json:"rows"`
	Spec      *spec.File     `json:"spec,omitempty"`
	Artifacts []packArtifact `json:"artifacts"`
}

type packArtifact struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
}

// IsTeamPack reports whether b has a team pack's shape: a JSON object with a
// numeric schema, a digest and rows. It says nothing of whether the pack is
// good. A pack of another schema is one too, so that ParseTeamPack refuses it
// and no other reader takes its rows.
func IsTeamPack(b []byte) bool {
	var p struct {
		Schema int             `json:"schema"`
		Digest string          `json:"digest"`
		Rows   json.RawMessage `json:"rows"`
	}
	return json.Unmarshal(b, &p) == nil && p.Schema != 0 && p.Digest != "" && p.Rows != nil
}

// ParseTeamPack is the rows of a pack that may be used at now, or the reason
// it may not; it never returns some of the rows. An error names a row by its
// place and quotes nothing from the file, which may hold a secret.
//
// It does not ask whose repository the pack is for: a caller that knows its own
// repository's id uses ParsePackFor.
func ParseTeamPack(b []byte, now time.Time) ([]Row, error) {
	rows, _, err := ParseTeamPackSpec(b, now)
	return rows, err
}

// ParseTeamPackSpec is ParseTeamPack with the pack's gates and rules, nil for a
// pack that has none. They are held as its rows are: nothing here trusts them.
func ParseTeamPackSpec(b []byte, now time.Time) ([]Row, *spec.File, error) {
	p, err := parsePack(b, now)
	return p.Rows, p.Spec, err
}

// ParsePackFor is ParseTeamPack for the repository rid (baseline.RepoID): a
// pack of another repository is refused, but one of the organisation tier,
// which is for every repository of the organisation. A repository with no
// remote names itself by its path, or by nothing, and cannot be compared: its
// rows are held for a person like any other's.
func ParsePackFor(b []byte, now time.Time, rid string) ([]Row, error) {
	rows, _, err := ParsePackSpecFor(b, now, rid)
	return rows, err
}

// ParsePackSpecFor is ParsePackFor with the pack's gates and rules, as
// ParseTeamPackSpec gives them.
func ParsePackSpecFor(b []byte, now time.Time, rid string) ([]Row, *spec.File, error) {
	p, err := parsePack(b, now)
	if err != nil {
		return nil, nil, err
	}
	named := rid != "" && !strings.HasPrefix(rid, "path:") && !strings.HasPrefix(rid, "/")
	if p.Tier != "organisation" && named && !strings.EqualFold(p.Repo, rid) {
		return nil, nil, errors.New("team pack: it is another repository's, and its tier is not organisation")
	}
	return p.Rows, p.Spec, nil
}

// packRepo reports whether repo is host/owner/name, or the longer id of a
// repository in a nested group (host/group/subgroup/name), which
// baseline.NormalizeOrigin gives at any depth.
func packRepo(repo string) bool {
	parts := strings.Split(repo, "/")
	return len(parts) >= 3 && !slices.ContainsFunc(parts, func(s string) bool { return s == "" || s == "." || s == ".." })
}

func parsePack(b []byte, now time.Time) (teamPack, error) {
	var none, p teamPack
	if err := json.Unmarshal(b, &p); err != nil {
		return none, errors.New("team pack: the file is not JSON of the pack schema")
	}
	if p.Schema != Schema {
		return none, fmt.Errorf("team pack: schema %d, want %d", p.Schema, Schema)
	}
	// The digest is over the pack as it was written, so this comes before
	// anything that could change p.
	if err := p.sealed(b); err != nil {
		return none, err
	}
	if len(p.Rows) == 0 && !filled(p.Spec) {
		return none, errors.New("team pack: it holds no row, gate or rule")
	}
	if err := p.current(now); err != nil {
		return none, err
	}
	switch p.Tier {
	case "", "repository", "organisation":
	default:
		return none, errors.New("team pack: the tier is neither repository nor organisation")
	}
	if !packRepo(p.Repo) {
		return none, errors.New("team pack: the repository is not named host/owner/name")
	}
	if secretshape.Secretish(p.Repo) {
		return none, fmt.Errorf("team pack: the repository name: %w", slot.ErrSecretShaped)
	}
	for i, r := range p.Rows {
		switch {
		case secretRow(r):
			return none, fmt.Errorf("team pack: row %d: %w", i+1, slot.ErrSecretShaped)
		case r.ID == "" || r.Schema != Schema:
			return none, fmt.Errorf("team pack: row %d has no id or another schema", i+1)
		case prefixes[r.Kind] == "":
			return none, fmt.Errorf("team pack: row %d is of no kind this build knows", i+1)
		case r.Status != StatusApproved:
			return none, fmt.Errorf("team pack: row %d is not approved", i+1)
		case i > 0 && p.Rows[i-1].ID >= r.ID:
			return none, fmt.Errorf("team pack: row %d repeats an id or is out of order", i+1)
		}
	}
	if err := checkSpec(p.Spec); err != nil {
		return none, err
	}
	return p, nil
}

// sealed refuses a pack whose content is not what its digest covers. b must
// be p's own encoding but for white space: an unknown member, a repeated one,
// or one in another case is dropped or folded by the decode, so the digest
// alone would pass content it does not cover.
//
// Both encodings are json.Marshal's, which writes <, > and & as \u003c,
// \u003e and \u0026, because the producer's are. An encoder with
// SetEscapeHTML(false) would refuse every pack whose text holds one of them.
func (p teamPack) sealed(b []byte) error {
	want, err := json.Marshal(p)
	if err != nil {
		return err
	}
	var got bytes.Buffer
	if err := json.Compact(&got, b); err != nil || !bytes.Equal(got.Bytes(), want) {
		return errors.New("team pack: the file holds a member that is unknown, repeated, missing or out of order")
	}
	digest := p.Digest
	p.Digest = ""
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if sum := sha256.Sum256(body); digest != "sha256:"+hex.EncodeToString(sum[:]) {
		return errors.New("team pack: the digest does not match the content")
	}
	return nil
}

// current refuses a pack that names no expiry, has expired at now, expires
// later than an approval made by now could, or names another expiry than its
// rows, gates and rules do (rowsEnd): the digest is no signature, so expires_at alone would let
// an edited pack carry approvals that have ended.
func (p teamPack) current(now time.Time) error {
	if p.ExpiresAt == "" {
		return errors.New("team pack: it names no expires_at")
	}
	exp, err := time.Parse(time.RFC3339, p.ExpiresAt)
	switch {
	case err != nil:
		return errors.New("team pack: expires_at is not an RFC 3339 time")
	case now.After(exp):
		return fmt.Errorf("team pack: it expired at %s; ask for a new one", exp.UTC().Format(time.RFC3339))
	case exp.Sub(now) > MaxPackTTL+packSkew:
		return fmt.Errorf("team pack: it expires at %s, more than 90 days from now", exp.UTC().Format(time.RFC3339))
	}
	end, err := p.rowsEnd(now)
	if err != nil {
		return err
	}
	if (len(p.Rows) > 0 || p.Spec != nil) && !exp.Equal(end) {
		return errors.New("team pack: expires_at is not the earliest invalid_at of its rows, gates and rules")
	}
	return nil
}

// rowsEnd is the earliest time an approval in the pack ends, over its rows and
// its spec's gates and rules, zero for a pack of none.
func (p teamPack) rowsEnd(now time.Time) (time.Time, error) {
	var first time.Time
	some := false
	see := func(what string, i int, from, until string, needFrom bool) error {
		end, err := approvalEnd(now, what, i, from, until, needFrom)
		if err == nil && (!some || end.Before(first)) {
			first, some = end, true
		}
		return err
	}
	for i, r := range p.Rows {
		if err := see("row", i, r.ValidFrom, r.InvalidAt, false); err != nil {
			return first, err
		}
	}
	if p.Spec == nil {
		return first, nil
	}
	origin := func(what string, i int, o *spec.RuleOrigin) error {
		if o == nil {
			return fmt.Errorf("team pack: %s %d has no origin, which says when its approval ends", what, i+1)
		}
		return see(what, i, o.ValidFrom, o.InvalidAt, true)
	}
	for i, g := range p.Spec.Gates {
		if err := origin("gate", i, g.Origin); err != nil {
			return first, err
		}
	}
	for i, r := range p.Spec.Rules {
		if err := origin("rule", i, r.Origin); err != nil {
			return first, err
		}
	}
	return first, nil
}

// approvalEnd is when one approval ends. Each says when, and one that also says
// when it began (always required on spec gates and rules) ends after that,
// within MaxPackTTL of it, and starts no later than now + packSkew.
func approvalEnd(now time.Time, what string, i int, validFrom, invalidAt string, needFrom bool) (time.Time, error) {
	end, err := time.Parse(time.RFC3339, invalidAt)
	if err != nil {
		return end, fmt.Errorf("team pack: %s %d: invalid_at is not an RFC 3339 time", what, i+1)
	}
	if validFrom == "" {
		if needFrom {
			return end, fmt.Errorf("team pack: %s %d: valid_from is required", what, i+1)
		}
		return end, nil
	}
	from, err := time.Parse(time.RFC3339, validFrom)
	switch {
	case err != nil:
		return end, fmt.Errorf("team pack: %s %d: valid_from is not an RFC 3339 time", what, i+1)
	case !end.After(from):
		return end, fmt.Errorf("team pack: %s %d ends before it begins", what, i+1)
	case end.Sub(from) > MaxPackTTL:
		return end, fmt.Errorf("team pack: %s %d is approved for more than 90 days", what, i+1)
	case from.Sub(now) > packSkew:
		return end, fmt.Errorf("team pack: %s %d is not valid until %s", what, i+1, validFrom)
	}
	return end, nil
}

// secretRow reports a secret-shaped string in any text of r. A commit id, a
// SHA-256 digest and a generated id have the shape of a key by definition, so
// each passes in its own field and only when it is nothing else. In the text
// and the evidence, prose that may cite a commit, a full commit id passes where
// the words before it name one (CutCommitSHAs).
func secretRow(r Row) bool {
	id, commit, digest := r.ID, r.Source.Row, r.Source.Digest
	if _, ok := GeneratedID(id); ok {
		id = ""
	}
	if len(commit) >= 7 && len(commit) <= 64 && lowerHex(commit) {
		commit = ""
	}
	if len(digest) == 64 && lowerHex(digest) {
		digest = ""
	}
	text := slices.Concat([]string{id, r.Kind, r.Title, r.Clause, CutCommitSHAs(r.Text), r.Source.File, commit, digest, r.Status, r.Tier, r.ValidFrom, r.InvalidAt},
		r.AppliesTo, r.Scope.Languages, r.Supersedes, r.Contradicts)
	for _, s := range r.Evidence {
		text = append(text, CutCommitSHAs(s))
	}
	for _, s := range r.Steps {
		text = append(text, s.Kind, s.Ref, s.Direction)
	}
	for _, v := range r.Invariants {
		text = append(text, v.Kind, v.Text)
	}
	for _, v := range r.Predicates {
		text = append(text, v.Kind, v.Arg)
	}
	return slices.ContainsFunc(text, secretText) || slices.ContainsFunc(r.Scope.Paths, secretPath)
}

// GeneratedID is the digest digits that end an id a tool made, and whether id
// is one: diagnose- and 12 digits, or altrace-, plain words and 8 digits.
// Either is too few digits to be a key.
func GeneratedID(id string) (digits string, ok bool) {
	if h, ok := strings.CutPrefix(id, "diagnose-"); ok && len(h) == 12 && lowerHex(h) {
		return h, true
	}
	slug, ok := strings.CutPrefix(id, "altrace-")
	i := len(slug) - 9
	if !ok || i < 2 || slug[i] != '-' || !lowerHex(slug[i+1:]) {
		return "", false
	}
	// A key's own prefix is made of plain words too.
	for _, p := range [...]string{"sk-", "rk-", "glpat-", "xox", "key-", "pmak-", "shp", "atatt", "xapp-", "akia", "asia", "abia", "acca", "hvs", "dapi"} {
		if strings.HasPrefix(slug, p) {
			return "", false
		}
	}
	for _, w := range strings.Split(slug[:i], "-") {
		if !plainWord(w) {
			return "", false
		}
	}
	return slug[i+1:], true
}

// plainWord is a word of under 20 lower-case letters, or of at most 10
// lower-case letters and digits that starts with a letter.
func plainWord(w string) bool {
	if w == "" || len(w) >= 20 || w[0] < 'a' || w[0] > 'z' {
		return false
	}
	rest := strings.Trim(w, "abcdefghijklmnopqrstuvwxyz")
	return rest == "" || len(w) <= 10 && strings.Trim(w, "abcdefghijklmnopqrstuvwxyz0123456789") == ""
}

// lowerHex reports lower-case hex digits and nothing else.
func lowerHex(s string) bool { return strings.Trim(s, "0123456789abcdef") == "" }

// filled is whether f has a gate or a rule in it.
func filled(f *spec.File) bool { return f != nil && len(f.Gates)+len(f.Rules) > 0 }

// checkSpec refuses a pack's spec that holds anything but gates and rules, each
// list in the order of its ids, or that a spec file could not hold (spec.Parse).
// The secret screen comes before the errors that may quote the spec.
func checkSpec(f *spec.File) error {
	switch {
	case f == nil:
		return nil
	case f.RashomonSpec != 1 || len(f.CICommands) != 0 || len(f.Facts) != 0 || f.Holdout != (spec.Holdout{}) || !filled(f):
		return errors.New("team pack: its spec is not one of version 1 with gates or rules and nothing else")
	case secretSpec(f):
		return fmt.Errorf("team pack: its spec: %w", slot.ErrSecretShaped)
	}
	for i := 1; i < len(f.Gates); i++ {
		if f.Gates[i-1].ID >= f.Gates[i].ID {
			return fmt.Errorf("team pack: gate %d repeats an id or is out of order", i+1)
		}
	}
	for i := 1; i < len(f.Rules); i++ {
		if f.Rules[i-1].ID >= f.Rules[i].ID {
			return fmt.Errorf("team pack: rule %d repeats an id or is out of order", i+1)
		}
	}
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if _, _, err := spec.Parse(b); err != nil {
		return fmt.Errorf("team pack: its spec: %w", err)
	}
	return nil
}

// secretSpec reports a secret-shaped string in any text of f's gates and rules.
// It screens what altrace's teampack screens and passes what that passes: an id
// a tool made or one of plain words (madeID), and a commit's id as a source_ref.
func secretSpec(f *spec.File) bool {
	if f == nil {
		return false
	}
	var text, paths []string
	for _, g := range f.Gates {
		text = slices.Concat(text, unmade(g.ID), []string{g.Kind, g.Match},
			g.PartialFlags, g.SuccessLine, g.FailureLine, g.EmptyRunLine, slices.Collect(maps.Keys(g.ExitCodes)),
			slices.Collect(maps.Values(g.ExitCodes)), g.Supplies, originText(g.Origin))
		paths = slices.Concat(paths, []string{g.Dir}, g.Argv, slices.Concat(g.Aliases...), g.AppliesTo)
	}
	for _, r := range f.Rules {
		text = slices.Concat(text, unmade(r.ID, r.Gate, r.AfterGate), unmade(r.Evidence...),
			[]string{r.Kind, r.Why, r.HardControl, r.Alternative, r.Pattern, r.Predicate, r.Source, r.Clause},
			r.Languages, r.Modes, r.At, r.SameRunKey,
			commandText(r.Command), commandText(r.Before), commandText(r.Then), commandText(r.After), originText(r.Origin))
		paths = slices.Concat(paths, r.Paths, r.ExcludePaths, r.InvalidatedBy, r.From, r.To, r.AppliesTo, r.DocumentedIn,
			commandPaths(r.Command), commandPaths(r.Before), commandPaths(r.Then), commandPaths(r.After))
	}
	return slices.ContainsFunc(text, secretText) || slices.ContainsFunc(paths, secretPath)
}

func commandPaths(c *spec.CommandMatch) []string {
	if c == nil {
		return nil
	}
	return c.Argv
}

func commandText(c *spec.CommandMatch) []string {
	if c == nil {
		return nil
	}
	out := slices.Concat(c.Flags, c.RequireFlags, c.SQL)
	for flag, values := range c.FlagValues {
		out = append(append(out, flag), values...)
	}
	return out
}

// originText leaves out a source_ref that is a commit's id and nothing else, or
// one after the number of its pull request (pr-7:<id>).
func originText(o *spec.RuleOrigin) []string {
	if o == nil {
		return nil
	}
	ref, commit := o.SourceRef, o.SourceRef
	if pr, after, ok := strings.Cut(ref, ":"); ok {
		if n, ok := strings.CutPrefix(pr, "pr-"); ok && n != "" && strings.Trim(n, "0123456789") == "" {
			commit = after
		}
	}
	if len(commit) >= 7 && len(commit) <= 64 && lowerHex(commit) {
		ref = ""
	}
	return []string{o.SourceKind, ref, o.ValidFrom, o.InvalidAt}
}

// unmade is ids without those madeID passes.
func unmade(ids ...string) []string { return slices.DeleteFunc(slices.Clone(ids), madeID) }

func madeID(id string) bool { return spec.MadeID(id) }

func secretText(s string) bool {
	return secretshape.Secretish(s) && secretshape.Secretish(spec.WithoutSnakeWords(s))
}

func secretPath(p string) bool {
	if !secretText(p) {
		return false
	}
	if strings.ContainsAny(p, ":@=+") || spec.HasMixedKey40(p) {
		return true
	}
	segs := strings.Split(strings.TrimPrefix(p, "/"), "/")
	for i, seg := range segs {
		if secretText(seg) && !spec.AllowedPathSegment(segs, i, seg) {
			return true
		}
	}
	return false
}

// SHIM-DELETE-AT-LANE6: cross-lane decision-row compiler shim for internal/gad/join/graph.go:220 and cmd/rashomon/plan.go.
type Refusal struct{ Row, Predicate, Reason string }

const ReasonRowKind = "row kind not compiled"

func Rules(rows []Row) ([]spec.Rule, []Refusal) {
	var out []spec.Rule
	var refused []Refusal
	taken := map[string]bool{}
	for _, row := range rows {
		if row.Status != StatusApproved || row.Tier != TierDeclared || len(row.Predicates) == 0 || expiredNow(row) {
			continue
		}
		if row.Kind != KindDecision {
			for _, p := range row.Predicates {
				if slices.Contains(spec.RulePredicates, p.Kind) {
					refused = append(refused, Refusal{Row: row.ID, Predicate: p.Kind, Reason: ReasonRowKind})
				}
			}
			continue
		}
		preds := make([][2]string, len(row.Predicates))
		for i, p := range row.Predicates {
			preds[i] = [2]string{p.Kind, p.Arg}
		}
		rs, refs := spec.ShimCompileDecisionRow(row.ID, row.Clause, row.Title, row.Source.File, row.Source.Row, row.AppliesTo, preds, taken)
		out = append(out, rs...)
		for _, ref := range refs {
			refused = append(refused, Refusal{Row: row.ID, Predicate: ref[0], Reason: ref[1]})
		}
	}
	return out, refused
}
