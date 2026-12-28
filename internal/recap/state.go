package recap

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/fault"
	"github.com/altrace-ai/rashomon/v2/internal/fold"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// StateFileName is recap's own health record, a plain file under the store
// root beside install.json and baseline/ -- not a store record, because
// nothing here is evidence about a session; it is evidence about this
// COMMAND, kept for exactly one reader: status (H-92). What recap remembers
// of a session is in that session's own run directory (readTurnState).
//
// Exported so the disclosure inventory (internal/disclose) can name this
// file from this package's own constant rather than a second copy of the
// literal string.
const StateFileName = "recap.json"

// StateTempPrefix begins the name of every temporary file recap writes its
// state to before renaming it over StateFileName: the prefix, then a suffix
// unique to the write (writeState).
const StateTempPrefix = "." + StateFileName + ".tmp-"

// StateTempName is the one shared temporary file builds through v1.1.0 wrote
// recap's state to, and may have left behind if killed before the rename.
// Nothing writes it now; purge still removes it.
const StateTempName = StateFileName + ".tmp"

// state is what recap.json holds: the two facts H-92 asks status to be able
// to show, and no session's id. A file an earlier build wrote also holds a
// map per fact it kept of each session; they are passed over here and gone at
// the next write.
type state struct {
	// LastEvaluatedAtUnixMS moves on EVERY run that reaches this file, found
	// something to say or not. This is the timestamp status reads: silence on
	// Stop is a notification policy (see package doc), and this field is what
	// lets status answer "was the last turn actually evaluated" instead of
	// letting a clean turn look identical to a recap that never ran at all.
	LastEvaluatedAtUnixMS int64 `json:"last_evaluated_at_unix_ms"`
	// Healthy is false when the run that last touched this file hit an
	// internal failure (RecordFailure) rather than completing normally. The
	// recap itself never prints on that path -- H-93 -- so this field is the
	// only place that failure is visible anywhere.
	Healthy bool `json:"healthy"`

	// base is the file this state was read from (readState), nil for a state
	// made anew, and evaluated whether this run set the two facts above.
	// Neither is stored: they say what a write carries over a file another
	// process has replaced since the read (merged).
	base      *baseFile
	evaluated bool
}

// DoneMarks are a session's done-flag digests (verify.DoneEvidence): the
// last flagged Stop's, the one whose flag the person's line last printed,
// and the one whose note last reached the agent. "" for none. Backed is a
// Stop's fact and never stored: its done claim was read and the record
// backs it (DoneBacked). Continued is one too, the Stop continued its turn
// (ClaimContinue), and At the record seq it stood at.
type DoneMarks struct {
	Flagged   string `json:"flagged,omitempty"`
	Shown     string `json:"shown,omitempty"`
	Delivered string `json:"delivered,omitempty"`
	Backed    bool   `json:"-"`
	Continued bool   `json:"-"`
	At        int64  `json:"-"`
}

func statePath(root string) string {
	return filepath.Join(root, StateFileName)
}

// storeExists reports whether a store has ever been opened at root, using
// the same file storeInstalled() and RecordingState() check for the same
// reason: a plain stat, never store.Open, because asking recap's own
// question must not be what mints an install identity on a machine that has
// recorded nothing (H-87's rule, applied here to a different file).
func storeExists(root string) bool {
	_, err := os.Stat(filepath.Join(root, "install.json"))
	return err == nil
}

// maxStateBytes bounds recap.json's read. The file is two values now, but an
// earlier build's held maps of up to 64 sessions, about 20 KiB, and is still
// read once. Over the cap the read is an error, which every caller takes as a
// fresh state (STORE-READ-REGULAR1).
const maxStateBytes = 1 << 20

