package disclose

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// The screen-22 words, staged (contract C6 section 2.1; rulings 2B and 3A).
//
// Screen 21 says no hook entry blocks a call and that rashomon never blocks
// one. Under contract C4 that stops being true: PreToolUse refuses a call a
// trusted hard-control spec rule blocks, and one the shield names once a
// person has set it on, in the main agent, in subagents and in claude -p
// alike, and Stop asks for one continuation turn when open gates, rules,
// conflicts or deterministic guardrails remain unmet. The words that say so
// move ScopeVersion, and ScopeVersion, the paragraphs, the update block's
// table and the plugin's description are the trunk's files, so this file
// holds the screen-22 copy of each as pure functions and constants beside the
// screen-21 ones, which it leaves as they are. Nothing a hook or a command
// runs reads it. The trunk gate folds it: ScopeVersion to StagedScopeVersion,
// the three steer paragraphs to StagedParagraphsV22's, the one new row of the
// update block's table, PluginDescription (and the two manifests that carry
// it byte for byte) to StagedPluginDescriptionV22, and scopeTextPins' row 22
// to StagedScopeTextPinV22's digest.

// StagedScopeVersion is the ScopeVersion the staged words are the screen of.
const StagedScopeVersion = 22

// StagedLineEnforce22 is the update block's one line for screen 22: what a
// store whose yes is to an earlier screen is told this build now does beyond
// recording. It fits 80 columns, and with it the block a store on screen 9 is
// shown is 22 rows, which with a blank row and the question is one terminal's
// 24 (consent.MaxShortLines).
const StagedLineEnforce22 = "- refuses blocked PreToolUse calls in subagents/-p; holds Stop on open checks"

// The three steer paragraphs screen 22 rewrites, each with the screen-21
// words it replaces. The section 3 pair is one sentence of its paragraph, the
// rest of which stands.
const (
	stagedSection1Was = "None blocks a call."
	stagedSection1V22 = "PreToolUse refuses a call before it runs where a trusted hard-control spec rule blocks it and, once you run `rashomon shield on`, where the shield names it as destructive, in the main agent, in subagents and in claude -p alike. " +
		"Stop asks for one continuation turn when open gates, rules, conflicts or deterministic guardrails remain unmet. No other entry blocks a call."

	stagedSection3Was = "rashomon never blocks a call or a task, and never asks you to confirm one."
	stagedSection3V22 = "rashomon never asks you to confirm a call. " +
		"A call is refused before it runs where a trusted hard-control spec rule blocks it and, once you run `rashomon shield on`, where the shield names it as destructive, in the main agent, in subagents and in claude -p alike; the shield ships off, and off it refuses nothing. " +
		"At the end of a turn, when open gates, rules, conflicts or deterministic guardrails remain unmet, the agent is asked for one continuation turn."

	// stagedShortSteerV22 wraps to the two rows its screen-21 paragraph takes
	// (79 columns, then 72 under the indent), so the short screen stays at
	// one terminal's 24 rows with the CHANGED SINCE line.
	stagedShortSteerV22 = "NOTES TO YOUR AGENT (on): record facts you and your model provider see. Trusted rules or the shield (off) can refuse a call; open checks hold Stop once."
)

// stagedParagraphCount is how many paragraphs screen 22 rewrites.
const stagedParagraphCount = 3

// StagedPluginDescriptionV22 is PluginDescription with the one sentence screen
// 22 adds, after the sentence on the notes: what PreToolUse refuses and what
// Stop asks for. Every other word is PluginDescription's, in its order
// (TestStaged22_ThePluginDescriptionIsTheShippedOnePlusOneSentence), so each
// invariant the shipped description holds, this one holds.
const StagedPluginDescriptionV22 = "Records each Claude Code tool call on this machine, in every project, once enabled, including: " +
	"the tool, the program a command runs (never its text), the paths it edits or may write and an edited " +
	"file's SHA-256, the hosts it names, the directory it ran in, the project's root and the transcript " +
	"path, and how it ended. In a Git repository whose root holds go.mod, it also runs pgraph in the " +
	"background at session start and each time Claude finishes a reply: the go tool, offline, loads the Go code and the packages it " +
	"imports, and the names of the code's packages and functions, of the functions they call or are called by and of the types " +
	"they embed, imported ones included, with the SHA-256 of each of the code's files, go to .pgraph/ there (git-ignored; delete it to " +
	"forget them). In a Git repository holding a Go module or a Python project, a hook also writes a .rashomon folder there " +
	"at session start and each time Claude finishes a reply: graph.json, written once for you to review and commit; graph.jsonl, " +
	"built again when HEAD moves, and removed where graph.json is gone; and a .gitignore naming graph.jsonl, knowledge/ and the " +
	"temporary files a write cut short leaves. In a repository indexed with rashomon graph index, it also keeps what each edit of a file in a language its index reads " +
	"declares (names and their lines, doc lines, calls and imports) in its store until purged. Adds short factual notes " +
	"to the agent's context, such as a test that passed earlier and fails now; you see each one, and they go " +
	"to your model provider with the conversation. " +
	"PreToolUse refuses a call before it runs where a trusted hard-control spec rule blocks it and, once you run " +
	"rashomon shield on (the shield ships off), where the shield names it as destructive, in the main agent, in subagents " +
	"and in claude -p alike; Stop asks for one continuation turn when open gates, rules, conflicts or deterministic " +
	"guardrails remain unmet. " +
	"Never stores your prompts, command text, tool output beyond a test summary's counts, " +
	"file contents or a spec file's text (of a spec, only its digest and its rules' ids, and, where " +
	"edits are kept, the paths, patterns and symbols named by the rules each edit is checked against), and sends nothing " +
	"itself. Ships disabled: enabling it is your consent to the above, and " +
	"disabling it in /plugin stops all of it. Full list of what it keeps: " +
	"https://github.com/altrace-ai/rashomon#what-it-records-and-what-it-never-stores"

