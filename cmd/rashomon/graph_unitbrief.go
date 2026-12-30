package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/events"
	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/graph/lang"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/intent"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// The unit-brief file (W-M2.3 hook half, card m2-unitbrief-hook1 D2, D3).
// The prompt hook writes each unit's brief, as UnitBrief bound it, to
// graph.UnitBriefFileName in the session's unit-brief directory; the post
// hook of the first edit in that unit reads it back and renders it through
// engine.Rebind, the same bind and deliver that rendered it. The file holds
// the bound facts and the counts bind left, never rendered text, since text
// cannot become a Message again; every string in it is one bind already
// screened and cut, so it holds no free text and needs no _cut marker.
const (
	unitBriefVersion = 1
	// maxUnitBriefBytes caps the file: the writer refuses a brief that
	// encodes over it and the reader reads at most one byte more.
	// TestUnitBrief_MaxShapedBriefIsUnderTheCap pins the largest brief
	// deliver keeps under it.
	maxUnitBriefBytes = 8 << 10
)

// unitBriefFile is the file's closed shape at version 1: its header, then
// its lines, the last key, as unitBriefDigest reads them.
type unitBriefFile struct {
	unitBriefHead
	Lines []unitBriefLine `json:"lines"`
}

// unitBriefHead is every field of the file but its lines. Rev is a commit:
// graphBrief reads the index at its commit, never at an overlay. Prompt is
// the prompt id the brief was written under, never the prompt's words:
// UnitBrief takes none.
type unitBriefHead struct {
	V      int        `json:"v"`
	Unit   graph.ID   `json:"unit"`
	First  graph.ID   `json:"first"`
	Tier   graph.Tier `json:"tier"`
	Rev    string     `json:"rev"`
	Prompt string     `json:"prompt"`
}

// unitBriefScan is a file read in the file's closed shape with its lines
// value kept raw, unread: what the post judges a held brief by before it
// decodes one it may not say (ruling 05:35 (3)). brief reads the lines.
type unitBriefScan struct {
	unitBriefHead
	Lines json.RawMessage `json:"lines"`
}

// unitBriefLine is one kept line: its key, its one fact under the field of
// its kind, and the counts bind left beyond the items it lists
// (slot.GraphLine.More). The field that is set is the line's kind, so no
// separate kind word can disagree with it.
type unitBriefLine struct {
	Key       graph.ID            `json:"key"`
	Code      *slot.CodeFact      `json:"code,omitempty"`
	Table     *slot.TableFact     `json:"table,omitempty"`
	Contract  *slot.ContractFact  `json:"contract,omitempty"`
	Knowledge *slot.KnowledgeFact `json:"knowledge,omitempty"`
	Unit      *slot.UnitFact      `json:"unit,omitempty"`
	NotKnown  *slot.NotKnownFact  `json:"not_known,omitempty"`
	More      slot.Counts         `json:"more"`
}

// storedUnitBrief is a unit-brief file read back: the brief Rebind renders
// from its lines, and the unit, first row, tier and prompt id it was
// written under. The brief's Prompt and Tokens stay empty.
type storedUnitBrief struct {
	engine.Brief
	Unit, First graph.ID
	Tier        graph.Tier
	PromptID    string
}

// unitBriefLineOf is l's stored form.
func unitBriefLineOf(l engine.Line) unitBriefLine {
	out := unitBriefLine{Key: l.Key, More: l.Slot.More()}
	if f, ok := l.Slot.Code(); ok {
		out.Code = &f
	}
	if f, ok := l.Slot.Table(); ok {
		out.Table = &f
	}
	if f, ok := l.Slot.Contract(); ok {
		out.Contract = &f
	}
	if f, ok := l.Slot.Knowledge(); ok {
		out.Knowledge = &f
	}
	if f, ok := l.Slot.Unit(); ok {
		out.Unit = &f
	}
	if f, ok := l.Slot.NotKnown(); ok {
		out.NotKnown = &f
	}
	return out
}

