package main

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/graph"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// zfRepo writes a repository's history under dir/.git as git stores it, loose
// objects and a branch, with no git run.
type zfRepo struct {
	t   *testing.T
	dir string
}

// object stores one object and returns its name.
func (r zfRepo) object(typ string, body []byte) [sha1.Size]byte {
	r.t.Helper()
	raw := append([]byte(typ+" "+strconv.Itoa(len(body))+"\x00"), body...)
	id := sha1.Sum(raw)
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	if _, err := w.Write(raw); err != nil {
		r.t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		r.t.Fatal(err)
	}
	name := hex.EncodeToString(id[:])
	putFiles(r.t, r.dir, map[string]string{".git/objects/" + name[:2] + "/" + name[2:]: z.String()})
	return id
}

// tree stores the tree of files, slash paths and their texts.
func (r zfRepo) tree(files map[string]string) [sha1.Size]byte {
	r.t.Helper()
	type entry struct {
		mode, name string
		id         [sha1.Size]byte
	}
	var entries []entry
	dirs := map[string]map[string]string{}
	for rel, text := range files {
		dir, rest, nested := strings.Cut(rel, "/")
		if !nested {
			entries = append(entries, entry{"100644", rel, r.object("blob", []byte(text))})
			continue
		}
		if dirs[dir] == nil {
			dirs[dir] = map[string]string{}
		}
		dirs[dir][rest] = text
	}
	for name, sub := range dirs {
		entries = append(entries, entry{"40000", name, r.tree(sub)})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })
	var b bytes.Buffer
	for _, e := range entries {
		b.WriteString(e.mode + " " + e.name + "\x00")
		b.Write(e.id[:])
	}
	return r.object("tree", b.Bytes())
}

// commit stores a commit of files on parent ("" for the first), puts main on
// it and returns its name.
func (r zfRepo) commit(parent, subject string, files map[string]string) string {
	r.t.Helper()
	tree := r.tree(files)
	body := "tree " + hex.EncodeToString(tree[:]) + "\n"
	if parent != "" {
		body += "parent " + parent + "\n"
	}
	body += "author t <t@example.com> 1 +0000\ncommitter t <t@example.com> 1 +0000\n\n" + subject + "\n"
	id := r.object("commit", []byte(body))
	name := hex.EncodeToString(id[:])
	putFiles(r.t, r.dir, map[string]string{".git/HEAD": "ref: refs/heads/main\n", ".git/refs/heads/main": name + "\n"})
	return name
}

// zfPost is a store with no configuration and a post over it.
func zfPost(t *testing.T) (*store.Store, *hook.Post) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return st, hook.NewPost(st, time.Now)
}

// TestZeroFlag_WireRedirectFindsTheReaderInTheCheckoutBeside: a server and its
// client cloned side by side, with no workspace file at any level. The agent
// is told which line of the other repository still reads the old key, and
// under record scope v4 the steer log has neither a path nor the key.
func TestZeroFlag_WireRedirectFindsTheReaderInTheCheckoutBeside(t *testing.T) {
	for _, scope := range []string{store.RecordScopeV4, store.RecordScopeV5} {
		s := shieldSession(t, scope)
		top, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		s.project = filepath.Join(top, "api")
		putFiles(t, top, map[string]string{
			"api/.git/HEAD":   "ref: refs/heads/main\n",
			"web/.git/HEAD":   "ref: refs/heads/main\n",
			"web/src/user.ts": wireClient,
		})
		if matches, _ := filepath.Glob(filepath.Join(top, "*", ".rashomon")); len(matches) != 0 {
			t.Fatalf("premise: %v is there", matches)
		}
		_, ok, out := wirePost(t, s, "toolu_z1")
		if !ok || !strings.Contains(out, "wire-renamed") || !strings.Contains(out, "json key user_name renamed to userName; web/src/user.ts:4 still has user_name") {
			t.Fatalf("%s: %v, the agent was given %q", scope, ok, out)
		}
		log, err := os.ReadFile(s.steerPath())
		if err != nil || !bytes.Contains(log, []byte("wire-renamed")) {
			t.Fatalf("%s: the steer log has no line of the note: %v", scope, err)
		}
		if scope == store.RecordScopeV4 {
			for _, kept := range []string{"user.ts", "user.go", "user_name", "userName"} {
				if bytes.Contains(log, []byte(kept)) {
					t.Errorf("the v4 steer log has %q:\n%s", kept, log)
				}
			}
		}
	}
}

