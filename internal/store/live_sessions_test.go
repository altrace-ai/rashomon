package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// liveNow is the time these tests touch at.
var liveNow = time.UnixMilli(1_760_000_000_000)

// liveRoot is a store root at record scope v5.
func liveRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := WriteRecordScopeMarker(root, RecordScopeV5); err != nil {
		t.Fatal(err)
	}
	return root
}

func touchLive(t *testing.T, root string, e LiveSessionEntry, now time.Time) {
	t.Helper()
	if err := TouchLiveSession(root, e, now); err != nil {
		t.Fatalf("touch %s: %v", e.Session, err)
	}
}

func liveEntries(root string) []LiveSessionEntry {
	es, _ := readLiveSessions(filepath.Join(root, FileLiveSessions))
	return es
}

func liveIDs(es []LiveSessionEntry) []string {
	ids := []string{}
	for _, e := range es {
		ids = append(ids, e.Session)
	}
	return ids
}

func wantNoLiveFile(t *testing.T, root, why string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(root, FileLiveSessions)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s: %s is there: %v", why, FileLiveSessions, err)
	}
}

func wantNoLiveTemps(t *testing.T, root string) {
	t.Helper()
	if left, err := filepath.Glob(filepath.Join(root, TempLiveSessionsPrefix+"*")); err != nil || len(left) != 0 {
		t.Errorf("temporary files left behind: %v, %v", left, err)
	}
}

