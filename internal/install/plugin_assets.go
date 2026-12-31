package install

// The files of the shipped plugin that an upgrade writes into an installed
// copy (UpgradePlugin), each held here byte for byte
// (TestPluginUpgrade_TheConstantsAreTheShippedFiles): the binary that upgrades
// a plugin has no plugin directory of its own to copy them from. This file
// holds constants and nothing else, so nothing here is built when the package
// loads.

// PluginPgraphName is the name of pgraph's launcher in a plugin's bin, and
// what its binaries beside it are named after (pgraph-<goos>-<goarch>).
const PluginPgraphName = "pgraph"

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
#
# This runs on every tool call, and each command it starts is time the call
# waits: on macOS and Linux it starts one, uname, and the shell does the rest.
dir=${0%/*}
[ "$dir" = "$0" ] && dir=.
sys=$(uname -sm)
case $sys in
	"Darwin "*) os=darwin ;;
	"Linux "*) os=linux ;;
	*) os=$(uname -s | tr '[:upper:]' '[:lower:]') ;;
esac
case $sys in
	*" x86_64" | *" amd64") arch=amd64 ;;
	*" arm64" | *" aarch64") arch=arm64 ;;
	*) arch=${sys##* } ;;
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

// PluginPgraphLauncher is plugin/bin/pgraph, byte for byte
// (TestPluginUpgrade_TheConstantsAreTheShippedFiles): the launcher the two
// pgraph entries of PluginHooksJSON run, which an upgrade writes at bin/pgraph
// whatever is there, and where nothing is: a copy from before pgraph shipped
// has none, and the hooks.json written beside it names one.
const PluginPgraphLauncher = `#!/bin/sh
# Two hook entries in hooks.json run this file, in the background: at
# session start and when Claude finishes a reply (Stop). It picks the platform
# graph's writer, pgraph, built for this machine, and replaces itself with
# it, so pgraph reads the payload Claude Code sent on stdin. The rashomon
# binary never starts it (it starts no process); Claude Code does, and the
# rashomon verbs read the files it writes under the repository's .pgraph.
#
# The release ships one binary per platform beside this launcher
# (scripts/build-plugin.sh). A platform with no binary here exits 0 with a
# note on stderr: a missing writer leaves the graph unknown, never a hook
# error.
dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd) || exit 0
os=$(uname -s | tr '[:upper:]' '[:lower:]')
case $(uname -m) in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) arch=$(uname -m) ;;
esac
bin="$dir/pgraph-$os-$arch"
if [ ! -f "$bin" ]; then
	echo "pgraph: this plugin has no build for $os-$arch, so no graph is written" >&2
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
