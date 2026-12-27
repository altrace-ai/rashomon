package checktrail

import (
	"bytes"
	"errors"
	"slices"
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
	maxText    = 256 << 10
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
	inputContent
	inputEdits
	inputOld
	inputNew
	inputAll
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
	keySets.input = jsonscan.NewKeySet("command", "file_path", "notebook_path", "content", "edits", "old_string", "new_string", "replace_all")
	keySets.text = jsonscan.NewKeySet("type", "text")
}

// parser is the state of one read of a tail: the calls met, and each one's
// place by its id. A call met again (a replayed record) takes the place of
// the one before it, whose ID is emptied.
type parser struct {
	calls []Call
	at    map[string]int
}

// Calls is the tool calls tail holds, oldest first, none for a tail holding a
// torn record: a line that ends in its line feed and is no JSON, after which
// nothing in the tail is believed. A last line still being written is passed
// over, and so is a subagent's record.
func Calls(tail []byte) []Call {
	p := parser{at: map[string]int{}}
	for len(tail) > 0 {
		line, rest, whole := bytes.Cut(tail, []byte("\n"))
		if !p.line(line, whole) {
			return nil
		}
		tail = rest
	}
	return slices.DeleteFunc(p.calls, func(c Call) bool { return c.ID == "" })
}

// line reads one record, and false says it is torn.
func (p *parser) line(line []byte, whole bool) bool {
	if !bytes.Contains(line, []byte(`"tool_use"`)) && !bytes.Contains(line, []byte(`"tool_result"`)) {
		return true
	}
	keySets.Do(buildKeys)
	var rec [recKeys]jsonscan.Span
	if err := jsonscan.Top(line, keySets.record, rec[:]); err != nil {
		return !whole || !errors.Is(err, jsonscan.ErrInvalid)
	}
	kind := str(line, rec[recType], maxID)
	if rec[recSidechain].Kind == jsonscan.True || kind != "assistant" && kind != "user" {
		return true
	}
	var content [1]jsonscan.Span
	if jsonscan.Field(line, rec[recMessage], keySets.message, content[:]) != nil || content[0].Kind != jsonscan.Array {
		return true
	}
	n := 0
	_ = jsonscan.Elements(line, content[0], func(sp jsonscan.Span) bool {
		p.block(line, sp, kind)
		n++
		return n < maxBlocks
	})
	return true
}

// block reads one content block: a call is the agent's, and its result stands
// in a user record, after it.
func (p *parser) block(line []byte, sp jsonscan.Span, kind string) {
	var b [blockKeys]jsonscan.Span
	if sp.Kind != jsonscan.Object || jsonscan.Field(line, sp, keySets.block, b[:]) != nil {
		return
	}
	switch t := str(line, b[blockType], maxID); {
	case t == "tool_result" && kind == "user":
		if i, ok := p.at[str(line, b[blockUseID], maxID)]; ok {
			c := &p.calls[i]
			c.Answered, c.Failed, c.Output = true, b[blockError].Kind == jsonscan.True, resultText(line, b[blockContent])
		}
	case t == "tool_use" && kind == "assistant":
		id := str(line, b[blockID], maxID)
		if id == "" {
			return
		}
		if i, ok := p.at[id]; ok {
			p.calls[i].ID = ""
		}
		p.at[id] = len(p.calls)
		p.calls = append(p.calls, callOf(line, id, str(line, b[blockName], maxID), b[blockInput]))
	}
}

// callOf is the call a tool_use block makes, with what its input holds.
func callOf(line []byte, id, tool string, input jsonscan.Span) Call {
	c := Call{ID: id, Tool: tool}
	var in [inputKeys]jsonscan.Span
	if input.Kind != jsonscan.Object || jsonscan.Field(line, input, keySets.input, in[:]) != nil {
		return c
	}
	if tool == "Bash" {
		c.Command = str(line, in[inputCommand], maxCommand)
	}
	c.File = str(line, in[inputFile], maxFile)
	if c.File == "" {
		c.File = str(line, in[inputNotebook], maxFile)
	}
	switch tool {
	case "Write":
		if text, ok := text(line, in[inputContent]); ok {
			c.Edits = []Edit{{New: text, Whole: true}}
		}
	case "Edit":
		if e, ok := edit(line, in[:]); ok {
			c.Edits = []Edit{e}
		}
	case "MultiEdit":
		ok := in[inputEdits].Kind == jsonscan.Array
		_ = jsonscan.Elements(line, in[inputEdits], func(el jsonscan.Span) bool {
			var one [inputKeys]jsonscan.Span
			var e Edit
			if ok = len(c.Edits) < maxBlocks && el.Kind == jsonscan.Object && jsonscan.Field(line, el, keySets.input, one[:]) == nil; ok {
				e, ok = edit(line, one[:])
			}
			c.Edits = append(c.Edits, e)
			return ok
		})
		if !ok {
			c.Edits = nil
		}
	}
	return c
}

// edit is the replacement an Edit's input, or one of a MultiEdit's, holds.
// An empty old text writes a new file.
func edit(line []byte, in []jsonscan.Span) (Edit, bool) {
	old, ok := text(line, in[inputOld])
	written, has := text(line, in[inputNew])
	return Edit{Old: old, New: written, All: in[inputAll].Kind == jsonscan.True, Whole: old == ""}, ok && has
}

// text is a string value of at most maxText encoded bytes, and whether it is
// one.
func text(line []byte, sp jsonscan.Span) (string, bool) {
	if sp.Kind != jsonscan.String || int(sp.Len)-2 > maxText {
		return "", false
	}
	v, err := jsonscan.DecodeString(line, sp)
	return v, err == nil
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
