package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/altrace-ai/rashomon/internal/lanes"
	"github.com/altrace-ai/rashomon/internal/shape"
	"github.com/altrace-ai/rashomon/internal/store"
)

// lanesRig is a store and a repository on branch main, with sessions recorded
// into it as the hooks record them.
type lanesRig struct {
	t     *testing.T
	st    *store.Store
	repo  string
	calls int
}

func newLanesRig(t *testing.T) *lanesRig {
	t.Helper()
	home := filepath.Join(t.TempDir(), "store")
	t.Setenv("RASHOMON_HOME", home)
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r := &lanesRig{t: t, st: st, repo: repo}
	r.file(repo, ".git/HEAD", "ref: refs/heads/main\n")
	return r
}

// file writes body at root's rel and returns its path.
func (r *lanesRig) file(root, rel, body string) string {
	r.t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		r.t.Fatal(err)
	}
	return path
}

// worktree is a linked worktree of the repository, on branch, inside it.
func (r *lanesRig) worktree(name, branch string) string {
	r.t.Helper()
	gitDir := filepath.Join(r.repo, ".git", "worktrees", name)
	r.file(r.repo, ".git/worktrees/"+name+"/HEAD", "ref: refs/heads/"+branch+"\n")
	r.file(r.repo, ".git/worktrees/"+name+"/commondir", "../..\n")
	root := filepath.Join(r.repo, "trees", name)
	r.file(root, ".git", "gitdir: "+gitDir+"\n")
	return root
}

// rigSession is one recorded session: its directory, and how long ago its
// records are.
type rigSession struct {
	r       *lanesRig
	id, cwd string
	age     time.Duration
}

func (r *lanesRig) session(id, cwd string, age time.Duration) rigSession {
	r.t.Helper()
	s := rigSession{r, id, cwd, age}
	s.coverage(store.PhaseStart)
	return s
}

func (s rigSession) at() int64 { return time.Now().Add(-s.age).UnixMilli() }

func (s rigSession) coverage(phase string) {
	s.r.t.Helper()
	if err := s.r.st.AppendCoverage(store.Coverage{Type: store.TypeCoverage, SchemaVersion: store.SessionSchemaVersion,
		RecordedAtMS: s.at(), SessionID: s.id, Phase: phase, State: store.StateVerified, CWD: s.cwd}); err != nil {
		s.r.t.Fatal(err)
	}
}

// call records one declaration and, with an outcome, its execution.
func (s rigSession) call(d store.Declaration, outcome string, exit int) {
	s.r.t.Helper()
	s.r.calls++
	d.Type, d.SchemaVersion, d.RecordedAtMS = store.TypeDeclaration, store.CallSchemaVersion, s.at()
	d.SessionID, d.ToolUseID, d.CWD = s.id, fmt.Sprintf("toolu-%d", s.r.calls), &s.cwd
	if err := s.r.st.AppendDeclaration(d); err != nil {
		s.r.t.Fatal(err)
	}
	if outcome == "" {
		return
	}
	x := store.Execution{Type: store.TypeExecution, SchemaVersion: store.CallSchemaVersion, RecordedAtMS: s.at(),
		SessionID: s.id, ToolUseID: d.ToolUseID, ToolName: d.ToolName, Outcome: outcome}
	if outcome == store.ExecFailed {
		x.ExitCode = &exit
	}
	if err := s.r.st.AppendExecution(x); err != nil {
		s.r.t.Fatal(err)
	}
}

// edit records a landed Edit of path at record scope v5.
func (s rigSession) edit(path string) {
	s.r.t.Helper()
	s.call(store.Declaration{ToolName: "Edit", Shape: shape.Shape{VerbClass: shape.VerbWrite},
		DeclarationV5: store.DeclarationV5{FilePath: &path}}, store.ExecOK, 0)
}

// hiddenEdit records a landed Edit as record scope v4 holds it: no path.
func (s rigSession) hiddenEdit() {
	s.r.t.Helper()
	why := "no_consent"
	s.call(store.Declaration{ToolName: "Edit", Shape: shape.Shape{VerbClass: shape.VerbWrite},
		DeclarationV5: store.DeclarationV5{FilePathWithheld: &why}}, store.ExecOK, 0)
}

// unnamed records a shell call that may have written and names no file.
func (s rigSession) unnamed() {
	s.r.t.Helper()
	complete := false
	s.call(store.Declaration{ToolName: "Bash", Shape: shape.Shape{VerbClass: shape.VerbExecute, MayWrite: true},
		DeclarationV5: store.DeclarationV5{WrittenPathsComplete: &complete}}, store.ExecOK, 0)
}

// check records a run of the script check named digest, failed or passed.
func (s rigSession) check(digest string, failed bool) {
	s.r.t.Helper()
	outcome, exit := store.ExecOK, 0
	if failed {
		outcome, exit = store.ExecFailed, 1
	}
	s.call(store.Declaration{ToolName: "Bash", Launch: true, Shape: shape.Shape{VerbClass: shape.VerbExecute, Digest: digest}},
		outcome, exit)
}

// cli is `rashomon` run as typed: its output and status.
func cli(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var out, errs bytes.Buffer
	code = run(args, strings.NewReader(""), &out, &errs)
	return out.String(), errs.String(), code
}

func lanesOut(t *testing.T, args ...string) string {
	t.Helper()
	out, errs, code := cli(t, append([]string{"lanes"}, args...)...)
	if code != exitOK || errs != "" {
		t.Fatalf("lanes %q: exit %d, stderr %q", args, code, errs)
	}
	return out
}