// slot is the line its fact builds, through the fact's own constructor,
// and how many facts the stored line holds; the line stands only when that
// is one. The counts are the caller's to restore.
func (l unitBriefLine) slot() (slot.GraphLine, int) {
	var out slot.GraphLine
	n := 0
	if l.Code != nil {
		out, n = slot.NewCodeLine(*l.Code), n+1
	}
	if l.Table != nil {
		out, n = slot.NewTableLine(*l.Table), n+1
	}
	if l.Contract != nil {
		out, n = slot.NewContractLine(*l.Contract), n+1
	}
	if l.Knowledge != nil {
		out, n = slot.NewKnowledgeLine(*l.Knowledge), n+1
	}
	if l.Unit != nil {
		out, n = slot.NewUnitLine(*l.Unit), n+1
	}
	if l.NotKnown != nil {
		out, n = slot.NewNotKnownLine(*l.NotKnown), n+1
	}
	return out, n
}

// checkUnitBriefHeader is whether unit and first name the brief whose first
// keyed line is firstKey: both global ids of one repository, first that
// line's, and tier one of the graph's tiers. The finding the post hook
// builds names first as its source, so a header that names another row is
// refused rather than cited.
func checkUnitBriefHeader(unit, first graph.ID, tier graph.Tier, firstKey graph.ID) error {
	urid, _, ok := graph.SplitGlobal(unit)
	if !ok {
		return fmt.Errorf("unit brief: unit %q is not a global id", unit)
	}
	frid, local, ok := graph.SplitGlobal(first)
	if !ok || frid != urid {
		return fmt.Errorf("unit brief: first row %q is not of the unit's repository", first)
	}
	if local != firstKey {
		return fmt.Errorf("unit brief: first row %q is not the brief's first line %q", first, firstKey)
	}
	switch tier {
	case graph.Proven, graph.Algorithmic, graph.Declared, graph.Observed, graph.Inferred:
		return nil
	}
	return fmt.Errorf("unit brief: tier %q", tier)
}

// encodeUnitBrief is b's file: its kept lines (b.Lines[:b.Kept]) in order
// under the header. It refuses, with no bytes, what the reader could not
// render back as b: an empty brief; a brief at an overlay revision, which
// the reader would take for a commit; a brief with seeds or a
// neighborhood, which the template's binding carries and Rebind sets
// neither of (a prompt brief); a header that does not name b; a line with
// no fact; and a file over maxUnitBriefBytes.
func encodeUnitBrief(b engine.Brief, unit, first graph.ID, tier graph.Tier, promptID string) ([]byte, error) {
	switch {
	case b.Empty():
		return nil, errors.New("unit brief: empty")
	case b.Rev.Kind != graph.RevKindCommit:
		return nil, fmt.Errorf("unit brief: rev %s is not a commit", b.Rev)
	case len(b.Seeds) != 0 || b.Neighborhood != 0:
		return nil, errors.New("unit brief: a brief with seeds or a neighborhood")
	}
	if err := checkUnitBriefHeader(unit, first, tier, b.FirstKey()); err != nil {
		return nil, err
	}
	f := unitBriefFile{unitBriefHead: unitBriefHead{V: unitBriefVersion, Unit: unit, First: first, Tier: tier, Rev: b.Rev.Commit, Prompt: promptID}}
	for i, l := range b.Lines[:b.Kept] {
		sl := unitBriefLineOf(l)
		if _, n := sl.slot(); n != 1 {
			return nil, fmt.Errorf("unit brief: line %d holds %d facts", i+1, n)
		}
		f.Lines = append(f.Lines, sl)
	}
	data, err := json.Marshal(f)
	if err != nil {
		return nil, err
	}
	if len(data) > maxUnitBriefBytes {
		return nil, fmt.Errorf("unit brief: %d B, over the cap %d", len(data), maxUnitBriefBytes)
	}
	return data, nil
}

