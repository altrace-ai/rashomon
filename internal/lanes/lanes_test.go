package lanes

import (
	"reflect"
	"slices"
	"testing"
)

// TestLAN1j_Overlaps: each file two or more lanes wrote is said once, with
// each of their last writes of it in each work tree, latest first, and as one
// checkout's where any two of them wrote it in one. A lane is not set against
// itself.
func TestLAN1j_Overlaps(t *testing.T) {
	lane := func(session string, files ...File) Lane { return Lane{Session: session, Files: files} }
	f := func(path, worktree string, ms int64) File { return File{Path: path, Worktree: worktree, LastMS: ms} }
	o := func(path, where string, writes ...Touch) Overlap {
		return Overlap{Path: path, Where: where, Writes: writes}
	}
	for _, c := range []struct {
		name  string
		lanes []Lane
		want  []Overlap
	}{
		{"none written", []Lane{lane("a"), lane("b")}, []Overlap{}},
		{"one lane", []Lane{lane("a", f("x", "/r", 1))}, []Overlap{}},
		{"one lane in two work trees", []Lane{lane("a", f("x", "/w", 2), f("x", "/r", 1)), lane("b")}, []Overlap{}},
		{"different files", []Lane{lane("a", f("x", "/r", 1)), lane("b", f("y", "/r", 2))}, []Overlap{}},
		{"same checkout", []Lane{lane("a", f("x", "/r", 5)), lane("b", f("x", "/r", 2))},
			[]Overlap{o("x", SameCheckout, Touch{"a", "/r", 5}, Touch{"b", "/r", 2})}},
		{"another worktree, latest first", []Lane{lane("a", f("x", "/r", 2)), lane("b", f("x", "/w", 5))},
			[]Overlap{o("x", AnotherWorktree, Touch{"b", "/w", 5}, Touch{"a", "/r", 2})}},
		{"a lane in two work trees and another", []Lane{lane("a", f("x", "/w", 9), f("x", "/r", 5)),
			lane("b", f("x", "/r", 2))},
			[]Overlap{o("x", SameCheckout, Touch{"a", "/w", 9}, Touch{"a", "/r", 5}, Touch{"b", "/r", 2})}},
		{"three lanes, one entry a file, by path", []Lane{lane("a", f("y", "/r", 3), f("x", "/r", 1)),
			lane("b", f("x", "/w", 2)), lane("c", f("y", "/r", 4), f("x", "/r", 4))},
			[]Overlap{o("x", SameCheckout, Touch{"c", "/r", 4}, Touch{"b", "/w", 2}, Touch{"a", "/r", 1}),
				o("y", SameCheckout, Touch{"c", "/r", 4}, Touch{"a", "/r", 3})}},
		{"two of three share one", []Lane{lane("a", f("x", "/u", 1)), lane("b", f("x", "/v", 1)),
			lane("c", f("x", "/w", 1))},
			[]Overlap{o("x", AnotherWorktree, Touch{"a", "/u", 1}, Touch{"b", "/v", 1}, Touch{"c", "/w", 1})}},
	} {
		if got := Overlaps(c.lanes); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// TestLAN1k_Holes: a session's gaps are said only where there is another
// lane, the view's always.
func TestLAN1k_Holes(t *testing.T) {
	gappy := Lane{Session: "a", ScopeHidden: 2, Unnamed: 1, Incomplete: true}
	for _, c := range []struct {
		name string
		view View
		want []Hole
	}{
		{"whole", View{Lanes: []Lane{{}, {}}}, nil},
		{"one gappy lane", View{Lanes: []Lane{gappy}}, nil},
		{"two lanes", View{Lanes: []Lane{gappy, {Session: "b"}}}, []Hole{{"a", "paths not known at this record scope"},
			{"a", "1 call may have written files not listed"}, {"a", "some of its records are lost or unreadable"}}},
		{"the view", View{Paused: true, Missing: true, Unread: 1, Unplaced: 2}, []Hole{{"", "recording is paused"},
			{"", "records of the last 30 minutes are missing"}, {"", "1 recent session could not be read"},
			{"", "2 live sessions with no recorded directory"}}},
	} {
		if got := c.view.Holes(); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
