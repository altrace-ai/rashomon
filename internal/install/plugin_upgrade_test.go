package install

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/altrace-ai/rashomon/v2/internal/settings"
)

// shippedLauncher is the launcher this repository ships in its plugin, read
// from the source tree as shippedHooks is.
const shippedLauncher = "../../plugin/bin/rashomon"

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
// pgraph binary. It returns the settings layers and the plugin's root.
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

// TestPluginUpgrade_TheConstantsAreTheShippedFiles: the launcher and the
// hooks.json an upgrade writes are the files the plugin ships, byte for byte,
// so an upgraded copy is the copy a fresh install of this build would be.
// Break: edit plugin/bin/rashomon or plugin/hooks/hooks.json and not the
// constant, and this fails.
func TestPluginUpgrade_TheConstantsAreTheShippedFiles(t *testing.T) {
	for path, constant := range map[string]string{shippedLauncher: PluginLauncher, shippedHooks: PluginHooksJSON} {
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
	var doc pluginHooksDoc
	if err := json.Unmarshal([]byte(PluginHooksJSON), &doc); err != nil || len(doc.Hooks) == 0 {
		t.Errorf("the hooks constant does not parse as a plugin's hooks.json: %v", err)
	}
}

// TestPluginUpgrade_ReplacesOneRecorderAndRestoresTheLauncher: an upgrade
// replaces the recorder of the platform named, executable, puts the shell
// launcher back at bin/rashomon though a recorder had been copied over it,
// leaves another platform's recorder and pgraph's binary as they were, writes
// this build's hooks.json, and sets the manifest's version and description
// while every other key keeps its value and its place. A second upgrade
// changes nothing, and no temporary file is left in the plugin.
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
		filepath.Join(pluginBinDir, "rashomon-darwin-arm64"): "the new recorder",
		filepath.Join(pluginBinDir, "rashomon-linux-amd64"):  "another platform's recorder",
		filepath.Join(pluginBinDir, "pgraph-darwin-arm64"):   "pgraph",
		filepath.Join("hooks", "hooks.json"):                 PluginHooksJSON,
		filepath.Join(".claude-plugin", "plugin.json"):       manifest,
	}
	upgradeSameTree(t, "after the upgrade", want, upgradeTree(t, root))
	for name, executable := range map[string]bool{
		filepath.Join(pluginBinDir, "rashomon"): true, filepath.Join(pluginBinDir, "rashomon-darwin-arm64"): true,
		filepath.Join("hooks", "hooks.json"): false, filepath.Join(".claude-plugin", "plugin.json"): false,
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
// hooks directory gets both, as real directories, with the launcher, the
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
