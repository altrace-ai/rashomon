package lanes

import (
	"reflect"
	"slices"
	"testing"
)

// TestLAN1j_Overlaps: each path two lanes wrote is said once a pair, as one
// checkout's where either of the pair's writes of it were in one, with each
// side's latest write.
func TestLAN1j_Overlaps(t *testing.T) {
	lane := func(session string, files ...File) Lane { return Lane{Session: session, Files: files} }
	f := func(path, worktree string, ms int64) File { return File{Path: path, Worktree: worktree, LastMS: ms} }
	o := func(path, where, a, at string, ams int64, b, bt string, bms int64) Overlap {
		return Overlap{Path: path, Where: where, Write: [2]Touch{{a, at, ams}, {b, bt, bms}}}
	}
	for _, c := range []struct {
		name  string
		lanes []Lane
		want  []Overlap
	}{
		{"none written", []Lane{lane("a"), lane("b")}, []Overlap{}},
		{"one lane", []Lane{lane("a", f("x", "/r", 1))}, []Overlap{}},
		{"different files", []Lane{lane("a", f("x", "/r", 1)), lane("b", f("y", "/r", 2))}, []Overlap{}},
		{"same checkout", []Lane{lane("a", f("x", "/r", 5)), lane("b", f("x", "/r", 2))},
			[]Overlap{o("x", SameCheckout, "a", "/r", 5, "b", "/r", 2)}},
		{"another worktree", []Lane{lane("a", f("x", "/r", 5)), lane("b", f("x", "/w", 2))},
			[]Overlap{o("x", AnotherWorktree, "a", "/r", 5, "b", "/w", 2)}},
		{"both: the checkout they share", []Lane{lane("a", f("x", "/w", 9), f("x", "/r", 5)), lane("b", f("x", "/r", 2))},
			[]Overlap{o("x", SameCheckout, "a", "/r", 5, "b", "/r", 2)}},
		{"three lanes, three pairs, by path", []Lane{lane("a", f("y", "/r", 3), f("x", "/r", 1)),
			lane("b", f("x", "/r", 2)), lane("c", f("y", "/r", 4), f("x", "/r", 4))},
			[]Overlap{o("x", SameCheckout, "a", "/r", 1, "b", "/r", 2), o("x", SameCheckout, "a", "/r", 1, "c", "/r", 4),
				o("x", SameCheckout, "b", "/r", 2, "c", "/r", 4), o("y", SameCheckout, "a", "/r", 3, "c", "/r", 4)}},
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
