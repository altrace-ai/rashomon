package disclose

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// staged22Terminal is one terminal's rows, consent.MaxShortLines, which this
// package cannot import (consent imports it); the consent package's own test
// of the staged screen holds the constant itself.
const staged22Terminal = 24

// TestStaged22_TheUpdateLineFitsAndTheBlockIsOneTerminal: screen 22 adds one
// row to the update block's table and one line to the block. The line fits 80
// columns, a store on screen 9 is shown 22 rows, which with a blank row and
// the question is one terminal's 24, and a store on screen 21 is shown the
// header and that line alone. Break: add a second line at 22, or lengthen
// this one past the width, and this fails.
func TestStaged22_TheUpdateLineFitsAndTheBlockIsOneTerminal(t *testing.T) {
	if n := utf8.RuneCountInString(StagedLineEnforce22); n > 80 {
		t.Errorf("the staged line is %d columns: %q", n, StagedLineEnforce22)
	}
	if !strings.HasPrefix(StagedLineEnforce22, "- ") {
		t.Errorf("the staged line does not open as the block's lines do: %q", StagedLineEnforce22)
	}
	from9 := StagedUpdateLinesV22(9)
	if n := len(from9) + 2; n != staged22Terminal {
		t.Errorf("a store on screen 9 is shown %d rows, a blank row and the question: %d rows, want one terminal's %d", len(from9), n, staged22Terminal)
	}
	shipped := UpdateLines(9)
	if len(from9) != len(shipped)+1 || !reflect.DeepEqual(from9[:len(shipped)], shipped) || from9[len(from9)-1] != StagedLineEnforce22 {
		t.Errorf("the staged block from screen 9 is not the shipped one and the staged line last:\n%s", strings.Join(from9, "\n"))
	}
	for i, l := range from9 {
		if n := utf8.RuneCountInString(l); n > 80 {
			t.Errorf("staged block row %d is %d columns: %q", i+1, n, l)
		}
	}
	if got, want := StagedUpdateLinesV22(ScopeVersion), []string{UpdateHeader, StagedLineEnforce22}; !reflect.DeepEqual(got, want) {
		t.Errorf("a store on screen %d is shown %q, want the header and the staged line", ScopeVersion, got)
	}
	for _, onFile := range []int{StagedScopeVersion, StagedScopeVersion + 1} {
		if got := StagedUpdateLinesV22(onFile); got != nil {
			t.Errorf("a store on screen %d is shown %q, want no block", onFile, got)
		}
	}
}

// TestStaged22_TheTableIsTheShippedOneAndOneRow: the staged table is
// UpdateEntries with one KindAct row whose first screen is 22, placed after
// the last LINE row so the rows that print nothing still follow every row
// that prints, and nothing else of the table moves.
func TestStaged22_TheTableIsTheShippedOneAndOneRow(t *testing.T) {
	want := UpdateEntry{Kind: KindAct, Key: "enforce-subagents-and-stop-22", First: 22, Class: UpdateLine, Line: StagedLineEnforce22,
		Cite: "screen 22: Ruling 2B/3A PreToolUse refusal in subagents/-p and C4 Stop hold"}
	staged, shipped := StagedUpdateEntriesV22(), UpdateEntries()
	var rest []UpdateEntry
	at, afterLine := -1, false
	keys := map[string]int{}
	for i, e := range staged {
		keys[string(e.Kind)+":"+e.Key]++
		if e.Class != UpdateLine {
			afterLine = true
		} else if afterLine {
			t.Errorf("row %d (%s) is a LINE row after a row that prints nothing", i, e.Key)
		}
		if e == want {
			at = i
			continue
		}
		if e.First >= StagedScopeVersion {
			t.Errorf("row %d (%s) has first screen %d: screen 22 adds one row", i, e.Key, e.First)
		}
		rest = append(rest, e)
	}
	if at < 0 || keys[string(want.Kind)+":"+want.Key] != 1 {
		t.Fatalf("the staged table does not hold the row %+v once", want)
	}
	if !reflect.DeepEqual(rest, shipped) {
		t.Errorf("without its row, the staged table is not UpdateEntries, in its order")
	}
	if at == 0 || staged[at-1].Class != UpdateLine || at+1 >= len(staged) || staged[at+1].Class == UpdateLine {
		t.Errorf("the staged row is at %d of %d, not after the last LINE row", at, len(staged))
	}
	if StagedUpdateEntriesV22()[0].Key = "changed"; UpdateEntries()[0].Key == "changed" || StagedUpdateEntriesV22()[0].Key == "changed" {
		t.Error("the staged table is not a copy: a caller's edit reached the table")
	}
}

