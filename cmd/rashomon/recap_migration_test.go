package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/shape"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

func initGitBase(t *testing.T, root string, files map[string]string) {
	t.Helper()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	for rel, body := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("add", "-A")
	run("commit", "-q", "-m", "base")
}

func TestPartialMigrationNoteBaseVsHead(t *testing.T) {
	root := t.TempDir()
	initGitBase(t, root, map[string]string{
		"pkg/a.txt": "oldClient.Do(1)\noldClient.Do(2)\noldClient.Do(3)\noldClient.Do(4)\n",
	})
	// Migrate 2 refs from oldClient -> newClient, leaving 2 refs to oldClient behind.
	if err := os.WriteFile(filepath.Join(root, "pkg", "a.txt"),
		[]byte("newClient.Do(1)\nnewClient.Do(2)\noldClient.Do(3)\noldClient.Do(4)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	msg, ok := partialMigrationNote(root, []string{"pkg/a.txt"}, true)
	if !ok || !strings.Contains(msg, "oldClient -> newClient") || !strings.Contains(msg, "2 remaining") {
		t.Fatalf("expected partial migration advisory, got ok=%v msg=%q", ok, msg)
	}
	redacted, ok := partialMigrationNote(root, []string{"pkg/a.txt"}, false)
	if !ok || strings.Contains(redacted, "oldClient") {
		t.Fatalf("expected v4 redacted advisory, got ok=%v msg=%q", ok, redacted)
	}
}

func TestPartialMigrationNoteSilentWhenCompleteOrNoDiff(t *testing.T) {
	root := t.TempDir()
	initGitBase(t, root, map[string]string{
		"pkg/a.txt": "oldClient.Do(1)\noldClient.Do(2)\n",
		"pkg/b.txt": "ioutil.ReadFile(x)\nos.Stat(y)\nos.Getenv(z)\n",
	})
	// No diff on pkg/b.txt must stay completely silent.
	if msg, ok := partialMigrationNote(root, []string{"pkg/b.txt"}, true); ok {
		t.Fatalf("expected silence with no base-vs-head diff, got %q", msg)
	}
	// Complete move on pkg/a.txt must stay completely silent.
	if err := os.WriteFile(filepath.Join(root, "pkg", "a.txt"),
		[]byte("newClient.Do(1)\nnewClient.Do(2)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if msg, ok := partialMigrationNote(root, []string{"pkg/a.txt"}, true); ok {
		t.Fatalf("expected silence when migration complete, got %q", msg)
	}
}

func TestSessionEditedRelsResolvesSymlinkedCWD(t *testing.T) {
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.MkdirAll(filepath.Join(realDir, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(base, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatal(err)
	}
	rawFile := filepath.Join(linkDir, "pkg", "a.go")
	decl := store.Declaration{
		Seq:      1,
		ToolName: "Edit",
		Shape:    shape.Shape{VerbClass: shape.VerbWrite},
	}
	decl.CWD = &linkDir
	decl.FilePath = &rawFile
	decl.Project = &resolvedRoot
	run := &store.Run{Declarations: []store.Declaration{decl}}
	rels := sessionEditedRels(run, resolvedRoot)
	if len(rels) != 1 || rels[0] != "pkg/a.go" {
		t.Fatalf("expected [pkg/a.go], got %v", rels)
	}
}
