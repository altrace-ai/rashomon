package store

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

// FileSubagentPrefix begins the markers of the subagents a session has seen:
// one empty file per agent, created once, so the first event of a subagent is
// told from every later one by a create and not by a read of the run. The
// rest of the name is 16 hex digits (SubagentMarkerName), so no agent id is
// ever a file name here. A marker is written without a sync: a crash that
// loses one repeats a first event, and nothing else.
const FileSubagentPrefix = "subagent-"

// subagentDigestLen is the hex digits after FileSubagentPrefix.
const subagentDigestLen = 16

// IsSubagentFile reports whether name is one of the markers' file names: the
// prefix and 16 lower-case hex digits.
func IsSubagentFile(name string) bool {
	d, ok := strings.CutPrefix(name, FileSubagentPrefix)
	if !ok || len(d) != subagentDigestLen {
		return false
	}
	for i := 0; i < len(d); i++ {
		if c := d[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// SubagentMarkerName is agentID's marker file name under the install's key:
// an HMAC, so the name says nothing about the id to a reader without the key.
func SubagentMarkerName(key []byte, agentID string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("\x00subagent-seen\x00" + agentID))
	return FileSubagentPrefix + hex.EncodeToString(mac.Sum(nil)[:subagentDigestLen/2])
}

// TakeSubagentSeen creates the session's marker name and reports whether this
// call created it: true once per session and name, whoever races for it, and
// false after. A name IsSubagentFile refuses, and any error, is false: a
// missed first event, never a second one.
func (s *Store) TakeSubagentSeen(sessionID, name string) bool {
	if !IsSubagentFile(name) || s.opened() != nil {
		return false
	}
	dir := s.RunDir(sessionID)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return false
	}
	f, err := onlyRegular(os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY|noWait, fileMode))
	if err != nil {
		return false
	}
	return f.Close() == nil
}

// SetSeq is the seq the store allocated the record under the run's lock.
func (e *Subagent) SetSeq(seq *int64) { e.Seq = seq }

// AppendSubagent appends rec to the session's ordered stream. It fills the
// header but for the time, which is the caller's, and withholds as oversize
// each id over MaxIDBytes.
func (s *Store) AppendSubagent(sessionID string, rec *Subagent) error {
	if err := s.opened(); err != nil {
		return err
	}
	if rec == nil {
		return ErrUnknownKind
	}
	rec.EventHeader = EventHeader{Type: TypeSubagent, SchemaVersion: EventSchemaVersion, Critical: false,
		RecordedAtMS: rec.RecordedAtMS, SessionID: sessionID}
	for _, id := range []struct{ value, withheld **string }{
		{&rec.PromptID, &rec.PromptIDWithheld},
		{&rec.AgentID, &rec.AgentIDWithheld},
		{&rec.AgentType, &rec.AgentTypeWithheld},
	} {
		if *id.value != nil && len(**id.value) > MaxIDBytes {
			*id.value, *id.withheld = nil, reasonKey(withheldOversize)
		}
	}
	return s.appendOrdered(sessionID, func(seq int64) any {
		rec.SetSeq(&seq)
		return rec
	})
}