// TestLive_NothingIsKeptBelowV5: at v4 and with no marker nothing is written, a
// file from before the scope changed is removed by a touch and by a removal,
// and its peers are not read.
func TestLive_NothingIsKeptBelowV5(t *testing.T) {
	for _, scope := range []string{RecordScopeV4, ""} {
		root := liveRoot(t)
		entry := LiveSessionEntry{Session: "s1", CommonDir: "/r/.git", Paths: []string{"a.go"}}
		drop := func() {
			t.Helper()
			err := RemoveRecordScopeMarker(root)
			if scope != "" {
				err = WriteRecordScopeMarker(root, scope)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		for name, write := range map[string]func() error{
			"touch":  func() error { return TouchLiveSession(root, entry, liveNow) },
			"remove": func() error { return RemoveLiveSession(root, "another", liveNow) },
		} {
			if err := WriteRecordScopeMarker(root, RecordScopeV5); err != nil {
				t.Fatal(err)
			}
			touchLive(t, root, entry, liveNow)
			if got := LivePeers(root, "/r/.git", "s2", []string{"a.go"}, liveNow, time.Time{}); len(got) != 1 {
				t.Fatalf("premise: peers at v5 = %+v, want s1", got)
			}
			drop()
			if got := LivePeers(root, "/r/.git", "s2", []string{"a.go"}, liveNow, time.Time{}); got != nil {
				t.Errorf("scope %q: peers %+v, want none", scope, got)
			}
			for range 2 { // the file from before, and none
				if err := write(); err != nil {
					t.Errorf("scope %q: %s: %v", scope, name, err)
				}
				wantNoLiveFile(t, root, "scope "+scope+", "+name)
			}
		}
	}
}

// TestLive_WhatNamesNoSessionIsPassedOver: no root, no session, the
// unattributed one and values too long to keep write nothing.
func TestLive_WhatNamesNoSessionIsPassedOver(t *testing.T) {
	root := liveRoot(t)
	for _, e := range []LiveSessionEntry{{}, {Session: UnattributedSession}, {Session: strings.Repeat("s", MaxIDBytes+1)},
		{Session: "s1", CommonDir: "/" + strings.Repeat("d", MaxPathBytes)}} {
		touchLive(t, root, e, liveNow)
	}
	touchLive(t, "", LiveSessionEntry{Session: "s1"}, liveNow)
	for _, id := range []string{"", UnattributedSession, "s1"} {
		if err := RemoveLiveSession(root, id, liveNow); err != nil {
			t.Errorf("remove %q: %v", id, err)
		}
	}
	wantNoLiveFile(t, root, "nothing to keep")
	touchLive(t, root, LiveSessionEntry{Session: "s1", CommonDir: "/r/.git", Worktree: "/" + strings.Repeat("w", MaxPathBytes)}, liveNow)
	if got := liveEntries(root); len(got) != 1 || got[0].Worktree != "" || got[0].UpdatedUnixMS != liveNow.UnixMilli() {
		t.Errorf("a worktree too long: %+v; want it left out and the time filled in", got)
	}
}

// TestLive_ASessionIsLiveForItsTTL: one last updated just LiveSessionTTL ago is
// kept and is a peer, and a millisecond more ago neither.
func TestLive_ASessionIsLiveForItsTTL(t *testing.T) {
	root := liveRoot(t)
	at := liveNow.Add(-LiveSessionTTL).UnixMilli()
	for id, ms := range map[string]int64{"s-edge": at, "s-gone": at - 1} {
		touchLive(t, root, LiveSessionEntry{Session: id, CommonDir: "/r/.git", UpdatedUnixMS: ms, Paths: []string{"a.go"}}, time.UnixMilli(ms))
	}
	if got := liveIDs(liveEntries(root)); len(got) != 2 {
		t.Fatalf("premise: the file holds %v, want both", got)
	}
	if got := liveIDs(LivePeers(root, "/r/.git", "", []string{"a.go"}, liveNow, time.Time{})); !slices.Equal(got, []string{"s-edge"}) {
		t.Errorf("peers %v, want s-edge alone", got)
	}
	touchLive(t, root, LiveSessionEntry{Session: "s-new", CommonDir: "/r/.git"}, liveNow)
	if got := liveIDs(liveEntries(root)); !slices.Equal(got, []string{"s-new", "s-edge"}) {
		t.Errorf("after a touch the file holds %v, want s-new and s-edge", got)
	}
}

// TestLive_TheLastUpdatedAreKept: of 40 sessions the 32 last updated stay, the
// latest first, whatever order they came in.
func TestLive_TheLastUpdatedAreKept(t *testing.T) {
	root := liveRoot(t)
	const n = 40
	for i := range n {
		k := i * 7 % n // each once, out of order
		touchLive(t, root, LiveSessionEntry{Session: fmt.Sprintf("s%02d", k), CommonDir: "/r/.git", UpdatedUnixMS: liveNow.UnixMilli() + int64(k)}, liveNow)
	}
	var want []string
	for k := n - 1; k >= n-MaxLiveSessions; k-- {
		want = append(want, fmt.Sprintf("s%02d", k))
	}
	if got := liveIDs(liveEntries(root)); !slices.Equal(got, want) {
		t.Errorf("kept %v\nwant %v", got, want)
	}
	wantNoLiveTemps(t, root)
}

// TestLive_PathsAccumulateLastChangedLast: a session's touches add up, a path
// changed again moves to the end, the last MaxLiveSessionPaths stay, and a
// start's touch, which names no path, takes none away.
func TestLive_PathsAccumulateLastChangedLast(t *testing.T) {
	root := liveRoot(t)
	at := func(s int) time.Time { return liveNow.Add(time.Duration(s) * time.Second) }
	put := func(s int, paths ...string) LiveSessionEntry {
		t.Helper()
		touchLive(t, root, LiveSessionEntry{Session: "s1", CommonDir: "/r/.git", Paths: paths}, at(s))
		return liveEntries(root)[0]
	}
	put(1, "a.go", "./b.go", "", ".", "..", "/etc/passwd", "../out.go", "d/../c.go", strings.Repeat("p", MaxPathBytes+1))
	if got := put(2, "a.go"); !slices.Equal(got.Paths, []string{"b.go", "c.go", "a.go"}) || got.LastMutUnixMS != at(2).UnixMilli() {
		t.Errorf("after two touches: %+v", got)
	}
	touchLive(t, root, LiveSessionEntry{Session: "s1", CommonDir: "/r/.git", Worktree: "/r"}, at(3))
	want := LiveSessionEntry{Session: "s1", CommonDir: "/r/.git", Worktree: "/r", UpdatedUnixMS: at(3).UnixMilli(),
		LastMutUnixMS: at(2).UnixMilli(), Paths: []string{"b.go", "c.go", "a.go"},
		pathMut: []int64{at(1).UnixMilli(), at(1).UnixMilli(), at(2).UnixMilli()}}
	if got := liveEntries(root); !reflect.DeepEqual(got, []LiveSessionEntry{want}) {
		t.Errorf("after a start: %+v\nwant %+v", got, want)
	}
	var more []string
	for i := range MaxLiveSessionPaths - 1 {
		more = append(more, fmt.Sprintf("n%02d.go", i))
	}
	if got := put(4, more...); !slices.Equal(got.Paths, append([]string{"a.go"}, more...)) || got.Worktree != "/r" {
		t.Errorf("past the cap: %+v", got)
	}
	if got := put(5, append(more, "x.go", "y.go")...); !slices.Equal(got.Paths, append(slices.Clone(more[1:]), "x.go", "y.go")) {
		t.Errorf("a touch past the cap alone: %+v", got.Paths)
	}
	// Another repository's paths are not this one's.
	touchLive(t, root, LiveSessionEntry{Session: "s1", CommonDir: "/other/.git", Paths: []string{"z.go"}}, at(6))
	if got := liveEntries(root); len(got) != 1 || got[0].CommonDir != "/other/.git" || got[0].Worktree != "" || !slices.Equal(got[0].Paths, []string{"z.go"}) {
		t.Errorf("after a move: %+v", got)
	}
}

// TestLive_APathKeepsItsOwnTime: a change to one path does not make another
// look fresh. What a peer changed longer than LiveSessionTTL ago is not
// shared, and LastMutUnixMS is the time of the paths asked for alone. Break:
// answer with the entry's own LastMutUnixMS, or match a path past its time.
func TestLive_APathKeepsItsOwnTime(t *testing.T) {
	at := func(m int) time.Time { return liveNow.Add(time.Duration(m) * time.Minute) }
	for _, tc := range []struct {
		touches  []int // of b.go, in minutes after a.go's
		now      int
		path     string
		wantLast int // -1 for no peer
	}{
		{[]int{20}, 25, "a.go", 0},
		{[]int{20}, 25, "b.go", 20},
		{[]int{20, 40}, 40, "a.go", -1},
		{[]int{20, 40}, 40, "b.go", 40},
		{[]int{20}, 40, "a.go", -1}, // past its time on a read, with no touch since to drop it
	} {
		root := liveRoot(t)
		touchLive(t, root, LiveSessionEntry{Session: "B", CommonDir: "/r/.git", Paths: []string{"a.go"}}, at(0))
		for _, m := range tc.touches {
			touchLive(t, root, LiveSessionEntry{Session: "B", CommonDir: "/r/.git", Paths: []string{"b.go"}}, at(m))
		}
		got := LivePeers(root, "/r/.git", "A", []string{tc.path}, at(tc.now), time.Time{})
		if tc.wantLast < 0 {
			if len(got) != 0 {
				t.Errorf("%+v: %+v, want no peer", tc, got)
			}
			continue
		}
		if len(got) != 1 || got[0].Session != "B" || got[0].LastMutUnixMS != at(tc.wantLast).UnixMilli() {
			t.Errorf("%+v: %+v, want B at %d", tc, got, at(tc.wantLast).UnixMilli())
		}
	}

	// A touch late to arrive does not take a path's time back, and one with no
	// path left has no time.
	root := liveRoot(t)
	touchLive(t, root, LiveSessionEntry{Session: "B", CommonDir: "/r/.git", Paths: []string{"a.go"}}, at(5))
	touchLive(t, root, LiveSessionEntry{Session: "B", LastMutUnixMS: at(1).UnixMilli(), Paths: []string{"a.go"}}, at(6))
	if got := liveEntries(root)[0]; got.LastMutUnixMS != at(5).UnixMilli() || !slices.Equal(got.pathMut, []int64{at(5).UnixMilli()}) {
		t.Errorf("after a late touch: %+v, want a.go at %d", got, at(5).UnixMilli())
	}
	touchLive(t, root, LiveSessionEntry{Session: "B"}, at(36))
	if got := liveEntries(root)[0]; len(got.Paths) != 0 || len(got.pathMut) != 0 || got.LastMutUnixMS != 0 {
		t.Errorf("after a.go's time was up: %+v, want no path and no time", got)
	}
}

// TestLive_AnotherWorktreesPathsAreDropped: a session that moves to another
// worktree of its repository starts over with its paths. A touch that names no
// worktree, or the same one, keeps them. Break: merge whatever the worktree.
func TestLive_AnotherWorktreesPathsAreDropped(t *testing.T) {
	root := liveRoot(t)
	at := func(s int) time.Time { return liveNow.Add(time.Duration(s) * time.Second) }
	for i, tc := range []struct {
		worktree, path string
		want           []string
		wantLast       int
	}{
		{"/w1", "a.go", []string{"a.go"}, 0},
		{"", "b.go", []string{"a.go", "b.go"}, 1},
		{"/w1/", "", []string{"a.go", "b.go"}, 1},
		{"/w2", "c.go", []string{"c.go"}, 3},
		{"/w1", "", nil, -1},
	} {
		e := LiveSessionEntry{Session: "s1", CommonDir: "/r/.git", Worktree: tc.worktree}
		if tc.path != "" {
			e.Paths = []string{tc.path}
		}
		touchLive(t, root, e, at(i))
		last := int64(0)
		if tc.wantLast >= 0 {
			last = at(tc.wantLast).UnixMilli()
		}
		if got := liveEntries(root); len(got) != 1 || !slices.Equal(got[0].Paths, tc.want) || got[0].LastMutUnixMS != last {
			t.Errorf("touch %d, in %q: %+v, want paths %v at %d", i, tc.worktree, got, tc.want, last)
		}
	}
}

// TestLive_PathTimesAreReadAsWritten: each path's time comes back from the
// file, and one the file does not give is the entry's last change, or else its
// last update. A path passed over does not give its time to the next.
func TestLive_PathTimesAreReadAsWritten(t *testing.T) {
	root := liveRoot(t)
	at := func(s int) int64 { return liveNow.UnixMilli() + int64(s)*1000 }
	for s, p := range []string{"a.go", "b.go", "c.go"} {
		touchLive(t, root, LiveSessionEntry{Session: "s1", CommonDir: "/r/.git", Paths: []string{p}}, time.UnixMilli(at(s)))
	}
	b, err := os.ReadFile(filepath.Join(root, FileLiveSessions))
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf(`"paths":["a.go","b.go","c.go"],"path_mut_ms":[%d,%d,%d]`, at(0), at(1), at(2)); !strings.Contains(string(b), want) {
		t.Errorf("the file is %s\nwant %s in it", b, want)
	}
	got := parseLiveSessions(b)
	if len(got) != 1 || !slices.Equal(got[0].pathMut, []int64{at(0), at(1), at(2)}) {
		t.Fatalf("read back: %+v", got)
	}
	if again, err := encodeLiveSessions(got); err != nil || string(again) != string(b) {
		t.Errorf("written again: %s, %v\nwant %s", again, err, b)
	}

	for more, want := range map[string][]int64{
		`"last_mut_unix_ms":5,"paths":["a","b"]`:                         {5, 5},
		`"paths":["a","b"]`:                                              {9, 9},
		`"last_mut_unix_ms":5,"paths":["a","b"],"path_mut_ms":[3]`:       {3, 5},
		`"last_mut_unix_ms":5,"paths":["a","b"],"path_mut_ms":["x",4,2]`: {5, 4},
		`"last_mut_unix_ms":5,"paths":["a",7,"b"],"path_mut_ms":[1,2,3]`: {1, 3},
		`"last_mut_unix_ms":5,"paths":["a","b"],"path_mut_ms":{"a":1}`:   {5, 5},
		`"last_mut_unix_ms":-5,"paths":["a","b"],"path_mut_ms":[-1,0]`:   {9, 9},
		`"last_mut_unix_ms":5,"path_mut_ms":[1,2]`:                       nil,
	} {
		got := parseLiveSessions([]byte(`{"v":1,"sessions":[{"session":"s1","updated_unix_ms":9,` + more + `}]}`))
		if len(got) != 1 || !slices.Equal(got[0].pathMut, want) || len(got[0].Paths) != len(want) {
			t.Errorf("%s: %+v, want times %v", more, got, want)
		}
	}
}

// TestLive_WhatIsDatedAheadIsDropped: an entry or a path dated further ahead
// than LiveSessionTTL was written before the clock was set back, and goes. One
// just LiveSessionTTL ahead stays. Break: bound the past alone.
func TestLive_WhatIsDatedAheadIsDropped(t *testing.T) {
	root := liveRoot(t)
	now, ahead := liveNow.UnixMilli(), liveNow.Add(LiveSessionTTL).UnixMilli()
	text := fmt.Sprintf(`{"v":1,"sessions":[`+
		`{"session":"far","common_dir":"/r/.git","updated_unix_ms":%d,"paths":["a.go"],"path_mut_ms":[%d]},`+
		`{"session":"near","common_dir":"/r/.git","updated_unix_ms":%d,"paths":["a.go"]},`+
		`{"session":"path","common_dir":"/r/.git","updated_unix_ms":%d,"paths":["a.go","b.go"],"path_mut_ms":[%d,%d]}]}`,
		ahead+1, now, ahead, now, ahead+1, now)
	if err := os.WriteFile(filepath.Join(root, FileLiveSessions), []byte(text), fileMode); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][]string{"a.go": {"near"}, "b.go": {"path"}} {
		if got := liveIDs(LivePeers(root, "/r/.git", "", []string{path}, liveNow, time.Time{})); !slices.Equal(got, want) {
			t.Errorf("peers on %s: %v, want %v", path, got, want)
		}
	}
	touchLive(t, root, LiveSessionEntry{Session: "s1", CommonDir: "/r/.git"}, liveNow)
	got := liveEntries(root)
	if !slices.Equal(liveIDs(got), []string{"near", "path", "s1"}) || !slices.Equal(got[1].Paths, []string{"b.go"}) {
		t.Errorf("after a touch the file holds %+v, want near, path with b.go alone, and s1", got)
	}
}

// TestLive_ATouchFitsAHooksDeadline: a touch of a full file is a small write
// and no full sync, which alone can take longer than a post-tool hook has. The
// bound is loose, for a busy machine.
func TestLive_ATouchFitsAHooksDeadline(t *testing.T) {
	root := liveRoot(t)
	var paths []string
	for i := range MaxLiveSessionPaths {
		paths = append(paths, fmt.Sprintf("internal/some/package/file%02d.go", i))
	}
	touch := func(i int) {
		touchLive(t, root, LiveSessionEntry{Session: fmt.Sprintf("s%02d", i%MaxLiveSessions), CommonDir: "/r/.git", Paths: paths}, liveNow.Add(time.Duration(i)*time.Millisecond))
	}
	for i := range MaxLiveSessions {
		touch(i)
	}
	if got := len(liveEntries(root)); got != MaxLiveSessions {
		t.Fatalf("premise: the file holds %d sessions, want %d", got, MaxLiveSessions)
	}
	const runs = 20
	start := time.Now()
	for i := range runs {
		touch(MaxLiveSessions + i)
	}
	mean := time.Since(start) / runs
	t.Logf("a touch of %d sessions: %v on average", MaxLiveSessions, mean)
	if mean > 50*time.Millisecond {
		t.Errorf("a touch of %d sessions takes %v on average, want under 50ms", MaxLiveSessions, mean)
	}
}

// TestLive_APeerSharesARepositoryAndAPath: a peer is another session whose
// common directory is the same one, by name or on disk, and that changed one of
// the paths. The latest is first.
func TestLive_APeerSharesARepositoryAndAPath(t *testing.T) {
	root, dir := liveRoot(t), t.TempDir()
	repo, other, link := filepath.Join(dir, "repo.git"), filepath.Join(dir, "other.git"), filepath.Join(dir, "link.git")
	for _, d := range []string{repo, other} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(repo, link); err != nil {
		t.Skipf("no symlink here: %v", err)
	}
	for i, e := range []LiveSessionEntry{
		{Session: "self", CommonDir: repo, Paths: []string{"a.go"}},
		{Session: "named", CommonDir: repo + "/", Paths: []string{"b.go", "a.go"}},
		{Session: "linked", CommonDir: link, Paths: []string{"a.go"}},
		{Session: "elsewhere", CommonDir: other, Paths: []string{"a.go"}},
		{Session: "gone", CommonDir: filepath.Join(dir, "gone.git"), Paths: []string{"a.go"}},
		{Session: "nowhere", Paths: []string{"a.go"}},
		{Session: "apart", CommonDir: repo, Paths: []string{"c.go"}},
		{Session: "idle", CommonDir: repo},
	} {
		touchLive(t, root, e, liveNow.Add(time.Duration(i)*time.Second))
	}
	peers := func(common string, paths ...string) []string {
		return liveIDs(LivePeers(root, common, "self", paths, liveNow, time.Now().Add(time.Hour)))
	}
	for _, common := range []string{repo, repo + "/.", link} {
		if got := peers(common, "x.go", "./a.go"); !slices.Equal(got, []string{"linked", "named"}) {
			t.Errorf("peers in %s: %v, want linked and named", common, got)
		}
	}
	if got := peers(other, "a.go"); !slices.Equal(got, []string{"elsewhere"}) {
		t.Errorf("peers in the other repository: %v", got)
	}
	for _, none := range [][]string{peers(repo), peers(repo, "x.go"), peers(repo, "..", "/a.go"), peers("", "a.go")} {
		if len(none) != 0 {
			t.Errorf("peers with nothing to share: %v", none)
		}
	}
	// A session that comes by the link is in the repository it was in.
	touchLive(t, root, LiveSessionEntry{Session: "named", CommonDir: link, Paths: []string{"d.go"}}, liveNow.Add(time.Minute))
	if got := liveEntries(root)[0]; got.Session != "named" || !slices.Equal(got.Paths, []string{"b.go", "a.go", "d.go"}) {
		t.Errorf("the same repository by a link: %+v; want its paths kept", got)
	}
	if got := LivePeers(root, repo, "self", []string{"a.go"}, liveNow, time.Now().Add(-time.Second)); got != nil {
		t.Errorf("past the deadline: %+v, want none", got)
	}
}

// TestLive_AnEndedSessionIsTakenOut: its peers stay, the last one takes the
// file with it, and no temporary file is left.
func TestLive_AnEndedSessionIsTakenOut(t *testing.T) {
	root := liveRoot(t)
	for _, id := range []string{"s1", "s2"} {
		touchLive(t, root, LiveSessionEntry{Session: id, CommonDir: "/r/.git"}, liveNow)
	}
	stale, fresh := filepath.Join(root, TempLiveSessionsPrefix+"1"), filepath.Join(root, TempLiveSessionsPrefix+"2")
	for _, p := range []string{stale, fresh} {
		if err := os.WriteFile(p, []byte("{"), fileMode); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-2 * liveTempAge)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	if err := RemoveLiveSession(root, "s1", liveNow); err != nil {
		t.Fatal(err)
	}
	if got := liveIDs(liveEntries(root)); !slices.Equal(got, []string{"s2"}) {
		t.Errorf("after s1 ended: %v, want s2", got)
	}
	if _, err := os.Stat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a killed write's temporary file is still there: %v", err)
	}
	if err := os.Remove(fresh); err != nil {
		t.Errorf("a temporary file another write may hold was removed: %v", err)
	}
	if fi, err := os.Stat(filepath.Join(root, FileLiveSessions)); err != nil || fi.Mode().Perm() != fileMode && os.PathSeparator == '/' {
		t.Errorf("the file's mode: %v, %v", fi, err)
	}
	if err := RemoveLiveSession(root, "s2", liveNow); err != nil {
		t.Fatal(err)
	}
	wantNoLiveFile(t, root, "after the last session ended")
	wantNoLiveTemps(t, root)

	touchLive(t, root, LiveSessionEntry{Session: "s3", CommonDir: "/r/.git"}, liveNow)
	if err := RemoveLiveSession(root, "another", liveNow.Add(LiveSessionTTL+time.Second)); err != nil {
		t.Fatal(err)
	}
	wantNoLiveFile(t, root, "after the last session's time was up")
}

