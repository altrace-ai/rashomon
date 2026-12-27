package checktrail

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/internal/shape"
)

// The lines the calls added to a file, read from the calls' own inputs: an
// Edit's two texts, a Write's content, and the words of a shell line that
// show what it writes. No file is opened. A line is followed only where a
// call shows it whole, and let go wherever a later call may have changed it,
// so what is left was put there and, as far as the calls show, is there
// still. What they cannot show stays unknown: a script that writes a file it
// does not name, and a `>>` onto a last line that had no line feed.

// File is one file the calls wrote, by its name in the project.
type File struct {
	Name string
	// Lines are the whole lines the calls put in it that no later call took
	// out, as they were written.
	Lines []string
	// Written says a call wrote the file whole, so a line of Lines may have
	// been in it before.
	Written bool
	// dark says a call wrote it and did not show what: nothing is said of it.
	dark bool
}

// Added is the files the answered calls wrote, in the order first written,
// without those a call wrote unseen: a shell line that names the file and
// does not show its text (sed -i, cp, a redirected program), a failed shell
// line that names it, a notebook's edit and an input too long to read. After
// a git command that rewrites the work tree it is none at all. name gives a
// path as a call spells it its name in the project, "" for one outside.
func Added(calls []Call, name func(path string) string) []File {
	var files []*File
	at := func(path string) *File {
		n := name(path)
		if n == "" {
			return &File{}
		}
		i := slices.IndexFunc(files, func(f *File) bool { return f.Name == n })
		if i < 0 {
			i, files = len(files), append(files, &File{Name: n})
		}
		return files[i]
	}
	for _, c := range calls {
		switch {
		case !c.Answered:
		case c.Tool == "Bash":
			if does(c.Command, actRewrite) {
				return nil
			}
			targets, text, over, shown := shellWrite(c.Command)
			for _, t := range targets {
				if f := at(t); shown && !c.Failed {
					f.put(Edit{New: text, Whole: over})
				} else {
					f.dark = true
				}
			}
		case c.Failed || c.File == "":
		case c.Tool == "Edit" || c.Tool == "MultiEdit" || c.Tool == "Write":
			f := at(c.File)
			f.dark = f.dark || c.Edits == nil
			for _, e := range c.Edits {
				f.put(e)
			}
		case c.Tool == "NotebookEdit":
			at(c.File).dark = true
		}
	}
	var out []File
	for _, f := range files {
		if !f.dark {
			f.Lines = f.Lines[max(len(f.Lines)-maxEntries, 0):]
			out = append(out, *f)
		}
	}
	return out
}

// put takes one edit of the file. A whole text is the file's lines; a text
// added at its end (an empty Old that is not Whole) is lines after them.
func (f *File) put(e Edit) {
	old, put := strings.Split(e.Old, "\n"), strings.Split(e.New, "\n")
	switch {
	case e.Whole:
		f.Lines, f.Written = put, true
	case e.Old == "":
		f.Lines = append(f.Lines, put...)
	case len(old) == 1:
		f.within(e)
	default:
		f.across(old, put)
	}
}

// within takes an edit inside one line. An Edit's old text is the only one in
// the file, so a followed line holding it is the line edited, and what the
// edit makes of it is whole lines. In any other line the edit writes whole
// only the lines between its first and its last.
func (f *File) within(e Edit) {
	n := 1
	if e.All {
		n = -1
	}
	var out []string
	hit := false
	for _, line := range f.Lines {
		if strings.Contains(line, e.Old) && (e.All || !hit) {
			out, hit = append(out, strings.Split(strings.Replace(line, e.Old, e.New, n), "\n")...), true
		} else {
			out = append(out, line)
		}
	}
	if !hit {
		out = append(out, inner(strings.Split(e.New, "\n"))...)
	}
	f.Lines = out
}

