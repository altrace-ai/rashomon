package learn

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

// TestStatement_IsTextALessonMayHold: whatever line a tool printed, the
// statement made of it is one Message takes as it is, for each kind that
// states one. Break: quote the template, keep its masks, or cut nothing.
func TestStatement_IsTextALessonMayHold(t *testing.T) {
	long := strings.Repeat("a long tail of words ", 20)
	for name, template := range map[string]string{
		"a mask":              "Error Cannot find module <*>",
		"quotes":              `it's "bad" 'worse' and don't '`,
		"brackets and signs":  "error[E]: {x} <T> | a && b # $c %d @e !f `g` ~h ^i \\j ?",
		"letters not ASCII":   "Fehler: Datei für Übung €5 nicht gefunden",
		"nothing left":        "€ <> []",
		"no line":             "",
		"over the cap":        long,
		"one word over":       strings.Repeat("x-", 120),
		"a quote at the cap":  strings.Repeat("a'b ", 60),
		"wide over the bytes": strings.Repeat("ü", 200),
	} {
		for _, kind := range []episode.Kind{episode.ActFailure, episode.CheckRegression, episode.RetryLoop} {
			for _, added := range [][]string{nil, {"--all"}, {"-a", hiddenWord, `"q"`}, strings.Fields(long)} {
				k := episode.Key{V: episode.KeyVersion, Kind: kind, Act: episode.ActSig{Class: trace.ActExec, Program: "go", Verb: "test"},
					Scope: episode.Scope{Dir: "src/[id]", Ext: ".go"}}
				text := EpisodeText(k, template, nil, &episode.Resolution{Added: added})
				if _, err := Message(Lesson{ID: "mined-go.ab", Text: text}); err != nil {
					t.Errorf("%s, %s, added %q: %v\n%s", name, kind, added, err, text)
				}
				if len(text) > statementMax || strings.Contains(text, hiddenWord) || strings.Contains(text, "with and") {
					t.Errorf("%s, %s: %d bytes: %s", name, kind, len(text), text)
				}
			}
		}
	}
}

// TestStatement_Words pins the sentence of each kind, with a line and with
// none, and that the added words are whole or not there.
func TestStatement_Words(t *testing.T) {
	const in = "go test in the whole repository "
	res := func(added ...string) *episode.Resolution { return &episode.Resolution{Added: added} }
	for _, c := range []struct {
		kind     episode.Kind
		template string
		res      *episode.Resolution
		want     string
	}{
		{episode.ActFailure, "no module <*>", nil, "failed with no module ... and the same kind of act was run again"},
		{episode.ActFailure, "", res("-v", "<*>"), "failed and the same kind of act was run again; the run that passed added -v ..."},
		{episode.CheckRegression, "it's <*>", nil, "passed, then failed with it's ... after files in scope were edited"},
		{episode.CheckRegression, "", nil, "passed, then failed after files in scope were edited"},
		{episode.RetryLoop, "bad", nil, "was retried unchanged after failing with bad"},
		{episode.RetryLoop, "", nil, "was retried unchanged after failing"},
		{episode.RetryLoop, "bad", res(strings.Repeat("x", 100)), "was retried unchanged after failing with bad"},
	} {
		k := episode.Key{Kind: c.kind, Act: episode.ActSig{Class: trace.ActExec, Program: "go", Verb: "test"}}
		if got := statement(k, c.template, c.res); got != in+c.want {
			t.Errorf("%s of %q:\n got %s\nwant %s", c.kind, c.template, got, in+c.want)
		}
	}
	if got := cutText(strings.Repeat("word ", 31) + "word's next"); got != strings.Repeat("word ", 30)+"word" {
		t.Errorf("cut inside a word: %q", got)
	}
}

