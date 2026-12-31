package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"syscall"

	"github.com/altrace-ai/rashomon/v2/internal/rootio"
	"github.com/altrace-ai/rashomon/v2/internal/settings"
)

// The plugin's self-upgrade (contract C6 section 2.2 item 4). An installed
// plugin is a copy under Claude Code's plugins directory: a POSIX launcher at
// bin/rashomon that every recorder hook entry runs, one recorder per platform
// beside it (bin/rashomon-<goos>-<goarch>), pgraph's launcher and binaries in
// the same shape (bin/pgraph, bin/pgraph-<goos>-<goarch>), hooks/hooks.json
// and the manifest. A newer build replaces its own platform's recorder there,
// and its platform's pgraph binary where it is given one, and no other binary
// of bin/: each launcher stays the shell script (a recorder written over one
// would run on one platform and break the copy for every other), and another
// platform's recorder and pgraph binary stay as they are. Both launchers are
// written, there before or not: the hooks.json
// an upgrade writes names bin/pgraph at session start and on Stop, and a copy
// from before pgraph shipped has no such file for those two entries to run.
// Every write goes through a root opened on the plugin's own directory, by a
// temporary renamed over the file, so a link cannot carry it out and a reader
// never sees a part. What is written is in plugin_assets.go.

// Where an installed plugin keeps its manifest and its hook entries, under
// its root; pluginBinDir is where it keeps the two launchers, the recorders
// and pgraph's binaries.
const (
	pluginManifestDir  = ".claude-plugin"
	pluginManifestFile = "plugin.json"
	pluginHooksDir     = "hooks"
	pluginHooksFile    = "hooks.json"
)

// maxPluginManifest caps the read of the installed manifest: a plugin.json is
// a few kilobytes, and a file past this is not one an upgrade rewrites.
const maxPluginManifest = 1 << 20

// unreleasedVersion is the version of a build no release stamped. An upgrade
// from one leaves the manifest's version as it is, so a developer's build
// never claims a release it is not.
const unreleasedVersion = "dev"

// PluginUpgradeSpec is what UpgradePlugin installs and where it looks.
type PluginUpgradeSpec struct {
	// Locations are the settings layers enabledPlugins is read from, as
	// FindPlugin reads them.
	Locations settings.Locations
	// Executable is the recorder to install: this build's own binary.
	Executable string
	// PgraphExecutable is the pgraph binary to install beside the recorder,
	// for the same platform; "" leaves the plugin's as it is.
	PgraphExecutable string
	// Version is this build's version; "" or "dev" leaves the manifest's.
	Version string
	// Description is the plugin's description; "" leaves the manifest's.
	Description string
	// GOOS and GOARCH name the recorder's platform; "" is this process's.
	GOOS   string
	GOARCH string
}

// PluginUpgradeResult is what an upgrade wrote.
type PluginUpgradeResult struct {
	// Key is the plugin's identity, "rashomon@<source>".
	Key string
	// Root is the plugin's directory.
	Root string
	// Launcher is the shell launcher's path, bin/rashomon under Root.
	Launcher string
	// Recorder is the replaced recorder's path, beside the launcher.
	Recorder string
	// Pgraph is the replaced pgraph binary's path, "" when none was given.
	Pgraph string
	// Others is how many other cached copies of the plugin were brought to this
	// build with it.
	Others int
	// Marketplace is the plugin in Claude Code's own copy of the rashomon
	// marketplace where it was brought to this build too, "" where there is none:
	// the next install or update from that marketplace copies it.
	Marketplace string
}

