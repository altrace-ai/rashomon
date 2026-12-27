package checktrail

import (
	"fmt"
	"strings"
	"testing"
)

const list = "/p/api/list.txt"

func edited(old, written string) Call {
	return Call{Tool: "Edit", File: list, Edits: []Edit{{Old: old, New: written}}, Answered: true}
}

func wrote(text string) Call {
	return Call{Tool: "Write", File: list, Edits: []Edit{{New: text, Whole: true}}, Answered: true}
}

func shell(command string) Call { return ran("", command, "") }

// inProject names a path under /p, and one a shell line spells from there.
func inProject(path string) string {
	if rest, ok := strings.CutPrefix(path, "/p/"); ok {
		return rest
	}
	if strings.HasPrefix(path, "/") {
		return ""
	}
	return path
}

// followed is Added's answer in one line: each file's lines between bars,
// with a w before a file written whole.
func followed(calls []Call) string {
	var out []string
	for _, f := range Added(calls, inProject) {
		s := f.Name + ": " + strings.Join(f.Lines, "|")
		if f.Written {
			s = "w " + s
		}
		out = append(out, s)
	}
	return strings.Join(out, "; ")
}

// TestCheckTrail_Added: the lines the calls added to a file are followed
// through each call's own input, and let go where a later call took them out
// or may have.
func TestCheckTrail_Added(t *testing.T) {
	for _, c := range []struct {
		name  string
		calls []Call
		want  string
	}{
		{"a line added after one that stays", []Call{edited("last\n", "last\nnew entry\n")}, "api/list.txt: new entry"},
		{"lines put in the place of one", []Call{edited("a\nold\nb", "a\nnew one\nnew two\nb")}, "api/list.txt: new one|new two"},
		{"the first and last of a new text are not known whole", []Call{edited("last", "last\nnew entry")}, "api/list.txt: "},
		{"nor a text within one line", []Call{edited("old words", "new words")}, "api/list.txt: "},
		{"a followed line edited within itself",
			[]Call{edited("x\n", "x\nnew entry (long)\n"), edited("entry (long)", "entry")}, "api/list.txt: new entry"},
		{"and split in two",
			[]Call{edited("x\n", "x\nnew entry\n"), edited("new entry", "new\nentry")}, "api/list.txt: new|entry"},
		{"wherever its text stands", []Call{edited("x\n", "x\na-b\nb-b\n"),
			{Tool: "Edit", File: list, Edits: []Edit{{Old: "b", New: "B", All: true}}, Answered: true}}, "api/list.txt: a-B|B-B"},
		{"a second line after the first", []Call{edited("x\n", "x\none\n"), edited("one\n", "one\ntwo\n")}, "api/list.txt: one|two"},
		{"a second line, the first spelled again", []Call{edited("x\n", "x\none\n"), edited("x\none\n", "x\none\ntwo\n")}, "api/list.txt: one|two"},
		{"a followed line taken out again", []Call{edited("x\n", "x\none\ntwo\n"), edited("x\none\ntwo\n", "x\ntwo\n")}, "api/list.txt: two"},
		{"and by an edit that ends in it", []Call{edited("x\n", "x\nnew entry\n"), edited("x\nnew", "y\nold")}, "api/list.txt: "},
		{"and by one that begins in it", []Call{edited("x\n", "x\nnew entry\n"), edited("entry\ny", "thing\nz")}, "api/list.txt: "},
		{"an edit that joins the next line lets every line go", []Call{edited("x\n", "x\nnew entry\n"), edited("y\n", "y ")}, "api/list.txt: "},
		{"an edit elsewhere leaves it", []Call{edited("x\n", "x\nnew entry\n"), edited("far\naway\n", "far\n")}, "api/list.txt: new entry"},
		{"and one that begins as it ends, and keeps that", []Call{edited("q\n", "q\nprefix x\n"), edited("x\ny\n", "x\ny\nz\n")}, "api/list.txt: prefix x|z"},
		{"a file written whole", []Call{edited("x\n", "x\nadded\n"), wrote("one\ntwo\n")}, "w api/list.txt: one|two|"},
		{"and edited after", []Call{wrote("one\ntwo\n"), edited("two", "three")}, "w api/list.txt: one|three|"},
		{"several edits of one call", []Call{{Tool: "MultiEdit", File: list, Answered: true,
			Edits: []Edit{{Old: "x\n", New: "x\none\n"}, {Old: "one", New: "two"}}}}, "api/list.txt: two"},
		{"echo after the file's end", []Call{shell("echo 'new entry' >> api/list.txt")}, "api/list.txt: new entry"},
		{"its words joined", []Call{shell("cd api && echo new  entry >>list.txt")}, "api/list.txt: new entry"},
		{"echo over the file", []Call{edited("x\n", "x\nadded\n"), shell(`echo "only this" > api/list.txt`)}, "w api/list.txt: only this"},
		{"printf of each word", []Call{shell(`printf '%s\n' 'one entry' two >> api/list.txt`)}, "api/list.txt: one entry|two"},
		{"printf of its format", []Call{shell(`printf 'one entry\ntwo\n' >> api/list.txt`)}, "api/list.txt: one entry|two"},
		{"a quoted here-document", []Call{shell("cat >> api/list.txt <<'EOF'\none $entry\ntwo > three\nEOF\ngit add -A")}, "api/list.txt: one $entry|two > three"},
		{"an unquoted one with nothing to expand", []Call{shell("cat > api/list.txt << EOF\none entry\nEOF")}, "w api/list.txt: one entry"},
		{"a line then run again", []Call{shell("echo 'new entry' >> api/list.txt && python3 scripts/check.py")}, "api/list.txt: new entry"},
		{"a file outside the project", []Call{{Tool: "Write", File: "/etc/x", Edits: []Edit{{New: "a", Whole: true}}, Answered: true}}, ""},

		// What the calls do not show is said nothing of.
		{"sed in place", []Call{edited("x\n", "x\nadded\n"), shell("sed -i '' s/a/b/ api/list.txt"), edited("y\n", "y\nlater\n")}, ""},
		{"a copy over it", []Call{edited("x\n", "x\nadded\n"), shell("cp api/list.txt.bak api/list.txt")}, ""},
		{"a program's output", []Call{shell("python3 gen.py > api/list.txt")}, ""},
		{"a variable's value", []Call{shell(`echo "$ENTRY" >> api/list.txt`)}, ""},
		{"echo with a flag", []Call{shell("echo -n 'new entry' >> api/list.txt")}, ""},
		{"echo with an escape", []Call{shell(`echo 'a\nb' >> api/list.txt`)}, ""},
		{"printf with another verb", []Call{shell(`printf '%d items\n' 3 >> api/list.txt`)}, ""},
		{"printf with no line feed at its end", []Call{shell(`printf 'no feed' >> api/list.txt`)}, ""},
		{"an unquoted here-document that expands", []Call{shell("cat >> api/list.txt <<EOF\none $entry\nEOF")}, ""},
		{"a here-document never closed", []Call{shell("cat >> api/list.txt <<'EOF'\none entry")}, ""},
		{"two redirections", []Call{shell("echo a >> api/list.txt; echo b >> api/list.txt")}, ""},
		{"a line that writes a second file", []Call{shell("echo 'new entry' > api/list.txt && cp api/list.txt api/copy.txt")}, ""},
		{"with another stream joined", []Call{shell("echo a >> api/list.txt 2>&1")}, ""},
		{"a later line holding the sign", []Call{shell("echo a >> api/list.txt\necho 'b > c'")}, ""},
		{"another stream's redirection", []Call{shell("echo a 2>> api/list.txt")}, ""},
		{"and before a word", []Call{shell("echo 2>> api/list.txt entry")}, ""},
		{"printf of a format with a verb", []Call{shell(`printf '100%% done\n' >> api/list.txt`)}, ""},
		{"a here-document that strips tabs", []Call{shell("cat >> api/list.txt <<-EOF\n\tone entry\n\tEOF")}, ""},
		{"a here-string", []Call{shell("cat >> api/list.txt <<< 'one entry'")}, ""},
		{"a redirection in quotes before it", []Call{shell("echo 'a > b' >> api/list.txt")}, ""},
		{"a shell line that failed", []Call{exited("", "echo a >> api/list.txt && false", 1, "")}, ""},
		{"a notebook's edit", []Call{{Tool: "NotebookEdit", File: list, Answered: true}}, ""},
		{"an edit whose input did not read", []Call{edited("x\n", "x\nadded\n"), {Tool: "Edit", File: list, Answered: true}}, ""},
		{"git rewriting the work tree", []Call{edited("x\n", "x\nadded\n"), shell("git checkout -- ."), {Tool: "Write", File: "/p/b.txt", Edits: []Edit{{New: "a", Whole: true}}, Answered: true}}, ""},

		{"git committing leaves it", []Call{edited("x\n", "x\nadded\n"), shell("git commit -qam x")}, "api/list.txt: added"},
		{"a failed edit wrote nothing", []Call{{Tool: "Edit", File: list, Edits: []Edit{{Old: "x\n", New: "x\nadded\n"}}, Answered: true, Failed: true}}, ""},
		{"a call with no result yet", []Call{{Tool: "Edit", File: list, Edits: []Edit{{Old: "x\n", New: "x\nadded\n"}}}}, ""},
		{"another file is not said nothing of", []Call{edited("x\n", "x\nadded\n"), shell("sed -i s/a/b/ other.txt")}, "api/list.txt: added"},
	} {
		if got := followed(c.calls); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

// TestCheckTrail_AddedBound: no more lines of a file are held than are
// compared.
func TestCheckTrail_AddedBound(t *testing.T) {
	var text strings.Builder
	for i := range maxEntries + 10 {
		fmt.Fprintf(&text, "entry number %d\n", i)
	}
	files := Added([]Call{wrote(text.String())}, inProject)
	if len(files) != 1 || len(files[0].Lines) != maxEntries {
		t.Fatalf("%d files, want one of %d lines", len(files), maxEntries)
	}
}
