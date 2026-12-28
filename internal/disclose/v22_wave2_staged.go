package disclose

// Wave 2's disclosure, staged (WAVE2_LUIS_FOLD.md, slice W2-6). Every Wave 2
// change to what the screen and the inventory say is made here, in place
// under ScopeVersion 22, as functions over this build's own rows, because a
// lane may not edit disclose.go, paragraphs.go, learn.go or updateblock.go
// (TRUNK_ONLY). At Merge Step W2-6 the Trunk Gate folds each item into the
// file named beside it, moves the two pins, and removes this file and its two
// test files (this package's and internal/consent's):
//
//	StagedWave2LiveSessionsFiles -> a liveSessionsFiles() line in Default's Files (disclose.go)
//	StagedWave2LearnFiles        -> learnFiles (learn.go:26, :32, :44, :50, :60 and :62)
//	StagedWave2Paragraphs        -> defaultParagraphs (paragraphs.go:75, :85, :90 and :91)
//	stagedStoredLiveSessions     -> also the end of README.md's quote of paragraphs.go:75 (README.md:153-214)
//	StagedWave2LineEnforce22     -> lineEnforce22 (updateblock.go:97)
//	StagedWave2UpdateEntries     -> updateEntries (updateblock.go:135, and the table's end)
//	StagedWave2ScopeTextPin22    -> scopeTextPins[22] (scopepin_test.go)
//	StagedWave2UpdateBlockPin22  -> updateBlockPins[22] (updateblock_test.go)
//
// README.md's #what-it-records-and-what-it-never-stores quotes the STORED
// paragraph (paragraphs.go:75) word for word in its "> " blockquote
// (README.md:153-214), and TestPC1e holds the quote to the paragraph. So the
// fold that appends stagedStoredLiveSessions to paragraphs.go:75 appends the
// same sentence to the end of that blockquote, or TestPC1e fails on the
// folded tree (TestW2S10 holds the quote and the sentence to each other
// here).
//
// Constants and functions only: nothing here runs at init and the file
// declares no package-level variable (RES-2).

import (
	"errors"
	"slices"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/learn"
)

// The live-session peer-edit index's name and the prefix of the temporary
// file its atomic write leaves. W2-5 adds store.FileLiveSessions and
// store.TempLiveSessionsPrefix with these values, in parallel, and has not
// merged onto this lane: the Trunk Gate swaps these two constants for the
// store's at Merge Step W2-6, after W2-5.
const (
	stagedFileLiveSessions       = "live_sessions.json"
	stagedTempLiveSessionsPrefix = ".live_sessions.json.rashomon-"
)

// stagedLiveSessionsNever is what neither the index nor its replacement
// holds.
const stagedLiveSessionsNever = "file contents, prompts, command text, or any path below record scope v5"

// StagedWave2LiveSessionsFiles is the inventory's rows for the bounded
// live-session index W2-5 writes under the store root and W2-4's peer-edit
// note reads (#469): the index, and its replacement.
func StagedWave2LiveSessionsFiles() []FileRule {
	return []FileRule{
		{
			Base:       "",
			Pattern:    stagedFileLiveSessions,
			Mode:       "0600",
			Purpose:    "at record scope v5, a bounded index of up to 32 live sessions active in the last 30 minutes, read within a 10 ms budget after a landed write to note when another live session of the same repository wrote the file",
			Holds:      "per active session (at most 32, pruned after 30 minutes): the session id, git common directory, worktree directory, last-updated and last-mutation Unix-millisecond timestamps, and up to 16 relative paths the session wrote",
			NeverHolds: stagedLiveSessionsNever,
			RemovedBy:  "SessionEnd (its session's entry); 30-minute TTL pruning on the next write; purge",
			Owner:      "store",
		},
		{
			Base:       "",
			Pattern:    stagedTempLiveSessionsPrefix + "*",
			Mode:       "0600",
			Purpose:    "live_sessions.json's replacement; present only for the instant between the write and the rename, or after a crash in between",
			Holds:      "what live_sessions.json is about to hold",
			NeverHolds: stagedLiveSessionsNever,
			RemovedBy:  "the write that made it (renamed over live_sessions.json); purge",
			Owner:      "store",
		},
	}
}

// What Wave 2's learn rows hold, and who removes an answer: lessons.json and
// active.json, whose rows are the same learn.Lesson, name text_source (#478),
// marks.json the modification time marks schema 2 keeps (#477), and a request
// and its answer the request's keyed digest (#478); `rashomon learn ingest`
// removes an answer once it has taken it.
const (
	stagedLessonsHolds       = "each lesson's id, tier, text, whether a model wrote its words, when it entered and when it was last approved, and when the lessons were last quarantined"
	stagedActiveHolds        = "each approved lesson's id, tier, text, whether a model wrote its words, when it entered and when it was approved, and whether the lessons are quarantined"
	stagedMarksHolds         = "each transcript's path, size, modification time and offset"
	stagedRequestsHolds      = "the lesson's episodes and the words of its template, checked for the shape of a secret, and a keyed digest of what is asked"
	stagedResponsesHolds     = "the words proposed for one lesson and the request's keyed digest"
	stagedResponsesRemovedBy = "rashomon learn ingest, once taken; purge"
)