// stagedParagraphsV22 is defaultParagraphs with screen 22's three steer
// paragraphs, and how many it rewrote: fewer than stagedParagraphCount says a
// screen-21 paragraph this file names has moved under it.
func stagedParagraphsV22() ([]Paragraph, int) {
	ps := defaultParagraphs()
	done := 0
	for i, p := range ps {
		if p.Owner != OwnerSteer {
			continue
		}
		switch {
		case p.Cite == CiteSection1 && p.Text == stagedSection1Was:
			ps[i].Text = stagedSection1V22
		case p.Cite == CiteSection3 && strings.Count(p.Text, stagedSection3Was) == 1:
			ps[i].Text = strings.Replace(p.Text, stagedSection3Was, stagedSection3V22, 1)
		case p.Cite == CiteShort:
			ps[i].Text = stagedShortSteerV22
		default:
			continue
		}
		done++
	}
	return ps, done
}

// StagedParagraphsV22 is the screen's text at screen 22: defaultParagraphs
// with the hook entries' paragraph (section 1), the sentence on blocking in
// the notes' paragraph (section 3) and the short screen's notes paragraph
// saying what PreToolUse refuses and what Stop asks for. Every other
// paragraph is screen 21's, in its place.
func StagedParagraphsV22() []Paragraph {
	ps, _ := stagedParagraphsV22()
	return ps
}

// StagedUpdateEntriesV22 is the update block's table at screen 22:
// UpdateEntries with the one row screen 22 adds, after the last LINE row, so
// its line prints last in the block and the rows that print nothing still
// follow every row that prints.
func StagedUpdateEntriesV22() []UpdateEntry {
	enforce := UpdateEntry{Kind: KindAct, Key: "enforce-subagents-and-stop-22", First: StagedScopeVersion, Class: UpdateLine,
		Line: StagedLineEnforce22, Cite: "screen 22: Ruling 2B/3A PreToolUse refusal in subagents/-p and C4 Stop hold"}
	entries := UpdateEntries()
	at := 0
	for i, e := range entries {
		if e.Class == UpdateLine {
			at = i + 1
		}
	}
	out := make([]UpdateEntry, 0, len(entries)+1)
	out = append(out, entries[:at]...)
	out = append(out, enforce)
	return append(out, entries[at:]...)
}

// StagedUpdateLinesV22 is UpdateLines over StagedUpdateEntriesV22: the block a
// store whose highest screen on file is onFile is shown at screen 22, nil
// where no line is owed.
func StagedUpdateLinesV22(onFile int) []string {
	var lines []string
	seen := map[string]bool{}
	for _, e := range StagedUpdateEntriesV22() {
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

// StagedInventoryV22 is Default at screen 22: its ScopeVersion and its
// paragraphs, every row of the inventory otherwise as Default gives it. It is
// an error where a paragraph screen 22 rewrites is no longer the screen-21
// one this file names, so a staged screen is never one with an old sentence
// left in it.
func StagedInventoryV22() (Inventory, error) {
	inv, err := Default()
	if err != nil {
		return Inventory{}, err
	}
	ps, done := stagedParagraphsV22()
	if done != stagedParagraphCount {
		return Inventory{}, fmt.Errorf("disclose: screen %d rewrites %d steer paragraphs and found %d of them as screen %d words them",
			StagedScopeVersion, stagedParagraphCount, done, ScopeVersion)
	}
	inv.ScopeVersion = StagedScopeVersion
	inv.Paragraphs = ps
	return inv, nil
}

// StagedScopeTextPinV22 is the digest scopeTextPins holds for screen 22: the
// sha256, in hex, of every screen paragraph and unit paragraph of
// StagedInventoryV22, in order, each field kept apart by a separator no text
// holds, which is scopepin_test.go's scopeTextDigest over that inventory.
func StagedScopeTextPinV22() (string, error) {
	inv, err := StagedInventoryV22()
	if err != nil {
		return "", err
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
	return hex.EncodeToString(sum[:]), nil
}
