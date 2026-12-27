package render

import (
	"maps"
	"reflect"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// The continuity briefing's bindings (COMPACT-SLOT1; tech 4.2.4 :1255,
// STR-46): at SessionStart after a compaction, the person's standing words
// from before it, newest first, one quote a line, eight lines at most under
// the header (maxContinuityLines). Earlier counts the quotes the lines had no
// room for and Withheld the words the line law refused, so the header says
// what the lines leave out. One binding per line count keeps every line feed
// in a template (G4).
type (
	ContinuitySaid1Binding struct {
		Earlier  slot.Count `slot:"earlier"`
		Withheld slot.Count `slot:"withheld"`
		Said1    slot.Said  `slot:"said1"`
	}
	ContinuitySaid2Binding struct {
		Earlier  slot.Count `slot:"earlier"`
		Withheld slot.Count `slot:"withheld"`
		Said1    slot.Said  `slot:"said1"`
		Said2    slot.Said  `slot:"said2"`
	}
	ContinuitySaid3Binding struct {
		Earlier  slot.Count `slot:"earlier"`
		Withheld slot.Count `slot:"withheld"`
		Said1    slot.Said  `slot:"said1"`
		Said2    slot.Said  `slot:"said2"`
		Said3    slot.Said  `slot:"said3"`
	}
	ContinuitySaid4Binding struct {
		Earlier  slot.Count `slot:"earlier"`
		Withheld slot.Count `slot:"withheld"`
		Said1    slot.Said  `slot:"said1"`
		Said2    slot.Said  `slot:"said2"`
		Said3    slot.Said  `slot:"said3"`
		Said4    slot.Said  `slot:"said4"`
	}
	ContinuitySaid5Binding struct {
		Earlier  slot.Count `slot:"earlier"`
		Withheld slot.Count `slot:"withheld"`
		Said1    slot.Said  `slot:"said1"`
		Said2    slot.Said  `slot:"said2"`
		Said3    slot.Said  `slot:"said3"`
		Said4    slot.Said  `slot:"said4"`
		Said5    slot.Said  `slot:"said5"`
	}
	ContinuitySaid6Binding struct {
		Earlier  slot.Count `slot:"earlier"`
		Withheld slot.Count `slot:"withheld"`
		Said1    slot.Said  `slot:"said1"`
		Said2    slot.Said  `slot:"said2"`
		Said3    slot.Said  `slot:"said3"`
		Said4    slot.Said  `slot:"said4"`
		Said5    slot.Said  `slot:"said5"`
		Said6    slot.Said  `slot:"said6"`
	}
	ContinuitySaid7Binding struct {
		Earlier  slot.Count `slot:"earlier"`
		Withheld slot.Count `slot:"withheld"`
		Said1    slot.Said  `slot:"said1"`
		Said2    slot.Said  `slot:"said2"`
		Said3    slot.Said  `slot:"said3"`
		Said4    slot.Said  `slot:"said4"`
		Said5    slot.Said  `slot:"said5"`
		Said6    slot.Said  `slot:"said6"`
		Said7    slot.Said  `slot:"said7"`
	}
	ContinuitySaid8Binding struct {
		Earlier  slot.Count `slot:"earlier"`
		Withheld slot.Count `slot:"withheld"`
		Said1    slot.Said  `slot:"said1"`
		Said2    slot.Said  `slot:"said2"`
		Said3    slot.Said  `slot:"said3"`
		Said4    slot.Said  `slot:"said4"`
		Said5    slot.Said  `slot:"said5"`
		Said6    slot.Said  `slot:"said6"`
		Said7    slot.Said  `slot:"said7"`
		Said8    slot.Said  `slot:"said8"`
	}
)

// The bindings of a briefing that also says what the session's checks left
// unresolved: Open is their closed names, one line after the quotes, so a
// briefing holds seven quotes beside it and not eight. ContinuityStateBinding
// is that line under a header of its own, for a session with nothing to
// quote.
type (
	ContinuityStateBinding struct {
		Earlier  slot.Count    `slot:"earlier"`
		Withheld slot.Count    `slot:"withheld"`
		Open     slot.Approved `slot:"open"`
	}
	ContinuitySaid1StateBinding struct {
		Earlier  slot.Count    `slot:"earlier"`
		Withheld slot.Count    `slot:"withheld"`
		Said1    slot.Said     `slot:"said1"`
		Open     slot.Approved `slot:"open"`
	}
	ContinuitySaid2StateBinding struct {
		Earlier  slot.Count    `slot:"earlier"`
		Withheld slot.Count    `slot:"withheld"`
		Said1    slot.Said     `slot:"said1"`
		Said2    slot.Said     `slot:"said2"`
		Open     slot.Approved `slot:"open"`
	}
	ContinuitySaid3StateBinding struct {
		Earlier  slot.Count    `slot:"earlier"`
		Withheld slot.Count    `slot:"withheld"`
		Said1    slot.Said     `slot:"said1"`
		Said2    slot.Said     `slot:"said2"`
		Said3    slot.Said     `slot:"said3"`
		Open     slot.Approved `slot:"open"`
	}
	ContinuitySaid4StateBinding struct {
		Earlier  slot.Count    `slot:"earlier"`
		Withheld slot.Count    `slot:"withheld"`
		Said1    slot.Said     `slot:"said1"`
		Said2    slot.Said     `slot:"said2"`
		Said3    slot.Said     `slot:"said3"`
		Said4    slot.Said     `slot:"said4"`
		Open     slot.Approved `slot:"open"`
	}
	ContinuitySaid5StateBinding struct {
		Earlier  slot.Count    `slot:"earlier"`
		Withheld slot.Count    `slot:"withheld"`
		Said1    slot.Said     `slot:"said1"`
		Said2    slot.Said     `slot:"said2"`
		Said3    slot.Said     `slot:"said3"`
		Said4    slot.Said     `slot:"said4"`
		Said5    slot.Said     `slot:"said5"`
		Open     slot.Approved `slot:"open"`
	}
	ContinuitySaid6StateBinding struct {
		Earlier  slot.Count    `slot:"earlier"`
		Withheld slot.Count    `slot:"withheld"`
		Said1    slot.Said     `slot:"said1"`
		Said2    slot.Said     `slot:"said2"`
		Said3    slot.Said     `slot:"said3"`
		Said4    slot.Said     `slot:"said4"`
		Said5    slot.Said     `slot:"said5"`
		Said6    slot.Said     `slot:"said6"`
		Open     slot.Approved `slot:"open"`
	}
	ContinuitySaid7StateBinding struct {
		Earlier  slot.Count    `slot:"earlier"`
		Withheld slot.Count    `slot:"withheld"`
		Said1    slot.Said     `slot:"said1"`
		Said2    slot.Said     `slot:"said2"`
		Said3    slot.Said     `slot:"said3"`
		Said4    slot.Said     `slot:"said4"`
		Said5    slot.Said     `slot:"said5"`
		Said6    slot.Said     `slot:"said6"`
		Said7    slot.Said     `slot:"said7"`
		Open     slot.Approved `slot:"open"`
	}
)

// continuityOpen is the last line of a briefing that says the open checks.
// The slot renders inside its own quotes.
const continuityOpen = "\nunresolved checks recorded in this session: {open}."

// continuityHead is the briefing's header line: where the words come from,
// that rashomon keeps none of them, and the count of what is not shown.
const continuityHead = "rashomon record: the person's words from before this session's last compaction, newest first, " +
	"read from the transcript and not kept; {earlier} earlier and {withheld} withheld not shown."

// templatesContinuity is the continuity briefing's rows, one per line count,
// and the same with the open checks' line (templatesContinuityState).
func templatesContinuity() map[templateKey]template {
	rows := map[templateKey]template{
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuitySaid1Binding{})}: {
			id:     "continuity-briefing-said-1/v1",
			format: continuityHead + "\n{said1}",
		},
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuitySaid2Binding{})}: {
			id:     "continuity-briefing-said-2/v1",
			format: continuityHead + "\n{said1}\n{said2}",
		},
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuitySaid3Binding{})}: {
			id:     "continuity-briefing-said-3/v1",
			format: continuityHead + "\n{said1}\n{said2}\n{said3}",
		},
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuitySaid4Binding{})}: {
			id:     "continuity-briefing-said-4/v1",
			format: continuityHead + "\n{said1}\n{said2}\n{said3}\n{said4}",
		},
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuitySaid5Binding{})}: {
			id:     "continuity-briefing-said-5/v1",
			format: continuityHead + "\n{said1}\n{said2}\n{said3}\n{said4}\n{said5}",
		},
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuitySaid6Binding{})}: {
			id:     "continuity-briefing-said-6/v1",
			format: continuityHead + "\n{said1}\n{said2}\n{said3}\n{said4}\n{said5}\n{said6}",
		},
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuitySaid7Binding{})}: {
			id:     "continuity-briefing-said-7/v1",
			format: continuityHead + "\n{said1}\n{said2}\n{said3}\n{said4}\n{said5}\n{said6}\n{said7}",
		},
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuitySaid8Binding{})}: {
			id:     "continuity-briefing-said-8/v1",
			format: continuityHead + "\n{said1}\n{said2}\n{said3}\n{said4}\n{said5}\n{said6}\n{said7}\n{said8}",
		},
	}
	maps.Copy(rows, templatesContinuityState())
	return rows
}

