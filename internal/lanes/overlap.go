package lanes

import (
	"cmp"
	"slices"
	"strconv"
)

// Where two sessions wrote one file.
const (
	SameCheckout    = "same checkout"
	AnotherWorktree = "another worktree"
)

// Overlap is one file, by its path in the repository, that two live sessions
// wrote.
type Overlap struct {
	Path  string   `json:"path"`
	Where string   `json:"where"`
	Write [2]Touch `json:"writes"`
}

// Touch is one session's last write of an overlapping file.
type Touch struct {
	Session  string `json:"session"`
	Worktree string `json:"worktree"`
	LastMS   int64  `json:"last_write_unix_ms"`
}

// Overlaps is every file two of the lanes wrote, by path. A pair that wrote a
// file both in one checkout and across two is said once, as in one.
func Overlaps(ls []Lane) []Overlap {
	out := []Overlap{}
	for i := range ls {
		for j := i + 1; j < len(ls); j++ {
			out = append(out, between(ls[i], ls[j])...)
		}
	}
	slices.SortStableFunc(out, func(a, b Overlap) int { return cmp.Compare(a.Path, b.Path) })
	return out
}

// between is the files a and b both wrote. Each lane's files are newest
// first, so the first pair met for a path is the one of the latest writes.
func between(a, b Lane) []Overlap {
	theirs := map[string][]File{}
	for _, f := range b.Files {
		theirs[f.Path] = append(theirs[f.Path], f)
	}
	var out []Overlap
	at := map[string]int{}
	for _, f := range a.Files {
		for _, g := range theirs[f.Path] {
			o := Overlap{Path: f.Path, Where: AnotherWorktree, Write: [2]Touch{
				{a.Session, f.Worktree, f.LastMS}, {b.Session, g.Worktree, g.LastMS}}}
			if f.Worktree == g.Worktree {
				o.Where = SameCheckout
			}
			switch n, seen := at[f.Path]; {
			case !seen:
				at[f.Path] = len(out)
				out = append(out, o)
			case out[n].Where != SameCheckout && o.Where == SameCheckout:
				out[n] = o
			}
		}
	}
	return out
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

// count is n and noun, with an s for any n but 1.
func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}
