package disclose_test

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/v2/internal/disclose"
	"github.com/altrace-ai/rashomon/v2/internal/learn"
	"github.com/altrace-ai/rashomon/v2/internal/purge"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The tests of Wave 2's staged disclosure (v22_wave2_staged.go). Each holds
// the staged inventory, table and pins to what the trunk's own tests hold
// Default, UpdateEntries and their pins to, so that the fold at Merge Step
// W2-6 is a copy: TestScopeText_PinnedToItsVersion, TestUPD1 to TestUPD5,
// TestLearn21, TestLRN17k, TestTRU_PF1b and TestCW1 pass on the folded tree
// because their staged twins pass here, and TestPC1e once README.md's quote
// of the STORED paragraph takes the sentence TestW2S10 holds. The Trunk Gate
// removes this file with the staging.

// The pins scopepin_test.go and updateblock_test.go hold for screen 22 at
// this lane's base (28bb27fd). The staged pins replace them at the fold; here
// they show that this file's two digests are the trunk's, by giving the
// trunk's pins over the trunk's own words.
const (
	baseScopeTextPin22   = "34dfd15d161bad225517d0deb4f8068b87ae244e3787521c7f498b0ec4f881d2"
	baseUpdateBlockPin22 = "a73649236c97edee3b3c6c00fa11e7fd9f1e7e4954561c195634c694e881d0ec"
)

// The two inventory keys Wave 2 adds, as the walk writes them.
const (
	stagedIndexKey = "file:/live_sessions.json"
	stagedTempKey  = "file:/.live_sessions.json.rashomon-*"
)

func stagedInventory(t *testing.T) disclose.Inventory {
	t.Helper()
	inv, err := disclose.StagedWave2Inventory()
	if err != nil {
		t.Fatalf("StagedWave2Inventory: %v", err)
	}
	return inv
}

func trunkInventory(t *testing.T) disclose.Inventory {
	t.Helper()
	inv, err := disclose.Default()
	if err != nil {
		t.Fatalf("Default: %v", err)
	}
	return inv
}

// stagedScopeDigest is scopepin_test.go's scopeTextDigest over inv: the
// sha256 of every screen paragraph and unit paragraph, in order, each field
// kept apart by a separator no text holds.
func stagedScopeDigest(inv disclose.Inventory) string {
	var b strings.Builder
	for _, p := range inv.Paragraphs {
		b.WriteString(p.Owner + "\x1f" + p.Cite + "\x1f" + p.Text + "\x1e")
	}
	b.WriteString("\x1d")
	for _, u := range inv.Units {
		b.WriteString(u.Owner + "\x1f" + u.Unit + "\x1f" + u.Cite + "\x1f" + u.Text + "\x1e")
	}
	s := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(s[:])
}

