package intent

import (
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/spec"
)

// TestTrusted_EqualsEngineRuleTrust: intent's trusted set and spec's
// RuleTrust must agree on every value. spec.Trusts leaves Builtin out, the
// value a copy is most likely to drop, so it is added here beside the empty
// and an unknown word. Controls: Trusted is true on both sides, Untrusted and
// the unknown word false on both.
func TestTrusted_EqualsEngineRuleTrust(t *testing.T) {
	values := append(append([]spec.Trust{}, spec.Trusts...), spec.Builtin, spec.Trust(""), spec.Trust("bogus"))
	for _, v := range values {
		if a, b := trusted(v), spec.RuleTrust(v); a != b {
			t.Errorf("trust %q: intent.trusted = %v, spec.RuleTrust = %v", v, a, b)
		}
	}
	for v, want := range map[spec.Trust]bool{spec.Trusted: true, spec.Builtin: true, spec.Untrusted: false, spec.Trust("bogus"): false} {
		if trusted(v) != want || spec.RuleTrust(v) != want {
			t.Errorf("control %q: intent %v spec %v, want both %v", v, trusted(v), spec.RuleTrust(v), want)
		}
	}
}
