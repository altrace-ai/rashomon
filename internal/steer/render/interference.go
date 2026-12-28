package render

import (
	"reflect"

	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render/slot"
)

// The agent-interference note: at the edit of a file another live session of
// the repository wrote, that it did, how long ago and in which checkout. It
// names no session and says nothing of what either write holds.

// InterferenceBinding is the note's slots: the file by its path in the
// repository, how long ago the other write was, and where it was.
type InterferenceBinding struct {
	Path    slot.Path `slot:"path"`
	Minutes slot.Age  `slot:"minutes"`
	Where   slot.Enum `slot:"where"`
}

// InterferenceUnnamedBinding is that note for a path the path slot refuses:
// the call just made names the file to the one who made it.
type InterferenceUnnamedBinding struct {
	Minutes slot.Age  `slot:"minutes"`
	Where   slot.Enum `slot:"where"`
}

// templatesInterference is the two rows of the table templates returns.
func templatesInterference() map[templateKey]template {
	return map[templateKey]template{
		{pattern.AgentInterference, reflect.TypeOf(InterferenceBinding{})}: {
			id: "agent-interference/v1",
			format: "rashomon record: another session in this repository wrote {path} {minutes}, in {where}; " +
				"this session has now written it too.",
		},
		{pattern.AgentInterference, reflect.TypeOf(InterferenceUnnamedBinding{})}: {
			id: "agent-interference-unnamed/v1",
			format: "rashomon record: another session in this repository wrote the file this call edited {minutes}, in {where}; " +
				"this session has now written it too.",
		},
	}
}
