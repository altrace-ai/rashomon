package lanes

import (
	"cmp"
	"slices"
)

// Where two sessions wrote one file.
const (
	SameCheckout    = "same checkout"
	AnotherWorktree = "another worktree"
)

// Overlap is one file, by its path in the repository, that two or more live
// sessions wrote.
type Overlap struct {
	Path  string `json:"path"`
	Where string `json:"where"`
	// Writes is each of those sessions' last write of it in each work tree,
	// latest first.
	Writes []Touch `json:"writes"`
}

// Touch is one session's last write of an overlapping file in one work tree.
type Touch struct {
	Session  string `json:"session"`
	Worktree string `json:"worktree"`
	LastMS   int64  `json:"last_write_unix_ms"`
}

// Overlaps is every file two or more of the lanes wrote, by path.
func Overlaps(ls []Lane) []Overlap {
	out := []Overlap{}
	for path, w := range byFile(ls) {
		// One session's writes of it in two work trees set it against no other.
		if !slices.ContainsFunc(w, func(t Touch) bool { return t.Session != w[0].Session }) {
			continue
		}
		out = append(out, Overlap{Path: path, Where: where(w), Writes: w})
	}
	slices.SortFunc(out, func(a, b Overlap) int { return cmp.Compare(a.Path, b.Path) })
	return out
}

// FileSessions is each written file's sessions, by path, each once, the one
// that wrote it last first.
func FileSessions(ls []Lane) map[string][]string {
	out := map[string][]string{}
	for path, writes := range byFile(ls) {
		for _, t := range writes {
			if !slices.Contains(out[path], t.Session) {
				out[path] = append(out[path], t.Session)
			}
		}
	}
	return out
}

// byFile is the lanes' writes of each path, latest first.
func byFile(ls []Lane) map[string][]Touch {
	writes := map[string][]Touch{}
	for _, l := range ls {
		for _, f := range l.Files {
			writes[f.Path] = append(writes[f.Path], Touch{l.Session, f.Worktree, f.LastMS})
		}
	}
	for _, w := range writes {
		slices.SortStableFunc(w, func(a, b Touch) int { return cmp.Compare(b.LastMS, a.LastMS) })
	}
	return writes
}

// where is SameCheckout where any two of the writes were in one work tree: a
// lane holds one write of a file a work tree, so they are two sessions'.
func where(writes []Touch) string {
	in := map[string]bool{}
	for _, t := range writes {
		if in[t.Worktree] {
			return SameCheckout
		}
		in[t.Worktree] = true
	}
	return AnotherWorktree
}

// Hole is one reason a list of overlaps may be short of one: of one session,
// or with Session "" of the view as a whole.
type Hole struct{ Session, Why string }

// Holes is every such reason, none where the record holds every write of the
// live sessions. A session's own gaps count only where there is another to
// overlap with.
func (v View) Holes() []Hole {
	var out []Hole
	add := func(session, why string) { out = append(out, Hole{session, why}) }
	if v.Paused {
		add("", "recording is paused")
	}
	if v.Missing {
		add("", "records of the last 30 minutes are missing")
	}
	if v.Unread > 0 {
		add("", count(v.Unread, "recent session")+" could not be read")
	}
	if v.Unplaced > 0 {
		add("", count(v.Unplaced, "live session")+" with no recorded directory")
	}
	if len(v.Lanes) < 2 {
		return out
	}
	for _, l := range v.Lanes {
		if l.ScopeHidden > 0 {
			add(l.Session, "paths not known at this record scope")
		}
		if l.Unnamed > 0 {
			add(l.Session, count(l.Unnamed, "call")+" may have written files not listed")
		}
		if l.Incomplete {
			add(l.Session, "some of its records are lost or unreadable")
		}
	}
	return out
}
