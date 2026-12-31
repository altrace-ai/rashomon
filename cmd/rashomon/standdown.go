package main

import (
	"fmt"
	"io"
	"os"

	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/settings"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// standsDown reports whether this invocation was installed by another install,
// in which case it must write nothing at all.
//
// Two installs' entries can sit in one settings.json -- neither watch nor
// detach touches the other's -- and Claude Code runs both of them with one
// environment. Both therefore resolve the same store, and without this check
// every tool call is recorded twice. An invocation that names no install is
// from a command line written before this was read, and is handled as it
// always was.
//
// A settings entry of this install stands down too, saying nothing, where the
// Claude Code plugin records the same events: Claude Code runs both entries,
// and each tool call was declared, executed and steered twice
// (pluginRecords). events are the ones the invocation's command line serves,
// read from its arguments (entryEvents) where a caller gives none.
func standsDown(args []string, st *store.Store, stderr io.Writer, events ...string) bool {
	id := installArg(args)
	if id == "" {
		return false
	}
	if id != st.InstallID() {
		fmt.Fprintln(stderr, standDownLine)
		return true
	}
	if len(events) == 0 {
		events = entryEvents(args)
	}
	return pluginRecords(events)
}

// entryEvents is the hook events a probe or recap command line serves, by its
// words: one line serves both of the subagent events, and one both ends of a
// turn. InstructionsLoaded is an event of the settings install alone, which no
// plugin declares, so its line never stands down.
func entryEvents(args []string) []string {
	word := ""
	if len(args) > 0 {
		word = args[0]
	}
	switch {
	case word == store.PhaseStart:
		return []string{install.EventSessionStart}
	case word == store.PhaseEnd:
		return []string{install.EventSessionEnd}
	case word == probeSubagent:
		return []string{install.EventSubagentStart, install.EventSubagentStop}
	case word == probeInstructions:
		return []string{eventInstructionsLoaded}
	case recapPending(args):
		return []string{install.EventUserPromptSubmit}
	}
	return []string{install.EventStop, install.EventStopFailure}
}

// pluginRecords reports whether an enabled rashomon plugin records every one
// of events beside this process, which is not the plugin's own: Claude Code
// sets CLAUDE_PLUGIN_ROOT for a plugin's hook and not for a settings entry.
//
// The answer is read from disk, so a plugin enabled while a session runs is
// taken to record before that session has loaded it (/reload-plugins, or the
// next session). Whatever does not read leaves this entry recording: a call
// recorded twice costs less than one recorded by no one.
func pluginRecords(events []string) bool {
	if os.Getenv("CLAUDE_PLUGIN_ROOT") != "" {
		return false
	}
	project := os.Getenv("CLAUDE_PROJECT_DIR")
	if project == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return false
		}
		project = cwd
	}
	loc, err := settings.DefaultLocations(project)
	return err == nil && install.PluginActiveForClaude(loc, events...)
}