// TestZeroFlag_FenceRedirectReadsTheRepairFromGitObjects: with no fence
// sidecar, taking out a guard names the commit that put it in where that
// commit repaired something, and says nothing where it added a feature.
func TestZeroFlag_FenceRedirectReadsTheRepairFromGitObjects(t *testing.T) {
	const (
		rel   = "billing/invoice.go"
		sum   = "\treturn inv.Amount + inv.Tax"
		base  = "package billing\n\nfunc Total(inv *Invoice) int {\n" + sum + "\n}\n"
		guard = "\tif inv == nil {\n\t\treturn 0\n\t}\n"
	)
	guarded := strings.Replace(base, sum, guard+sum, 1)
	for _, c := range []struct {
		subject string
		fires   bool
	}{
		{"hotfix: prevent nil invoice panic", true},
		{"feat: guard invoice totals", false},
		{"fixup! feat: guard invoice totals", false},
		{"fix typo in billing invoice", false},
	} {
		root := t.TempDir()
		repo := zfRepo{t, root}
		first := repo.commit("", "initial import", map[string]string{rel: base})
		sha := repo.commit(first, c.subject, map[string]string{rel: guarded})
		putFiles(t, root, map[string]string{rel: base}) // the work tree, the guard taken out
		if _, err := os.Stat(filepath.Join(root, ".rashomon")); err == nil {
			t.Fatal("premise: a sidecar directory is there")
		}
		h, ok := fenceHit(root, newRailChange(rel, []byte(guarded), []byte(base)))
		msg, rec := joinClauses([]railHit{h})
		if ok != c.fires {
			t.Fatalf("%q: fired %v, want %v: %q", c.subject, ok, c.fires, msg)
		}
		if !c.fires {
			continue
		}
		if h.rule() != "guardrail-chesterton-fence" || !strings.Contains(msg, sha[:12]) || !strings.Contains(msg, c.subject) {
			t.Errorf("the agent was given %s, %q; want the rule, commit %s and its subject", h.rule(), msg, sha[:12])
		}
		if !strings.Contains(rec, "git-"+sha[:12]) || strings.Contains(rec, "invoice") {
			t.Errorf("the v4 record is %q; want the commit and neither the path nor the subject", rec)
		}
	}
}

// TestZeroFlag_SiblingParityReadsThePeersWithNoIndex: with no graph.jsonl the
// handlers beside the changed file are its peers. The threshold is the
// index's own (every one of at least eight), so eight that filter by tenant
// hold a ninth to it.
func TestZeroFlag_SiblingParityReadsThePeersWithNoIndex(t *testing.T) {
	handler := func(name, where string) string {
		return "package api\n\nfunc " + name + "(w http.ResponseWriter, r *http.Request) {\n" +
			"\trespond(w, list(r.Context(), \"items\"" + where + "))\n}\n"
	}
	const scoped = `, "tenant_id = ?", tenantOf(r)`
	root := t.TempDir()
	files := map[string]string{"api/README.md": "func notes, no handler\n", "api/helpers.go": "package api\n\nfunc trim(s string) string { return s }\n"}
	for i := 1; i <= 8; i++ {
		files["api/h"+strconv.Itoa(i)+".go"] = handler("H"+strconv.Itoa(i), scoped)
		files["api/h"+strconv.Itoa(i)+"_test.go"] = handler("TestH"+strconv.Itoa(i), "")
	}
	putFiles(t, root, files)
	landed := func(body string) []railHit {
		putFiles(t, root, map[string]string{"api/h9.go": body})
		return domainHits(root, newRailChange("api/h9.go", nil, []byte(body)))
	}
	if hits := landed(handler("H9", "")); len(hits) != 1 || hits[0].kind != "sibling-parity" || !strings.Contains(hits[0].clauses[0], "all 8 sibling handlers") {
		t.Fatalf("with no index the agent was given %+v", hits)
	}
	if hits := landed(handler("H9", scoped)); len(hits) != 0 {
		t.Errorf("a handler that filters as its peers do was told %+v", hits)
	}
	// An index that is there decides, whatever it holds.
	putFiles(t, root, map[string]string{graph.GraphFile: ""})
	if hits := landed(handler("H9", "")); len(hits) != 0 {
		t.Errorf("beside an index the peers were read: %+v", hits)
	}
}

