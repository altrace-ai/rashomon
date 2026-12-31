package directive

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/session"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// This file is contract C5's two pure ends (pre-freeze Q2): ClassifyPrompt,
// from one prompt's words to the items its directive record holds, and
// ProjectRules, from the directives a session's fold says stand to the rules
// they are enforced as. No item holds a word of the person's: a clause is its
// keyed digest and its length, a path is one the project has, and a program
// is one of a closed list, with a subcommand of a closed table or none.

// factPrefix opens a directive's fact id, and factDomain its digest's input.
const (
	factPrefix = "fact:dir:"
	factDomain = "\x00rashomon-fact-v2\x00dir\x00"
)

// kindRevoke is the kind of an item that takes directives back, and the op of
// one; every other item's op is opAdd.
const (
	kindRevoke = "revoke"
	opAdd      = "add"
)

// The polarities of an item.
const (
	polarityPos  = "pos"
	polarityNeg  = "neg"
	polarityNone = "none"
)

// prompter is ClassifyPrompt's state: what the digests are keyed by, the
// directives that stood before the prompt, and the items read from it so far.
type prompter struct {
	root, sessionID string
	key             []byte
	standing        []session.DirectiveRef
	items           []store.DirectiveItem
}

// ClassifyPrompt is the directive items one prompt states, in the order
// stated: each clause of its own text that is a rule line, a directive, a
// correction or a revoke (senseOf), as standingOf reads them, so a clause
// addressed to another reader leaves itself and every later one out. With
// includeIntent the prompt is the session's first, and what it asks for
// (opening) comes first as an intent, unless directives say all of it.
// standing is what the session's fold holds: an open one is replaced when the
// prompt revokes it or says otherwise (replaces). A path is kept only where
// projectRoot, when not "", has it.
func ClassifyPrompt(prompt string, projectRoot string, installKey []byte, sessionID string, standing []session.DirectiveRef, includeIntent bool) []store.DirectiveItem {
	p := prompter{root: projectRoot, sessionID: sessionID, key: installKey, standing: standing}
	stated := map[string]bool{}
	for _, c := range promptClauses(prompt) {
		sn := senseOf(c)
		if sn.class == classAddressed {
			break
		}
		if p.state(c.said, sn) {
			stated[c.said] = true
		}
	}
	t := intent.ParseScopeTicket([]byte(prompt))
	stampScope := func(items []store.DirectiveItem) []store.DirectiveItem {
		if t.Mode == intent.ScopeFullVerify {
			return items
		}
		if len(items) == 0 {
			it := p.item("", KindIntent, polarityNone)
			it.ScopeMode, it.ScopeFlags = t.Mode, t.Flags
			return []store.DirectiveItem{it}
		}
		items[0].ScopeMode, items[0].ScopeFlags = t.Mode, t.Flags
		return items
	}
	if !includeIntent {
		return stampScope(p.items)
	}
	said := opening(prompt)
	covered := func(c clause) bool { return stated[c.said] }
	if cs := clauses(said); len(cs) == 0 || !slices.ContainsFunc(cs, func(c clause) bool { return !covered(c) }) {
		return stampScope(p.items)
	}
	return stampScope(slices.Insert(p.items, 0, p.item(said, KindIntent, polarityNone)))
}

