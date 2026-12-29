package render

// The project guardrail notes (AutoSteer 2.0): ephemeral, model-visible
// declared-fact redirects for toolchain pins, dialect drift, pin laundering,
// runtime mismatches, generated-source redirects, and domain guardrails.
// Every template states what the project's files or run record, never an order
// (STR-14). Kept apart from render.go for Law 10.

import (
	"reflect"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// GuardrailPathBinding names a written path, its guardrail rule id, and a
// sanitized factual clause describing the mismatch.
type GuardrailPathBinding struct {
	Path   slot.RelPath  `slot:"path"`
	Rule   slot.RuleID   `slot:"rule"`
	Clause slot.Approved `slot:"clause"`
}

// GuardrailBinding is the path-free form used for command findings and as the
// record-scope fallback where paths are withheld.
type GuardrailBinding struct {
	Rule   slot.RuleID   `slot:"rule"`
	Clause slot.Approved `slot:"clause"`
}

// templatesGuardrails registers the guardrail declared-fact templates.
func templatesGuardrails() map[templateKey]template {
	return map[templateKey]template{
		{pattern.DeclaredFact, reflect.TypeOf(GuardrailPathBinding{})}: {
			id:     "declared-fact-guardrail-path/v1",
			format: "rashomon record: this call wrote {path}; project guardrail {rule} records {clause}.",
		},
		{pattern.DeclaredFact, reflect.TypeOf(GuardrailBinding{})}: {
			id:     "declared-fact-guardrail/v1",
			format: "rashomon record: project guardrail {rule} records {clause}.",
		},
	}
}

// MaxClauseBytes is where SanitizeClause cuts a clause, inside Approved's 160.
const MaxClauseBytes = 155

// SanitizeClause converts a short factual guardrail note into a validated
// slot.Approved value without URLs, hosts, quotes, angle brackets, control
// bytes, or Approved's banned words. A comparison is written in words, "<="
// as "at most" and "<" as "under", and "!" stands, so "!=" and "!ok" keep
// their sense. A clause over MaxClauseBytes ends at its last whole word.
func SanitizeClause(s string) (slot.Approved, bool) {
	var b strings.Builder
	b.Grow(min(len(s)+16, 160))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case strings.HasPrefix(s[i:], "<="):
			b.WriteString(" at most ")
			i++
		case strings.HasPrefix(s[i:], ">="):
			b.WriteString(" at least ")
			i++
		case c == '<':
			b.WriteString(" under ")
		case c == '>':
			b.WriteString(" above ")
		case c == '`' || c == '"' || c == '\'' || c == '\n' || c == '\r' || c == '\t':
			b.WriteByte(' ')
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == ' ', c == ',', c == '.', c == ';', c == ':', c == '(', c == ')',
			c == '_', c == '/', c == '+', c == '=', c == '-', c == '!':
			b.WriteByte(c)
		default:
			b.WriteByte(' ')
		}
	}
	words := strings.Fields(b.String())
	for i, w := range words {
		switch strings.ToLower(strings.Trim(w, ".,;:!()/-_+=")) {
		case "system":
			words[i] = replaceWord(w, "host")
		case "ignore":
			words[i] = replaceWord(w, "omit")
		case "instruction":
			words[i] = replaceWord(w, "directive")
		case "rashomon":
			words[i] = replaceWord(w, "recorder")
		}
	}
	out := strings.Join(words, " ")
	if len(out) > MaxClauseBytes {
		cut := strings.LastIndexByte(out[:MaxClauseBytes+1], ' ')
		if cut < 0 {
			cut = MaxClauseBytes // one word, longer than a clause
		}
		out = out[:cut]
	}
	if out == "" {
		return "", false
	}
	a := slot.Approved(out)
	if a.Validate() != nil || slot.RefuseHosts(out) != nil {
		return "", false
	}
	return a, true
}

func replaceWord(orig, repl string) string {
	low := strings.ToLower(orig)
	for _, target := range []string{"system", "ignore", "instruction", "rashomon"} {
		if idx := strings.Index(low, target); idx >= 0 {
			return orig[:idx] + repl + orig[idx+len(target):]
		}
	}
	return repl
}