// readState is recap.json for a caller that writes it back, an empty state
// where there is no file.
func readState(path string) (state, error) {
	var s state
	f, err := regfile.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		s.base = &baseFile{}
		return s, nil
	}
	if err != nil {
		return state{}, err
	}
	defer f.Close() //nolint:errcheck // read-only
	// One buffer sized from the file, as os.ReadFile sizes one, with
	// bytes.MinRead to spare so the read that meets end of file needs no
	// second. A file over the cap sizes at the cap.
	var buf bytes.Buffer
	fi, err := f.Stat()
	if err == nil {
		buf.Grow(int(min(fi.Size(), maxStateBytes+1)) + bytes.MinRead)
	}
	_, err = buf.ReadFrom(io.LimitReader(f, maxStateBytes+1))
	b := buf.Bytes()
	if err == nil && len(b) > maxStateBytes {
		err = fmt.Errorf("%s: over %d bytes", StateFileName, maxStateBytes)
	}
	if err != nil {
		return state{}, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return state{}, err
	}
	s.base = &baseFile{info: fi}
	return s, nil
}

// writeState replaces the file atomically, the shape internal/settings/
// write.go uses for the same reason: a temporary file of its own in the same
// directory, written, synced and closed, then renamed over the path. A reader
// (status, or a concurrent recap) must never observe a half-written file, and
// a process killed mid-write must leave either the old file or the new one,
// never a truncated third thing.
//
// The temporary name is unique per write (os.CreateTemp), never path+".tmp".
// Two recap processes overlap -- a Stop still running when the next prompt's
// catch-up starts -- and with one shared temp path the second writer opened
// and truncated the inode the first had just renamed into place, so recap.json
// read as part of one state and status said "unknown (state unreadable)".
//
// The file is every session's, and no lock is held from a caller's read to
// this rename. So a write over a file another process replaced since that
// read does not put an older evaluation over a later one: it reads the file
// again (merged). It looks before it writes the temporary file and once more
// when that is synced, which is where the time goes, and starts over at most
// mergeTries times. That narrows the window to the last look and the rename
// and does not close it: there the last rename still wins, and each state is
// whole.
//
// The last argument is the session the write is made for, "" for none. The
// file names no session, so nothing here reads it.
func writeState(path string, s state, _ string) error {
	for tries := 0; ; tries++ {
		s = s.merged(path)
		tmp, err := stageState(path, s)
		if err != nil {
			return err
		}
		if tries < mergeTries && s.base.replaced(path) {
			os.Remove(tmp) //nolint:errcheck // best effort, as stageState's own is
			continue
		}
		fault.Inject(fault.PointRecapBeforeRename)
		if err := os.Rename(tmp, path); err != nil {
			os.Remove(tmp) //nolint:errcheck // the rename error is what matters
			return err
		}
		return nil
	}
}

// mergeTries is how many times one write starts over because the file was
// replaced while its temporary file was synced. Each costs a sync, on a
// hook's time, and a third writer inside every one of them is not a case
// worth more.
const mergeTries = 2

// baseFile is the file a state was read from: its stat, nil where there was
// none.
type baseFile struct{ info fs.FileInfo }

// replaced reports whether the file at path is another than b's: every write
// renames a new one into place, so one stat tells. False for a nil b, a
// state read from no file, and where nothing is at path to merge with.
func (b *baseFile) replaced(path string) bool {
	if b == nil {
		return false
	}
	now, err := os.Stat(path)
	if err != nil {
		return false
	}
	return b.info == nil || !os.SameFile(b.info, now) || !b.info.ModTime().Equal(now.ModTime()) || b.info.Size() != now.Size()
}

// merged is s where the file at path is still the one s was read from, and
// otherwise that file's state with this call's evaluation over it, unless the
// file holds a later one: the last evaluation is what status shows, whichever
// write lands last. A file that no longer reads is written over, as ClaimStop
// writes over one.
func (s state) merged(path string) state {
	if !s.base.replaced(path) {
		return s
	}
	disk, err := readState(path)
	if err != nil {
		s.base = nil
		return s
	}
	if s.evaluated && s.LastEvaluatedAtUnixMS >= disk.LastEvaluatedAtUnixMS {
		disk.LastEvaluatedAtUnixMS, disk.Healthy, disk.evaluated = s.LastEvaluatedAtUnixMS, s.Healthy, true
	}
	return disk
}