func wantIn(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
}

func wantNot(t *testing.T, out string, nots ...string) {
	t.Helper()
	for _, n := range nots {
		if strings.Contains(out, n) {
			t.Errorf("output holds %q:\n%s", n, out)
		}
	}
}

// TestLAN1a_LiveSessionsOfOneRepository: a lane is a session of this
// repository, its worktrees among them, whose newest record is at most 30
// minutes old and that has not ended. Another repository's, an old one and an
// ended one are none.
func TestLAN1a_LiveSessionsOfOneRepository(t *testing.T) {
	r := newLanesRig(t)
	wt := r.worktree("wt1", "feature/x")
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r.file(other, ".git/HEAD", "ref: refs/heads/main\n")

	a := r.session("aaaaaaaa-1", r.repo, 2*time.Minute)
	a.edit(filepath.Join(r.repo, "one.txt"))
	a.check("d1", true)
	a.check("d2", true)
	a.check("d2", false)
	b := r.session("bbbbbbbb-2", wt, 5*time.Minute)
	b.edit(filepath.Join(wt, "sub", "two.txt"))
	r.session("cccccccc-3", other, time.Minute)
	r.session("dddddddd-4", r.repo, 31*time.Minute)
	ended := r.session("eeeeeeee-5", r.repo, time.Minute)
	ended.coverage(store.PhaseEnd)
	resumed := r.session("ffffffff-6", r.repo, 4*time.Minute)
	resumed.coverage(store.PhaseEnd)
	resumed.age = 3 * time.Minute
	resumed.coverage(store.PhaseStart)

	out := lanesOut(t, r.repo)
	wantIn(t, out, "3 live sessions in ", "session aaaaaaaa  last record 2 min ago", "session bbbbbbbb", "session ffffffff",
		"branch: main", "branch: feature/x", "open failing checks: 1", "one.txt  2 min ago", "sub/two.txt  5 min ago")
	wantNot(t, out, "cccccccc", "dddddddd", "eeeeeeee")
	if from := lanesOut(t, wt); !strings.Contains(from, "3 live sessions in ") {
		t.Errorf("from the worktree:\n%s", from)
	}
	if _, errs, code := cli(t, "lanes", filepath.Join(r.repo, "no-such-dir")); code != exitFail ||
		!strings.Contains(errs, "is not a directory") {
		t.Errorf("a directory that is not there: exit %d, %q", code, errs)
	}
	if _, errs, code := cli(t, "lanes", t.TempDir()); code != exitFail || !strings.Contains(errs, "no git repository") {
		t.Errorf("outside git: exit %d, %q", code, errs)
	}
	if empty := lanesOut(t, other); !strings.Contains(empty, "1 live session in ") ||
		!strings.Contains(empty, "no other live session recorded") {
		t.Errorf("from the other repository:\n%s", empty)
	}

	old := time.Now().Add(-time.Hour)
	for _, f := range []string{store.FileRecords, store.FileCoverage} {
		if err := os.Chtimes(filepath.Join(r.st.RunDir(a.id), f), old, old); err != nil {
			t.Fatal(err)
		}
	}
	wantNot(t, lanesOut(t, r.repo), "aaaaaaaa")
}

// TestLAN1b_OverlapsSayWhereAndWhen: a file two sessions wrote is listed with
// both times, as one checkout's or across two.
func TestLAN1b_OverlapsSayWhereAndWhen(t *testing.T) {
	r := newLanesRig(t)
	wt := r.worktree("wt1", "other")
	a := r.session("aaaaaaaa", r.repo, 2*time.Minute)
	a.edit(filepath.Join(r.repo, "same.txt"))
	a.edit(filepath.Join(r.repo, "across.txt"))
	a.edit(filepath.Join(r.repo, "mine.txt"))
	b := r.session("bbbbbbbb", r.repo, 9*time.Minute)
	b.edit(filepath.Join(r.repo, "same.txt"))
	b.edit(filepath.Join(wt, "across.txt"))

	out := lanesOut(t, r.repo)
	wantIn(t, out, "overlapping files: 2\n  across.txt\n    another worktree: aaaaaaaa 2 min ago, bbbbbbbb 9 min ago\n",
		"  same.txt\n    same checkout: aaaaaaaa 2 min ago, bbbbbbbb 9 min ago\n", "      in "+clipName(wt, 40)[:10])
	_, overlaps, _ := strings.Cut(out, "overlapping files")
	overlaps, _, _ = strings.Cut(overlaps, "dependents")
	wantNot(t, overlaps, "mine.txt", "not known")
}

