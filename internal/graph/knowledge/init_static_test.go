package knowledge

import "testing"

// kindPrefix answers as the map it replaced did (RES-2): every kind with its
// prefix, and "" for a word that is no kind.
func TestInitStatic_KindPrefix(t *testing.T) {
	old := map[string]string{KindDecision: "dec", KindLesson: "les", KindIncident: "inc", KindConvention: "conv", KindException: "exc", KindFlow: "flow", KindObjective: "obj", KindRequirement: "req"}
	for kind, want := range old {
		if got := kindPrefix(kind); got != want {
			t.Errorf("kindPrefix(%q) = %q, want %q", kind, got, want)
		}
		for _, near := range []string{kind + "s", kind[1:], " " + kind} {
			if _, is := old[near]; !is && kindPrefix(near) != "" {
				t.Errorf("kindPrefix(%q) = %q, want none", near, kindPrefix(near))
			}
		}
	}
	if got := kindPrefix(""); got != "" {
		t.Errorf("kindPrefix(\"\") = %q, want none", got)
	}
}
