package wiregraph

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/graph/lang/toolchain"
)

func put(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// git runs the real git, under no configuration but its own.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "gc.auto=0",
		"-c", "commit.gpgsign=false", "-c", "init.defaultBranch=main", "-c", "maintenance.auto=false"}, args...)...)
	c.Dir = dir
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") {
			c.Env = append(c.Env, e)
		}
	}
	c.Env = append(c.Env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestShapes_EachLanguageNamesItsKeys(t *testing.T) {
	for _, c := range []struct{ rel, src, want string }{
		{"a.go", "type User struct {\n\tID int `json:\"user_id,omitempty\"`\n\tSkip string `json:\"-\"`\n\tIn struct {\n\t\tX *string `json:\"x\"`\n\t} `json:\"in\"`\n}", "User.user_id User.In.x User.in"},
		{"a.py", "class User(BaseModel):\n    user_id: int = Field(..., alias=\"userId\")\n    tags: list[str] = []\n\n    def f(self):\n        x: int = 1\n", "User.userId User.tags"},
		{"a.rs", "#[derive(Serialize)]\n#[serde(rename_all = \"camelCase\")]\npub struct User { pub user_id: u64, #[serde(rename = \"e\")] email: Option<String> }", "User.userId User.e"},
		{"a.ts", "export interface User {\n  user_id: number\n  email?: string\n}\napp.get('/users', (req, res) => { res.json({ user_id, total: 1 }) })", "User.user_id User.email .user_id .total"},
		{"a.kt", "data class User(@SerialName(\"user_id\") val userId: Long, val email: String?)", "User.user_id User.email"},
		{"a.swift", "struct User: Codable {\n  let userId: Int\n  let email: String\n  enum CodingKeys: String, CodingKey {\n    case userId = \"user_id\"\n    case email\n  }\n}", "User.user_id User.email"},
		{"a.proto", "message User { reserved 4; int64 user_id = 1; repeated string tags = 2; }", "User.user_id User.tags"},
		{"a.graphql", "type User @key(fields: \"id\") {\n  userId: ID!\n  posts(first: Int): [Post!]!\n}", "User.userId User.posts"},
	} {
		d := dialectOf(c.rel)
		var got []string
		for _, k := range shapesOf(d, lex(c.src, d, 1), false) {
			got = append(got, k.owner+"."+k.name)
		}
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%s: read %q, want %q", c.rel, s, c.want)
		}
	}
}

const (
	userGo  = "package api\n\nimport \"encoding/json\"\n\ntype User struct {\n\tID int `json:\"id\"`\n\tEmail string `json:\"email\"`\n\tUserName string `json:\"user_name\"`\n\tCount int `json:\"count\"`\n}\n\nvar _ = json.Marshal\n"
	userTS  = "export interface User {\n  id: number\n  email: string\n  user_name: string\n  count: number\n}\n"
	appTS   = "export const card = (user) => user.id + user.email + user.user_name\n"
	nameTag = "`json:\"user_name\"`"
	newTag  = "`json:\"userName\"`"
)

// drifted is Drift's note of one edit of rel, whose old text is in files.
func drifted(t *testing.T, files map[string]string, rel, from, to string, committed map[string]string) (Note, bool) {
	t.Helper()
	dir := t.TempDir()
	was := files[rel]
	if !strings.Contains(was, from) {
		t.Fatalf("premise: %s has no %q", rel, from)
	}
	put(t, dir, files)
	src := strings.Replace(was, from, to, 1)
	put(t, dir, map[string]string{rel: src})
	r := Repo{Trees: []Tree{{Dir: dir}}}
	if committed != nil {
		r.Committed = func(rel string) ([]byte, bool) { s, ok := committed[rel]; return []byte(s), ok }
	}
	return Drift(r, toolchain.Change{Rel: rel, Src: []byte(src), From: []string{from}, To: []string{to}})
}