// TestLAN1c_RecordScopeWithoutPathsIsNotKnown: at record scope v4 the record
// holds no path, so no overlap is "not known at this record scope", never
// none.
func TestLAN1c_RecordScopeWithoutPathsIsNotKnown(t *testing.T) {
	r := newLanesRig(t)
	r.session("aaaaaaaa", r.repo, time.Minute).hiddenEdit()
	r.session("bbbbbbbb", r.repo, time.Minute).hiddenEdit()

	out := lanesOut(t, r.repo)
	wantIn(t, out, "files written: not known at this record scope", "overlapping files: not known\n",
		"not known: session aaaaaaaa: paths not known at this record scope", "dependents (depth 1): not known")
	wantNot(t, out, "none", "no overlap")

	var doc lanesDoc
	if err := json.Unmarshal([]byte(lanesOut(t, "--json", r.repo)), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.OverlapsComplete || doc.DependentsComplete || doc.Lanes[0].ScopeHidden != 1 {
		t.Errorf("json: overlaps_complete %v, dependents_complete %v, hidden %d",
			doc.OverlapsComplete, doc.DependentsComplete, doc.Lanes[0].ScopeHidden)
	}
}

// TestLAN1d_GapsAreNeverNone: a call that may have written a file it does not
// name, a pause and a forgotten window each make "none" "not known". With one
// session and no gap there is no other to overlap with.
func TestLAN1d_GapsAreNeverNone(t *testing.T) {
	r := newLanesRig(t)
	a := r.session("aaaaaaaa", r.repo, time.Minute)
	a.unnamed()
	out := lanesOut(t, r.repo)
	wantIn(t, out, "files written: not known", "not known: 1 call may have written files",
		"overlapping files: no other live session recorded")

	b := r.session("bbbbbbbb", r.repo, time.Minute)
	b.edit(filepath.Join(r.repo, "x.txt"))
	out = lanesOut(t, r.repo)
	wantIn(t, out, "overlapping files: not known", "session aaaaaaaa: 1 call may have written files")
	wantNot(t, out, "none")

	clean := newLanesRig(t)
	clean.session("aaaaaaaa", clean.repo, time.Minute).edit(filepath.Join(clean.repo, "x.txt"))
	clean.session("bbbbbbbb", clean.repo, time.Minute).edit(filepath.Join(clean.repo, "y.txt"))
	wantIn(t, lanesOut(t, clean.repo), "overlapping files: none recorded\n  a file a git command rewrote is not seen\n")
	now := time.Now()
	gap := store.NewGap(store.GapForget, "zzz", now)
	gap.FromUnixMS, gap.ToUnixMS = now.UnixMilli()-1000, now.UnixMilli()
	if err := clean.st.AppendGap(gap); err != nil {
		t.Fatal(err)
	}
	wantIn(t, lanesOut(t, clean.repo), "overlapping files: not known", "records of the last 30 minutes are missing")
	clean.file(os.Getenv("RASHOMON_HOME"), store.FileRecordingPaused, "1\n")
	wantIn(t, lanesOut(t, clean.repo), "recording is paused")

	// A run written in the window with a line that cannot be read may be a
	// live session, whatever the lines that can be read say; one whose lines
	// all read is the old session it says it is.
	torn := newLanesRig(t)
	torn.session("aaaaaaaa", torn.repo, time.Minute).edit(filepath.Join(torn.repo, "x.txt"))
	torn.session("bbbbbbbb", torn.repo, time.Minute).edit(filepath.Join(torn.repo, "y.txt"))
	torn.session("cccccccc", torn.repo, 2*time.Hour).edit(filepath.Join(torn.repo, "x.txt"))
	wantIn(t, lanesOut(t, torn.repo), "2 live sessions", "overlapping files: none recorded")
	records, err := os.OpenFile(filepath.Join(torn.st.RunDir("cccccccc"), store.FileRecords), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := records.WriteString(`{"type":"declaration","schema_ver`); err != nil {
		t.Fatal(err)
	}
	if err := records.Close(); err != nil {
		t.Fatal(err)
	}
	out = lanesOut(t, torn.repo)
	wantIn(t, out, "2 live sessions", "overlapping files: not known", "not known: 1 recent session could not be read")
	wantNot(t, out, "none")
}

// TestLAN1e_JSONSchemaLanes1 documents lanes/1: every key of each object, and
// no other. A list whose _complete key is false may be short of an entry.
func TestLAN1e_JSONSchemaLanes1(t *testing.T) {
	r, _, _ := dependentRig(t)
	var doc map[string]any
	if err := json.Unmarshal([]byte(lanesOut(t, "--json", r.repo)), &doc); err != nil {
		t.Fatal(err)
	}
	keys := func(name string, v any, want ...string) map[string]any {
		t.Helper()
		m, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("%s is %T, want an object", name, v)
		}
		slices.Sort(want)
		if got := slices.Sorted(maps.Keys(m)); !slices.Equal(got, want) {
			t.Errorf("%s keys %q, want %q", name, got, want)
		}
		return m
	}
	first := func(name string, v any) any {
		t.Helper()
		list, ok := v.([]any)
		if !ok || len(list) == 0 {
			t.Fatalf("%s is %v, want a list with an entry", name, v)
		}
		return list[0]
	}
	top := keys("the document", doc, "schema", "at_unix_ms", "worktree", "lanes", "overlaps", "overlaps_complete",
		"overlaps_not_known", "dependents", "dependents_complete", "dependents_not_known")
	if top["schema"] != "lanes/1" {
		t.Errorf("schema %v, want lanes/1", top["schema"])
	}
	lane := keys("a lane", first("lanes", top["lanes"]), "session", "worktree", "branch", "detached_head",
		"last_record_unix_ms", "files", "calls_with_paths_not_held_at_this_record_scope", "calls_with_unnamed_writes",
		"records_incomplete", "open_failing_checks")
	keys("a file", first("files", lane["files"]), "path", "worktree", "last_write_unix_ms")
	overlap := keys("an overlap", first("overlaps", top["overlaps"]), "path", "where", "writes")
	keys("a write", first("writes", overlap["writes"]), "session", "worktree", "last_write_unix_ms")
	keys("a dependent", first("dependents", top["dependents"]), "path", "sessions", "used_by", "used_by_sessions")
	for _, k := range []string{"overlaps_not_known", "dependents_not_known"} {
		if _, ok := top[k].([]any); !ok {
			t.Errorf("%s is %v, want a list, empty when nothing is unknown", k, top[k])
		}
	}

	var none map[string]any
	if err := json.Unmarshal([]byte(lanesOut(t, "--json", newLanesRig(t).repo)), &none); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"lanes", "overlaps", "dependents"} {
		if list, ok := none[k].([]any); !ok || len(list) != 0 {
			t.Errorf("with nothing recorded %s is %v, want []", k, none[k])
		}
	}
}

