package install

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/settings"
)

// shippedLauncher is the launcher this repository ships in its plugin, read
// from the source tree as shippedHooks is.
const shippedLauncher = "../../plugin/bin/rashomon"

// shippedPgraphLauncher is pgraph's launcher beside it, read the same way.
const shippedPgraphLauncher = "../../plugin/bin/pgraph"

// upgradeManifest is an installed plugin's manifest from an older release,
// with a nested value and a key an upgrade does not set, in the shipped
// manifest's order and indent.
const upgradeManifest = `{
  "name": "rashomon",
  "version": "1.9.0",
  "description": "an older description",
  "author": {
    "name": "Altrace"
  },
  "homepage": "https://example.invalid/rashomon",
  "defaultEnabled": false
}
`

// upgradeFixture is one installed rashomon plugin in a configuration
// directory of its own, as an older release left it and a person's mistake
// worsened it: a recorder was copied over the launcher. It holds the recorder
// of the platform the tests upgrade (darwin-arm64), another platform's, and a
// pgraph binary with no bin/pgraph to launch it, as a copy from before that
// launcher shipped has none. It returns the settings layers and the plugin's
// root.
func upgradeFixture(t *testing.T) (settings.Locations, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	root := filepath.Join(dir, "plugins", "cache", "altrace", "rashomon", "1.9.0")
	for path, body := range map[string]string{
		filepath.Join(root, ".claude-plugin", "plugin.json"):       upgradeManifest,
		filepath.Join(root, "hooks", "hooks.json"):                 "{\"hooks\": {}}\n",
		filepath.Join(root, pluginBinDir, "rashomon"):              "\x7fELF a recorder copied over the launcher",
		filepath.Join(root, pluginBinDir, "rashomon-darwin-arm64"): "the old recorder",
		filepath.Join(root, pluginBinDir, "rashomon-linux-amd64"):  "another platform's recorder",
		filepath.Join(root, pluginBinDir, "pgraph-darwin-arm64"):   "pgraph",
	} {
		writeTestFile(t, path, []byte(body))
	}
	doc, err := json.Marshal(map[string]any{"version": 2, "plugins": map[string]any{
		"rashomon@altrace": []any{map[string]any{"scope": "user", "installPath": root}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "plugins", "installed_plugins.json"), doc)
	return settings.Locations{User: filepath.Join(dir, "settings.json")}, root
}

// upgradeRecorder writes a recorder to install, outside any plugin.
func upgradeRecorder(t *testing.T) string {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "rashomon")
	writeTestFile(t, exe, []byte("the new recorder"))
	return exe
}

// upgradeRead is the bytes of the file at the joined path.
func upgradeRead(t *testing.T, parts ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(parts...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// upgradeTree is every file under root with its bytes, by its path under
// root, and every link with its target: what a refusal must leave as it was.
func upgradeTree(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			tree[rel] = "-> " + target
			return err
		case info.Mode().IsRegular():
			tree[rel] = upgradeRead(t, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func upgradeSameTree(t *testing.T, what string, before, after map[string]string) {
	t.Helper()
	for path, body := range after {
		if was, ok := before[path]; !ok || was != body {
			t.Errorf("%s: %s is %q, and was %q (there before: %v)", what, path, body, was, ok)
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			t.Errorf("%s: %s is gone", what, path)
		}
	}
}

// TestPluginUpgrade_TheConstantsAreTheShippedFiles: the two launchers and the
// hooks.json an upgrade writes are the files the plugin ships, byte for byte,
// so an upgraded copy is the copy a fresh install of this build would be.
// Break: edit plugin/bin/rashomon, plugin/bin/pgraph or plugin/hooks/hooks.json
// and not the constant, and this fails.
func TestPluginUpgrade_TheConstantsAreTheShippedFiles(t *testing.T) {
	for path, constant := range map[string]string{
		shippedLauncher: PluginLauncher, shippedPgraphLauncher: PluginPgraphLauncher, shippedHooks: PluginHooksJSON,
	} {
		shipped, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("reading the shipped file: %v", err)
		}
		if string(shipped) != constant {
			t.Errorf("%s is not its constant, byte for byte (%d bytes shipped, %d in the constant)", path, len(shipped), len(constant))
		}
	}
	if !strings.HasPrefix(PluginLauncher, "#!/bin/sh\n") || !strings.Contains(PluginLauncher, `bin="$dir/rashomon-$os-$arch"`) {
		t.Error("the launcher constant is not the POSIX launcher that picks rashomon-<os>-<arch>")
	}
	if !strings.HasPrefix(PluginPgraphLauncher, "#!/bin/sh\n") || !strings.Contains(PluginPgraphLauncher, `bin="$dir/`+PluginPgraphName+`-$os-$arch"`) {
		t.Error("pgraph's launcher constant is not the POSIX launcher that picks pgraph-<os>-<arch>")
	}
	var doc pluginHooksDoc
	if err := json.Unmarshal([]byte(PluginHooksJSON), &doc); err != nil || len(doc.Hooks) == 0 {
		t.Errorf("the hooks constant does not parse as a plugin's hooks.json: %v", err)
	}
}

// TestPluginUpgrade_EveryCommandOfTheHooksIsALauncherItWrites: each command
// the hooks.json an upgrade writes names is bin/rashomon or bin/pgraph under
// the plugin's root, the two launchers the same upgrade writes, and pgraph's
// is the command at session start and on Stop. Break: give hooks.json an entry
// that runs a third file of bin and UpgradePlugin no row for it, and a copy
// upgraded from before that file shipped has an entry with nothing to run.
func TestPluginUpgrade_EveryCommandOfTheHooksIsALauncherItWrites(t *testing.T) {
	var doc pluginHooksDoc
	if err := json.Unmarshal([]byte(PluginHooksJSON), &doc); err != nil {
		t.Fatal(err)
	}
	bin := pluginRootVar + "/" + pluginBinDir + "/"
	recorder, pgraph := bin+PluginName, bin+PluginPgraphName
	events := map[string][]string{}
	for event, groups := range doc.Hooks {
		for _, raw := range groups {
			var g pluginGroup
			if err := json.Unmarshal(raw, &g); err != nil {
				t.Fatalf("%s: %v", event, err)
			}
			for _, h := range g.Hooks {
				if h.Command != recorder && h.Command != pgraph {
					t.Errorf("%s runs %q, which is no launcher an upgrade writes", event, h.Command)
				}
				events[h.Command] = append(events[h.Command], event)
			}
		}
	}
	slices.Sort(events[pgraph])
	if got := strings.Join(events[pgraph], " "); got != "SessionStart Stop" {
		t.Errorf("pgraph's launcher is the command on %q, want SessionStart and Stop", got)
	}
	if len(events[recorder]) == 0 {
		t.Error("no entry runs the recorder's launcher")
	}
}

// upgradeMade is the mode a file created with perm has under this process's
// umask, which is the mode an upgrade leaves on a file it writes with perm:
// 0o755 itself where the umask takes nothing from it.
func upgradeMade(t *testing.T, perm os.FileMode) os.FileMode {
	t.Helper()
	probe := filepath.Join(t.TempDir(), "probe")
	f, err := os.OpenFile(probe, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(probe)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// upgradePgraphBinaries is every pgraph-<os>-<arch> under root with its bytes,
// by its path under root: what an upgrade leaves as it was.
func upgradePgraphBinaries(t *testing.T, root string) map[string]string {
	t.Helper()
	held := map[string]string{}
	for path, body := range upgradeTree(t, root) {
		if strings.HasPrefix(filepath.Base(path), PluginPgraphName+"-") {
			held[path] = body
		}
	}
	return held
}

// TestPluginUpgrade_WritesPgraphsLauncherWhateverIsThere: the hooks.json an
// upgrade writes runs bin/pgraph at session start and on Stop, so the upgrade
// leaves that file the shipped POSIX launcher, made with 0o755 as bin/rashomon
// is: where a copy from before the launcher shipped has none, where a pgraph
// binary was copied over it, where it is a link out of the plugin (replaced,
// never written through), and where bin is not there at all. pgraph's
// binaries beside it, this platform's and another's, stay as they were.
// Break: take pgraph's row out of UpgradePlugin, and an upgraded older copy
// names in two entries a launcher that is not there.
func TestPluginUpgrade_WritesPgraphsLauncherWhateverIsThere(t *testing.T) {
	outside := filepath.Join(t.TempDir(), PluginPgraphName)
	writeTestFile(t, outside, []byte("outside the plugin"))
	made := upgradeMade(t, 0o755)
	if runtime.GOOS != "windows" && made&0o100 == 0 {
		t.Fatalf("a file made with 0o755 has mode %v here, so no launcher written could run", made)
	}
	// arranged is what a case does to the fixture's bin, and how many pgraph
	// binaries bin holds once it has.
	type arranged struct {
		arrange  func(t *testing.T, bin string)
		binaries int
	}
	cases := map[string]arranged{
		"none is there, as in a copy from before it shipped": {func(*testing.T, string) {}, 2},
		"a pgraph binary was copied over it": {func(t *testing.T, bin string) {
			writeTestFile(t, filepath.Join(bin, PluginPgraphName), []byte("\x7fELF a pgraph binary copied over the launcher"))
		}, 2},
		"bin is not there": {func(t *testing.T, bin string) {
			if err := os.RemoveAll(bin); err != nil {
				t.Fatal(err)
			}
		}, 0},
	}
	if runtime.GOOS != "windows" {
		cases["it is a link out of the plugin"] = arranged{func(t *testing.T, bin string) {
			if err := os.Symlink(outside, filepath.Join(bin, PluginPgraphName)); err != nil {
				t.Fatal(err)
			}
		}, 2}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			loc, root := upgradeFixture(t)
			bin := filepath.Join(root, pluginBinDir)
			writeTestFile(t, filepath.Join(bin, "pgraph-linux-amd64"), []byte("another platform's pgraph"))
			c.arrange(t, bin)
			before := upgradePgraphBinaries(t, root)
			if len(before) != c.binaries {
				t.Fatalf("the fixture holds %d pgraph binaries before the upgrade, want %d", len(before), c.binaries)
			}
			if _, err := UpgradePlugin(PluginUpgradeSpec{Locations: loc, Executable: upgradeRecorder(t), GOOS: "darwin", GOARCH: "arm64"}); err != nil {
				t.Fatal(err)
			}
			launcher := filepath.Join(bin, PluginPgraphName)
			info, err := os.Lstat(launcher)
			if err != nil {
				t.Fatal(err)
			}
			if !info.Mode().IsRegular() || info.Mode().Perm() != made {
				t.Errorf("bin/pgraph has mode %v, want a regular file with %v, what 0o755 makes here", info.Mode(), made)
			}
			if got := upgradeRead(t, launcher); got != PluginPgraphLauncher {
				t.Errorf("bin/pgraph holds %d bytes that are not the launcher's %d", len(got), len(PluginPgraphLauncher))
			}
			upgradeSameTree(t, "pgraph's binaries after the upgrade", before, upgradePgraphBinaries(t, root))
			if got := upgradeRead(t, outside); got != "outside the plugin" {
				t.Errorf("the file outside the plugin holds %q after the upgrade", got)
			}
		})
	}
}

// TestPluginUpgrade_ReplacesOneRecorderAndRestoresTheLauncher: an upgrade
// replaces the recorder of the platform named, executable, puts the shell
// launcher back at bin/rashomon though a recorder had been copied over it,
// writes pgraph's launcher at bin/pgraph, executable, where the older copy
// had none, leaves another platform's recorder and pgraph's binary as they
// were, writes this build's hooks.json, and sets the manifest's version and
// description while every other key keeps its value and its place. A second
// upgrade changes nothing, and no temporary file is left in the plugin.
func TestPluginUpgrade_ReplacesOneRecorderAndRestoresTheLauncher(t *testing.T) {
	loc, root := upgradeFixture(t)
	spec := PluginUpgradeSpec{Locations: loc, Executable: upgradeRecorder(t), Version: "2.0.0",
		Description: "what it records & never <stores>", GOOS: "darwin", GOARCH: "arm64"}
	res, err := UpgradePlugin(spec)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(root, pluginBinDir)
	if want := (PluginUpgradeResult{Key: "rashomon@altrace", Root: root, Launcher: filepath.Join(bin, "rashomon"),
		Recorder: filepath.Join(bin, "rashomon-darwin-arm64")}); *res != want {
		t.Errorf("the upgrade reports %+v, want %+v", *res, want)
	}
	const manifest = `{
  "name": "rashomon",
  "version": "2.0.0",
  "description": "what it records & never <stores>",
  "author": {
    "name": "Altrace"
  },
  "homepage": "https://example.invalid/rashomon",
  "defaultEnabled": false
}
`
	want := map[string]string{
		filepath.Join(pluginBinDir, "rashomon"):              PluginLauncher,
		filepath.Join(pluginBinDir, "pgraph"):                PluginPgraphLauncher,
		filepath.Join(pluginBinDir, "rashomon-darwin-arm64"): "the new recorder",
		filepath.Join(pluginBinDir, "rashomon-linux-amd64"):  "another platform's recorder",
		filepath.Join(pluginBinDir, "pgraph-darwin-arm64"):   "pgraph",
		filepath.Join("hooks", "hooks.json"):                 PluginHooksJSON,
		filepath.Join(".claude-plugin", "plugin.json"):       manifest,
	}
	upgradeSameTree(t, "after the upgrade", want, upgradeTree(t, root))
	for name, executable := range map[string]bool{
		filepath.Join(pluginBinDir, "rashomon"): true, filepath.Join(pluginBinDir, "pgraph"): true,
		filepath.Join(pluginBinDir, "rashomon-darwin-arm64"): true,
		filepath.Join("hooks", "hooks.json"):                 false, filepath.Join(".claude-plugin", "plugin.json"): false,
	} {
		info, err := os.Lstat(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); !info.Mode().IsRegular() || (perm&0o100 != 0) != executable || perm&0o600 != 0o600 || perm&0o022 != 0 {
			t.Errorf("%s has mode %v, want a regular file its owner reads and writes, executable: %v", name, info.Mode(), executable)
		}
	}
	if !strings.HasPrefix(upgradeRead(t, res.Launcher), "#!/bin/sh\n") {
		t.Error("bin/rashomon is not the shell launcher after the upgrade")
	}
	if _, err := UpgradePlugin(spec); err != nil {
		t.Fatalf("a second upgrade: %v", err)
	}
	upgradeSameTree(t, "after a second upgrade", want, upgradeTree(t, root))
}

// TestPluginUpgrade_AnUnreleasedBuildLeavesTheManifestsVersion: a build no
// release stamped (dev), or one that names no version, replaces the recorder
// and leaves the manifest's version; with no description given, that stays
// too, and the manifest is byte for byte the one that was there. With no
// platform named, the recorder replaced is this process's.
func TestPluginUpgrade_AnUnreleasedBuildLeavesTheManifestsVersion(t *testing.T) {
	for _, version := range []string{"dev", ""} {
		loc, root := upgradeFixture(t)
		res, err := UpgradePlugin(PluginUpgradeSpec{Locations: loc, Executable: upgradeRecorder(t), Version: version})
		if err != nil {
			t.Fatalf("version %q: %v", version, err)
		}
		if got := upgradeRead(t, root, ".claude-plugin", "plugin.json"); got != upgradeManifest {
			t.Errorf("version %q: the manifest is\n%s\nwant it as it was", version, got)
		}
		own := filepath.Join(root, pluginBinDir, "rashomon-"+runtime.GOOS+"-"+runtime.GOARCH)
		if res.Recorder != own || upgradeRead(t, own) != "the new recorder" {
			t.Errorf("version %q: the recorder replaced is %s, want this process's %s holding the new one", version, res.Recorder, own)
		}
	}
}

// TestPluginUpgrade_TheRunningRecorderMayBeTheOneReplaced: the binary to
// install is read whole before the first write, so an upgrade run by the
// plugin's own recorder leaves that file holding its bytes, executable, and
// no temporary beside it.
func TestPluginUpgrade_TheRunningRecorderMayBeTheOneReplaced(t *testing.T) {
	loc, root := upgradeFixture(t)
	own := filepath.Join(root, pluginBinDir, "rashomon-darwin-arm64")
	if _, err := UpgradePlugin(PluginUpgradeSpec{Locations: loc, Executable: own, GOOS: "darwin", GOARCH: "arm64"}); err != nil {
		t.Fatal(err)
	}
	if got := upgradeRead(t, own); got != "the old recorder" {
		t.Errorf("the recorder holds %q after it was installed over itself", got)
	}
	entries, err := os.ReadDir(filepath.Join(root, pluginBinDir))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Errorf("a temporary file is left in bin: %s", e.Name())
		}
	}
	if got := upgradeRead(t, root, pluginBinDir, "rashomon"); got != PluginLauncher {
		t.Error("the launcher was not put back")
	}
}

// TestPluginUpgrade_MakesAMissingBinAndHooks: a plugin copy with no bin and no
// hooks directory gets both, as real directories, with the two launchers, the
// recorder and hooks.json in them, and gets neither from an upgrade that is
// refused for its recorder: a refusal makes no directory.
func TestPluginUpgrade_MakesAMissingBinAndHooks(t *testing.T) {
	loc, root := upgradeFixture(t)
	for _, d := range []string{pluginBinDir, "hooks"} {
		if err := os.RemoveAll(filepath.Join(root, d)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := UpgradePlugin(PluginUpgradeSpec{Locations: loc, Executable: filepath.Join(root, "absent"), GOOS: "linux", GOARCH: "amd64"}); err == nil {
		t.Fatal("an upgrade whose recorder is not there was not refused")
	}
	for _, d := range []string{pluginBinDir, "hooks"} {
		if _, err := os.Lstat(filepath.Join(root, d)); !os.IsNotExist(err) {
			t.Errorf("a refused upgrade made %s (%v)", d, err)
		}
	}
	if _, err := UpgradePlugin(PluginUpgradeSpec{Locations: loc, Executable: upgradeRecorder(t), GOOS: "linux", GOARCH: "amd64"}); err != nil {
		t.Fatal(err)
	}
	upgradeSameTree(t, "after the upgrade", map[string]string{
		filepath.Join(pluginBinDir, "rashomon"):             PluginLauncher,
		filepath.Join(pluginBinDir, "pgraph"):               PluginPgraphLauncher,
		filepath.Join(pluginBinDir, "rashomon-linux-amd64"): "the new recorder",
		filepath.Join("hooks", "hooks.json"):                PluginHooksJSON,
		filepath.Join(".claude-plugin", "plugin.json"):      upgradeManifest,
	}, upgradeTree(t, root))
}

// TestPluginUpgrade_RefusesWhatIsNotThePluginsOwnDirectory: an upgrade writes
// nothing where no rashomon plugin is installed, where the installed
// directory's manifest names another plugin, where that directory is a link,
// where bin (or hooks, or .claude-plugin) under it is a link, one that leaves
// the root included, where no recorder or an empty one is named, and where
// the platform's name holds a path separator. Break: follow the link at bin,
// and the recorder lands in the directory it points at.
func TestPluginUpgrade_RefusesWhatIsNotThePluginsOwnDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the cases make links, which Windows keeps for the privileged")
	}
	outside := t.TempDir()
	writeTestFile(t, filepath.Join(outside, "rashomon-darwin-arm64"), []byte("outside the plugin"))
	empty := filepath.Join(t.TempDir(), "rashomon")
	writeTestFile(t, empty, nil)
	relink := func(dir string) func(t *testing.T, root string, spec *PluginUpgradeSpec) {
		return func(t *testing.T, root string, _ *PluginUpgradeSpec) {
			if err := os.RemoveAll(filepath.Join(root, dir)); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(root, dir)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, c := range map[string]struct {
		arrange func(t *testing.T, root string, spec *PluginUpgradeSpec)
		says    string
	}{
		"a manifest that names another plugin": {func(t *testing.T, root string, _ *PluginUpgradeSpec) {
			writeTestFile(t, filepath.Join(root, ".claude-plugin", "plugin.json"), []byte(`{"name": "someone-elses"}`))
		}, `is named "someone-elses", not "rashomon"`},
		"bin is a link out of the plugin":   {relink(pluginBinDir), "is not a directory (a link is not followed)"},
		"hooks is a link out of the plugin": {relink("hooks"), "is not a directory (a link is not followed)"},
		"bin is a file": {func(t *testing.T, root string, _ *PluginUpgradeSpec) {
			replaceWithFile(t, filepath.Join(root, pluginBinDir))
		}, "is not a directory"},
		"no recorder is named":        {func(_ *testing.T, _ string, spec *PluginUpgradeSpec) { spec.Executable = "" }, "no recorder to install was named"},
		"the recorder named is empty": {func(_ *testing.T, _ string, spec *PluginUpgradeSpec) { spec.Executable = empty }, "is empty"},
		"the recorder named is not there": {func(_ *testing.T, _ string, spec *PluginUpgradeSpec) {
			spec.Executable = filepath.Join(outside, "absent")
		}, "reading the recorder to install"},
		"the platform's system holds a separator":  {func(_ *testing.T, _ string, spec *PluginUpgradeSpec) { spec.GOOS = "../../elsewhere" }, "does not name a platform"},
		"the platform's machine holds a separator": {func(_ *testing.T, _ string, spec *PluginUpgradeSpec) { spec.GOARCH = `arm64\..` }, "does not name a platform"},
		"the platform's machine is in capitals":    {func(_ *testing.T, _ string, spec *PluginUpgradeSpec) { spec.GOARCH = "ARM64" }, "does not name a platform"},
		"the manifest is not there": {func(t *testing.T, root string, _ *PluginUpgradeSpec) {
			removeFile(t, filepath.Join(root, ".claude-plugin", "plugin.json"))
		}, "the plugin's manifest"},
		"the manifest holds text after its object": {func(t *testing.T, root string, _ *PluginUpgradeSpec) {
			writeTestFile(t, filepath.Join(root, ".claude-plugin", "plugin.json"), []byte(upgradeManifest+"{}"))
		}, "the plugin's manifest"},
		"the installed directory is itself a link": {func(t *testing.T, root string, _ *PluginUpgradeSpec) { linkRootAway(t, root) }, "is not a directory (a link is not followed)"},
		"the installed directory is not there at all": {func(t *testing.T, root string, _ *PluginUpgradeSpec) {
			if err := os.RemoveAll(root); err != nil {
				t.Fatal(err)
			}
		}, "the plugin's directory"},
	} {
		t.Run(name, func(t *testing.T) {
			loc, root := upgradeFixture(t)
			spec := PluginUpgradeSpec{Locations: loc, Executable: upgradeRecorder(t), Version: "2.0.0", Description: "new", GOOS: "darwin", GOARCH: "arm64"}
			c.arrange(t, root, &spec)
			before, beside := upgradeTree(t, filepath.Dir(root)), upgradeTree(t, outside)
			res, err := UpgradePlugin(spec)
			if err == nil || res != nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("UpgradePlugin gave %+v and %v, want a refusal that says %q", res, err, c.says)
			}
			upgradeSameTree(t, "the plugin after the refusal", before, upgradeTree(t, filepath.Dir(root)))
			upgradeSameTree(t, "the directory the link names", beside, upgradeTree(t, outside))
		})
	}

	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	res, err := UpgradePlugin(PluginUpgradeSpec{Executable: upgradeRecorder(t)})
	if err == nil || res != nil || !strings.Contains(err.Error(), "no installed rashomon plugin was found in installed_plugins.json") {
		t.Errorf("with no plugin installed, UpgradePlugin gave %+v and %v", res, err)
	}
}

// upgradeList writes installed_plugins.json with one record for each root, as
// Claude Code keeps one for each scope a plugin was installed in.
func upgradeList(t *testing.T, loc settings.Locations, roots ...string) {
	t.Helper()
	var records []any
	for i, r := range roots {
		scope := "user"
		if i > 0 {
			scope = "project"
		}
		records = append(records, map[string]any{"scope": scope, "installPath": r})
	}
	doc, err := json.Marshal(map[string]any{"version": 2, "plugins": map[string]any{"rashomon@altrace": records}})
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(filepath.Dir(loc.User), "plugins", "installed_plugins.json"), doc)
}

// TestPluginUpgrade_BringsEveryListedCopyToThisBuild: an upgrade brings each
// cached copy installed_plugins.json lists to the same files as the plugin
// itself, counts them once each, and passes over a listed directory that is
// gone or that another plugin's manifest is in; a cached copy no record lists
// stays. Break: stop at the plugin FindPlugin returns, and a session in a
// project that pinned another copy runs the old recorder.
func TestPluginUpgrade_BringsEveryListedCopyToThisBuild(t *testing.T) {
	loc, root := upgradeFixture(t)
	cache := filepath.Dir(root)
	second, foreign, unlisted := filepath.Join(cache, "1.8.0"), filepath.Join(cache, "1.7.0"), filepath.Join(cache, "1.6.0")
	for _, dir := range []string{second, foreign, unlisted} {
		manifest := upgradeManifest
		if dir == foreign {
			manifest = `{"name": "someone-elses"}`
		}
		writeTestFile(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), []byte(manifest))
		writeTestFile(t, filepath.Join(dir, pluginBinDir, "rashomon-darwin-arm64"), []byte("the old recorder"))
	}
	upgradeList(t, loc, root, second, second+string(filepath.Separator), foreign, filepath.Join(cache, "gone"))
	foreignBefore, unlistedBefore := upgradeTree(t, foreign), upgradeTree(t, unlisted)
	res, err := UpgradePlugin(PluginUpgradeSpec{Locations: loc, Executable: upgradeRecorder(t), Version: "2.0.0", GOOS: "darwin", GOARCH: "arm64"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Root != root || res.Others != 1 {
		t.Errorf("the upgrade reports root %s and %d others, want %s and 1", res.Root, res.Others, root)
	}
	for _, dir := range []string{root, second} {
		for rel, want := range map[string]string{
			filepath.Join(pluginBinDir, "rashomon-darwin-arm64"): "the new recorder",
			filepath.Join(pluginBinDir, "rashomon"):              PluginLauncher,
			filepath.Join(pluginBinDir, PluginPgraphName):        PluginPgraphLauncher,
			filepath.Join("hooks", "hooks.json"):                 PluginHooksJSON,
		} {
			if got := upgradeRead(t, dir, rel); got != want {
				t.Errorf("%s of %s holds %d bytes that are not the %d wanted", rel, dir, len(got), len(want))
			}
		}
		if got := upgradeRead(t, dir, ".claude-plugin", "plugin.json"); !strings.Contains(got, `"version": "2.0.0"`) {
			t.Errorf("the manifest of %s is\n%s\nwant version 2.0.0", dir, got)
		}
	}
	upgradeSameTree(t, "another plugin's copy", foreignBefore, upgradeTree(t, foreign))
	upgradeSameTree(t, "a copy no record lists", unlistedBefore, upgradeTree(t, unlisted))
}

// TestPluginUpgrade_ACopyItCannotWriteIsSaid: a listed copy whose write fails
// is an error beside the result, and the plugin itself is upgraded all the same.
func TestPluginUpgrade_ACopyItCannotWriteIsSaid(t *testing.T) {
	loc, root := upgradeFixture(t)
	second := filepath.Join(filepath.Dir(root), "1.8.0")
	writeTestFile(t, filepath.Join(second, ".claude-plugin", "plugin.json"), []byte(upgradeManifest))
	// A directory where the recorder goes cannot be renamed over.
	writeTestFile(t, filepath.Join(second, pluginBinDir, "rashomon-darwin-arm64", "inside"), []byte("in the way"))
	upgradeList(t, loc, root, second)
	res, err := UpgradePlugin(PluginUpgradeSpec{Locations: loc, Executable: upgradeRecorder(t), GOOS: "darwin", GOARCH: "arm64"})
	if err == nil || !strings.Contains(err.Error(), second) || res == nil || res.Others != 0 {
		t.Fatalf("the upgrade gave %+v and %v, want a result and an error that names %s", res, err, second)
	}
	if got := upgradeRead(t, res.Recorder); got != "the new recorder" {
		t.Errorf("the plugin's own recorder holds %q", got)
	}
}

// TestPluginUpgrade_PrunesTheMarkersOfProcessesThatAreGone: an upgrade removes
// the .in_use marker of a process that has exited, and leaves a live process's,
// a name that is no pid, and a directory. Where .in_use is a link out of the
// plugin nothing is removed through it. Break: remove every marker, and Claude
// Code may clear away a copy a session still runs from.
func TestPluginUpgrade_PrunesTheMarkersOfProcessesThatAreGone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no signal 0 to ask with")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(self, "-test.run=^$")
	if err := child.Run(); err != nil {
		t.Fatal(err)
	}
	gone, live := strconv.Itoa(child.Process.Pid), strconv.Itoa(os.Getpid())
	loc, root := upgradeFixture(t)
	marks := filepath.Join(root, pluginInUseDir)
	for _, name := range []string{gone, live, "notes", "0", filepath.Join("999999", "inside")} {
		writeTestFile(t, filepath.Join(marks, name), []byte("{}"))
	}
	spec := PluginUpgradeSpec{Locations: loc, Executable: upgradeRecorder(t), GOOS: "darwin", GOARCH: "arm64"}
	if _, err := UpgradePlugin(spec); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(marks)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	want := []string{"0", "999999", live, "notes"}
	slices.Sort(want)
	if !slices.Equal(left, want) {
		t.Errorf("the markers left are %q, want %q: %s has exited", left, want, gone)
	}

	outside := t.TempDir()
	writeTestFile(t, filepath.Join(outside, gone), []byte("{}"))
	if err := os.RemoveAll(marks); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, marks); err != nil {
		t.Fatal(err)
	}
	if _, err := UpgradePlugin(spec); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(outside, gone)); err != nil {
		t.Errorf("a marker outside the plugin was removed through a link: %v", err)
	}
}

