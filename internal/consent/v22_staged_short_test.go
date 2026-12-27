package consent

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/disclose"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
)

// staged22Short renders the short screen from the staged screen-22 inventory.
func staged22Short(t *testing.T, in ScreenInput) string {
	t.Helper()
	inv, err := disclose.StagedInventoryV22()
	if err != nil {
		t.Fatal(err)
	}
	b, err := Short(inv, in)
	if err != nil {
		t.Fatalf("Short over the staged inventory: %v", err)
	}
	return string(b)
}

// TestStaged22_TheShortScreenStaysOneTerminal (contract C6 section 2.1): with
// the staged screen-22 words, which say what PreToolUse refuses and what Stop
// asks for, the screen a yes is asked under is still one default terminal, 24
// rows of at most 80 columns, on a first install and over an older consent
// (the CHANGED SINCE line), and the staged notes paragraph takes the rows the
// screen-21 one takes. The rows are counted as TestCSH1 counts them, from the
// screen's first to its command table's last. Break: lengthen the staged
// notes paragraph past two rows and the upgrade case is 25.
func TestStaged22_TheShortScreenStaysOneTerminal(t *testing.T) {
	if disclose.StagedScopeVersion <= disclose.ScopeVersion {
		t.Skipf("screen %d is this build's: the staged words are folded", disclose.StagedScopeVersion)
	}
	on21 := record(ViaWatchTTY, disclose.ScopeVersion, steer.DisclosureVersion, RecordScopeV5)
	on21.BinaryVersion = "2.0.0"
	on9 := record(ViaWatchTTY, 9, steer.DisclosureVersion-1, RecordScopeV4)
	on9.BinaryVersion = "1.0.0"
	for name, prior := range map[string]*Record{"a first install": nil, "an upgrade from this build's screen": &on21, "an upgrade from screen 9": &on9} {
		t.Run(name, func(t *testing.T) {
			in := shortInput()
			in.Prior = prior
			screen := staged22Short(t, in)
			rows, _ := splitShort(t, screen, prior)
			if len(rows) > MaxShortLines {
				t.Errorf("the staged screen is %d rows from its first, past the ceiling of %d:\n%s", len(rows), MaxShortLines, screen)
			}
			for i, l := range strings.Split(strings.TrimSuffix(screen, "\n"), "\n") {
				if n := utf8.RuneCountInString(l); n > Width {
					t.Errorf("line %d is %d columns: %q", i+1, n, l)
				}
			}
			changed := prior != nil
			if got := strings.Contains(screen, "CHANGED SINCE"); got != changed {
				t.Errorf("the staged screen shows CHANGED SINCE: %v, want %v", got, changed)
			}
			if prior != nil {
				want := fmt.Sprintf("CHANGED SINCE YOU LAST AGREED (%s, scope %d): now scope %d.", prior.BinaryVersion, prior.ScopeVersion, disclose.StagedScopeVersion)
				if !strings.Contains(flat(screen), want) {
					t.Errorf("the staged screen does not say %q:\n%s", want, screen)
				}
			}
			if again := staged22Short(t, in); again != screen {
				t.Error("the same input rendered two different staged short screens")
			}
		})
	}

	fresh := shortInput()
	staged, shipped := staged22Short(t, fresh), renderShort(t, fresh)
	if a, b := strings.Count(staged, "\n"), strings.Count(shipped, "\n"); a != b {
		t.Errorf("the staged short screen is %d rows and this build's %d: the staged notes paragraph does not take the rows the shipped one takes\n%s", a, b, staged)
	}
	long := testInput()
	long.Prior = &on21
	for i, l := range strings.Split(staged22Short(t, long), "\n") {
		if n := utf8.RuneCountInString(l); n > Width {
			t.Errorf("with long paths, line %d is %d columns: %q", i+1, n, l)
		}
	}
}

// TestStaged22_TheScreensCarryTheStagedWords: the staged short screen carries
// each staged CiteShort paragraph verbatim, the notes one saying what is
// refused and that Stop is held once, and the staged full screen renders
// within the width and carries each of steer's staged section paragraphs. A
// staged word that the screens do not print would be a pin over words nobody
// was shown.
func TestStaged22_TheScreensCarryTheStagedWords(t *testing.T) {
	inv, err := disclose.StagedInventoryV22()
	if err != nil {
		t.Fatal(err)
	}
	short := flat(staged22Short(t, shortInput()))
	for _, want := range []string{"NOTES TO YOUR AGENT (on): ", "refuse a call", "open checks hold Stop once.", "RECORDED ON THIS MACHINE for each tool call", "NEVER STORED:"} {
		if !strings.Contains(short, want) {
			t.Errorf("the staged short screen does not say %q:\n%s", want, short)
		}
	}
	b, err := Screen(inv, testInput())
	if err != nil {
		t.Fatalf("Screen over the staged inventory: %v", err)
	}
	full := flat(string(b))
	for i, l := range strings.Split(string(b), "\n") {
		if n := utf8.RuneCountInString(l); n > Width {
			t.Errorf("the staged full screen's line %d is %d columns: %q", i+1, n, l)
		}
	}
	steers := 0
	for _, p := range inv.Paragraphs {
		switch {
		case p.Cite == disclose.CiteShort:
			if !strings.Contains(short, flat(p.Text)) {
				t.Errorf("the staged short screen does not carry %s's short paragraph: %q", p.Owner, p.Text)
			}
		case p.Owner == disclose.OwnerSteer && strings.HasPrefix(p.Cite, "screen:"):
			steers++
			if !strings.Contains(full, flat(p.Text)) {
				t.Errorf("the staged full screen does not carry steer's %s paragraph: %q", p.Cite, p.Text)
			}
		}
	}
	if steers == 0 {
		t.Fatal("premise: the staged inventory has no steer paragraph in a section")
	}
	for _, stale := range []string{"None blocks a call.", "rashomon never blocks a call"} {
		if strings.Contains(full, stale) || strings.Contains(short, stale) {
			t.Errorf("a staged screen still says %q", stale)
		}
	}
}

// TestStaged22_TheStagedUpdateBlockIsOneTerminalAtTheQuestion: the block a
// store on screen 9 is shown at screen 22, with a blank row and the question
// under it, is one terminal's rows and no more (22 + 2), each row within the
// width, as TestCSH1 holds this build's block. Short prints this build's
// table until the fold, so the staged block is read from the staged table.
func TestStaged22_TheStagedUpdateBlockIsOneTerminalAtTheQuestion(t *testing.T) {
	block := disclose.StagedUpdateLinesV22(9)
	if n := len(block) + askedUnder; n > MaxShortLines {
		t.Errorf("the staged update block, a blank row and the question are %d rows, past one terminal's %d", n, MaxShortLines)
	}
	if len(block) == 0 || block[0] != disclose.UpdateHeader || block[len(block)-1] != disclose.StagedLineEnforce22 {
		t.Fatalf("the staged block does not open with the header and close with the staged line: %q", block)
	}
	for i, l := range block {
		if n := utf8.RuneCountInString(l); n > Width {
			t.Errorf("staged update block row %d is %d columns: %q", i+1, n, l)
		}
	}
	if n := utf8.RuneCountInString(disclose.StagedLineEnforce22); n > Width {
		t.Errorf("the staged line is %d columns", n)
	}
}