// TestLive_AWriteOverAnothersIsMadeAgain: a file replaced between a write's
// read and its rename is read again, so what the other wrote stays, and one
// taken away meanwhile is not brought back. Break: rename without a last look.
func TestLive_AWriteOverAnothersIsMadeAgain(t *testing.T) {
	root := liveRoot(t)
	touchLive(t, root, LiveSessionEntry{Session: "s1", CommonDir: "/r/.git"}, liveNow)
	calls := 0
	add := func(id string, meanwhile func()) {
		t.Helper()
		calls = 0
		if err := updateLiveSessions(root, func(cur []LiveSessionEntry) []LiveSessionEntry {
			if calls++; calls == 1 {
				meanwhile()
			}
			return touchedLive(cur, LiveSessionEntry{Session: id, UpdatedUnixMS: liveNow.UnixMilli()}, liveNow)
		}); err != nil {
			t.Fatal(err)
		}
	}
	add("s3", func() { touchLive(t, root, LiveSessionEntry{Session: "s2", CommonDir: "/r/.git"}, liveNow) })
	if got := liveIDs(liveEntries(root)); !slices.Equal(got, []string{"s1", "s2", "s3"}) || calls != 2 {
		t.Errorf("after a write in the middle of one: %v in %d reads, want all three in 2", got, calls)
	}
	add("s4", func() {
		if err := os.Remove(filepath.Join(root, FileLiveSessions)); err != nil {
			t.Fatal(err)
		}
	})
	if got := liveIDs(liveEntries(root)); !slices.Equal(got, []string{"s4"}) || calls != 2 {
		t.Errorf("after the file was taken away in the middle of a write: %v in %d reads, want s4 in 2", got, calls)
	}
	wantNoLiveTemps(t, root)
}

