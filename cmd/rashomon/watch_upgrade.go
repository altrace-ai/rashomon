package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/altrace-ai/rashomon/v2/internal/disclose"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/settings"
)

// flagUpgradePlugin is watch's flag that upgrades the installed plugin and
// does nothing else of watch.
const flagUpgradePlugin = "--upgrade-plugin"

// upgradeAlone is the refusal of the flag with anything beside it. It is no
// watch: it shows no screen and asks no question, so a --yes or an --agent
// next to it would read as a consent or an install it never is.
const upgradeAlone = "watch " + flagUpgradePlugin + " takes no other arguments"

// cmdUpgradePlugin is `rashomon watch --upgrade-plugin` (contract C6 section
// 2.2 item 4): this binary takes the place of the installed plugin's recorder
// for this platform, bin/rashomon-<os>-<arch> under the plugin's directory,
// a pgraph binary beside this one (siblingPgraph) that of its pgraph, and the plugin's two launchers (bin/rashomon and bin/pgraph), its hooks.json
// and its manifest's version and description are brought to this build's
// (install.UpgradePlugin, which holds every write inside that directory), as is
// every other cached copy of the plugin Claude Code lists. An agent may run it
// for the person: it turns nothing on or off, and a stale copy is what they
// would ask it to fix. It writes no settings.json and no consent record: the
// entries are the plugin's own, and what a newer build does beyond the screen
// agreed to is the plugin route's to say at its next session start.
func cmdUpgradePlugin(rest []string, stdout io.Writer) error {
	return upgradePlugin(rest, install.Executable, stdout)
}

// upgradePlugin is cmdUpgradePlugin with the program to install given by
// exe, which a test names: install.Executable refuses a test's own binary.
func upgradePlugin(rest []string, exe func() (string, error), stdout io.Writer) error {
	if len(rest) > 0 {
		return errors.New(upgradeAlone)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	loc, err := settings.DefaultLocations(cwd)
	if err != nil {
		return err
	}
	program, err := exe()
	if err != nil {
		return err
	}
	res, err := install.UpgradePlugin(install.PluginUpgradeSpec{
		Locations:        loc,
		Executable:       program,
		PgraphExecutable: siblingPgraph(program),
		Version:          buildVersion(),
		Description:      disclose.PluginDescription,
	})
	if res == nil {
		return err
	}
	fmt.Fprintf(stdout, "rashomon: upgraded plugin %s (%s) and synced launcher %s\n", res.Key, res.Recorder, res.Launcher)
	if res.Pgraph != "" {
		fmt.Fprintf(stdout, "rashomon: upgraded its pgraph (%s)\n", res.Pgraph)
	}
	if res.Others > 0 {
		fmt.Fprintf(stdout, "rashomon: upgraded %d other cached %s of the plugin\n", res.Others, plural(res.Others, "copy", "copies"))
	}
	if res.Marketplace != "" {
		fmt.Fprintf(stdout, "rashomon: synced local marketplace plugin (%s)\n", res.Marketplace)
	}
	return err // one of the other copies was not written
}

// siblingPgraph is the pgraph binary in program's own directory, where
// install.sh and Homebrew put it, or "" where there is none to install: no
// regular file that reads there, or a script, which is what a plugin's
// bin/pgraph is. That launcher written over the binary it launches would
// start itself for ever.
func siblingPgraph(program string) string {
	name := install.PluginPgraphName
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(filepath.Dir(program), name)
	f, err := regfile.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close() //nolint:errcheck // read-only
	var head [2]byte
	if _, err := io.ReadFull(f, head[:]); err != nil || string(head[:]) == "#!" {
		return ""
	}
	return path
}