// decodeUnitBrief decodes data into v in the file's closed shape: at most
// maxUnitBriefBytes, checked before the decoder sees it, no field v does
// not name, one value and nothing after it. It is the file's one JSON
// decode, of the file's object (scanUnitBrief) and then of a fresh file's
// lines value (unitBriefScan.brief), and RES-5's named exception for this
// file (res5Allowed): rashomon's own file under the store root, capped, in
// a closed shape.
func decodeUnitBrief(data []byte, v any) error {
	if len(data) > maxUnitBriefBytes {
		return fmt.Errorf("unit brief: %d B, over the cap %d", len(data), maxUnitBriefBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("unit brief: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("unit brief: data after the value")
	}
	return nil
}

// scanUnitBrief is the file data holds read to its header, its lines value
// raw and unread. A file over the cap, with a field the shape does not
// name, with anything after its one object, or of another version, is an
// error.
func scanUnitBrief(data []byte) (unitBriefScan, error) {
	var sc unitBriefScan
	if err := decodeUnitBrief(data, &sc); err != nil {
		return unitBriefScan{}, err
	}
	if sc.V != unitBriefVersion {
		return unitBriefScan{}, fmt.Errorf("unit brief: version %d", sc.V)
	}
	return sc, nil
}

// brief is the brief the scanned file holds, rendered by engine.Rebind. A
// file with no line, with a field no line names, with a line of no fact or
// two, with a line that bind refuses, changes, or that deliver no longer
// renders, or with a header that does not name the brief, is an error: a
// miss, never a different brief.
func (sc unitBriefScan) brief() (storedUnitBrief, error) {
	var stored []unitBriefLine
	if len(sc.Lines) != 0 {
		if err := decodeUnitBrief(sc.Lines, &stored); err != nil {
			return storedUnitBrief{}, err
		}
	}
	if len(stored) == 0 {
		return storedUnitBrief{}, errors.New("unit brief: no line")
	}
	f := unitBriefFile{unitBriefHead: sc.unitBriefHead, Lines: stored}
	lines := make([]engine.Line, 0, len(f.Lines))
	for i, sl := range f.Lines {
		s, n := sl.slot()
		if n != 1 {
			return storedUnitBrief{}, fmt.Errorf("unit brief: line %d holds %d facts", i+1, n)
		}
		lines = append(lines, engine.Line{Key: sl.Key, Slot: s.WithMore(sl.More)})
	}
	b := engine.Rebind(graph.RevCommit(f.Rev), lines)
	if b.Kept != len(f.Lines) {
		return storedUnitBrief{}, fmt.Errorf("unit brief: %d of %d lines render", b.Kept, len(f.Lines))
	}
	// A stored line is bind's own output, and bind is idempotent on it, so
	// it rebinds to itself. bind keeps what passes a check and counts or
	// blanks the rest rather than refuse the line, so a line it changed was
	// not one it wrote: a file another writer made, or one a tightened
	// screen now reads differently.
	for i, l := range b.Lines {
		if !reflect.DeepEqual(unitBriefLineOf(l), f.Lines[i]) {
			return storedUnitBrief{}, fmt.Errorf("unit brief: line %d is not as bind leaves it", i+1)
		}
	}
	if err := checkUnitBriefHeader(f.Unit, f.First, f.Tier, b.FirstKey()); err != nil {
		return storedUnitBrief{}, err
	}
	return storedUnitBrief{Brief: b, Unit: f.Unit, First: f.First, Tier: f.Tier, PromptID: f.Prompt}, nil
}

// unitBriefLinesKey opens the lines value, the last key encodeUnitBrief
// writes. No JSON string holds an unescaped quote, so its first match in a
// file is the key and never a value before it.
const unitBriefLinesKey = `,"lines":`

// unitBriefDigest names a stored brief by its bound facts, as blast's key
// names its callers (ruling 03:58 (2)): the first 12 hex of the SHA-256 of
// the raw lines value, the bytes after the first unitBriefLinesKey up to,
// not including, the closing brace that is the file's last byte. The header
// (unit, first, tier, rev, prompt) is outside it, so a later prompt that
// writes the same facts names the same brief; the steer line carries the
// rev in its own slot. A reader holding only the file and SHA-256 computes
// the same value. Bytes with no lines value, or not ending on the brace,
// name no brief.
func unitBriefDigest(data []byte) (string, error) {
	i := bytes.Index(data, []byte(unitBriefLinesKey))
	if i < 0 || data[len(data)-1] != '}' {
		return "", errors.New("unit brief: no lines value to digest")
	}
	sum := sha256.Sum256(data[i+len(unitBriefLinesKey) : len(data)-1])
	return hex.EncodeToString(sum[:6]), nil
}

// readUnitBrief is the file at path scanned (scanUnitBrief), and its
// bytes, which name it (unitBriefDigest), reading at most one byte over the
// cap, so an oversized file is refused without being read whole. A
// missing, unreadable, over-cap or torn file is an error the caller counts
// as a miss; the scan's brief reads its lines.
func readUnitBrief(path string) (unitBriefScan, []byte, error) {
	f, err := regfile.Open(path) // a named pipe is a miss, not a wait
	if err != nil {
		return unitBriefScan{}, nil, err
	}
	defer f.Close() //nolint:errcheck // read-only
	data, err := io.ReadAll(io.LimitReader(f, maxUnitBriefBytes+1))
	if err != nil {
		return unitBriefScan{}, nil, err
	}
	sc, err := scanUnitBrief(data)
	return sc, data, err
}

// writeUnitBrief writes data to path, 0600, through a temporary file in
// path's directory renamed over it, making the directories 0700, so a
// reader finds the whole file or the one before it. It does not sync,
// unlike writeShareFile: the file is a cache whose torn or lost form the
// reader refuses as a miss, so the prompt hook writing up to eight of them
// pays no fsync for a durability nothing reads.
func writeUnitBrief(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, graph.UnitBriefTempPattern)
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name()) //nolint:errcheck // best effort cleanup
	}
	return err
}