// TestLive_AFileThatDoesNotReadIsReplaced: what is not the file's text has no
// peers, and the next touch writes over it. So does an entry with a value of
// the wrong kind, alone.
func TestLive_AFileThatDoesNotReadIsReplaced(t *testing.T) {
	good := `{"session":"s0","common_dir":"/r/.git","updated_unix_ms":` + fmt.Sprint(liveNow.UnixMilli()) + `,"paths":["a.go",7]}`
	for text, want := range map[string]int{
		`{"v":1,"sessions":[` + good: 0, "": 0, `[]`: 0, `{"v":2,"sessions":[` + good + `]}`: 0, `{"v":1,"sessions":{}}`: 0,
		`{"v":1,"sessions":[7,null,{"session":3},{"session":"s9","updated_unix_ms":"x"},` + good + `]}`: 1,
		`{"v":1,"pad":"` + strings.Repeat("x", maxLiveSessionsBytes) + `","sessions":[` + good + `]}`:   0,
	} {
		root := liveRoot(t)
		if err := os.WriteFile(filepath.Join(root, FileLiveSessions), []byte(text), fileMode); err != nil {
			t.Fatal(err)
		}
		if got := LivePeers(root, "/r/.git", "s1", []string{"a.go"}, liveNow, time.Time{}); len(got) != want {
			t.Errorf("%.60q: peers %+v, want %d", text, got, want)
		}
		touchLive(t, root, LiveSessionEntry{Session: "s1", CommonDir: "/r/.git"}, liveNow)
		if got := liveIDs(liveEntries(root)); len(got) != want+1 || !slices.Contains(got, "s1") {
			t.Errorf("%.60q: after a touch %v, want s1 and %d more", text, got, want)
		}
	}
}