// UpgradePlugin replaces the installed rashomon plugin's recorder for one
// platform with spec.Executable, and its pgraph binary with
// spec.PgraphExecutable where one is named, and brings the two launchers (bin/rashomon and
// bin/pgraph, each executable), hooks.json and the manifest's version and
// description to this build's. It refuses, having written nothing, where no
// rashomon plugin is installed, where the directory installed_plugins.json
// names is not a directory of its own (a link is not followed) or its
// manifest names another plugin, where bin, hooks or .claude-plugin under it
// is anything but a real directory, and where the manifest there is not a
// JSON object. Both binaries are read whole before the first write, so the
// running binary may be the very file replaced. It writes the binaries first,
// both launchers before the hooks.json that names them, and the manifest
// last: a write that fails part way leaves no entry naming a launcher that is
// not there, and a manifest that still names the version whose files are
// whole.
//
// The plugin is the one FindPlugin returns. Every other copy
// installed_plugins.json lists is then brought to this build the same way; a
// listed directory that is gone, or that the refusals above would refuse, is
// passed over, since Claude Code runs nothing from it. So is the plugin in Claude
// Code's copy of the rashomon marketplace, where there is one. An error writing
// one of those comes back beside the result, for the plugin itself was upgraded.
func UpgradePlugin(spec PluginUpgradeSpec) (*PluginUpgradeResult, error) {
	goos, goarch, err := upgradePlatform(spec.GOOS, spec.GOARCH)
	if err != nil {
		return nil, err
	}
	if spec.Executable == "" {
		return nil, errors.New("plugin upgrade: no recorder to install was named")
	}
	p, others, err := findAllRashomonPluginRoots(spec.Locations)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errors.New("no installed rashomon plugin was found in installed_plugins.json, so there is none to upgrade")
	}
	root, missing, err := openPluginRoot(p.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close() //nolint:errcheck // a directory handle: nothing buffered to lose
	recorder, err := readProgram(spec.Executable, "recorder")
	if err != nil {
		return nil, err
	}
	var pgraph []byte
	if spec.PgraphExecutable != "" {
		if pgraph, err = readProgram(spec.PgraphExecutable, "pgraph binary"); err != nil {
			return nil, err
		}
	}
	res := &PluginUpgradeResult{
		Key:      p.Key,
		Root:     p.Root,
		Launcher: filepath.Join(p.Root, pluginBinDir, PluginName),
		Recorder: filepath.Join(p.Root, pluginBinDir, PluginName+"-"+goos+"-"+goarch),
	}
	bins := []pluginFile{{pluginBinDir, filepath.Base(res.Recorder), 0o755, recorder}}
	if spec.PgraphExecutable != "" {
		res.Pgraph = filepath.Join(p.Root, pluginBinDir, PluginPgraphName+"-"+goos+"-"+goarch)
		bins = append(bins, pluginFile{pluginBinDir, filepath.Base(res.Pgraph), 0o755, pgraph})
	}
	if err := upgradeRoot(root, missing, bins, spec); err != nil {
		return nil, err
	}
	var failed error
	for _, path := range others {
		other, missing, err := openPluginRoot(path)
		if err != nil {
			continue
		}
		if err := upgradeRoot(other, missing, bins, spec); err != nil {
			failed = errors.Join(failed, err)
		} else {
			res.Others++
		}
		other.Close() //nolint:errcheck // a directory handle: nothing buffered to lose
	}
	mkt := marketplacePlugin()
	if mkt == "" || mkt == filepath.Clean(p.Root) || slices.Contains(others, mkt) {
		return res, failed
	}
	if copied, missing, err := openPluginRoot(mkt); err == nil {
		defer copied.Close() //nolint:errcheck // a directory handle: nothing buffered to lose
		if err := upgradeRoot(copied, missing, bins, spec); err != nil {
			failed = errors.Join(failed, err)
		} else {
			res.Marketplace = mkt
		}
	}
	return res, failed
}

// marketplacePlugin is where Claude Code keeps the plugin of its copy of the
// rashomon marketplace, "" where its configuration directory is not known.
func marketplacePlugin() string {
	dir, err := settings.ConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "plugins", "marketplaces", PluginName, "plugin")
}

// pluginFile is one file an upgrade writes, in one of the plugin's directories.
type pluginFile struct {
	dir, name string
	perm      fs.FileMode
	data      []byte
}

// upgradeRoot brings the copy of the plugin at root to this build: bins first,
// then what UpgradePlugin says of the order. missing are the directories
// openPluginRoot found it without.
func upgradeRoot(root *os.Root, missing []string, bins []pluginFile, spec PluginUpgradeSpec) error {
	manifest, err := syncedManifest(root, spec.Version, spec.Description)
	if err != nil {
		return err
	}
	for _, dir := range missing {
		if err := root.Mkdir(dir, 0o755); err != nil {
			return fmt.Errorf("plugin upgrade: %s: %w", filepath.Join(root.Name(), dir), err)
		}
	}
	type file = pluginFile
	files := append(slices.Clone(bins),
		file{pluginBinDir, PluginName, 0o755, []byte(PluginLauncher)},
		file{pluginBinDir, PluginPgraphName, 0o755, []byte(PluginPgraphLauncher)},
		file{pluginHooksDir, pluginHooksFile, 0o644, []byte(PluginHooksJSON)},
		file{pluginManifestDir, pluginManifestFile, 0o644, manifest},
	)
	for _, f := range files {
		if err := replaceUnder(root, f.dir, f.name, f.perm, f.data); err != nil {
			return err
		}
	}
	pruneInUse(root)
	return nil
}