// templatesContinuityState is the rows that end in the open checks' line.
func templatesContinuityState() map[templateKey]template {
	return map[templateKey]template{
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuityStateBinding{})}: {
			id: "continuity-briefing-state/v1",
			format: "rashomon record: session state carried across compaction; " +
				"{earlier} earlier and {withheld} withheld quotes not shown." + continuityOpen,
		},
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuitySaid1StateBinding{})}: {
			id:     "continuity-briefing-said-1-state/v1",
			format: continuityHead + "\n{said1}" + continuityOpen,
		},
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuitySaid2StateBinding{})}: {
			id:     "continuity-briefing-said-2-state/v1",
			format: continuityHead + "\n{said1}\n{said2}" + continuityOpen,
		},
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuitySaid3StateBinding{})}: {
			id:     "continuity-briefing-said-3-state/v1",
			format: continuityHead + "\n{said1}\n{said2}\n{said3}" + continuityOpen,
		},
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuitySaid4StateBinding{})}: {
			id:     "continuity-briefing-said-4-state/v1",
			format: continuityHead + "\n{said1}\n{said2}\n{said3}\n{said4}" + continuityOpen,
		},
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuitySaid5StateBinding{})}: {
			id:     "continuity-briefing-said-5-state/v1",
			format: continuityHead + "\n{said1}\n{said2}\n{said3}\n{said4}\n{said5}" + continuityOpen,
		},
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuitySaid6StateBinding{})}: {
			id:     "continuity-briefing-said-6-state/v1",
			format: continuityHead + "\n{said1}\n{said2}\n{said3}\n{said4}\n{said5}\n{said6}" + continuityOpen,
		},
		{pattern.ContinuityBriefing, reflect.TypeOf(ContinuitySaid7StateBinding{})}: {
			id:     "continuity-briefing-said-7-state/v1",
			format: continuityHead + "\n{said1}\n{said2}\n{said3}\n{said4}\n{said5}\n{said6}\n{said7}" + continuityOpen,
		},
	}
}
