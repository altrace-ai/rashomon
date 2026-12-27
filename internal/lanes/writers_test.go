package lanes

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	return r.opened(repo, recent)
}

// opened is the names of the runs of recent that are opened for repo.
func (r peerRig) opened(repo *repository, recent []string) []string {
	var out []string
	for _, run := range repo.peers(&store.RunTails{Store: r.st}, recent) {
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
	seven := []string{"0", "2", "3", "4", "5", "6", "7"}
	if got, want := r.peers(slices.Concat(seven, []string{"near", "far"})...), append(seven, "far"); !slices.Equal(got, want) {
		t.Errorf("opened %q, want %q: the one whose place cannot be told, not the one elsewhere", got, want)
	}
}

// TestLAN2s_EightLiveRunsAreNotPlaced: where every live run is opened, where
// each works decides nothing and is not looked up: a session may work on a
// disk that no longer answers.
func TestLAN2s_EightLiveRunsAreNotPlaced(t *testing.T) {
	r := newPeerRig(t)
	ids := []string{"0", "1", "2", "3", "4", "5", "6", "7"}
	for _, id := range append(ids, "ended") {
		r.coverage(id, store.PhaseStart, r.other)
	}
	r.coverage("ended", store.PhaseEnd, r.other)
	repo, _, ok := openRepo(r.repo)
	if !ok {
		t.Fatal("no repository")
	}
	if got := r.opened(repo, append([]string{"ended"}, ids...)); !slices.Equal(got, ids) {
		t.Errorf("opened %q, want %q", got, ids)
	}
	if len(repo.seen) != 0 {
		t.Errorf("%d directories looked up, want none", len(repo.seen))
	}
}

// TestLAN2t_AnEndLongerThanTheReadIsAnEnd: a session that ended in a
// directory whose name alone fills more than 4 KiB takes no place.
func TestLAN2t_AnEndLongerThanTheReadIsAnEnd(t *testing.T) {
	r := newPeerRig(t)
	long := "/" + strings.Repeat("&", store.MaxPathBytes-1) // six bytes each in JSON
	for _, id := range []string{"live", "ended"} {
		r.coverage(id, store.PhaseStart, r.repo)
		r.coverage(id, store.PhasePost, long)
	}
	r.coverage("ended", store.PhaseEnd, long)
	if got, want := r.peers("ended", "live"), []string{"live"}; !slices.Equal(got, want) {
		t.Errorf("opened %q, want %q", got, want)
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

// TestLAN2u_OnlyWhatMayBeTheFileIsPlaced: of the paths with the file's name,
// one that ends as the file does and one that opens it through a link are
// placed, and the directories of the others are not looked up.
func TestLAN2u_OnlyWhatMayBeTheFileIsPlaced(t *testing.T) {
	r := newPeerRig(t)
	for _, dir := range []string{"api", "web"} {
		if err := os.Mkdir(filepath.Join(r.repo, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(r.repo, dir, "index.ts"), []byte("a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(r.repo, "api"), filepath.Join(r.repo, "link")); err != nil {
		t.Skip(err)
	}
	repo, _, ok := openRepo(r.repo)
	if !ok {
		t.Fatal("no repository")
	}
	at := repo.only(filepath.Join(r.repo, "api", "index.ts"), "api/index.ts")
	for _, p := range []string{filepath.Join(r.repo, "web", "index.ts"), filepath.Join(r.other, "index.ts")} {
		if _, _, ok := at(p); ok || len(repo.seen) != 0 {
			t.Errorf("%s: %v, %d directories looked up", p, ok, len(repo.seen))
		}
	}
	for _, dir := range []string{"api", "link"} {
		if root, rel, ok := at(filepath.Join(r.repo, dir, "index.ts")); root != r.repo || rel != "api/index.ts" || !ok {
			t.Errorf("%s: %q, %q, %v", dir, root, rel, ok)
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