// stageState writes s, synced, to a temporary file of its own beside path
// (writeState), whose name it returns. Nothing is left behind where it fails.
func stageState(path string, s state) (name string, err error) {
	removeStaleTemps(filepath.Dir(path))
	b, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), StateTempPrefix+"*")
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			os.Remove(tmp.Name()) //nolint:errcheck // best effort
		}
	}()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close() //nolint:errcheck // the write error is what matters
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close() //nolint:errcheck // the sync error is what matters
		return "", err
	}
	return tmp.Name(), tmp.Close()
}

// staleTempAge is how old a StateTempPrefix file must be before
// removeStaleTemps clears it unexamined. A write holds its own temp file for
// a few syscalls, not a minute, so a file this old was orphaned by a process
// killed between CreateTemp and the rename -- the one case the temp file's
// own deferred Remove never runs for -- and a minute leaves no realistic
// window to mistake a concurrent writer's live file for one.
const staleTempAge = time.Minute

// removeStaleTemps clears recap's own orphaned temp files from a past killed
// write, riding this write's own call rather than a goroutine of its own:
// nothing here is worth a process that runs between writes, and every write
// is itself best-effort (Claim's doc). Errors are ignored for the same
// reason the write's own cleanup ignores them.
func removeStaleTemps(dir string) {
	matches, err := filepath.Glob(filepath.Join(dir, StateTempPrefix+"*"))
	if err != nil {
		return
	}
	now := time.Now()
	for _, m := range matches {
		info, err := os.Stat(m)
		if err != nil || now.Sub(info.ModTime()) < staleTempAge {
			continue
		}
		os.Remove(m) //nolint:errcheck // best effort
	}
}

// readTurnState is what recap remembers of sessionID, the turn section of its
// run's fold.json (fold.TurnState), and the file it is in. Both are empty
// where there is none. A file that does not read is an error, which a read
// answers as if nothing were known. A write reads its own (updateTurn).
//
// It is in the session's own run directory so that no session's claim can
// drop or replace another's, however many there are, and so that a forget or
// an eviction of the run takes it too.
func readTurnState(root, sessionID string) (*fold.File, fold.TurnState, error) {
	f, err := store.ReadFoldAt(root, sessionID)
	if err != nil || f == nil || f.Turn == nil {
		return f, fold.TurnState{}, err
	}
	return f, *f.Turn, nil
}

// claimWait bounds a claim's wait for the run's lock. It is longer than a
// fold's (store.LockWaitPerFile): a fold not saved is folded again, and a
// claim not kept is a line printed twice.
const claimWait = 500 * time.Millisecond

// updateTurn hands change the turn section of sessionID's fold.json, empty
// where there is none, and writes it back where change answers true, under the
// one lock every writer of the file takes (store.UpdateFoldAt): what another
// hook puts in it meanwhile, in this section or in another, is kept.
func updateTurn(root, sessionID string, change func(*fold.TurnState) bool) error {
	return store.UpdateFoldAt(root, sessionID, claimWait, func(f *fold.File) bool {
		var t fold.TurnState
		if f.Turn != nil {
			t = *f.Turn
		}
		if !change(&t) {
			return false
		}
		f.Turn = &t
		return true
	})
}

// Claim is recap's one piece of persistent bookkeeping.
//
// It ALWAYS timestamps this evaluation when a store exists here -- see
// storeExists's doc for why nothing is written when one does not -- so
// status can move "last evaluated" on every run, whether or not this run
// found anything. It reports the final speak decision: wantSpeak, unless
// this exact (sessionID, promptID) pair already produced a line, in which
// case speak comes back false regardless of what the caller asked for --
// H-101's guard against a Stop a continuation replays for the same turn.
//
// A read or write failure never changes the speak decision it already made
// in memory: this is bookkeeping, not evidence, and losing it must cost at
// most a future duplicate or a stale health timestamp, never a missing line
// and never a hook error. The caller is expected to ignore the returned error
// for exactly that reason and is told so at the call site.
func Claim(root, sessionID, promptID string, now time.Time, wantSpeak bool) (speak bool, err error) {
	return ClaimShown(root, sessionID, promptID, now, wantSpeak, "", Owed{})
}

