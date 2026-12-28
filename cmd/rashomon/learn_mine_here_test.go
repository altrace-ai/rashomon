package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/xray"
)

// hereRecords writes a transcript a record at a time, each with the directory
// it names.
type hereRecords struct {
	session string
	at      time.Time
	n       int
	text    strings.Builder
}

func (h *hereRecords) rec(typ, dir, body string) {
	h.n++
	cwd := ""
	if dir != "" {
		cwd = fmt.Sprintf(`"cwd":%q,`, dir)
	}
	fmt.Fprintf(&h.text, `{"type":%q,"sessionId":%q,"timestamp":%q,%s"message":{"content":%s}}`+"\n",
		typ, h.session, h.at.Add(time.Duration(h.n)*time.Second).Format(time.RFC3339), cwd, body)
}

func (h *hereRecords) call(dir, id string) {
	h.rec("assistant", dir, `[{"type":"tool_use","id":"`+id+`","name":"Bash","input":{"command":"tool run ./src/widgets.go"}}]`)
}

func (h *hereRecords) result(dir, id string, bad bool) {
	out := "all widgets ran"
	if bad {
		out = "Error: no such widget in the registry"
	}
	h.rec("user", dir, fmt.Sprintf(`[{"type":"tool_result","tool_use_id":%q,"is_error":%t,"content":%q}]`, id, bad, out))
}

// fails and passes are a whole call recorded in dir.
func (h *hereRecords) fails(dir string)  { h.whole(dir, true) }
func (h *hereRecords) passes(dir string) { h.whole(dir, false) }

func (h *hereRecords) whole(dir string, bad bool) {
	id := fmt.Sprintf("c%d", h.n)
	h.call(dir, id)
	h.result(dir, id, bad)
}

func hereSession(name string, fill func(h *hereRecords)) string {
	h := &hereRecords{session: name, at: time.Now().UTC().Add(-time.Hour)}
	fill(h)
	return h.text.String()
}

// emptyRepo is mineRepo with no session in it.
func emptyRepo(t *testing.T) string {
	t.Helper()
	root := mineRepo(t)
	if err := os.RemoveAll(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects")); err != nil {
		t.Fatal(err)
	}
	return root
}

func makeDirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// linkWorktree makes dir a linked worktree of root as git records one.
func linkWorktree(t *testing.T, root, dir, name string) {
	t.Helper()
	admin := filepath.Join(root, ".git", "worktrees", name)
	putFiles(t, admin, map[string]string{"gitdir": filepath.Join(dir, ".git") + "\n", "commondir": "../..\n", "HEAD": "ref: refs/heads/" + name + "\n"})
	putFiles(t, dir, map[string]string{".git": "gitdir: " + admin + "\n"})
}

// TestLearnMine_OnlyWorkRecordedHereIsMined: of a session begun here, a step
// recorded elsewhere is no part of any episode, a failure and its fix are not
// joined across the trip, and a call's result goes by the call's directory.
// Break: mine every step; join the runs; place a result by its own directory.
func TestLearnMine_OnlyWorkRecordedHereIsMined(t *testing.T) {
	const away = "/elsewhere"
	for name, c := range map[string]struct {
		fill func(h *hereRecords, root string)
		kept string
	}{
		"all here":             {func(h *hereRecords, r string) { h.fails(r); h.passes(r) }, "1 new episodes kept"},
		"all elsewhere":        {func(h *hereRecords, r string) { h.passes(r); h.fails(away); h.passes(away) }, "0 new episodes kept"},
		"fixed elsewhere":      {func(h *hereRecords, r string) { h.fails(r); h.passes(away) }, "0 new episodes kept"},
		"failed elsewhere":     {func(h *hereRecords, r string) { h.passes(r); h.fails(away); h.passes(r) }, "0 new episodes kept"},
		"fixed after a trip":   {func(h *hereRecords, r string) { h.fails(r); h.passes(away); h.passes(r) }, "0 new episodes kept"},
		"out and back":         {func(h *hereRecords, r string) { h.passes(away); h.fails(r); h.passes(r) }, "1 new episodes kept"},
		"nested clone":         {func(h *hereRecords, r string) { h.fails(r + "/vendor/lib"); h.passes(r + "/vendor/lib") }, "0 new episodes kept"},
		"no directory":         {func(h *hereRecords, r string) { h.fails(r); h.passes("") }, "1 new episodes kept"},
		"result recorded away": {func(h *hereRecords, r string) { h.call(r, "a"); h.result(away, "a", true); h.passes(r) }, "1 new episodes kept"},
		"result recorded back": {func(h *hereRecords, r string) { h.call(away, "a"); h.result(r, "a", true); h.passes(r) }, "0 new episodes kept"},
	} {
		t.Run(name, func(t *testing.T) {
			root := emptyRepo(t)
			makeDirs(t, filepath.Join(root, "vendor", "lib", ".git"))
			putSession(t, "s", root, hereSession("s", func(h *hereRecords) { h.passes(root); c.fill(h, root) }))
			has(t, mined(t), "1 transcripts: 1 read", c.kept)
		})
	}
}

