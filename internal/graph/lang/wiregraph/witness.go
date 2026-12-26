package wiregraph

import (
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/domainpack"
)

// maxApps is how many phone app files are read as last committed, for one key.
const maxApps = 8

// reader is a line that has a key as it was.
type reader struct {
	Site
	side client
}

// found is what the trees hold of one drift.
type found struct {
	drift
	readers []reader
	web     bool     // a web client has the new name
	apps    []string // the phone app files that have it
	// another file of the server's language still writes the name, so what a
	// reader has may be that one's
	elsewhere bool
}

// source is one file under search, split into tokens only once its bytes hold
// a name looked for.
type source struct {
	own  bool // of the repository the change landed in
	repo string
	rel  string
	raw  string
	keys []key
	used map[string]int
}

func (s *source) read() {
	if s.used == nil {
		d := dialectOf(s.rel)
		t := lex(s.raw, d, 1)
		s.keys = shapesOf(d, t, false)
		s.used = uses(d, t, s.keys)
	}
}

// uses is every name the file reads or writes on the wire, with the first line
// that has it: its own keys, a string that is a name whole, a property read,
// and a field a query asks for.
func uses(d dialect, t text, keys []key) map[string]int {
	out := map[string]int{}
	add := func(name string, line int) {
		if at, ok := out[name]; !ok || line < at {
			out[name] = line
		}
	}
	for _, k := range keys {
		add(k.name, k.line)
	}
	for i, w := range t {
		opens := t.in3(i-1, "{", ",", ",")
		switch {
		case w.k == str && d == script && isQuery(t, i):
			for _, q := range lex(w.s, graphql, w.line) {
				if q.k == word {
					add(q.s, q.line)
				}
			}
		case w.k == str:
			add(w.s, w.line)
		case w.k != word:
		case d == graphql && len(keys) == 0, // an operation: a schema's fields are its keys
			(d == script || d == dart) && t.is(i-1, ".") && !t.is(i+1, "("),
			d == script && opens && t.in3(i+1, ",", "}", ":"): // taken apart, or put in a literal
			add(w.s, w.line)
		}
	}
	return out
}

func isQuery(t text, i int) bool {
	if t.in3(i-1, "gql", "graphql", "graphql") {
		return true
	}
	first, rest, _ := strings.Cut(strings.TrimSpace(t[i].s), " ")
	switch first {
	case "query", "mutation", "subscription", "fragment":
		return strings.Contains(rest, "{")
	}
	return false
}

// witness is the note of the first drift a file on the other end answers.
func (r Repo) witness(from string, ds []drift) (Note, bool) {
	var fs []*found
	for _, d := range ds {
		if d.was.kind == Proto { // its numbers are the wire itself: no reader need be found
			return d.note(), true
		}
		fs = append(fs, &found{drift: d})
	}
	if len(fs) == 0 {
		return Note{}, false
	}
	trees := r.Trees
	if r.Beside != nil {
		if extra := r.Beside(); len(extra) > 0 {
			trees = append(append([]Tree(nil), r.Trees...), extra...)
		}
	}
	left := maxScan
	for i, tr := range trees {
		files, _ := walk(tr.Dir)
		for _, rel := range files {
			if i == 0 && rel == from || domainpack.IsTestOrScript(rel) {
				continue
			}
			b, ok := load(tr.Dir, rel)
			if left -= len(b); !ok || left < 0 {
				continue
			}
			s := source{own: i == 0, repo: tr.Label, rel: rel, raw: string(b)}
			for _, f := range fs {
				f.look(&s, from)
			}
		}
	}
	for _, f := range fs {
		if n, ok := f.settle(r); ok {
			return n, true
		}
	}
	return Note{}, false
}