// fileTree is every file under root: its mode, size, time and digest.
func fileTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[p] = fmt.Sprint(info.Mode(), info.ModTime().UnixNano())
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			out[p] += fmt.Sprintf(" %x", sha256.Sum256(b))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestLAN1f_WritesNothing: every form leaves the store and the repository as
// they were, and a machine that has recorded nothing gets no store.
func TestLAN1f_WritesNothing(t *testing.T) {
	r, a, b := dependentRig(t)
	t.Chdir(r.repo)
	home := os.Getenv("RASHOMON_HOME")
	store0, repo0 := fileTree(t, home), fileTree(t, r.repo)
	lanesOut(t)
	lanesOut(t, "--json", r.repo)
	cli(t, "lanes", "check", a, "--", b)
	if !maps.Equal(fileTree(t, home), store0) || !maps.Equal(fileTree(t, r.repo), repo0) {
		t.Error("lanes changed the store or the repository")
	}

	absent := filepath.Join(t.TempDir(), "none")
	t.Setenv("RASHOMON_HOME", absent)
	wantIn(t, lanesOut(t), "no live session recorded in ", "nothing has been recorded on this machine")
	if _, err := os.Lstat(absent); !os.IsNotExist(err) {
		t.Errorf("lanes made a store: %v", err)
	}
}

// TestLAN1g_HostileNamesStayOnTheirLines: a branch, a file and a session id
// with control bytes or a great length leave no control rune on the terminal
// and no line past 80 columns, and JSON escapes what a terminal would act on
// and decodes to the name as it is.
func TestLAN1g_HostileNamesStayOnTheirLines(t *testing.T) {
	r := newLanesRig(t)
	branch := "x\x1b[31m\u202e" + strings.Repeat("long", 60)
	r.file(r.repo, ".git/HEAD", "ref: refs/heads/"+branch+"\n")
	long := strings.Repeat("d", 120) + "/" + strings.Repeat("\u6f22", 50) + "\u009b2J\x7f.txt"
	evil := "a\nsession forged\x1b]0;t\x07.txt"
	for _, id := range []string{"\x1b[2J\x07one", strings.Repeat("\u6f22", 200)} {
		s := r.session(id, r.repo, time.Minute)
		s.edit(filepath.Join(r.repo, long))
		s.edit(filepath.Join(r.repo, evil))
	}

	out := lanesOut(t, r.repo)
	for _, line := range strings.Split(out, "\n") {
		if columns(line) > 80 {
			t.Errorf("a line of %d columns: %q", columns(line), line)
		}
		if !utf8.ValidString(line) || strings.ContainsFunc(line, func(c rune) bool { return !unicode.IsPrint(c) }) {
			t.Errorf("a control rune on a line: %q", line)
		}
		if strings.HasPrefix(line, "session forged") {
			t.Errorf("a file name wrote a line of its own: %q", line)
		}
	}
	wantIn(t, out, "overlapping files: 2", "...", `.txt`)

	raw := lanesOut(t, "--json", r.repo)
	if i := strings.IndexFunc(raw, func(c rune) bool { return c != '\n' && !unicode.IsPrint(c) }); i >= 0 {
		t.Errorf("json holds a control rune at %d: %q", i, raw[max(0, i-20):i+10])
	}
	var doc lanesDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	if got := *doc.Lanes[0].Branch; got != branch {
		t.Errorf("branch %q, want %q", got, branch)
	}
	if !slices.ContainsFunc(doc.Overlaps, func(o lanes.Overlap) bool { return o.Path == long }) {
		t.Errorf("the long name did not decode as written: %+v", doc.Overlaps)
	}
}

// writeAt records an edit of rel in root by s, age ago.
func (s rigSession) writeAt(root, rel string, age time.Duration) {
	s.r.t.Helper()
	s.age = age
	s.edit(filepath.Join(root, rel))
}

// overlapsOf is the screen's overlapping files.
func overlapsOf(t *testing.T, out string) string {
	t.Helper()
	i := strings.Index(out, "overlapping files")
	if i < 0 {
		t.Fatalf("no overlapping files line:\n%s", out)
	}
	overlaps, _, _ := strings.Cut(out[i:], "\ndependents")
	return overlaps
}

