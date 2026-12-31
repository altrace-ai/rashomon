package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/graph/archreport"
	"github.com/altrace-ai/rashomon/v2/internal/graph/engine"
	"github.com/altrace-ai/rashomon/v2/internal/graph/index"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/steer/pattern"
	"github.com/altrace-ai/rashomon/v2/internal/steer/render"
	"github.com/altrace-ai/rashomon/v2/internal/xray"
)

// graphUsage is the graph verb's lines on the usage screen (TRU2c: every
// sub-command and flag a disclosure paragraph names is a word here).
const graphUsage = `  rashomon graph index [--source] [--refresh] [DIR]
                               build DIR/.rashomon/graph.jsonl (default the
                               working directory) from DIR/.rashomon/graph.json:
                               the units' files through each language's
                               producer, the declared knowledge, and the rows
                               under DIR/.rashomon/knowledge/. When nothing is
                               at DIR/.rashomon/graph.json, write there once
                               the index is built, as a new file, the
                               configuration inferred from the repository's
                               manifest files; write nothing there when a
                               file, a directory or a link is already at that
                               name, when DIR/.rashomon is a link, when no unit
                               is inferred, when the configuration would be
                               over 64 KiB, or when the index cannot be built;
                               --refresh re-discovers units across all covered
                               languages and merges new units into an existing
                               DIR/.rashomon/graph.json while preserving
                               service_map and knowledge; --source reads Go
                               from its files where pgraph has not synced DIR,
                               with no call proven
  rashomon graph brief --prompt TEXT [--tf|--idf|--lessons] [--explain [--top N]] [DIR]
                               print the brief the prompt hook would deliver
                               for TEXT from DIR (--explain adds the scored
                               scope and candidate tables, capped at --top N,
                               default 50, --top 0 for all); the scorer flag
                               picks tf, idf or lessons (the hook reads
                               RASHOMON_GRAPH_SCORER)
  rashomon graph knowledge import FILE...
                               write the decisions, lessons and requirements
                               FILE... hold (a failure ledger, decision lines,
                               a directory of decision records, a truth table)
                               under .rashomon/knowledge/
                               of the index at or above the working directory,
                               each row keyed to this repository, then index
                               again; a new row is held until you trust it
  rashomon graph knowledge trust [--all] [ID...]
                               with no ID, list the rows of this repository's
                               .rashomon folder that are held: the agent is
                               not sent them until you trust them. With IDs,
                               or --all for every row held, show each row
                               whole on the terminal; they count as trusted
                               once the digest's first 8 characters are typed
                               back there, until their words or files change
  rashomon graph knowledge untrust ID...
                               take that trust back

` + graphUpdateUsage + graphCollisionsUsage + graphDoctorUsage + graphReconcileUsage

const graphUpdateUsage = `  rashomon graph update [--source] [--report FILE] [--view FILE] [DIR]
                               dynamically discover new or removed project units
                               across all covered languages (preserving
                               service_map and knowledge in DIR/.rashomon/graph.json),
                               incrementally rebuild DIR/.rashomon/graph.jsonl and
                               graph.ridx by reusing unchanged language subgraphs
                               via SHA-256 file digests (automatically reading Go
                               from source when pgraph has not synced DIR), print
                               community and hub telemetry, and optionally write
                               a Markdown architecture report (--report FILE) or
                               interactive HTML explorer (--view FILE)
  rashomon graph report [--out FILE] [--json] [--include-tests] [DIR]
                               analyze the repository's graph (including live
                               uncommitted working-tree edits over a saved index,
                               or zero-setup in-memory discovery) for community
                               clusters, God-node hubs, shared SQL/API dataflows,
                               cross-cutting bridges, Tarjan dependency cycles,
                               and onboarding questions; prints Markdown or JSON,
                               or writes FILE when --out is given; hubs, cycles
                               and entry points are production code's, and with
                               --include-tests test and doc/example code's too

`

func selectGraphBuilder(source, incremental bool) func(string, string, index.Config) (index.Result, error) {
	switch {
	case incremental && source:
		return index.BuildIncrementalFromSource
	case incremental:
		return index.BuildIncremental
	case source:
		return index.BuildFromSource
	default:
		return index.Build
	}
}

