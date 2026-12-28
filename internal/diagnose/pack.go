package diagnose

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/altrace-ai/rashomon/v2/internal/graph/knowledge"
	"github.com/altrace-ai/rashomon/v2/internal/rootio"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/spec/compile"
)

// The files of a pack. Each is a draft under a name no reader loads: nothing
// in a pack applies until a person moves it into place.
const (
	PackSpec      = ".claude/rashomon/spec.draft.json"
	PackKnowledge = "knowledge.candidates.json"
	PackReport    = "diagnose-report.json"
)

// packMax bounds each file written.
const packMax = 16 << 20

// ErrPackExists is WritePack's refusal of a directory that already holds one
// of a pack's files: a draft may have been edited by hand since.
var ErrPackExists = errors.New("diagnose: the directory already holds a pack's file; nothing was written")

// WritePack writes the report's drafts and the report itself into dir, making
// it where it is not there. Every file is encoded and checked, its size too,
// before the first is written, and each is put in place whole.
func WritePack(dir string, rep Report) error {
	draft, err := compile.BuildSpec(specCandidates(rep))
	if err != nil {
		return err
	}
	files := []struct {
		name string
		v    any
	}{{PackSpec, draft}, {PackKnowledge, candidates(rep)}, {PackReport, rep}}
	content := make([][]byte, len(files))
	for i, f := range files {
		if content[i], err = json.MarshalIndent(f.v, "", "  "); err != nil {
			return err
		}
		content[i] = append(content[i], '\n')
		if len(content[i]) > packMax {
			return fmt.Errorf("diagnose: %s would be over %d bytes, and nothing was written; ask for fewer days", f.name, packMax)
		}
	}
	if _, _, err := spec.Parse(content[0]); err != nil {
		return fmt.Errorf("diagnose: the drafted spec does not parse, and nothing was written: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close() //nolint:errcheck // it holds only a directory handle
	for _, f := range files {
		if _, err := root.Lstat(filepath.FromSlash(f.name)); err == nil {
			return fmt.Errorf("%w (%s)", ErrPackExists, f.name)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	for i, f := range files {
		if err := rootio.ReplaceFile(root, filepath.FromSlash(f.name), 0o600, packMax, func(w io.Writer) error {
			_, err := w.Write(content[i])
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

// specCandidates is the gates and rules worth adding, for compile.BuildSpec to
// draft: only one that would have stopped no clean session, and none that
// redaction took a word out of. A gate the spec already has is not a draft of
// anything.
func specCandidates(rep Report) []compile.Candidate {
	var out []compile.Candidate
	for i := range rep.Clusters {
		c := &rep.Clusters[i]
		if c.Preview == nil {
			continue
		}
		cand := compile.Candidate{
			Origin: spec.RuleOrigin{SourceKind: spec.OriginDiagnose, SourceRef: c.ID},
			Score: &compile.ReplayScore{TrueHits: c.Preview.MatchedFailures, FalseBlocks: c.Preview.FalseBlocks,
				CleanSessions: c.Preview.CleanSessions},
		}
		if c.Gate != nil && !c.Basis.G && !gone(c.Gate.Argv) && c.Gate.ID != "" {
			cand.Gate = c.Gate
		}
		if c.Rule != nil && !gone(matched(c.Rule)) && c.Rule.ID != "" {
			cand.Rule = c.Rule
		}
		out = append(out, cand)
	}
	return out
}

// matched is the paths and command words a rule matches.
func matched(r *spec.Rule) []string {
	words := slices.Clone(r.Paths)
	if r.Command != nil {
		words = append(words, r.Command.Argv...)
	}
	return words
}

// gone is whether redaction took a word out of what a gate or rule matches: it
// would match nothing, and one that holds nothing is worse than none.
func gone(words []string) bool {
	return compile.Gone(words, gonePath, goneEmail, goneLink)
}

// candidates is the lessons as knowledge rows a person has yet to approve.
func candidates(rep Report) knowledge.File {
	f := knowledge.File{Schema: knowledge.Schema, Rows: []knowledge.Row{}}
	none := []string{}
	for i := range rep.Clusters {
		c := &rep.Clusters[i]
		if c.Lesson == "" {
			continue
		}
		paths := none
		if c.Where != "" {
			paths = []string{c.Where}
		}
		f.Rows = append(f.Rows, knowledge.Row{Schema: knowledge.Schema, ID: "diagnose-" + c.ID, Kind: knowledge.KindLesson,
			Title: c.Title, Clause: c.Lesson, Text: c.Reason, Source: knowledge.Source{File: PackReport, Row: c.ID},
			AppliesTo: none, Scope: knowledge.Scope{Paths: paths, Languages: none}, Status: knowledge.StatusCandidate,
			Supersedes: none, Contradicts: none, Evidence: none, Tier: knowledge.TierInferred,
			Steps: []knowledge.Step{}, Invariants: []knowledge.Invariant{}, Predicates: []knowledge.Predicate{}})
	}
	return f
}
