package learn

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/episode"
	"github.com/altrace-ai/rashomon/v2/internal/secretshape"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// Wording (docs/autosteer/LEARNING.md, section 5.3): the default text of a
// mined lesson is a statement of fact filled from its key. A person's own
// agent may reword it, outside this binary, which makes no connection:
//
//  1. Propose writes requests/<lesson>.json, the episodes and the template
//     text of a proposed lesson, with a digest of what it asks.
//  2. A skill has the person's agent write responses/<lesson>.json, the
//     digest copied into it.
//  3. Ingest reads each response, takes it only where the digest is that of
//     the lesson's request as it would be written now, and puts its text
//     through Message's checks. The lesson stays at proposed: a person still
//     approves it at a terminal. A response taken is removed, its text now
//     the lesson's; one refused is left.

// textSourceModel marks a lesson whose text a response reworded.
const textSourceModel = "model"

// ByModel reports whether a model wrote the lesson's text: a response Ingest
// took, or a row of a lessons file that says so.
func (ls Lesson) ByModel() bool { return ls.TextSource == textSourceModel }

// textSourceOf is what an imported row, or a bundle, keeps of who wrote its
// text: that a model did, which a file is believed about since it only adds a
// caution, and nothing else it may say.
func textSourceOf(ls Lesson) string {
	if !ls.ByModel() {
		return ""
	}
	return textSourceModel
}

const (
	requestSchema = "rashomon.learn.request/2"
	// requestEpisodes is the most episodes one request carries.
	requestEpisodes = 5
)

// requestRules is what a request tells the writer of the response.
const requestRules = "Write one sentence of fact about what was observed. " +
	"No commands, no second person, no secrets, no hosts or addresses. " +
	"Answer with one JSON object in the file named by respond_with: " +
	`"lesson" and "digest", each copied from this request unchanged, ` +
	`and "text", your sentence. An answer with another digest is not taken.`

// staleAnswer is the refusal of a response that does not carry the digest of
// the lesson's request as it is now.
const staleAnswer = "the answer does not carry the digest of this lesson's current request; " +
	"run `rashomon learn propose` and answer the new request"

// noRequest is the refusal of a response for a lesson with no episodes kept,
// an imported one: Propose writes no request for it.
const noRequest = "the lesson has no episodes kept here, so there is no request to answer"

type requestEpisode struct {
	Template string   `json:"template,omitempty"`
	Added    []string `json:"added,omitempty"`
	Removed  []string `json:"removed,omitempty"`
}

type requestFile struct {
	Schema      string           `json:"schema"`
	Lesson      string           `json:"lesson"`
	Digest      string           `json:"digest"`
	Template    string           `json:"template"`
	Rules       string           `json:"rules"`
	MaxBytes    int              `json:"max_bytes"`
	ResponseTo  string           `json:"respond_with"`
	Episodes    []requestEpisode `json:"episodes"`
	EpisodeKept int              `json:"episodes_kept"`
}

type responseFile struct {
	Lesson string `json:"lesson"`
	Digest string `json:"digest"`
	Text   string `json:"text"`
}

// ProposeResult is what a run of Propose did.
type ProposeResult struct {
	// Written names the lessons a request was written for; NoEpisodes counts
	// proposed lessons that kept none (imported ones); Barred names those
	// whose request was secret-shaped and was not written.
	Written    []string
	NoEpisodes int
	Barred     []string
	// Requests and Responses are the folders the requests were written to
	// and the answers are read from.
	Requests, Responses string
}

// Propose writes a request for each proposed lesson that has episodes kept
// (episodes.ndjson), or for the one named by id, which must be proposed and
// have some. Only ReplaceKept writes, so each request passed the secret check
// and the folder's cap. That check reads a secret by its shape or by the name
// before it, and a plain word typed on a command line has neither, so what a
// request says of an episode is masked first (replaymask.go).
func Propose(l *Ledger, id string) (ProposeResult, error) {
	res := ProposeResult{Requests: filepath.Join(l.dir, DirRequests), Responses: filepath.Join(l.dir, DirResponses)}
	if l.readOnly {
		return res, ErrReadOnly
	}
	var want []Lesson
	for _, ls := range l.file.Lessons {
		if ls.Tier != TierProposed || id != "" && ls.ID != id {
			continue
		}
		want = append(want, ls)
	}
	if id != "" && len(want) == 0 {
		if l.index(id) < 0 {
			return res, fmt.Errorf("learn: no lesson %q", id)
		}
		return res, fmt.Errorf("learn: lesson %q is not at proposed, so its wording is not asked for", id)
	}
	if len(want) == 0 {
		return res, nil
	}
	src, err := l.requestSource()
	if err != nil {
		return res, err
	}
	for _, ls := range want {
		req, ok := src.request(ls)
		if !ok {
			if id != "" {
				return res, fmt.Errorf("learn: lesson %q has no episodes kept, so there is nothing to ask about", id)
			}
			res.NoEpisodes++
			continue
		}
		err = l.writeRequest(req)
		switch {
		case errors.Is(err, slot.ErrSecretShaped):
			res.Barred = append(res.Barred, ls.ID)
		case err != nil:
			return res, err
		default:
			res.Written = append(res.Written, ls.ID)
		}
	}
	return res, nil
}

