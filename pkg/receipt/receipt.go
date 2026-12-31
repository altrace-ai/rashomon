// Package receipt is the wire form of rashomon's commit receipt, for the
// program that writes one and the programs that check one: the trailer that
// names a checkpoint record by its digest, the git note that holds the record,
// and the fields of the record a checker reads.
//
// It imports the standard library alone. Who may sign a receipt, and what a
// gate's state is worth, are the checker's to say and are not here.
package receipt

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// TrailerKey is the trailer's key in the commit message, and NotesRef where
// the record goes, one note per commit.
const (
	TrailerKey = "Rashomon-Receipt"
	NotesRef   = "refs/notes/rashomon"
)

// The gate states with a meaning of their own. Every other one (stale, masked,
// absent, backgrounded, unknown) is a gate that was not seen to pass.
const (
	StateGreen = "green"
	StateRed   = "red"
)

// How much of what a gate stands for its run covered.
const (
	ScopeFull          = "full"           // all of it
	ScopeBlastComplete = "blast_complete" // all that the change reaches
	ScopePartial       = "partial"        // less than either, or not known to be more
	ScopeDisjoint      = "disjoint"       // none of what the change reaches
)

// RecordingIncomplete is a checkpoint's word that its recorder missed some of
// the run, so what it does not show green may have been.
const RecordingIncomplete = "incomplete"

// GateRecord is one gate as a checkpoint recorded it.
type GateRecord struct {
	Gate       string `json:"gate"`
	Kind       string `json:"kind,omitempty"`
	Source     string `json:"source,omitempty"`
	RunnerName string `json:"runner_name,omitempty"`
	// Tree is the gate's tree pin as it was written. rashomon writes an object
	// ({"state":{...},"bound":"..."}) on a green gate; typed as a string here,
	// each such checkpoint would fail to decode and read as a forged one.
	Tree                json.RawMessage `json:"tree,omitempty"`
	Required            bool            `json:"required,omitempty"`
	State               string          `json:"state"`
	Reason              string          `json:"reason,omitempty"`
	Scope               string          `json:"scope,omitempty"`
	ImpactedUnitsTotal  int             `json:"impacted_units_total,omitempty"`
	ImpactedUnitsTested int             `json:"impacted_units_tested,omitempty"`
	RequiredFlagsOK     *bool           `json:"required_flags_ok,omitempty"`
	NarrowedFilter      bool            `json:"narrowed_filter,omitempty"`
	BlastConeComplete   bool            `json:"blast_cone_complete,omitempty"`
	// OtherArgs is in records written before the scope words: the gate ran
	// with other arguments than its own.
	OtherArgs bool `json:"other_args,omitempty"`
}

// PartialScope reports whether the gate ran on less than the change.
//
// The scope is the writer's verdict and the flags beside it are what went into
// it, so a scope that is there decides alone: a narrow run that follows a full
// pass over unchanged files is blast_complete with NarrowedFilter still set. A
// scope word this does not know is partial. With no scope the flags decide.
func (g GateRecord) PartialScope() bool {
	switch g.Scope {
	case ScopeFull, ScopeBlastComplete:
		return false
	case "":
		return g.OtherArgs || g.NarrowedFilter || g.RequiredFlagsOK != nil && !*g.RequiredFlagsOK
	}
	return true
}

// StopRecord is what the line shown at the end of a turn rested on.
type StopRecord struct {
	Row      string          `json:"row"`
	Inferred *InferredRecord `json:"inferred,omitempty"`
	Indexed  bool            `json:"indexed,omitempty"`
}

// InferredRecord is the gate rashomon inferred, its command as a keyed digest.
type InferredRecord struct {
	ArgvDigest string `json:"argv_digest"`
	Learned    bool   `json:"learned"`
	Pending    bool   `json:"pending"`
}

// CheckpointNote is the fields of a checkpoint a checker reads.
type CheckpointNote struct {
	Type          string       `json:"type"`
	SchemaVersion int          `json:"schema_version,omitempty"`
	Recording     string       `json:"recording,omitempty"`
	Row           string       `json:"row,omitempty"`
	Gates         []GateRecord `json:"gates,omitempty"`
	// GatesOmitted is how many gates the record says it left out. One of them
	// can be red.
	GatesOmitted int `json:"gates_omitted,omitempty"`
	// RecordGreen is the record's own word that nothing in it is open, and
	// false where it does not say.
	RecordGreen bool        `json:"record_green,omitempty"`
	Stop        *StopRecord `json:"stop,omitempty"`
}

// EffectiveRow is the record's row: its own, else its stop's, else "".
func (n CheckpointNote) EffectiveRow() string {
	if n.Stop == nil {
		return n.Row
	}
	return cmp.Or(n.Row, n.Stop.Row)
}

// Digest is "sha256:" and the lowercase hex of record's SHA-256. It hashes the
// bytes as they are: a trailing newline is part of them.
func Digest(record []byte) string {
	sum := sha256.Sum256(record)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Trailer is the commit message line that names record by its digest.
func Trailer(record []byte) string { return TrailerKey + ": " + Digest(record) }

// NoteStatus is what a note came to against the digest its commit names. Its
// zero value is none of them.
type NoteStatus uint8

const (
	// NoteVerifiedVerify is the checkpoint the commit names.
	NoteVerifiedVerify NoteStatus = iota + 1
	// NoteVerifiedOtherRecord is the record the commit names, of another kind:
	// it shows no gate.
	NoteVerifiedOtherRecord
	// NoteUnknownRecordType is the record the commit names, of a kind this
	// build has no name for: a later rashomon's, or a type written over
	// another. It shows no gate, and is never a pass.
	NoteUnknownRecordType
	// NoteMismatch is a note that is not the record the commit names, or one
	// that does not read as a record.
	NoteMismatch
)

// ParseNote reads a note against wantDigest, the value of the commit's
// trailer. The note is the record and one newline, which git's own printing
// adds, so one is taken off and no more.
//
// It fails closed: a checkpoint with any field that does not decode is a
// mismatch, since read as one of no gate it would hide a red one. Another
// record's fields are not read at all, as their names are its own ("gates" in a
// session need not be a list).
func ParseNote(rawNote []byte, wantDigest string) (CheckpointNote, NoteStatus) {
	record := bytes.TrimSuffix(rawNote, []byte{'\n'})
	if Digest(record) != wantDigest {
		return CheckpointNote{}, NoteMismatch
	}
	if !bytes.HasPrefix(bytes.TrimLeft(record, " \t\r\n"), []byte{'{'}) {
		return CheckpointNote{}, NoteMismatch
	}
	// The type is read alone first, so that a field before it that does not
	// decode cannot keep it from being seen. Unmarshal refuses invalid JSON
	// before it reads any of it.
	var head struct {
		Type *string `json:"type"`
	}
	if err := json.Unmarshal(record, &head); err != nil || head.Type == nil || *head.Type == "" {
		return CheckpointNote{}, NoteMismatch
	}
	typ := *head.Type
	switch {
	case typ == TypeVerify:
		var cp CheckpointNote
		if err := json.Unmarshal(record, &cp); err != nil || cp.GatesOmitted < 0 {
			return CheckpointNote{}, NoteMismatch
		}
		return cp, NoteVerifiedVerify
	case IsKnownNonVerifyType(typ):
		return CheckpointNote{Type: typ}, NoteVerifiedOtherRecord
	}
	return CheckpointNote{Type: typ}, NoteUnknownRecordType
}