// ClaimShown is Claim for a line that carried an AutoSteer clause: shown is
// that clause's Impact.Fingerprint, kept for the session when the line is
// printed, so the next Stop prints a clause only if the counts differ
// (ImpactShown). "" claims no clause, and a line that was not printed
// remembers nothing: the clause was not seen. owed is what this turn end
// leaves the session's next prompt, kept whether or not the line printed
// (the prompt's note is the agent's, not the line's), and the zero Owed
// clears what an earlier turn end left.
func ClaimShown(root, sessionID, promptID string, now time.Time, wantSpeak bool, shown string, owed Owed) (speak bool, err error) {
	return ClaimTurn(root, sessionID, promptID, now, wantSpeak, shown, owed, false)
}

// ClaimTurn is ClaimShown for a Stop that also says whether its done flag
// fired: unverified keeps promptID as the session's flagged Stop, whether or
// not a line printed, for the next prompt's note (TakeUnverified). It is
// ClaimStop with each flagged Stop taken as evidence of its own (its prompt
// id for the digest), the rule before digests.
func ClaimTurn(root, sessionID, promptID string, now time.Time, wantSpeak bool, shown string, owed Owed, unverified bool) (speak bool, err error) {
	var done DoneMarks
	if unverified {
		done.Flagged = promptID
	}
	return ClaimStop(root, sessionID, promptID, now, wantSpeak, shown, owed, done, true)
}

// ClaimStop is ClaimShown for a Stop that also carries its done flag's
// digests: done.Flagged, the digest of a Stop whose flag fired, "" for
// none, keeps promptID as the session's flagged Stop for the next prompt's
// note (TakeUnverified) unless that digest's note already reached the agent
// (NoteDelivered), whether or not a line printed; done.Shown, the digest of
// a flag the line printed, is kept only when the line printed. Both are
// written with the claim, so a Stop adds no write of its own. done.Backed,
// a Stop whose done claim was read and backed, clears the session's flagged
// Stop where that is this prompt's: the claim it flagged is now met, and the
// note would tell the agent otherwise. The marks of the evidence stay.
//
// declared is whether promptID's turn holds a declaration. Only such a turn
// is checked: the catch-up selects only a prompt that holds one, so a turn
// with none, checked, could never match a selection (Turn), and every later
// catch-up would read the turn before it as unreached and run it again.
//
// The claim is the session's fold.json and the evaluation recap.json, the
// claim first: one whose evaluation did not land still stops a second line. A
// Stop that names no session claims nothing and is only an evaluation.
func ClaimStop(root, sessionID, promptID string, now time.Time, wantSpeak bool, shown string, owed Owed, done DoneMarks, declared bool) (speak bool, err error) {
	if !storeExists(root) {
		return wantSpeak, nil
	}
	speak = wantSpeak
	var terr error
	if sessionID != "" {
		claim := func(t *fold.TurnState) bool {
			speak = wantSpeak
			if wantSpeak && promptID != "" && t.Spoken == promptID && t.Continued != promptID {
				speak = false
			}
			claimTurnState(t, promptID, speak, shown, owed, done, declared)
			return true
		}
		// A corrupt bookkeeping file must not block a real finding, and must
		// not stop this run from re-establishing a clean one either.
		terr = updateTurn(root, sessionID, claim)
		switch {
		case errors.Is(terr, regfile.ErrNotRegular):
			var t fold.TurnState
			claim(&t)
			terr = store.WriteFoldAt(root, sessionID, &fold.File{Turn: &t})
		case errors.Is(terr, store.ErrFoldBusy):
			// Nothing is kept, and what was said is still not said again.
			_, t, _ := readTurnState(root, sessionID)
			claim(&t)
		}
	}

	path := statePath(root)
	s, rerr := readState(path)
	if rerr != nil {
		s = state{}
	}
	s.LastEvaluatedAtUnixMS = now.UnixMilli()
	s.Healthy = true
	s.evaluated = true
	return speak, errors.Join(terr, writeState(path, s, sessionID))
}