// TestLive_ANamedPipeHoldsNoOne: with a named pipe at the file's name and no
// writer, a read of peers returns with none, and a touch and a removal put the
// pipe out of the way. Break: open the path with os.Open. The pipe is made by
// mkfifo(1), so that this file builds where the system has none.
func TestLive_ANamedPipeHoldsNoOne(t *testing.T) {
	mkfifo, err := exec.LookPath("mkfifo")
	if err != nil {
		t.Skipf("no mkfifo here: %v", err)
	}
	root := liveRoot(t)
	pipe := filepath.Join(root, FileLiveSessions)
	atOnce := func(what string, do func() error) {
		t.Helper()
		if out, err := exec.Command(mkfifo, pipe).CombinedOutput(); err != nil {
			t.Fatalf("mkfifo: %v: %s", err, out)
		}
		done := make(chan error, 1)
		go func() { done <- do() }()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("%s: %v", what, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s had not returned after 5s: it waits on the named pipe", what)
		}
	}
	atOnce("a read of peers", func() error {
		if got := LivePeers(root, "/r/.git", "", []string{"a.go"}, liveNow, time.Time{}); got != nil {
			return fmt.Errorf("peers %+v, want none", got)
		}
		return os.Remove(pipe)
	})
	atOnce("a removal", func() error { return RemoveLiveSession(root, "s1", liveNow) })
	wantNoLiveFile(t, root, "after a removal")
	atOnce("a touch", func() error {
		return TouchLiveSession(root, LiveSessionEntry{Session: "s1", CommonDir: "/r/.git"}, liveNow)
	})
	if got := liveIDs(liveEntries(root)); !slices.Equal(got, []string{"s1"}) {
		t.Errorf("after a touch over the pipe: %v, want s1", got)
	}
}

// TestLive_TheFileStaysWithinItsReadCap: entries at every cap are more than a
// read takes, and the oldest are left out rather than the file made one that
// no read takes. Break: write them all.
func TestLive_TheFileStaysWithinItsReadCap(t *testing.T) {
	root := liveRoot(t)
	var paths []string
	for i := range MaxLiveSessionPaths {
		paths = append(paths, fmt.Sprintf("%02d", i)+strings.Repeat("<", MaxPathBytes-2)) // six bytes each in JSON
	}
	for i := range 3 {
		touchLive(t, root, LiveSessionEntry{Session: fmt.Sprintf("s%d", i), CommonDir: "/r/.git", Paths: paths}, liveNow.Add(time.Duration(i)*time.Second))
		if got := liveEntries(root); len(got) != 1 || got[0].Session != fmt.Sprintf("s%d", i) || !slices.Equal(got[0].Paths, paths) {
			t.Fatalf("after touch %d the file holds %v, want the last session whole", i, liveIDs(got))
		}
	}
}
