package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/backtest"
	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/learn"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The spec verbs that make and check a rule before a person trusts it, and
// what `rashomon learn import` does with a team pack (C3). The rules a pack
// carries go into the project's local spec, a file under the store root that
// binds nothing until `rashomon spec trust` does.

// specDraftUsage is specUsage's entries for compile and backtest.
const specDraftUsage = `  rashomon spec compile --id ID --kind KIND [--path GLOB]...
           [--exclude-path GLOB]... [--language LANG]... [--pattern RE]
           [--clause TEXT] [--why TEXT] [--hard-control TEXT]
           [--origin KIND] [--local | --out FILE] [--trust]
                               put one rule into this project's repository
                               spec, in the place of the one of its ID; KIND
                               is forbid_code, protect_path or declared_fact;
                               --local puts it in your own local spec and
                               --out writes a spec of that rule alone to FILE;
                               it applies to nothing until it is trusted, which
                               --trust then asks as spec trust does
  rashomon spec backtest [--json] [PATH]
                               replay this project's transcript copies
                               (rashomon bodies on), and the sessions its
                               records decide without one, with the spec at
                               PATH and without it, and count the sessions it would
                               have stopped; fails when it would have stopped
                               a clean one; writes nothing
  rashomon spec lock --id ID (--protect GLOB | --forbid-code PAT |
           --forbid-command CMD) [--why TEXT] [--local] [--json]
           [--failure-session ID]...
                               compile one rule, auto-select matching denied
                               sessions if omitted, replay, print its Evidence
                               Card, upsert it, and prompt to trust on a TTY
`

// defaultHardControl is a compiled rule's hard_control when none is given.
const defaultHardControl = "Stop and fix the violation before proceeding."

// specCompileExample ends the refusal of a compile that names no rule: the two
// one-line ways to a rule.
const specCompileExample = `, as in
  rashomon learn corrections --apply
  rashomon spec compile --id no-gen-edits --kind protect_path --path 'gen/**' --trust`

// specDraft is what `rashomon spec compile` was asked for.
type specDraft struct {
	rule         spec.Rule
	origin, out  string
	local, trust bool
}

// parseSpecDraft reads the verb's flags. --local and --trust stand alone, and
// each other takes the argument after it; the ones that name a list may be
// given again, and any other only once.
func parseSpecDraft(args []string) (specDraft, error) {
	var d specDraft
	one := map[string]*string{"--id": &d.rule.ID, "--kind": &d.rule.Kind, "--pattern": &d.rule.Pattern, "--clause": &d.rule.Clause,
		"--why": &d.rule.Why, "--hard-control": &d.rule.HardControl, "--origin": &d.origin, "--out": &d.out}
	list := map[string]*[]string{"--path": &d.rule.Paths, "--exclude-path": &d.rule.ExcludePaths, "--language": &d.rule.Languages}
	alone := map[string]*bool{"--local": &d.local, "--trust": &d.trust}
	for i := 0; i < len(args); i++ {
		name := args[i]
		if on := alone[name]; on != nil {
			*on = true
			continue
		}
		if one[name] == nil && list[name] == nil {
			return d, fmt.Errorf("unknown argument %q", name)
		}
		if i++; i == len(args) || args[i] == "" {
			return d, fmt.Errorf("%s needs a value", name)
		}
		if to := list[name]; to != nil {
			*to = append(*to, args[i])
			continue
		}
		if *one[name] != "" {
			return d, fmt.Errorf("%s is given twice", name)
		}
		*one[name] = args[i]
	}
	if d.rule.ID == "" {
		return d, errors.New("spec compile needs --id" + specCompileExample)
	}
	if d.rule.Kind == "" {
		return d, errors.New("spec compile needs --kind")
	}
	if d.local && d.out != "" {
		return d, errors.New("spec compile takes one of --local and --out")
	}
	return d, d.stated()
}

