package install

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestPluginActiveForClaude_IsTrueOnlyWhereThePluginRecordsEveryCall: a
// settings entry stops recording on true, so everything short of an enabled
// plugin that runs our command on every call of every event asked about is
// false. Break: read Declared for the whole entry, and a plugin narrowed to
// Bash silences the settings entry on every Edit; or answer true on a file
// that did not read, and nothing records.
func TestPluginActiveForClaude_IsTrueOnlyWhereThePluginRecordsEveryCall(t *testing.T) {
	shipped := string(readShippedHooks(t))
	narrowed := strings.Replace(shipped, `"matcher": "*"`, `"matcher": "Bash"`, 1) // PreToolUse is first
	if narrowed == shipped {
		t.Fatal("premise: the shipped hooks.json has no matcher to narrow")
	}
	post := []string{EventPostToolUse, EventPostToolUseFailure}
	for _, tc := range []struct {
		name, hooks, enabled string
		events               []string
		want                 bool
	}{
		{"enabled, one event", shipped, `{"rashomon@dev": true, "rashomon@official": false}`, []string{EventPreToolUse}, true},
		{"enabled, both post events", shipped, `{"rashomon@dev": true, "rashomon@official": false}`, post, true},
		{"disabled", shipped, `{"rashomon@dev": false, "rashomon@official": false}`, []string{EventPreToolUse}, false},
		{"another install enabled", `{"hooks": {}}`, `{"rashomon@dev": true, "rashomon@official": true}`, []string{EventPreToolUse}, true},
		{"narrowed on the event", narrowed, `{"rashomon@dev": true, "rashomon@official": false}`, []string{EventPreToolUse}, false},
		{"narrowed on another", narrowed, `{"rashomon@dev": true, "rashomon@official": false}`, post, true},
		{"an event it does not declare", shipped, `{"rashomon@dev": true, "rashomon@official": false}`, []string{"InstructionsLoaded"}, false},
		{"no event", shipped, `{"rashomon@dev": true, "rashomon@official": false}`, nil, false},
		{"hooks that do not parse", `{"hooks":`, `{"rashomon@dev": true, "rashomon@official": false}`, []string{EventPreToolUse}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loc := twoPluginsWith(t, []byte(tc.hooks))
			enablePlugins(t, loc.User, tc.enabled)
			if got := PluginActiveForClaude(loc, tc.events...); got != tc.want {
				t.Errorf("PluginActiveForClaude(%v) = %v, want %v", tc.events, got, tc.want)
			}
		})
	}

	t.Run("settings that do not parse", func(t *testing.T) {
		loc := twoPlugins(t)
		writeTestFile(t, loc.User, []byte(`{"enabledPlugins":`))
		if PluginActiveForClaude(loc, EventPreToolUse) {
			t.Error("true over a settings file that does not read")
		}
	})
	t.Run("no plugin installed", func(t *testing.T) {
		loc := twoPlugins(t)
		enablePlugins(t, loc.User, `{"rashomon@dev": true}`)
		if err := os.Remove(filepath.Join(filepath.Dir(loc.User), "plugins", "installed_plugins.json")); err != nil {
			t.Fatal(err)
		}
		if PluginActiveForClaude(loc, EventPreToolUse) {
			t.Error("true with no plugin on the machine")
		}
	})
}

// TestPluginLauncher_RunsTheBinaryOfThisMachine: the launcher finds the
// recorder beside it however it is called, by an absolute path with a space,
// a relative one or its bare name, hands on the arguments and stdin, and
// exits 0 with one line where there is no recorder. Break: cut the directory
// off $0 without the bare-name case, and `sh rashomon` looks for
// rashomon/rashomon-<os>-<arch>.
func TestPluginLauncher_RunsTheBinaryOfThisMachine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the launcher is a POSIX shell script")
	}
	dir := filepath.Join(t.TempDir(), "a plugin", pluginBinDir)
	launcher := filepath.Join(dir, "rashomon")
	writeTestFile(t, launcher, []byte(PluginLauncher))
	run := func(args ...string) (string, string) {
		t.Helper()
		cmd := exec.Command("/bin/sh", args...)
		cmd.Dir, cmd.Stdin = dir, strings.NewReader("payload")
		var out, errOut strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &errOut
		if err := cmd.Run(); err != nil {
			t.Fatalf("%v: %v (stderr %q)", args, err, errOut.String())
		}
		return out.String(), errOut.String()
	}
	if out, errOut := run(launcher, "hook"); out != "" || strings.Count(errOut, "\n") != 1 || !strings.Contains(errOut, runtime.GOOS+"-"+runtime.GOARCH) {
		t.Errorf("with no recorder: stdout %q, stderr %q; want nothing and one line naming %s-%s", out, errOut, runtime.GOOS, runtime.GOARCH)
	}
	// Written with no executable bit, as an archive install may leave it.
	writeTestFile(t, filepath.Join(dir, "rashomon-"+runtime.GOOS+"-"+runtime.GOARCH), []byte("#!/bin/sh\nprintf '%s|' \"$@\"\ncat\n"))
	for _, path := range []string{launcher, "./rashomon", "../bin/rashomon", "rashomon"} {
		if out, errOut := run(path, "hook", "two words"); out != "hook|two words|payload" || errOut != "" {
			t.Errorf("run as %q: stdout %q, stderr %q; want the arguments and stdin handed on", path, out, errOut)
		}
	}
	// The words of the script that start a process on the two systems it is
	// built for: one uname. The others stand in the fallback of a third.
	if n := strings.Count(PluginLauncher, "$("); n != 2 || strings.Contains(PluginLauncher, "dirname") {
		t.Errorf("the launcher holds %d command substitutions, want uname -sm and the fallback's", n)
	}
}
