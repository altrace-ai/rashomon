package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/disclose"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/selfguard"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// upgradeClobbered is what the fixture's bin/rashomon holds: a recorder a
// person copied over the launcher.
const upgradeClobbered = "a recorder copied over the launcher"

// upgradeHome is agentsHome with no agent's variable set, a configuration
// directory of its own that holds one installed rashomon plugin from an older
// release, with a pgraph binary and no bin/pgraph to launch it, and a working
// directory with no settings of its own. It returns the home and the plugin's
// directory.
func upgradeHome(t *testing.T) (home, plugin string) {
	t.Helper()
	home = agentsHome(t)
	for _, s := range selfguard.Signals() {
		t.Setenv(s, "")
	}
	config := filepath.Join(home, "claude")
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	plugin = filepath.Join(config, "plugins", "cache", "altrace", "rashomon", "1.9.0")
	putFiles(t, plugin, map[string]string{
		".claude-plugin/plugin.json": "{\"name\": \"rashomon\", \"version\": \"1.9.0\", \"description\": \"an older description\", \"defaultEnabled\": false}\n",
		"hooks/hooks.json":           "{\"hooks\": {}}\n",
		"bin/rashomon":               upgradeClobbered,
		"bin/pgraph-" + runtime.GOOS + "-" + runtime.GOARCH: "pgraph",
	})
	doc, err := json.Marshal(map[string]any{"version": 2, "plugins": map[string]any{
		"rashomon@altrace": []any{map[string]any{"scope": "user", "installPath": plugin}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	putFiles(t, config, map[string]string{"plugins/installed_plugins.json": string(doc)})
	t.Chdir(t.TempDir())
	return home, plugin
}

// upgradeProgram is the program an upgrade installs in these tests, as
// aProgram is an install's: Executable refuses a test binary.
func upgradeProgram(t *testing.T) func() (string, error) {
	t.Helper()
	dir := t.TempDir()
	putFiles(t, dir, map[string]string{"rashomon": "this build's recorder"})
	return func() (string, error) { return filepath.Join(dir, "rashomon"), nil }
}

// upgradeHolds is the bytes of a file of the plugin, or "" with whether it is
// there.
func upgradeHolds(t *testing.T, plugin, rel string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(plugin, filepath.FromSlash(rel)))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b), true
}

// upgradeUntouched fails the test unless the plugin is the fixture's still:
// the launcher clobbered, no recorder for this platform, no launcher for
// pgraph, and no settings file or store made beside it.
func upgradeUntouched(t *testing.T, home, plugin string) {
	t.Helper()
	if got, _ := upgradeHolds(t, plugin, "bin/rashomon"); got != upgradeClobbered {
		t.Errorf("bin/rashomon holds %q after a refusal", got)
	}
	if _, ok := upgradeHolds(t, plugin, "bin/rashomon-"+runtime.GOOS+"-"+runtime.GOARCH); ok {
		t.Error("a refused upgrade wrote a recorder")
	}
	if _, ok := upgradeHolds(t, plugin, "bin/"+install.PluginPgraphName); ok {
		t.Error("a refused upgrade wrote pgraph's launcher")
	}
	if got, _ := upgradeHolds(t, plugin, "hooks/hooks.json"); got != "{\"hooks\": {}}\n" {
		t.Errorf("hooks.json holds %q after a refusal", got)
	}
	upgradeWroteNoSettings(t, home)
}

// upgradeWroteNoSettings fails the test where a settings.json or a store is
// there: the upgrade is no watch, and writes neither.
func upgradeWroteNoSettings(t *testing.T, home string) {
	t.Helper()
	for _, p := range []string{filepath.Join(home, "claude", "settings.json"), filepath.Join(home, ".claude"), filepath.Join(home, "store")} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the upgrade left %s (%v); it writes no settings and no consent", p, err)
		}
	}
}