// ClassifyQueuedPrompts classifies each queued prompt row separately in order,
// advancing standing directives between rows so a bare revoke in row 2 revokes
// only row 1 (not an earlier turn's prompt) and an addressed clause in row 1
// does not discard row 2.
func ClassifyQueuedPrompts(prompts []string, projectRoot string, installKey []byte, sessionID string, standing []session.DirectiveRef) []store.DirectiveItem {
	var all []store.DirectiveItem
	cur := slices.Clone(standing)
	nextSeq := int64(1)
	for _, d := range cur {
		nextSeq = max(nextSeq, d.StatedAt+1)
	}
	for _, prompt := range prompts {
		items := ClassifyPrompt(prompt, projectRoot, installKey, sessionID, cur, false)
		if len(items) == 0 {
			continue
		}
		all = append(all, items...)
		for _, it := range items {
			status := session.ReqSuperseded
			if it.Op == kindRevoke || it.Kind == kindRevoke {
				status = session.ReqDropped
			}
			for i := range cur {
				if slices.Contains(it.ReplacesFactIDs, cur[i].FactID) {
					cur[i].Status = status
				}
			}
			if it.Op == opAdd && it.FactID != "" {
				ref := session.DirectiveRef{FactID: it.FactID, Kind: it.Kind, Polarity: it.Polarity,
					SaidDigest: it.SaidDigest, SaidBytes: it.SaidBytes, Status: session.ReqOpen, StatedAt: nextSeq,
					ScopePaths: it.ScopePaths, ScopePathDigests: it.ScopePathDigests, Programs: it.Programs}
				if i := slices.IndexFunc(cur, func(q session.DirectiveRef) bool { return q.FactID == ref.FactID }); i >= 0 {
					cur[i] = ref
				} else {
					cur = append(cur, ref)
				}
			}
		}
		nextSeq++
	}
	return all
}

// state adds the item of one clause, and reports whether it states a
// directive or a correction.
func (p *prompter) state(said string, sn sense) bool {
	kind, polarity := KindDirective, polarityPos
	switch sn.class {
	case classRule, classDirective:
		if sn.neg {
			polarity = polarityNeg
		}
	case classCorrection:
		kind, polarity = KindCorrection, polarityNone
	case classRevoke:
		kind, polarity = kindRevoke, polarityNone
	default:
		return false
	}
	it := p.item(said, kind, polarity)
	it.ReplacesFactIDs = p.replaces(said, it, sn)
	p.items = slices.DeleteFunc(p.items, func(was store.DirectiveItem) bool { return was.FactID == it.FactID })
	p.items = append(p.items, it)
	return kind != kindRevoke
}

// item is said as a record holds it, replacing nothing yet.
func (p *prompter) item(said, kind, polarity string) store.DirectiveItem {
	digest := intent.SaidDigest(p.key, said)
	progs := programsOf(said)
	if polarity == polarityNeg {
		progs = forbiddenProgramsOf(said)
	}
	it := store.DirectiveItem{FactID: p.factID(digest, kind), Op: opAdd, Kind: kind, Polarity: polarity,
		SaidDigest: digest, SaidBytes: len(said), ReplacesFactIDs: []string{}, ScopePaths: scopePaths(p.root, said),
		ScopePathDigests: []string{}, Programs: progs}
	if kind == kindRevoke {
		it.Op = kindRevoke
	}
	for _, rel := range it.ScopePaths {
		it.ScopePathDigests = append(it.ScopePathDigests, intent.PathDigest(p.key, rel))
	}
	return it
}

// factID is the id of a clause of kind in the session: under the install key,
// so the same words said again are one fact and no id gives them away.
func (p *prompter) factID(saidDigest, kind string) string {
	h := hmac.New(sha256.New, p.key)
	h.Write([]byte(factDomain + p.sessionID + "\x00" + saidDigest + "\x00" + kind))
	return factPrefix + hex.EncodeToString(h.Sum(nil))[:24]
}

