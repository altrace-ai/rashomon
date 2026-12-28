package episode

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"unicode"

	"github.com/altrace-ai/rashomon/v2/internal/failtext"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

// FingerprintVersion is the version of the masking rule, of what text is read
// and of how a line is chosen. A change to any is a new version. Version 2
// masked a line as version 3 does and chose it against the history the reader
// had seen, so a key of version 2 is told by its own digest of any line it
// could have chosen (DigestsFor, Key.NamesEpisode).
const FingerprintVersion = 3

// historyVersion is the rule that chose a line against the history seen.
const historyVersion = 2

// Baseline is the templates seen in passing outputs, per kind of act. It is
// no part of a fingerprint, which has to be the same for a reader that has
// seen no history; it is a judgment on one (Episode.Common): a line that
// passing runs of the act print too (a banner, a progress line) says little
// about the failure.
type Baseline map[ActSig]map[string]struct{}

// AddPassing adds a passing output's templates under sig. b must not be nil.
func (b Baseline) AddPassing(sig ActSig, output string) {
	m := b[sig]
	if m == nil {
		m = map[string]struct{}{}
		b[sig] = m
	}
	for _, l := range lines(stripToolUseError(output)) {
		if t, n := mask(l); n >= minFixed {
			m[t] = struct{}{}
		}
	}
}

// Learn adds every passing output in a session's steps to b. Read sessions
// oldest first, the order live sessions arrive in, so a baseline built from
// history is the one a live reader would hold.
func (b Baseline) Learn(steps []trace.Step, root string) {
	s := view(steps, root)
	for _, a := range s.acts {
		if a.passed() && a.result.Output != "" {
			b.AddPassing(a.sig, a.result.Output)
		}
	}
}

// minFixed is how many fixed words a line needs to be a candidate: a line of
// one word ("FAIL", "Error") says too little to tell failures apart.
const minFixed = 2

// rankCap is the most fixed words a line is ranked by: an error's sentence
// rarely keeps more, and a longer line is no more specific for its length.
const rankCap = 6

// lines splits an output into the lines a terminal shows: escape sequences
// (colour, cursor moves, window titles) are dropped, and a line redrawn with
// carriage returns (a progress bar) is its last drawing. A line ending in
// \r\n is one line.
func lines(out string) []string {
	ls := strings.Split(stripEscapes(out), "\n")
	for i, l := range ls {
		l = strings.TrimSuffix(l, "\r")
		if j := strings.LastIndexByte(l, '\r'); j >= 0 {
			l = l[j+1:]
		}
		ls[i] = l
	}
	return ls
}

// stripEscapes drops the terminal's escape sequences: a control sequence
// (ESC [, parameters, a final byte in @ to ~), an operating system command
// (ESC ], ended by BEL or ESC \), and any other ESC with the byte after it.
func stripEscapes(s string) string {
	if !strings.Contains(s, "\x1b") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != 0x1b {
			b.WriteByte(s[i])
			continue
		}
		switch {
		case i+1 < len(s) && s[i+1] == '[':
			i += 2
			for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e) {
				i++
			}
		case i+1 < len(s) && s[i+1] == ']':
			i += 2
			for i < len(s) && s[i] != 0x07 && !(s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\') {
				i++
			}
			if i < len(s) && s[i] == 0x1b {
				i++
			}
		default:
			i++
		}
	}
	return b.String()
}

// The tags a transcript puts around the text of a call that was refused
// before it ran. The hook's payload holds the same text without them.
const (
	toolErrorOpen  = "<tool_use_error>"
	toolErrorClose = "</tool_use_error>"
)

// stripToolUseError is out without the tags around it, so a transcript's copy
// of a failure and the hook's are the same bytes before the window is taken.
// Only a text the opening tag begins is wrapped: one that quotes the tags
// elsewhere is as it was printed.
func stripToolUseError(out string) string {
	in, wrapped := strings.CutPrefix(strings.TrimSpace(out), toolErrorOpen)
	if !wrapped {
		return out
	}
	return strings.TrimSpace(strings.TrimSuffix(in, toolErrorClose))
}