// TestLAN1u_AnOverlapIsAFile: a file is listed once however many sessions
// wrote it, under it a line for each work tree two or more of them wrote it in
// and one for the rest, every session named within 80 columns, and no session
// set against itself.
func TestLAN1u_AnOverlapIsAFile(t *testing.T) {
	const m = time.Minute
	ids := []string{"aaaaaaaa", "bbbbbbbb", "cccccccc", "dddddddd", "eeeeeeee"}
	// sessions records n sessions in r's main checkout, listed in ids' order.
	sessions := func(r *lanesRig, n int) []rigSession {
		var out []rigSession
		for i, id := range ids[:n] {
			out = append(out, r.session(id, r.repo, time.Duration(i)*time.Second))
		}
		return out
	}
	check := func(name string, r *lanesRig, want string) {
		t.Helper()
		if got := overlapsOf(t, lanesOut(t, r.repo)); got != want {
			t.Errorf("%s:\n%s\nwant:\n%s", name, got, want)
		}
	}

	r := newLanesRig(t)
	s := sessions(r, 3)
	s[0].writeAt(r.repo, "x.txt", 9*m)
	s[1].writeAt(r.repo, "x.txt", 2*m)
	s[2].writeAt(r.repo, "x.txt", 4*m)
	check("three in one checkout, latest write first", r, "overlapping files: 1\n  x.txt\n"+
		"    same checkout: bbbbbbbb 2 min ago, cccccccc 4 min ago, aaaaaaaa 9 min ago\n")

	r = newLanesRig(t)
	s = sessions(r, 5)
	for i := range 12 {
		for _, one := range slices.Backward(s) {
			one.writeAt(r.repo, fmt.Sprintf("f%02d.txt", i), 2*m)
		}
	}
	want := "overlapping files: 12\n"
	for i := range 10 {
		want += fmt.Sprintf("  f%02d.txt\n", i) +
			"    same checkout: aaaaaaaa 2 min ago, bbbbbbbb 2 min ago, cccccccc 2 min ago,\n" +
			"                   dddddddd 2 min ago, eeeeeeee 2 min ago\n"
	}
	check("five in one checkout", r, want+"  and 2 more (--json lists all)\n")

	r = newLanesRig(t)
	wt := r.worktree("wt1", "other")
	s = sessions(r, 3)
	s[0].writeAt(r.repo, "x.txt", 2*m)
	s[1].writeAt(r.repo, "x.txt", 3*m)
	s[2].writeAt(wt, "x.txt", m)
	check("two in one work tree and one in another", r, "overlapping files: 1\n  x.txt\n"+
		"    same checkout: aaaaaaaa 2 min ago, bbbbbbbb 3 min ago\n"+
		"    another worktree: cccccccc 1 min ago\n")

	r = newLanesRig(t)
	s = sessions(r, 3)
	s[0].writeAt(r.repo, "x.txt", 2*m)
	s[1].writeAt(r.worktree("wt1", "one"), "x.txt", 3*m)
	s[2].writeAt(r.worktree("wt2", "two"), "x.txt", m)
	check("three each in their own", r, "overlapping files: 1\n  x.txt\n"+
		"    another worktree: cccccccc 1 min ago, aaaaaaaa 2 min ago, bbbbbbbb 3 min ago\n")

	r = newLanesRig(t)
	wt, own := r.worktree("wt2", "two"), r.worktree("wt3", "three")
	shared := r.worktree("wt1", "one")
	s = sessions(r, 5)
	for i, root := range []string{r.repo, r.repo, shared, shared, own} {
		s[i].writeAt(root, "x.txt", time.Duration(5-i)*m)
	}
	s[0].writeAt(wt, "other.txt", m)
	check("two shared work trees, a line each", r, "overlapping files: 1\n  x.txt\n"+
		"    same checkout: dddddddd 2 min ago, cccccccc 3 min ago\n"+
		"    same checkout: bbbbbbbb 4 min ago, aaaaaaaa 5 min ago\n"+
		"    another worktree: eeeeeeee 1 min ago\n")

	r = newLanesRig(t)
	wt = r.worktree("wt1", "other")
	s = sessions(r, 2)
	s[0].writeAt(wt, "x.txt", m)
	s[0].writeAt(r.repo, "x.txt", 5*m)
	s[1].writeAt(r.repo, "y.txt", m)
	check("one session in two work trees", r, "overlapping files: none recorded\n"+
		"  a file a git command rewrote is not seen\n")
	s[1].writeAt(r.repo, "x.txt", 3*m)
	check("and a second in one of them", r, "overlapping files: 1\n  x.txt\n"+
		"    same checkout: bbbbbbbb 3 min ago, aaaaaaaa 5 min ago\n")

	var doc lanesDoc
	if err := json.Unmarshal([]byte(lanesOut(t, "--json", r.repo)), &doc); err != nil {
		t.Fatal(err)
	}
	var writes []string
	for _, w := range doc.Overlaps[0].Writes {
		writes = append(writes, w.Session+" "+filepath.Base(w.Worktree))
	}
	if want := []string{"aaaaaaaa wt1", "bbbbbbbb " + filepath.Base(r.repo), "aaaaaaaa " + filepath.Base(r.repo)}; !slices.Equal(writes, want) {
		t.Errorf("json writes %q, want %q", writes, want)
	}
}

// TestLAN1v_TwoSessionsLatestWriteFirst: two writers of a file are named
// latest write first, whichever is listed first above, with a line for each
// work tree both wrote it in.
func TestLAN1v_TwoSessionsLatestWriteFirst(t *testing.T) {
	const m = time.Minute
	r := newLanesRig(t)
	wt := r.worktree("wt1", "other")
	a := r.session("aaaaaaaa", r.repo, 0)
	b := r.session("bbbbbbbb", r.repo, time.Second)
	a.writeAt(r.repo, "across.txt", 9*m)
	b.writeAt(wt, "across.txt", 2*m)
	a.writeAt(r.repo, "same.txt", 8*m)
	b.writeAt(r.repo, "same.txt", 3*m)
	a.writeAt(r.repo, "twice.txt", 7*m)
	a.writeAt(wt, "twice.txt", 6*m)
	b.writeAt(r.repo, "twice.txt", 5*m)
	b.writeAt(wt, "twice.txt", m)

	want := "overlapping files: 3\n" +
		"  across.txt\n    another worktree: bbbbbbbb 2 min ago, aaaaaaaa 9 min ago\n" +
		"  same.txt\n    same checkout: bbbbbbbb 3 min ago, aaaaaaaa 8 min ago\n" +
		"  twice.txt\n    same checkout: bbbbbbbb 1 min ago, aaaaaaaa 6 min ago\n" +
		"    same checkout: bbbbbbbb 5 min ago, aaaaaaaa 7 min ago\n"
	if got := overlapsOf(t, lanesOut(t, r.repo)); got != want {
		t.Errorf("two sessions:\n%s\nwant:\n%s", got, want)
	}
}

