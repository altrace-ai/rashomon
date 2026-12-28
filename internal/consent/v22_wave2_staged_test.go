package consent

import (
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/disclose"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
)

// The screens rendered from Wave 2's staged inventory
// (disclose.StagedWave2Inventory, WAVE2_LUIS_FOLD.md slice W2-6): what
// TestCSH1 holds the short screen and its update block to, held to the staged
// ones, so that the fold at Merge Step W2-6 keeps TestCSH1 green. The Trunk
// Gate removes this file with the staging.

func stagedWave2Inventory(t *testing.T) disclose.Inventory {
	t.Helper()
	inv, err := disclose.StagedWave2Inventory()
	if err != nil {
		t.Fatalf("StagedWave2Inventory: %v", err)
	}
	return inv
}

// stagedWave2Rows renders one of the two screens from inv and returns it with
// its rows, each checked against Width.
func stagedWave2Rows(t *testing.T, screen func(disclose.Inventory, ScreenInput) ([]byte, error), inv disclose.Inventory, in ScreenInput) (string, []string) {
	t.Helper()
	b, err := screen(inv, in)
	if err != nil {
		t.Fatalf("rendering the screen: %v", err)
	}
	rows := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	for i, l := range rows {
		if n := utf8.RuneCountInString(l); n > Width {
			t.Errorf("line %d is %d columns: %q", i+1, n, l)
		}
	}
	return string(b), rows
}

// TestW2S_CSH1_TheStagedShortScreenFitsOneTerminal is
// TestCSH1_TheShortScreenFitsOneTerminal over the staged inventory: 24 rows
// of at most 80 columns for a 40-character home, fresh and over an older
// scope, and within 80 columns with paths long enough to need cutting. Wave 2
// changes no short paragraph, so each staged short screen is, byte for byte,
// the one this build prints, and a yes recorded under it hashes the same
// text. Break: let a Wave 2 sentence join a short paragraph and this fails.
func TestW2S_CSH1_TheStagedShortScreenFitsOneTerminal(t *testing.T) {
	inv := stagedWave2Inventory(t)
	trunk, err := disclose.Default()
	if err != nil {
		t.Fatal(err)
	}
	older := record(ViaWatchTTY, disclose.ScopeVersion-1, steer.DisclosureVersion-1, RecordScopeV4)
	older.BinaryVersion = "1.2.0-alpha.1"
	for name, prior := range map[string]*Record{"fresh": nil, "over an older scope": &older} {
		for home, in := range map[string]ScreenInput{"a 40-character home": shortInput(), "long paths": testInput()} {
			t.Run(name+", "+home, func(t *testing.T) {
				in.Prior = prior
				screen, all := stagedWave2Rows(t, Short, inv, in)
				rows, _ := splitShort(t, screen, prior)
				if prior == nil && len(rows) != len(all) {
					t.Errorf("a fresh machine's short screen carries %d rows past its command table", len(all)-len(rows))
				}
				if home == "a 40-character home" && len(rows) > MaxShortLines {
					t.Errorf("the screen is %d rows from its first, past the ceiling of %d:\n%s", len(rows), MaxShortLines, screen)
				}
				was, err := Short(trunk, in)
				if err != nil {
					t.Fatal(err)
				}
				if string(was) != screen {
					t.Errorf("the staged short screen is not the one this build prints:\n%s\nwas\n%s", screen, was)
				}
			})
		}
	}
}