func TestDrift_NamesTheReaderLeftBehind(t *testing.T) {
	for _, c := range []struct {
		name, rel, from, to string
		files               map[string]string
		class               Class
		says                string
	}{
		{"renamed", "api/user.go", nameTag, newTag, map[string]string{"web/user.ts": userTS}, Renamed,
			"json key user_name renamed to userName; web/user.ts:4 still has user_name"},
		{"removed", "api/user.go", "\tUserName string " + nameTag + "\n", "\n", map[string]string{"web/card.ts": appTS}, Removed,
			"json key user_name removed; web/card.ts:1 still has it"},
		{"retyped", "api/user.go", "UserName string", "UserName int", map[string]string{"web/user.ts": userTS}, Retyped,
			"json key user_name now a number, before a string; web/user.ts:4 declares a string"},
		{"omitted", "api/user.go", `json:"count"`, `json:"count,omitempty"`, map[string]string{"web/user.ts": userTS}, Omitted,
			"json key count now left out where empty; web/user.ts:5 declares it always present"},
		{"skew", "api/user.go", nameTag, newTag, map[string]string{"web/user.ts": strings.ReplaceAll(userTS, "user_name", "userName"), "ios/User.swift": "struct User: Codable {\n  let id: Int\n  let email: String\n  let user_name: String\n}\n"}, ClientSkew,
			"json key user_name changed; the web client has the new name and the mobile app, ios/User.swift:4, the old one"},
		{"graphql", "api/s.graphql", "userName: String", "displayName: String", map[string]string{"api/s.graphql": "type User {\n  id: ID!\n  userName: String\n}\n", "web/q.ts": "const Q = gql`query { user { id userName } }`\n"}, Renamed,
			"graphql field userName renamed to displayName; web/q.ts:1 still has userName"},
	} {
		if c.files[c.rel] == "" {
			c.files[c.rel] = userGo
		}
		n, ok := drifted(t, c.files, c.rel, c.from, c.to, nil)
		if !ok || n.Class != c.class || n.Texts()[0] != c.says {
			t.Errorf("%s: %v, class %d, %q; want class %d, %q", c.name, ok, n.Class, n.Texts()[0], c.class, c.says)
		}
	}
}

func TestDrift_IsSilentWhereNothingIsLeftBehind(t *testing.T) {
	for _, c := range []struct {
		name, from, to string
		files          map[string]string
	}{
		{"no reader", nameTag, newTag, map[string]string{"web/other.ts": "export const x = 1\n"}},
		{"the reader moved too", nameTag, newTag, map[string]string{"web/user.ts": strings.ReplaceAll(userTS, "user_name", "userName")}},
		{"a reader of another type", nameTag, newTag, map[string]string{"web/pet.ts": "export interface Pet {\n  user_name: string\n}\n"}},
		{"another file writes it still", nameTag, newTag, map[string]string{"web/user.ts": userTS, "api/v1.go": strings.Replace(userGo, "User struct", "UserV1 struct", 1)}},
		{"a test reads it", nameTag, newTag, map[string]string{"web/user.test.ts": userTS}},
		{"only the field is renamed", "UserName string", "Handle string", map[string]string{"web/user.ts": userTS}},
		{"the reader allows it missing", `json:"count"`, `json:"count,omitempty"`, map[string]string{"web/user.ts": strings.Replace(userTS, "count:", "count?:", 1)}},
		{"a zero struct is not empty", "Count int `json:\"count\"`", "Count Total `json:\"count,omitempty\"`", map[string]string{"web/user.ts": userTS}},
	} {
		c.files["api/user.go"] = userGo
		if n, ok := drifted(t, c.files, "api/user.go", c.from, c.to, nil); ok {
			t.Errorf("%s: said %q", c.name, n.Texts()[0])
		}
	}
}

// The installed versions of a phone app read the old key however complete the
// change is; a web client is served anew and is not said to.
func TestDrift_SaysWhatInstalledAppsStillRead(t *testing.T) {
	newer := func(s string) string { return strings.ReplaceAll(s, "user_name", "userName") }
	for rel, want := range map[string]bool{"mobile/user.ts": true, "web/user.ts": false} {
		n, ok := drifted(t, map[string]string{"api/user.go": userGo, rel: newer(userTS)}, "api/user.go", nameTag, newTag, map[string]string{rel: userTS})
		if ok != want || ok && (n.Class != InstalledApp || n.Reader.String() != "mobile/user.ts:4") {
			t.Errorf("%s: %v, %+v; want a note: %v", rel, ok, n, want)
		}
	}
}

