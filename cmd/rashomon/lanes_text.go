package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/internal/lanes"
)

// lanesColumns is the width of `lanes`'s lines, lanesRows the most entries
// one of its lists prints.
const (
	lanesColumns = 80
	lanesRows    = 10
)

// columns is s's width on a terminal, taken high: a rune past ASCII counts
// two, so a wide one cannot push a line past its width.
func columns(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r >= utf8.RuneSelf {
			n++
		}
	}
	return n
}

// clipName is s as shown prints it, its middle replaced by "..." where it is over
// width columns: a path keeps its file name.
func clipName(s string, width int) string {
	s = shown(s)
	if columns(s) <= width {
		return s
	}
	r := []rune(s)
	head, used := 0, 0
	for head < len(r) && used+columns(string(r[head])) <= (width-3)/3 {
		used += columns(string(r[head]))
		head++
	}
	tail := len(r)
	for tail > head && used+columns(string(r[tail-1])) <= width-3 {
		tail--
		used += columns(string(r[tail]))
	}
	return string(r[:head]) + "..." + string(r[tail:])
}

// shortSession is a session id as a line names it, shown first: the id is the
// client's word.
func shortSession(id string) string {
	r := []rune(shown(id))
	return string(r[:min(len(r), 8)])
}

// lanesBuilder writes lines of at most lanesColumns.
type lanesBuilder struct{ strings.Builder }

// named writes before, the name clipped to what is left, and after.
func (b *lanesBuilder) named(before, name, after string) {
	b.WriteString(before + clipName(name, lanesColumns-columns(before)-columns(after)) + after + "\n")
}

// wrapped writes text under indent, broken at spaces; a word wider than a
// line is clipped.
func (b *lanesBuilder) wrapped(indent, text string) {
	line := ""
	for _, w := range strings.Fields(text) {
		switch {
		case line == "":
		case columns(indent)+columns(line)+1+columns(w) <= lanesColumns:
			line += " " + w
			continue
		default:
			b.named(indent, line, "")
			indent, line = "    ", ""
		}
		line = clipName(w, lanesColumns-columns(indent))
	}
	if line != "" {
		b.WriteString(indent + line + "\n")
	}
}

// ago is how long before now the time ms was.
func ago(now time.Time, ms int64) string {
	switch d := now.Sub(time.UnixMilli(ms)); {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + " min ago"
	default:
		return strconv.Itoa(int(d/time.Hour)) + " h ago"
	}
}

// lanesText is `lanes` for a person.
func lanesText(doc lanesDoc, recorded bool, now time.Time) string {
	var b lanesBuilder
	if len(doc.Lanes) == 0 {
		b.named("no live session recorded in ", doc.Worktree, "")
		if !recorded {
			b.WriteString("nothing has been recorded on this machine\n")
		}
		for _, why := range doc.OverlapsNotKnown {
			b.wrapped("  not known: ", why)
		}
		return b.String()
	}
	b.named(counted(len(doc.Lanes), "live session")+" in ", doc.Worktree, "")
	for _, l := range doc.Lanes {
		b.lane(l, now)
	}
	b.overlaps(doc, now)
	b.dependents(doc)
	return b.String()
}

// lane is one session's lines.
func (b *lanesBuilder) lane(l lanes.Lane, now time.Time) {
	fmt.Fprintf(b, "\nsession %s  last record %s\n", shortSession(l.Session), ago(now, l.LastMS))
	b.named("  worktree: ", l.Worktree, "")
	switch {
	case l.Branch != nil:
		b.named("  branch: ", *l.Branch, "")
	case l.Head != nil:
		b.named("  branch: none, HEAD detached at ", *l.Head, "")
	default:
		b.WriteString("  branch: not known\n")
	}
	fmt.Fprintf(b, "  open failing checks: %d\n", l.Failing)
	switch {
	case len(l.Files) > 0:
		fmt.Fprintf(b, "  files written: %d\n", len(l.Files))
	case l.ScopeHidden > 0:
		b.WriteString("  files written: not known at this record scope\n")
	case l.Unnamed > 0 || l.Incomplete:
		b.WriteString("  files written: not known\n")
	default:
		b.WriteString("  files written: none recorded in this repository\n")
	}
	for _, f := range l.Files[:min(len(l.Files), lanesRows)] {
		b.named("    ", f.Path, "  "+ago(now, f.LastMS))
		if f.Worktree != l.Worktree {
			b.named("      in ", f.Worktree, "")
		}
	}
	if more := len(l.Files) - lanesRows; more > 0 {
		fmt.Fprintf(b, "    and %d more (--json lists all)\n", more)
	}
	if l.ScopeHidden > 0 && len(l.Files) > 0 {
		b.wrapped("  not known: ", "paths of "+counted(l.ScopeHidden, "call")+" at this record scope")
	}
	if l.Unnamed > 0 {
		b.wrapped("  not known: ", counted(l.Unnamed, "call")+" may have written files not listed")
	}
	if l.Incomplete {
		b.wrapped("  not known: ", "some of its records are lost or unreadable")
	}
}