// TestZeroFlag_TestSkipRedirectNeedsNoConfig: in a store with no config.json a
// skip put into a test file is told once the other checks pass it, for an Edit
// from the call alone and for a Write against the last commit.
func TestZeroFlag_TestSkipRedirectNeedsNoConfig(t *testing.T) {
	const (
		body    = "package foo\n\nfunc TestFoo(t *testing.T) {\n\tcheck(t, Foo())\n}\n"
		skip    = "\tt.Skip(\"flaky\")\n"
		call    = "\tcheck(t, Foo())\n"
		skipped = "package foo\n\nfunc TestFoo(t *testing.T) {\n" + skip + call + "}\n"
	)
	st, p := zfPost(t)
	if _, err := os.Stat(filepath.Join(st.Root(), "config.json")); err == nil {
		t.Fatal("premise: the store has a config.json")
	}
	root := t.TempDir()
	repo := zfRepo{t, root}
	before := map[string]string{"foo_test.go": body, "old_test.go": skipped, "foo.go": body}
	repo.commit("", "initial import", before)
	rules := func(tool, rel string, input map[string]any) string {
		t.Helper()
		input["file_path"] = filepath.Join(root, rel)
		in, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		// The file as the call leaves it.
		text, _ := input["content"].(string)
		if tool == "Edit" {
			text = strings.Replace(before[rel], input["old_string"].(string), input["new_string"].(string), 1)
		}
		putFiles(t, root, map[string]string{rel: text})
		r := newRail(st, p, hook.SteerEnv{}, hook.CallFacts{Seq: 1, Tool: tool, Cwd: root, Input: in}, root)
		defer r.close()
		r.edit()
		var kinds []string
		for _, h := range r.hits {
			if !h.owed {
				t.Errorf("%s of %s: %s is not owed", tool, rel, h.kind)
			}
			kinds = append(kinds, h.rule()+": "+h.clauses[0])
		}
		return strings.Join(kinds, "\n")
	}
	for _, c := range []struct {
		what, tool, rel string
		input           map[string]any
		fires           bool
	}{
		{"an edit that adds a skip", "Edit", "foo_test.go", map[string]any{"old_string": call, "new_string": skip + call}, true},
		{"an edit that adds none", "Edit", "foo_test.go", map[string]any{"old_string": call, "new_string": "\tcheck(t, Foo(1))\n"}, false},
		{"an edit that keeps the one it had", "Edit", "old_test.go", map[string]any{"old_string": skip + call, "new_string": skip + "\tcheck(t, Foo(1))\n"}, false},
		{"an edit of a file that is no test", "Edit", "foo.go", map[string]any{"old_string": call, "new_string": skip + call}, false},
		{"a write that adds a skip", "Write", "foo_test.go", map[string]any{"content": skipped}, true},
		{"a write of a new file with a skip", "Write", "new_test.go", map[string]any{"content": skipped}, true},
		{"a write that keeps the committed skip", "Write", "old_test.go", map[string]any{"content": skipped + "\n// more\n"}, false},
		{"a platform-guarded skip", "Edit", "foo_test.go", map[string]any{"old_string": call, "new_string": "\tif runtime.GOOS == \"windows\" {\n" + skip + "\t}\n" + call}, false},
	} {
		got := rules(c.tool, c.rel, c.input)
		if fired := strings.HasPrefix(got, "guardrail-test-skip-added: "); fired != c.fires || (fired && !strings.Contains(got, "test skip or focus-only marker added")) {
			t.Errorf("%s: got %q, fires %v", c.what, got, c.fires)
		}
	}
}