// omitempty on a number is left out by encoding/json and written by its v2,
// and the import alone decides which: no reader is needed. omitzero reads the
// same in both.
func TestDrift_SaysWhereOmitemptyTurnsOver(t *testing.T) {
	const v1, v2 = `"encoding/json"`, `"encoding/json/v2"`
	tagged := strings.Replace(userGo, `json:"count"`, `json:"count,omitempty"`, 1)
	if n, ok := drifted(t, map[string]string{"api/user.go": tagged}, "api/user.go", v1, v2, nil); !ok || n.Class != ZeroKept || n.Key != "count" {
		t.Errorf("to v2: %v, %+v", ok, n)
	}
	if n, ok := drifted(t, map[string]string{"api/user.go": strings.Replace(tagged, v1, v2, 1)}, "api/user.go", v2, v1, nil); !ok || n.Class != ZeroDropped {
		t.Errorf("back to v1: %v, %+v", ok, n)
	}
	for _, src := range []string{userGo, strings.Replace(tagged, "omitempty", "omitzero", 1), strings.Replace(tagged, "Count int", "Count *int", 1)} {
		if n, ok := drifted(t, map[string]string{"api/user.go": src}, "api/user.go", v1, v2, nil); ok {
			t.Errorf("said %+v of a file whose zero values read alike", n)
		}
	}
	files := map[string]string{"api/user.go": strings.Replace(userGo, v1, v2, 1), "web/user.ts": userTS}
	if n, ok := drifted(t, files, "api/user.go", `json:"count"`, `json:"count,omitempty"`, nil); ok {
		t.Errorf("under v2 omitempty leaves no number out, and it said %+v", n)
	}
}

func TestDrift_ProtoNumbersBindFromTheLastCommit(t *testing.T) {
	const msg = "message User {\n  int64 user_id = 1;\n  string email = 2;\n}\n"
	for _, c := range []struct {
		from, to string
		class    Class
	}{
		{"user_id = 1", "user_id = 3", Renumbered},
		{"int64 user_id", "string user_id", Retyped},
		{"int64 user_id", "int32 user_id", 0}, // the same bytes
		{"user_id", "uid", 0},
	} {
		if n, ok := drifted(t, map[string]string{"a.proto": msg}, "a.proto", c.from, c.to, map[string]string{"a.proto": msg}); ok != (c.class != 0) || n.Class != c.class {
			t.Errorf("%s to %s: %v, %+v", c.from, c.to, ok, n)
		}
	}
	if n, ok := drifted(t, map[string]string{"a.proto": msg}, "a.proto", "user_id = 1", "user_id = 3", map[string]string{"a.proto": strings.Replace(msg, "= 1", "= 3", 1)}); ok {
		t.Errorf("a number no commit had was held to: %+v", n)
	}
}

func TestDrift_ReadsAFileWrittenWholeAgainstTheLastCommit(t *testing.T) {
	dir := t.TempDir()
	src := strings.Replace(userGo, "user_name", "userName", 1)
	put(t, dir, map[string]string{"api/user.go": src, "web/user.ts": userTS})
	ch := toolchain.Change{Rel: "api/user.go", Src: []byte(src), To: []string{src}, Whole: true}
	r := Repo{Trees: []Tree{{Dir: dir}}}
	if n, ok := Drift(r, ch); ok {
		t.Errorf("with no history it said %+v", n)
	}
	r.Committed = func(string) ([]byte, bool) { return []byte(userGo), true }
	if n, ok := Drift(r, ch); !ok || n.Class != Renamed {
		t.Errorf("against the last commit: %v, %+v", ok, n)
	}
}

func TestDrift_FindsAReaderInTheRepositoryBeside(t *testing.T) {
	dir, beside := t.TempDir(), t.TempDir()
	src := strings.Replace(userGo, "user_name", "userName", 1)
	put(t, dir, map[string]string{"user.go": src})
	put(t, beside, map[string]string{"src/user.go": userGo, "node_modules/x/user.ts": userTS})
	n, ok := Drift(Repo{Trees: []Tree{{Dir: dir}, {Label: "app", Dir: beside}}},
		toolchain.Change{Rel: "user.go", Src: []byte(src), From: []string{nameTag}, To: []string{newTag}})
	if !ok || n.Reader.String() != "app/src/user.go:8" || n.More != 0 {
		t.Errorf("%v, %+v; want the one reader at app/src/user.go:8", ok, n)
	}
}