// Fingerprint reduces a failure's text to its key: the digest of the fixed
// words of one line, under a masking rule that replaces every word that varies
// between occurrences of the same failure (numbers, paths, quoted text, hex
// ids). It returns the digest and the masked line. It reads the failed result
// and nothing else, so the miner, the hook and the labeller, which have seen
// different amounts of history, give one failure one key.
//
// The text is read without the tags a transcript puts around it
// (stripToolUseError), through failtext.Window. The line is the candidate with
// the most fixed words, counted up to rankCap; a tie goes to the later line.
// More fixed words is a more specific line: an error's own sentence ("No
// module named <*>", "Cannot read properties of undefined reading <*>")
// outranks a count summary ("<*> error in <*>"), which would join unrelated
// failures. Past rankCap a line is only longer, not more specific, and an
// error's sentence comes after the long lines that lead to it (a traceback's
// echoed source line), so the later line wins. A long notice printed after the
// error (a tool announcing its own update) still wins when its count reaches
// the cap and the error's does not, and the closing line of a wrapper (a
// package manager's notice after the script it ran) wins a tie at the cap as
// the later line: both are known gaps, pinned by tests.
//
// Lines are read as a terminal shows them (lines).
//
// A tool error the adapter named is fingerprinted by that name alone.
func Fingerprint(r *trace.ResultStep) (fp, template string) {
	if r.Error != trace.ErrorNone {
		t := "tool error " + toolErrorWord(r.Error)
		return digest(t), t
	}
	pick, most := "", 0
	for _, l := range failureLines(r) {
		t, n := mask(l)
		if n < minFixed || min(n, rankCap) < most {
			continue
		}
		pick, most = t, min(n, rankCap)
	}
	if pick == "" {
		return "", ""
	}
	return digest(pick), pick
}

// failureLines are the lines of r a fingerprint is chosen among.
func failureLines(r *trace.ResultStep) []string {
	out := r.Output
	if out == "" {
		out = r.Text
	}
	return lines(failtext.Window(stripToolUseError(out)))
}

// FingerprintV2 is the key version 2 gave the failure r, and its masked line:
// the line Fingerprint would pick among those not in common, the templates
// passing runs of the act had printed, and the one it picks among all where
// each of them is. It is for the miner, which has seen the history; a reader
// that has not asks DigestsFor.
func FingerprintV2(r *trace.ResultStep, common map[string]struct{}) (fp, template string) {
	pick, fallback, most, top := "", "", 0, 0
	if r.Error != trace.ErrorNone {
		pick = "tool error " + toolErrorWord(r.Error)
	} else {
		for _, l := range failureLines(r) {
			t, n := mask(l)
			if n < minFixed {
				continue
			}
			rank := min(n, rankCap)
			if rank >= top {
				fallback, top = t, rank
			}
			if _, seen := common[t]; !seen && rank >= most {
				pick, most = t, rank
			}
		}
	}
	if pick == "" {
		pick = fallback
	}
	if pick == "" {
		return "", ""
	}
	fp, _ = DigestFor(historyVersion, pick)
	return fp, pick
}

// isLowSignalV2 is whether tmpl is a line that opens failures of every sort:
// the exit status an agent's shell tool puts first, or a stack trace's heading.
// A version 2 key of one says which failure it is only where no other line does.
func isLowSignalV2(tmpl string) bool {
	return tmpl == "Exit code <*>" || tmpl == "Traceback most recent call last"
}

