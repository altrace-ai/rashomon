package directive

import "strings"

// The scanner of a typed line's own text (Law 10 keeps it out of
// clause.go): ownText and the fence and tag readers it calls,
// which drop fenced code and tagged blocks before clauses cuts a piece.

// ownText is the person's own text in a typed line (4.2): the pieces left
// once fenced code and every block wrapped in a tag (a paste, a
// cross-session message, command output) are dropped. A dropped block ends
// a clause, so no clause joins the words on its two sides. A fence that never
// closes drops everything after its opening (addendum 1, 2c), and so does a
// tag that never closes when it is a harness's wrapper opening its line; any
// other is the person's own word, a type such as <T>, and so is a "<" right
// after a letter, a digit or "_" whose tag never closes, as in Result<T>; one
// that closes is a block wherever it stands ("log:<paste>…</paste>"). A code
// span is kept whole, so a tag inside one is not a block. Lines that open with
// ">" are left out by clauses; double-quoted spans stay in the quote and out
// of the class tests (senseOf).
func ownText(s string) []string {
	var out []string
	var gt gtScan
	start := 0
	for i := 0; i < len(s); {
		switch {
		case (i == 0 || s[i-1] == '\n') && fenceMark(s[i:]) != "":
			out = appendPiece(out, s[start:i])
			i = pastFence(s, i)
			start = i
		case s[i] == '`':
			if k := strings.IndexAny(s[i+1:], "`\n"); k >= 0 && s[i+1+k] == '`' {
				i += k + 2
			} else {
				i++
			}
		case s[i] == '<' && i+1 < len(s) && isLetter(s[i+1]):
			if i > 0 && isIdentByte(s[i-1]) && !isHarnessWrapperTag(s[i+1:nameEnd(s, i+1)]) {
				if _, closes := gt.closer(s, i); !closes {
					i++
					continue
				}
			}
			end, ok := pastTag(s, i, &gt)
			if !ok {
				i++
				continue
			}
			out = appendPiece(out, s[start:i])
			i = end
			start = i
		default:
			i++
		}
	}
	return appendPiece(out, s[start:])
}

func appendPiece(out []string, s string) []string {
	if strings.TrimSpace(s) == "" {
		return out
	}
	return append(out, s)
}

// fenceMark is the fence that opens the line s starts, after spaces: ```
// or ~~~, else "".
func fenceMark(s string) string {
	t := strings.TrimLeft(s, " \t")
	for _, m := range []string{"```", "~~~"} {
		if strings.HasPrefix(t, m) {
			return m
		}
	}
	return ""
}

// pastFence is the place just past the fenced block whose opening line
// starts at i: past the line that closes it, or the end of s.
func pastFence(s string, i int) int {
	m := fenceMark(s[i:])
	for j := lineEnd(s, i); j < len(s); {
		k := lineEnd(s, j)
		if fenceMark(s[j:k]) == m {
			return k
		}
		j = k
	}
	return len(s)
}

// lineEnd is the place just past the line feed of the line that holds i,
// or len(s).
func lineEnd(s string, i int) int {
	if k := strings.IndexByte(s[i:], '\n'); k >= 0 {
		return i + k + 1
	}
	return len(s)
}

// pastTag is the place just past the block that the tag at i opens: past
// its closing tag, past the tag itself when it closes itself, or the end of
// s when no closing tag follows a harness's wrapper that opens its line.
// false when s at i opens no block: a name that is not ended by a space, a
// slash or ">", no ">" on its line, or no closing tag after any other name.
// g is the pass's memory of where that ">" or the line's end is, and of
// where each tag's closing one is (gtScan).
func pastTag(s string, i int, g *gtScan) (int, bool) {
	j := nameEnd(s, i+1)
	if j >= len(s) || !tagEnds(s, j) {
		return 0, false
	}
	gt := g.next(s, j)
	if gt == len(s) || s[gt] != '>' {
		return 0, false
	}
	if s[gt-1] == '/' {
		return gt + 1, true
	}
	closer, ok := g.closer(s, i)
	if !ok {
		if isHarnessWrapperTag(s[i+1:j]) && atTagLineStart(s, i) {
			return len(s), true
		}
		return 0, false
	}
	if e := strings.IndexByte(s[closer:], '>'); e >= 0 {
		return closer + e + 1, true
	}
	return len(s), true
}