// TestStaged22_TheParagraphsAreScreen21sButThree: the staged paragraphs are
// defaultParagraphs but for three of steer's, each still under its owner and
// its cite. None says any longer that no entry blocks a call or that rashomon
// never blocks one; each says what PreToolUse refuses and what Stop asks for,
// and that no call is ever put to the person to confirm. Break: leave one of
// the screen-21 sentences in, or change a fourth paragraph, and this fails.
func TestStaged22_TheParagraphsAreScreen21sButThree(t *testing.T) {
	was, now := defaultParagraphs(), StagedParagraphsV22()
	if len(was) != len(now) {
		t.Fatalf("screen 21 has %d paragraphs and the staged screen %d", len(was), len(now))
	}
	changed := map[string]string{}
	for i := range was {
		if was[i].Owner != now[i].Owner || was[i].Cite != now[i].Cite {
			t.Errorf("paragraph %d moved from %s/%s to %s/%s", i, was[i].Owner, was[i].Cite, now[i].Owner, now[i].Cite)
		}
		for _, stale := range []string{stagedSection1Was, stagedSection3Was, "never blocks"} {
			if strings.Contains(now[i].Text, stale) {
				t.Errorf("staged paragraph %d (%s, %s) still says %q", i, now[i].Owner, now[i].Cite, stale)
			}
		}
		if was[i].Text == now[i].Text {
			continue
		}
		if now[i].Owner != OwnerSteer {
			t.Errorf("paragraph %d (%s, %s) changed; screen 22 rewrites steer's alone", i, now[i].Owner, now[i].Cite)
		}
		changed[now[i].Cite] = now[i].Text
	}
	if len(changed) != stagedParagraphCount {
		t.Fatalf("screen 22 rewrote %d cites, want %d: %v", len(changed), stagedParagraphCount, changed)
	}
	for cite, wants := range map[string][]string{
		CiteSection1: {"PreToolUse refuses a call before it runs", "a trusted hard-control spec rule blocks it", "`rashomon shield on`",
			"in the main agent, in subagents and in claude -p alike", "Stop asks for one continuation turn",
			"open gates, rules, conflicts or deterministic guardrails remain unmet", "No other entry blocks a call."},
		CiteSection3: {"rashomon never asks you to confirm a call.", "A call is refused before it runs", "a trusted hard-control spec rule blocks it",
			"`rashomon shield on`", "in the main agent, in subagents and in claude -p alike", "the shield ships off, and off it refuses nothing",
			"open gates, rules, conflicts or deterministic guardrails remain unmet, the agent is asked for one continuation turn.",
			"`rashomon steer off --user` stops the notes to your agent", "one flag per call, five per prompt",
			"`rashomon detach` removes the hook entries, and the notes stop with them. rashomon never asks",
			"one continuation turn. rashomon does not write your CLAUDE.md"},
		CiteShort: {"NOTES TO YOUR AGENT (on): ", "your model provider", "the shield (off)", "refuse a call", "open checks hold Stop once."},
	} {
		for _, want := range wants {
			if !strings.Contains(changed[cite], want) {
				t.Errorf("the staged %s paragraph does not say %q:\n%s", cite, want, changed[cite])
			}
		}
	}
	if again := defaultParagraphs(); !reflect.DeepEqual(again, was) || again[0].Text != stagedSection1Was {
		t.Error("staging the paragraphs changed screen 21's")
	}
}