// pluginInUseDir is where Claude Code marks a cached copy as in use: one file
// for each process running from it, named by its pid.
const pluginInUseDir = ".in_use"

// pruneInUse removes the markers under root of processes that are gone, which a
// session that crashed leaves for good. It is best effort: a marker it cannot
// judge, or cannot remove, stays. A pid that belongs to another user's process
// is a live one.
func pruneInUse(root *os.Root) {
	if runtime.GOOS == "windows" {
		return // no signal 0 to ask with
	}
	dir, err := root.OpenRoot(pluginInUseDir)
	if err != nil {
		return
	}
	defer dir.Close() //nolint:errcheck // a directory handle: nothing buffered to lose
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return
	}
	for _, e := range entries {
		pid, err := strconv.ParseInt(e.Name(), 10, 32)
		if err != nil || pid <= 0 || !e.Type().IsRegular() || !processGone(int(pid)) {
			continue
		}
		_ = dir.Remove(e.Name())
	}
}

// processGone reports that no process has pid, as signal 0 answers it: ESRCH,
// which os gives as ErrProcessDone. It is asked through os because
// syscall.Kill is not there to compile on Windows.
func processGone(pid int) bool {
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	defer p.Release() //nolint:errcheck // a handle on a process this one did not start
	err = p.Signal(syscall.Signal(0))
	return errors.Is(err, os.ErrProcessDone) || errors.Is(err, syscall.ESRCH)
}

// readProgram is the bytes of the binary at path, which an upgrade installs
// as the plugin's what; an empty file is refused.
func readProgram(path, what string) ([]byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("plugin upgrade: reading the %s to install: %w", what, err)
	}
	if len(b) == 0 {
		return nil, fmt.Errorf("plugin upgrade: %s is empty, so it is no %s to install", path, what)
	}
	return b, nil
}

// upgradePlatform is the platform a recorder is named for: goos and goarch,
// each this process's when "". Each is a word of lower-case letters and
// digits, as every GOOS and GOARCH is, so neither can hold a path separator
// and the recorder's name stays one file's name in bin.
func upgradePlatform(goos, goarch string) (string, string, error) {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	for _, w := range []string{goos, goarch} {
		if !platformWord(w) {
			return "", "", fmt.Errorf("plugin upgrade: %q does not name a platform: lower-case letters and digits, and no path separator", w)
		}
	}
	return goos, goarch, nil
}

// platformWord reports whether w is one or more lower-case ASCII letters and
// digits.
func platformWord(w string) bool {
	for _, c := range w {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return w != ""
}

// openPluginRoot opens a root on the plugin's directory once it is seen to be
// a directory of its own whose manifest names this plugin, and holds bin,
// hooks and .claude-plugin under it to real directories (missingPluginDirs),
// whose answer it returns: the ones an upgrade has yet to make.
func openPluginRoot(path string) (*os.Root, []string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, fmt.Errorf("plugin upgrade: the plugin's directory: %w", err)
	}
	if !info.IsDir() {
		return nil, nil, fmt.Errorf("plugin upgrade: %s is not a directory (a link is not followed); nothing was written", path)
	}
	name, err := readPluginName(path)
	if err != nil {
		return nil, nil, fmt.Errorf("plugin upgrade: the plugin's manifest: %w", err)
	}
	if name != PluginName {
		return nil, nil, fmt.Errorf("plugin upgrade: the plugin at %s is named %q, not %q; nothing was written", path, name, PluginName)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, nil, fmt.Errorf("plugin upgrade: %w", err)
	}
	missing, err := missingPluginDirs(root, path)
	if err != nil {
		root.Close() //nolint:errcheck // the refusal is the error to report
		return nil, nil, err
	}
	return root, missing, nil
}

// missingPluginDirs holds the three directories an upgrade writes in to real
// directories directly under root: a link there, or a file, is refused. It
// makes none: it returns which of bin and hooks are not there, for the upgrade
// to make once nothing else refuses it, so a refusal leaves the plugin as it
// was. A missing .claude-plugin is a refusal, for the manifest that names the
// plugin is in it.
func missingPluginDirs(root *os.Root, path string) ([]string, error) {
	var missing []string
	for _, d := range []struct {
		name   string
		create bool
	}{{pluginManifestDir, false}, {pluginBinDir, true}, {pluginHooksDir, true}} {
		info, err := root.Lstat(d.name)
		switch {
		case errors.Is(err, fs.ErrNotExist) && d.create:
			missing = append(missing, d.name)
		case err != nil:
			return nil, fmt.Errorf("plugin upgrade: %s: %w", filepath.Join(path, d.name), err)
		case !info.IsDir():
			return nil, fmt.Errorf("plugin upgrade: %s is not a directory (a link is not followed); nothing was written", filepath.Join(path, d.name))
		}
	}
	return missing, nil
}