// Templates are the masked lines a version 2 key of r may be of, each once and
// in the order the rule prefers them. That version left out the lines it had
// seen passing runs print, so its key can be of any of them, but a line that
// opens every failure (isLowSignalV2) is one only where r has no other: a key
// of it would otherwise name each failure of its act.
func Templates(r *trace.ResultStep) []string {
	if r.Error != trace.ErrorNone {
		_, t := Fingerprint(r)
		return []string{t}
	}
	var ranked [rankCap + 1][]string
	for _, l := range slices.Backward(failureLines(r)) {
		if t, n := mask(l); n >= minFixed {
			ranked[min(n, rankCap)] = append(ranked[min(n, rankCap)], t)
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, ts := range slices.Backward(ranked[:]) {
		for _, t := range ts {
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	if slices.ContainsFunc(out, func(t string) bool { return !isLowSignalV2(t) }) {
		out = slices.DeleteFunc(out, isLowSignalV2)
	}
	return out
}

// DigestsFor are the fingerprints a key of rule fpv may name the failure r by:
// this rule's one, for version 2 that of each line it could have chosen
// (Templates), in their order, and none for a rule this build does not know.
func DigestsFor(fpv int, r *trace.ResultStep) []string {
	var out []string
	switch fpv {
	case FingerprintVersion:
		if fp, _ := Fingerprint(r); fp != "" {
			out = append(out, fp)
		}
	case historyVersion:
		for _, t := range Templates(r) {
			d, _ := DigestFor(fpv, t)
			out = append(out, d)
		}
	}
	return out
}

func digest(template string) string {
	d, _ := DigestFor(FingerprintVersion, template)
	return d
}

// DigestFor is the digest the fingerprint rule of version fpv gives the masked
// line template, and whether this build knows that rule: versions 2 and 3 mask
// a line the same way and differ in their salt. A key of version 1, or of a
// later build's, is not one this build can tell.
func DigestFor(fpv int, template string) (string, bool) {
	var salt string
	switch fpv {
	case 2:
		salt = "episode-fp/2\x00"
	case 3:
		salt = "episode-fp/3\x00"
	default:
		return "", false
	}
	h := sha256.Sum256([]byte(salt + template))
	return hex.EncodeToString(h[:8]), true
}

// mask is a line's template and how many fixed words it kept. A word is
// masked when it holds a digit, a path separator, a quote, or is a long run
// of hex; runs of masks fold into one. Surrounding punctuation is kept apart
// from the word it wraps, so "(line 42)" and "(line 7)" mask alike, and a
// token of symbols alone (a rule of "=" or "-") is decoration and dropped.
func mask(line string) (string, int) {
	var parts []string
	fixed := 0
	masked := false
	for _, w := range strings.Fields(line) {
		core := strings.TrimFunc(w, func(r rune) bool {
			return unicode.IsPunct(r) && r != '/' && r != '\\' && r != '\'' && r != '"' && r != '`'
		})
		if core == "" || !strings.ContainsFunc(core, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
			continue // punctuation or a rule of symbols: decoration, not a word
		}
		if varies(core) {
			if !masked {
				parts = append(parts, "<*>")
				masked = true
			}
			continue
		}
		parts = append(parts, core)
		fixed++
		masked = false
	}
	return strings.Join(parts, " "), fixed
}

func varies(w string) bool {
	if strings.ContainsAny(w, "0123456789/\\'\"`") {
		return true
	}
	if len(w) >= 8 && strings.Trim(strings.ToLower(w), "0123456789abcdef") == "" {
		return true
	}
	return false
}

func toolErrorWord(e trace.ToolError) string {
	switch e {
	case trace.ErrorEditNotFound:
		return "edit-not-found"
	case trace.ErrorEditAmbiguous:
		return "edit-ambiguous"
	case trace.ErrorEditNoChange:
		return "edit-no-change"
	case trace.ErrorStaleWrite:
		return "stale-write"
	case trace.ErrorUnreadWrite:
		return "unread-write"
	case trace.ErrorTooLarge:
		return "too-large"
	case trace.ErrorNoSuchFile:
		return "no-such-file"
	case trace.ErrorBadInput:
		return "bad-input"
	}
	return "other"
}
