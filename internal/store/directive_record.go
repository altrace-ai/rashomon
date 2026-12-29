package store

import "slices"

// TypeDirective is the standing-directive record (contract C5): what one
// prompt's clauses added to or revoked from the session's directives, by
// digest and closed token, never by word (D160). It is not critical: it only
// says what a briefing may quote or a rule may be projected from, so a reader
// without the type passes it over. The session fold reads it into
// Frontier.Directives, so deleting a saved frontier loses none.
const TypeDirective = "directive"

// DirectiveItem is one directive a prompt stated or revoked. SaidDigest is the
// clause's keyed digest (intent.SaidDigest), SaidBytes its length.
type DirectiveItem struct {
	FactID             string   `json:"fact_id"`              // "fact:dir:<24hex>"
	Op                 string   `json:"op"`                   // add | revoke
	Kind               string   `json:"kind"`                 // intent | directive | correction | revoke
	Polarity           string   `json:"polarity"`             // pos | neg | none
	SaidDigest         string   `json:"said_digest"`          // 64-hex HMAC
	SaidBytes          int      `json:"said_bytes"`           // the clause's length
	ReplacesFactIDs    []string `json:"replaces_fact_ids"`    // earlier ids superseded or revoked; [] when none
	ScopePaths         []string `json:"scope_paths"`          // existing project-relative paths at v5; null below it
	ScopePathDigests   []string `json:"scope_path_digests"`   // 64-hex HMAC path digests, kept at v4 and v5
	Programs           []string `json:"programs"`             // closed program and runner tokens; [] when none
	ScopePathsWithheld *string  `json:"scope_paths_withheld"` // no_consent | oversize | switched_off
	ScopeMode          uint8    `json:"scope_mode"`           // T3 closed ScopeTicket mode (0..3)
	ScopeFlags         uint16   `json:"scope_flags"`
}

// DirectiveRecord is the directives of one prompt, in the order stated.
type DirectiveRecord struct {
	EventHeader
	PromptID         *string         `json:"prompt_id"`
	Items            []DirectiveItem `json:"items"`
	PromptIDWithheld *string         `json:"prompt_id_withheld"` // oversize
}

// NewDirectiveRecord is a directive record for session's prompt, stamped at
// its kind's version with critical false. It copies items, so a later gate
// changes no list of the caller's, and writes each absent list as empty; an
// item's scope_paths alone stays as given, since null there means withheld or
// not asked for (GateDirectiveRecord).
func NewDirectiveRecord(sessionID string, promptID *string, items []DirectiveItem, recordedAtMS int64) *DirectiveRecord {
	own := append([]DirectiveItem{}, items...)
	for i := range own {
		it := &own[i]
		it.ReplacesFactIDs = orEmpty(it.ReplacesFactIDs)
		it.ScopePathDigests = orEmpty(it.ScopePathDigests)
		it.Programs = orEmpty(it.Programs)
	}
	return &DirectiveRecord{
		EventHeader: EventHeader{Type: TypeDirective, SchemaVersion: EventSchemaVersion, Critical: false,
			RecordedAtMS: recordedAtMS, SessionID: sessionID},
		PromptID: promptID, Items: own,
	}
}

// Kind is the pair the record carries, which AppendRecord checks.
func (e *DirectiveRecord) Kind() (string, int) { return e.Type, e.SchemaVersion }

// SetSeq is the seq the store allocated the record under the run's lock.
func (e *DirectiveRecord) SetSeq(seq *int64) { e.Seq = seq }