// replaces is the ids of the directives it takes the place of, among those
// that stood and those this prompt stated before it. The fold keeps no terms,
// so what 4.5 decides by shared terms is decided here by the words' digest, a
// path or a program in common: a revoke takes back every one that shares, and
// a directive every one that shares and is of the opposite polarity, or any
// that shares when it holds a replacing word. A bare revoke ("forget that",
// fewer than two terms) takes back what this prompt stated before it and what
// the last prompt that stated any did, as standing.revokeSince does.
func (p *prompter) replaces(said string, it store.DirectiveItem, sn sense) []string {
	bare := sn.bare()
	pathOK := !sn.permitting || !readOnlyLeave(said, it.ScopePaths)
	last := int64(0)
	for _, d := range p.standing {
		if d.Status == session.ReqOpen && d.Kind != KindIntent {
			last = max(last, d.StatedAt)
		}
	}
	out := []string{}
	add := func(d session.DirectiveRef, recent bool) {
		if sn.permitting && d.Polarity != polarityNeg {
			return
		}
		shares := d.SaidDigest == it.SaidDigest || pathOK && overlap(d.ScopePathDigests, it.ScopePathDigests) || overlapPrograms(d.Programs, it.Programs)
		opposite := d.Polarity == polarityPos && it.Polarity == polarityNeg || d.Polarity == polarityNeg && it.Polarity == polarityPos
		takes := shares && (opposite || sn.replacing || sn.class == classRevoke) || bare && recent
		if takes && d.FactID != it.FactID && !slices.Contains(out, d.FactID) {
			out = append(out, d.FactID)
		}
	}
	for _, d := range p.standing {
		if d.Status == session.ReqOpen && d.Kind != KindIntent {
			add(d, d.StatedAt == last)
		}
	}
	for _, was := range p.items {
		if was.Op == opAdd {
			add(session.DirectiveRef{FactID: was.FactID, Polarity: was.Polarity, SaidDigest: was.SaidDigest,
				ScopePathDigests: was.ScopePathDigests, Programs: was.Programs}, true)
		}
	}
	return out
}

// overlap reports whether a and b hold a string in common.
func overlap(a, b []string) bool {
	return slices.ContainsFunc(a, func(s string) bool { return slices.Contains(b, s) })
}

const (
	readVerbs  = "read reading inspect inspecting view viewing check checking examine examining look looking open opening browse browsing scan scanning search searching grep grepping reference referencing"
	writeVerbs = "edit editing modify modifying write writing touch touching change changing update updating delete deleting remove removing create creating patch patching rewrite rewriting refactor refactoring fix fixing rename renaming move moving replace replacing add adding"
	detWords   = "the a an this that each every"
)

// readOnlyLeave reports whether said names a read-only inspection ("you can
// read pkg/a.go") with no non-negated write verb and no mutating command, so
// leave to read a path does not lift a ban on editing it.
func readOnlyLeave(said string, paths []string) bool {
	if len(forbiddenProgramsOf(said)) > 0 {
		return false
	}
	hasRead, prev := false, ""
	for _, t := range tokensOf(unquoted(said)) {
		if t.code || strings.ContainsAny(t.text, "/.\\") || slices.Contains(paths, path.Clean(t.text)) {
			prev = ""
			continue
		}
		ws := wordsOf(t.text)
		if slices.ContainsFunc(ws, func(w string) bool { return w == "without" || w == "not" || w == "never" }) {
			break
		}
		for _, w := range ws {
			if hasWord(writeVerbs, w) {
				return false
			}
			if hasWord(readVerbs, w) && !hasWord(detWords, prev) {
				hasRead = true
			}
			prev = w
		}
	}
	return hasRead
}

// overlapPrograms reports whether a and b name a program in common, one of
// them perhaps by a subcommand alone: leave to use git takes back a ban on git
// commit, and leave to push an image one on docker.
func overlapPrograms(a, b []string) bool {
	return slices.ContainsFunc(a, func(x string) bool {
		return slices.ContainsFunc(b, func(y string) bool {
			return x == y || strings.HasPrefix(x, y+" ") || strings.HasPrefix(y, x+" ")
		})
	})
}

// token is one word of a clause as a path or a program may be written, its
// marks and brackets left out: code says it stood in a code span, and alone
// that it was the whole of one.
type token struct {
	text        string
	code, alone bool
}

// tokensOf is the tokens of a clause: cut at spaces, quotes, braces, angle
// brackets, commas and semicolons, a code span apart from the words around
// it, each without what stands around it (bareWord).
func tokensOf(said string) []token {
	var out []token
	spans := strings.Split(said, "`")
	for i, span := range spans {
		words := strings.FieldsFunc(span, func(r rune) bool {
			return strings.ContainsRune(" \t\r\n\"'“”‘’,;{}<>", r)
		})
		code := i%2 == 1 && i < len(spans)-1
		for _, w := range words {
			if w = bareWord(w); w != "" {
				out = append(out, token{text: w, code: code, alone: code && len(words) == 1})
			}
		}
	}
	return out
}