// overlaps is the files two sessions wrote. "none" is said only where the
// record holds every write of them.
func (b *lanesBuilder) overlaps(doc lanesDoc, now time.Time) {
	n := len(doc.Overlaps)
	switch {
	case n == 0 && !doc.OverlapsComplete:
		b.WriteString("\noverlapping files: not known\n")
	case n == 0 && len(doc.Lanes) < 2:
		b.WriteString("\noverlapping files: no other live session recorded\n")
	case n == 0:
		// The record holds no subcommand, so a git call that rewrote a file
		// cannot be told from one that only read.
		b.WriteString("\noverlapping files: none recorded\n  a file a git command rewrote is not seen\n")
	case !doc.OverlapsComplete:
		fmt.Fprintf(b, "\noverlapping files: %d, and there may be more\n", n)
	default:
		fmt.Fprintf(b, "\noverlapping files: %d\n", n)
	}
	for _, o := range doc.Overlaps[:min(n, lanesRows)] {
		b.named("  ", o.Path, "")
		fmt.Fprintf(b, "    %s: %s %s, %s %s\n", o.Where,
			shortSession(o.Write[0].Session), ago(now, o.Write[0].LastMS),
			shortSession(o.Write[1].Session), ago(now, o.Write[1].LastMS))
	}
	if more := n - lanesRows; more > 0 {
		fmt.Fprintf(b, "  and %d more (--json lists all)\n", more)
	}
	for _, why := range doc.OverlapsNotKnown {
		b.wrapped("  not known: ", why)
	}
}

// dependents is the depth-1 uses between the sessions' files. With fewer than
// two sessions that wrote a file no index was asked, so nothing is said of it.
func (b *lanesBuilder) dependents(doc lanesDoc) {
	wrote := 0
	for _, l := range doc.Lanes {
		if len(l.Files) > 0 {
			wrote++
		}
	}
	if len(doc.Lanes) < 2 || wrote < 2 && doc.DependentsComplete {
		return
	}
	n := len(doc.Dependents)
	switch {
	case n == 0 && !doc.DependentsComplete:
		b.WriteString("\ndependents (depth 1): not known\n")
	case n == 0:
		b.WriteString("\ndependents (depth 1): none as far as the index reads\n")
	case !doc.DependentsComplete:
		fmt.Fprintf(b, "\ndependents (depth 1): %d, and there may be more\n", n)
	default:
		fmt.Fprintf(b, "\ndependents (depth 1): %d\n", n)
	}
	for _, d := range doc.Dependents[:min(n, lanesRows)] {
		b.named("  ", d.UsedBy, " ("+shortSession(d.UsedBySession)+")")
		b.named("    uses what ", d.Path, " ("+shortSession(d.Session)+") declares")
	}
	if more := n - lanesRows; more > 0 {
		fmt.Fprintf(b, "  and %d more (--json lists all)\n", more)
	}
	// What the overlaps above already say is not said again.
	for _, why := range doc.DependentsNotKnown {
		if !slices.Contains(doc.OverlapsNotKnown, why) {
			b.wrapped("  not known: ", why)
		}
	}
}

// checkText is `lanes check`'s answer and its status, 0 for disjoint.
func checkText(same []string, uses []lanes.Dependency, unread []string) (string, verbStatus) {
	var b lanesBuilder
	status := statusCollide
	switch {
	case len(same) > 0:
		b.WriteString("same file\n")
	case len(uses) > 0:
		b.WriteString("dependent (depth 1)\n")
	case len(unread) > 0:
		status = statusNotKnown
		b.WriteString("not known\n")
	default:
		return "disjoint (as far as the index reads)\n", 0
	}
	for _, p := range same[:min(len(same), lanesRows)] {
		b.named("  ", p, "")
	}
	for _, d := range uses[:min(len(uses), lanesRows)] {
		b.named("  ", d.UsedBy, "")
		b.named("    uses what ", d.Declares, " declares")
	}
	if more := max(len(same)-lanesRows, 0) + max(len(uses)-lanesRows, 0); more > 0 {
		fmt.Fprintf(&b, "  and %d more\n", more)
	}
	for _, why := range unread {
		b.wrapped("  dependents not known: ", why)
	}
	return b.String(), status
}

// printLanesJSON is printJSON with every rune a terminal may act on written
// as an escape, which decodes to the same string: the encoder escapes the C0
// controls alone, and a file or branch name may hold DEL, a C1 control or a
// bidirectional override.
func printLanesJSON(stdout io.Writer, doc lanesDoc) error {
	var raw bytes.Buffer
	enc := json.NewEncoder(&raw)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	var out strings.Builder
	for _, r := range raw.String() {
		switch {
		case r < 0x7f || unicode.IsPrint(r):
			out.WriteRune(r)
		case r > 0xffff:
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&out, `\u%04x\u%04x`, hi, lo)
		default:
			fmt.Fprintf(&out, `\u%04x`, r)
		}
	}
	_, err := io.WriteString(stdout, out.String())
	return err
}
