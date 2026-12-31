package engine

import (
	"path"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
)

// A file the request names by its path is in the brief. R0 (names.go) reads
// the first name that resolves for the unit; every other path the request
// spells was a few words to the scorer, and a test that repeats those words
// could take its place. Here each path that is one file of the index is
// pinned: it seeds the walk, it is the target before a test the request did
// not name, and it keeps a line whatever the bands and the budget do. The
// slot still refuses a path it may not print (bind), named or not.

// whyPinned is the decision on a line a named file holds, and whyBumped on
// one the named files left no place for.
const (
	whyPinned = "pinned: the request names the file"
	whyBumped = "cut: budget (files the request names)"
)

// pinned is the files the request names by path, production before
// documentation before tests and in the request's order within each, at most
// MaxLines. A path under an exclusion ("do not touch X") pins nothing, nor
// does one a constraint of the frame spells. A word may hold several paths
// ("a.lx,b.lx"); one that is a path whole is not read in pieces.
func (c corpus) pinned(req string, frame Frame) []graph.ID {
	var out []graph.ID
	for _, w := range openWords(req) {
		for _, form := range pathForms(w) {
			id, ok := c.oneFile(form)
			if !ok || frame.leavesAlone(form) {
				continue
			}
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
			if form == barePath(w) && !strings.ContainsAny(w, ",;") {
				break
			}
		}
	}
	slices.SortStableFunc(out, func(a, b graph.ID) int { return int(fileRole(a)) - int(fileRole(b)) })
	return out[:min(len(out), MaxLines)]
}

// leavesAlone is whether a constraint of the frame spells path p: p's tokens
// stand in it as one run, so client.lx is not read out of client/core.lx. A
// constraint on a property of the file ("the format of X") leaves the file to
// the change.
func (f Frame) leavesAlone(p string) bool {
	run := " " + strings.Join(uniq(Tokens(p)), " ") + " "
	return strings.TrimSpace(run) != "" && slices.ContainsFunc(f.Constraints, func(k Phrase) bool {
		return !k.property() && strings.Contains(" "+strings.Join(k.Tokens, " ")+" ", run)
	})
}

// openWords is the request's words as written, less those of a clause that
// keeps or excludes what it names (clauseStance) and those after an exclusion
// word or a negation inside the clause (closesAt). clausesOf keeps one item of
// a coordinated list, so its words are walked beside the sentence's: an item
// it left out has the stance of the clause it stands in, and so has a clause
// of one word, the next item of a list no "and" closes.
func openWords(req string) []string {
	var out []string
	for _, sentence := range sentencesOf(req) {
		clauses := clausesOf(sentence)
		at, open := 0, true
		for _, raw := range strings.Fields(sentence) {
			w := strings.TrimSuffix(strings.Trim(raw, "\"'`()[]{}<>*"), ",")
			for len(clauses) > 0 && at == len(clauses[0]) {
				clauses, at = clauses[1:], 0
			}
			if len(clauses) > 0 && clauses[0][at] == w {
				if at == 0 && len(clauses[0]) > 1 {
					st, _ := clauseStance(clauses[0])
					open = st == stanceOpen
				}
				open = open && !closesAt(clauses[0], at)
				at++
			}
			if exclusionWords.get()[low(w)] {
				open = false
			}
			if open {
				out = append(out, raw)
			}
		}
	}
	return out
}

// touchVerbs are what a negation forbids doing to a file. They are compared
// as Tokens makes them, so "touching" is read as "touch" is.
const touchVerbs = "touch edit change modify update break alter refactor delete remove move moving rename affect use include pin"

// closesAt is whether the clause leaves alone what it names from its word at
// on: a conjunction, "however" or "please" that opens an exclusion ("but keep
// X"), or a negation with a path right after it or, within two words, a touch
// verb or an exclusion word. A negation over any other verb, and "does not"
// over all of them, says what is wrong ("does not work in X"), and "not only"
// negates nothing.
func closesAt(cl []string, at int) bool {
	w, tail := strings.ReplaceAll(low(cl[at]), "’", "'"), cl[at+1:]
	switch w {
	case "however", "please":
		st, _ := clauseStance(tail)
		return st != stanceOpen
	case "not":
		if at > 0 && (low(cl[at-1]) == "does" || low(cl[at-1]) == "did") {
			return false
		}
	case "never", "cannot", "can't", "won't", "don't", "dont", "shouldn't", "mustn't", "avoid", "skip", "leave":
	case "instead":
		if len(tail) > 0 && low(tail[0]) == "of" {
			tail = tail[1:]
		}
	default:
		st, _ := clauseStance(cl[at:])
		return leadWords.get()[w] && st != stanceOpen
	}
	if len(tail) > 0 && len(pathForms(tail[0])) > 0 {
		return true
	}
	verbs := Tokens(touchVerbs)
	for _, next := range tail[:min(2, len(tail))] {
		next = low(next)
		if next == "only" || determinerWords.get()[next] {
			return false
		}
		// "never updates X" and "not updated in X" are facts, not orders.
		t, fact := Tokens(next), strings.HasSuffix(next, "s") || strings.HasSuffix(next, "ed")
		if exclusionWords.get()[next] || len(t) == 1 && !fact && slices.Contains(verbs, t[0]) {
			return true
		}
	}
	return false
}