// TestPresentOrUnmarkedIn_TakesAHandWrittenEntry: our entry written by hand,
// with no --install, counts as ours where its program is rashomon's and its
// matcher is whole; a narrowed one is ours and not whole; another install's,
// another program's and another subcommand's are neither. Break: take any
// program that ends in the subcommand, and a stranger's hook reads as ours.
func TestPresentOrUnmarkedIn_TakesAHandWrittenEntry(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	for name, c := range map[string]struct {
		matcher, command string
		whole, ours      bool
	}{
		"by hand":              {"*", "/opt/bin/rashomon hook", true, true},
		"by hand, quoted":      {"*", "'/opt/my bin/rashomon' hook", true, true},
		"a platform's binary":  {"*", "/opt/rashomon-darwin-arm64 hook", true, true},
		"this install's":       {"*", "/opt/bin/rashomon hook --install " + id, true, true},
		"by hand, narrowed":    {"Bash", "/opt/bin/rashomon hook", false, true},
		"another install's":    {"*", "/opt/bin/rashomon hook --install fedcba9876543210fedcba9876543210", false, false},
		"another program's":    {"*", "/opt/bin/othertool hook", false, false},
		"another subcommand's": {"*", "/opt/bin/rashomon post", false, false},
	} {
		raw, err := json.Marshal(map[string]any{"matcher": c.matcher, "hooks": []any{map[string]any{"type": "command", "command": c.command}}})
		if err != nil {
			t.Fatal(err)
		}
		entries := []json.RawMessage{raw}
		if whole, ours := PresentOrUnmarkedIn(entries, id, EventPreToolUse), OursOrUnmarkedIn(entries, id, EventPreToolUse); whole != c.whole || ours != c.ours {
			t.Errorf("%s: whole %v, ours %v; want %v, %v", name, whole, ours, c.whole, c.ours)
		}
	}
}