// requestSource is what a lesson's request is made of besides the lesson:
// the episodes kept, and the key its digest is under. Propose writes from it
// and Ingest makes the request again from it, so the two cannot differ.
type requestSource struct {
	key            []byte
	byKey          map[episode.Key][]episodeRow
	shared, stated map[episode.Key]string
}

func (l *Ledger) requestSource() (requestSource, error) {
	src := requestSource{byKey: map[episode.Key][]episodeRow{}, stated: map[episode.Key]string{}}
	rows, err := readEpisodeRows(filepath.Join(l.dir, FileEpisodes))
	if err != nil {
		return src, err
	}
	if src.key, err = ensureKey(filepath.Join(l.root, DirLearn, FileKey)); err != nil {
		return src, err
	}
	// A lesson's episodes are the rows of its key. Found by the id a key comes
	// to, they were also given to any row that carried that id, and a shared
	// file's row can carry any id.
	src.shared = sharedTemplates(rows)
	for _, r := range rows {
		src.byKey[r.Key] = append(src.byKey[r.Key], r)
	}
	for _, c := range rowCandidates(rows, src.shared) {
		src.stated[c.Key] = c.Text
	}
	return src, nil
}

// request is ls's request as it would be written now, false where ls has no
// episodes kept.
func (s requestSource) request(ls Lesson) (requestFile, bool) {
	var eps []episodeRow
	if ls.Key != nil {
		eps = s.byKey[*ls.Key]
	}
	if len(eps) == 0 {
		return requestFile{}, false
	}
	req := requestFile{
		Schema: requestSchema, Lesson: ls.ID, Template: requestTemplate(ls, s.stated, s.shared),
		Rules: requestRules, MaxBytes: store.MaxSteerTextBytes,
		ResponseTo: DirResponses + "/" + ls.ID + ".json", EpisodeKept: len(eps),
	}
	// A model reads the request, so an episode is given as the replay would
	// print it: the template every row of its key prints, and the words a run
	// added or removed as the lists let them through.
	for _, r := range eps[:min(len(eps), requestEpisodes)] {
		req.Episodes = append(req.Episodes, requestEpisode{Template: s.shared[r.Key], Added: maskAdded(r.Added), Removed: maskAdded(r.Removed)})
	}
	req.Digest = requestDigest(s.key, ls, req)
	return req, true
}

// requestDigest is what a response must carry back: the lesson's id, its
// text as it is now, and the template and episodes req shows. The text is in
// it beside the template, since a request for a tainted lesson makes its
// template again from the episodes, which a rewording does not change. That
// text is then in no request, so the digest is an HMAC under the learner's
// key: a reader of the request cannot try words against it. The count of
// episodes kept is left out, so mining one more past those shown turns an
// answer away only where it changes a template or the lesson's statement.
func requestDigest(key []byte, ls Lesson, req requestFile) string {
	// Strings and lists of strings: Marshal has no error to give.
	b, _ := json.Marshal([]any{requestSchema, ls.ID, ls.Text, req.Template, req.Episodes})
	m := hmac.New(sha256.New, key)
	m.Write(b)
	return hex.EncodeToString(m.Sum(nil))[:digestLen]
}

// digestLen is the characters of a digest: 64 bits, which no two requests of
// one lesson share by chance, and under the length from which the secret check
// (secretshape) reads a run as random, so a request holds nothing shaped like
// a secret.
const digestLen = 16

// writeRequest writes req whole, under the secret check of a kept file.
func (l *Ledger) writeRequest(req requestFile) error {
	b, err := json.MarshalIndent(req, "", " ")
	if err != nil {
		return err
	}
	return ReplaceKept(l.root, l.project, DirRequests+"/"+req.Lesson+".json", append(b, '\n'))
}

// requestTemplate is the text a request gives as the lesson's own. A model
// reads the request, so for a lesson whose text no person has cleared
// (IsTainted: a tool printed it, a shared file or a pack brought it, an agent
// reworded it) the text is made again here, of the lesson's key and the rows
// kept under it: the statement the miner makes of them (stated), or, where
// the rows no longer make a candidate, what the key and its template alone
// say. The row's own text is then in no request, whatever was written in it
// somewhere else. ls holds a key: Propose asks only for a lesson with rows.
func requestTemplate(ls Lesson, stated, shared map[episode.Key]string) string {
	if !ls.IsTainted() {
		return ls.Text
	}
	if text, ok := stated[*ls.Key]; ok {
		return text
	}
	return EpisodeText(*ls.Key, shared[*ls.Key], nil, nil)
}

// IngestRefusal is one response that was not taken: the lesson it names (the
// file's own name) and the reason, which never holds the response's text.
type IngestRefusal struct {
	ID, Reason string
}

