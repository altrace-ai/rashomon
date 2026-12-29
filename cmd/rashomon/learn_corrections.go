package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"

	"github.com/altrace-ai/rashomon/v2/internal/learn"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// learnRulesUsage is the usage screen's entries for corrections and efficacy,
// joined as learnUsage is.
const learnRulesUsage = `  rashomon learn corrections [--min-sessions N] [--draft | --json |
           --apply [--local]]
                               count the acts you stopped, refused or turned
                               back in the sessions learn mine has read, and
                               draft a spec rule for each one that repeats;
                               --draft prints the drafts as a spec file;
                               --apply puts them into this project's
                               repository spec, or with --local your own local
                               one, which applies once rashomon spec trust
                               trusts it (never from an agent session);
                               without it, reads only; --min-sessions drafts
                               from N sessions rather than 3, and --apply
                               --local from one unless it is given; a draft
                               from fewer than 3 goes only to your local spec
  rashomon learn efficacy [--since DUR] [--json]
                               for each rule a file of instructions states,
                               say whether that file was loaded when a call
                               broke the rule, or that it is unknown; reads
                               only
`

// cmdLearnCorrections is `rashomon learn corrections`: the kept corrections by
// act, and the rules they draft. It writes nothing but, with --apply, those
// rules into the project's spec (applyCorrections), which an agent session does
// not get to do.
func cmdLearnCorrections(args []string, stdout io.Writer) error {
	var draft, asJSON, apply, local bool
	minSessions := 0 // 0 is not given
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--min-sessions":
			if minSessions != 0 {
				return errors.New("--min-sessions is given twice")
			}
			if i++; i == len(args) {
				return errors.New("--min-sessions needs a value")
			}
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 1 {
				return fmt.Errorf("--min-sessions takes a whole number of sessions, 1 or more, not %q", args[i])
			}
			minSessions = n
		case "--draft":
			draft = true
		case "--json":
			asJSON = true
		case "--apply":
			apply = true
		case "--local":
			local = true
		default:
			return fmt.Errorf("unknown argument %q", a)
		}
	}
	if draft && asJSON {
		return errors.New("learn corrections takes one of --draft and --json; --draft is a spec file, which is JSON already")
	}
	if apply && (draft || asJSON) {
		return errors.New("learn corrections --apply writes the drafts, so it takes neither --draft nor --json, which print them")
	}
	if local && !apply {
		return errors.New("learn corrections takes --local with --apply alone")
	}
	early := minSessions != 0 && minSessions < learn.CorrectionSessions
	if early && apply && !local {
		return errors.New("learn corrections --apply with --min-sessions below 3 requires --local so single-session drafts stage in spec.local.json")
	}
	if apply {
		if err := refuseSpecAgent("a spec's rules become notes to your agent once trusted", "learn corrections --apply"); err != nil {
			return err
		}
	}
	ps := []learn.CorrectionProposal{}
	l, err := openLedgerReadOnly()
	if err != nil && !errors.Is(err, store.ErrNoStore) {
		return err
	}
	if err == nil {
		if ps, err = learn.Corrections(l); err != nil {
			return err
		}
	}
	if early || local && minSessions == 0 {
		ps = learn.DraftLocal(ps, minSessions)
	}
	for i := range ps {
		if ps[i].Sessions < minSessions {
			ps[i].DraftRule = nil // a floor above the draft's own 3
		}
	}
	if apply {
		return applyCorrections(ps, local, stdout)
	}
	if asJSON {
		return writeIndented(stdout, ps)
	}
	return learn.FormatCorrections(stdout, ps, draft)
}

// writeIndented prints v as indented JSON.
func writeIndented(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