// maxUnitBriefs caps the unit briefs one prompt stores (D1).
const maxUnitBriefs = 8

// briefUnits is the units b's keyed lines lie in (unitOf), each once, in
// line order, at most maxUnitBriefs. Every line counts, kept or cut at the
// brief's cap, since each was selected for the prompt; a keyless line (the
// not-known line) names no unit.
func briefUnits(s graph.Reader, rev graph.Rev, b engine.Brief) []graph.ID {
	var units []graph.ID
	for _, l := range b.Lines {
		if len(units) == maxUnitBriefs {
			break
		}
		if l.Key == "" {
			continue
		}
		if u := unitOf(s, rev, l.Key); u != "" && !slices.Contains(units, u) {
			units = append(units, u)
		}
	}
	return units
}

// writeUnitBriefs stores, for each unit of the prompt brief b (briefUnits),
// the brief engine.UnitBrief gives the first write in it, for the post hook
// of that write to read (D1, D4): under the session's unit-brief directory
// by graph.UnitBriefFileName of the index root and the unit. Only where the
// store's record scope is v5 and the store holds the session-content marker,
// the post read's own gate, so a prompt below v5 reads no marker and an
// unconsented one pays one marker read, and neither builds a UnitBrief. An empty unit
// brief writes no file, and a later prompt's brief for a unit replaces the
// file. A write that fails is left: the post counts the absent file as a
// miss. v5 is the store's record scope at v5, as graphBriefWith read it.
//
// Behind the same gate, in the same directory and through the same writer,
// the session keeps the index's head (graph.IndexHeadFileName, indexHeadFile)
// at every prompt, so the post of a write in a checkout with no saved index
// reads the repository and commit the briefs are of; and an index built for
// the session (s.ri.Auto) whose prompt named no unit keeps the briefs of its
// first maxUnitBriefs units, so the first edit finds one whatever the prompt
// was. s is the view the briefs are read through, with what it may not show
// held, and the index as the provider opened it (s.ri), which decides which
// files and reads each brief (index.RepoIndex.SyncSessionArtifacts) with no
// copy of it made here; their bytes and the write are this file's. root and
// rev are that index's own.
func writeUnitBriefs(storeRoot, sessionID, promptID, root, repo string, s sessionView, rev graph.Rev, b engine.Brief, opt engine.Options, v5 bool) {
	if storeRoot == "" || !v5 || !store.SessionContentMarker(storeRoot) {
		return
	}
	s.ri.SyncSessionArtifacts(index.ArtifactSyncRequest{StoreRoot: storeRoot, SessionID: sessionID, Reader: s, Prompt: b, Options: opt,
		Units: briefUnits(s, rev, b), MaxUnits: maxUnitBriefs,
		EncodeHead: func(h graph.Header, auto bool) ([]byte, error) {
			return json.Marshal(indexHeadFile{V: index.IndexHeadVersion, Repo: repo, Commit: rev.Commit, Auto: auto, Producers: h.Producers})
		},
		EncodeUnit: func(unit, first graph.ID, tier graph.Tier, ub engine.Brief) ([]byte, error) {
			return encodeUnitBrief(ub, graph.GlobalID(repo, unit), graph.GlobalID(repo, first), tier, promptID)
		},
		WriteUnitFile: writeUnitBrief})
}

// indexHeadFile is the session's index head at version 1
// (index.IndexHeadVersion), a closed shape: the repository and commit of the
// index the session's briefs were read from, whether it was built for the
// session (auto) or read from the saved file, and the producer that read each
// language. It holds no path and no word of a file.
type indexHeadFile struct {
	V         int               `json:"v"`
	Repo      string            `json:"repo"`
	Commit    string            `json:"commit"`
	Auto      bool              `json:"auto"`
	Producers map[string]string `json:"producers"`
}

