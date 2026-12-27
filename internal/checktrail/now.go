package checktrail

import "github.com/altrace-ai/rashomon/internal/jsonscan"

// Text is the printed text of a string span of a payload, under the caps a
// transcript's result is read with: what a hook holds of the call it is
// running for, whose result the transcript does not hold yet.
func Text(buf []byte, sp jsonscan.Span) string {
	if sp.Kind != jsonscan.String {
		return ""
	}
	return capped(buf, sp)
}