// pathForms is the paths a word may spell: the word whole, then its pieces
// between quotes and brackets (a link's target, an argument's value). A path
// has a separator or an extension; a URL is none, nor is any piece of one,
// while the text of a link to one may be.
func pathForms(word string) []string {
	word = strings.ReplaceAll(word, "\\", "/")
	var pieces []string
	if !strings.Contains(word, "://") {
		pieces = append(pieces, word)
	}
	for _, part := range strings.FieldsFunc(word, func(r rune) bool { return strings.ContainsRune("()[]{}<>\"'`“”‘’", r) }) {
		if !strings.Contains(part, "://") {
			pieces = append(pieces, strings.FieldsFunc(part, func(r rune) bool { return strings.ContainsRune(",;|=*", r) })...)
		}
	}
	var out []string
	for _, w := range pieces {
		w = barePath(w)
		if (strings.Contains(w, "/") || len(path.Ext(w)) > 1) && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}

// barePath is the word without the punctuation around it, the place in the
// file after its name (":12", "#L12", "(12)") and a leading "./" or "/".
func barePath(w string) string {
	w = strings.TrimLeft(w, "([{<\"'`*“‘")
	w = strings.TrimRight(w, ".,:;!?)]}>\"'`*”’…")
	base := strings.LastIndex(w, "/") + 1
	if i := strings.IndexAny(w[base:], ":#("); i >= 0 {
		w = w[:base+i]
	}
	for strings.HasPrefix(w, "./") {
		w = w[len("./"):]
	}
	return strings.TrimPrefix(w, "/")
}

// oneFile is the one file p names: the file at p when p has a directory, else
// the one file whose path ends in p at a separator, else the one production
// file among those that do. Several are no one file, and none is guessed.
func (c corpus) oneFile(p string) (graph.ID, bool) {
	if id, ok := c.files[p]; ok && strings.Contains(p, "/") {
		return id, true
	}
	ext := path.Ext(p)
	var all, prod []graph.ID
	for _, id := range c.basesWithExt(strings.TrimSuffix(path.Base(p), ext), ext) {
		if !strings.HasSuffix("/"+strings.TrimPrefix(string(id), "file:"), "/"+p) {
			continue
		}
		all = append(all, id)
		if fileRole(id) == roleProd {
			prod = append(prod, id)
		}
	}
	switch {
	case len(all) == 1:
		return all[0], true
	case len(prod) == 1:
		return prod[0], true
	}
	return "", false
}

// enterByPinned makes the first production file the request names in the
// unit its target, where the target is a test the request does not name or
// there is none, and reads the roles around it as FindRoles does. The
// decision says which file yielded. A test is named by its path or by a
// test's own name in it ("fix test_retry_policy"); a stub it declares under
// the name of the thing it stands for names the thing, not the test.
func (r *Roles) enterByPinned(g Reader, c corpus, rows []ScopeRow, weights map[string]float64, pinned []graph.ID, outside func(graph.ID) bool) []Decision {
	was := r.File
	if !r.Found() || was != "" && (fileRole(was) != roleTest || slices.Contains(pinned, was)) {
		return nil
	}
	if was != "" && slices.ContainsFunc(r.Named.Words, func(w NamedWord) bool {
		return w.Node == was || w.Node != "" && slices.Contains(Tokens(w.Word), "test") && declaring(g, c.rev, w.Node) == was
	}) {
		return nil
	}
	i := slices.IndexFunc(pinned, func(id graph.ID) bool {
		return fileRole(id) == roleProd && c.unitIDs[c.index[id]] == r.Unit
	})
	if i < 0 {
		return nil
	}
	r.File, r.Targets = pinned[i], nil
	r.Consumers, r.UnitConsumers = consumers(g, c, *r, rows, outside)
	r.Reuse, r.ReuseClaims = reuse(g, c, rows, *r, weights)
	r.Knowledge, r.KnowledgeVia = roleKnowledge(g, c, *r)
	r.Knowledge, r.KnowledgeVia = leadKnowledge(r.Named.Knowledge, r.Knowledge, r.KnowledgeVia, r.File)
	if was == "" {
		return nil
	}
	return []Decision{{ID: was, Why: "yielded: target to the file the request names"}}
}

// walkFrom is the nodes the walk starts at, at most MaxSeeds: the files the
// request names by path, then the targets of a unit it names, then what its
// words scored, so what is named is not what the cap leaves out.
func (b *Brief) walkFrom(pinned []graph.ID) []graph.ID {
	ids := slices.Clone(pinned)
	add := func(id graph.ID) {
		if len(ids) < MaxSeeds && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if b.Roles.Basis == BasisNamed {
		for _, id := range b.Roles.Targets {
			add(id)
		}
	}
	if b.Roles.Path != "" && !b.Roles.Unnamed {
		inUnitCap := min(MaxSeeds, len(ids)+MaxSeeds/2)
		for _, r := range b.Rows {
			if len(ids) >= inUnitCap || r.Score < SeedFloor {
				break
			}
			if rowInSettledUnit(r.ID, b.Roles.Path) && !slices.Contains(ids, r.ID) {
				ids = append(ids, r.ID)
			}
		}
	}
	for _, s := range b.Seeds {
		add(s.ID)
	}
	return ids
}

func rowInSettledUnit(id graph.ID, unitPath string) bool {
	s := string(id)
	if rest, ok := strings.CutPrefix(s, "sym:"); ok {
		parts := strings.SplitN(rest, ":", 3)
		return len(parts) >= 2 && parts[1] == unitPath
	}
	if rel, ok := strings.CutPrefix(s, "file:"); ok {
		return unitPath == "." || rel == unitPath || strings.HasPrefix(rel, unitPath+"/")
	}
	return false
}

// keepPinned gives each file the request names a line right after the lines
// that open the brief (the unit or not-known line, and the target), so
// neither the budget nor the cap's ladder, which drops from the end, takes it
// before a line the request did not ask for. A role line that was withheld or
// cut comes back as a related line, which claims no role.
func (b *Brief) keepPinned(g Reader, pinned []graph.ID) {
	head := 0
	for head < len(b.Lines) && slices.Contains([]string{RoleUnit, RoleNotKnown, RoleTarget}, b.Lines[head].Role) {
		head++
	}
	lines := slices.Clone(b.Lines[:head])
	in := func(ls []Line, id graph.ID) int {
		return slices.IndexFunc(ls, func(l Line) bool { return l.Key == id })
	}
	pinned = slices.DeleteFunc(slices.Clone(pinned), func(id graph.ID) bool { return in(lines, id) >= 0 })
	if len(pinned) == 0 {
		return
	}
	related := b.relatedLines(g, pinned)
	var pins []Decision
	for _, id := range pinned {
		if len(lines) == MaxLines {
			pins = append(pins, Decision{ID: id, Why: whyBumped})
			continue
		}
		if i := in(b.Lines, id); i >= 0 {
			lines = append(lines, b.Lines[i])
		} else {
			lines = append(lines, *related[id])
		}
		pins = append(pins, Decision{ID: id, Line: len(lines), Why: whyPinned})
	}
	for _, l := range b.Lines[head:] {
		if len(lines) < MaxLines && in(lines, l.Key) < 0 {
			lines = append(lines, l)
		}
	}
	b.relined(lines, whyBumped)
	for _, d := range pins {
		if !slices.Contains(b.Decisions, d) {
			b.Decisions = append(b.Decisions, d)
		}
	}
}

// relatedLines is the related line of each of files over the candidates it
// declares, as Select groups them.
func (b *Brief) relatedLines(g Reader, files []graph.ID) map[graph.ID]*Line {
	out := map[graph.ID]*Line{}
	for _, id := range files {
		out[id] = &Line{Key: id, PathRole: fileRole(id)}
	}
	for _, c := range b.Candidates {
		key, _ := lineKey(g, b.Rev, c)
		if l := out[key]; l != nil {
			l.Members = append(l.Members, c.ID)
			l.Score, l.BestLex = max(l.Score, c.Score), max(l.BestLex, c.Lex)
		}
	}
	return out
}