// unitBriefKeyPrefix opens a unit brief's steer key: the prefix, the
// unit's global id, "@", and the brief's digest (format v2, ruling 03:58).
const unitBriefKeyPrefix = "unitbrief:"

// unitBriefJoin is the post's unit-brief finding (card m2-unitbrief-hook1),
// nil for none: the first landed edit in a unit whose brief the
// session holds, its file at the index's commit, not yet given. The checks
// run cheapest first: the overlay writer's gate (Post.LandedGoEdit), the
// index header (its repository names the unit as the prompt side named it;
// its commit is the one a brief may be at; its first line only, no record
// loaded), the unit's file by name (the unit the claiming reader places the
// file in, LandedGoEdit.Unit, the prompt side's local id, under
// UnitBriefFileName), the join's own gate (Post.Unheard: a
// session whose notes reach no one reads no brief it would drop; ruling
// 04:58 C, cause-first), the steer log (hook.Given: once per unit per
// session, whatever the digest, arm_off counted at nudge only), then the
// bounded read, header first (unitBriefScan): the unit and the commit are
// judged before the lines are decoded and rebound, so a file the post
// cannot say for its commit costs no rebind (ruling 05:35 (3), cause-first
// on the stale bench row). The finding is briefFinding's under the key
// unitbrief:<unit>@<digest>, after the edit's seq: the brief under the
// unit's head (Brief.UnitSaid, ruling 04:58 B), which names the unit's
// directory relative to the hook's working directory, and its record form,
// with digests and no unit path, where the record scope is not v5. The
// digest names the file's lines, all of which the graph head said; the
// unit head, longer with a long unit path, may say fewer.
//
// An edit past the gate and the header whose unit is not given and whose
// brief cannot be said leaves one unitbrief_miss (D7), stamped at env.Now:
// absent where the session holds no file for the unit (no steer-log read:
// files are never removed, so a unit with none was never given), stale
// where the file is at another commit than the index's, refused where it
// does not read back as a brief of the unit or does not render under the
// unit's head; a file both stale and unreadable in its lines is stale, its
// lines never read. Like keepHits, an absent miss is kept whatever the steer
// context then decides; a held file is judged only where a note could
// reach someone, so in a session no one hears it is neither read nor
// counted, and the unit's first edit with the gate open judges it.
//
// A call is read for every unit it landed in (allLandedUnits), the one the
// overlay writer's gate took first and then each other: a write that landed
// with no saved index above it, or one a shell line made, a file it deleted
// among them. Each unit is judged as above (landedUnitBrief) and the first that
// has a brief to say is the call's finding; a unit already given, or with
// nothing to say, is passed over, so a line that wrote in a unit the session
// was told of and in one it was not is told of the second.
//
// With no saved index the header is the session's index head and the unit's
// brief the session's file as above, and a file that cannot be said is not
// the last word: where the session keeps none for the unit, or keeps one
// that does not read back as the unit's brief, or one at another commit than
// the head's (a commit made mid-session moved the head; the file is of the
// one before), the unit's callers are read from an index built at the post,
// to a budget, behind the same two gates (unitBriefOnDemand). Under a saved
// index each of those is the miss it always was.
func unitBriefJoin(st *store.Store, p *hook.Post, env hook.SteerEnv) []steer.Finding {
	var built midTurnIndex
	for _, lu := range allLandedUnits(st, p) {
		if found := landedUnitBrief(st, p, env, lu, &built); len(found) > 0 {
			return found
		}
	}
	return nil
}