// nameEnd is the place just past the tag name that starts at k.
func nameEnd(s string, k int) int {
	for k < len(s) && isNameByte(s[k]) {
		k++
	}
	return k
}

// isHarnessWrapperTag reports a tag, in any case, that Claude Code wraps text
// of its own in. One that opens a line and never closes was cut short, and
// what follows it is not the person's.
func isHarnessWrapperTag(name string) bool {
	switch strings.ToLower(name) {
	case "system-reminder", "command-message", "command-name", "command-args", "command-stdout", "command-stderr",
		"local-command-stdout", "task-notification", "ide_opened_file", "ide_selection", "user-prompt-submit-hook",
		"context", "document", "attachment":
		return true
	}
	return false
}

// atTagLineStart reports whether nothing but spaces and tabs stands between
// the start of i's line and i.
func atTagLineStart(s string, i int) bool {
	return strings.Trim(s[strings.LastIndexByte(s[:i], '\n')+1:i], " \t") == ""
}

// closersOf is where each opening tag of s that closes has its closing tag's
// name, keyed by the place of its "<": a closing tag is that of the last tag
// of its own name still open, so a block nests in its own name.
func closersOf(s string) map[int]int {
	open, out := map[string][]int{}, map[int]int{}
	for k := 0; ; {
		lt := strings.IndexByte(s[k:], '<')
		if lt < 0 {
			return out
		}
		at := k + lt
		n := at + 1
		closing := strings.HasPrefix(s[n:], "/")
		if closing {
			n++
		}
		k = nameEnd(s, n)
		if k == n || !tagEnds(s, k) {
			continue
		}
		name := s[n:k]
		held := open[name]
		switch {
		case !closing:
			open[name] = append(held, at)
		case len(held) > 0:
			out[held[len(held)-1]] = n
			open[name] = held[:len(held)-1]
		}
	}
}

// gtScan is where the first ">" or line feed of one ownText pass's text is,
// kept from one pastTag to the next: it is at past-1 for every place from
// from up to it, and len(s) stands for none. Each "<name " with no ">" on
// its line asked anew and read to the line's end, so a line of n of them
// was read n times over (W8-A4); with the answer kept, a pass reads each
// byte for it once. closers is closersOf the same text, read once, when the
// first tag asks: a tag that never closes no longer ends the pass, so each of
// n of them would read to the end of the text. The zero value holds no
// answer.
type gtScan struct {
	from, past int
	closers    map[int]int
}

// closer is the place of the name in the closing tag of the tag that opens at
// i, and false when it never closes.
func (g *gtScan) closer(s string, i int) (int, bool) {
	if g.closers == nil {
		g.closers = closersOf(s)
	}
	at, ok := g.closers[i]
	return at, ok
}

// next is the place of the first ">" or line feed of s at or after j, and
// len(s) when there is none.
func (g *gtScan) next(s string, j int) int {
	if j < g.from || j >= g.past {
		k := strings.IndexAny(s[j:], ">\n")
		if k < 0 {
			k = len(s) - j
		}
		g.from, g.past = j, j+k+1
	}
	return g.past - 1
}

// tagEnds reports whether a tag's name ends at k: s ends there, or a space,
// a tab, a slash or ">" follows.
func tagEnds(s string, k int) bool {
	return k >= len(s) || s[k] == '>' || s[k] == ' ' || s[k] == '\t' || s[k] == '/'
}

func isLetter(b byte) bool { return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' }

func isIdentByte(b byte) bool { return isLetter(b) || b >= '0' && b <= '9' || b == '_' }

func isNameByte(b byte) bool { return isIdentByte(b) || b == '-' || b == ':' || b == '.' }
