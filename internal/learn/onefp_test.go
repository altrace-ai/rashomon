package learn

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/internal/episode"
	"github.com/altrace-ai/rashomon/internal/trace"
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

func keysOf(t *testing.T, root string) []string {
	t.Helper()
	rows, err := readEpisodeRows(filepath.Join(root, DirLearn, project, FileEpisodes))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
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
		!strings.Contains(out.String(), "the rule that names a failure changed: transcripts are read from the start\n") {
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

// TestOneFP_ALessonOfAnOlderKeyHoldsNoTrialSlot (one-fp1): no session can move
// the tier of a lesson whose key an earlier rule made, so five of them, first
// approved, would keep every later lesson from ever being given. A proven
// preventive one fires on its act as before.
func TestOneFP_ALessonOfAnOlderKeyHoldsNoTrialSlot(t *testing.T) {
	now := episode.Key{V: episode.KeyVersion, Kind: episode.ActFailure, FP: "ab", FPV: episode.FingerprintVersion}
	old := now
	old.FPV = 2
	var a Active
	for i := 0; i < MaxProbation; i++ {
		a.Lessons = append(a.Lessons, Lesson{ID: fmt.Sprint("old", i), Tier: TierProbation, ApprovedUnixMS: int64(1 + i), Key: &old,
			Mode: []string{ModeCorrective, ModePreventive}[i%2]})
	}
	a.Lessons = append(a.Lessons, Lesson{ID: "new", Tier: TierProbation, ApprovedUnixMS: 99, Key: &now, Mode: ModeCorrective},
		Lesson{ID: "proven-act", Tier: TierProven, ApprovedUnixMS: 1, Key: &old, Mode: ModePreventive},
		Lesson{ID: "proven-failure", Tier: TierProven, ApprovedUnixMS: 1, Key: &old, Mode: ModeCorrective})
	if got, want := lessonIDs(OnTrial(a)), "proven-act=proven new=probation"; got != want {
		t.Errorf("on trial: %s\nwant %s", got, want)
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
		rows, err := readEpisodeRows(filepath.Join(root, DirLearn, project, FileEpisodes))
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(rows, func(r episodeRow) bool { return r.Session == src[1].Session })
		if i < 0 || !rows[i].resolved() || rows[i].Template != "" || res.Resolved != 1 {
			t.Errorf("%s: %+v, rows %+v", name, res, rows)
		}
	}
}

// TestOneFP_APairOfAnOlderKeyIsNotLabelled (one-fp1): no failure read now has
// the key, so "confirmed" would say the mistake stayed away unseen.
func TestOneFP_APairOfAnOlderKeyIsNotLabelled(t *testing.T) {
	k := episode.Key{V: episode.KeyVersion, Kind: episode.ActFailure, FP: "ab", FPV: 2}
	rows, left := PairRows([]Lesson{{ID: "l1", Key: &k}}, nil, PairSession{ID: "s", Shown: []Shown{{Key: "l1", AfterSeq: 1}}, Steps: make([]trace.Step, 1), Seqs: []int64{1}})
	if len(rows) != 0 || len(left) != 1 || left[0].Why != WhyOldKey {
		t.Errorf("rows %v, left %v", rows, left)
	}
}
