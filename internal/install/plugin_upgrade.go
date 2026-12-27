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

	"github.com/altrace-ai/rashomon/v2/internal/rootio"
	"github.com/altrace-ai/rashomon/v2/internal/settings"
)

// The plugin's self-upgrade (contract C6 section 2.2 item 4). An installed
// plugin is a copy under Claude Code's plugins directory: a POSIX launcher at
// bin/rashomon that every hook entry runs, one recorder per platform beside it
// (bin/rashomon-<goos>-<goarch>), hooks/hooks.json and the manifest. A newer
// build replaces its own platform's recorder there and nothing else of bin/:
// the launcher stays the shell script (a recorder written over it would run
// on one platform and break the copy for every other), another platform's
// recorder and pgraph's binaries stay as they are. Every write goes through a
// root opened on the plugin's own directory, by a temporary renamed over the
// file, so a link cannot carry it out and a reader never sees a part.

// PluginLauncher is plugin/bin/rashomon, byte for byte
// (TestPluginUpgrade_TheConstantsAreTheShippedFiles): the launcher an upgrade
// writes back at bin/rashomon whatever is there.
const PluginLauncher = `#!/bin/sh
# Every hook entry in hooks.json runs this file. It picks the recorder built
# for this machine and replaces itself with it, so the recorder sees the same
# arguments and stdin Claude Code sent.
#
# A plugin cannot compile Go when it is installed, so the release ships one
# binary per platform beside this launcher (scripts/build-plugin.sh). The
# binary keeps living in this bin/ directory, which is what lets it recognise
# itself as the plugin's recorder.
#
# A platform with no binary here exits 0 with a note on stderr, which Claude
# Code keeps in its debug log. A missing binary must not put a hook error on
# every tool call, and it must never block one.
dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd) || exit 0
os=$(uname -s | tr '[:upper:]' '[:lower:]')
case $(uname -m) in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) arch=$(uname -m) ;;
esac
bin="$dir/rashomon-$os-$arch"
if [ ! -f "$bin" ]; then
	echo "rashomon: this plugin has no recorder for $os-$arch, so nothing is recorded" >&2
	exit 0
fi
# An archive install is not documented to keep executable bits.
[ -x "$bin" ] || chmod +x "$bin" 2>/dev/null
exec "$bin" "$@"
`

// PluginHooksJSON is plugin/hooks/hooks.json, byte for byte
// (TestPluginUpgrade_TheConstantsAreTheShippedFiles): the entries this build's
// recorder answers, which an upgrade writes at hooks/hooks.json.
const PluginHooksJSON = `{
  "description": "rashomon recorder -- ten entries: declarations, executions, the liveness probe, the turn-end recap on Stop and StopFailure, and, on UserPromptSubmit, a read of each new prompt in memory (never stored) to add a short factual note to the agent's context when the record shows something it may not have in view, and its catch-up for a turn a refused permission prompt interrupted (no matcher on the last three: Claude Code documents none for them); and, on SubagentStart and SubagentStop, a mark that the event ran in the session, with nothing printed and nothing else recorded. Two more run the platform graph's writer, pgraph sync -hook, in the background (async): at session start and when Claude finishes a reply (Stop), never per tool call; it writes only in a Git repository whose root holds go.mod, and prints nothing. Two more run rashomon graph sync -hook in the background (async), at session start and on Stop, to write and refresh the repository graph at the git root; it prints nothing. Exec form (args, no shell): the command is the executable itself and Claude Code spawns it directly, which is what lets ${CLAUDE_PLUGIN_ROOT} sit inside a path with a space or a quote and still run.",
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "*",
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PLUGIN_ROOT}/bin/rashomon",
            "args": ["hook"],
            "timeout": 5
          }
        ]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "*",
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PLUGIN_ROOT}/bin/rashomon",
            "args": ["post"],
            "timeout": 5
          }
        ]
      }
    ],
    "PostToolUseFailure": [
      {
        "matcher": "*",
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PLUGIN_ROOT}/bin/rashomon",
            "args": ["post"],
            "timeout": 5
          }
        ]
      }
    ],
    "SessionStart": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PLUGIN_ROOT}/bin/rashomon",
            "args": ["probe", "start"],
            "timeout": 5
          }
        ]
      },
      {
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PLUGIN_ROOT}/bin/rashomon",
            "args": ["graph", "sync", "-hook"],
            "timeout": 90,
            "async": true
          }
        ]
      },
      {
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PLUGIN_ROOT}/bin/pgraph",
            "args": ["sync", "-hook"],
            "timeout": 90,
            "async": true
          }
        ]
      }
    ],
    "SessionEnd": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PLUGIN_ROOT}/bin/rashomon",
            "args": ["probe", "end"],
            "timeout": 5
          }
        ]
      }
    ],
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PLUGIN_ROOT}/bin/rashomon",
            "args": ["recap"],
            "timeout": 10
          }
        ]
      },
      {
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PLUGIN_ROOT}/bin/rashomon",
            "args": ["graph", "sync", "-hook"],
            "timeout": 90,
            "async": true
          }
        ]
      },
      {
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PLUGIN_ROOT}/bin/pgraph",
            "args": ["sync", "-hook"],
            "timeout": 90,
            "async": true
          }
        ]
      }
    ],
    "StopFailure": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PLUGIN_ROOT}/bin/rashomon",
            "args": ["recap"],
            "timeout": 10
          }
        ]
      }
    ],
    "UserPromptSubmit": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PLUGIN_ROOT}/bin/rashomon",
            "args": ["recap", "pending"],
            "timeout": 10
          }
        ]
      }
    ],
    "SubagentStart": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PLUGIN_ROOT}/bin/rashomon",
            "args": ["probe", "subagent"],
            "timeout": 5
          }
        ]
      }
    ],
    "SubagentStop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PLUGIN_ROOT}/bin/rashomon",
            "args": ["probe", "subagent"],
            "timeout": 5
          }
        ]
      }
    ]
  }
}
`

