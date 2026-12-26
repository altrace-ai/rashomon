package hook

import (
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/baseline"
	"github.com/altrace-ai/rashomon/v2/internal/editmarks"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hookio"
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/store"
	"github.com/altrace-ai/rashomon/v2/internal/toolchain"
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
				clear(head)
				clear(buf[:cap(buf)])
				return
			}
		}
		clear(head)
		clear(buf[:cap(buf)])
	}
}

// LastRuntime returns the transient runtime witness captured from a passing
// test run in this invocation, and whether this call was a passing test run.
func (p *Post) LastRuntime() (w lang.RuntimeWitness, ok, passRun bool) {
	return p.lastRuntime, p.hasRuntime, p.landedPassRun
}

// markWrongRuntime puts the GateWrongRuntime mark on rec where the call is a
// test run that passed on a runtime the project does not pin, and keeps what
// was found for the redirect of the same call (WrongRuntime), so the pins are
// read once and the note and the mark cannot disagree. It runs before the
// record-scope gate, as fillEditMarks does: the mark is a constant and a count,
// and names no path and no version.
//
// A success event is not yet a pass: a run still in the background, one whose
// output reads red behind a pipe, and a line no runner answered (its digest
// taken back by readGateOutput) say nothing of a runtime passing, so
// landedPassRun, which noteRuntime sets before the output is classified, is
// settled here. A run that names no runtime reads no file.
func (p *Post) markWrongRuntime(rec *store.Execution, pl *PostPayload) {
	seen, banner, pass := p.LastRuntime()
	if !pass {
		return
	}
	if rec.Backgrounded || rec.RunnerDigest == nil || redRead(rec) {
		p.landedPassRun = false
		return
	}
	root := baseline.Key(pl.CWD)
	if root == "" {
		return
	}
	dir := "."
	if rel, err := filepath.Rel(root, baseline.Resolve(pl.CWD)); err == nil && filepath.IsLocal(rel) {
		dir = filepath.ToSlash(rel)
	}
	if !banner {
		seen = lang.RuntimeWitness{}
	}
	tr := toolchain.Open(root)
	w, ok := toolchain.Ran(tr, dir, commandWords(pl.ToolInput), seen)
	if !ok {
		return
	}
	note, wrong := toolchain.WrongRuntime(tr, dir, w)
	if !wrong {
		return
	}
	p.wrongNote, p.wrongDir, p.hasWrong = note, dir, true
	// A line that also skips a gate keeps both ids: they are two reasons.
	if m := rec.EditMarks; m != nil && m.Basis == shape.GateWeakenedBasis {
		m.Added[shape.GateWrongRuntime] = 1
		return
	}
	rec.EditMarks = &store.EditMarks{Added: map[string]int{shape.GateWrongRuntime: 1}, Removed: map[string]int{},
		Basis: shape.GateWeakenedBasis, Version: editmarks.Version}
}

// WrongRuntime is the mismatch markWrongRuntime found in this invocation and
// the directory of the run, relative to the project's root; false for none.
func (p *Post) WrongRuntime() (dir string, n lang.ToolchainNote, ok bool) {
	return p.wrongDir, p.wrongNote, p.hasWrong
}

var commandKeyOnce struct {
	sync.Once
	keys *jsonscan.KeySet
}

// commandWords is the words of a shell call's line, none where it has no line.
func commandWords(input []byte) []string {
	commandKeyOnce.Do(func() { commandKeyOnce.keys = jsonscan.NewKeySet("command") })
	var sp [1]jsonscan.Span
	if jsonscan.Top(input, commandKeyOnce.keys, sp[:]) != nil || sp[0].Kind != jsonscan.String {
		return nil
	}
	cmd, err := jsonscan.DecodeString(input, sp[0])
	if err != nil {
		return nil
	}
	return strings.Fields(cmd)
}

// ScopeV5 reports whether the call's record scope is v5.
func (p *Post) ScopeV5() bool { return p.scopeV5 }

// TranscriptPath is the file the payload names as the session's transcript, ""
// where it names none. It is held for the invocation and written nowhere.
func (p *Post) TranscriptPath() string { return p.transcript }

// PromptID is the current prompt identifier on this invocation, "" if absent.
func (p *Post) PromptID() string { return p.promptID }