// stated refuses a rule that would hold nothing: a kind whose own fields this
// verb has no flag for, or one given without them. spec.Parse takes such a
// rule and the evaluator never decides it.
func (d specDraft) stated() error {
	switch spec.RuleKind(d.rule.Kind) {
	case spec.ForbidCode:
		if d.rule.Pattern == "" {
			return errors.New("a forbid_code rule needs --pattern")
		}
	case spec.ProtectPath:
		if len(d.rule.Paths) == 0 {
			return errors.New("a protect_path rule needs --path")
		}
	case spec.FactRule:
		if len(d.rule.Paths) == 0 || d.rule.Clause == "" {
			return errors.New("a declared_fact rule needs --path and --clause")
		}
	default:
		return fmt.Errorf("spec compile writes a forbid_code, protect_path or declared_fact rule, not %q; write any other in the spec file", d.rule.Kind)
	}
	return nil
}

// plainClause is a clause as a spec may hold it: its charset has no < or >, so
// a comparison is written in words, and white space is one space.
func plainClause(s string) string {
	s = strings.NewReplacer("<=", " at most ", ">=", " at least ").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

// cmdSpecCompile is `rashomon spec compile`: one rule, stated in flags, put
// into the project's spec (specTargetHere), or alone in a spec file at --out,
// over what is there. It promotes nothing: an origin given is recorded on the
// rule, and `rashomon spec backtest` is what holds a mined one to its failure.
// --trust asks, once the file is written, what `rashomon spec trust` asks; an
// --out that verb would not take is refused before anything is written.
func cmdSpecCompile(args []string, stdout io.Writer) error {
	if err := refuseSpecAgent("a spec's rules become notes to your agent once trusted", "spec compile"); err != nil {
		return err
	}
	d, err := parseSpecDraft(args)
	if err != nil {
		return err
	}
	r := d.rule
	r.Clause = plainClause(r.Clause)
	r.Why = cmp.Or(r.Why, r.Clause, "Author-declared project rule.")
	r.HardControl = cmp.Or(r.HardControl, defaultHardControl)
	if d.origin != "" {
		r.Origin = &spec.RuleOrigin{SourceKind: d.origin}
	}
	f, err := compile.BuildSpec([]compile.Candidate{{Rule: &r}})
	if err != nil {
		return err
	}
	if len(f.Rules) == 0 {
		return errors.New("a path of the rule is shaped like a secret, so nothing was written")
	}
	out, err := writeSpecDraft(d, f)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(stdout, "wrote the %s rule %s to %s; rashomon spec backtest %s replays it\n", r.Kind, r.ID, shown(out), shellWord(out)); err != nil {
		return err
	}
	switch {
	case d.trust:
		return trustSpecAt(out, stdout)
	case d.out == "":
		return sayTrustNext(out, stdout)
	}
	return nil
}

// writeSpecDraft writes f, the one rule d states, where d says, and is that
// path.
func writeSpecDraft(d specDraft, f spec.File) (string, error) {
	if d.out == "" {
		path, err := specTargetHere(d.local)
		if err != nil {
			return "", err
		}
		return path, upsertSpecFile(path, f)
	}
	if d.trust {
		if _, err := specPath([]string{d.out}); err != nil {
			return "", fmt.Errorf("%w; nothing was written", err)
		}
	}
	path, err := filepath.Abs(d.out)
	if err != nil {
		return "", err
	}
	return path, writeSpecFile(path, f)
}

// writeSpecFile writes f at path, making the directories above it. What
// spec.Parse would not read back is not written.
func writeSpecFile(path string, f spec.File) error {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	if _, _, err := spec.Parse(b); err != nil {
		return fmt.Errorf("%s would not read as a spec: %w; nothing was written", shown(path), err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return store.ReplaceFile(path, append(b, '\n'))
}

// cmdSpecBacktest is `rashomon spec backtest [--json] [--failure-session ID] [PATH]`:
// the promotion gate (Q1) over this project's transcript copies. It writes
// nothing outside the replay's scratch stores.
func cmdSpecBacktest(args []string, stdout io.Writer) error {
	asJSON := false
	var failures []string
	var rest []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			asJSON = true
		case "--failure-session":
			if i+1 >= len(args) || args[i+1] == "" {
				return errors.New("--failure-session requires a session ID")
			}
			i++
			failures = append(failures, args[i])
		default:
			rest = append(rest, args[i])
		}
	}
	args = rest
	if len(args) > 1 {
		return errors.New("spec backtest takes at most one PATH")
	}
	var path string
	var err error
	if len(args) == 1 && args[0] != "--local" {
		if strings.HasPrefix(args[0], "--") {
			return fmt.Errorf("unknown argument %q", args[0])
		}
		path, err = filepath.Abs(args[0])
	} else {
		path, err = specPath(args)
	}
	if err != nil {
		return err
	}
	f, err := readSpecFile(path)
	if err != nil {
		return err
	}
	root, sessions, scope, err := recordedSessionsFor(f)
	if err != nil {
		return err
	}
	if err := markFailureSessions(sessions, failures); err != nil {
		return err
	}
	score, ok, err := backtest.VerifyPromotion(gateOrigin(path, f), *f, root, scope, sessions)
	if err != nil {
		return err
	}
	doc := buildBacktestDoc(score, ok)
	if asJSON {
		err = json.NewEncoder(stdout).Encode(doc)
	} else {
		_, err = io.WriteString(stdout, formatBacktestLine(path, len(sessions), doc))
	}
	switch {
	case err != nil:
		return err
	case !ok && score.FalseBlocks > 0:
		return fmt.Errorf("%s would have stopped %d clean sessions, so it does not pass", shown(path), score.FalseBlocks)
	case !ok && score.TrueHits >= 1 && score.CleanSessions == 0:
		return fmt.Errorf("%s holds a rule mined from sessions that has insufficient clean controls: no clean session was replayed, so it stays advisory and does not pass", shown(path))
	case !ok:
		return fmt.Errorf("%s holds a rule mined from sessions that stops no recorded session with its failure, so it does not pass", shown(path))
	}
	return nil
}

// markFailureSessions marks each session failures names as a target failure.
// A named session that is not on record is an error that lists every such ID
// once, in the order given: dropped silently, the score would read as if the
// failure had been replayed.
func markFailureSessions(sessions []backtest.SessionTranscript, failures []string) error {
	var missing []string
	for _, id := range failures {
		found := false
		for i := range sessions {
			if sessions[i].ID == id {
				sessions[i].TargetFailure, found = true, true
			}
		}
		if !found && !slices.Contains(missing, id) {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("--failure-session names no recorded session: %s; nothing was replayed", strings.Join(missing, ", "))
	}
	return nil
}

// recordedSessionsFor is recordedSessions, and those f can be replayed over from
// the store's records alone, with no copy kept (withV5Sessions).
func recordedSessionsFor(f *spec.File) (root string, sessions []backtest.SessionTranscript, scope string, err error) {
	root, sessions, scope, err = recordedSessions()
	if err == nil {
		sessions, scope, err = withV5Sessions(*f, root, scope, sessions)
	}
	return root, sessions, scope, err
}

// recordedSessions is the working directory's project root, the sessions its
// transcript copies hold and the store's record scope: no session where there
// is no store or no copy. No copy says which failure it holds, so each session
// is a clean one.
func recordedSessions() (root string, sessions []backtest.SessionTranscript, scope string, err error) {
	root, dir, err := bodiesProject()
	if err != nil {
		return "", nil, "", err
	}
	st, err := openStoreForRead()
	if errors.Is(err, store.ErrNoStore) {
		return root, nil, store.RecordScopeV4, nil
	}
	if err != nil {
		return "", nil, "", err
	}
	copies, err := st.BodyCopies(dir)
	if err != nil {
		return "", nil, "", err
	}
	scope, _ = store.RecordScopeMarker(st.Root()) // v4 when there is none
	for _, path := range copies {
		f, err := os.Open(path)
		if err != nil {
			return "", nil, "", err
		}
		id, calls, err := backtest.Calls(f)
		f.Close() //nolint:errcheck // read-only
		if err != nil {
			return "", nil, "", err
		}
		if id != "" {
			sessions = append(sessions, backtest.SessionTranscript{ID: id, Calls: calls})
		}
	}
	return root, sessions, scope, nil
}

// localSpecArg is the local spec that arg names, "" where it names none: with
// --local, the working directory's project's, and else a path of a local
// spec's shape. It is spelled as discovery spells it, under the store root as
// that is given, since a binding is matched by its path. One under no store of
// this machine is refused, for discovery never reads it.
func localSpecArg(arg string) (string, error) {
	p, err := filepath.Abs(arg)
	if err != nil {
		return "", err
	}
	if arg != "--local" && !spec.IsLocalPath(p) {
		return "", nil
	}
	root, err := store.DefaultRoot()
	if err != nil {
		return "", err
	}
	if arg == "--local" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		return hook.LocalSpecPath(root, cwd), nil
	}
	project := filepath.Dir(p)
	under, err := os.Stat(filepath.Dir(filepath.Dir(project)))
	if own, oerr := os.Stat(root); err != nil || oerr != nil || !os.SameFile(under, own) {
		return "", fmt.Errorf("%s is not under this machine's store, so discovery does not read it", shown(arg))
	}
	return spec.LocalPath(root, filepath.Base(project)), nil
}

// trustProject is the project a trust of the spec at path is bound to: for the
// local spec of the working directory's own project, that project's key, and
// for any other spec the one its path names. Discovery takes either for a
// local spec (hook.DiscoverSpec).
func trustProject(root, path string) string {
	if cwd, err := os.Getwd(); err == nil && spec.IsLocalPath(path) && hook.LocalSpecPath(root, cwd) == path {
		if key := baseline.Key(cwd); key != "" {
			return key
		}
	}
	return hook.SpecProject(path)
}

// unbindSpec takes back the trust of the spec at path. A local spec may be
// bound from each clone of its project, and is untrusted for all of them.
func unbindSpec(b *spec.Bindings, path string) bool {
	if !spec.IsLocalPath(path) {
		return b.Unbind(hook.SpecProject(path), path)
	}
	was := false
	for _, x := range slices.Clone(b.Bindings) {
		if x.SpecPath == path && b.Unbind(x.ProjectRoot, path) {
			was = true
		}
	}
	return was
}

// packLessons is the team pack b as learn import takes it: its rows as a
// lessons file, nil for a pack with none, and its gates and rules, nil for a
// pack with none. knowledge.ParsePackSpecFor decides whether the pack is good
// now and is one for the repository rid. A row whose text names a host refuses
// the whole pack, since a person could never approve it; the error names the
// row and not the host. The approval a row carries is another person's on
// another machine, so it is not read.
func packLessons(b []byte, rid string) ([]byte, *spec.File, error) {
	rows, pack, err := knowledge.ParsePackSpecFor(b, time.Now(), rid)
	if err != nil {
		return nil, nil, fmt.Errorf("learn: nothing was imported: %w", err)
	}
	if len(rows) == 0 {
		return nil, pack, nil
	}
	type lesson struct {
		ID      string `json:"id"`
		Text    string `json:"text"`
		Source  string `json:"source"`
		Tainted bool   `json:"tainted"`
	}
	var file struct {
		Lessons []lesson `json:"lessons"`
	}
	for i, r := range rows {
		text := cmp.Or(r.Clause, r.Title)
		if slot.RefuseHosts(text) != nil {
			return nil, nil, fmt.Errorf("learn: team pack row %d: the text names a host or an address, so nothing was imported", i+1)
		}
		file.Lessons = append(file.Lessons, lesson{ID: packLessonID(r.ID), Text: text, Source: learn.SourcePack, Tainted: true})
	}
	out, err := json.Marshal(file)
	return out, pack, err
}

// packLessonID is a row's id as a lesson's, cut to the length one may have. An
// id a tool made ends in digest digits, and with its prefix it is long enough
// for the entropy test to take for a key, which would refuse the whole import:
// it becomes pack- and those digits, the same each time.
func packLessonID(id string) string {
	if digits, ok := knowledge.GeneratedID(id); ok {
		return "pack-" + digits
	}
	return id[:min(len(id), 64)]
}

// importFreshPack is `rashomon learn import FILE` where there is no store, and
// so no ledger to add a lesson to: a team pack of rules alone needs none. For
// any other file it is noStore, the error the ledger gave.
func importFreshPack(path string, noStore error, stdout io.Writer) error {
	b, err := regfile.ReadCapped(path, learn.ImportMaxBytes)
	if err != nil {
		return err
	}
	if !knowledge.IsTeamPack(b) {
		return noStore
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	rid, _, err := baseline.RepoIDErr(cwd)
	if err != nil {
		return err
	}
	lessons, pack, err := packLessons(b, rid)
	if err != nil {
		return err
	}
	if lessons != nil {
		return noStore
	}
	return importPackSpec(cwd, pack, stdout)
}

// importPackSpec merges a pack's gates and rules into cwd's project's local
// spec and says how to trust them.
func importPackSpec(cwd string, pack *spec.File, stdout io.Writer) error {
	path, err := mergeLocalSpec(cwd, pack)
	if err != nil {
		return err
	}
	return sayPackSpec(path, pack, stdout)
}

func sayPackSpec(path string, pack *spec.File, stdout io.Writer) error {
	_, err := fmt.Fprintf(stdout, "imported %d rules and %d gates to %s; run rashomon spec trust %s to activate\n",
		len(pack.Rules), len(pack.Gates), shown(path), shellWord(path))
	return err
}

// mergeLocalSpec puts pack's gates and rules into the local spec of cwd's
// project (upsertSpecFile) and is its path. Each says a team pack is where it
// came from. A pack that would have stopped a clean session recorded here is
// refused (Q1). A trust of the file as it was does not cover it as it is.
func mergeLocalSpec(cwd string, pack *spec.File) (string, error) {
	root, err := store.DefaultRoot()
	if err != nil {
		return "", err
	}
	path := hook.LocalSpecPath(root, cwd)
	if path == "" {
		return "", errors.New("this directory names no project, so nothing was imported")
	}
	in := fromPack(pack)
	project, sessions, scope, err := recordedSessionsFor(&in)
	if err != nil {
		return "", err
	}
	score, ok, err := backtest.VerifyPromotion(&spec.RuleOrigin{SourceKind: spec.OriginTeamPack}, in, project, scope, sessions)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("the pack's rules would have stopped %d of the %d clean sessions recorded here, so nothing was imported", score.FalseBlocks, score.CleanSessions)
	}
	return path, upsertSpecFile(path, in)
}

// fromPack is a copy of f whose every gate and rule names a team pack as its
// source, with the window and the reference it had.
func fromPack(f *spec.File) spec.File {
	stamp := func(o *spec.RuleOrigin) *spec.RuleOrigin {
		var out spec.RuleOrigin
		if o != nil {
			out = *o
		}
		out.SourceKind = spec.OriginTeamPack
		return &out
	}
	out := *f
	out.Gates, out.Rules = slices.Clone(f.Gates), slices.Clone(f.Rules)
	for i := range out.Gates {
		out.Gates[i].Origin = stamp(out.Gates[i].Origin)
	}
	for i := range out.Rules {
		out.Rules[i].Origin = stamp(out.Rules[i].Origin)
	}
	return out
}

// mergedByID is have with each of add in the place of the one of its id, or
// after the others.
func mergedByID[T any](have, add []T, id func(T) string) []T {
	for _, x := range add {
		if i := slices.IndexFunc(have, func(y T) bool { return id(y) == id(x) }); i >= 0 {
			have[i] = x
			continue
		}
		have = append(have, x)
	}
	return have
}
