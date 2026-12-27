package lanes

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/internal/shape"
	"github.com/altrace-ai/rashomon/internal/store"
)

// peerRig is a repository and a store that other sessions are recorded in.
type peerRig struct {
	t           *testing.T
	st          *store.Store
	repo, other string
}

func newPeerRig(t *testing.T) peerRig {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := peerRig{t: t, st: st}
	for _, dir := range []*string{&r.repo, &r.other} {
		if *dir, err = filepath.EvalSymlinks(t.TempDir()); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(*dir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(*dir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func (r peerRig) coverage(id, phase, cwd string) {
	r.t.Helper()
	if err := r.st.AppendCoverage(store.Coverage{Type: store.TypeCoverage, SchemaVersion: store.SessionSchemaVersion,
		RecordedAtMS: time.Now().UnixMilli(), SessionID: id, Phase: phase, State: store.StateVerified, CWD: cwd}); err != nil {
		r.t.Fatal(err)
	}
}

// pad appends copies of the last line of the run's file until at least size
// bytes follow what the file held.
func (r peerRig) pad(id, file string, size int) {
	r.t.Helper()
	path := filepath.Join(r.st.RunDir(id), file)
	whole, err := os.ReadFile(path)
	if err != nil {
		r.t.Fatal(err)
	}
	line := whole[bytes.LastIndexByte(whole[:len(whole)-1], '\n')+1:]
	more := bytes.Repeat(line, size/len(line)+1)
	if err := os.WriteFile(path, append(whole, more...), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r peerRig) peers(recent ...string) []string {
	r.t.Helper()
	repo, _, ok := openRepo(r.repo)
	if !ok {
		r.t.Fatal("no repository")
	}
	var out []string
	for _, run := range repo.peers(r.st, recent) {
		out = append(out, run.Dir)
	}
	return out
}

// TestLAN2n_ThePeersAreTheFirstEightNotEnded: eight runs are opened, an ended
// one is none of them, and a run's place is read from the last 4 KiB of its
// coverage: what lies before is not read.
func TestLAN2n_ThePeersAreTheFirstEightNotEnded(t *testing.T) {
	r := newPeerRig(t)
	ids := []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"}
	for _, id := range ids {
		r.coverage(id, store.PhaseStart, r.repo)
	}
	r.coverage("1", store.PhaseEnd, r.repo)
	if got, want := r.peers(ids...), []string{"0", "2", "3", "4", "5", "6", "7", "8"}; !slices.Equal(got, want) {
		t.Errorf("opened %q, want %q", got, want)
	}

	// Each of these last named the other repository, then recorded lines
	// naming no directory: "near" for a little under 4 KiB, "far" for more.
	for id, size := range map[string]int{"near": 3600, "far": 4200} {
		r.coverage(id, store.PhaseStart, r.other)
		r.coverage(id, store.PhasePost, "")
		r.pad(id, store.FileCoverage, size-400)
	}
	for id, within := range map[string]bool{"near": true, "far": false} {
		info, err := os.Stat(filepath.Join(r.st.RunDir(id), store.FileCoverage))
		if err != nil {
			t.Fatal(err)
		}
		if size := info.Size(); within != (size < peerEnd) || size < 3<<10 || size > 5<<10 {
			t.Fatalf("%s has %d bytes of coverage", id, size)
		}
	}
	if got, want := r.peers("near", "far"), []string{"far", "near"}; !slices.Equal(got, want) {
		t.Errorf("opened %q, want %q: the one whose place cannot be told first", got, want)
	}
}

// TestLAN2o_TheLast256KiBOfTheRecordsAreRead: a write within them is found
// and one before them is not.
func TestLAN2o_TheLast256KiBOfTheRecordsAreRead(t *testing.T) {
	for size, found := range map[int]bool{250 << 10: true, 262 << 10: false} {
		r := newPeerRig(t)
		r.coverage("s", store.PhaseStart, r.repo)
		path, now := filepath.Join(r.repo, "x.go"), time.Now()
		if err := r.st.AppendDeclaration(store.Declaration{Type: store.TypeDeclaration, SchemaVersion: store.CallSchemaVersion,
			RecordedAtMS: now.UnixMilli(), SessionID: "s", ToolUseID: "w", ToolName: "Edit",
			Shape: shape.Shape{VerbClass: shape.VerbWrite}, DeclarationV5: store.DeclarationV5{FilePath: &path}}); err != nil {
			t.Fatal(err)
		}
		if err := r.st.AppendExecution(store.Execution{Type: store.TypeExecution, SchemaVersion: store.CallSchemaVersion,
			RecordedAtMS: now.UnixMilli(), SessionID: "s", ToolUseID: "w", ToolName: "Edit", Outcome: store.ExecOK}); err != nil {
			t.Fatal(err)
		}
		r.pad("s", store.FileRecords, size)
		if _, got := Writers(r.st, []string{"s"}, path, now); (len(got) == 1) != found {
			t.Errorf("a write followed by %d bytes: %+v, want found %v", size, got, found)
		}
	}
}

// TestLAN2p_WhatIsNotNamedInTheBytesIsNotParsed: the search misses no
// spelling of the name the parse would match.
func TestLAN2p_WhatIsNotNamedInTheBytesIsNotParsed(t *testing.T) {
	for _, c := range []struct {
		base, bytes string
		want        bool
	}{
		{"list.go", `{"file_path":"/r/list.go"}`, true},
		{"list.go", `{"written_paths":["api/LIST.GO"]}`, true},
		{"List.go", `{"file_path":"/r/list.go"}`, true},
		{"list.go", `{"file_path":"/r/other.go"}`, false},
		{"list.go", "", false},
		{"list.go", "{\"file_path\":\"li\u017ft.go\"}", true}, // the long s
		{"kit.go", "{\"file_path\":\"\u212ait.go\"}", true},   // the Kelvin sign
		{"kit.go", "{\"file_path\":\"li\u017ft.go\"}", false}, // no s to fold
		{"a&b.go", `{"file_path":"/r/a\u0026b.go"}`, true},
		{"a<b.go", "", true},
		{"a>b.go", "", true},
		{`a"b.go`, "", true},
		{`a\b.go`, "", true},
		{"a\tb.go", "", true},
		{"a\x7fb.go", "", true},
		{"\u00fcn.go", "", true},  // composed
		{"u\u0308n.go", "", true}, // and decomposed
	} {
		if got := named(c.base)([]byte(c.bytes)); got != c.want {
			t.Errorf("%+q in %+q: %v, want %v", c.base, c.bytes, got, c.want)
		}
	}
}

// TestLAN2q_APathIsPlacedOnce: the directories of a path are read once
// however often it is asked for.
func TestLAN2q_APathIsPlacedOnce(t *testing.T) {
	asked := 0
	at := once(func(path string) (string, string, bool) {
		asked++
		return "/r", path, path != "out"
	})
	for range 3 {
		for path, want := range map[string]bool{"a": true, "out": false} {
			if root, rel, ok := at(path); root != "/r" || rel != path || ok != want {
				t.Errorf("%s: %q, %q, %v", path, root, rel, ok)
			}
		}
	}
	if asked != 2 {
		t.Errorf("asked %d times of two paths", asked)
	}
}