// look adds what the file s has of the key.
func (f *found) look(s *source, from string) {
	old, now := f.was.name, f.now.name
	if now == old {
		now = ""
	}
	if !strings.Contains(s.raw, old) && (now == "" || !strings.Contains(s.raw, now)) {
		return
	}
	s.read()
	oldAt, newAt := s.used[old], s.used[now]
	if now == "" {
		newAt = 0
	}
	if oldAt == 0 && newAt == 0 || !f.related(s) {
		return
	}
	if s.own && !across(from, s.rel) {
		f.elsewhere = f.elsewhere || declares(s.keys, old)
		return
	}
	side := clientOf(s.rel)
	switch {
	case f.class == Retyped || f.class == Omitted:
		if at := f.contradicts(s); at > 0 {
			f.readers = append(f.readers, reader{Site{s.repo, s.rel, at}, side})
		}
	case newAt == 0:
		f.readers = append(f.readers, reader{Site{s.repo, s.rel, oldAt}, side})
	case oldAt == 0:
		f.web = f.web || side == web
		if side == mobile && s.own {
			f.apps = append(f.apps, s.rel)
		}
	}
}

func declares(ks []key, name string) bool {
	for _, k := range ks {
		if k.name == name {
			return true
		}
	}
	return false
}

// contradicts is the line where s declares the key as the change stopped
// sending it: of the type it was, or always there. A language that reads a
// missing key as its zero value contradicts nothing.
func (f *found) contradicts(s *source) int {
	d := dialectOf(s.rel)
	for _, k := range s.keys {
		switch {
		case k.name != f.was.name:
		case f.class == Retyped && k.class == f.was.class:
			return k.line
		case f.class == Omitted && !k.optional && !k.omit && (d == script || d == python || d == rust || d == swift):
			return k.line
		}
	}
	return 0
}

// related reports whether s speaks of the type the key is in, and not of
// another that has a field of the same name: it names the route that sends
// the key, or it has two of the names beside it, one where the key's own
// declaration says it is sent, and either names the type or has a key no other
// type is likely to.
func (f *found) related(s *source) bool {
	if route, _, _ := strings.Cut(f.was.route, ":"); len(route) > 3 && strings.Contains(s.raw, strings.TrimSuffix(route, "/")) {
		return true
	}
	need, shared := 2, 0
	if f.was.wired {
		need = 1
	}
	for _, b := range f.beside {
		if s.used[b] > 0 {
			shared++
		}
	}
	return shared >= min(need, len(f.beside)) && (distinct(f.was.name) || namesType(s.raw, f.was.owner))
}

// distinct reports a name of two words or more, which two types seldom share.
func distinct(name string) bool {
	for i := 1; i < len(name); i++ {
		if c := name[i]; c == '_' || c == '-' || c >= 'A' && c <= 'Z' && name[i-1] >= 'a' {
			return len(name) > 5
		}
	}
	return false
}

// namesType reports a text that has the type's name, less what a language
// adds to a name for the wire.
func namesType(raw, owner string) bool {
	owner = owner[strings.LastIndexByte(owner, '.')+1:]
	for _, end := range [...]string{"Response", "Request", "Payload", "Schema", "Model", "DTO", "Dto"} {
		owner = strings.TrimSuffix(owner, end)
	}
	return len(owner) > 2 && strings.Contains(strings.ToLower(raw), strings.ToLower(owner))
}

// settle is the note of what was found, false where nothing on the other end
// has the key as it was.
func (f *found) settle(r Repo) (Note, bool) {
	n := f.note()
	gone := f.class == Renamed || f.class == Removed
	if gone && f.elsewhere {
		return Note{}, false
	}
	if len(f.readers) > 0 {
		at := f.readers[0]
		for _, rd := range f.readers {
			if f.web && rd.side == mobile {
				at, n.Class = rd, ClientSkew
				break
			}
		}
		n.Reader, n.More = at.Site, len(f.readers)-1
		return n, true
	}
	if !gone || r.Committed == nil {
		return Note{}, false
	}
	for _, rel := range f.apps[:min(len(f.apps), maxApps)] {
		b, ok := r.Committed(rel)
		if !ok || !strings.Contains(string(b), f.was.name) {
			continue
		}
		s := source{own: true, rel: rel, raw: string(b)}
		if s.read(); s.used[f.was.name] > 0 {
			n.Class, n.Reader = InstalledApp, Site{Path: rel, Line: s.used[f.was.name]}
			return n, true
		}
	}
	return Note{}, false
}
