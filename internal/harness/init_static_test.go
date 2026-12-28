package harness

import (
	"maps"
	"slices"
	"testing"
)

// codexTurnIDEvents is codexTurnIDNames as a set, for the tests that range it.
var codexTurnIDEvents = func() map[string]bool {
	set := map[string]bool{}
	for _, name := range codexTurnIDNames {
		set[name] = true
	}
	return set
}()

// codexTurnIDNames holds the events of the map it replaced (RES-2), each once.
func TestInitStatic_CodexTurnIDNames(t *testing.T) {
	old := []string{"Interrupt", "PermissionRequest", "PostCompact", "PostToolUse", "PreCompact", "PreToolUse", "Stop", "SubagentStop", "UserPromptSubmit"}
	got := slices.Clone(codexTurnIDNames)
	slices.Sort(got)
	if !slices.Equal(got, old) {
		t.Errorf("codexTurnIDNames = %q, want %q", got, old)
	}
}

// entrypointSurface answers as the map it replaced did (RES-2), with the
// remote prefix read first and nothing else allowlisted.
func TestInitStatic_EntrypointSurface(t *testing.T) {
	old := map[string]Surface{
		"cli": SurfaceCLI, "claude-vscode": SurfaceIDE, "claude-desktop": SurfaceDesktop,
		"local-agent": SurfaceDesktop, "sdk-ts": SurfaceSDK, "sdk-py": SurfaceSDK,
		"sdk-cli": SurfaceSDK, "claude-code-github-action": SurfaceCloud,
	}
	words := slices.Collect(maps.Keys(old))
	for _, k := range slices.Clone(words) {
		words = append(words, k+"x", k[1:], " "+k)
	}
	for _, word := range append(words, "", "CLI", "sdk") {
		want, listed := old[word]
		if !listed {
			want = SurfaceUnknown
		}
		if got, ok := entrypointSurface(word); got != want || ok != listed {
			t.Errorf("entrypointSurface(%q) = %v, %v, want %v, %v", word, got, ok, want, listed)
		}
	}
	for _, word := range []string{"remote", "remote_mobile"} {
		if got, ok := entrypointSurface(word); got != SurfaceCloud || !ok {
			t.Errorf("entrypointSurface(%q) = %v, %v, want cloud", word, got, ok)
		}
	}
}
