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
// MaxLines. A path under an exclusion ("do not touch X") pins nothing.
func (c corpus) pinned(req string) []graph.ID {
	var out []graph.ID
	for _, w := range openWords(req) {
		for _, form := range pathForms(w) {
			if id, ok := c.oneFile(form); ok {
				if !slices.Contains(out, id) {
					out = append(out, id)
				}
				break
			}
		}
	}
	slices.SortStableFunc(out, func(a, b graph.ID) int { return int(fileRole(a)) - int(fileRole(b)) })
	return out[:min(len(out), MaxLines)]
}

// openWords is the request's words as written, less those of a clause that
// keeps or excludes what it names (clauseStance) and those after an exclusion
// word. clausesOf keeps one item of a coordinated list, so its words are
// walked beside the sentence's: an item it left out has the stance of the
// clause it stands in.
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
				if at == 0 {
					st, _ := clauseStance(clauses[0])
					open = st == stanceOpen
				}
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

// pathForms is the paths a word may spell: the word whole, then its pieces
// between quotes and brackets (a link's target, an argument's value). A path
// has a separator or an extension; a URL is none.
func pathForms(word string) []string {
	if strings.Contains(word, "://") {
		return nil
	}
	word = strings.ReplaceAll(word, "\\", "/")
	pieces := strings.FieldsFunc(word, func(r rune) bool { return strings.ContainsRune("()[]{}<>\"'`,;|=*“”‘’", r) })
	var out []string
	for _, w := range append([]string{word}, pieces...) {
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
// decision says which file yielded.
func (r *Roles) enterByPinned(g Reader, c corpus, rows []ScopeRow, weights map[string]float64, pinned []graph.ID, outside func(graph.ID) bool) []Decision {
	was := r.File
	if !r.Found() || was != "" && (fileRole(was) != roleTest || slices.Contains(pinned, was)) {
		return nil
	}
	i := slices.IndexFunc(pinned, func(id graph.ID) bool {
		return fileRole(id) == roleProd && c.units[c.index[id]] == r.Path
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
	for _, s := range b.Seeds {
		add(s.ID)
	}
	return ids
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