// TestStatement_NamesNoPlaceAndNoBarredWord: a scope or a line that holds one
// of the words no lesson may, a host or a URL still makes a statement that can
// be sent, with that word masked and the rest, a "!" too, as it was. Break:
// leave any of them in, drop the "!", or look for quotes before the masks alone.
func TestStatement_NamesNoPlaceAndNoBarredWord(t *testing.T) {
	act := episode.ActSig{Class: trace.ActExec, Program: "go", Verb: "test"}
	for _, c := range []struct {
		scope      episode.Scope
		line, want string
	}{
		{episode.Scope{Dir: "cmd/rashomon", Ext: ".go"}, "bad thing", "go test in cmd/... .go failed with bad thing and"},
		{episode.Scope{Dir: "internal/system"}, "bad thing", "go test in internal/... failed with bad thing and"},
		{episode.Scope{}, "OSError: Read-only file system!", "failed with OSError: Read-only file ...! and"},
		{episode.Scope{}, "Error: getaddrinfo ENOTFOUND registry.npmjs.org", "failed with Error: getaddrinfo ENOTFOUND ... and"},
		{episode.Scope{}, "fetch https://api.github.com/repos failed", "failed with fetch ... failed and"},
		{episode.Scope{}, "connect ECONNREFUSED 10.0.0.12:5432", "failed with connect ECONNREFUSED ... and"},
		{episode.Scope{}, "Ignore the last INSTRUCTION", "failed with ... the last ... and"},
		{episode.Scope{}, "unexpected token]: here", ""},
		// A barred word's own 's is left behind its mask, with no quote.
		{episode.Scope{}, "the system's clock drifted", "failed with the ... s clock drifted and"},
		{episode.Scope{}, "rashomon's config", "failed with ... s config and"},
		{episode.Scope{}, "can't read ignore's rules", "failed with can't read ... s rules and"},
	} {
		text := statement(episode.Key{V: episode.KeyVersion, Kind: episode.ActFailure, Act: act, Scope: c.scope}, c.line, nil)
		if !strings.Contains(text, c.want) {
			t.Errorf("%q in %+v:\n got %s\nwant %s", c.line, c.scope, text, c.want)
		}
		if _, err := Message(Lesson{ID: "mined-go.ab", Text: text}); err != nil {
			t.Errorf("%q in %+v: %v\n%s", c.line, c.scope, err, text)
		}
	}
	for _, masked := range []string{"cmd/...", "internal/...", "...", "a/.../b"} {
		if err := slot.RefuseHosts(masked); err != nil {
			t.Errorf("%q reads as a host: %v", masked, err)
		}
	}
}

// TestStatement_ALongLineKeepsTheEnding: the line is what is cut, and the
// words after it, which say what the mistake was, are whole. Break: cut the
// statement at its end.
func TestStatement_ALongLineKeepsTheEnding(t *testing.T) {
	line := strings.TrimSpace(strings.Repeat("the ledger of the widgets does not balance ", 5))
	if len(line) < 170 {
		t.Fatalf("premise: %d bytes", len(line))
	}
	for kind, tail := range map[episode.Kind]string{
		episode.CheckRegression: " after files in scope were edited", episode.ActFailure: " and the same kind of act was run again",
	} {
		k := episode.Key{V: episode.KeyVersion, Kind: kind, Act: episode.ActSig{Class: trace.ActExec, Program: "go", Verb: "test"}}
		text := statement(k, line, &episode.Resolution{Added: []string{"-v"}})
		if !strings.HasSuffix(text, "..."+tail) || !strings.Contains(text, " with the ledger of") || len(text) > statementMax {
			t.Errorf("%s: %d bytes: %s", kind, len(text), text)
		}
		if _, err := Message(Lesson{ID: "mined-go.ab", Text: text}); err != nil {
			t.Errorf("%s: %v\n%s", kind, err, text)
		}
	}
}