func graphUpdate(args []string, stdout io.Writer) error {
	opts := graphIndexRunOpts{
		dir:         ".",
		refresh:     true,
		incremental: true,
		autoSource:  true,
		pulse:       true,
	}
	var dirSet bool
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == flagSource:
			opts.source = true
		case arg == "--report":
			v, next, err := takeFlagValue(args, i, "--report")
			if err != nil {
				return err
			}
			opts.reportOut, i = v, next
		case strings.HasPrefix(arg, "--report="):
			opts.reportOut = strings.TrimPrefix(arg, "--report=")
			if opts.reportOut == "" {
				return errors.New("--report needs a file")
			}
		case arg == "--view":
			v, next, err := takeFlagValue(args, i, "--view")
			if err != nil {
				return err
			}
			opts.viewOut, i = v, next
		case strings.HasPrefix(arg, "--view="):
			opts.viewOut = strings.TrimPrefix(arg, "--view=")
			if opts.viewOut == "" {
				return errors.New("--view needs a file")
			}
		case strings.HasPrefix(arg, "-"):
			return fmt.Errorf("unknown argument %q", arg)
		case dirSet:
			return errors.New("graph update takes at most one DIR")
		default:
			opts.dir, dirSet = arg, true
		}
	}
	if opts.reportOut != "" {
		if err := checkReconcileOut(opts.reportOut); err != nil {
			return err
		}
	}
	if opts.viewOut != "" {
		if err := checkReconcileOut(opts.viewOut); err != nil {
			return err
		}
	}
	return runGraphIndex(opts, stdout)
}

const keyGraph = "graph"

func graphFinding(b indexBrief, key string, afterSeq int64, digest func(string) string) (steer.Finding, bool) {
	if b.Empty() {
		return steer.Finding{}, false
	}
	var rec render.Message
	if digest != nil {
		r, err := b.Record(digest)
		if err != nil {
			return steer.Finding{}, false
		}
		rec = r
	}
	return briefFinding(b, b.Message, rec, key, afterSeq), true
}

func briefFinding(b indexBrief, m, rec render.Message, key string, afterSeq int64) steer.Finding {
	prio, _ := pattern.Priority(pattern.TaskPreflight)
	return steer.Finding{Pattern: pattern.TaskPreflight, Key: key, Priority: prio, MaxLevel: steer.LevelNudge,
		StopForm: steer.StopFormNone, Message: m, Record: rec, AfterSeq: afterSeq, Unit: string(b.Unit),
		Source: steer.Source{Kind: steer.SourceGraph, ID: string(b.First), Tier: string(b.Tier)}}
}

func hookScorer() engine.Options {
	scorer := os.Getenv("RASHOMON_GRAPH_SCORER")
	return engine.Options{IDF: scorer != "tf", Lessons: scorer == "lessons", Turn1Routing: true}
}

func finishGraphUpdateOutputs(root string, r index.Result, opts graphIndexRunOpts, stdout io.Writer) error {
	if !opts.pulse && opts.reportOut == "" && opts.viewOut == "" {
		return nil
	}
	reg := index.Wire()
	rev := graph.RevCommit(r.Header.Rev.Commit)
	rep := archreport.Build(r.Store, r.Header, rev, archreport.Options{
		RepoName:    r.Header.Repo,
		SourceLabel: "indexed commit " + r.Header.Rev.Commit,
		LangName:    reg.Name,
	})
	if opts.pulse {
		fmt.Fprintln(stdout, archreport.PulseLine(rep))
	}
	if opts.reportOut != "" {
		md := []byte(archreport.FormatMarkdown(rep))
		if err := writeShareFile(opts.reportOut, md); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "wrote architecture report -> %s\n", shown(opts.reportOut))
	}
	if opts.viewOut != "" {
		if err := xray.View(root, opts.viewOut, stdout, os.Stderr); err != nil {
			return err
		}
	}
	return nil
}

func graphArchReport(args []string, stdout io.Writer) error {
	var outFile string
	var asJSON, includeTests bool
	var dirs []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			asJSON = true
		case arg == "--include-tests":
			includeTests = true
		case arg == "--out":
			v, next, err := takeFlagValue(args, i, "--out")
			if err != nil {
				return err
			}
			outFile, i = v, next
		case strings.HasPrefix(arg, "--out="):
			outFile = strings.TrimPrefix(arg, "--out=")
			if outFile == "" {
				return errors.New("--out needs a file")
			}
		case strings.HasPrefix(arg, "-"):
			return fmt.Errorf("unknown argument %q", arg)
		default:
			dirs = append(dirs, arg)
		}
	}
	if outFile != "" {
		if err := checkReconcileOut(outFile); err != nil {
			return err
		}
	}
	dir, err := oneDir("graph report", dirs)
	if err != nil {
		return err
	}
	g, err := graphAt(dir)
	if err != nil {
		return err
	}
	defer graph.CloseView(g.s) //nolint:errcheck // read only

	reg := index.Wire()
	rep := archreport.Build(g.s, g.hdr, g.rev, archreport.Options{
		RepoName:      g.hdr.Repo,
		SourceLabel:   g.from,
		DirtyModified: g.dirty.Modified,
		DirtyAdded:    g.dirty.Added,
		DirtyDeleted:  g.dirty.Deleted,
		LangName:      reg.Name,
		IncludeTests:  includeTests,
	})
	var payload []byte
	if asJSON {
		payload, err = archreport.MarshalJSON(rep)
		if err != nil {
			return err
		}
	} else {
		payload = []byte(archreport.FormatMarkdown(rep))
	}
	if outFile != "" {
		if err := writeShareFile(outFile, payload); err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "Wrote %s\n", shown(outFile))
		return err
	}
	_, err = stdout.Write(payload)
	return err
}
