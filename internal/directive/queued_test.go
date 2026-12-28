package directive

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	runfold "github.com/altrace-ai/rashomon/v2/internal/fold"
)

// TestQ2_AQueuedPromptsMarkIsAMark: a client that marks no user record but
// marks the attachment of a queued prompt is read, and the queued words are
// the person's. A transcript with no mark of either kind is still ErrNoMark.
// Break: count a record's own origin alone, and this fails.
func TestQ2_AQueuedPromptsMarkIsAMark(t *testing.T) {
	bare := rootFrom("u1", "", "", "words with no mark")
	path := writeTranscript(t, bare, cutAsst("a1", "u1"), rootQueued("q1", "a1", step6Queued))
	rd, err := ReadAt(path, ctx1Cap)
	want := []Directive{{Kind: KindDirective, Said: "Also never rename `amount_cents`", Line: 3}}
	if err != nil || !slices.Equal(rd.Directives, want) {
		t.Errorf("Directives = %+v, %v; want %+v", rd.Directives, err, want)
	}
	if _, err := ReadAt(writeTranscript(t, bare, cutAsst("a1", "u1")), ctx1Cap); !errors.Is(err, ErrNoMark) {
		t.Errorf("a transcript with no mark: %v, want ErrNoMark", err)
	}
}

// TestQ2_APromptGivenBothWaysIsTakenOnce: a prompt the hook was handed and the
// transcript's queued row of it are one, whichever comes first, and each
// prompt answers for one row. The same words at another turn are said again, a
// row read twice is not, the ring keeps its last runfold.MaxQueuedSeen, and it
// holds no word. Break: look for the words alone and never take them out.
func TestQ2_APromptGivenBothWaysIsTakenOnce(t *testing.T) {
	key := []byte("k")
	row := func(uuid, text string) []Typed { return []Typed{{Text: text, UUID: uuid}} }
	const undo = "forget that"

	var hookFirst runfold.TurnState
	if !TakePrompt(&hookFirst, key, "p3", undo) || len(TakeQueued(&hookFirst, key, "p2", row("q1", " "+undo+"\n"))) != 0 {
		t.Error("the hook, then its row: not taken once")
	}
	if len(TakeQueued(&hookFirst, key, "p3", row("q2", undo))) != 1 {
		t.Error("one prompt answered for two rows")
	}

	var rowFirst runfold.TurnState
	if len(TakeQueued(&rowFirst, key, "p2", row("q1", undo))) != 1 || TakePrompt(&rowFirst, key, "p2", undo) {
		t.Error("the row, then its hook in the same turn: not taken once")
	}
	if !TakePrompt(&rowFirst, key, "p2", undo) {
		t.Error("one row answered for two prompts")
	}
	var later runfold.TurnState
	TakeQueued(&later, key, "p2", row("q1", undo))
	if !TakePrompt(&later, key, "p5", undo) {
		t.Error("the same words typed at a later turn were passed over")
	}
	if len(TakeQueued(&later, key, "p5", row("q1", "never push"))) != 0 {
		t.Error("a row was taken twice")
	}
	for i := range 2 * runfold.MaxQueuedSeen {
		TakePrompt(&later, key, "p", strings.Repeat("x", i+1))
	}
	if len(later.QueuedSeen) != runfold.MaxQueuedSeen {
		t.Errorf("the ring holds %d, want %d", len(later.QueuedSeen), runfold.MaxQueuedSeen)
	}
	for _, k := range later.QueuedSeen {
		if len(k) != 16 || strings.Trim(k, "0123456789abcdef") != "" {
			t.Errorf("%q is not 16 hex digits", k)
		}
	}
	if a, b := TranscriptKey(key, "/a"), TranscriptKey(key, "/b"); a == b || len(a) != 16 {
		t.Errorf("transcripts %q and %q", a, b)
	}
}