func TestInflate_ReadsWhatZlibWrites(t *testing.T) {
	var mixed strings.Builder
	for i := range 20_000 {
		mixed.WriteString(strconv.Itoa(i * i))
	}
	for _, s := range []string{"", "a", strings.Repeat("abc", 70_000), mixed.String()} {
		for _, level := range []int{zlib.NoCompression, zlib.BestSpeed, zlib.BestCompression, zlib.HuffmanOnly} {
			var b bytes.Buffer
			w, _ := zlib.NewWriterLevel(&b, level)
			_, _ = w.Write([]byte(s))
			_ = w.Close()
			whole := b.Bytes()
			if got, err := inflate(bytes.NewReader(whole), len(s)); err != nil || string(got) != s {
				t.Errorf("level %d, %d bytes: read %d, %v", level, len(s), len(got), err)
			}
			if _, err := inflate(bufio.NewReader(bytes.NewReader(whole[:len(whole)-1])), len(s)); err == nil {
				t.Errorf("level %d, %d bytes: a stream cut short was read", level, len(s))
			}
			if _, err := inflate(bytes.NewReader(whole), len(s)-1); err == nil && s != "" {
				t.Errorf("level %d: read past the bound", level)
			}
		}
	}
	// Empty non-final stored blocks followed by a valid empty final block and
	// Adler-32 checksum decode to "" unless the input-byte ceiling stops it.
	bomb := make([]byte, 0, 2+15_000*5+9)
	bomb = append(bomb, 0x78, 0x9c)
	for range 15_000 {
		bomb = append(bomb, 0x00, 0x00, 0x00, 0xff, 0xff)
	}
	bomb = append(bomb, 0x01, 0x00, 0x00, 0xff, 0xff, 0x00, 0x00, 0x00, 0x01)
	if _, err := inflate(bytes.NewReader(bomb), 16); err == nil {
		t.Error("expected input-byte limit error on empty stored-block flood")
	}
}

// The committed content and the merge base are git's own, from loose objects
// and from a pack of deltas alike.
func TestObjects_ReadWhatGitCommitted(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	big := strings.Repeat("line of a file that packs as a delta\n", 400)
	for i := range 6 {
		put(t, dir, map[string]string{"a/b.go": big + strconv.Itoa(i), "c.txt": strconv.Itoa(i)})
		git(t, dir, "add", ".")
		git(t, dir, "commit", "-q", "-m", "c"+strconv.Itoa(i))
	}
	git(t, dir, "checkout", "-q", "-b", "side", "HEAD~2")
	put(t, dir, map[string]string{"d.go": "package d\n"})
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "side")
	common := filepath.Join(dir, ".git")
	check := func(form string) {
		t.Helper()
		o := OpenObjects(common)
		defer o.Close()
		branch, side := Head(common, common)
		main := git(t, dir, "rev-parse", "main")
		if branch != "side" || side != git(t, dir, "rev-parse", "HEAD") {
			t.Errorf("%s: HEAD is %s at %s", form, branch, side)
		}
		for i, rev := range []string{"main~5", "main~3", "main"} {
			b, ok, err := o.File(git(t, dir, "rev-parse", rev), "a/b.go")
			if want := big + []string{"0", "2", "5"}[i]; !ok || err != nil || string(b) != want {
				t.Errorf("%s: a/b.go at %s: %d bytes, %v, %v", form, rev, len(b), ok, err)
			}
		}
		if _, ok, err := o.File(main, "a/none.go"); ok || err != nil {
			t.Errorf("%s: a file that is not there: %v, %v", form, ok, err)
		}
		if at, err := o.MergeBase(main, side); err != nil || at != git(t, dir, "merge-base", "main", "side") {
			t.Errorf("%s: merge base %s, %v", form, at, err)
		}
	}
	check("loose")
	git(t, dir, "gc", "-q", "--aggressive", "--prune=now")
	if packs, _ := filepath.Glob(filepath.Join(common, "objects", "pack", "*.pack")); len(packs) != 1 {
		t.Fatalf("premise: %d packs", len(packs))
	}
	check("packed")
	read, done := LastCommit(common, common)
	defer done()
	if b, ok := read("d.go"); !ok || string(b) != "package d\n" {
		t.Errorf("LastCommit read %q, %v", b, ok)
	}
}

