package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/spec"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// lcProse is a request that names no file, so its prompt reads no index and
// leaves no conflict base (briefsPrompt).
const lcProse = "refactor the graph package"

// lcNoBase fails the test, named, unless nothing stands at the session's
// conflict base path.
func lcNoBase(t *testing.T, s *planSession, when string) {
	t.Helper()
	if _, err := os.Lstat(s.basePath()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s: the conflict base path is %v, want nothing there", when, err)
	}
}

// TestLazyConflict_AProsePromptsFirstEditIsStillChecked: a prompt in prose
// leaves no conflict base, and the turn's first edit across b1 cuts it, gives
// the note and keeps the check; the next edit reads the base the first one cut
// and never the index, whose body is broken by then. Over the binary index and
// over records alone. Break: leave the base to the prompt, and the edit is not
// checked; or cut it at every edit.
func TestLazyConflict_AProsePromptsFirstEditIsStillChecked(t *testing.T) {
	for _, records := range []bool{false, true} {
		name := "binary index"
		if records {
			name = "records alone"
		}
		t.Run(name, func(t *testing.T) {
			s := cfSession(t, store.RecordScopeV5, true)
			if records {
				lcRecordsAlone(t, s.project)
			}
			s.prompt(lcProse)
			lcNoBase(t, s, "premise: after a prompt in prose")

			if out := s.land("toolu_lc1", cfGraph, cfCross); !strings.Contains(out, cfNote) {
				t.Fatalf("the first edit across b1 printed %q, want %q", out, cfNote)
			}
			cb, ok := readConflictBase(s.basePath())
			if !ok || cb.Commit != planCommit {
				t.Fatalf("the edit left the base %+v (%v), want one at %s", cb.Commit, ok, planCommit)
			}
			cs := s.run().ConflictChecks
			if len(cs) != 1 || len(cs[0].Rows) != 1 || cs[0].Rows[0].Kind != "boundary_cross" {
				t.Fatalf("checks %+v, want one with one boundary_cross row", cs)
			}

			s.breakIndexBody()
			s.land("toolu_lc2", cfGraph, "package graph\n")
			if cs := s.run().ConflictChecks; len(cs) != 2 || len(cs[1].Rows) != 0 {
				t.Errorf("checks %+v, want a second with no row, from the base alone", cs)
			}

			// After a mid-session commit and re-index, the next prompt clears the
			// stale conflict base so that turn's first edit cuts a fresh base at c2.
			cfIndex(t, s.project, "c2")
			if records {
				lcRecordsAlone(t, s.project)
			}
			s.prompt(lcProse)
			lcNoBase(t, s, "after a new prompt on a re-indexed commit")
			s.land("toolu_lc3", cfGraph, cfCross)
			if cb2, ok2 := readConflictBase(s.basePath()); !ok2 || cb2.Commit != "c2" {
				t.Errorf("after re-index at c2, base commit = %q (%v), want c2", cb2.Commit, ok2)
			}
			if cs := s.run().ConflictChecks; len(cs) != 3 || cs[2].Commit != "c2" || len(cs[2].Rows) != 1 || cs[2].Rows[0].Kind != "boundary_cross" {
				t.Errorf("after re-index at c2 and new prompt, checks = %+v, want third check at c2 with boundary_cross", cs)
			}
		})
	}
}

// lcRecordsAlone rewrites the project's index as records with no binary index
// beside them, as an older version left one.
func lcRecordsAlone(t *testing.T, project string) {
	t.Helper()
	if err := os.Remove(filepath.Join(project, filepath.FromSlash(graph.RidxFile))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(project, filepath.FromSlash(graph.GraphFile))
	hdr, err := graph.ReadIndexHeader(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := `"` + hdr.Ridx + `"`
	if hdr.Ridx == "" || bytes.Count(data, []byte(digest)) != 1 {
		t.Fatalf("premise: the header's digest %q is not in the index once", hdr.Ridx)
	}
	if err := os.WriteFile(path, bytes.Replace(data, []byte(digest), []byte(`""`), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	if hdr, err := graph.ReadIndexHeader(path); err != nil || hdr.Ridx != "" {
		t.Fatalf("premise: the header still names a binary index (%q, %v)", hdr.Ridx, err)
	}
}

// TestLazyConflict_CutsNoBaseItWasNotAskedFor: no base is cut where the
// session holds no prompt, where it keeps no content, where its record scope is
// v4, where no trusted rule asks for one, and where the index is of another
// commit than the edit's tree; none of those edits is checked. What stands at
// the path already is left as it is. Break: drop the condition a case names.
func TestLazyConflict_CutsNoBaseItWasNotAskedFor(t *testing.T) {
	for _, c := range []struct {
		name, scope string
		kept        bool
		set         func(t *testing.T, s *planSession)
	}{
		{"no prompt", store.RecordScopeV5, true, func(*testing.T, *planSession) {}},
		{"content not kept", store.RecordScopeV5, false, func(_ *testing.T, s *planSession) { s.prompt(lcProse) }},
		{"record scope v4", store.RecordScopeV4, true, func(_ *testing.T, s *planSession) { s.prompt(lcProse) }},
		{"an untrusted spec", store.RecordScopeV5, true, func(t *testing.T, s *planSession) {
			if err := hook.WriteSpecBindings(s.root, &spec.Bindings{}); err != nil {
				t.Fatal(err)
			}
			s.prompt(lcProse)
		}},
		{"no rule a base is for", store.RecordScopeV5, true, func(t *testing.T, s *planSession) {
			cfBindSpecText(t, s.root, s.project, `{"rashomon_spec": 1, "rules": [`+
				`{"id": "f1", "kind": "forbid_command", "command": {"argv": ["zqxvwurble"]}, "why": "w", "hard_control": "h"}]}`)
			s.prompt(lcProse)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := cfSession(t, c.scope, c.kept)
			c.set(t, s)
			if out := s.land("toolu_lc1", cfGraph, cfCross); cfSaysAConflict(out) {
				t.Errorf("the edit printed %q, want no conflict", out)
			}
			lcNoBase(t, s, "after the edit")
			if n := len(s.run().ConflictChecks); n != 0 {
				t.Errorf("%d checks, want 0", n)
			}
		})
	}

	t.Run("something stands there", func(t *testing.T) {
		s := cfSession(t, store.RecordScopeV5, true)
		s.prompt(lcProse)
		const held = "not a base\n"
		if err := os.MkdirAll(filepath.Dir(s.basePath()), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.basePath(), []byte(held), 0o600); err != nil {
			t.Fatal(err)
		}
		if out := s.land("toolu_lc1", cfGraph, cfCross); cfSaysAConflict(out) {
			t.Errorf("the edit printed %q, want no conflict", out)
		}
		if got, err := os.ReadFile(s.basePath()); err != nil || string(got) != held {
			t.Errorf("the path holds %q (%v), want what stood there", got, err)
		}
	})
}