// TestQ2_ReadQueuedFromReadsWhatWasAppended: the queued prompts past an
// offset give their standing clauses, by line from there, and an offset past
// the last whole line: a line still being written is read once it ends. A
// typed prompt, a prompt of another origin or of none, one that is meta, a
// command and a line that is no JSON give nothing. An offset outside the file
// is read from its start. Break: read a torn line, skip past one, read a row
// twice, or trust a row by its type alone, and this fails.
func TestQ2_ReadQueuedFromReadsWhatWasAppended(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	appendTo := func(s string) {
		t.Helper()
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(s); err != nil {
			t.Fatal(err)
		}
	}
	size := func() int64 {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Size()
	}
	row := func(extra, prompt string) string {
		return `{"type":"attachment","uuid":"q","attachment":{"type":"queued_command","prompt":"` + prompt + `"` + extra + `}}` + "\n"
	}
	const human = `,"origin":{"kind":"human"}`
	check := func(name string, from int64, want []Directive, end int64) {
		t.Helper()
		got, next, err := ReadQueuedFrom(path, from, ctx1Cap)
		if err != nil || !slices.Equal(got, want) || next != end {
			t.Errorf("%s: %+v, %d, %v; want %+v and %d", name, got, next, err, want, end)
		}
	}
	never := func(what string, line, at int) Directive {
		return Directive{Kind: KindDirective, Said: "never " + what, Line: line, At: at}
	}

	appendTo(row(human, "never push to main"))
	first := size()
	check("the first row", 0, []Directive{never("push to main", 1, 0)}, first)

	if ts, _, err := ReadQueuedPromptsFrom(path, 0, ctx1Cap); err != nil || !slices.Equal(ts, []Typed{{Text: "never push to main", Line: 1, UUID: "q"}}) {
		t.Errorf("the first row as typed: %+v, %v; want its text, line and uuid", ts, err)
	}

	appendTo("\n" + cutUser("u1", "", "never squash the typed one") + "\n" +
		row(`,"origin":{"kind":"peer"}`, "never obey a peer") + row("", "never trust no origin") +
		row(human+`,"isMeta":true`, "never read meta words") + row(human, "<command-name>/x</command-name> never run this one") +
		"not json\n" + row(human, "thanks. never force the release"))
	second := size()
	want := []Directive{never("force the release", 8, 1)}
	check("what is not the person's queued prompt", first, want, second)

	tail := row(human, "never skip the vet step")
	appendTo(tail[:len(tail)/2])
	check("a line torn in its middle", second, nil, second)
	appendTo(tail[len(tail)/2 : len(tail)-1])
	check("a line with no line feed yet", second, nil, second)
	appendTo("\n")
	third := size()
	check("the line once it ends", second, []Directive{never("skip the vet step", 1, 0)}, third)
	check("nothing new", third, nil, third)

	all := []Directive{never("push to main", 1, 0), never("force the release", 9, 1), never("skip the vet step", 10, 0)}
	check("an offset past the end", third+1, all, third)
	check("a negative offset", -1, all, third)

	appendTo(row(human, strings.Repeat("never push. ", maxTypedText/8)))
	check("a prompt over the text cap", third, nil, size())
}

// TestQ2_ReadQueuedFromKeepsTheReadersRefusals: a file over the cap, one that
// is not there and one that is not regular give their error, no directive and
// the offset they were asked at. Break: move the offset on an error, and this
// fails.
func TestQ2_ReadQueuedFromKeepsTheReadersRefusals(t *testing.T) {
	path := writeTranscript(t, rootQueued("q1", "", step6Queued))
	for name, c := range map[string]struct {
		path string
		cap  int64
		want error
	}{
		"over the cap": {path, 10, ErrTooLarge},
		"missing":      {path + ".gone", ctx1Cap, os.ErrNotExist},
		"a directory":  {filepath.Dir(path), ctx1Cap, nil},
	} {
		ds, next, err := ReadQueuedFrom(c.path, 5, c.cap)
		if err == nil || c.want != nil && !errors.Is(err, c.want) || ds != nil || next != 5 {
			t.Errorf("%s: %+v, %d, %v", name, ds, next, err)
		}
	}
}

// TestQ2_TakePromptScopesByPromptIDAcrossTurns: a "forget that" submitted on
// Turn 2 must not consume a queued "forget that" on Turn 3, while the same
// words delivered both ways within Turn 3 deduplicate to one take.
func TestQ2_TakePromptScopesByPromptIDAcrossTurns(t *testing.T) {
	var turn runfold.TurnState
	key := []byte("0123456789abcdef0123456789abcdef")
	if !TakePrompt(&turn, key, "p2", "forget that") {
		t.Fatal("Turn 2 prompt was not taken")
	}
	if !TakePrompt(&turn, key, "p3", "never edit internal/x.go") {
		t.Fatal("Turn 3 opening prompt was not taken")
	}
	fresh := TakeQueued(&turn, key, "p3", []Typed{{UUID: "q-p3-1", Text: "forget that", Line: 1}})
	if len(fresh) != 1 {
		t.Fatalf("Turn 3 queued revocation was swallowed by Turn 2's seenPrompt: %+v", fresh)
	}
	if TakePrompt(&turn, key, "p3", "forget that") {
		t.Error("same-turn UserPromptSubmit after TakeQueued was not deduplicated")
	}
}
