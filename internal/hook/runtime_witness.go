package hook

import (
	"time"

	"github.com/altrace-ai/rashomon/internal/graph/lang"
	"github.com/altrace-ai/rashomon/internal/hookio"
	"github.com/altrace-ai/rashomon/internal/jsonscan"
	"github.com/altrace-ai/rashomon/internal/shape"
)

// runtimeBannerBytes bounds the response head scanned for a runtime banner.
const runtimeBannerBytes = 4 << 10

// noteRuntime transiently reads the head of a passing test run's output for a
// runtime banner (never stored to disk; cleared before returning).
func (p *Post) noteRuntime(in *hookio.Payload, failure bool, deadline time.Time, s *shape.Shape) {
	if failure || in == nil || s == nil || s.RunnerKind == nil || *s.RunnerKind != shape.RunnerTest || p.now().After(deadline) {
		return
	}
	p.landedPassRun = true
	var src [2]jsonscan.Span
	if jsonscan.Field(in.Raw, in.Spans[hookio.ToolResponse], streamKeys, src[:]) != nil {
		return
	}
	for _, sp := range src {
		if sp.Kind != jsonscan.String {
			continue
		}
		buf := make([]byte, 0, min(int(sp.Len), runtimeBannerBytes))
		head, _, err := jsonscan.Head(in.Raw, sp, cap(buf), buf)
		if err == nil {
			if w, ok := lang.RuntimeBanner(head); ok {
				p.lastRuntime, p.hasRuntime = w, true
				clear(buf[:cap(buf)])
				return
			}
		}
		clear(buf[:cap(buf)])
	}
}

// LastRuntime returns the transient runtime witness captured from a passing
// test run in this invocation, and whether this call was a passing test run.
func (p *Post) LastRuntime() (w lang.RuntimeWitness, ok, passRun bool) {
	return p.lastRuntime, p.hasRuntime, p.landedPassRun
}

// ScopeV5 reports whether the call's record scope is v5.
func (p *Post) ScopeV5() bool { return p.scopeV5 }