// TestLearnMine_ALinkedWorktreeIsThisProject: a session begun in a linked
// worktree, beside the checkout or inside it, is mined, from the checkout and
// from the worktree, its paths from the worktree it was in; a failure in one
// checkout is not fixed by a pass in another.
// Break: take the root alone for the repository; place paths from the root;
// keep one run across checkouts.
func TestLearnMine_ALinkedWorktreeIsThisProject(t *testing.T) {
	root := emptyRepo(t)
	beside, inside := root+"-wt", filepath.Join(root, ".trees", "in")
	linkWorktree(t, root, beside, "wt")
	linkWorktree(t, root, inside, "in")
	for name, dir := range map[string]string{"main": root, "beside": beside, "inside": inside} {
		below := filepath.Join(dir, "api")
		makeDirs(t, below)
		putSession(t, name, below, hereSession(name, func(h *hereRecords) { h.fails(below); h.passes(below) }))
	}
	putSession(t, "across", root, hereSession("across", func(h *hereRecords) { h.fails(root); h.passes(beside) }))
	has(t, mined(t), "4 transcripts: 4 read", "3 new episodes kept")
	if rows := rowsKept(t); strings.Count(rows, `"dir":"api/src"`) != 3 {
		t.Errorf("the three are not placed alike:\n%s", rows)
	}
	t.Chdir(beside)
	has(t, mined(t), "4 transcripts:")
}

// TestLearnMine_ACheckoutSpelledInAnotherCaseIsThisOne: on a disk that does not
// tell the case of letters apart, a session that spells the checkout so is this
// project's, and work it did under both spellings is one stay. Break: compare
// the spellings.
func TestLearnMine_ACheckoutSpelledInAnotherCaseIsThisOne(t *testing.T) {
	root := emptyRepo(t)
	other := filepath.Join(filepath.Dir(root), strings.ToUpper(filepath.Base(root)))
	if !xray.SameDir(root, other) {
		t.Skip("this disk tells the case of letters apart")
	}
	makeDirs(t, filepath.Join(root, "api"))
	putSession(t, "own", other, hereSession("own", func(h *hereRecords) { h.fails(other); h.passes(other) }))
	putSession(t, "both", other, hereSession("both", func(h *hereRecords) { h.fails(other); h.passes(root) }))
	below := filepath.Join(other, "api")
	putSession(t, "below", below, hereSession("below", func(h *hereRecords) { h.fails(below); h.passes(below) }))
	has(t, mined(t), "3 transcripts: 3 read", "3 new episodes kept")
	if rows := rowsKept(t); !strings.Contains(rows, `"dir":"api/src"`) {
		t.Errorf("the session begun below is not placed from the checkout:\n%s", rows)
	}
}

// TestLearnMine_ASessionBegunAtHomeIsNotOpened pins what this build does not
// count, and the line that says so.
func TestLearnMine_ASessionBegunAtHomeIsNotOpened(t *testing.T) {
	root := emptyRepo(t)
	home := filepath.Dir(root)
	putSession(t, "home", home, hereSession("home", func(h *hereRecords) { h.fails(root); h.passes(root) }))
	has(t, mined(t), "0 transcripts: 0 read", "0 new episodes kept",
		"1 transcripts begun elsewhere were not mined: any work here in them is not counted\n")
}