// TestStaged22_TheInventoryIsDefaultAtScreen22AndItsPinIsItsDigest: the staged
// inventory is Default with ScopeVersion 22 and the staged paragraphs, every
// other row as Default gives it, and the staged pin is scopeTextDigest's
// formula over it: 64 hex digits that are no earlier screen's pin, since the
// words moved.
func TestStaged22_TheInventoryIsDefaultAtScreen22AndItsPinIsItsDigest(t *testing.T) {
	if StagedScopeVersion != 22 || StagedScopeVersion < ScopeVersion {
		t.Fatalf("the staged screen is %d over this build's %d, want 22", StagedScopeVersion, ScopeVersion)
	}
	base, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	inv, err := StagedInventoryV22()
	if err != nil {
		t.Fatal(err)
	}
	if inv.ScopeVersion != StagedScopeVersion || !reflect.DeepEqual(inv.Paragraphs, StagedParagraphsV22()) {
		t.Errorf("the staged inventory is at screen %d, or its paragraphs are not the staged ones", inv.ScopeVersion)
	}
	same := inv
	same.ScopeVersion, same.Paragraphs = base.ScopeVersion, base.Paragraphs
	if !reflect.DeepEqual(same, base) {
		t.Error("the staged inventory differs from Default in more than its ScopeVersion and its paragraphs")
	}

	var b strings.Builder
	for _, p := range inv.Paragraphs {
		b.WriteString(p.Owner + "\x1f" + p.Cite + "\x1f" + p.Text + "\x1e")
	}
	b.WriteString("\x1d")
	for _, u := range inv.Units {
		b.WriteString(u.Owner + "\x1f" + u.Unit + "\x1f" + u.Cite + "\x1f" + u.Text + "\x1e")
	}
	sum := sha256.Sum256([]byte(b.String()))
	pin, err := StagedScopeTextPinV22()
	if err != nil {
		t.Fatal(err)
	}
	if want := hex.EncodeToString(sum[:]); pin != want || len(pin) != 64 {
		t.Errorf("the staged pin is %q, want the digest of the staged words %q", pin, want)
	}
	if again, _ := StagedScopeTextPinV22(); again != pin {
		t.Errorf("the staged pin is %q and then %q", pin, again)
	}
	for v, old := range scopeTextPins {
		if old == pin {
			t.Errorf("the staged pin is screen %d's: the staged words are that screen's", v)
		}
	}
	if pin == scopeTextDigest(t) {
		t.Error("the staged pin is this build's digest: no word of the screen moved")
	}
}

// TestStaged22_ThePluginDescriptionIsTheShippedOnePlusOneSentence: the staged
// description is PluginDescription with one sentence after the one on the
// notes, on what PreToolUse refuses and what Stop asks for, so it holds each
// thing the shipped one is held to (TestPC1c, TestPC1e, TestPW1b,
// TestSC1 and the never-stored words): it says nothing of Agent SDK programs
// or of a repository "you indexed", and ends with the README section. Break:
// reword the shipped description and not the staged one, and this fails.
func TestStaged22_ThePluginDescriptionIsTheShippedOnePlusOneSentence(t *testing.T) {
	if PluginDescription != StagedPluginDescriptionV22 {
		t.Errorf("PluginDescription differs from StagedPluginDescriptionV22:\n got %q\nwant %q", PluginDescription, StagedPluginDescriptionV22)
	}
	for _, w := range []string{
		"in every project", "never its text", "the project's root and the transcript path", "model provider", "Never stores", "/plugin",
		"pgraph", ".pgraph/", "in the background", "go.mod", ".rashomon", m2SpecNever,
		"what each edit of a file in a language its index reads declares",
		"PreToolUse refuses a call before it runs", "a trusted hard-control spec rule blocks it", "rashomon shield on (the shield ships off)",
		"in the main agent, in subagents and in claude -p alike",
		"Stop asks for one continuation turn when open gates, rules, conflicts or deterministic guardrails remain unmet",
	} {
		if !strings.Contains(StagedPluginDescriptionV22, w) {
			t.Errorf("the staged description does not say %q", w)
		}
	}
	for _, w := range []string{"Agent SDK", "you indexed", "Write, Edit", "after each edit", "never blocks"} {
		if strings.Contains(strings.ToLower(StagedPluginDescriptionV22), strings.ToLower(w)) {
			t.Errorf("the staged description says %q", w)
		}
	}
	const full = "https://github.com/altrace-ai/rashomon#what-it-records-and-what-it-never-stores"
	if !strings.HasSuffix(StagedPluginDescriptionV22, full) || strings.Count(StagedPluginDescriptionV22, "https://") != 1 {
		t.Errorf("the staged description does not end with the README section %s, its one link", full)
	}
}