// claimTurnState is ClaimStop's claim, made in t: speak is its final answer.
func claimTurnState(t *fold.TurnState, promptID string, speak bool, shown string, owed Owed, done DoneMarks, declared bool) {
	markContinued(t, promptID, done)
	if speak && promptID != "" {
		t.Spoken = promptID
	}
	if declared && promptID != "" {
		t.Checked = promptID
	}
	if speak && shown != "" {
		t.Shown = shown
	}
	if done.Flagged != "" && promptID != "" && done.Flagged != t.DoneEvidence.Delivered {
		t.Unverified = promptID
	}
	if done.Backed && promptID != "" && t.Unverified == promptID {
		t.Unverified = ""
	}
	if done.Flagged != "" {
		t.DoneEvidence.Flagged = done.Flagged
	}
	if speak && done.Shown != "" {
		t.DoneEvidence.Shown = done.Shown
	}
	if owed.Seq > 0 {
		t.Owed = fold.TurnOwed(owed)
	} else {
		t.Owed = fold.TurnOwed{}
	}
}

// ClaimContinue is ClaimStop for the Stop that continues its turn: what it
// printed counts as the turn's line, and the mark lets the Stop that ends the
// turn print one more (fold.TurnState's Continued). at is the record seq the
// Stop stood at, kept beside the mark (ContinuedAt). It flags nothing for the
// next prompt's done note, since the agent has just been told: the Stop that
// ends the turn flags the claim if it still stands.
func ClaimContinue(root, sessionID, promptID string, now time.Time, at int64, owed Owed, declared bool) error {
	_, err := ClaimStop(root, sessionID, promptID, now, true, "", owed, DoneMarks{Continued: true, At: at}, declared)
	return err
}

// markContinued sets the session's continued turn to promptID where this Stop
// continued it, and drops the mark at any other Stop: the one that ends the
// turn has used it, and another prompt's Stop says that one never came.
func markContinued(t *fold.TurnState, promptID string, done DoneMarks) {
	if !done.Continued {
		t.Continued = ""
		t.ContinuedAt = 0
		return
	}
	if promptID != "" {
		t.Continued, t.ContinuedAt = promptID, done.At
	}
}

// TakeUnverified reports whether sessionID's last flagged Stop has not been
// taken, and takes it: the prompt path calls it where Turn's read saw one to
// take, the take reads again and checks again before it writes, and the
// answer is true once per flagged Stop, whatever the prompt then does with it
// (a switch that withholds the note consumes it, so turning steering on later
// does not deliver a stale one). A missing or unreadable file, a write that
// fails, or no flagged Stop answers false: a note lost costs one sentence, a
// note repeated costs the agent's trust, so the take is written before it is
// answered.
func TakeUnverified(root, sessionID string) bool {
	if sessionID == "" || !storeExists(root) {
		return false
	}
	took := false
	err := updateTurn(root, sessionID, func(t *fold.TurnState) bool {
		took = take(t)
		return took
	})
	return took && err == nil
}

// take marks t's last flagged Stop taken, and reports whether it was not.
func take(t *fold.TurnState) bool {
	if !untaken(*t) {
		return false
	}
	t.Noted = t.Unverified
	return true
}

// untaken reports a flagged Stop whose note no prompt has taken.
func untaken(t fold.TurnState) bool { return t.Unverified != "" && t.Unverified != t.Noted }

// NoteDelivered marks the session's flagged done evidence delivered: the
// prompt calls it only when the note it printed is the done note, so a
// prompt another note won leaves the evidence owed to the next flagged Stop.
func NoteDelivered(root, sessionID string) {
	if sessionID == "" || !storeExists(root) {
		return
	}
	// Lost, it costs one repeated note.
	_ = updateTurn(root, sessionID, func(t *fold.TurnState) bool {
		if t.DoneEvidence.Flagged == t.DoneEvidence.Delivered {
			return false
		}
		t.DoneEvidence.Delivered = t.DoneEvidence.Flagged
		return true
	})
}

// RecordFailure marks this evaluation as unhealthy, for the one path where
// cmdRecap gave up before it could even build a decision: a digest read that
// itself errored. It is best-effort in the same sense Claim is -- see its
// doc -- and is a no-op where no store exists yet, for the same reason. A
// write that fails is returned, not dropped here: what happens to it is the
// caller's rule (H-93 for cmdRecap), stated once where it applies.
func RecordFailure(root string, now time.Time) error {
	if !storeExists(root) {
		return nil
	}
	path := statePath(root)
	s, err := readState(path)
	if err != nil {
		s = state{}
	}
	s.LastEvaluatedAtUnixMS = now.UnixMilli()
	s.Healthy = false
	s.evaluated = true
	return writeState(path, s, "")
}