// replaceWithFile puts a regular file where a directory was.
func replaceWithFile(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, path, []byte("a file where a directory belongs"))
}

func removeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// linkRootAway moves the plugin's directory aside and leaves a link to it at
// the path installed_plugins.json names.
func linkRootAway(t *testing.T, root string) {
	t.Helper()
	moved := root + "-moved"
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, root); err != nil {
		t.Fatal(err)
	}
}

// TestPluginUpgrade_SyncManifestKeepsEveryKeyAndItsPlace: syncManifest sets
// the name, the version and the description and nothing else: a key it sets
// that the manifest lacks is added last, a key written twice keeps its first
// place and its last value, a nested value is written at the manifest's
// indent, and what is not a JSON object alone is refused.
func TestPluginUpgrade_SyncManifestKeepsEveryKeyAndItsPlace(t *testing.T) {
	for in, want := range map[string]string{
		`{"name":"x"}`: "{\n  \"name\": \"rashomon\",\n  \"version\": \"2.0.0\",\n  \"description\": \"d\"\n}\n",
		`{"z": [1, {"a": null}], "version": "1", "name": "rashomon", "version": "1.5"}`: "{\n  \"z\": [\n    1,\n    {\n      \"a\": null\n    }\n  ],\n" +
			"  \"version\": \"2.0.0\",\n  \"name\": \"rashomon\",\n  \"description\": \"d\"\n}\n",
		"{}": "{\n  \"name\": \"rashomon\",\n  \"version\": \"2.0.0\",\n  \"description\": \"d\"\n}\n",
	} {
		got, err := syncManifest([]byte(in), "2.0.0", "d")
		if err != nil || string(got) != want {
			t.Errorf("syncManifest(%s) = %q, %v\nwant %q", in, got, err, want)
		}
		var doc map[string]any
		if err := json.Unmarshal(got, &doc); err != nil || doc["name"] != PluginName {
			t.Errorf("syncManifest(%s) does not parse as a manifest named %s: %v", in, PluginName, err)
		}
	}
	for _, in := range []string{``, `[]`, `"rashomon"`, `{"name": "rashomon"`, `{"name": "rashomon"} {}`, `{"name": "rashomon"} x`} {
		if got, err := syncManifest([]byte(in), "2.0.0", "d"); err == nil {
			t.Errorf("syncManifest(%s) = %q, want a refusal", in, got)
		}
	}
}