// TestLAN1w_EverySessionHasABlock: the cap of ten counts files, so every live
// session is listed, and a session's files stop at ten. The reasons of "not
// known" under the overlaps stop at ten and say how many more in words of
// their own; each session's block says its own.
func TestLAN1w_EverySessionHasABlock(t *testing.T) {
	r := newLanesRig(t)
	for i := range 12 {
		r.session(fmt.Sprintf("s%02d", i), r.repo, time.Duration(i)*time.Second).hiddenEdit()
	}
	wide := r.session("s00", r.repo, 0)
	for i := range 13 {
		wide.writeAt(r.repo, fmt.Sprintf("w/%02d.txt", i), time.Duration(i+1)*time.Minute)
	}
	out := lanesOut(t, r.repo)
	wantIn(t, out, "12 live sessions in ", "record scope\n\noverlapping files: not known\n",
		"  not known: session s09: paths not known at this record scope\n  not known: 2 more reasons (--json lists all)\n")
	for i := range 12 {
		wantIn(t, out, fmt.Sprintf("\nsession s%02d  ", i))
	}
	// "and <n> more" counts files: three of the thirteen s00 wrote.
	wantIn(t, out, "  files written: 13\n    w/00.txt  1 min ago\n",
		"    w/09.txt  10 min ago\n    and 3 more (--json lists all)\n  not known: paths of 1 call at this record scope\n")
	wantNot(t, out, "session s10:", "session s11:", "and 2 more", "w/10.txt")

	var doc lanesDoc
	if err := json.Unmarshal([]byte(lanesOut(t, "--json", r.repo)), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Lanes) != 12 || len(doc.OverlapsNotKnown) != 12 {
		t.Errorf("json: %d lanes, %d reasons, want 12 of each", len(doc.Lanes), len(doc.OverlapsNotKnown))
	}
}

// indexedRig is an indexed repository: a file that declares Used, one that
// calls it, one apart from both and a notes file the index does not hold.
func indexedRig(t *testing.T) (r *lanesRig, declares, uses string) {
	t.Helper()
	r = newLanesRig(t)
	r.file(r.repo, "go.mod", "module example.com/l\n\ngo 1.22\n")
	declares = r.file(r.repo, "a/a.go", "package a\n\nfunc Used() {}\n")
	uses = r.file(r.repo, "b/b.go", "package b\n\nimport \"example.com/l/a\"\n\nfunc Call() { a.Used() }\n")
	r.file(r.repo, "c/c.go", "package c\n\nfunc Apart() {}\n")
	r.file(r.repo, "notes.txt", "n\n")
	var out bytes.Buffer
	if err := graphIndex([]string{flagSource, r.repo}, &out); err != nil {
		t.Fatal(err)
	}
	return r, declares, uses
}

// dependentRig is two sessions in an indexed repository: one wrote the file
// that declares Used, the other the file that calls it, both as the index
// read them.
func dependentRig(t *testing.T) (r *lanesRig, declares, uses string) {
	t.Helper()
	r, declares, uses = indexedRig(t)
	one := r.session("aaaaaaaa", r.repo, time.Minute)
	one.edit(declares)
	one.edit(filepath.Join(r.repo, "notes.txt"))
	two := r.session("bbbbbbbb", r.repo, 2*time.Minute)
	two.edit(uses)
	two.edit(filepath.Join(r.repo, "notes.txt"))
	return r, declares, uses
}