// StagedWave2LearnFiles is learnFiles with Wave 2's words: five rows change
// (lessons.json, active.json, marks.json, a request and an answer) and none
// is added.
//
// #474's .rashomon/rank.json, the five weights and an intercept that
// `rashomon learn brief-fit` writes, has no row: it lives in the repository,
// or at the path --weights OUT names, and never under <storeRoot>
// (TestRank12_TheStoreKeepsNoWeights). So the fold changes one comment for
// it, disclose_test.go:572's "five numbers" to "five weights and an
// intercept", and adds no store FileRule.
func StagedWave2LearnFiles() []FileRule {
	rules := learnFiles()
	for i := range rules {
		if rules[i].Base != learn.DirLearn {
			continue
		}
		switch rules[i].Pattern {
		case "*/" + learn.FileLessons:
			rules[i].Holds = stagedLessonsHolds
		case "*/" + learn.FileActive:
			rules[i].Holds = stagedActiveHolds
		case "*/" + learn.FileMarks:
			rules[i].Holds = stagedMarksHolds
		case "*/" + learn.DirRequests + "/*.json":
			rules[i].Holds = stagedRequestsHolds
		case "*/" + learn.DirResponses + "/*.json":
			rules[i].Holds = stagedResponsesHolds
			rules[i].RemovedBy = stagedResponsesRemovedBy
		}
	}
	return rules
}

// The four screen paragraphs Wave 2 changes, each found by how it opens.
const (
	stagedStoredOpens    = StoredHeading + " for each tool call"
	stagedNotesOpens     = "Besides recording, rashomon adds short factual notes"
	stagedLearnOpens     = "This build learns nothing by itself"
	stagedLearnKeepsOpen = "WHAT `rashomon learn` KEEPS."
)

// Wave 2's words for those paragraphs: a sentence appended to the STORED
// paragraph and one to the first lessons paragraph, and one clause replaced
// in the notes paragraph's examples and one in what a learn command keeps.
const (
	stagedStoredLiveSessions = " At record scope v5, in live_sessions.json, up to 32 active sessions seen in the last 30 minutes, each with its session id, git common directory, worktree directory, timestamps and up to 16 relative paths it wrote (pruned after 30 minutes and removed when the session ends or by `rashomon purge`), read after a write to tell the agent and you when another live session of the repository edited the same file."

	stagedNotesExampleWas = "an edit after a test passed, with no later run of it;"
	stagedNotesExampleNow = "an edit after a test passed, with no later run of it; another live session of the repository that wrote the edited file in the last 30 minutes, at record scope v5;"

	stagedLearnBriefFit = " `rashomon learn brief-fit FILE` writes five weights and an intercept to .rashomon/rank.json in the repository (or the path you name with --weights), which a prompt's brief reads in memory to order its lines; the store keeps none of it."

	stagedMarksWas = "in marks.json, up to 256 KiB, the path, size and read offset of each transcript;"
	stagedMarksNow = "in marks.json, up to 256 KiB, the path, size, modification time and read offset of each transcript;"
)

// StagedWave2Paragraphs is defaultParagraphs with Wave 2's four changes made
// in place, in the same order. No short-screen paragraph changes, so the
// screen a yes is asked under is the same bytes, and the paragraph on when an
// approved lesson is sent stays the last of the lessons section.
func StagedWave2Paragraphs() []Paragraph {
	paras := defaultParagraphs()
	for i := range paras {
		paras[i].Text = stagedWave2Text(paras[i])
	}
	return paras
}

// stagedWave2Text is p's text with Wave 2's change, for the four paragraphs
// that have one, and p's text as it is for every other.
func stagedWave2Text(p Paragraph) string {
	switch {
	case p.Owner == OwnerRecord && p.Cite == CiteSection2 && strings.HasPrefix(p.Text, stagedStoredOpens):
		return p.Text + stagedStoredLiveSessions
	case p.Owner == OwnerSteer && p.Cite == CiteSection3 && strings.HasPrefix(p.Text, stagedNotesOpens):
		return strings.Replace(p.Text, stagedNotesExampleWas, stagedNotesExampleNow, 1)
	case p.Owner == OwnerLearn && p.Cite == CiteSection4 && strings.HasPrefix(p.Text, stagedLearnOpens):
		return p.Text + stagedLearnBriefFit
	case p.Owner == OwnerLearn && p.Cite == CiteSection4 && strings.HasPrefix(p.Text, stagedLearnKeepsOpen):
		return strings.Replace(p.Text, stagedMarksWas, stagedMarksNow, 1)
	}
	return p.Text
}

// StagedWave2LineEnforce22 is screen 22's line of the update block with the
// peer-edit note added. The live-session index's entry shares it, so the
// block a store on screen 9 is shown keeps its 22 rows and, with a blank row
// and the question, still fits one terminal (TestCSH1). 74 columns.
const StagedWave2LineEnforce22 = "- refuses blocked PreToolUse in subagents/-p; holds Stop; notes peer edits"

