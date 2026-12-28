package slot

import "testing"

// TestTrail_CallsAreListedAsASentence: one, two and more call numbers read as
// English, in the order they came.
func TestTrail_CallsAreListedAsASentence(t *testing.T) {
	for _, c := range []struct {
		calls Calls
		want  string
	}{
		{Calls{7}, "7"},
		{Calls{7, 16}, "7 and 16"},
		{Calls{7, 16, 25}, "7, 16 and 25"},
		{Calls{1, 2, 3, 4}, "1, 2, 3 and 4"},
	} {
		if got := c.calls.Text(); got != c.want {
			t.Errorf("Calls%v.Text() = %q, want %q", []int(c.calls), got, c.want)
		}
	}
}

// TestTrail_CallsAreBounded: a list holds one to maxCalls numbers, each a
// count.
func TestTrail_CallsAreBounded(t *testing.T) {
	checkSlot(t,
		[]Calls{{0}, {7, 16}, {maxCount}, make(Calls, maxCalls)},
		[]Calls{nil, {}, {-1}, {7, maxCount + 1}, make(Calls, maxCalls+1)})
}
