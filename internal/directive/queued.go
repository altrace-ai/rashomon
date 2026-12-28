package directive

import (
	"bufio"
	"io"

	"github.com/altrace-ai/rashomon/v2/internal/jsonscan"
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
	for n, end := 1, from; ; n++ {
		text, typed, whole, err := queuedLine(br, &fs)
		if err != nil {
			return nil, offset, err
		}
		if !whole {
			return ts, end, nil
		}
		end = from + src.n - int64(br.Buffered())
		if typed {
			ts = append(ts, Typed{Text: text, Line: n})
		}
	}
}

// queuedLine reads the next line of br: its text when it is a queued prompt
// of the person's (typed), and whether it ended in a line feed (whole). The
// error is a failed read's alone, never the end of the file.
func queuedLine(br *bufio.Reader, f *facts) (text string, typed, whole bool, err error) {
	f.reset()
	lr := lineReader{br: br, max: report.TranscriptMaxLine}
	_, serr := jsonscan.StreamOne(&lr, typedPaths[:], f.take)
	end := lr.err
	if !lr.atEnd {
		end = skipRest(br)
	}
	switch {
	case end == io.EOF:
		return "", false, false, nil
	case end != nil:
		return "", false, false, end
	case serr != nil || lr.over:
		return "", false, true, nil
	case string(f.typ) != "attachment" || string(f.attType) != "queued_command" || f.attIsMeta ||
		string(f.attOriginKind) != "human":
		return "", false, true, nil
	}
	text, ok, over := f.prompt.result()
	return text, ok && !over && !isCommand(text), true, nil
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