// TestLearnMine_ANeighboursTranscriptIsNotOpened: a folder named for a sibling
// that shares the name's start, or for a clone inside the checkout, is not
// opened: one that cannot be read is not counted unreadable. One named for a
// directory that is gone is opened, and its record says whose it is.
// Break: open every folder that goes on after the checkout's name.
func TestLearnMine_ANeighboursTranscriptIsNotOpened(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads a file of mode 0")
	}
	root := emptyRepo(t)
	nested := filepath.Join(root, "vendor", "lib")
	makeDirs(t, root+"-2", filepath.Join(nested, ".git"), filepath.Join(nested, "pkg"))
	for name, dir := range map[string]string{"sibling": root + "-2", "below-sibling": filepath.Join(root+"-2", "x"), "nested": nested, "deeper": filepath.Join(nested, "pkg")} {
		putSession(t, name, dir, "{}\n")
		p := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "projects", claudeProjectDir(dir), name+".jsonl")
		if err := os.Chmod(p, 0); err != nil {
			t.Fatal(err)
		}
	}
	gone := filepath.Join(root, "gone")
	putSession(t, "gone", gone, hereSession("gone", func(h *hereRecords) { h.fails(gone); h.passes(gone) }))
	out := mined(t)
	has(t, out, "1 transcripts: 1 read", "1 new episodes kept", "4 transcripts begun elsewhere were not mined")
	if strings.Contains(out, "could not be read") {
		t.Errorf("a neighbour's transcript was opened:\n%s", out)
	}
}

// TestLearnMine_AGrownTranscriptIsReadForWorkHere: a transcript with no work
// here is read again once it grows, and only what it grew by counts.
func TestLearnMine_AGrownTranscriptIsReadForWorkHere(t *testing.T) {
	root := emptyRepo(t)
	h := &hereRecords{session: "g", at: time.Now().UTC().Add(-time.Hour)}
	h.passes(root)
	h.fails("/elsewhere")
	h.passes("/elsewhere")
	putSession(t, "g", root, h.text.String())
	has(t, mined(t), "1 transcripts: 1 read", "0 new episodes kept")
	has(t, mined(t), "1 transcripts: 0 read, 1 with nothing new")
	h.fails(root)
	h.passes(root)
	putSession(t, "g", root, h.text.String())
	has(t, mined(t), "1 transcripts: 1 read", "1 new episodes kept")
}

// TestLearnMine_AFailureAfterATripIsNotLookBack: what was read before the mark
// is counted within each stay here, so a short second stay's own failures are
// new, though the first stay was longer. Break: count over the transcript.
func TestLearnMine_AFailureAfterATripIsNotLookBack(t *testing.T) {
	root := emptyRepo(t)
	h := &hereRecords{session: "g", at: time.Now().UTC().Add(-time.Hour)}
	for i := 0; i < 4; i++ {
		h.passes(root)
	}
	h.passes("/elsewhere")
	putSession(t, "g", root, h.text.String())
	has(t, mined(t), "1 transcripts: 1 read", "0 new episodes kept")
	h.fails(root)
	h.fails(root)
	putSession(t, "g", root, h.text.String())
	has(t, mined(t), "1 transcripts: 1 read", "1 new episodes kept")
}

// TestLearnMine_ASpentBudgetLeavesTheRestForLater: the next run mines what
// the last one left, by the same rule.
func TestLearnMine_ASpentBudgetLeavesTheRestForLater(t *testing.T) {
	root := emptyRepo(t)
	for _, name := range []string{"a", "b"} {
		putSession(t, name, root, hereSession(name, func(h *hereRecords) { h.fails(root); h.passes(root) }))
	}
	has(t, mined(t, "--budget", "1ns"), "1 new episodes kept", "1 not read to the end")
	has(t, mined(t), "1 new episodes kept")
}

// TestLearnMine_ForEveryAgentTheSameRecordsCount: the sessions --agent reads
// are mined by the same rule, and from a linked worktree they are the
// repository's. Break: give those sessions no rule, so every step is mined.
func TestLearnMine_ForEveryAgentTheSameRecordsCount(t *testing.T) {
	root := emptyRepo(t)
	beside := root + "-wt"
	linkWorktree(t, root, beside, "wt")
	putSession(t, "away", root, hereSession("away", func(h *hereRecords) { h.passes(root); h.fails("/elsewhere"); h.passes("/elsewhere") }))
	putSession(t, "here", root, hereSession("here", func(h *hereRecords) { h.fails(root); h.passes(root) }))
	home := filepath.Join(filepath.Dir(root), "home")
	makeDirs(t, home)
	if err := os.Symlink(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Chdir(beside)
	has(t, mined(t, "--agent", "all"), "2 transcripts: 2 read", "1 new episodes kept")
}