// across takes an edit of several lines, old by put. A followed line it may
// have taken out or changed is let go: a line of old, one ending as old
// begins and one beginning as old ends, where the edit changes that end. The
// lines of put between its first and last are whole and are in the file now.
func (f *File) across(old, put []string) {
	last := len(old) - 1
	head := len(put) == 1 || put[0] != old[0]
	tail := len(put) == 1 || put[len(put)-1] != old[last]
	gone, was, stays := map[string]bool{}, map[string]bool{old[0]: true, old[last]: true}, map[string]bool{}
	for _, line := range old[1:last] {
		gone[line], was[line] = true, true
	}
	for _, line := range inner(put) {
		stays[line] = true
	}
	f.Lines = slices.DeleteFunc(f.Lines, func(line string) bool {
		touched := gone[line] || head && strings.HasSuffix(line, old[0]) || tail && strings.HasPrefix(line, old[last])
		return touched && !stays[line]
	})
	for _, line := range inner(put) {
		if !was[line] {
			f.Lines = append(f.Lines, line)
		}
	}
}

// inner is the lines of a text between its first and its last, which are
// whole lines of the file whatever stands around the text.
func inner(lines []string) []string { return lines[min(1, len(lines)):max(len(lines)-1, 1)] }

// shellWrite is the files a shell line names as written and, where the line
// has one redirection that its words show the text of, that text: echo's
// words, printf's of a plain format, or a here-document fed to cat.
// over says the redirection writes the file over (>), not after its end (>>).
// It reads the words alone, and shows nothing where the shell would expand
// one of them.
func shellWrite(line string) (targets []string, text string, over, shown bool) {
	targets, _ = written(line)
	at := strings.IndexByte(line, '>')
	if len(targets) != 1 || at < 0 {
		return targets, "", false, false
	}
	own, rest, _ := strings.Cut(line[at:], "\n")
	over = !strings.HasPrefix(own, ">>")
	before, read := shape.Commands(line[:at])
	all, whole := shape.Commands(line)
	if !read || !whole || len(before) == 0 || len(before) > len(all) || strings.Contains(strings.TrimLeft(own, ">"), ">") {
		return targets, "", false, false
	}
	// The command the redirection stands after; an fd before it (2>) would
	// be a word of the line read up to it and of no command.
	c := all[len(before)-1]
	if n := len(before[len(before)-1].Words); n > len(c.Words) || !slices.Equal(before[len(before)-1].Words, c.Words[:n]) || slices.Contains(c.Expands, true) {
		return targets, "", false, false
	}
	args := c.Words[1:]
	switch {
	case c.Heredoc && c.Words[0] == "cat" && len(args) == 0:
		text, shown = hereText(own, rest)
	case strings.Contains(rest, ">") || strings.Contains(strings.Join(args, ""), `\`) && c.Words[0] != "printf":
	case c.Words[0] == "echo" && len(args) > 0 && !strings.HasPrefix(args[0], "-"):
		text, shown = strings.Join(args, " "), true
	case c.Words[0] == "printf" && len(args) > 1 && args[0] == `%s\n`:
		text, shown = strings.Join(args[1:], "\n"), true
	case c.Words[0] == "printf" && len(args) == 1 && strings.HasSuffix(args[0], `\n`) && !strings.ContainsAny(strings.ReplaceAll(args[0], `\n`, ""), `%\`):
		text, shown = strings.ReplaceAll(strings.TrimSuffix(args[0], `\n`), `\n`, "\n"), true
	}
	return targets, text, over, shown
}

// written is the files a shell line names as written, and whether it names
// every write it may make (shape.WrittenPaths).
func written(line string) (targets []string, complete bool) {
	in, err := json.Marshal(map[string]string{"command": line})
	if err != nil {
		return nil, false
	}
	return shape.WrittenPaths("Bash", in)
}

// hereText is the body of the here-document own opens, read from rest, the
// lines after it, where the shell expands nothing in it: its delimiter is
// quoted, or it holds nothing to expand. A delimiter the shell reads another
// way (`<<-`, a here-string) closes no body here, and none is read.
func hereText(own, rest string) (string, bool) {
	_, word, _ := strings.Cut(own, "<<")
	end, _, _ := strings.Cut(strings.TrimLeft(word, " \t"), " ")
	quoted := len(end) > 2 && strings.ContainsAny(end[:1], `'"`) && end[len(end)-1] == end[0]
	if quoted {
		end = end[1 : len(end)-1]
	}
	body, _, closed := strings.Cut("\n"+rest+"\n", "\n"+end+"\n")
	return strings.TrimPrefix(body, "\n"), end != "" && closed && (quoted || !strings.ContainsAny(body, "$`\\"))
}