// landedUnitBrief is unitBriefJoin for one unit a call landed in: its
// finding, nil for a unit already given, one no one would hear of, or one
// whose miss it has counted.
func landedUnitBrief(st *store.Store, p *hook.Post, env hook.SteerEnv, lu landedUnit, built *midTurnIndex) []steer.Finding {
	session := lu.mut.SessionID
	gid := graph.GlobalID(lu.hdr.Repo, lu.unit)
	miss := func(reason string) []steer.Finding {
		_ = st.AppendRecord(session, store.NewUnitBriefMiss(session, lu.mut.LandedSeq,
			intent.PathDigest(st.Key(), string(gid)), reason, env.Now.UnixMilli()))
		return nil
	}
	prefix := unitBriefKeyPrefix + string(gid) + "@"
	// unsaid is a file the post cannot say: the miss under a saved index, and
	// with none the unit read again from the checkout as it is now.
	unsaid := func(reason string) []steer.Finding {
		if lu.onDisk {
			return miss(reason)
		}
		return unitBriefOnDemand(st, p, env, lu, gid, prefix, built, miss)
	}
	file := filepath.Join(graph.UnitBriefDir(st.Root(), session), graph.UnitBriefFileName(lu.root, lu.unit))
	if _, err := os.Lstat(file); errors.Is(err, fs.ErrNotExist) {
		return unsaid(store.UnitBriefAbsent)
	} else if err != nil {
		return miss(store.UnitBriefRefused)
	}
	if p.Unheard(env) || unitBriefGiven(st, session, prefix) {
		return nil
	}
	sc, data, err := readUnitBrief(file)
	if err != nil || sc.Unit != gid {
		return unsaid(store.UnitBriefRefused)
	}
	if sc.Rev != lu.hdr.Rev.Commit {
		return unsaid(store.UnitBriefStale)
	}
	sb, err := sc.brief()
	if err != nil {
		return unsaid(store.UnitBriefRefused)
	}
	if !unitBriefHasProdBlast(sb.Brief, lang.WholeIndex(lu.root, lu.hdr)) {
		return miss(store.UnitBriefRefused)
	}
	digest, err := unitBriefDigest(data)
	if err != nil {
		return miss(store.UnitBriefRefused)
	}
	return unitBriefSaid(st, lu, indexBrief{Brief: sb.Brief, Repo: lu.hdr.Repo, First: sb.First, Tier: sb.Tier, Unit: sb.Unit}, prefix+digest, miss)
}

// savedIndexUnit is the call's landed edit as the overlay writer's gate took
// it (Post.LandedGoEdit), under a saved index, as the mutation it is: landed
// is whether the gate took the call at all, and ok whether the reader that
// claims the file places it in a unit and the index's first line reads with a
// commit.
func savedIndexUnit(p *hook.Post) (lu landedUnit, landed, ok bool) {
	e, ok := p.LandedGoEdit()
	if !ok {
		return landedUnit{}, false, false
	}
	unit, ok := e.Unit()
	if !ok {
		return landedUnit{}, true, false
	}
	hdr, err := graph.ReadIndexHeader(filepath.Join(e.Root, filepath.FromSlash(graph.GraphFile)))
	if err != nil || hdr.Rev.Commit == "" {
		return landedUnit{}, true, false
	}
	mut := events.LandedMutation{SessionID: e.Session, Actor: events.Actor{AgentID: e.AgentID}, ProjectRoot: e.Root,
		RelPath: e.Rel, CWD: e.Cwd, LandedSeq: e.Seq, ScopeV5: e.ScopeV5}
	return landedUnit{mut: mut, root: e.Root, onDisk: true, unit: unit, hdr: hdr}, true, true
}

// unitBriefGiven is whether the session's steer log holds a unit brief
// under prefix, the unit's key whatever the digest: once per unit per
// session, arm_off counted at nudge only (hook.Given).
func unitBriefGiven(st *store.Store, session, prefix string) bool {
	lines, _, _ := st.ReadSteer(session)
	given := false
	hook.Given(lines, pattern.TaskPreflight, prefix, true, func(string) { given = true })
	return given
}

// unitBriefSaid is ib, a unit's brief, as the post's finding under key,
// after the write's seq: said under the unit's head (Brief.UnitSaid), which
// names the unit's directory relative to the hook's working directory, with
// its record form, of digests and no unit path, where the record scope is
// not v5. A brief that does not render under that head is one refused miss.
func unitBriefSaid(st *store.Store, lu landedUnit, ib indexBrief, key string, miss func(string) []steer.Finding) []steer.Finding {
	var dg func(string) string
	if !lu.mut.ScopeV5 {
		k := st.Key()
		dg = func(p string) string { return intent.PathDigest(k, p) }
	}
	m, rec, ok := ib.UnitSaid(slot.RelPath(relTo(lu.mut.CWD, lu.root)(path.Dir(lu.mut.RelPath))), dg)
	if !ok {
		return miss(store.UnitBriefRefused)
	}
	f := briefFinding(ib, m, rec, key, lu.mut.LandedSeq)
	f.AgentID = lu.mut.Actor.AgentID
	return []steer.Finding{f}
}