// replaceUnder makes dir/name under root hold data, through a root opened on
// dir itself: the temporary is made beside the file and renamed over it, and a
// link at name is replaced, never written through.
func replaceUnder(root *os.Root, dir, name string, perm fs.FileMode, data []byte) error {
	sub, err := root.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("plugin upgrade: %s: %w", filepath.Join(root.Name(), dir), err)
	}
	defer sub.Close() //nolint:errcheck // a directory handle: nothing buffered to lose
	err = rootio.ReplaceFile(sub, name, perm, int64(len(data)), func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
	if err != nil {
		return fmt.Errorf("plugin upgrade: under %s: %w", root.Name(), err)
	}
	return nil
}

// syncedManifest is the installed manifest as an upgrade leaves it
// (syncManifest), read through a root opened on .claude-plugin.
func syncedManifest(root *os.Root, version, description string) ([]byte, error) {
	sub, err := root.OpenRoot(pluginManifestDir)
	if err != nil {
		return nil, fmt.Errorf("plugin upgrade: %s: %w", filepath.Join(root.Name(), pluginManifestDir), err)
	}
	defer sub.Close() //nolint:errcheck // a directory handle: nothing buffered to lose
	old, err := rootio.ReadRegular(sub, pluginManifestFile, maxPluginManifest)
	if err != nil {
		return nil, fmt.Errorf("plugin upgrade: under %s: %w", root.Name(), err)
	}
	out, err := syncManifest(old, version, description)
	if err != nil {
		return nil, fmt.Errorf("plugin upgrade: the installed plugin.json: %w", err)
	}
	return out, nil
}

// manifestField is one key of a manifest and its value as the file wrote it.
type manifestField struct {
	key string
	raw json.RawMessage
}

// syncManifest is the manifest old with its name this plugin's, its version
// the build's unless the build is unreleased, and its description the one
// given unless "". Every other key keeps its value, and every key its place:
// a key the manifest lacks is added last. It is written with two spaces of
// indent and a last line feed, as the shipped manifest is.
func syncManifest(old []byte, version, description string) ([]byte, error) {
	fields, err := manifestFields(old)
	if err != nil {
		return nil, err
	}
	set := [][2]string{{"name", PluginName}}
	if version != "" && version != unreleasedVersion {
		set = append(set, [2]string{"version", version})
	}
	if description != "" {
		set = append(set, [2]string{"description", description})
	}
	for _, kv := range set {
		raw, err := jsonString(kv[1])
		if err != nil {
			return nil, err
		}
		fields = putField(fields, kv[0], raw)
	}
	var out bytes.Buffer
	out.WriteString("{\n")
	for i, f := range fields {
		key, err := jsonString(f.key)
		if err != nil {
			return nil, err
		}
		out.WriteString("  ")
		out.Write(key)
		out.WriteString(": ")
		if err := json.Indent(&out, f.raw, "  ", "  "); err != nil {
			return nil, err
		}
		if i < len(fields)-1 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
	}
	out.WriteString("}\n")
	return out.Bytes(), nil
}

// manifestFields reads a manifest's keys in the file's order, each with its
// value as written. A key written twice keeps its first place and its last
// value, as a decode into a map would read it.
func manifestFields(data []byte) ([]manifestField, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil {
		return nil, err
	} else if tok != json.Delim('{') {
		return nil, errors.New("it is not a JSON object")
	}
	var fields []manifestField
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := tok.(string)
		if !ok {
			return nil, errors.New("it holds a key that is not a string")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		fields = putField(fields, key, raw)
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("it holds text after its object")
	}
	return fields, nil
}

// putField sets key to raw where fields has it, and adds it last where not.
func putField(fields []manifestField, key string, raw json.RawMessage) []manifestField {
	for i := range fields {
		if fields[i].key == key {
			fields[i].raw = raw
			return fields
		}
	}
	return append(fields, manifestField{key: key, raw: raw})
}

// jsonString is s as a JSON string, with <, > and & left as they are: the
// manifest is read by Claude Code and by a person, never placed in HTML.
func jsonString(s string) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}
