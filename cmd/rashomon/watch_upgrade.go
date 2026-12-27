package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/altrace-ai/rashomon/v2/internal/disclose"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/selfguard"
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
// and the plugin's two launchers (bin/rashomon and bin/pgraph), its hooks.json
// and its manifest's version and description are brought to this build's
// (install.UpgradePlugin, which holds every write inside that directory). It
// is a person's command: an agent session is refused before anything is read,
// as watch refuses one, since the file replaced is the program every hook of
// the plugin runs, and with no agent's variable set it is refused still while
// the store holds a recent call that names rashomon (refuseRecent), so an
// agent that cleared its variables replaces nothing either. It writes no
// settings.json and no consent record: the entries are the plugin's own, and
// what a newer build does beyond the screen agreed to is the plugin route's
// to say at its next session start.
func cmdUpgradePlugin(rest []string, stdout io.Writer) error {
	return upgradePlugin(rest, install.Executable, stdout)
}

// upgradePlugin is cmdUpgradePlugin with the program to install given by
// exe, which a test names: install.Executable refuses a test's own binary.
func upgradePlugin(rest []string, exe func() (string, error), stdout io.Writer) error {
	if len(rest) > 0 {
		return errors.New(upgradeAlone)
	}
	const why = "upgrading the installed plugin replaces its recorder binary"
	const command = "watch " + flagUpgradePlugin
	if signal := selfguard.AgentSignal(os.Getenv); signal != "" {
		return selfguard.Refusal(signal, why, command, "written")
	}
	if err := refuseRecent(why, command, "written"); err != nil {
		return err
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
		Locations:   loc,
		Executable:  program,
		Version:     buildVersion(),
		Description: disclose.PluginDescription,
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "rashomon: upgraded plugin %s (%s) and synced launcher %s\n", res.Key, res.Recorder, res.Launcher)
	return nil
}