// TestPluginUpgrade_BringsTheMarketplaceCopyToo: the plugin in Claude Code's copy
// of the rashomon marketplace is brought to this build and named; one that is
// another plugin's is left, and one that is the plugin itself is written once.
func TestPluginUpgrade_BringsTheMarketplaceCopyToo(t *testing.T) {
	for _, c := range []struct {
		name, manifest string
		listed, synced bool
	}{
		{"there", upgradeManifest, false, true},
		{"another plugin's", `{"name": "someone-elses"}`, false, false},
		{"the plugin itself", upgradeManifest, true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			loc, _ := upgradeFixture(t)
			mkt := filepath.Join(filepath.Dir(loc.User), "plugins", "marketplaces", "rashomon", "plugin")
			writeTestFile(t, filepath.Join(mkt, ".claude-plugin", "plugin.json"), []byte(c.manifest))
			before := upgradeTree(t, mkt)
			if c.listed {
				upgradeList(t, loc, mkt)
			}
			res, err := UpgradePlugin(PluginUpgradeSpec{Locations: loc, Executable: upgradeRecorder(t), Version: "2.0.0", GOOS: "darwin", GOARCH: "arm64"})
			if err != nil {
				t.Fatal(err)
			}
			want := ""
			if c.synced {
				want = mkt
			}
			if res.Marketplace != want || res.Others != 0 {
				t.Errorf("the upgrade reports marketplace %q and %d others, want %q and 0", res.Marketplace, res.Others, want)
			}
			if !c.synced && !c.listed {
				upgradeSameTree(t, "another plugin's copy", before, upgradeTree(t, mkt))
				return
			}
			if got := upgradeRead(t, mkt, pluginBinDir, "rashomon-darwin-arm64"); got != "the new recorder" {
				t.Errorf("the marketplace copy holds the recorder %q", got)
			}
		})
	}
}
