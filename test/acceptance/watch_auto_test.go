package acceptance

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestAgentHooks_BareWatchAnswersTheAgentsHere: bare `rashomon watch` installs
// for Claude Code and then for the other agents found here; --show, --full and
// --agent claude write for none of them, and nor does an agent's session, also
// where Claude Code's entries are in place and watch has nothing to ask. Break:
// take --agent claude for no flag, or leave the refusal to the question.
func TestAgentHooks_BareWatchAnswersTheAgentsHere(t *testing.T) {
	e := newEnv(t)
	cursor := filepath.Join(e.fakeHome, ".cursor")
	if err := os.MkdirAll(cursor, 0o700); err != nil {
		t.Fatal(err)
	}
	none := tree(t, e.fakeHome)
	unwritten := func(what string) {
		t.Helper()
		if now := tree(t, e.fakeHome); !reflect.DeepEqual(now, none) {
			t.Errorf("%s wrote for another agent: %v", what, keys(now))
		}
	}
	for _, c := range []struct {
		env  []string
		args []string
	}{
		{nil, []string{"watch", "--show"}},
		{nil, []string{"watch", "--full"}},
		{nil, []string{"watch", "--agent", "claude", "--yes"}},
		{[]string{"CLAUDECODE=1"}, []string{"watch"}},
		{nil, []string{"watch", "--show"}},
		{nil, []string{"watch", "--full"}},
	} {
		if res := e.run("", c.env, c.args...); res.exitCode != 0 {
			t.Fatalf("%v %v: exit %d\n%s%s", c.env, c.args, res.exitCode, res.stdout, res.stderr)
		}
		unwritten(strings.Join(append(c.env, c.args...), " "))
	}

	res := e.watch()
	if res.exitCode != 0 || !strings.HasPrefix(res.stdout, "rashomon: already watching (install "+e.installID()+")") ||
		!strings.Contains(res.stdout, "rashomon: answering Cursor (install "+e.installID()+") via "+filepath.Join(cursor, "hooks.json")) {
		t.Fatalf("bare watch: exit %d\n%s%s", res.exitCode, res.stdout, res.stderr)
	}
	for _, f := range []string{"hooks.json", "mcp.json"} {
		if !fileExists(filepath.Join(cursor, f)) {
			t.Errorf("bare watch wrote no %s", f)
		}
	}
	if again := e.watch(); strings.Contains(again.stdout, "Cursor") {
		t.Errorf("a repeated watch names an agent it changed nothing for:\n%s", again.stdout)
	}
}
