package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/internal/lanes"
	"github.com/altrace-ai/rashomon/internal/store"
)

// lanesUsage is the usage screen's lanes entry.
const lanesUsage = `  rashomon lanes [--json] [DIR]
                               the sessions recorded in the last 30 minutes in
                               DIR's repository, its worktrees among them:
                               each one's branch, the files it wrote and its
                               failing checks, then the files two of them
                               wrote; writes nothing

`

// lanesSchema names the shape of `lanes --json`.
const lanesSchema = "lanes/1"

// lanesDoc is `lanes --json`. A list whose complete key is false may be short
// of an entry, for the reasons its not_known key gives.
type lanesDoc struct {
	Schema           string          `json:"schema"`
	AtMS             int64           `json:"at_unix_ms"`
	Worktree         string          `json:"worktree"`
	Lanes            []lanes.Lane    `json:"lanes"`
	Overlaps         []lanes.Overlap `json:"overlaps"`
	OverlapsComplete bool            `json:"overlaps_complete"`
	OverlapsNotKnown []string        `json:"overlaps_not_known"`
}

// cmdLanes is `rashomon lanes [--json] [DIR]`. It reads the store and the git
// directory, and writes nothing.
func cmdLanes(args []string, stdout io.Writer) error {
	asJSON, dirs := false, []string(nil)
	for _, a := range args {
		switch {
		case a == "--json":
			asJSON = true
		case strings.HasPrefix(a, "-"):
			return fmt.Errorf("unknown argument %q", a)
		default:
			dirs = append(dirs, a)
		}
	}
	dir, err := oneDir("lanes", dirs)
	if err != nil {
		return err
	}
	// A mistyped DIR would read as the repository above it.
	if _, ok := briefRoot(dir); !ok {
		return fmt.Errorf("%q is not a directory this process can read", dir)
	}
	st, err := openStoreForRead()
	if err != nil && !errors.Is(err, store.ErrNoStore) {
		return err
	}
	now := time.Now()
	v, err := lanes.Gather(st, dir, now)
	if err != nil {
		return err
	}
	doc := lanesDocOf(v, now)
	if asJSON {
		return printLanesJSON(stdout, doc)
	}
	_, err = io.WriteString(stdout, lanesText(doc, st != nil, now))
	return err
}

// lanesDocOf is the view with its overlaps.
func lanesDocOf(v lanes.View, now time.Time) lanesDoc {
	doc := lanesDoc{Schema: lanesSchema, AtMS: now.UnixMilli(), Worktree: v.Worktree, Lanes: v.Lanes,
		Overlaps: lanes.Overlaps(v.Lanes), OverlapsNotKnown: []string{}}
	for _, h := range v.Holes() {
		why := h.Why
		if h.Session != "" {
			why = "session " + shortSession(h.Session) + ": " + why
		}
		doc.OverlapsNotKnown = append(doc.OverlapsNotKnown, why)
	}
	doc.OverlapsComplete = len(doc.OverlapsNotKnown) == 0
	return doc
}
