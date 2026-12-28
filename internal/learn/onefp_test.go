package learn

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/trace"
)

// bannerSources are n sessions, one a day, of a failure whose only line a run
// of the same act in the first session also printed when it passed.
func bannerSources(t *testing.T, n int) []MineSource {
	t.Helper()
	src := mineDir(t, n)
	for i := range src {
		at := replayT0.AddDate(0, 0, i)
		body := mineSession(src[i].Session, at)
		if i == 0 {
			body = strings.ReplaceAll(body, "all widgets ran", "Error: no such widget in the registry") + body
			body = strings.Replace(body, `"is_error":true`, `"is_error":false`, 1)
		}
		if err := os.WriteFile(src[i].Path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return src
}

func rowsUnder(t *testing.T, root string) []episodeRow {
	t.Helper()
	rows, err := readEpisodeRows(filepath.Join(root, DirLearn, project, FileEpisodes))
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func keysOf(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	for _, r := range rowsUnder(t, root) {
		out = append(out, fmt.Sprintf("%+v", r.Key))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// TestOneFP_HowTheHistoryIsSplitChangesNoKey (one-fp1, #411): sessions mined
// in one run, and split at a date into two runs with fresh stores, give one
// set of keys, though only one of the runs saw the line printed by a passing
// run. Break: key on the baseline.
func TestOneFP_HowTheHistoryIsSplitChangesNoKey(t *testing.T) {
	src := bannerSources(t, 4)
	one, early, late := t.TempDir(), t.TempDir(), t.TempDir()
	mineRun(t, one, src, MineOptions{})
	mineRun(t, early, src[:2], MineOptions{})
	mineRun(t, late, src[2:], MineOptions{})
	split := slices.Concat(keysOf(t, early), keysOf(t, late))
	slices.Sort(split)
	if got, want := slices.Compact(split), keysOf(t, one); !slices.Equal(got, want) || len(want) == 0 {
		t.Errorf("split %v, one run %v", got, want)
	}
}

// TestOneFP_ALinePassingRunsPrintMakesNoLesson (one-fp1): the key is kept and
// held back from the candidates, in the run that saw the passing output and in
// a later run that did not. With no passing run of the line it is proposed.
func TestOneFP_ALinePassingRunsPrintMakesNoLesson(t *testing.T) {
	src, root := bannerSources(t, 4), t.TempDir()
	// The second session's row is marked: the first run's baseline holds the
	// line by then. The later run sees no passing run of it.
	first := mineRun(t, root, src[:2], MineOptions{})
	later := mineRun(t, root, src[2:], MineOptions{})
	if first.Proposed != 0 || later.Proposed != 0 || later.Candidates != 0 {
		t.Errorf("a line passing runs print made a lesson: %+v then %+v", first, later)
	}
	if res := mineRun(t, t.TempDir(), mineDir(t, 4), MineOptions{}); res.Proposed != 1 {
		t.Errorf("the twin with no such passing run: %+v", res)
	}
}

// TestOneFP_ATranscriptReadAgainKeepsNoEpisodeUnderTwoKeys (one-fp1): a
// rewritten transcript, and marks of an earlier fingerprint rule, are read
// from the start; the rows of this rule are known, and a row of the earlier
// one makes no candidate.
func TestOneFP_ATranscriptReadAgainKeepsNoEpisodeUnderTwoKeys(t *testing.T) {
	src, root := mineDir(t, 3), t.TempDir()
	mineRun(t, root, src, MineOptions{})
	keys := keysOf(t, root)
	marks := filepath.Join(root, DirLearn, project, FileMarks)
	then := time.Now().Add(-48 * time.Hour)
	for _, s := range src {
		if err := os.Chtimes(s.Path, then, then); err != nil {
			t.Fatal(err)
		}
	}
	again := mineRun(t, root, src, MineOptions{})
	if again.Restarted != 3 || again.Episodes != 0 || again.Rekeyed || !slices.Equal(keysOf(t, root), keys) {
		t.Errorf("rewritten: %+v, keys %v", again, keysOf(t, root))
	}
	b, err := os.ReadFile(marks)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marks, []byte(strings.Replace(string(b), marksSchema, marksSchemaByRule, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	upgraded := mineRun(t, root, src, MineOptions{})
	var out strings.Builder
	if err := upgraded.Write(&out); err != nil {
		t.Fatal(err)
	}
	if !upgraded.Rekeyed || upgraded.Read != 3 || upgraded.Episodes != 0 || upgraded.Known != 3 ||
		!strings.Contains(out.String(), "the rule that names a failure changed: transcripts within --days N are read from the start\n") {
		t.Errorf("after the rule changed: %+v\n%s", upgraded, out.String())
	}
	if next := mineRun(t, root, src, MineOptions{}); next.Rekeyed || next.Unchanged != 3 {
		t.Errorf("the run after: %+v", next)
	}
}

// TestOneFP_ARowOfAnEarlierRuleMakesNoCandidate (one-fp1): three rows that
// pass the gate under this rule's version do not under the last one's.
func TestOneFP_ARowOfAnEarlierRuleMakesNoCandidate(t *testing.T) {
	for fpv, want := range map[int]int{episode.FingerprintVersion: 1, 2: 0} {
		var rows []episodeRow
		for i := 0; i < 3; i++ {
			rows = append(rows, episodeRow{ID: fmt.Sprint(i), Session: fmt.Sprint("s", i), AtUnix: replayT0.AddDate(0, 0, i).Unix(),
				Key: episode.Key{V: episode.KeyVersion, Kind: episode.ActFailure, FP: "ab", FPV: fpv}, Template: "no such widget"})
		}
		if got := len(rowCandidates(rows, map[episode.Key]string{rows[0].Key: "no such widget"})); got != want {
			t.Errorf("fpv %d: %d candidates, want %d", fpv, got, want)
		}
	}
}

// ofRule is a failure key whose fingerprint is of rule fpv.
func ofRule(fpv int) *episode.Key {
	return &episode.Key{V: episode.KeyVersion, Kind: episode.ActFailure, FP: "ab", FPV: fpv}
}

// TestOneFP_ALessonOfAnOlderKeyHoldsNoTrialSlot (one-fp1): no session can move
// the tier of a lesson whose key a rule this build does not know made, so five
// of them, first approved, would keep every later lesson from ever being
// given. A proven preventive one fires on its act as before.
func TestOneFP_ALessonOfAnOlderKeyHoldsNoTrialSlot(t *testing.T) {
	now, old := ofRule(episode.FingerprintVersion), ofRule(1)
	var a Active
	for i := 0; i < MaxProbation; i++ {
		a.Lessons = append(a.Lessons, Lesson{ID: fmt.Sprint("old", i), Tier: TierProbation, ApprovedUnixMS: int64(1 + i), Key: old,
			Mode: []string{ModeCorrective, ModePreventive}[i%2]})
	}
	a.Lessons = append(a.Lessons, Lesson{ID: "new", Tier: TierProbation, ApprovedUnixMS: 99, Key: now, Mode: ModeCorrective},
		Lesson{ID: "proven-act", Tier: TierProven, ApprovedUnixMS: 1, Key: old, Mode: ModePreventive},
		Lesson{ID: "proven-failure", Tier: TierProven, ApprovedUnixMS: 1, Key: old, Mode: ModeCorrective})
	if got, want := lessonIDs(OnTrial(a)), "proven-act=proven new=probation"; got != want {
		t.Errorf("on trial: %s\nwant %s", got, want)
	}
}

// TestOneFP_AVersionTwoLessonGivesWayAndStillFires (one-fp1): lessons of the
// version 2 rule, whose digest this build knows, stand behind every probation
// lesson of this rule however early they were approved, take the places those
// leave, and are Silent in no mode or tier.
func TestOneFP_AVersionTwoLessonGivesWayAndStillFires(t *testing.T) {
	trial := func(newer int) string {
		var a Active
		for i := 0; i < 3; i++ {
			a.Lessons = append(a.Lessons, Lesson{ID: fmt.Sprint("two", i), Tier: TierProbation, ApprovedUnixMS: int64(1 + i), Key: ofRule(2), Mode: ModeCorrective})
		}
		for i := 0; i < newer; i++ {
			a.Lessons = append(a.Lessons, Lesson{ID: fmt.Sprint("three", i), Tier: TierProbation, ApprovedUnixMS: int64(90 + i), Key: ofRule(3), Mode: ModeCorrective})
		}
		return strings.ReplaceAll(lessonIDs(OnTrial(a)), "="+string(TierProbation), "")
	}
	for newer, want := range map[int]string{
		0: "two0 two1 two2",
		3: "three0 three1 three2 two0 two1",
		5: "three0 three1 three2 three3 three4",
	} {
		if got := trial(newer); got != want {
			t.Errorf("%d lessons of this rule: on trial %q, want %q", newer, got, want)
		}
	}
	for _, mode := range []string{ModeCorrective, ModePreventive} {
		for _, tier := range []Tier{TierProposed, TierProbation, TierProven} {
			if (Lesson{Key: ofRule(2), Mode: mode, Tier: tier}).Silent() {
				t.Errorf("a version 2 %s lesson at %s is silent", mode, tier)
			}
		}
	}
}

// TestOneFP_AVersionTwoLessonIsNotProposedAgain (one-fp1): a ledger that holds
// the lesson a version 2 build mined of a mistake is given no second one for
// it, in the run that reads the transcripts and in a later run that has the
// rows alone, though the command typed a word of the error's line, which the
// row's own template hides. The lesson that is there keeps its mode and the
// run says so. A version 2 lesson of another line stands for nothing. Break:
// look for the key this build makes alone.
func TestOneFP_AVersionTwoLessonIsNotProposedAgain(t *testing.T) {
	const errLine = "Error: no such widgets in the registry"
	src := mineDir(t, 3)
	for i := range src {
		body := strings.ReplaceAll(mineSession(src[i].Session, replayT0.AddDate(0, 0, i)), "Error: no such widget in the registry", errLine)
		if err := os.WriteFile(src[i].Path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fresh := t.TempDir()
	if res := mineRun(t, fresh, src, MineOptions{}); res.Proposed != 1 {
		t.Fatalf("premise: %+v", res)
	}
	if tmpl := rowsUnder(t, fresh)[0].Template; strings.Contains(tmpl, "widgets") {
		t.Fatalf("premise: the row's template %q holds the word the command typed", tmpl)
	}
	mined := open(t, fresh, t0).Lessons()[0]
	for line, dup := range map[string]bool{"Error no such widgets in the registry": true, "Error no such gadget in the registry": false} {
		key := *mined.Key
		key.FPV = 2
		key.FP, _ = episode.DigestFor(2, line)
		root := t.TempDir()
		l := open(t, root, t0)
		in, err := json.Marshal(lessonsFile{Schema: l.file.Schema, Lessons: []Lesson{{ID: "from-two", Text: "Widgets fail.", Key: &key, Mode: ModePreventive}}})
		if err != nil {
			t.Fatal(err)
		}
		if added, _, err := l.Import(bytes.NewReader(in), t0, ""); err != nil || added != 1 {
			t.Fatalf("import: %d, %v", added, err)
		}
		if err := l.Save(); err != nil {
			t.Fatal(err)
		}
		first := mineRun(t, root, src, MineOptions{Mode: ModeCorrective})
		later := mineRun(t, root, src, MineOptions{Mode: ModeCorrective})
		n := len(open(t, root, t0).Lessons())
		if dup && (first.Proposed+later.Proposed != 0 || first.Present != 1 || later.Present != 1 || first.ModeKept != 1 || later.ModeKept != 1 || n != 1) {
			t.Errorf("a second lesson for one mistake: %+v then %+v, %d lessons", first, later, n)
		}
		if !dup && (first.Proposed != 1 || n != 2) {
			t.Errorf("a lesson of another line stood for this one: %+v, %d lessons", first, n)
		}
	}
}

// TestOneFP_ARowKeepsTheOlderRulesOneName (one-fp1, #191): a row names its
// failure by the one line version 2 chose, and, for an episode that does not
// say which, by its own line as it was printed, before what the command typed
// is masked in it. Break: digest the masked line, or drop the choice.
func TestOneFP_ARowKeepsTheOlderRulesOneName(t *testing.T) {
	e := episode.Episode{Key: *ofRule(episode.FingerprintVersion), Template: "Error no such widgets here", Words: []string{"tool", "widgets"}}
	want, _ := episode.DigestFor(2, e.Template)
	if r := newEpisodeRow("s", e); r.OldFP != want || strings.Contains(r.Template, "widgets") {
		t.Errorf("a row of its own line: %+v, want old_fp %s", r, want)
	}
	e.OldFP, e.OldFPs = "0011223344556677", []string{want}
	if r := newEpisodeRow("s", e); r.OldFP != e.OldFP {
		t.Errorf("a row of the line chosen: %+v, want old_fp %s", r, e.OldFP)
	}
	if r := newEpisodeRow("s", episode.Episode{Key: episode.Key{Kind: episode.Correction}}); r.OldFP != "" {
		t.Errorf("a row with no fingerprint: %+v", r)
	}
}

// TestOneFP_VersionTwoExitCodeDoesNotMatchRealErrorLines (one-fp1, #191): a
// version 2 lesson keyed on the exit status that opens every failure stands for
// a failure that printed nothing else, and for no other of its act: one with an
// error's line is proposed beside it, and leaves its words as they were. Break:
// name a row by each line of the output.
func TestOneFP_VersionTwoExitCodeDoesNotMatchRealErrorLines(t *testing.T) {
	const old = `grep foo in the whole repository failed with "Exit code <*>" and the same kind of act was run again`
	for name, c := range map[string]struct {
		printed, line string
		stands        bool
	}{
		"an error's line": {`Exit code 1\nFAIL: timeout talking to db`, "FAIL timeout talking to db", false},
		"nothing else":    {`Exit code 1`, "Exit code <*>", true},
	} {
		src := mineDir(t, 3)
		for i := range src {
			body := strings.ReplaceAll(mineSession(src[i].Session, replayT0.AddDate(0, 0, i)), "Error: no such widget in the registry", c.printed)
			if err := os.WriteFile(src[i].Path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		fresh := t.TempDir()
		mineRun(t, fresh, src, MineOptions{})
		now := *open(t, fresh, t0).Lessons()[0].Key
		if fp, _ := episode.DigestFor(episode.FingerprintVersion, c.line); now.FP != fp {
			t.Fatalf("%s: premise: the failure is not keyed on %q", name, c.line)
		}
		two := now
		two.FPV = 2
		two.FP, _ = episode.DigestFor(2, "Exit code <*>")
		root := t.TempDir()
		l := open(t, root, t0)
		in, err := json.Marshal(lessonsFile{Schema: l.file.Schema, Lessons: []Lesson{{ID: "mined-old", Text: old, Key: &two, Mode: ModeCorrective}}})
		if err != nil {
			t.Fatal(err)
		}
		if added, _, err := l.Import(bytes.NewReader(in), t0, ""); err != nil || added != 1 {
			t.Fatalf("import: %d, %v", added, err)
		}
		if err := l.Save(); err != nil {
			t.Fatal(err)
		}
		res, got := mineRun(t, root, src, MineOptions{}), open(t, root, t0).Lessons()
		if c.stands {
			if res.Proposed != 0 || res.Present != 1 || len(got) != 1 || got[0].Text == old {
				t.Errorf("%s: %+v, lessons %+v; want the old one alone, refreshed", name, res, got)
			}
			continue
		}
		if res.Proposed != 1 || res.Present != 0 || len(got) != 2 {
			t.Fatalf("%s: %+v, %d lessons; want one proposed beside the old one", name, res, len(got))
		}
		for _, ls := range got {
			if ls.ID == "mined-old" && (ls.Text != old || *ls.Key != two) || ls.ID != "mined-old" && *ls.Key != now {
				t.Errorf("%s: %+v", name, ls)
			}
		}
	}
}

// TestOneFP_AnOldQuotedProposedLessonIsRefreshedAndApproves (one-fp1): a
// lesson an earlier build mined quotes the line and keeps its masks, which no
// approval takes. Mined again it is the same lesson, with this build's words
// where it is still proposed in the miner's; what a model wrote, and what a
// person approved, stays. Break: leave a lesson that is present as it is.
func TestOneFP_AnOldQuotedProposedLessonIsRefreshedAndApproves(t *testing.T) {
	const old = `pytest in the whole repository failed with "ValueError: ledger <*>" and the same kind of act was run again`
	src, fresh := mineDir(t, 3), t.TempDir()
	mineRun(t, fresh, src, MineOptions{})
	mined := open(t, fresh, t0).Lessons()[0]
	two := *mined.Key
	two.FPV = 2
	two.FP, _ = episode.DigestFor(2, "Error no such widget in the registry")
	for name, c := range map[string]struct {
		id        string
		key       episode.Key
		source    string
		tier      Tier
		refreshed bool
	}{
		"version 2, proposed":  {"mined-old", two, "", TierProposed, true},
		"this rule, proposed":  {mined.ID, *mined.Key, "", TierProposed, true},
		"a model's words":      {"mined-old", two, textSourceModel, TierProposed, false},
		"approved on its text": {"mined-old", two, "", TierProbation, false},
	} {
		root := t.TempDir()
		l := open(t, root, t0)
		in, err := json.Marshal(lessonsFile{Schema: l.file.Schema, Lessons: []Lesson{{ID: c.id, Text: old, Key: &c.key, Mode: ModePreventive, TextSource: c.source}}})
		if err != nil {
			t.Fatal(err)
		}
		if added, _, err := l.Import(bytes.NewReader(in), t0, ""); err != nil || added != 1 {
			t.Fatalf("import: %d, %v", added, err)
		}
		if l.file.Lessons[0].Tier = c.tier; c.tier != TierProposed {
			l.file.Lessons[0].ApprovedUnixMS = t0.UnixMilli()
		}
		if err := l.Save(); err != nil {
			t.Fatal(err)
		}
		if _, err := Message(l.Lessons()[0]); err == nil {
			t.Fatal("premise: the old text can be approved")
		}
		res := mineRun(t, root, src, MineOptions{})
		got := open(t, root, t0).Lessons()
		if res.Present != 1 || res.Proposed != 0 || len(got) != 1 {
			t.Fatalf("%s: %+v, %d lessons", name, res, len(got))
		}
		want := old
		if c.refreshed {
			want = mined.Text
		}
		if got[0].Text != want || got[0].Tier != c.tier || got[0].TextSource != c.source || *got[0].Key != c.key {
			t.Errorf("%s: %+v, want the text %q", name, got[0], want)
		}
		if _, err := Message(got[0]); (err == nil) != c.refreshed {
			t.Errorf("%s: can be sent: %v", name, err)
		}
	}
}

// TestOneFP_AFixReadLaterIsKeptWhereTheLineIsMarked (one-fp1): an episode kept
// open is resolved by the run that reads its fix, though that run saw a passing
// run print the line, or an earlier one did; and a line once marked stays so.
func TestOneFP_AFixReadLaterIsKeptWhereTheLineIsMarked(t *testing.T) {
	const errLine = "Error: no such widget in the registry"
	for name, markedFirst := range map[string]bool{"marked by the run that reads the fix": false, "marked by the first run": true} {
		src, root := mineDir(t, 2), t.TempDir()
		banner := strings.ReplaceAll(mineSession(src[0].Session, replayT0), errLine, "Error: another widget is broken")
		banner = strings.ReplaceAll(banner, "all widgets ran", errLine)
		whole := mineTwice(src[1].Session, replayT0.AddDate(0, 0, 1), "tool run widgets", "tool run widgets --all", errLine)
		open := strings.Join(strings.SplitAfter(whole, "\n")[:4], "")
		put := func(i int, body string) {
			if err := os.WriteFile(src[i].Path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		put(0, banner)
		put(1, open)
		first, second := src[1:], src
		if markedFirst {
			first, second = src, src[1:]
		}
		mineRun(t, root, first, MineOptions{})
		put(1, whole)
		res := mineRun(t, root, second, MineOptions{})
		rows := rowsUnder(t, root)
		i := slices.IndexFunc(rows, func(r episodeRow) bool { return r.Session == src[1].Session })
		if i < 0 || !rows[i].resolved() || rows[i].Template != "" || res.Resolved != 1 {
			t.Errorf("%s: %+v, rows %+v", name, res, rows)
		}
	}
}

// TestOneFP_APairOfAnOlderKeyIsNotLabelled (one-fp1): no failure read now has
// a key of a rule this build does not know, so "confirmed" would say the
// mistake stayed away unseen.
func TestOneFP_APairOfAnOlderKeyIsNotLabelled(t *testing.T) {
	rows, left := PairRows([]Lesson{{ID: "l1", Key: ofRule(1)}}, nil, PairSession{ID: "s", Shown: []Shown{{Key: "l1", AfterSeq: 1}}, Steps: make([]trace.Step, 1), Seqs: []int64{1}})
	if len(rows) != 0 || len(left) != 1 || left[0].Why != WhyOldKey {
		t.Errorf("rows %v, left %v", rows, left)
	}
}

// ranAt is one run of an act recorded in dir, its call and its result.
func ranAt(dir, id string, failed bool) []trace.Step {
	out := "3 passed"
	if failed {
		out = "Error: no such widget in the registry"
	}
	return []trace.Step{
		{Kind: trace.Call, Cwd: dir, Call: &trace.CallStep{ID: id, Class: trace.ActExec, Command: "tool run widgets"}},
		{Kind: trace.Result, Cwd: dir, Result: &trace.ResultStep{CallID: id, Failed: failed, Output: out}},
	}
}

// seqRange is the seqs 1 to n, one per step.
func seqRange(n int) []int64 {
	out := make([]int64, n)
	for i := range out {
		out[i] = int64(i + 1)
	}
	return out
}

// TestMineAny_APairIsReadInEveryCheckout (mine-any1): with Holds a pair's
// opportunities are those of every checkout of the repository and of no other
// directory, a repeat in one outranks a pass in another, and the evidence is
// the step of the session that shows it.
func TestMineAny_APairIsReadInEveryCheckout(t *testing.T) {
	steps := slices.Concat(ranAt("/w", "1", true), ranAt("/w", "2", false), ranAt("/else", "3", true), ranAt("/else", "4", false),
		ranAt("/wt", "5", true), ranAt("/wt", "6", false))
	k := episode.Detect(steps[:4], DetectOptions("/w", nil))[0].Key
	seqs := seqRange(12)
	holds := func(cwd string) string { return map[string]string{"/w": "/w", "/wt": "/wt"}[cwd] }
	for name, c := range map[string]struct {
		steps         int
		label         steer.Label
		opportunities int
		evidence      int
	}{
		"a repeat in the worktree": {12, steer.LabelRefuted, 3, 10},
		"a repeat elsewhere":       {8, steer.LabelConfirmed, 1, 3},
	} {
		rows, left := PairRows([]Lesson{{ID: "l1", Key: &k, Mode: ModeCorrective}}, nil, PairSession{ID: "s", Shown: []Shown{{Key: "l1", AfterSeq: 2}},
			Steps: steps[:c.steps], Seqs: seqs[:c.steps], Root: "/w", Holds: holds, Closed: true})
		if len(left) != 0 || len(rows) != 1 || rows[0].Label != c.label || rows[0].Opportunities != c.opportunities || rows[0].EvidenceSeq != c.evidence {
			t.Errorf("%s: rows %+v, left %v; want %s, %d opportunities, shown at %d", name, rows, left, c.label, c.opportunities, c.evidence)
		}
	}
}

// TestOneFP_AVersionTwoPairIsLabelled (one-fp1): a pair whose lesson a version
// 2 build keyed is judged by that rule's digest of what the session printed:
// refuted where the mistake was made again, confirmed where the act passed.
func TestOneFP_AVersionTwoPairIsLabelled(t *testing.T) {
	for want, again := range map[steer.Label]bool{steer.LabelRefuted: true, steer.LabelConfirmed: false} {
		steps := slices.Concat(ranAt("", "1", true), ranAt("", "2", false), ranAt("", "3", again), ranAt("", "4", false))
		eps := episode.Detect(steps, DetectOptions("", nil))
		i := slices.IndexFunc(eps, func(e episode.Episode) bool { return e.Key.Kind == episode.ActFailure })
		if i < 0 {
			t.Fatalf("premise: %+v", eps)
		}
		key := eps[i].Key
		key.FPV = 2
		key.FP, _ = episode.DigestFor(2, eps[i].Template)
		seqs := seqRange(8)
		rows, left := PairRows([]Lesson{{ID: "l1", Key: &key, Mode: ModeCorrective}}, nil,
			PairSession{ID: "s", Shown: []Shown{{Key: "l1", AfterSeq: 2}}, Steps: steps, Seqs: seqs, Options: DetectOptions("", nil), Closed: true})
		if len(left) != 0 || len(rows) != 1 || rows[0].Label != want {
			t.Errorf("want %s: rows %+v, left %v", want, rows, left)
		}
	}
}