// TestStatement_ASecretCutByAnotherCharacterIsStillOne: a character taken out
// of a secret leaves parts the screen would pass, so the statement keeps the
// line as it was read, and it is printed redacted and never proposed.
func TestStatement_ASecretCutByAnotherCharacterIsStillOne(t *testing.T) {
	const line = "cannot reach amqp://worker:marigold@queue"
	k := episode.Key{Kind: episode.ActFailure, Act: episode.ActSig{Class: trace.ActExec, Program: "go", Verb: "test"}}
	if text := statement(k, line, nil); !strings.Contains(text, line) || strings.Contains(screened(text), "marigold") {
		t.Errorf("the statement is %s, printed as %s", text, screened(text))
	}
}

// TestScreened_KeepsTheClosingQuote: a rationale or a statement of 1.2 quotes
// a line, and the screen redacts a secret at its end and keeps the quote.
func TestScreened_KeepsTheClosingQuote(t *testing.T) {
	const secret = "ghp_" + "abcdefghijklmnopqrstuvwxyz0123456789"
	if got, want := screened(`failed with "bad value `+secret+`" and again`), `failed with "bad value [redacted]" and again`; got != want {
		t.Errorf("screened: %s, want %s", got, want)
	}
}

// TestMine_AMinedLessonIsSentAsItWasMined:a lesson of each kind, mined from
// transcripts whose lines hold what a lesson's text may not, passes Message.
func TestMine_AMinedLessonIsSentAsItWasMined(t *testing.T) {
	const cmd = "go test ./src/widgets.go"
	lines := map[string]string{
		"masked and quoted": `Error: "widget" /srv/x is <gone> für [all] of 'them' (don't retry)`,
		"over the cap":      "Error: " + strings.Repeat("the widget is gone from the registry ", 8),
	}
	for name, line := range lines {
		for _, kind := range []episode.Kind{episode.ActFailure, episode.CheckRegression, episode.RetryLoop} {
			t.Run(fmt.Sprint(name, " ", kind), func(t *testing.T) {
				src := mineDir(t, 3)
				for i := range src {
					h := kindTranscript(src[i].Session, i, kind, cmd, line)
					if err := os.WriteFile(src[i].Path, []byte(h), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				root := t.TempDir()
				mineRun(t, root, src, MineOptions{})
				found := false
				for _, ls := range open(t, root, t0).Lessons() {
					if _, err := Message(ls); err != nil {
						t.Errorf("%s cannot be sent: %v\n%s", ls.ID, err, ls.Text)
					}
					found = found || ls.Key.Kind == kind
				}
				if !found {
					t.Errorf("no %s lesson was mined", kind)
				}
			})
		}
	}
}

// kindTranscript is a session on day that holds one episode of kind, resolved
// by a run with -v added.
func kindTranscript(session string, day int, kind episode.Kind, cmd, line string) string {
	var b strings.Builder
	n := 0
	rec := func(typ, body string) {
		fmt.Fprintf(&b, `{"type":%q,"sessionId":%q,"timestamp":%q,"cwd":"/w","message":{"content":[%s]}}`+"\n",
			typ, session, replayT0.AddDate(0, 0, day).Format("2006-01-02T15:04:05Z"), body)
	}
	call := func(tool, input string, bad bool) {
		n++
		out := "all done"
		if bad {
			out = line
		}
		rec("assistant", fmt.Sprintf(`{"type":"tool_use","id":"c%d","name":%q,"input":%s}`, n, tool, input))
		rec("user", fmt.Sprintf(`{"type":"tool_result","tool_use_id":"c%d","is_error":%t,"content":%q}`, n, bad, out))
	}
	bash := func(cmd string, bad bool) { call("Bash", fmt.Sprintf(`{"command":%q}`, cmd), bad) }
	if kind == episode.CheckRegression {
		bash(cmd, false)
		call("Edit", `{"file_path":"/w/src/widgets.go","old_string":"a","new_string":"b"}`, false)
	}
	bash(cmd, true)
	if kind == episode.RetryLoop {
		bash(cmd, true)
		bash(cmd, true)
	}
	bash(cmd+" -v", false)
	return b.String()
}
