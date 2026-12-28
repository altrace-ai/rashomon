package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/altrace-ai/rashomon/v2/internal/learn"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// learnRulesUsage is the usage screen's entries for corrections and efficacy,
// joined as learnUsage is.
const learnRulesUsage = `  rashomon learn corrections [--draft | --json | --apply [--local]]
                               count the acts you stopped, refused or turned
                               back in the sessions learn mine has read, and
                               draft a spec rule for each one that repeats;
                               --draft prints the drafts as a spec file;
                               --apply puts them into this project's
                               repository spec, or with --local your own local
                               one, which applies once rashomon spec trust
                               trusts it (never from an agent session);
                               without it, reads only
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
	for _, a := range args {
		switch a {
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