// stagedEnforceKey is the key of screen 22's LINE entry in the table.
const stagedEnforceKey = "enforce-subagents-and-stop-22"

// StagedWave2UpdateEntries is UpdateEntries with Wave 2's rows: screen 22's
// entry carries StagedWave2LineEnforce22, the live-session index's entry
// follows it with the same line, and the index's temporary file is the last
// OWN STATE entry, at the table's end.
func StagedWave2UpdateEntries() []UpdateEntry {
	base := UpdateEntries()
	out := make([]UpdateEntry, 0, len(base)+2)
	for _, e := range base {
		if e.Kind != KindAct || e.Key != stagedEnforceKey {
			out = append(out, e)
			continue
		}
		e.Line = StagedWave2LineEnforce22
		out = append(out, e, UpdateEntry{Kind: KindFile, Key: "/" + stagedFileLiveSessions, First: 22, Class: UpdateLine, Line: StagedWave2LineEnforce22,
			Cite: "screen 22 (#469, W2-5/W2-4): bounded v5 live-session index and peer-edit advisory note"})
	}
	return append(out, UpdateEntry{Kind: KindFile, Key: "/" + stagedTempLiveSessionsPrefix + "*", First: 22, Class: UpdateOwnState,
		Cite: "W2-5 (#469): live_sessions.json's atomic write temporary file"})
}

// StagedWave2UpdateLines is UpdateLines over StagedWave2UpdateEntries: the
// block a store whose highest screen on file is onFile is shown once Wave 2
// is folded in, nil where no line is owed.
func StagedWave2UpdateLines(onFile int) []string {
	var lines []string
	seen := map[string]bool{}
	for _, e := range StagedWave2UpdateEntries() {
		if e.Class != UpdateLine || e.First <= onFile || seen[e.Line] {
			continue
		}
		seen[e.Line] = true
		lines = append(lines, e.Line)
	}
	if lines == nil {
		return nil
	}
	return append([]string{UpdateHeader}, lines...)
}

// The number of learn rows and of screen paragraphs Wave 2 changes. A staged
// change that no longer finds its row or its words changes fewer, and
// StagedWave2Inventory refuses rather than pin a screen that lacks it.
const (
	stagedLearnRowsChanged  = 5
	stagedParagraphsChanged = 4
)

// StagedWave2Inventory is Default as it reads once Wave 2 is folded in:
// learnFiles' rows replaced where they stand by StagedWave2LearnFiles, the
// live-session rows appended to Files, and Paragraphs replaced by
// StagedWave2Paragraphs. ScopeVersion stays 22 and Units are untouched. It
// errs when a staged change does not fit this tree: learnFiles' rows are not
// found in Default's Files, or a row or a paragraph Wave 2 changes is not
// there to change.
func StagedWave2Inventory() (Inventory, error) {
	inv, err := Default()
	if err != nil {
		return Inventory{}, err
	}
	was, now := learnFiles(), StagedWave2LearnFiles()
	at := -1
	for i := 0; i+len(was) <= len(inv.Files); i++ {
		if slices.Equal(inv.Files[i:i+len(was)], was) {
			at = i
			break
		}
	}
	if at < 0 {
		return Inventory{}, errors.New("disclose: Wave 2 staging: Default's files do not hold learnFiles' rows together")
	}
	if stagedChanged(was, now) != stagedLearnRowsChanged {
		return Inventory{}, errors.New("disclose: Wave 2 staging: a learn row it changes is not in learnFiles")
	}
	paras := StagedWave2Paragraphs()
	if stagedChanged(inv.Paragraphs, paras) != stagedParagraphsChanged {
		return Inventory{}, errors.New("disclose: Wave 2 staging: a paragraph it changes, or the words it replaces, is not on the screen")
	}
	inv.Files = slices.Concat(inv.Files[:at], now, inv.Files[at+len(was):], StagedWave2LiveSessionsFiles())
	inv.Paragraphs = paras
	return inv, nil
}

// stagedChanged counts the places at which now differs from was, a row
// missing from now among them.
func stagedChanged[T comparable](was, now []T) int {
	n := 0
	for i := range was {
		if i >= len(now) || was[i] != now[i] {
			n++
		}
	}
	return n
}

// The two pins of screen 22 once Wave 2 is folded in, which the Trunk Gate
// writes over scopeTextPins[22] and updateBlockPins[22] at Merge Step W2-6:
// scopeTextDigest over StagedWave2Inventory's paragraphs and units, and the
// SHA-256 of StagedWave2UpdateLines(9) joined by newlines. The staged tests
// hold each to what it is computed from.
const (
	StagedWave2ScopeTextPin22   = "446832c9d8f0f413f6c361c96706d38716800862b03d297fbc8a4a05b1019e34"
	StagedWave2UpdateBlockPin22 = "c6cf7be9bc8d0f0a2e1f464482135c5004dd4d39845a30f7b4b8d4b8b8e55f28"
)
