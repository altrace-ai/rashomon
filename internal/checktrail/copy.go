package checktrail

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The shortened-copy test's bounds: the file's line has at least minKept
// bytes, the printed line at least minRest more that are no space, and no
// more than maxEntries lines of a file and maxPrinted bytes of output are
// compared.
const (
	minKept    = 12
	minRest    = 4
	maxEntries = 2000
	maxPrinted = 128 << 10
)

// Copy is a line of a file that is part, and not the whole, of a printed
// line. It holds neither line.
type Copy struct {
	// Kept and Whole are the characters of the file's line and of the
	// printed line.
	Kept, Whole int
	// Head says the file's line is the printed line's beginning.
	Head bool
	// Call is the id of the call that printed it.
	Call string
	// Key is a keyed digest of the printed line, for telling it once.
	Key string
}

// AddedCopy is the first line of after and none of before that is the
// beginning of a line one of the calls printed: it has two words at least, no
// printed line equals it, and no line of after equals the printed line.
// before and after are a file before and after an edit, or the whole lines the
// edit is known to have replaced and written. calls are oldest first, and the
// newest that printed such a line is named.
func AddedCopy(before, after string, calls []Call, key []byte) (Copy, bool) {
	was := held(strings.Split(before, "\n"))
	lines := strings.Split(after, "\n")
	added := slices.DeleteFunc(entries(lines), func(e string) bool { return was[e] || len(strings.Fields(e)) < 2 })
	return find(added, held(lines), calls, key, false)
}

// PartOf is AddedCopy for lines the calls are known to have added to a file,
// by whatever tool: one word is enough, and the line may be any run of the
// printed line that starts and ends at a word boundary. A line that is a
// beginning comes first.
func PartOf(lines []string, calls []Call, key []byte) (Copy, bool) {
	return find(entries(lines), held(lines), calls, key, true)
}

// entries are the last maxEntries entry lines of lines.
func entries(lines []string) []string {
	var out []string
	for _, line := range lines {
		if e, ok := entry(line); ok {
			out = append(out, e)
		}
	}
	return out[max(len(out)-maxEntries, 0):]
}

// held is the lines as a file holds them and as entries: a printed line
// among them is in the file whole.
func held(lines []string) map[string]bool {
	out := make(map[string]bool, len(lines))
	for _, line := range lines {
		out[strings.TrimSpace(line)] = true
		if e, ok := entry(line); ok {
			out[e] = true
		}
	}
	return out
}

// cutMark is in the line Claude Code puts where it cut an output short
// ("... [N characters truncated] ..."). The lines beside it may be cut, and
// are no lines of the check.
const cutMark = " truncated]"

// printed is the calls' output lines, newest call first, each line between
// line feeds in text.
type printed struct {
	text  string
	lines map[string]bool
	ends  []int // text's length after each call's lines
	ids   []string
}

func gather(calls []Call) printed {
	p := printed{lines: map[string]bool{}}
	var text strings.Builder
	text.WriteByte('\n')
	for i := len(calls) - 1; i >= 0; i-- {
		var lines []string
		for line := range strings.SplitSeq(calls[i].Output, "\n") {
			if l := printedLine(line); l != "" {
				lines = append(lines, l)
			}
		}
		for j, l := range lines {
			cut := strings.Contains(l, cutMark) || j > 0 && strings.Contains(lines[j-1], cutMark) ||
				j+1 < len(lines) && strings.Contains(lines[j+1], cutMark)
			if cut || p.lines[l] || text.Len()+len(l) >= maxPrinted {
				continue
			}
			p.lines[l] = true
			text.WriteString(l)
			text.WriteByte('\n')
		}
		p.ends, p.ids = append(p.ends, text.Len()), append(p.ids, calls[i].ID)
	}
	p.text = text.String()
	return p
}

// find is the first of kept that is part of a printed line: as its beginning,
// and where anywhere is set, else as a run inside one. A beginning comes
// before a run inside. No printed line is one of whole. Each kept
// line is looked for once and each printed line holding it is read once, so
// the work is the kept lines times the printed text and no more.
func find(kept []string, whole map[string]bool, calls []Call, key []byte, anywhere bool) (Copy, bool) {
	if len(kept) == 0 {
		return Copy{}, false
	}
	p := gather(calls)
	var run Copy
	ran := false
	seen := map[string]bool{}
	for _, a := range kept {
		if len(a) < minKept || p.lines[a] || seen[a] {
			continue
		}
		seen[a] = true
		needle := "\n" + a // at a line's start alone
		if anywhere {
			needle = a
		}
		for from := 0; ; {
			i := strings.Index(p.text[from:], needle)
			if i < 0 {
				break
			}
			at := from + i + len(needle) - len(a)
			open := strings.LastIndexByte(p.text[:at], '\n') + 1
			from = at + strings.IndexByte(p.text[at:], '\n')
			o := p.text[open:from]
			if solid(o)-solid(a) < minRest || whole[o] {
				continue
			}
			switch head, inside := parts(o, a); {
			case head:
				return p.copyOf(a, o, at, true, key), true
			case inside && anywhere && !ran:
				run, ran = p.copyOf(a, o, at, false, key), true
			}
		}
	}
	return run, ran
}

// parts reports a as the beginning of the printed line o, or as a run inside
// it: each ends at a word boundary, and the run starts at one.
func parts(o, a string) (head, inside bool) {
	for from := 0; ; from++ {
		i := strings.Index(o[from:], a)
		if i < 0 {
			return false, inside
		}
		from += i
		switch {
		case !boundaryAfter(o[from+len(a):]):
		case from == 0:
			return true, false
		case boundaryBefore(o[:from]):
			inside = true
		}
	}
}

func (p printed) copyOf(a, o string, at int, head bool, key []byte) Copy {
	n, _ := slices.BinarySearch(p.ends, at+1)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(o))
	return Copy{Kept: utf8.RuneCountInString(a), Whole: utf8.RuneCountInString(o), Head: head,
		Call: p.ids[n], Key: hex.EncodeToString(mac.Sum(nil)[:16])}
}

// boundaryAfter reports a rest of a line that starts at a word boundary: at a
// space, or at a rune no word holds.
func boundaryAfter(rest string) bool {
	r, n := utf8.DecodeRuneInString(rest)
	return n == 0 || !wordRune(r)
}

// boundaryBefore is boundaryAfter for the part of a line before the run.
func boundaryBefore(lead string) bool {
	r, n := utf8.DecodeLastRuneInString(lead)
	return n == 0 || !wordRune(r)
}

// wordRune reports a rune of a word: a letter, a digit, or the '_' that joins
// the parts of one name (`test_a` is no word of `test_a_long`).
func wordRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// solid is the bytes of s that are no space.
func solid(s string) int { return len(s) - strings.Count(s, " ") - strings.Count(s, "\t") }