// TestUpgradePlugin_ReplacesThisPlatformsRecorderAndSaysSo (contract C6
// section 2.2 item 4): watch --upgrade-plugin puts the program it is given at
// bin/rashomon-<os>-<arch> of the installed plugin, puts the shell launcher
// back at bin/rashomon, writes pgraph's launcher at bin/pgraph, which the
// older copy had none of and this build's hooks.json names, brings hooks.json
// and the manifest's description to this build's, leaves pgraph's binary and
// the manifest's other keys, prints one line that names the plugin, the
// recorder and the launcher, and writes no settings.json and no consent
// record. Break: write the program at bin/rashomon, and every other
// platform's copy of the plugin stops running.
func TestUpgradePlugin_ReplacesThisPlatformsRecorderAndSaysSo(t *testing.T) {
	home, plugin := upgradeHome(t)
	var out bytes.Buffer
	if err := upgradePlugin(nil, upgradeProgram(t), &out); err != nil {
		t.Fatal(err)
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	recorder, launcher := filepath.Join(plugin, "bin", "rashomon-"+platform), filepath.Join(plugin, "bin", "rashomon")
	if want := "rashomon: upgraded plugin rashomon@altrace (" + recorder + ") and synced launcher " + launcher + "\n"; out.String() != want {
		t.Errorf("printed %q; want %q", out.String(), want)
	}
	for rel, want := range map[string]string{
		"bin/rashomon":                    install.PluginLauncher,
		"bin/" + install.PluginPgraphName: install.PluginPgraphLauncher,
		"bin/rashomon-" + platform:        "this build's recorder",
		"bin/pgraph-" + platform:          "pgraph",
		"hooks/hooks.json":                install.PluginHooksJSON,
	} {
		if got, _ := upgradeHolds(t, plugin, rel); got != want {
			t.Errorf("%s holds %d bytes that are not the %d wanted", rel, len(got), len(want))
		}
	}
	for _, p := range []string{recorder, launcher, filepath.Join(plugin, "bin", install.PluginPgraphName)} {
		if info, err := os.Stat(p); err != nil || info.Mode().Perm()&0o100 == 0 {
			t.Errorf("%s is not executable (%v)", p, err)
		}
	}
	version := "1.9.0"
	if v := buildVersion(); v != "" && v != "dev" {
		version = v
	}
	raw, _ := upgradeHolds(t, plugin, ".claude-plugin/plugin.json")
	var manifest map[string]any
	if err := json.Unmarshal([]byte(raw), &manifest); err != nil {
		t.Fatalf("the manifest after the upgrade: %v\n%s", err, raw)
	}
	if manifest["name"] != "rashomon" || manifest["version"] != version || manifest["description"] != disclose.PluginDescription || manifest["defaultEnabled"] != false {
		t.Errorf("the manifest after the upgrade is\n%s\nwant rashomon at %s with this build's description, defaultEnabled kept false", raw, version)
	}
	upgradeWroteNoSettings(t, home)
}

// TestUpgradePlugin_ReplacesSiblingPgraphBinaryWhenPresent: a pgraph binary
// beside the program takes the place of the plugin's for this platform, with
// the recorder, and is said. Where there is none, or what is there is a script,
// a directory or empty, the recorder is replaced and the plugin's pgraph stays.
// Break: install the script, and the plugin's launcher starts itself for ever.
func TestUpgradePlugin_ReplacesSiblingPgraphBinaryWhenPresent(t *testing.T) {
	const fresh = "\x7fELF this build's pgraph"
	name := install.PluginPgraphName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	for label, c := range map[string]struct {
		files map[string]string
		want  string
	}{
		"a binary":    {map[string]string{name: fresh}, fresh},
		"none":        {nil, "pgraph"},
		"a script":    {map[string]string{name: install.PluginPgraphLauncher}, "pgraph"},
		"an empty":    {map[string]string{name: ""}, "pgraph"},
		"a directory": {map[string]string{name + "/inside": fresh}, "pgraph"},
	} {
		t.Run(label, func(t *testing.T) {
			_, plugin := upgradeHome(t)
			exe := upgradeProgram(t)
			program, err := exe()
			if err != nil {
				t.Fatal(err)
			}
			putFiles(t, filepath.Dir(program), c.files)
			var out bytes.Buffer
			if err := upgradePlugin(nil, exe, &out); err != nil {
				t.Fatal(err)
			}
			binary := filepath.Join(plugin, "bin", "pgraph-"+platform)
			for rel, want := range map[string]string{
				"bin/rashomon-" + platform:        "this build's recorder",
				"bin/pgraph-" + platform:          c.want,
				"bin/" + install.PluginPgraphName: install.PluginPgraphLauncher,
			} {
				if got, _ := upgradeHolds(t, plugin, rel); got != want {
					t.Errorf("%s holds %q, want %q", rel, got, want)
				}
			}
			replaced := c.want == fresh
			if said := strings.Contains(out.String(), "rashomon: upgraded its pgraph ("+binary+")\n"); said != replaced {
				t.Errorf("printed %q; want pgraph named: %v", out.String(), replaced)
			}
			if info, err := os.Stat(binary); replaced && (err != nil || info.Mode().Perm()&0o100 == 0) {
				t.Errorf("%s is not executable (%v)", binary, err)
			}
		})
	}
}

// TestUpgradePlugin_TakesTheFlagAlone: with any other argument the flag is
// refused by name before anything is read or written, whichever comes first,
// and through main as through cmdWatchAgents: it is no watch, so a --yes or an
// --agent beside it is a mistake, not an answer.
func TestUpgradePlugin_TakesTheFlagAlone(t *testing.T) {
	home, plugin := upgradeHome(t)
	const refusal = "watch --upgrade-plugin takes no other arguments"
	for _, args := range [][]string{
		{"--upgrade-plugin", "--yes"}, {"--yes", "--upgrade-plugin"}, {"--upgrade-plugin", "--index"},
		{"--upgrade-plugin", "--agent", "cursor"}, {"--show", "--upgrade-plugin", "--full"}, {"--upgrade-plugin", "now"},
	} {
		var out bytes.Buffer
		if err := cmdWatchAgents(args, &out); err == nil || err.Error() != refusal || out.Len() != 0 {
			t.Errorf("watch %v gave %v and printed %q; want %q and nothing", args, err, out.String(), refusal)
		}
		upgradeUntouched(t, home, plugin)
	}
	stdout, stderr, code := said(t, "watch", "--upgrade-plugin", "--full")
	if code == exitOK || !strings.Contains(stderr, refusal) || stdout != "" {
		t.Errorf("rashomon watch --upgrade-plugin --full: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	upgradeUntouched(t, home, plugin)
}

// TestUpgradePlugin_AnAgentSessionIsRefused: under any agent's variable the
// upgrade is refused before the plugin is looked for, with the refusal watch
// gives, naming the command for the person to run and no way round it.
func TestUpgradePlugin_AnAgentSessionIsRefused(t *testing.T) {
	for _, signal := range selfguard.Signals() {
		t.Run(signal, func(t *testing.T) {
			home, plugin := upgradeHome(t)
			t.Setenv(signal, "1")
			var out bytes.Buffer
			err := upgradePlugin(nil, upgradeProgram(t), &out)
			if err == nil || out.Len() != 0 {
				t.Fatalf("under %s the upgrade gave %v and printed %q", signal, err, out.String())
			}
			for _, want := range []string{"upgrading the installed plugin replaces its recorder binary, so only you can run it",
				"`rashomon watch --upgrade-plugin`", "Nothing was written.", signal + " is set here"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal under %s does not say %q: %v", signal, want, err)
				}
			}
			if strings.Contains(err.Error(), "--yes") {
				t.Errorf("the refusal names --yes: %v", err)
			}
			upgradeUntouched(t, home, plugin)
		})
	}
}

// upgradeStore is a store of its own that RASHOMON_HOME names, outside the
// home upgradeWroteNoSettings looks in, so a call can be recorded in it as a
// hook records an agent's.
func upgradeStore(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("RASHOMON_HOME", root)
	if _, err := store.Open(root); err != nil {
		t.Fatal(err)
	}
	return root
}

// TestUpgradePlugin_ARecentCallIsRefused (SG-2, Technical spec 7.2.4): with no
// agent's variable set, a call that ran rashomon seconds ago has the upgrade
// refuse in the words of its first refusal, through upgradePlugin and through
// main, print nothing, and leave the plugin and the store byte for byte as
// they were. Break: take refuseRecent out of upgradePlugin, and an agent that
// cleared its variables replaces the program every hook of the plugin runs.
func TestUpgradePlugin_ARecentCallIsRefused(t *testing.T) {
	home, plugin := upgradeHome(t)
	root := upgradeStore(t)
	declareRashomon(t, root, time.Now())
	before := treeState(t, plugin, root)
	want := "upgrading the installed plugin replaces its recorder binary" + recentRefusal("watch --upgrade-plugin", "written")
	var out bytes.Buffer
	if err := upgradePlugin(nil, upgradeProgram(t), &out); err == nil || !strings.Contains(err.Error(), want) || out.Len() != 0 {
		t.Errorf("after a recent call the upgrade gave %v and printed %q; want %q and nothing", err, out.String(), want)
	}
	stdout, stderr, code := said(t, "watch", "--upgrade-plugin")
	if code != exitFail || stdout != "" || !strings.Contains(stderr, want) {
		t.Errorf("rashomon watch --upgrade-plugin after a recent call: exit %d, stdout %q, stderr %q; want %q", code, stdout, stderr, want)
	}
	if after := treeState(t, plugin, root); after != before {
		t.Errorf("a refused upgrade changed the plugin or the store:\n%s\nwas:\n%s", after, before)
	}
	upgradeUntouched(t, home, plugin)
}

// TestUpgradePlugin_AnOldCallLeavesThePersonsUpgrade: the same call, a minute
// past selfguard.RecentWindow, refuses nothing: the upgrade runs for the
// person, says so, and leaves the store as it was.
func TestUpgradePlugin_AnOldCallLeavesThePersonsUpgrade(t *testing.T) {
	home, plugin := upgradeHome(t)
	root := upgradeStore(t)
	declareRashomon(t, root, time.Now().Add(-selfguard.RecentWindow-time.Minute))
	before := treeState(t, root)
	var out bytes.Buffer
	if err := upgradePlugin(nil, upgradeProgram(t), &out); err != nil {
		t.Fatalf("after a call older than the window the upgrade gave %v", err)
	}
	platform := runtime.GOOS + "-" + runtime.GOARCH
	recorder, launcher := filepath.Join(plugin, "bin", "rashomon-"+platform), filepath.Join(plugin, "bin", "rashomon")
	if want := "rashomon: upgraded plugin rashomon@altrace (" + recorder + ") and synced launcher " + launcher + "\n"; out.String() != want {
		t.Errorf("printed %q; want %q", out.String(), want)
	}
	for rel, want := range map[string]string{
		"bin/rashomon":                    install.PluginLauncher,
		"bin/" + install.PluginPgraphName: install.PluginPgraphLauncher,
		"bin/rashomon-" + platform:        "this build's recorder",
	} {
		if got, _ := upgradeHolds(t, plugin, rel); got != want {
			t.Errorf("%s holds %d bytes that are not the %d wanted", rel, len(got), len(want))
		}
	}
	if after := treeState(t, root); after != before {
		t.Errorf("the upgrade changed the store:\n%s\nwas:\n%s", after, before)
	}
	upgradeWroteNoSettings(t, home)
}

// TestUpgradePlugin_SaysWhatItCouldNotDo: with no plugin installed the upgrade
// says so and names the file it looked in; a program that cannot be named is
// that error. Neither writes.
func TestUpgradePlugin_SaysWhatItCouldNotDo(t *testing.T) {
	home, plugin := upgradeHome(t)
	var out bytes.Buffer
	gone := errors.New("no program to install")
	if err := upgradePlugin(nil, func() (string, error) { return "", gone }, &out); !errors.Is(err, gone) || out.Len() != 0 {
		t.Errorf("with no program the upgrade gave %v and printed %q", err, out.String())
	}
	upgradeUntouched(t, home, plugin)

	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "claude-with-no-plugins"))
	err := upgradePlugin(nil, upgradeProgram(t), &out)
	if err == nil || !strings.Contains(err.Error(), "no installed rashomon plugin was found in installed_plugins.json") || out.Len() != 0 {
		t.Errorf("with no plugin installed the upgrade gave %v and printed %q", err, out.String())
	}
	upgradeUntouched(t, home, plugin)
}