// TestLAN1h_CheckVerdictsAndStatuses: `lanes check` answers same file,
// dependent, disjoint or not known, with statuses 3, 3, 0 and 4, and a usage
// error is 1: this program never exits 2. Sets that share a file and hold a
// use get both headings, each over its own list.
func TestLAN1h_CheckVerdictsAndStatuses(t *testing.T) {
	r, _, _ := dependentRig(t)
	t.Chdir(r.repo)
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"a/a.go", "--", "a/a.go"}, 3, "same file\n  a/a.go\n"},
		{[]string{"notes.txt", "c/c.go", "--", "notes.txt"}, 3, "same file\n  notes.txt\n"},
		{[]string{"a/a.go", "b/b.go", "--", "a/a.go"}, 3,
			"same file\n  a/a.go\ndependent (depth 1)\n  b/b.go\n    uses what a/a.go declares\n"},
		{[]string{"a/a.go", "--", "b/b.go"}, 3, "dependent (depth 1)\n  b/b.go\n    uses what a/a.go declares\n"},
		{[]string{"b/b.go", "--", "a/a.go"}, 3, "dependent (depth 1)\n  b/b.go\n    uses what a/a.go declares\n"},
		{[]string{"a/a.go", "--", "c/c.go"}, 0, "disjoint (as far as the index reads)\n"},
		{[]string{"a/a.go", "--", "notes.txt"}, 4, "not known\n  dependents not known: 1 file not in the index: notes.txt\n"},
		{[]string{"a/a.go", "--", "new/n.go"}, 4, "1 file not in the index: new/n.go"},
		{[]string{"a/a.go"}, 1, ""},
		{[]string{"--json", "a/a.go", "--", "c/c.go"}, 1, ""},
		{[]string{"a/a.go", "--"}, 1, ""},
		{[]string{"--", "a/a.go"}, 1, ""},
		{[]string{"a", "--", "c/c.go"}, 1, ""},
		{[]string{"a/a.go", "--", "../elsewhere.go"}, 1, ""},
	} {
		out, errs, code := cli(t, append([]string{"lanes", "check"}, c.args...)...)
		if code != c.code || !strings.Contains(out, c.want) || (code == 1) != (errs != "" && out == "") {
			t.Errorf("check %q: exit %d, stdout %q, stderr %q; want exit %d, stdout with %q",
				c.args, code, out, errs, c.code, c.want)
		}
	}
	sub := filepath.Join(r.repo, "a")
	t.Chdir(sub)
	if out, _, code := cli(t, "lanes", "check", "a.go", "--", "../b/b.go"); code != 3 {
		t.Errorf("from a subdirectory: exit %d, %q", code, out)
	}

	// Twelve files in both sets and thirteen uses between them: each list
	// has its own heading, stops at ten and counts what it leaves out.
	var same []string
	var uses []lanes.Dependency
	for i := range 13 {
		same = append(same, fmt.Sprintf("s/%02d.go", i))
		uses = append(uses, lanes.Dependency{Declares: "d.go", UsedBy: fmt.Sprintf("u/%02d.go", i)})
	}
	text, status := checkText(same[:12], uses, []string{"why"})
	if status != statusCollide {
		t.Errorf("status %d, want %d", status, statusCollide)
	}
	wantIn(t, text, "same file\n  s/00.go\n", "  s/09.go\n  and 2 more\ndependent (depth 1)\n  u/00.go\n    uses what d.go declares\n",
		"  u/09.go\n    uses what d.go declares\n  and 3 more\n  dependents not known: why\n")
	wantNot(t, text, "s/10.go", "u/10.go")
}

// TestLAN1p_AnImportIsAUse: a file that imports the other's module depends on
// it, however it uses what it imports: an instance, an exception raised, a
// class extended or a constant read is often no call or reference edge.
func TestLAN1p_AnImportIsAUse(t *testing.T) {
	r := newLanesRig(t)
	for rel, body := range map[string]string{
		"pyproject.toml":   "[project]\nname='shop'\nversion='0'\n",
		"shop/__init__.py": "",
		"shop/models.py":   "from dataclasses import dataclass\n\n@dataclass\nclass Order:\n    id: int\n",
		"shop/errors.py":   "class PaymentError(Exception):\n    pass\n",
		"shop/make.py":     "from shop.models import Order\n\ndef make():\n    return Order(id=1)\n",
		"shop/pay.py":      "from shop.errors import PaymentError\n\ndef pay():\n    raise PaymentError('no')\n",
		"package.json":     `{"name":"x","version":"1.0.0"}` + "\n",
		"tsconfig.json":    "{}\n",
		"src/base.ts":      "export class Base {}\nexport const config = { url: 'a' };\n",
		"src/ext.ts":       "import { Base } from './base';\nexport class Sub extends Base {}\n",
		"src/cfg.ts":       "import { config } from './base';\nexport function url() { return config.url; }\n",
	} {
		r.file(r.repo, rel, body)
	}
	var out bytes.Buffer
	if err := graphIndex([]string{flagSource, r.repo}, &out); err != nil {
		t.Fatal(err)
	}
	t.Chdir(r.repo)
	for _, c := range [][2]string{{"shop/models.py", "shop/make.py"}, {"shop/errors.py", "shop/pay.py"},
		{"src/base.ts", "src/ext.ts"}, {"src/base.ts", "src/cfg.ts"}} {
		got, errs, code := cli(t, "lanes", "check", c[0], "--", c[1])
		if code != 3 || !strings.Contains(got, "uses what "+c[0]+" declares") {
			t.Errorf("check %s -- %s: exit %d, stdout %q, stderr %q; want dependent", c[0], c[1], code, got, errs)
		}
	}
}

// TestLAN1q_AFailedShellLineListsNoFile: a shell line that failed may have
// stopped before the write it names, so the file is not listed as written and
// no overlap of it is stated; the call is counted.
func TestLAN1q_AFailedShellLineListsNoFile(t *testing.T) {
	r := newLanesRig(t)
	r.session("aaaaaaaa", r.repo, time.Minute).edit(filepath.Join(r.repo, "VERSION"))
	complete := true
	r.session("bbbbbbbb", r.repo, time.Minute).call(store.Declaration{ToolName: "Bash",
		Shape:         shape.Shape{VerbClass: shape.VerbExecute, MayWrite: true},
		DeclarationV5: store.DeclarationV5{WrittenPaths: []string{"VERSION"}, WrittenPathsComplete: &complete}},
		store.ExecFailed, 1)
	out := lanesOut(t, r.repo)
	wantIn(t, out, "files written: not known", "overlapping files: not known",
		"session bbbbbbbb: 1 call may have written files not listed")
	if n := strings.Count(out, "VERSION"); n != 1 {
		t.Errorf("VERSION is listed %d times, want the one session's that wrote it:\n%s", n, out)
	}
}

