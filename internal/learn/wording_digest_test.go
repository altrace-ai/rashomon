package learn

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/episode"
)

// A response is applied only to the request it answered: the request carries a
// digest of what it asks, and Ingest makes it again from the ledger and the
// episodes as they are.

// twoAsked is a ledger of two proposed lessons, one and two, each with its own
// episode, and their requests written.
func twoAsked(t *testing.T, tainted bool) *Ledger {
	t.Helper()
	l := open(t, t.TempDir(), t0)
	var rows []byte
	for _, id := range []string{"one", "two"} {
		k := episode.Key{V: 1, Detail: id}
		l.file.Lessons = append(l.file.Lessons, Lesson{ID: id, Tier: TierProposed, Text: "Widgets fail.", Key: &k, Tainted: tainted})
		b, err := json.Marshal(episodeRow{ID: "row-" + id, Session: "s0", Key: k, Added: []string{"-a"}})
		if err != nil {
			t.Fatal(err)
		}
		rows = append(append(rows, b...), '\n')
	}
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.dir, FileEpisodes), rows, 0o600); err != nil {
		t.Fatal(err)
	}
	if res, err := Propose(l, ""); err != nil || len(res.Written) != 2 {
		t.Fatalf("propose: %+v, %v", res, err)
	}
	return l
}

