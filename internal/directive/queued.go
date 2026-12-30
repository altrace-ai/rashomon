package directive

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"slices"
	"strings"

	runfold "github.com/altrace-ai/rashomon/v2/internal/fold" // fold is this package's own, of a word
	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
	"github.com/altrace-ai/rashomon/v2/internal/linescan"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/report"
)

// ReadQueuedFrom is the directives that stand in the prompts queued since
// offset, a place an earlier call returned or 0: no prompt hook runs for a
// prompt typed while the agent works, so its words are read from the
// transcript (pre-freeze Q2). A row is one when it is a queued_command
// attachment whose own origin is the person, not isMeta, no command, and its
// text is within maxTypedText (4.1 b). It reads what was appended and nothing
// before it, so it does not walk the live chain, and a directive's Line is
// counted from offset, the first line there 1.
//
// newOffset is just past the last line that ends in a line feed: one still
// being written is left whole for the next call. An offset that is negative
// or past the end, a transcript that was replaced, is read from 0. The
// refusals are openCapped's (a file over capBytes is ErrTooLarge, what is no
// regular file is not opened), and with any error newOffset is offset as
// given and nothing is returned. The file is opened through regfile.Open,
// since openCapped's reader cannot seek; the size read at the open bounds
// the read.
func ReadQueuedFrom(path string, offset int64, capBytes int64) (directives []Directive, newOffset int64, err error) {
	ts, end, err := ReadQueuedPromptsFrom(path, offset, capBytes)
	if err != nil {
		return nil, offset, err
	}
	return standingOf(ts), end, nil
}

// ReadQueuedPromptsFrom is the person's typed prompts queued since offset, by
// line from there, and an offset just past the last whole line: a caller that
// already holds the session's standing directives (ClassifyPrompt) reads the
// raw prompts so a queued revocation that states no new instruction still
// takes back the earlier one.
func ReadQueuedPromptsFrom(path string, offset int64, capBytes int64) (prompts []Typed, newOffset int64, err error) {
	f, err := regfile.Open(path)
	if err != nil {
		return nil, offset, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, offset, err
	}
	size := fi.Size()
	if size > capBytes {
		return nil, offset, ErrTooLarge
	}
	from := offset
	if from < 0 || from > size {
		from = 0
	}
	if _, err := f.Seek(from, io.SeekStart); err != nil {
		return nil, offset, err
	}
	src := &tally{r: io.LimitReader(f, size-from)}
	br := bufio.NewReaderSize(src, 64<<10)
	var ts []Typed
	var fs facts
	sc, err := jsonscan.NewStreamer(queuedPaths[:], func(path int, v []byte, tr bool) bool {
		return fs.take(queuedIndices[path], v, tr)
	})
	if err != nil {
		return nil, offset, err
	}
	var lr linescan.LineReader
	for n, end := 1, from; ; n++ {
		text, typed, whole, err := queuedLine(br, sc, &lr, &fs)
		if err != nil {
			return nil, offset, err
		}
		if !whole {
			return ts, end, nil
		}
		end = from + src.n - int64(br.Buffered())
		if typed {
			ts = append(ts, Typed{Text: text, Line: n, UUID: string(fs.uuid)})
		}
	}
}

// queuedLine reads the next line of br: its text when it is a queued prompt
// of the person's (typed), and whether it ended in a line feed (whole). The
// error is a failed read's alone, never the end of the file.
func queuedLine(br *bufio.Reader, sc *jsonscan.Streamer, lr *linescan.LineReader, f *facts) (text string, typed, whole bool, err error) {
	f.reset()
	lr.Reset(br, report.TranscriptMaxLine)
	_, serr := sc.One(lr)
	end := lr.Err
	if !lr.AtEnd {
		end = linescan.SkipRest(br)
	}
	switch {
	case end == io.EOF:
		return "", false, false, nil
	case end != nil:
		return "", false, false, end
	case serr != nil || lr.Over:
		return "", false, true, nil
	case string(f.typ) != "attachment" || string(f.attType) != "queued_command" || f.attIsMeta ||
		string(f.attOriginKind) != "human":
		return "", false, true, nil
	}
	text, ok, over := f.prompt.result()
	return text, ok && !over && !isCommand(text), true, nil
}

// queuedPaths is the subset of typedPaths ReadQueuedPromptsFrom inspects:
// attachment.queued_command fields only, so user message content is skipped
// without buffering.
var queuedPaths = [9]jsonscan.Path{
	{Elems: []string{"type"}, Max: maxTypedShort, Mode: jsonscan.CaptureHead},
	{Elems: []string{"uuid"}, Max: maxTypedShort, Mode: jsonscan.CaptureHead},
	{Elems: []string{"attachment", "type"}, Max: maxTypedShort, Mode: jsonscan.CaptureHead},
	{Elems: []string{"attachment", "isMeta"}, Max: maxTypedShort, Mode: jsonscan.CaptureHead},
	{Elems: []string{"attachment", "origin", "kind"}, Max: maxTypedShort, Mode: jsonscan.CaptureHead},
	{Elems: []string{"attachment", "prompt"}, Max: maxTypedText, Mode: jsonscan.CaptureHead},
	{Elems: []string{"attachment", "prompt", "[]"}, Mode: jsonscan.CapturePresence},
	{Elems: []string{"attachment", "prompt", "[]", "type"}, Max: maxTypedShort, Mode: jsonscan.CaptureHead},
	{Elems: []string{"attachment", "prompt", "[]", "text"}, Max: maxTypedText, Mode: jsonscan.CaptureHead},
}