// Where an installed plugin keeps its manifest and its hook entries, under
// its root; pluginBinDir is where it keeps the launcher and the recorders.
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
}

// UpgradePlugin replaces the installed rashomon plugin's recorder for one
// platform with spec.Executable and brings the launcher, hooks.json and the
// manifest's version and description to this build's. It refuses, having
// written nothing, where no rashomon plugin is installed, where the directory
// installed_plugins.json names is not a directory of its own (a link is not
// followed) or its manifest names another plugin, where bin, hooks or
// .claude-plugin under it is anything but a real directory, and where the
// manifest there is not a JSON object. The recorder is read whole before the
// first write, so the running binary may be the very file replaced. It writes
// the recorder first and the manifest last: a write that fails part way
// leaves a manifest that still names the version whose files are whole.
func UpgradePlugin(spec PluginUpgradeSpec) (*PluginUpgradeResult, error) {
	goos, goarch, err := upgradePlatform(spec.GOOS, spec.GOARCH)
	if err != nil {
		return nil, err
	}
	if spec.Executable == "" {
		return nil, errors.New("plugin upgrade: no recorder to install was named")
	}
	p, err := FindPlugin(spec.Locations)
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
	recorder, err := os.ReadFile(spec.Executable)
	if err != nil {
		return nil, fmt.Errorf("plugin upgrade: reading the recorder to install: %w", err)
	}
	if len(recorder) == 0 {
		return nil, fmt.Errorf("plugin upgrade: %s is empty, so it is no recorder to install", spec.Executable)
	}
	manifest, err := syncedManifest(root, spec.Version, spec.Description)
	if err != nil {
		return nil, err
	}
	for _, dir := range missing {
		if err := root.Mkdir(dir, 0o755); err != nil {
			return nil, fmt.Errorf("plugin upgrade: %s: %w", filepath.Join(p.Root, dir), err)
		}
	}
	name := PluginName + "-" + goos + "-" + goarch
	for _, f := range []struct {
		dir, name string
		perm      fs.FileMode
		data      []byte
	}{
		{pluginBinDir, name, 0o755, recorder},
		{pluginBinDir, PluginName, 0o755, []byte(PluginLauncher)},
		{pluginHooksDir, pluginHooksFile, 0o644, []byte(PluginHooksJSON)},
		{pluginManifestDir, pluginManifestFile, 0o644, manifest},
	} {
		if err := replaceUnder(root, f.dir, f.name, f.perm, f.data); err != nil {
			return nil, err
		}
	}
	return &PluginUpgradeResult{
		Key:      p.Key,
		Root:     p.Root,
		Launcher: filepath.Join(p.Root, pluginBinDir, PluginName),
		Recorder: filepath.Join(p.Root, pluginBinDir, name),
	}, nil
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