// Status reports recap's own evaluation history for `status` to render
// (H-92): whether a Stop has ever been evaluated here, when the last one
// was, and whether it completed cleanly. Silence on Stop is a notification
// policy and never a claim that the turn was clean -- see the package doc --
// so this is the fact silence itself cannot carry, read the same read-only
// way RecordingState reads pause's marker: one read of the file, nothing
// that creates anything.
func Status(root string) (evaluated bool, lastAt time.Time, healthy bool, err error) {
	// Capped and regular-only, as readState's read is: a named pipe at the
	// path returns at once with an error and cannot hold `rashomon status`,
	// and a file over the cap is an error, never read whole.
	b, err := regfile.ReadCapped(statePath(root), maxStateBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return false, time.Time{}, false, nil
	}
	if err != nil {
		return false, time.Time{}, false, err
	}
	var s state
	if err := json.Unmarshal(b, &s); err != nil {
		return false, time.Time{}, false, err
	}
	if s.LastEvaluatedAtUnixMS == 0 {
		return false, time.Time{}, false, nil
	}
	return true, time.UnixMilli(s.LastEvaluatedAtUnixMS), s.Healthy, nil
}

// Turn reads the file once for the catch-up. pending reports whether
// promptID is a turn in sessionID that no recap has checked yet -- the turn a
// refused permission prompt interrupted before its Stop could fire. owed is
// what the session's last turn end owes its next prompt (Owed). flagged
// reports whether the session's last flagged Stop is not yet taken, so the
// prompt calls TakeUnverified, which writes, only where there is one to take
// and pays no second read where there is none. A missing file is a session no
// recap has checked. An unreadable one answers false, none and false: with
// nothing to say which turns were checked, catching up could only repeat a
// line Stop already printed, and a duplicate is the failure this file exists
// to prevent.
func Turn(root, sessionID, promptID string) (pending bool, owed Owed, flagged bool) {
	if sessionID == "" || !storeExists(root) {
		return false, Owed{}, false
	}
	_, t, err := readTurnState(root, sessionID)
	if err != nil {
		return false, Owed{}, false
	}
	return promptID != "" && t.Checked != promptID, Owed(t.Owed), untaken(t)
}

// ImpactShown is the fingerprint of the counts the last printed clause of
// sessionID carried, "" when none was printed or the file does not read:
// nothing known shown, so the clause prints.
func ImpactShown(root, sessionID string) string {
	impact, _ := StopShown(root, sessionID)
	return impact
}

// StopShown is ImpactShown and the digest of the done flag the person's line
// last printed for sessionID, in one read: "" for either when none was
// printed or the file does not read, so the line prints.
func StopShown(root, sessionID string) (impact, done string) {
	if sessionID == "" || !storeExists(root) {
		return "", ""
	}
	_, t, err := readTurnState(root, sessionID)
	if err != nil {
		return "", ""
	}
	return t.Shown, t.DoneEvidence.Shown
}

// Owed is what a turn end leaves the session's next prompt (card
// GATE-INFER1, W5): the record seq of the Stop point that judged the
// project's inferred test command not run after the turn's last edit,
// whether it had run before that edit (stale) or not at all, the runner's
// name the Stop's line gives it, and the project-relative file it was read
// from. Packages is the project-relative directories of the changed Go
// packages the Stop's platform read owed a go test (OwedPackages), which the
// next prompt's note gives the model with the gate's, or alone where no gate
// is owed (PW1b-ON-230 step 3, #218); Gate is then "". The zero Owed is
// none. It is kept as a fold.TurnOwed, field for field.
type Owed struct {
	Seq      int64    `json:"seq"`
	Stale    bool     `json:"stale,omitempty"`
	Gate     string   `json:"gate"`
	From     string   `json:"from"`
	Packages []string `json:"packages,omitempty"`
}