// worktreePair is files committed on main and a work tree of them on feature,
// alike: the repository's objects, its common git directory and the two work
// trees as they are named from main.
func worktreePair(t *testing.T, files map[string]string) (o *Objects, common string, mine, other Worktree) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "main")
	put(t, dir, files)
	git(t, dir, "init", "-q")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "base")
	git(t, dir, "worktree", "add", "-q", "-b", "feature", filepath.Join(filepath.Dir(dir), "side"))
	common = filepath.Join(dir, ".git")
	mine = Worktree{Dir: dir}
	mine.Branch, mine.Commit = Head(common, common)
	others, gone := Worktrees(common, common)
	if len(others) != 1 || gone != 0 || others[0].Name() != "feature" {
		t.Fatalf("premise: %+v, %d gone", others, gone)
	}
	o = OpenObjects(common)
	t.Cleanup(o.Close)
	return o, common, mine, others[0]
}

// compared is what the work tree mine meets in other.
func compared(t *testing.T, o *Objects, mine, other Worktree) Meet {
	t.Helper()
	m, err := NewCollider(o, mine).Compare(other)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// TestCollider_TheSameChangeInBothIsNoChangeApart: a file both work trees
// have the same bytes of now, as a commit picked into each leaves it, and a
// file both deleted, are changed in neither: no collision, and in neither
// list, whether the change is committed in one of them or in none. What one
// of them changes beyond that is still its own. Break: list every file that
// is not as the common commit has it, and a.go is in both lists.
func TestCollider_TheSameChangeInBothIsNoChangeApart(t *testing.T) {
	const five = "package a\n\n// one\n\n// two\n\n// three\n"
	o, common, mine, other := worktreePair(t, map[string]string{"a.go": five, "b.go": five, "dropped.go": five})
	for _, w := range []Worktree{mine, other} {
		put(t, w.Dir, map[string]string{"a.go": strings.Replace(five, "// two", "// deux", 1), "added.go": "package a\n"})
		if err := os.Remove(filepath.Join(w.Dir, "dropped.go")); err != nil {
			t.Fatal(err)
		}
	}
	empty := func(what string, m Meet) {
		t.Helper()
		if len(m.Collisions)+len(m.Mine)+len(m.Theirs) != 0 {
			t.Errorf("%s: %+v, want nothing changed apart", what, m)
		}
	}
	empty("the same edit, the same new file and the same deletion in both", compared(t, o, mine, other))
	empty("from the other", compared(t, o, other, mine))

	// Committed in one and not in the other, the two still have the same.
	git(t, other.Dir, "add", "-A")
	git(t, other.Dir, "commit", "-q", "-m", "picked")
	others, _ := Worktrees(common, common)
	if other = others[0]; other.Commit == mine.Commit {
		t.Fatal("premise: the commit did not move feature")
	}
	empty("committed in one alone", compared(t, o, mine, other))

	// One more change here, and one there to the file both changed alike.
	put(t, mine.Dir, map[string]string{"b.go": strings.Replace(five, "// one", "// un", 1)})
	if m := compared(t, o, mine, other); len(m.Collisions) != 0 || !slices.Equal(m.Mine, []string{"b.go"}) || len(m.Theirs) != 0 {
		t.Errorf("with one more file changed here: %+v", m)
	}
	put(t, other.Dir, map[string]string{"a.go": strings.Replace(five, "// two", "// zwei", 1), "added.go": "package a\n\n// more\n"})
	m := compared(t, o, mine, other)
	want := []Collision{{Path: "a.go", From: 5, To: 5}, {Path: "added.go"}}
	if !slices.Equal(m.Collisions, want) || !slices.Equal(m.Mine, []string{"a.go", "added.go", "b.go"}) || !slices.Equal(m.Theirs, []string{"a.go", "added.go"}) {
		t.Errorf("once they part on the file: %+v, want the collisions %+v", m, want)
	}
}

// TestCollider_ADeletedFileIsAChange: a file of the common commit that one
// work tree deleted is among what it changed, and a collision where the other
// changed it, from either of the two. A file that is still there and is not
// read, one too long or a folder in its place, is not deleted; and in a
// sparse checkout no absence is a deletion, by its info/sparse-checkout or by
// a config that names the setting. Break: read no absence as a change, and
// the deleted file is in no list; read every absence as one, and the sparse
// work tree deleted what git holds out of it.
func TestCollider_ADeletedFileIsAChange(t *testing.T) {
	const five = "package a\n\n// one\n\n// two\n\n// three\n"
	files := map[string]string{"gone.go": five, "kept.go": five, "long.go": five, "folder.go": five, "held/out.go": five}
	remove := func(w Worktree, rel string) {
		t.Helper()
		if err := os.Remove(filepath.Join(w.Dir, filepath.FromSlash(rel))); err != nil {
			t.Fatal(err)
		}
	}
	o, common, mine, other := worktreePair(t, files)
	remove(mine, "gone.go")
	put(t, mine.Dir, map[string]string{"long.go": strings.Repeat("// a line of a file a tool wrote\n", maxFile/16)})
	remove(mine, "folder.go")
	if err := os.Mkdir(filepath.Join(mine.Dir, "folder.go"), 0o755); err != nil {
		t.Fatal(err)
	}
	if m := compared(t, o, mine, other); len(m.Collisions) != 0 || !slices.Equal(m.Mine, []string{"gone.go"}) || len(m.Theirs) != 0 {
		t.Errorf("a file deleted here: %+v, want it alone in what this one changed", m)
	}

	put(t, other.Dir, map[string]string{"gone.go": strings.Replace(five, "// two", "// zwei", 1)})
	m := compared(t, o, mine, other)
	if !slices.Equal(m.Collisions, []Collision{{Path: "gone.go"}}) || !slices.Equal(m.Mine, []string{"gone.go"}) || !slices.Equal(m.Theirs, []string{"gone.go"}) {
		t.Errorf("deleted here and changed there: %+v", m)
	}
	if back := compared(t, o, other, mine); !slices.Equal(back.Collisions, m.Collisions) || !slices.Equal(back.Theirs, m.Mine) {
		t.Errorf("changed here and deleted there: %+v", back)
	}

	// The other work tree is a sparse one: what is not in its folder, git
	// holds out of it.
	remove(other, "held/out.go")
	put(t, mine.Dir, map[string]string{"kept.go": strings.Replace(five, "// one", "// un", 1)})
	if m := compared(t, o, mine, other); !slices.Contains(m.Theirs, "held/out.go") {
		t.Fatalf("premise: before it is sparse the absence is a deletion, %+v", m)
	}
	put(t, filepath.Join(common, "worktrees", "side"), map[string]string{"info/sparse-checkout": "/*\n!/held/\n"})
	if m := compared(t, o, mine, other); !slices.Equal(m.Theirs, []string{"gone.go"}) || !slices.Equal(m.Mine, []string{"gone.go", "kept.go"}) {
		t.Errorf("against a sparse work tree: %+v, want no absence of it read as a deletion", m)
	}
	if back := compared(t, o, other, mine); !slices.Equal(back.Mine, []string{"gone.go"}) {
		t.Errorf("from the sparse work tree: %+v", back)
	}
	// What this one deletes is deleted here though the sparse one does not
	// hold it either: git may only be holding it out of that folder.
	remove(mine, "held/out.go")
	if m := compared(t, o, mine, other); !slices.Equal(m.Mine, []string{"gone.go", "held/out.go", "kept.go"}) || !slices.Equal(m.Theirs, []string{"gone.go"}) {
		t.Errorf("a file deleted here that a sparse work tree does not hold: %+v", m)
	}

	// A config that names the setting, in the directory every work tree of
	// the repository shares, is enough for each of them.
	if sparse := isSparseCheckout(mine.Dir); sparse {
		t.Fatal("premise: main is read as sparse before its config says so")
	}
	git(t, mine.Dir, "config", "core.sparseCheckout", "true")
	if m := compared(t, o, mine, other); !slices.Equal(m.Mine, []string{"kept.go"}) {
		t.Errorf("with the setting in the shared config: %+v, want the deletion here unread", m)
	}
}

func TestCollider_FindsWhereTwoWorktreesMeet(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "main")
	five := "package a\n\n// one\n\n// two\n\n// three\n"
	put(t, dir, map[string]string{"api/user.go": userGo, "web/user.ts": userTS, "same.go": five, "far.go": five, "alone.go": five})
	git(t, dir, "init", "-q")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "base")
	side := filepath.Join(filepath.Dir(dir), "side")
	git(t, dir, "worktree", "add", "-q", "-b", "feature", side)
	common := filepath.Join(dir, ".git")
	mine := Worktree{Dir: dir}
	mine.Branch, mine.Commit = Head(common, common)

	others, gone := Worktrees(common, common)
	if len(others) != 1 || gone != 0 || others[0].Name() != "feature" || !sameDir(others[0].Dir, side) {
		t.Fatalf("%+v, %d gone", others, gone)
	}
	if back, _ := Worktrees(filepath.Join(common, "worktrees", "side"), common); len(back) != 1 || back[0].Branch != "main" {
		t.Errorf("from the linked one: %+v", back)
	}
	o := OpenObjects(common)
	defer o.Close()
	if found, err := NewCollider(o, mine).With(others[0]); err != nil || len(found) != 0 {
		t.Fatalf("two clean work trees: %+v, %v", found, err)
	}

	edit := func(root, rel, from, to string) {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil || !strings.Contains(string(b), from) {
			t.Fatalf("premise: %s has no %q, %v", rel, from, err)
		}
		put(t, root, map[string]string{rel: strings.Replace(string(b), from, to, 1)})
	}
	edit(dir, "same.go", "// two", "// deux")
	edit(dir, "far.go", "// one", "// un")
	edit(dir, "alone.go", "// one", "// un")
	edit(dir, "web/user.ts", "count: number", "count: number // shown")
	edit(side, "same.go", "// two", "// zwei")
	edit(side, "far.go", "// three", "// drei")
	edit(side, "api/user.go", nameTag, newTag)
	git(t, side, "commit", "-q", "-am", "side") // committed there, not here

	others, _ = Worktrees(common, common)
	found, err := NewCollider(o, mine).With(others[0])
	if err != nil {
		t.Fatal(err)
	}
	want := []Collision{
		{Path: "far.go"},
		{Path: "same.go", From: 5, To: 5},
		{Key: "user_name", Writer: Site{Path: "api/user.go", Line: 8}, Reader: Site{Path: "web/user.ts", Line: 4}, Theirs: true},
	}
	if len(found) != len(want) {
		t.Fatalf("found %+v", found)
	}
	for i := range want {
		if found[i] != want[i] {
			t.Errorf("%d: %+v, want %+v", i, found[i], want[i])
		}
	}
	// Compare is the same collisions, with what each of the two changed since
	// the commit they share: here on disk alone, there committed.
	meet, err := NewCollider(o, mine).Compare(others[0])
	if err != nil || !slices.Equal(meet.Collisions, found) {
		t.Errorf("Compare found %+v, %v; want With's %+v", meet.Collisions, err, found)
	}
	if ours := []string{"alone.go", "far.go", "same.go", "web/user.ts"}; !slices.Equal(meet.Mine, ours) {
		t.Errorf("this one changed %v, want %v", meet.Mine, ours)
	}
	if theirs := []string{"api/user.go", "far.go", "same.go"}; !slices.Equal(meet.Theirs, theirs) {
		t.Errorf("the other changed %v, want %v", meet.Theirs, theirs)
	}
	// From the other one the two lists change places, and a work tree that
	// changed nothing meets nothing, whatever the other did.
	theirs := others[0]
	if back, err := NewCollider(o, theirs).Compare(mine); err != nil || !slices.Equal(back.Mine, meet.Theirs) || !slices.Equal(back.Theirs, meet.Mine) {
		t.Errorf("from the other: %+v, %v", back, err)
	}
	git(t, dir, "checkout", "-q", "--", ".")
	if clean, err := NewCollider(o, mine).Compare(others[0]); err != nil || len(clean.Collisions)+len(clean.Mine)+len(clean.Theirs) != 0 {
		t.Errorf("with nothing changed here: %+v, %v", clean, err)
	}
	if err := os.RemoveAll(side); err != nil {
		t.Fatal(err)
	}
	if others, gone := Worktrees(common, common); len(others) != 0 || gone != 1 {
		t.Errorf("with its folder gone: %+v, %d gone", others, gone)
	}
}
