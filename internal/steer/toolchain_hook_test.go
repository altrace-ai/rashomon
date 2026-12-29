package steer

import (
	"slices"
	"testing"
)

// TestToolchainHook_UnsetCostsNothing: the zero hook answers nil and allocates
// nothing. Break: call the nil function, and every edit panics.
func TestToolchainHook_UnsetCostsNothing(t *testing.T) {
	var h ToolchainHook
	src, texts := []byte("x"), []string{"x"}
	if n := testing.AllocsPerRun(100, func() {
		if h.CheckPreEdit("a", src) != nil || h.CheckPostEdit("a", src, texts, texts, true) != nil {
			t.Error("the zero hook answered")
		}
	}); n != 0 {
		t.Errorf("%v allocations", n)
	}
}

// TestToolchainHook_PassesTheEditOn: each function set is given the edit as it
// was, and its answer is the hook's.
func TestToolchainHook_PassesTheEditOn(t *testing.T) {
	want := ToolchainAdvisory{Kind: "k", Runtime: "r", Construct: "c", Rewrite: "w", Version: "1", Source: "s"}
	h := ToolchainHook{
		PreEdit: func(rel string, src []byte) []string { return []string{rel, string(src)} },
		PostEdit: func(rel string, src []byte, from, to []string, whole bool) []ToolchainAdvisory {
			if rel != "a" || string(src) != "new" || !slices.Equal(from, []string{"old"}) || !slices.Equal(to, []string{"new"}) || !whole {
				t.Errorf("post: %q %q %q %q %v", rel, src, from, to, whole)
			}
			return []ToolchainAdvisory{want}
		},
	}
	if got := h.CheckPreEdit("a", []byte("old")); !slices.Equal(got, []string{"a", "old"}) {
		t.Errorf("pre: %q", got)
	}
	if got := h.CheckPostEdit("a", []byte("new"), []string{"old"}, []string{"new"}, true); !slices.Equal(got, []ToolchainAdvisory{want}) {
		t.Errorf("post: %+v", got)
	}
}