func askedDigest(t *testing.T, l *Ledger, id string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(l.dir, DirRequests, id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var req requestFile
	if err := decode(b, &req); err != nil || len(req.Digest) != digestLen {
		t.Fatalf("request: %v, digest %q", err, req.Digest)
	}
	return req.Digest
}

// answer writes id's response and returns its path.
func answer(t *testing.T, l *Ledger, id, digest, text string) string {
	t.Helper()
	b, err := json.Marshal(responseFile{Lesson: id, Digest: digest, Text: text})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(l.dir, DirResponses, id+".json")
	if err := putWhole(path, b); err != nil {
		t.Fatal(err)
	}
	return path
}

// refusedStale ingests and wants id alone refused as stale: its text kept and
// its file left.
func refusedStale(t *testing.T, l *Ledger, id, path string) {
	t.Helper()
	before := rowOf(t, l, id).Text
	res, err := Ingest(l)
	if err != nil || len(res.Applied) != 0 || len(res.Removed) != 0 || len(res.Refused) != 1 || res.Refused[0] != (IngestRefusal{ID: id, Reason: staleAnswer}) {
		t.Fatalf("ingest: %+v, %v, want %s refused as stale", res, err, id)
	}
	if got := rowOf(t, l, id).Text; got != before {
		t.Errorf("text %q, want it kept %q", got, before)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("a refused response's file: %v, want it left", err)
	}
}

func TestIngest_TakesAnAnswerToTheCurrentRequestAndRemovesIt(t *testing.T) {
	l := twoAsked(t, false)
	path := answer(t, l, "one", askedDigest(t, l, "one"), "Widgets fail when stale.")
	res, err := Ingest(l)
	if err != nil || len(res.Applied) != 1 || len(res.Removed) != 1 || len(res.Refused) != 0 {
		t.Fatalf("ingest: %+v, %v", res, err)
	}
	if ls := rowOf(t, l, "one"); ls.Text != "Widgets fail when stale." || !ls.ByModel() {
		t.Errorf("lesson: %+v", ls)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a taken response's file: %v, want it gone", err)
	}
	if res, err = Ingest(l); err != nil || len(res.Applied)+len(res.Unchanged)+len(res.Refused)+len(res.Removed) != 0 {
		t.Errorf("a second ingest: %+v, %v, want nothing read", res, err)
	}
}

// The words a model already put there ask for nothing, so the same answer
// again, whose digest the first one's rewording made stale, is unchanged and
// its file is taken. Another text under that digest is refused as stale, and so
// is the lesson's own text where no model wrote it.
func TestIngest_AlreadyAppliedModelWordingIsUnchangedBeforeStaleDigest(t *testing.T) {
	l := twoAsked(t, false)
	old := askedDigest(t, l, "one")
	answer(t, l, "one", old, "Widgets fail when stale.")
	if res, err := Ingest(l); err != nil || len(res.Applied) != 1 {
		t.Fatalf("ingest: %+v, %v", res, err)
	}
	path := answer(t, l, "one", old, "  Widgets fail when stale.\n")
	if res, err := Ingest(l); err != nil || len(res.Unchanged) != 1 || len(res.Removed) != 1 || len(res.Applied)+len(res.Refused) != 0 {
		t.Errorf("the same words again: %+v, %v, want unchanged and removed", res, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the file of the same words: %v, want it gone", err)
	}
	refusedStale(t, l, "one", answer(t, l, "one", old, "Widgets break."))
	other := twoAsked(t, false)
	refusedStale(t, other, "two", answer(t, other, "two", "", "Widgets fail."))
}

// The same words for a request written after the rewording change nothing, and
// the file is still taken.
func TestIngest_TheSameWordsAreUnchangedAndRemoved(t *testing.T) {
	l := twoAsked(t, false)
	answer(t, l, "one", askedDigest(t, l, "one"), "Widgets fail when stale.")
	if res, err := Ingest(l); err != nil || len(res.Applied) != 1 {
		t.Fatalf("ingest: %+v, %v", res, err)
	}
	if _, err := Propose(l, "one"); err != nil {
		t.Fatal(err)
	}
	answer(t, l, "one", askedDigest(t, l, "one"), "Widgets fail when stale.")
	if res, err := Ingest(l); err != nil || len(res.Unchanged) != 1 || len(res.Removed) != 1 || len(res.Applied) != 0 {
		t.Errorf("ingest: %+v, %v", res, err)
	}
}

func TestIngest_RefusesAnAnswerWithNoDigest(t *testing.T) {
	l := twoAsked(t, false)
	refusedStale(t, l, "one", answer(t, l, "one", "", "Widgets fail when stale."))
}

func TestIngest_RefusesTheDigestOfAnotherLesson(t *testing.T) {
	l := twoAsked(t, false)
	refusedStale(t, l, "one", answer(t, l, "one", askedDigest(t, l, "two"), "Widgets fail when stale."))
}

// A tainted lesson's request makes its template again from the episodes, so
// only the text under the digest tells that it was reworded.
func TestIngest_RefusesAnAnswerOlderThanARewording(t *testing.T) {
	for _, tainted := range []bool{false, true} {
		l := twoAsked(t, tainted)
		old := askedDigest(t, l, "one")
		l.file.Lessons[l.index("one")].Text = "Widgets fail twice."
		refusedStale(t, l, "one", answer(t, l, "one", old, "Widgets fail when stale."))
	}
}

func TestIngest_RefusesAnAnswerOlderThanTheEpisodes(t *testing.T) {
	l := twoAsked(t, false)
	old := askedDigest(t, l, "one")
	keepOneMore(t, l, "one", "row-new")
	refusedStale(t, l, "one", answer(t, l, "one", old, "Widgets fail when stale."))
}

// keepOneMore keeps one more episode of id's lesson, as a later mine does.
func keepOneMore(t *testing.T, l *Ledger, id, row string) {
	t.Helper()
	b, err := json.Marshal(episodeRow{ID: row, Session: "s1", Key: *rowOf(t, l, id).Key, Added: []string{"-v"}})
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(l.dir, FileEpisodes), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// An episode past the ones the request shows, which changes no template, asks
// nothing new, so the answer on its way is taken.
func TestIngest_TakesAnAnswerThoughOneMoreEpisodeIsKept(t *testing.T) {
	l := twoAsked(t, false)
	for i := 1; i < requestEpisodes; i++ {
		keepOneMore(t, l, "one", fmt.Sprint("row-", i))
	}
	if _, err := Propose(l, "one"); err != nil {
		t.Fatal(err)
	}
	digest := askedDigest(t, l, "one")
	keepOneMore(t, l, "one", "row-past")
	answer(t, l, "one", digest, "Widgets fail when stale.")
	if res, err := Ingest(l); err != nil || len(res.Applied) != 1 {
		t.Errorf("ingest: %+v, %v, want one applied", res, err)
	}
}

// Nothing was saved, so the answer is still to be read: its file stays.
func TestIngest_ASaveThatIsRefusedLeavesTheAnswer(t *testing.T) {
	l := twoAsked(t, false)
	path := answer(t, l, "one", askedDigest(t, l, "one"), "Widgets fail when stale.")
	other := open(t, l.root, t1)
	if err := other.Approve("two", t1); err != nil {
		t.Fatal(err)
	}
	if err := other.Save(); err != nil {
		t.Fatal(err)
	}
	if res, err := Ingest(l); !errors.Is(err, ErrStale) || len(res.Applied) != 0 || len(res.Removed) != 0 {
		t.Errorf("ingest: %+v, %v, want ErrStale, none applied and none removed", res, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the answer's file: %v, want it left", err)
	}
}

// An imported lesson keeps no episodes here, so Propose writes no request for
// it, and the refusal does not send the person to it.
func TestIngest_SaysWhereThereIsNoRequestToAnswer(t *testing.T) {
	l := open(t, t.TempDir(), t0)
	importText(t, l, twoLessons)
	path := answer(t, l, "npm-ci", "", "Widgets fail when stale.")
	res, err := Ingest(l)
	if err != nil || len(res.Applied) != 0 || len(res.Refused) != 1 || res.Refused[0] != (IngestRefusal{ID: "npm-ci", Reason: noRequest}) {
		t.Errorf("ingest: %+v, %v, want one refused as having no request", res, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the refused response's file: %v, want it left", err)
	}
}

// The digest is keyed: the request of the same lesson in another store, whose
// key differs, carries another, so a reader cannot make one from words.
func TestPropose_TheDigestIsUnderTheLearnersKey(t *testing.T) {
	a, b := twoAsked(t, false), twoAsked(t, false)
	if askedDigest(t, a, "one") == askedDigest(t, b, "one") {
		t.Error("two stores made one digest of one request")
	}
}

// An imported row keeps that a model wrote it, and no other claim of who did.
func TestImport_KeepsThatAModelWroteTheText(t *testing.T) {
	l := open(t, t.TempDir(), t0)
	in := `{"schema":"lessons/1","lessons":[{"id":"by-model","text":"Widgets fail.","text_source":"model"},` +
		`{"id":"by-person","text":"Widgets break.","text_source":"human"}]}`
	if added, _, err := l.Import(strings.NewReader(in), t0, ""); err != nil || added != 2 {
		t.Fatalf("import: %d, %v", added, err)
	}
	if got := rowOf(t, l, "by-model"); !got.ByModel() {
		t.Errorf("the row forgot: %+v", got)
	}
	if got := rowOf(t, l, "by-person"); got.TextSource != "" {
		t.Errorf("text source %q, want none", got.TextSource)
	}
}
