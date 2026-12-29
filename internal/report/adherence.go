package report

// AutosteerTelemetry is the read-time closed-loop note adherence and
// witnessed prevented round-trip summary for a session's Autosteer block.
// Every string field is an opaque steer line ID or closed vocabulary enum,
// preserving NeverHolds and --redact without digesting.
type AutosteerTelemetry struct {
	Delivered             int                        `json:"delivered"`
	Adhered               int                        `json:"adhered"`
	Ignored               int                        `json:"ignored"`
	Unobservable          int                        `json:"unobservable"`
	AdherencePct          *int                       `json:"adherence_pct"`
	PreventedRoundTrips   int                        `json:"prevented_round_trips"`
	HoldoutShadowTriggers int                        `json:"holdout_shadow_triggers"`
	Verdicts              []AutosteerNoteVerdict     `json:"verdicts"`
	Prevented             []AutosteerPreventedRecord `json:"prevented"`
}

// AutosteerNoteVerdict records the adherence outcome for one delivered note.
type AutosteerNoteVerdict struct {
	ID         string `json:"id"`
	Pattern    string `json:"pattern"`
	Kind       string `json:"kind"`
	Seq        int64  `json:"seq"`
	Outcome    string `json:"outcome"`
	WitnessSeq int64  `json:"witness_seq"`
}

// AutosteerPreventedRecord records one witnessed prevented round-trip intervention.
type AutosteerPreventedRecord struct {
	NoteID     string `json:"note_id"`
	Mechanism  string `json:"mechanism"`
	NoteSeq    int64  `json:"note_seq"`
	WitnessSeq int64  `json:"witness_seq"`
	SavedCalls int    `json:"saved_calls"`
}