// GateDirectiveRecord applies the record scope and the caps to rec before it
// is appended. Below RecordScopeV5 no path is kept: scope_paths is null, with
// no_consent beside it only where the item named one. At v5 scope_paths is
// always a list, cut to MaxWrittenPaths entries and MaxWrittenPathsBytes and
// marked oversize where it was cut. The other lists are cut to
// MaxWrittenPaths, and a prompt id over MaxIDBytes is withheld.
func GateDirectiveRecord(rec *DirectiveRecord, scope string) {
	if rec.PromptID != nil && len(*rec.PromptID) > MaxIDBytes {
		rec.PromptID, rec.PromptIDWithheld = nil, reasonKey(withheldOversize)
	}
	for i := range rec.Items {
		it := &rec.Items[i]
		it.ReplacesFactIDs = firstPaths(it.ReplacesFactIDs)
		it.ScopePathDigests = firstPaths(it.ScopePathDigests)
		it.Programs = firstPaths(it.Programs)
		if scope != RecordScopeV5 {
			if len(it.ScopePaths) > 0 {
				it.ScopePathsWithheld = reasonKey(withheldNoConsent)
			}
			it.ScopePaths = nil
			continue
		}
		if n := pathsThatFit(it.ScopePaths); n < len(it.ScopePaths) {
			it.ScopePaths, it.ScopePathsWithheld = it.ScopePaths[:n], reasonKey(withheldOversize)
		}
		it.ScopePaths = orEmpty(it.ScopePaths)
	}
}

// AppendDirective appends rec to the session's record as AppendRecord does.
// It checks the record's own pair, not AcceptsKind, so it writes before the
// kind is in kindVersion; a record of any other pair is ErrUnknownKind.
func (s *Store) AppendDirective(sessionID string, rec *DirectiveRecord) error {
	if err := s.opened(); err != nil {
		return err
	}
	if rec == nil || rec.Type != TypeDirective || rec.SchemaVersion != EventSchemaVersion {
		return ErrUnknownKind
	}
	return s.appendOrdered(sessionID, func(seq int64) any {
		rec.SetSeq(&seq)
		return rec
	})
}

// SetSeq is the seq the store allocated the record under the run's lock.
func (p *Prompt) SetSeq(seq *int64) { p.Seq = seq }

// AppendPrompt appends rec to the session's ordered stream. It fills the
// header but for the time, which is the caller's, and withholds as oversize
// each id over MaxIDBytes. The prompt's class and the tree's git state are not
// read here, so both are null and withheld as switched off.
func (s *Store) AppendPrompt(sessionID string, rec *Prompt) error {
	if err := s.opened(); err != nil {
		return err
	}
	if rec == nil {
		return ErrUnknownKind
	}
	rec.EventHeader = EventHeader{Type: TypePrompt, SchemaVersion: EventSchemaVersion, Critical: false,
		RecordedAtMS: rec.RecordedAtMS, SessionID: sessionID}
	for _, id := range []struct{ value, withheld **string }{
		{&rec.PromptID, &rec.PromptIDWithheld},
		{&rec.PreviousPromptID, &rec.PreviousPromptIDWithheld},
		{&rec.PermissionMode, &rec.PermissionModeWithheld},
	} {
		if *id.value != nil && len(**id.value) > MaxIDBytes {
			*id.value, *id.withheld = nil, reasonKey(withheldOversize)
		}
	}
	rec.PromptClass, rec.PromptClassWithheld = nil, reasonKey(WithheldSwitchedOff)
	rec.Git, rec.GitWithheld = nil, reasonKey(WithheldSwitchedOff)
	return s.appendOrdered(sessionID, func(seq int64) any {
		rec.SetSeq(&seq)
		return rec
	})
}

// orEmpty is list, or an empty list for a nil one, which encodes as [].
func orEmpty(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

// firstPaths is list cut to MaxWrittenPaths entries, never nil.
func firstPaths(list []string) []string {
	return slices.Clip(orEmpty(list)[:min(len(list), MaxWrittenPaths)])
}

// pathsThatFit is how many of paths, from the first, are within both of
// written_paths' caps.
func pathsThatFit(paths []string) int {
	total := 0
	for i, p := range paths {
		if total += len(p); i == MaxWrittenPaths || total > MaxWrittenPathsBytes {
			return i
		}
	}
	return len(paths)
}

// reasonKey is reason as a *_withheld key's value.
func reasonKey(reason string) *string { return &reason }