// TestW2S_CSH1_TheStagedUpdateBlockFitsUnderTheQuestion: the block a store on
// an older screen is shown once Wave 2 is folded in
// (disclose.StagedWave2UpdateLines), with a blank row and the question, fits
// one terminal, every row within 80 columns, for alpha.1's scope 4, the 1.0
// tag's 9, 19 and the scope before this build's. It takes as many rows as the
// block this build prints, so the short screen above it keeps its rows.
// Break: give the live-session index a line of its own and scopes 4 and 9 are
// 25 rows with the question.
func TestW2S_CSH1_TheStagedUpdateBlockFitsUnderTheQuestion(t *testing.T) {
	inv := stagedWave2Inventory(t)
	if MaxShortLines != 24 || Width != 80 {
		t.Fatalf("MaxShortLines is %d and Width %d; the ceiling is a default terminal's 24 rows of 80 columns", MaxShortLines, Width)
	}
	for _, onFile := range []int{4, 9, 19, 21} {
		t.Run(strconv.Itoa(onFile), func(t *testing.T) {
			block := disclose.StagedWave2UpdateLines(onFile)
			if len(block) == 0 || block[0] != disclose.UpdateHeader {
				t.Fatalf("premise: scope %d on file owes no staged update lines", onFile)
			}
			if n := len(block) + askedUnder; n > MaxShortLines {
				t.Errorf("the staged update block, a blank row and the question are %d rows, past one terminal's %d", n, MaxShortLines)
			}
			for i, l := range block {
				if n := utf8.RuneCountInString(l); n > Width {
					t.Errorf("staged update block row %d is %d columns: %q", i+1, n, l)
				}
			}
			if block[len(block)-1] != disclose.StagedWave2LineEnforce22 {
				t.Errorf("the staged block ends %q, want screen 22's line", block[len(block)-1])
			}

			prior := record(ViaWatchTTY, onFile, steer.DisclosureVersion, RecordScopeV5)
			prior.BinaryVersion = "1.2.0-alpha.1"
			in := shortInput()
			in.Prior = &prior
			screen, _ := stagedWave2Rows(t, Short, inv, in)
			rows, shown := splitShort(t, screen, &prior)
			if len(rows) > MaxShortLines {
				t.Errorf("the screen is %d rows from its first, past the ceiling of %d:\n%s", len(rows), MaxShortLines, screen)
			}
			if len(shown) != len(block) {
				t.Errorf("this build shows %d update rows at scope %d and the staged block is %d: the fold would move the screen's rows", len(shown), onFile, len(block))
			}
		})
	}
}

// TestW2S_TheStagedFullScreenCarriesWave2sWords: `rashomon consent --full`
// rendered from the staged inventory stays within 80 columns, for a
// 40-character home and for paths long enough to need cutting, fresh and over
// an older scope, and carries each of the four paragraphs Wave 2 changes word
// for word, in its section: the live-session index under what is recorded,
// the peer-edit note among the notes' examples, and brief-fit's weights and
// marks.json's modification time under lessons.
func TestW2S_TheStagedFullScreenCarriesWave2sWords(t *testing.T) {
	inv := stagedWave2Inventory(t)
	older := record(ViaWatchTTY, disclose.ScopeVersion-1, steer.DisclosureVersion, RecordScopeV5)
	older.BinaryVersion = "1.1.0"
	said := []struct {
		section int
		say     string
	}{
		{2, "At record scope v5, in live_sessions.json, up to 32 active sessions seen in the last 30 minutes"},
		{2, "read after a write to tell the agent and you when another live session of the repository edited the same file."},
		{3, "another live session of the repository that wrote the edited file in the last 30 minutes, at record scope v5;"},
		{4, "`rashomon learn brief-fit FILE` writes five weights and an intercept to .rashomon/rank.json in the repository"},
		{4, "in marks.json, up to 256 KiB, the path, size, modification time and read offset of each transcript;"},
	}
	for name, prior := range map[string]*Record{"fresh": nil, "over an older scope": &older} {
		for home, in := range map[string]ScreenInput{"a 40-character home": shortInput(), "long paths": testInput()} {
			t.Run(name+", "+home, func(t *testing.T) {
				in.Prior = prior
				screen, _ := stagedWave2Rows(t, Screen, inv, in)
				for _, s := range said {
					if !strings.Contains(flat(sectionOf(t, screen, s.section)), s.say) {
						t.Errorf("section %d of the staged full screen does not say %q", s.section, s.say)
					}
				}
				for _, p := range inv.Paragraphs {
					switch p.Cite {
					case disclose.CiteSection1, disclose.CiteSection2, disclose.CiteSection3, disclose.CiteSection4, disclose.CiteSection5:
						if !strings.Contains(flat(screen), flat(p.Text)) {
							t.Errorf("the staged full screen does not carry %s's paragraph of %s: %.80q", p.Owner, p.Cite, p.Text)
						}
					}
				}
				if got := strings.Contains(screen, "CHANGED SINCE"); got != (prior != nil) {
					t.Errorf("CHANGED SINCE on the screen: %v, with an older consent on file: %v", got, prior != nil)
				}
			})
		}
	}
}
