package checktrail

import (
	"bytes"
	"errors"
	"strings"
	"sync"

	"github.com/altrace-ai/rashomon/internal/jsonscan"
)

// The caps on what one call holds, and on the blocks of one record.
const (
	maxID      = 128
	maxCommand = 64 << 10
	maxFile    = 4 << 10
	maxOutput  = 128 << 10
	maxBlocks  = 1 << 10
)

// The keys each object is read by, in the order its key set is given them.
const (
	recType = iota
	recSidechain
	recMessage
	recKeys
)

const (
	blockType = iota
	blockID
	blockName
	blockInput
	blockUseID
	blockError
	blockContent
	blockKeys
)

const (
	inputCommand = iota
	inputFile
	inputNotebook
	inputKeys
)

// keySets are built at the first record read and never at init (RES-2).
var keySets struct {
	sync.Once
	record, message, block, input, text *jsonscan.KeySet
}

func buildKeys() {
	keySets.record = jsonscan.NewKeySet("type", "isSidechain", "message")
	keySets.message = jsonscan.NewKeySet("content")
	keySets.block = jsonscan.NewKeySet("type", "id", "name", "input", "tool_use_id", "is_error", "content")
	keySets.input = jsonscan.NewKeySet("command", "file_path", "notebook_path")
	keySets.text = jsonscan.NewKeySet("type", "text")
}

// result is a tool_result met before its call, the scan running backwards.
type result struct {
	failed bool
	output string
}

// scanner is the state of one backward scan. calls is newest first.
type scanner struct {
	done    func(Call) bool
	results map[string]result
	seen    map[string]bool
	calls   []Call
	torn    bool
}

// line reads one record, and false ends the scan. whole says the line ends in
// its line feed: one that does and is no JSON is a torn record, and the whole
// tail is then not believed, while a last line still being written is passed
// over. A subagent's record is passed over.
func (s *scanner) line(line []byte, whole bool) bool {
	if !bytes.Contains(line, []byte(`"tool_use"`)) && !bytes.Contains(line, []byte(`"tool_result"`)) {
		return true
	}
	keySets.Do(buildKeys)
	var rec [recKeys]jsonscan.Span
	if err := jsonscan.Top(line, keySets.record, rec[:]); err != nil {
		s.torn = whole && errors.Is(err, jsonscan.ErrInvalid)
		return !s.torn
	}
	kind := str(line, rec[recType], maxID)
	if rec[recSidechain].Kind == jsonscan.True || kind != "assistant" && kind != "user" {
		return true
	}
	var content [1]jsonscan.Span
	if jsonscan.Field(line, rec[recMessage], keySets.message, content[:]) != nil || content[0].Kind != jsonscan.Array {
		return true
	}
	var blocks []jsonscan.Span
	_ = jsonscan.Elements(line, content[0], func(sp jsonscan.Span) bool {
		blocks = append(blocks, sp)
		return len(blocks) < maxBlocks
	})
	for i := len(blocks) - 1; i >= 0; i-- {
		if !s.block(line, blocks[i], kind) {
			return false
		}
	}
	return true
}

// block reads one content block: a call is the agent's, and its result stands
// in a user record.
func (s *scanner) block(line []byte, sp jsonscan.Span, kind string) bool {
	var b [blockKeys]jsonscan.Span
	if sp.Kind != jsonscan.Object || jsonscan.Field(line, sp, keySets.block, b[:]) != nil {
		return true
	}
	switch t := str(line, b[blockType], maxID); {
	case t == "tool_result" && kind == "user":
		id := str(line, b[blockUseID], maxID)
		if _, ok := s.results[id]; !ok && id != "" {
			s.results[id] = result{failed: b[blockError].Kind == jsonscan.True, output: resultText(line, b[blockContent])}
		}
	case t == "tool_use" && kind == "assistant":
		return s.use(line, b[:])
	}
	return true
}

// use takes a call, joined to its result, and false says the caller's
// question is answered.
func (s *scanner) use(line []byte, b []jsonscan.Span) bool {
	id := str(line, b[blockID], maxID)
	if id == "" || s.seen[id] {
		return true
	}
	s.seen[id] = true
	c := Call{ID: id, Tool: str(line, b[blockName], maxID)}
	var in [inputKeys]jsonscan.Span
	if b[blockInput].Kind == jsonscan.Object && jsonscan.Field(line, b[blockInput], keySets.input, in[:]) == nil {
		if c.Tool == "Bash" {
			c.Command = str(line, in[inputCommand], maxCommand)
		}
		c.File = str(line, in[inputFile], maxFile)
		if c.File == "" {
			c.File = str(line, in[inputNotebook], maxFile)
		}
	}
	if r, ok := s.results[id]; ok {
		c.Answered, c.Failed, c.Output = true, r.failed, r.output
		delete(s.results, id)
	}
	s.calls = append(s.calls, c)
	return s.done == nil || !s.done(c)
}

// str is a string value of at most max encoded bytes, "" for any other.
func str(line []byte, sp jsonscan.Span, max int) string {
	if sp.Kind != jsonscan.String || int(sp.Len)-2 > max {
		return ""
	}
	v, err := jsonscan.DecodeString(line, sp)
	if err != nil {
		return ""
	}
	return v
}

// resultText is a tool result's text: its string, or its text blocks.
func resultText(line []byte, sp jsonscan.Span) string {
	switch sp.Kind {
	case jsonscan.String:
		return capped(line, sp)
	case jsonscan.Array:
	default:
		return ""
	}
	var out strings.Builder
	_ = jsonscan.Elements(line, sp, func(el jsonscan.Span) bool {
		var t [2]jsonscan.Span
		if el.Kind == jsonscan.Object && jsonscan.Field(line, el, keySets.text, t[:]) == nil &&
			str(line, t[0], maxID) == "text" && t[1].Kind == jsonscan.String {
			if out.Len() > 0 {
				out.WriteByte('\n')
			}
			out.WriteString(capped(line, t[1]))
		}
		return out.Len() < maxOutput
	})
	return out.String()
}

// capped is a string's text, and of one over maxOutput the whole lines of its
// two ends: a line cut in two would be read as a shorter line than was
// printed.
func capped(line []byte, sp jsonscan.Span) string {
	const half = maxOutput / 2
	if int(sp.Len) <= maxOutput {
		return str(line, sp, maxOutput)
	}
	head, long, err := jsonscan.Head(line, sp, half, make([]byte, 0, half))
	if err != nil || !long {
		return string(head)
	}
	tail, _, err := jsonscan.Tail(line, sp, half, make([]byte, half))
	if err != nil {
		return ""
	}
	head = head[:bytes.LastIndexByte(head, '\n')+1]
	if i := bytes.IndexByte(tail, '\n'); i >= 0 {
		tail = tail[i+1:]
	} else {
		tail = nil
	}
	return string(head) + string(tail)
}