// IngestResult is what a run of Ingest did.
type IngestResult struct {
	Applied   []string
	Unchanged []string
	Refused   []IngestRefusal
	// Removed names the lessons whose response was taken and its file
	// removed.
	Removed []string
}

// Ingest reads each file of responses/ and, for a proposed lesson of the same
// name, replaces the lesson's text with the response's once the text passes
// Message's checks, the secret check and the steer text cap. The lesson stays
// at proposed. A response must carry the digest of the lesson's request as it
// is now (requestDigest), so one written for an older request, or for another
// lesson, is not applied; one whose text is already the lesson's, put there by
// a model, asks for nothing and is taken whatever its digest. A response that
// fails is refused by its row, never its text, and its file is left.
// It saves l when it applied any. Applied names what was saved: with an error it
// names none, since nothing was. Only then are the files of the responses
// taken removed: left there, each later run would read one that answers a
// request the lesson has moved past.
func Ingest(l *Ledger) (IngestResult, error) {
	var res IngestResult
	if l.readOnly {
		return res, ErrReadOnly
	}
	dir := filepath.Join(l.dir, DirResponses)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return res, nil
	}
	if err != nil {
		return res, err
	}
	src, err := l.requestSource()
	if err != nil {
		return res, err
	}
	var taken []string
	for _, e := range entries {
		base, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !idForm(base) || !e.Type().IsRegular() {
			continue
		}
		reason, err := l.takeResponse(filepath.Join(dir, e.Name()), base, src, &res)
		if err != nil {
			res.Applied = nil
			return res, err
		}
		if reason != "" {
			res.Refused = append(res.Refused, IngestRefusal{ID: base, Reason: reason})
		} else {
			taken = append(taken, base)
		}
	}
	sort.Slice(res.Refused, func(i, j int) bool { return res.Refused[i].ID < res.Refused[j].ID })
	if len(res.Applied) > 0 {
		if err := l.Save(); err != nil {
			res.Applied = nil
			return res, err
		}
	}
	for _, id := range taken {
		// One that stays asks for nothing the next run would do.
		if os.Remove(filepath.Join(dir, id+".json")) == nil {
			res.Removed = append(res.Removed, id)
		}
	}
	return res, nil
}

// takeResponse applies one response file; a non-empty reason is its refusal.
func (l *Ledger) takeResponse(path, id string, src requestSource, res *IngestResult) (string, error) {
	b, _, over, err := readCapped(path, CapModelStep)
	if err != nil {
		return "", err
	}
	if over {
		return "the file is over its size cap", nil
	}
	var in responseFile
	if decode(b, &in) != nil {
		return "the file is not a response", nil
	}
	if in.Lesson != id {
		return "the file names another lesson than its own name", nil
	}
	i := l.index(id)
	switch {
	case i < 0:
		return "no such lesson here", nil
	case l.file.Lessons[i].Tier != TierProposed:
		return "the lesson is not at proposed", nil
	}
	text := strings.TrimSpace(in.Text)
	req, ok := src.request(l.file.Lessons[i])
	if !ok {
		return noRequest, nil
	}
	// The same answer again, after the first changed the text the digest is of:
	// there is nothing to ask of it, and its file goes.
	if l.file.Lessons[i].ByModel() && text != "" && text == l.file.Lessons[i].Text {
		res.Unchanged = append(res.Unchanged, id)
		return "", nil
	}
	if !hmac.Equal([]byte(in.Digest), []byte(req.Digest)) {
		return staleAnswer, nil
	}
	switch {
	case text == "":
		return "the text is empty", nil
	case len(text) > store.MaxSteerTextBytes:
		return fmt.Sprintf("the text is over %d bytes", store.MaxSteerTextBytes), nil
	case secretshape.Secretish(text):
		return "the text is secret-shaped", nil
	}
	// The reasons below are fixed sentences: the error of a check can quote
	// the word it refused, and a refusal never holds the text.
	if err := render.CheckTemplate(text); err != nil {
		if errors.Is(err, render.ErrNotAStatement) {
			return "the text is not a statement of fact: it holds an imperative or a second-person word", nil
		}
		return "the text breaks the render rules for a note", nil
	}
	next := l.file.Lessons[i]
	next.Text, next.TextSource = text, textSourceModel
	if _, err := Message(next); err != nil {
		return "the text cannot reach the agent: it fails the checks a lesson's text passes (characters, length, banned words, hosts)", nil
	}
	row := &l.file.Lessons[i]
	row.Text, row.TextSource = text, textSourceModel
	// Model-written text came from an agent that read tool output, so it is
	// tainted; what a person cleared, promoted, and measured was the old text (H2/M2/M3).
	row.Tainted = true
	row.TaintScrubbed, row.Scope, row.Holdout = false, "", nil
	l.resetEvidence(i, time.Now())
	res.Applied = append(res.Applied, id)
	return "", nil
}