var queuedIndices = [9]int{
	pType, pUUID, pAttType, pAttIsMeta, pAttOriginKind, pPrompt, pPromptPart, pPromptPartType, pPromptPartText,
}

// The keyed digests of runfold.TurnState's queue fields: 16 hex digits, over a
// domain of their own, so none holds a word or a path and none is another's.
// The leading hex nibble tags the entry kind within the 16-hex-digit format:
// '0' for a row uuid or same-turn queued words, '1' for a prompt hook's words
// awaiting a matching queued row, and '2' for the active prompt turn id.
const (
	seenPath   = "queued-path"   // a transcript's path
	seenRow    = "queued-row"    // a queued row's uuid
	seenPrompt = "queued-prompt" // what a prompt hook was handed
	seenQueued = "queued-said"   // what a queued row said, in the turn it was read in
	seenTurn   = "queued-turn"   // the prompt_id of the latest TakePrompt turn
)

func seenKey(key []byte, domain, value string) string {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(domain + "\x00" + value))
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func taggedKey(tag byte, key []byte, domain, value string) string {
	return string(tag) + seenKey(key, domain, value)[1:]
}

// saidKey is the digest of the person's own words in a prompt.
func saidKey(tag byte, key []byte, domain, text string) string {
	return taggedKey(tag, key, domain, strings.TrimSpace(strings.Join(ownText(text), "\n")))
}

// TranscriptKey is runfold.TurnState.QueuedTranscript for the transcript at path.
func TranscriptKey(key []byte, path string) string { return seenKey(key, seenPath, path) }

// TakeQueued is the rows whose directives are still to be taken in, marked
// taken in t: not one whose uuid was, and not one the active prompt hook was
// handed the words of, since Claude Code can give one prompt both ways and a
// revocation taken twice takes back two directives. Each prompt answers for one
// row. promptID is the turn the rows were read in.
func TakeQueued(t *runfold.TurnState, key []byte, promptID string, rows []Typed) []Typed {
	var fresh []Typed
	for _, r := range rows {
		if r.UUID != "" {
			if row := taggedKey('0', key, seenRow, r.UUID); slices.Contains(t.QueuedSeen, row) {
				continue
			} else {
				see(t, row)
			}
		}
		if unsee(t, saidKey('1', key, seenPrompt, r.Text)) {
			continue
		}
		see(t, saidKey('0', key, seenQueued+promptID, r.Text))
		fresh = append(fresh, r)
	}
	return fresh
}

// TakePrompt reports whether what a prompt hook was handed is still to be
// taken in, and marks it taken in t. When promptID advances to a new turn, any
// unmatched prompt words from an earlier turn are dropped so they can never
// swallow a queued row in this turn.
func TakePrompt(t *runfold.TurnState, key []byte, promptID, text string) bool {
	turn := taggedKey('2', key, seenTurn, promptID)
	hadTurn := false
	for _, k := range t.QueuedSeen {
		if len(k) > 0 && k[0] == '2' {
			hadTurn = true
			if k != turn {
				t.QueuedSeen = slices.DeleteFunc(slices.Clone(t.QueuedSeen), func(s string) bool {
					return len(s) > 0 && (s[0] == '1' || s[0] == '2')
				})
			}
			break
		}
	}
	if hadTurn {
		unsee(t, turn)
	}
	if unsee(t, saidKey('0', key, seenQueued+promptID, text)) {
		see(t, turn)
		return false
	}
	see(t, saidKey('1', key, seenPrompt, text))
	see(t, turn)
	return true
}

// see adds k to t's ring, whose oldest leaves at runfold.MaxQueuedSeen.
func see(t *runfold.TurnState, k string) {
	seen := append(slices.Clone(t.QueuedSeen), k)
	t.QueuedSeen = seen[max(0, len(seen)-runfold.MaxQueuedSeen):]
}

// unsee takes one k out of t's ring, and reports whether it was there.
func unsee(t *runfold.TurnState, k string) bool {
	i := slices.Index(t.QueuedSeen, k)
	if i < 0 {
		return false
	}
	t.QueuedSeen = slices.Delete(slices.Clone(t.QueuedSeen), i, i+1)
	return true
}

// tally is r with the count of the bytes read from it.
type tally struct {
	r io.Reader
	n int64
}

func (t *tally) Read(p []byte) (int, error) {
	k, err := t.r.Read(p)
	t.n += int64(k)
	return k, err
}