// stagedBlockDigest is TestUPD1's digest: the SHA-256 of a block's lines
// joined by newlines.
func stagedBlockDigest(lines []string) string {
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// stagedParagraph returns the text of the one paragraph of owner and cite
// that opens with prefix.
func stagedParagraph(t *testing.T, inv disclose.Inventory, owner, cite, prefix string) string {
	t.Helper()
	var found []string
	for _, p := range inv.Paragraphs {
		if p.Owner == owner && p.Cite == cite && strings.HasPrefix(p.Text, prefix) {
			found = append(found, p.Text)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d paragraphs of %s in %s open %q, want 1", len(found), owner, cite, prefix)
	}
	return found[0]
}

// stagedRow returns the one file row at base and pattern.
func stagedRow(t *testing.T, inv disclose.Inventory, base, pattern string) disclose.FileRule {
	t.Helper()
	var found []disclose.FileRule
	for _, r := range inv.Files {
		if r.Base == base && r.Pattern == pattern {
			found = append(found, r)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d inventory rows at %s/%s, want 1", len(found), base, pattern)
	}
	return found[0]
}

// TestW2S1_TheStagedPinsAreTheStagedWords: StagedWave2ScopeTextPin22 is the
// digest TestScopeText_PinnedToItsVersion computes once the staged paragraphs
// are Default's, and StagedWave2UpdateBlockPin22 the one TestUPD1 computes
// once the staged table is updateEntries. The same two functions give the
// trunk's pins over the trunk's words, and the staged words move both. Break:
// change a staged word, or a line of the staged block, and a pin fails here.
func TestW2S1_TheStagedPinsAreTheStagedWords(t *testing.T) {
	if got := stagedScopeDigest(trunkInventory(t)); got != baseScopeTextPin22 {
		t.Fatalf("premise: this file's digest of Default's words is %s, scopeTextPins[22] at the base is %s", got, baseScopeTextPin22)
	}
	if got := stagedBlockDigest(disclose.UpdateLines(9)); got != baseUpdateBlockPin22 {
		t.Fatalf("premise: this file's digest of UpdateLines(9) is %s, updateBlockPins[22] at the base is %s", got, baseUpdateBlockPin22)
	}
	if got := stagedScopeDigest(stagedInventory(t)); got != disclose.StagedWave2ScopeTextPin22 {
		t.Errorf("the staged screen's words digest to %s, StagedWave2ScopeTextPin22 is %s", got, disclose.StagedWave2ScopeTextPin22)
	}
	if got := stagedBlockDigest(disclose.StagedWave2UpdateLines(9)); got != disclose.StagedWave2UpdateBlockPin22 {
		t.Errorf("the staged block a store on screen 9 is shown hashes to %s, StagedWave2UpdateBlockPin22 is %s", got, disclose.StagedWave2UpdateBlockPin22)
	}
	for name, pin := range map[string][2]string{
		"StagedWave2ScopeTextPin22":   {disclose.StagedWave2ScopeTextPin22, baseScopeTextPin22},
		"StagedWave2UpdateBlockPin22": {disclose.StagedWave2UpdateBlockPin22, baseUpdateBlockPin22},
	} {
		if len(pin[0]) != 64 || strings.Trim(pin[0], "0123456789abcdef") != "" {
			t.Errorf("%s = %q is not 64 lower-case hex digits", name, pin[0])
		}
		if pin[0] == pin[1] {
			t.Errorf("%s is the base's pin %s: Wave 2's words did not move it", name, pin[1])
		}
	}
}

// TestW2S2_EachStagedLineFits80ColumnsAndPrintsOnce is TestUPD2 over the
// staged block, and holds its length: a store on screen 4 or 9 is shown 22
// rows, as now, because the live-session index shares screen 22's line. At
// every screen the staged block is the trunk's with that one line reworded,
// and a store on this build's screen or above it is shown none.
func TestW2S2_EachStagedLineFits80ColumnsAndPrintsOnce(t *testing.T) {
	block := disclose.StagedWave2UpdateLines(0)
	if len(block) == 0 || block[0] != disclose.UpdateHeader {
		t.Fatalf("StagedWave2UpdateLines(0) does not open with the header:\n%s", strings.Join(block, "\n"))
	}
	seen := map[string]bool{}
	for _, l := range block {
		if n := utf8.RuneCountInString(l); n > 80 {
			t.Errorf("%d columns, over 80: %q", n, l)
		}
		if seen[l] {
			t.Errorf("printed twice: %q", l)
		}
		seen[l] = true
	}
	if n := utf8.RuneCountInString(disclose.StagedWave2LineEnforce22); n > 80 || !seen[disclose.StagedWave2LineEnforce22] {
		t.Errorf("StagedWave2LineEnforce22 is %d columns and in the block %v; want at most 80 and true", n, seen[disclose.StagedWave2LineEnforce22])
	}
	for _, onFile := range []int{4, 9} {
		if n := len(disclose.StagedWave2UpdateLines(onFile)); n != 22 {
			t.Errorf("a store on screen %d is shown %d rows, want 22", onFile, n)
		}
	}

	var was string
	for _, e := range disclose.UpdateEntries() {
		if e.Kind == disclose.KindAct && e.Key == "enforce-subagents-and-stop-22" {
			was = e.Line
		}
	}
	if was == "" || was == disclose.StagedWave2LineEnforce22 {
		t.Fatalf("premise: the trunk's line for screen 22 is %q", was)
	}
	for onFile := 0; onFile <= disclose.ScopeVersion+1; onFile++ {
		want := disclose.UpdateLines(onFile)
		for i, l := range want {
			if l == was {
				want[i] = disclose.StagedWave2LineEnforce22
			}
		}
		got := disclose.StagedWave2UpdateLines(onFile)
		if !slices.Equal(got, want) {
			t.Errorf("a store on screen %d is shown\n%s\nwant the trunk's block with screen 22's line reworded\n%s", onFile, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		if slices.Contains(got, was) {
			t.Errorf("a store on screen %d is still shown the line Wave 2 replaces: %q", onFile, was)
		}
		if onFile >= disclose.ScopeVersion && got != nil {
			t.Errorf("a store on screen %d is shown a block:\n%s", onFile, strings.Join(got, "\n"))
		}
	}
	if got, want := disclose.StagedWave2UpdateLines(21), []string{disclose.UpdateHeader, disclose.StagedWave2LineEnforce22}; !slices.Equal(got, want) {
		t.Errorf("a store on screen 21 is shown %q, want screen 22's line", got)
	}
}

// TestW2S3_TheStagedTableIsWellFormed is TestUPD3 over the staged table, and
// holds what Wave 2 does to it: screen 22's entry carries the staged line,
// the live-session index's entry follows it with the same line, the index's
// temporary file is the last entry, an OWN STATE one, and every other entry
// is the trunk's, in the trunk's order, with the LINE entries still first.
func TestW2S3_TheStagedTableIsWellFormed(t *testing.T) {
	classes := []disclose.UpdateClass{disclose.UpdateLine, disclose.UpdateCovered, disclose.UpdateOwnState}
	kinds := []disclose.UpdateKind{disclose.KindFile, disclose.KindHook, disclose.KindSettings, disclose.KindOutput,
		disclose.KindSwitch, disclose.KindEnv, disclose.KindField, disclose.KindAct}
	staged := disclose.StagedWave2UpdateEntries()
	keys := map[string]bool{}
	pastLines := false
	for _, e := range staged {
		id := string(e.Kind) + ":" + e.Key
		switch {
		case !slices.Contains(kinds, e.Kind):
			t.Errorf("%s: kind %q is not one of %v", id, e.Kind, kinds)
		case !slices.Contains(classes, e.Class):
			t.Errorf("%s: class %q is not one of %v", id, e.Class, classes)
		case e.Key == "":
			t.Errorf("an entry of kind %s has no key", e.Kind)
		case keys[id]:
			t.Errorf("%s: entered twice", id)
		case e.First <= 9 || e.First > disclose.ScopeVersion:
			t.Errorf("%s: first screen %d is not in 10..%d", id, e.First, disclose.ScopeVersion)
		case e.Class == disclose.UpdateLine && !strings.HasPrefix(e.Line, "- "):
			t.Errorf("%s: a LINE entry's line %q does not start with \"- \"", id, e.Line)
		case e.Class != disclose.UpdateLine && e.Line != "":
			t.Errorf("%s: a %s entry carries a line, which never prints", id, e.Class)
		case e.Cite == "":
			t.Errorf("%s: no ruling or screen words cited", id)
		case e.Class == disclose.UpdateLine && pastLines:
			t.Errorf("%s: a LINE entry follows an entry that is not one", id)
		}
		keys[id] = true
		pastLines = pastLines || e.Class != disclose.UpdateLine
	}

	base := disclose.UpdateEntries()
	at := slices.IndexFunc(base, func(e disclose.UpdateEntry) bool {
		return e.Kind == disclose.KindAct && e.Key == "enforce-subagents-and-stop-22"
	})
	if at < 0 {
		t.Fatal("premise: the trunk's table has no entry for screen 22's line")
	}
	enforce := base[at]
	enforce.Line = disclose.StagedWave2LineEnforce22
	index := disclose.UpdateEntry{Kind: disclose.KindFile, Key: "/live_sessions.json", First: 22, Class: disclose.UpdateLine,
		Line: disclose.StagedWave2LineEnforce22, Cite: "screen 22 (#469, W2-5/W2-4): bounded v5 live-session index and peer-edit advisory note"}
	temp := disclose.UpdateEntry{Kind: disclose.KindFile, Key: "/.live_sessions.json.rashomon-*", First: 22, Class: disclose.UpdateOwnState,
		Cite: "W2-5 (#469): live_sessions.json's atomic write temporary file"}
	want := slices.Concat(base[:at], []disclose.UpdateEntry{enforce, index}, base[at+1:], []disclose.UpdateEntry{temp})
	if !slices.Equal(staged, want) {
		t.Errorf("the staged table is not the trunk's with screen 22's line reworded, the index's entry after it and its temporary file's last:\n%+v", staged)
	}
	if again := disclose.StagedWave2UpdateEntries(); !slices.Equal(again, staged) || !slices.Equal(disclose.UpdateEntries(), base) {
		t.Error("building the staged table changed the trunk's, or gave another table the second time")
	}
}

// stagedWalk is TestUPD5's walk over inv and entries: the items new since
// screen 9 that have no entry, sorted, and the entries that do not name what
// they say, in table order.
func stagedWalk(t *testing.T, inv disclose.Inventory, entries []disclose.UpdateEntry) (missing, wrong []string) {
	t.Helper()
	head, old := inventoryKeys(inv), inventoryKeys(screen9Inventory(t))
	headPaths, oldPaths := headRecordPaths(), screen9RecordPaths(t)
	entered := map[string]bool{}
	var fields []disclose.UpdateEntry
	for _, e := range entries {
		entered[string(e.Kind)+":"+e.Key] = true
		if e.Kind == disclose.KindField && !e.Gap {
			fields = append(fields, e)
		}
	}
	for k, kind := range head {
		if _, was := old[k]; !was && !entered[string(kind)+":"+k] {
			missing = append(missing, string(kind)+":"+k)
		}
	}
	for _, p := range headPaths {
		covered := func(e disclose.UpdateEntry) bool { return coveredBy(e.Key, p) }
		if !oldPaths[p] && !slices.ContainsFunc(fields, covered) {
			missing = append(missing, "field:"+p)
		}
	}
	sort.Strings(missing)
	for _, e := range entries {
		id := string(e.Kind) + ":" + e.Key
		switch e.Kind {
		case disclose.KindAct:
		case disclose.KindField:
			under := func(p string) bool { return coveredBy(e.Key, p) }
			if !slices.ContainsFunc(headPaths, under) || oldPaths[e.Key] != e.Gap {
				wrong = append(wrong, id)
			}
		default:
			if _, was := old[e.Key]; head[e.Key] != e.Kind || was != e.Gap {
				wrong = append(wrong, id)
			}
		}
	}
	return missing, wrong
}

// TestW2S5_EachStagedItemNewSinceScreen9HasAnEntry is TestUPD5 over the
// staged inventory and the staged table: nothing new since screen 9 lacks an
// entry, and no entry names a row the staged inventory does not hold. The
// walk bites both ways: the trunk's table lacks exactly the two live-session
// rows of the staged inventory, and the staged table names exactly those two
// rows that the trunk's inventory does not hold. So the fold moves the
// inventory and the table together or TestUPD5 fails.
func TestW2S5_EachStagedItemNewSinceScreen9HasAnEntry(t *testing.T) {
	staged, trunk := stagedInventory(t), trunkInventory(t)
	missing, wrong := stagedWalk(t, staged, disclose.StagedWave2UpdateEntries())
	for _, m := range missing {
		t.Errorf("new since screen 9 with no entry in the staged table: %s", m)
	}
	for _, w := range wrong {
		t.Errorf("%s: the staged table's entry does not name a row of the staged inventory, or its gap is wrong", w)
	}

	missing, wrong = stagedWalk(t, staged, disclose.UpdateEntries())
	if want := []string{stagedTempKey, stagedIndexKey}; !slices.Equal(missing, want) || len(wrong) != 0 {
		t.Errorf("the trunk's table over the staged inventory: missing %q, wrong %q; want missing %q alone", missing, wrong, want)
	}
	missing, wrong = stagedWalk(t, trunk, disclose.StagedWave2UpdateEntries())
	if want := []string{stagedIndexKey, stagedTempKey}; !slices.Equal(wrong, want) || len(missing) != 0 {
		t.Errorf("the staged table over the trunk's inventory: missing %q, wrong %q; want wrong %q alone", missing, wrong, want)
	}
	if missing, wrong = stagedWalk(t, trunk, disclose.UpdateEntries()); len(missing)+len(wrong) != 0 {
		t.Errorf("premise: the trunk's own walk is not clean: missing %q, wrong %q", missing, wrong)
	}
}

// stagedLiveSentence is the sentence Wave 2 appends to the STORED paragraph
// (paragraphs.go:75) and, with it, to README.md's quote of that paragraph.
const stagedLiveSentence = " At record scope v5, in live_sessions.json, up to 32 active sessions seen in the last 30 minutes, each with its session id, git common directory, worktree directory, timestamps and up to 16 relative paths it wrote (pruned after 30 minutes and removed when the session ends or by `rashomon purge`), read after a write to tell the agent and you when another live session of the repository edited the same file."

// stagedReadmeHeading is the README section the plugin's description ends
// with (#what-it-records-and-what-it-never-stores), whose "> " quote TestPC1e
// holds to the STORED paragraph word for word.
const stagedReadmeHeading = "## What it records, and what it never stores"

// stagedReadmeQuotes is TestPC1e's read of README.md: each run of "> " lines
// in the section under stagedReadmeHeading, joined with one space, the way
// Markdown reads a wrapped quote.
func stagedReadmeQuotes(t *testing.T) []string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(body), "\n")
	at := slices.Index(lines, stagedReadmeHeading)
	if at < 0 || slices.Contains(lines[at+1:], stagedReadmeHeading) {
		t.Fatalf("premise: README.md does not hold the heading %q once", stagedReadmeHeading)
	}
	var out, run []string
	flush := func() {
		if len(run) > 0 {
			out = append(out, strings.Join(run, " "))
			run = nil
		}
	}
	for _, l := range lines[at+1:] {
		if strings.HasPrefix(l, "## ") {
			break
		}
		if q, ok := strings.CutPrefix(l, "> "); ok {
			run = append(run, q)
			continue
		}
		flush()
	}
	flush()
	return out
}

// stagedChangedParagraphs are the four paragraphs Wave 2 changes, by owner,
// section and opening words, in screen order.
var stagedChangedParagraphs = []struct{ owner, cite, opens string }{
	{disclose.OwnerRecord, disclose.CiteSection2, disclose.StoredHeading + " for each tool call"},
	{disclose.OwnerSteer, disclose.CiteSection3, "Besides recording, rashomon adds short factual notes"},
	{disclose.OwnerLearn, disclose.CiteSection4, "This build learns nothing by itself"},
	{disclose.OwnerLearn, disclose.CiteSection4, "WHAT `rashomon learn` KEEPS."},
}

// TestW2S6_OnlyTheFourParagraphsChangeAndEachAsRuled: the staged screen is
// the trunk's with four section paragraphs changed in place and nothing else:
// the same paragraphs in the same order under the same owners and sections,
// the short screen's and the variants' words untouched, the units untouched
// and the scope still 22. Each change is the ruled one: a sentence appended
// to the STORED paragraph and to the first lessons paragraph, one example
// added to the notes paragraph, and the modification time named for
// marks.json. Break: change a fifth paragraph, or a short one, and this
// fails.
func TestW2S6_OnlyTheFourParagraphsChangeAndEachAsRuled(t *testing.T) {
	staged, trunk := stagedInventory(t), trunkInventory(t)
	if got := staged.ScopeVersion; got != 22 || got != trunk.ScopeVersion {
		t.Errorf("the staged inventory's scope is %d, want 22, the trunk's %d", got, trunk.ScopeVersion)
	}
	if !slices.Equal(staged.Units, trunk.Units) {
		t.Error("the staged inventory changes a unit paragraph")
	}
	if len(staged.Paragraphs) != len(trunk.Paragraphs) {
		t.Fatalf("the staged screen has %d paragraphs, the trunk's %d", len(staged.Paragraphs), len(trunk.Paragraphs))
	}
	next := 0
	for i, was := range trunk.Paragraphs {
		now := staged.Paragraphs[i]
		if now.Owner != was.Owner || now.Cite != was.Cite {
			t.Errorf("paragraph %d moved from %s in %s to %s in %s", i, was.Owner, was.Cite, now.Owner, now.Cite)
		}
		if now.Text == was.Text {
			continue
		}
		if next == len(stagedChangedParagraphs) {
			t.Errorf("a fifth paragraph changed: %.60q", was.Text)
			continue
		}
		c := stagedChangedParagraphs[next]
		next++
		if was.Owner != c.owner || was.Cite != c.cite || !strings.HasPrefix(was.Text, c.opens) || !strings.HasPrefix(now.Text, c.opens) {
			t.Errorf("%s's paragraph in %s changed, %.60q; want the one that opens %q", was.Owner, was.Cite, was.Text, c.opens)
		}
	}
	if next != len(stagedChangedParagraphs) {
		t.Errorf("%d paragraphs changed, want %d", next, len(stagedChangedParagraphs))
	}

	text := func(inv disclose.Inventory, i int) string {
		c := stagedChangedParagraphs[i]
		return stagedParagraph(t, inv, c.owner, c.cite, c.opens)
	}
	if got := text(staged, 0); got != text(trunk, 0)+stagedLiveSentence {
		t.Errorf("the STORED paragraph is not the trunk's with the live-session sentence appended; it ends %q", got[max(0, len(got)-len(stagedLiveSentence)):])
	}
	const peerExample = " another live session of the repository that wrote the edited file in the last 30 minutes, at record scope v5;"
	notes := text(staged, 1)
	if !strings.Contains(notes, "an edit after a test passed, with no later run of it;"+peerExample+" and, with your next prompt after a turn") ||
		strings.Replace(notes, peerExample, "", 1) != text(trunk, 1) {
		t.Errorf("the notes paragraph is not the trunk's with the peer-edit example after the stale-test one: %q", notes)
	}
	const briefFit = " `rashomon learn brief-fit FILE` writes five weights and an intercept to .rashomon/rank.json in the repository (or the path you name with --weights), which a prompt's brief reads in memory to order its lines; the store keeps none of it."
	if got := text(staged, 2); got != text(trunk, 2)+briefFit {
		t.Errorf("the first lessons paragraph is not the trunk's with the brief-fit sentence appended: %q", got)
	}
	keeps := text(staged, 3)
	if !strings.Contains(keeps, "in marks.json, up to 256 KiB, the path, size, modification time and read offset of each transcript;") ||
		strings.Contains(keeps, "the path, size and read offset") || strings.Replace(keeps, "size, modification time and read offset", "size and read offset", 1) != text(trunk, 3) {
		t.Errorf("the paragraph on what a learn command keeps is not the trunk's with marks.json's modification time named: %q", keeps)
	}
}

// TestW2S7_OnlyTheFiveLearnRowsChangeAndTwoRowsJoin: the staged files are the
// trunk's, in the trunk's order, with five learn rows reworded where they
// stand and the two live-session rows after the last. A reworded row keeps
// its place, mode, purpose, owner and what it never holds; only what it
// holds changes, and for an answer who removes it. The words Wave 2 rules
// are in the row they are ruled for: lessons.json and active.json hold the
// same learn.Lesson rows, so both name text_source (Wave 2 review finding
// 159). Break: leave active.json's row as the trunk's, and this fails.
func TestW2S7_OnlyTheFiveLearnRowsChangeAndTwoRowsJoin(t *testing.T) {
	staged, trunk := stagedInventory(t), trunkInventory(t)
	live := disclose.StagedWave2LiveSessionsFiles()
	n := len(trunk.Files)
	if len(staged.Files) != n+len(live) || !slices.Equal(staged.Files[n:], live) || len(live) != 2 {
		t.Fatalf("the staged files are %d rows, the trunk's %d; want the trunk's and then the two live-session rows", len(staged.Files), n)
	}
	lessons, active, marks := "*/"+learn.FileLessons, "*/"+learn.FileActive, "*/"+learn.FileMarks
	requests, responses := "*/"+learn.DirRequests+"/*.json", "*/"+learn.DirResponses+"/*.json"
	var changed []string
	for i, was := range trunk.Files {
		now := staged.Files[i]
		if now == was {
			continue
		}
		changed = append(changed, was.Base+"/"+was.Pattern)
		same := was
		same.Holds = now.Holds
		if was.Pattern == responses {
			same.RemovedBy = now.RemovedBy
		}
		if now != same || now.Holds == was.Holds {
			t.Errorf("%s/%s changes more than what it holds (and, for an answer, who removes it):\n%+v\nwas\n%+v", was.Base, was.Pattern, now, was)
		}
	}
	want := []string{learn.DirLearn + "/" + lessons, learn.DirLearn + "/" + active, learn.DirLearn + "/" + marks, learn.DirLearn + "/" + requests, learn.DirLearn + "/" + responses}
	if !slices.Equal(changed, want) {
		t.Errorf("the rows that change are %q, want %q", changed, want)
	}
	learnRows := disclose.StagedWave2LearnFiles()
	if at := slices.Index(staged.Files, learnRows[0]); at < 0 || at+len(learnRows) > n || !slices.Equal(staged.Files[at:at+len(learnRows)], learnRows) {
		t.Error("the staged learn rows do not stand together in the staged files, ahead of the live-session rows")
	}

	for _, c := range []struct{ pattern, field, got, want string }{
		{lessons, "holds", stagedRow(t, staged, learn.DirLearn, lessons).Holds, "each lesson's id, tier, text, whether a model wrote its words, when it entered and when it was last approved, and when the lessons were last quarantined"},
		{active, "holds", stagedRow(t, staged, learn.DirLearn, active).Holds, "each approved lesson's id, tier, text, whether a model wrote its words, when it entered and when it was approved, and whether the lessons are quarantined"},
		{marks, "holds", stagedRow(t, staged, learn.DirLearn, marks).Holds, "each transcript's path, size, modification time and offset"},
		{requests, "holds", stagedRow(t, staged, learn.DirLearn, requests).Holds, "the lesson's episodes and the words of its template, checked for the shape of a secret, and a keyed digest of what is asked"},
		{responses, "holds", stagedRow(t, staged, learn.DirLearn, responses).Holds, "the words proposed for one lesson and the request's keyed digest"},
		{responses, "is removed by", stagedRow(t, staged, learn.DirLearn, responses).RemovedBy, "rashomon learn ingest, once taken; purge"},
	} {
		if c.got != c.want {
			t.Errorf("%s %s %q, want %q", c.pattern, c.field, c.got, c.want)
		}
	}
	for _, c := range []struct{ where, text, say string }{
		{"lessons.json's row", stagedRow(t, staged, learn.DirLearn, lessons).Holds, "whether a model wrote its words"},
		{"active.json's row", stagedRow(t, staged, learn.DirLearn, active).Holds, "whether a model wrote its words"},
		{"marks.json's row", stagedRow(t, staged, learn.DirLearn, marks).Holds, "modification time"},
		{"a request's row", stagedRow(t, staged, learn.DirLearn, requests).Holds, "keyed digest"},
		{"an answer's row", stagedRow(t, staged, learn.DirLearn, responses).Holds, "keyed digest"},
		{"an answer's removal", stagedRow(t, staged, learn.DirLearn, responses).RemovedBy, "rashomon learn ingest"},
		{"the index's row", stagedRow(t, staged, "", "live_sessions.json").Pattern, "live_sessions.json"},
		{"the index's replacement's row", stagedRow(t, staged, "", ".live_sessions.json.rashomon-*").Purpose, "live_sessions.json"},
		{"the STORED paragraph", stagedParagraph(t, staged, disclose.OwnerRecord, disclose.CiteSection2, disclose.StoredHeading), "live_sessions.json"},
		{"the notes paragraph", stagedParagraph(t, staged, disclose.OwnerSteer, disclose.CiteSection3, "Besides recording"), "another live session of the repository"},
		{"the first lessons paragraph", stagedParagraph(t, staged, disclose.OwnerLearn, disclose.CiteSection4, "This build learns nothing"), "five weights and an intercept"},
		{"what a learn command keeps", stagedParagraph(t, staged, disclose.OwnerLearn, disclose.CiteSection4, "WHAT `rashomon learn` KEEPS."), "modification time"},
	} {
		if !strings.Contains(c.text, c.say) {
			t.Errorf("%s does not say %q: %q", c.where, c.say, c.text)
		}
	}
	for _, r := range trunk.Files {
		if strings.Contains(r.Pattern, "live_sessions") {
			t.Errorf("premise: the trunk's inventory already holds %s/%s", r.Base, r.Pattern)
		}
	}
}

// TestW2S8_TheLiveSessionRowsAreWhatPurgeRemoves: each live-session row is a
// 0600 file of the store's directly under the root that purge removes, and
// purge does: a root holding the index and its replacement beside the two
// anchors is planned whole, both named ahead of the anchors, and nothing is
// left. The rows match the names the store writes, as TRU-23 matches a path
// to a rule. Break: take either name out of purge's lists, or point a row's
// pattern elsewhere, and this fails.
func TestW2S8_TheLiveSessionRowsAreWhatPurgeRemoves(t *testing.T) {
	const never = "file contents, prompts, command text, or any path below record scope v5"
	root := filepath.Join(t.TempDir(), "rashomon")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	wrote := map[string]string{"live_sessions.json": "live_sessions.json", ".live_sessions.json.rashomon-*": ".live_sessions.json.rashomon-123456"}
	names := []string{purge.InstallMeta, purge.InstallKey}
	for _, r := range disclose.StagedWave2LiveSessionsFiles() {
		if r.Base != "" || r.Mode != "0600" || r.Owner != "store" || r.NeverHolds != never || !strings.HasSuffix(r.RemovedBy, "; purge") {
			t.Errorf("%s: base %q, mode %q, owner %q, never holds %q, removed by %q", r.Pattern, r.Base, r.Mode, r.Owner, r.NeverHolds, r.RemovedBy)
		}
		name, ok := wrote[r.Pattern]
		if matched, _ := path.Match(r.Pattern, name); !ok || !matched {
			t.Errorf("the row %q matches no name the store writes for it (%q)", r.Pattern, name)
			continue
		}
		names = append(names, name)
	}
	if len(names) != 4 {
		t.Fatalf("the live-session rows name %q beside the anchors, want the index and its replacement", names[2:])
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p, err := purge.Build(root, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Foreign) != 0 || !p.RemoveRoot {
		t.Errorf("purge takes %q as the user's and plans the root's removal %v", p.Foreign, p.RemoveRoot)
	}
	for _, name := range names[2:] {
		if i := slices.Index(p.Files, filepath.Join(root, name)); i < 0 || i >= len(p.Files)-2 {
			t.Errorf("purge plans %s at %d of %d, want ahead of the two anchors", name, i, len(p.Files))
		}
	}
	if out := p.Execute(); len(out.Remaining)+len(out.Stranded) != 0 {
		t.Errorf("purge left %q and stranded %q", out.Remaining, out.Stranded)
	}
	if _, err := os.Lstat(root); err == nil {
		t.Error("purge left the root")
	}
}

// TestW2S9_TheTrunksScreenTestsHoldOnTheStagedInventory: what TestLearn21,
// TestLRN17k, TestTRU_PF1b and TestCW1 hold Default to, held to the staged
// inventory, so none of them fails at the fold. Each block is the trunk
// test's own checks.
func TestW2S9_TheTrunksScreenTestsHoldOnTheStagedInventory(t *testing.T) {
	inv := stagedInventory(t)

	// TestLearn21_EveryKeptItemIsNamedOnTheScreenAndInTheInventory.
	keeps := stagedParagraph(t, inv, disclose.OwnerLearn, disclose.CiteSection4, "WHAT `rashomon learn` KEEPS.")
	for _, say := range []string{"Only a `rashomon learn` command that you type does this", "checked for the shape of a secret", "rashomon sends none of it anywhere",
		"`rashomon purge` removes it", "<root>/learn/<project>", "yes or no", "never the words", "never its text", "cut at 8 KiB",
		"the count of hooks other than rashomon's for each event", "a keyed digest of each one's command"} {
		if !strings.Contains(keeps, say) {
			t.Errorf("the paragraph on what a learn command keeps does not say %q", say)
		}
	}
	for _, k := range []struct{ item, name, cap, base, pattern string }{
		{"episodes", "episodes.ndjson", "up to 16 MiB", learn.DirLearn, "*/" + learn.FileEpisodes},
		{"lessons", "lessons.json and active.json", "", learn.DirLearn, "*/" + learn.FileLessons},
		{"labels and the leakage flag", "labels.ndjson", "up to 16 MiB", learn.DirLearn, "*/" + learn.FileLabels},
		{"effects", "effects.json", "up to 1 MiB", learn.DirLearn, "*/" + learn.FileEffects},
		{"mining marks", "marks.json", "up to 256 KiB", learn.DirLearn, "*/" + learn.FileMarks},
		{"requests", "requests and responses", "up to 4 MiB each", learn.DirLearn, "*/" + learn.DirRequests + "/*.json"},
		{"responses", "requests and responses", "up to 4 MiB each", learn.DirLearn, "*/" + learn.DirResponses + "/*.json"},
		{"sources", "<root>/sources/<project>", "up to 64 MiB", learn.DirSources, "*/*"},
	} {
		if !strings.Contains(keeps, k.name) || !strings.Contains(keeps, k.cap) {
			t.Errorf("%s: the paragraph does not name %q with %q", k.item, k.name, k.cap)
		}
		r := stagedRow(t, inv, k.base, k.pattern)
		if !strings.Contains(r.RemovedBy, "purge") || r.Owner != "learn" {
			t.Errorf("%s: its row is removed by %q, owner %q; want purge, learn", k.item, r.RemovedBy, r.Owner)
		}
		if k.cap != "" && !strings.Contains(r.Purpose, "at most "+strings.TrimPrefix(strings.TrimSuffix(k.cap, " each"), "up to ")) {
			t.Errorf("%s: its purpose %q does not say its cap %q", k.item, r.Purpose, k.cap)
		}
	}

	// TestLearn21_TheNeverStoredLinesNameTheException.
	never := stagedParagraph(t, inv, disclose.OwnerRecord, disclose.CiteSection2, "Never stored:")
	if !strings.Contains(never, "The one exception is what a `rashomon learn` command that you type keeps, named below, under LESSONS.") {
		t.Errorf("the full screen's never-stored paragraph does not name the exception: %q", never)
	}
	shortNever := stagedParagraph(t, inv, disclose.OwnerVerify, disclose.CiteShort, "NEVER STORED:")
	if !strings.Contains(shortNever, "Only `rashomon learn`, typed by you, keeps masked failures and fixes.") {
		t.Errorf("the short screen's never-stored line does not name the exception: %q", shortNever)
	}

	// TestLRN17k_ConsentSaysApprovedLessonsReachTheAgent and
	// TestLRN17k_ConsentClaimsOnlyWhatHolds: each reads the last paragraph of
	// the lessons section, which Wave 2 leaves the last.
	var last string
	for _, p := range inv.Paragraphs {
		if p.Owner != disclose.OwnerLearn || p.Cite != disclose.CiteSection4 {
			continue
		}
		for _, not := range []string{"No lesson reaches your agent", "below the note", "nothing you have not approved is sent"} {
			if strings.Contains(p.Text, not) {
				t.Errorf("the lessons section says %q: %q", not, p.Text)
			}
		}
		last = p.Text
	}
	for _, say := range []string{"An approved lesson is sent with a prompt, at most one per prompt and each lesson once a session: " +
		"as the last line of that prompt's preflight note when your prompt names a path the lesson names, " +
		"and otherwise with the next prompt that carries no preflight note.",
		"If steering is off or you have not agreed to steering notes, it is shown to you and not sent.",
		"unless the writer can also read the store key", "rashomon spec trust"} {
		if !strings.Contains(last, say) {
			t.Errorf("the last paragraph of the lessons section does not say %q: %q", say, last)
		}
	}
	sum := stagedRow(t, inv, learn.DirLearn, "*/"+learn.FileSum)
	if !strings.Contains(sum.Purpose, "unless the writer can also read the store key") || !strings.Contains(sum.Purpose, "not secrecy") {
		t.Errorf("state.sum's purpose %q does not state the limit", sum.Purpose)
	}

	// TestTRU_PF1b_NoteTextClaimsNameTheV4Exception.
	const except = "except a request's preflight note at record scope v4, which keeps a count of the paths it named and keyed digests of them"
	stored := stagedParagraph(t, inv, disclose.OwnerRecord, disclose.CiteSection2, disclose.StoredHeading+" for each tool call")
	if !strings.Contains(stored, "Each note it adds, word for word, "+except) {
		t.Errorf("the STORED paragraph's note claim lacks the v4 exception: %q", stored)
	}
	if steer := stagedRow(t, inv, store.DirRuns+"/<session>", store.FileSteer); !strings.Contains(steer.Holds, "the message text shown ("+except) {
		t.Errorf("steer.ndjson's Holds lacks the v4 exception: %q", steer.Holds)
	}

	// TestCW1_TheScreenNamesTheCountWords. stagedParagraph and stagedRow have
	// found one STORED paragraph and one records row.
	words := store.CountWords()
	list := strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
	if !strings.Contains(stored, "beside each of the words "+list+", and no other part of the output") {
		t.Errorf("the STORED paragraph does not name the words %q", list)
	}
	if records := stagedRow(t, inv, store.DirRuns+"/<session>", store.FileRecords); !strings.Contains(records.Holds, "beside each of the words "+list+", 0 for a word it did not print") {
		t.Errorf("records.ndjson's Holds does not name the words %q", list)
	}
}

// TestW2S10_TheReadmeQuoteTakesTheLiveSessionSentence: README.md's
// #what-it-records-and-what-it-never-stores quotes the STORED paragraph
// (paragraphs.go:75) word for word in a "> " blockquote, and TestPC1e holds
// it there. Here that quote is the trunk's paragraph, and the staged
// paragraph is the quote with the live-session sentence appended and nothing
// else changed. So the fold appends that one sentence to the end of the
// blockquote with paragraphs.go:75, and TestPC1e passes on the folded tree.
// The sentence wraps as "> " lines: it opens with the one space that joins
// it to the quote and holds no line break and no second space in a row.
// Break: reword the staged sentence, or change the STORED paragraph anywhere
// but at its end, and this fails.
func TestW2S10_TheReadmeQuoteTakesTheLiveSessionSentence(t *testing.T) {
	c := stagedChangedParagraphs[0]
	was := stagedParagraph(t, trunkInventory(t), c.owner, c.cite, c.opens)
	now := stagedParagraph(t, stagedInventory(t), c.owner, c.cite, c.opens)
	var quote []string
	for _, q := range stagedReadmeQuotes(t) {
		if strings.HasPrefix(q, c.opens) {
			quote = append(quote, q)
		}
	}
	if len(quote) != 1 || quote[0] != was {
		t.Fatalf("premise: README.md's section does not quote the trunk's STORED paragraph once, word for word (TestPC1e):\n%q\nwant\n%q", quote, was)
	}
	if now != quote[0]+stagedLiveSentence {
		t.Errorf("the staged STORED paragraph is not README.md's quote with the live-session sentence appended; it ends %q", now[max(0, len(now)-len(stagedLiveSentence)):])
	}
	if words := strings.Join(strings.Fields(stagedLiveSentence), " "); stagedLiveSentence != " "+words {
		t.Errorf("the live-session sentence does not wrap as \"> \" lines joined by one space: %q", stagedLiveSentence)
	}
}
