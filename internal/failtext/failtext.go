// Package failtext is the part of a failure's text a fingerprint reads. The
// hook unescapes no more than this of a payload's error (RES-6), so a key
// taken from a transcript has to be taken from the same bytes, or one failure
// has two keys. It is a package of its own because the hook may not link the
// detectors.
package failtext

import (
	"bytes"
	"unicode/utf8"
)

// Bytes is the most of a failure's text that is read.
const Bytes = 8 << 10

// Part is what is kept of each end of a longer text: two parts and the line
// break between them fit Bytes, so a window is its own window.
const Part = (Bytes - 2) / 2

// Window is all of s up to Bytes, and of a longer one its two ends. Both,
// because an error's own sentence is often last (a Python traceback) and
// Claude Code itself keeps both ends of a message too long for it, so the
// start alone would hold frames and no sentence.
func Window(s string) string {
	if len(s) <= Bytes {
		return s
	}
	i := len(s) - Part
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return Join([]byte(s[:Part+utf8.UTFMax]), []byte(s[i:]))
}

// Join is Window of a text too long to hold whole, from its ends: head is at
// least its first Part+utf8.UTFMax bytes and tail at most its last Part,
// starting on a character. The line each cut falls in is left out, so half a
// line is never fingerprinted, unless an end is all one line.
func Join(head, tail []byte) string {
	n := min(len(head), Part)
	for n > 0 && n < len(head) && !utf8.RuneStart(head[n]) {
		n--
	}
	head = head[:n]
	if i := bytes.LastIndexByte(head, '\n'); i >= 0 {
		head = head[:i]
	}
	if i := bytes.IndexByte(tail, '\n'); i >= 0 {
		tail = tail[i+1:]
	}
	return string(head) + "\n" + string(tail)
}
