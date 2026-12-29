package lang

import (
	"slices"
	"testing"
)

// TestSourceExts_TheOneCaseKeptIsR: an extension is tracked in any case and
// counted in lower case, but for ".R", which is counted apart from ".r".
func TestSourceExts_TheOneCaseKeptIsR(t *testing.T) {
	for ext, want := range map[string]string{".R": ".R", ".r": ".r", ".SCALA": ".scala", ".Kt": ".kt"} {
		if got := CanonicalSourceExt(ext); got != want || !IsTrackableUnclaimedExt(ext) {
			t.Errorf("CanonicalSourceExt(%q) = %q, tracked %v; want %q, tracked", ext, got, IsTrackableUnclaimedExt(ext), want)
		}
	}
	for _, ext := range []string{"", ".", ".py", ".java", ".go", ".md", "scala"} {
		if IsTrackableUnclaimedExt(ext) {
			t.Errorf("%q is tracked", ext)
		}
	}
	for _, ext := range TrackableUnclaimedExts() {
		if CanonicalSourceExt(ext) != ext {
			t.Errorf("%q is listed in a form no file is counted under", ext)
		}
	}
	TrackableUnclaimedExts()[0] = "x"
	if TrackableUnclaimedExts()[0] == "x" {
		t.Error("a caller can write over the list")
	}
}

// TestPeerUnclaimedExts_OnlyWhatBuildsTogether: the peers of a language are
// never its own files, and one with none has none.
func TestPeerUnclaimedExts_OnlyWhatBuildsTogether(t *testing.T) {
	jvm := []string{".groovy", ".clj"}
	for of, want := range map[string][]string{
		"java":   append([]string{".scala", ".kt", ".kts"}, jvm...),
		"scala":  append([]string{".java", ".kt", ".kts"}, jvm...),
		"kotlin": append([]string{".java", ".scala"}, jvm...),
		"cpp":    {".zig", ".swift", ".cs", ".dart", ".kt", ".lua", ".hs", ".jl"},
		"go":     nil, "py": nil, "ts": nil, "rust": nil, "": nil,
	} {
		if got := PeerUnclaimedExts(of); !slices.Equal(got, want) {
			t.Errorf("PeerUnclaimedExts(%q) = %v, want %v", of, got, want)
		}
	}
}