// TestLAN1r_NoIndexIsAskedForOneWriter: with one session that wrote and one
// that did not, nothing is said of what an index reads, and the JSON's reasons
// are a list.
func TestLAN1r_NoIndexIsAskedForOneWriter(t *testing.T) {
	r := newLanesRig(t)
	r.session("aaaaaaaa", r.repo, time.Minute).edit(filepath.Join(r.repo, "a.py"))
	r.session("bbbbbbbb", r.repo, time.Minute)
	out := lanesOut(t, r.repo)
	wantIn(t, out, "overlapping files: none recorded")
	wantNot(t, out, "dependents", "index")
	wantIn(t, lanesOut(t, "--json", r.repo), `"dependents_not_known": []`)
}

// TestLAN1s_AWriteElsewhereIsNotNoWrite: a session whose only write was into
// a repository nested in this one wrote nothing here, and is not said to have
// written nothing.
func TestLAN1s_AWriteElsewhereIsNotNoWrite(t *testing.T) {
	r := newLanesRig(t)
	sub := filepath.Join(r.repo, "sub")
	r.file(sub, ".git/HEAD", "ref: refs/heads/main\n")
	r.session("aaaaaaaa", r.repo, time.Minute).edit(filepath.Join(sub, "g"))
	wantIn(t, lanesOut(t, r.repo), "  files written: none recorded in this repository\n")
}

// TestLAN1i_DependentsNeedAWholeIndex: the dependents of the sessions' files
// are listed from an index of the commit checked out, and with no index,
// another commit's, or a file changed since, an empty list is "not known".
func TestLAN1i_DependentsNeedAWholeIndex(t *testing.T) {
	r, declares, uses := dependentRig(t)
	out := lanesOut(t, r.repo)
	wantIn(t, out, "dependents (depth 1): 1, and there may be more\n  b/b.go (bbbbbbbb)\n    uses what a/a.go (aaaaaaaa) declares\n",
		"not known: 1 file not in the index: notes.txt")

	t.Chdir(r.repo)
	r.file(r.repo, "a/a.go", "package a\n\nfunc Used() {}\n\nfunc More() {}\n")
	cout, _, code := cli(t, "lanes", "check", declares, "--", "c/c.go")
	if code != 4 || !strings.Contains(cout, "changed since the index read") {
		t.Errorf("a changed file: exit %d, %q", code, cout)
	}

	r.file(r.repo, ".git/refs/heads/main", strings.Repeat("a", 40)+"\n")
	out = lanesOut(t, r.repo)
	wantIn(t, out, "dependents (depth 1): not known", "the graph index is of another commit")
	wantNot(t, out, "uses what")
	if _, _, code = cli(t, "lanes", "check", uses, "--", declares); code != 4 {
		t.Errorf("another commit's index: exit %d, want 4", code)
	}

	if err := os.RemoveAll(filepath.Join(r.repo, ".rashomon")); err != nil {
		t.Fatal(err)
	}
	wantIn(t, lanesOut(t, r.repo), "dependents (depth 1): not known", "no graph index of this checkout")
}

// TestLAN1x_ADependentIsOneEntry: a using file and a declaring file are one
// dependent however many sessions wrote either, each side naming its latest
// writer and how many more, JSON naming all. One session alone on both sides
// makes none, and no line sets a session against itself.
func TestLAN1x_ADependentIsOneEntry(t *testing.T) {
	r, declares, uses := dependentRig(t)
	r.session("cccccccc", r.repo, 30*time.Second).writeAt(r.repo, "a/a.go", 30*time.Second)
	r.session("dddddddd", r.repo, 3*time.Minute).writeAt(r.repo, "b/b.go", 3*time.Minute)
	out := lanesOut(t, r.repo)
	wantIn(t, out, "dependents (depth 1): 1, and there may be more\n  b/b.go (bbbbbbbb and 1 more)\n"+
		"    uses what a/a.go (cccccccc and 1 more) declares\n")
	if n := strings.Count(out, "uses what"); n != 1 {
		t.Errorf("%d dependents listed, want 1:\n%s", n, out)
	}
	var doc lanesDoc
	if err := json.Unmarshal([]byte(lanesOut(t, "--json", r.repo)), &doc); err != nil {
		t.Fatal(err)
	}
	want := []laneDependent{{Path: "a/a.go", Sessions: []string{"cccccccc", "aaaaaaaa"},
		UsedBy: "b/b.go", UsedBySessions: []string{"bbbbbbbb", "dddddddd"}}}
	if !reflect.DeepEqual(doc.Dependents, want) {
		t.Errorf("json dependents %+v, want %+v", doc.Dependents, want)
	}

	r, declares, uses = indexedRig(t)
	one := r.session("aaaaaaaa", r.repo, time.Minute)
	one.edit(declares)
	one.edit(uses)
	two := r.session("bbbbbbbb", r.repo, 2*time.Minute)
	two.writeAt(r.repo, "c/c.go", 2*time.Minute)
	wantIn(t, lanesOut(t, r.repo), "dependents (depth 1): none as far as the index reads\n")
	two.edit(uses)
	wantIn(t, lanesOut(t, r.repo), "dependents (depth 1): 1\n  b/b.go (bbbbbbbb and 1 more)\n"+
		"    uses what a/a.go (aaaaaaaa) declares\n")

	r, declares, uses = indexedRig(t)
	one = r.session("aaaaaaaa", r.repo, time.Minute)
	one.edit(declares)
	one.edit(uses)
	r.session("bbbbbbbb", r.repo, 2*time.Minute).edit(declares)
	wantIn(t, lanesOut(t, r.repo), "dependents (depth 1): 1\n  b/b.go (aaaaaaaa)\n"+
		"    uses what a/a.go (bbbbbbbb and 1 more) declares\n")
}