// bareWord is w without the marks at its ends and the round or square
// brackets around it: a pair that holds all of it, and one half whose other
// is in another word ("(see internal/x.go)"). A pair inside it is a path's
// own ("app/[id]/page.tsx", "(auth)/login.tsx").
func bareWord(w string) string {
	for {
		was := w
		w = strings.TrimRight(strings.TrimLeft(w, "@!?:"), ".!?:")
		if w == "" {
			return w
		}
		switch end := bracketEnd(w); {
		case w[0] != '(' && w[0] != '[':
		case end < 0:
			w = w[1:]
		case end == len(w)-1:
			w = w[1:end]
		}
		if n := len(w); n > 0 && (w[n-1] == ')' && strings.Count(w, ")") > strings.Count(w, "(") ||
			w[n-1] == ']' && strings.Count(w, "]") > strings.Count(w, "[")) {
			w = w[:n-1]
		}
		if w == was {
			return w
		}
	}
}

// bracketEnd is the place where the bracket that opens w closes, or -1.
func bracketEnd(w string) int {
	depth := 0
	for i := 0; i < len(w); i++ {
		switch w[i] {
		case '(', '[':
			depth++
		case ')', ']':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// scopePaths is the project-relative paths a clause names and root has,
// sorted, each once; none when root is "". A plain word that is a
// directory's name is an English word first ("never skip a test" beside
// test/), so it counts only with a slash or as a code span of its own.
func scopePaths(root, said string) []string {
	out := []string{}
	if root == "" {
		return out
	}
	for _, t := range tokensOf(said) {
		if path.IsAbs(t.text) || strings.ContainsAny(t.text, "*?\\\x00") {
			continue
		}
		rel := path.Clean(t.text)
		if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
			continue
		}
		fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || fi.IsDir() && !t.alone && !strings.Contains(t.text, "/") {
			continue
		}
		out = append(out, rel)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// programsOf is the programs of the closed list that a clause names, sorted,
// each once, one with its subcommand where a word of the closed table follows
// it ("git push").
func programsOf(said string) []string { return programsIn(tokensOf(said), false) }

// programsIn is the programs ts names. A word after a program is kept only
// where subcommands or services lists it for that program, so no word of the
// person's is. With forbids the programs are what a "do not" bans, and a read is
// never one: a subcommand that only reads names nothing, and neither does a
// program of many subcommands named alone, whose reads every session needs. A
// two-letter runner is an English word until a subcommand of its own follows.
func programsIn(ts []token, forbids bool) []string {
	out := []string{}
	for i := 0; i < len(ts); i++ {
		prog := ts[i].text
		runner := twoLetterRunner(prog)
		if !runner && !closedProgram(prog) && !packageProgram(prog) {
			continue
		}
		acts, looks := subcommands(prog)
		at, service := subcommandAt(ts, i+1), ""
		for steps := 0; steps < 2 && at < len(ts) && hasWord(services(prog), ts[at].text); steps++ {
			service += ts[at].text + " "
			at = subcommandAt(ts, at+1)
		}
		sub, reads := "", false
		if at < len(ts) {
			if reads = hasWord(looks, ts[at].text); reads || hasWord(acts, ts[at].text) {
				sub = service + ts[at].text
			}
		}
		switch {
		case runner && sub == "":
		case forbids && (reads || sub == "" && multiSubcommandProgram(prog)):
		case sub == "":
			out = append(out, prog)
		default:
			out = append(out, prog+" "+sub)
		}
		if sub != "" {
			i = at // the subcommand is no program of its own ("git rm")
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// subcommandAt is the place in ts of the first word from i on that is no flag,
// len(ts) for none. A flag of valueFlags takes the word after it.
func subcommandAt(ts []token, i int) int {
	for i < len(ts) && strings.HasPrefix(ts[i].text, "-") {
		if hasWord(valueFlags, ts[i].text) {
			i++
		}
		i++
	}
	return min(i, len(ts))
}

// valueFlags are the flags that stand before a subcommand and take the word
// after them: a directory, a setting, or which cluster or account is meant.
const valueFlags = "-C -c --context --profile --region --namespace -n --project"

// hasWord reports whether w is one of the words of list, which spaces part.
func hasWord(list, w string) bool { return slices.Contains(strings.Fields(list), w) }

// subcommands is the closed table of a program's subcommands: those that
// change something, and those that only read. Both are "" for a program whose
// first word is no subcommand, or is one this table does not know.
func subcommands(prog string) (acts, reads string) {
	switch prog {
	case "git":
		return "commit push reset rebase merge checkout switch restore clean stash tag cherry-pick am revert pull fetch clone rm mv add init " +
				"submodule worktree bisect notes config gc prune",
			"status diff log show rev-parse branch blame grep ls-files cat-file describe shortlog reflog"
	case "docker":
		return "push pull rm rmi stop kill prune system compose run exec build tag login logout volume network restart start",
			"ps images inspect logs info version stats"
	case "kubectl":
		return "delete apply create patch replace scale rollout drain cordon uncordon taint exec edit label annotate expose run set",
			"get describe logs top explain diff version cluster-info config"
	case "terraform":
		return "destroy apply import taint untaint state force-unlock init workspace",
			"plan show output validate fmt version providers graph"
	case "aws", "gcloud":
		return "delete rm rb remove terminate destroy deploy create update put sync cp mv", "describe list get ls"
	case "launchctl", "systemctl":
		return "start stop restart reload enable disable load unload bootstrap bootout kill mask unmask",
			"status list is-active is-enabled show cat"
	}
	switch {
	case packageProgram(prog):
		return "install add remove uninstall update upgrade publish unpublish init link pack audit ci clean build rebuild set config login logout adduser",
			"list ls outdated info view show search why version help test check whoami cache"
	case twoLetterRunner(prog):
		return "install get generate mod work clean run build", "test vet list env version doc"
	}
	return "", ""
}

// services is the closed list of the services a cloud program's subcommand may
// stand behind ("aws s3 rm"), "" for every other program.
func services(prog string) string {
	switch prog {
	case "aws":
		return "s3 s3api ec2 iam rds lambda dynamodb cloudformation cloudfront ecs ecr eks sns sqs ssm secretsmanager route53 logs kms sts"
	case "gcloud":
		return "compute sql storage run functions container iam projects app pubsub secrets dns artifacts instances clusters services topics subscriptions jobs disks firewalls networks buckets"
	}
	return ""
}

// multiSubcommandProgram reports a program whose subcommands are of the closed
// table, some of which only read.
func multiSubcommandProgram(prog string) bool {
	switch prog {
	case "git", "docker", "kubectl", "terraform", "aws", "gcloud", "launchctl", "systemctl":
		return true
	}
	return packageProgram(prog) || twoLetterRunner(prog)
}

// forbiddenProgramsOf is programsOf for a negative directive, excluding
// negated-omission or continuation clauses ("never skip npm test", "don't stop
// until git push succeeds", "never commit without running npm test") where the
// named program is what the person demands rather than forbids.
func forbiddenProgramsOf(said string) []string {
	ws := wordsOf(unquoted(said))
	for i, w := range ws {
		if i > 0 {
			if acts, _ := subcommands(ws[i-1]); hasWord(acts, w) {
				continue // "docker stop" is what is banned, not an omission
			}
		}
		switch w {
		case "skip", "skipping", "omit", "omitting", "bypass", "bypassing", "stop", "stopping", "finish", "finishing":
			return []string{}
		}
	}
	ts := tokensOf(said)
	if i := slices.IndexFunc(ts, func(t token) bool {
		low := strings.ToLower(t.text)
		return !t.code && (low == "without" || low == "until" || low == "unless")
	}); i >= 0 {
		ts = ts[:i]
	}
	return programsIn(ts, true)
}

// closedProgram reports a program a directive may be enforced on, in the case
// it is run by.
func closedProgram(w string) bool {
	switch w {
	case "rm", "git", "psql", "mysql", "redis-cli", "kubectl", "terraform", "aws", "gcloud", "docker", "curl", "wget",
		"chmod", "chown", "sudo", "dd", "mkfs", "launchctl", "systemctl":
		return true
	}
	return false
}

// packageProgram reports a language's package manager. shape's table is asked
// which words are one, since no line outside the graph's language packages
// names a language's tools (LANG-0). Of that table's words, a two-letter one
// is an English word or too short to tell from one, and so are the operating
// system's three named here and the ones over five letters.
func packageProgram(w string) bool {
	if len(w) < 3 || len(w) > 5 || strings.Trim(w, "abcdefghijklmnopqrstuvwxyz0123456789") != "" {
		return false
	}
	switch w {
	case "gem", "apt", "brew":
		return false
	}
	return shape.Derive("Bash", []byte(`{"command":"`+w+`"}`), nil).VerbClass == shape.VerbPackage
}

// twoLetterRunner reports a language's own tool whose name is two letters, asked
// of shape's table as packageProgram asks it (LANG-0): the word whose "test" is
// a test run.
func twoLetterRunner(w string) bool {
	return len(w) == 2 && strings.Trim(w, "abcdefghijklmnopqrstuvwxyz") == "" &&
		shape.Derive("Bash", []byte(`{"command":"`+w+` test"}`), nil).VerbClass == shape.VerbTest
}

// The text of a projected rule: closed words, never the person's.
const (
	ruleControl    = "session standing directive"
	rulePathWhy    = "standing negative path directive in this session"
	ruleCommandWhy = "standing negative command directive in this session"
)

// ProjectRules is the rules the directives in ds are enforced as: a
// protect_path over the paths of a standing "do not", or, for one that names
// programs and no path, a forbid_command for each. Every other directive, a
// positive one, one replaced or taken back, and one that names no program and
// whose paths the record scope withheld, projects none. Source is SourceImplied, so TrustOf reads
// each as Builtin.
func ProjectRules(ds []session.DirectiveRef) []spec.DeclaredRule {
	var out []spec.DeclaredRule
	for _, d := range ds {
		if d.Status != session.ReqOpen || d.Polarity != polarityNeg {
			continue
		}
		if len(d.ScopePaths) > 0 {
			id := directiveRuleID(d.FactID)
			out = append(out, spec.DeclaredRule{ID: id, Source: spec.SourceImplied, Rule: spec.Rule{
				ID: id, Kind: string(spec.ProtectPath), HardControl: ruleControl, Why: rulePathWhy,
				Paths: slices.Clone(d.ScopePaths), Modes: []string{"modify", "delete", "create"},
			}})
			continue
		}
		if len(d.ScopePathDigests) > 0 || d.ScopePathsWithheld != "" {
			continue // it is about paths, which its record withholds, and not about a program
		}
		for i, p := range d.Programs {
			key := d.FactID
			if i > 0 {
				key = d.FactID + "\x00" + p
			}
			id := directiveRuleID(key)
			out = append(out, spec.DeclaredRule{ID: id, Source: spec.SourceImplied, Rule: spec.Rule{
				ID: id, Kind: string(spec.ForbidCommand), HardControl: ruleControl, Why: ruleCommandWhy,
				Command: &spec.CommandMatch{Argv: strings.Fields(p)},
			}})
		}
	}
	return out
}

// directiveRuleID is the id of the rule factID projects: "directive-" and the
// first twelve hex digits of its digest, in slot.RuleID's charset. Where the
// pre-C4 slot screener refuses twelve high-entropy hex digits, it keeps the
// most leading digits that validate (once C4's ruleName lands, all twelve
// validate). A key that is not a plain fact id (such as a second program on
// one directive) is hashed first.
func directiveRuleID(factID string) string {
	const most, least = 12, 6
	digits, ok := strings.CutPrefix(factID, factPrefix)
	if !ok || strings.IndexByte(digits, 0) >= 0 || len(digits) < most || strings.Trim(digits[:most], "0123456789abcdef") != "" {
		sum := sha256.Sum256([]byte(factID))
		digits = hex.EncodeToString(sum[:])
	}
	id := ""
	for n := most; n >= least; n-- {
		if id = "directive-" + digits[:n]; slot.RuleID(id).Validate() == nil {
			break
		}
	}
	return id
}
