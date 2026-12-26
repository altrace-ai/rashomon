package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/altrace-ai/rashomon/v2/internal/selfguard"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// shieldUsage is the usage screen's lines for the shield verb.
const shieldUsage = `  rashomon shield [on|off] [--user]
                               say whether a call that empties a database that
                               is not on this machine, deletes live
                               infrastructure, approves a pull request for you,
                               edits a lockfile by hand or switches a module
                               boundary off is refused before it runs, or set
                               it for you, in every project (off unless set
                               on: the agent is told, and the call goes
                               ahead); on, it holds where notes reach your
                               agent, so not in a subagent, nor in claude -p
                               without steer_headless

`

// errNoProjectShield is the refusal of --project: config.json holds one shield
// for the person and none by project (store.Config.Shield).
var errNoProjectShield = errors.New("the shield has no switch per project: `rashomon shield on|off` sets it for you, in every project")

// shieldLine is the state in a line, as the hook reads it: on is exactly "on"
// (ShieldOn), and a switch the person set to anything else is told apart from
// the default.
func shieldLine(c store.Config) string {
	switch {
	case c.ShieldOn():
		return "shield: on (set by you, for every project)"
	case c.ShieldSwitchedOff():
		return "shield: off (set by you, for every project)"
	}
	return "shield: off (the default; no switch is set)"
}

// cmdShield is `rashomon shield [on|off] [--user]`: with no on or off it says
// the switch's state and writes nothing; with one it writes config.json's
// shield, which the hook reads at the next call.
func cmdShield(args []string, stdout io.Writer) error {
	project, words, err := switchScope(args)
	if err != nil {
		return err
	}
	for i, a := range words {
		if i > 0 || a != store.SwitchOn && a != store.SwitchOff {
			return fmt.Errorf("unknown argument %q", a)
		}
	}
	if project {
		return errNoProjectShield
	}
	if len(words) == 0 {
		return shieldState(stdout)
	}
	return shieldSet(stdout, words[0])
}

// shieldState prints the switch. A config.json that does not read refuses no
// call (shieldAnswer), so it is off, and the line says why.
func shieldState(stdout io.Writer) error {
	st, err := openStoreForRead()
	if errors.Is(err, store.ErrNoStore) {
		_, err = fmt.Fprintln(stdout, "shield: off (nothing has been recorded here, so no switch is set)")
		return err
	}
	if err != nil {
		return err
	}
	c, err := store.ReadConfig(st.Root())
	if errors.Is(err, store.ErrConfigUnreadable) {
		_, err = fmt.Fprintf(stdout, "shield: off (config.json is unreadable: %s; fix or delete %s)\n",
			safeText(store.ConfigReason(err)), safeText(filepath.Join(st.Root(), store.FileConfig)))
		return err
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, shieldLine(c))
	return err
}

// shieldSet writes the switch under the config lock. It is refused in an agent
// session as editMarksSet is: the agent whose call was refused must not be able
// to lift the refusal.
func shieldSet(stdout io.Writer, to string) error {
	const why = "the shield switch sets which of your agent's calls are refused"
	command := "shield " + to
	if s := selfguard.AgentSignal(os.Getenv); s != "" {
		return selfguard.Refusal(s, why, command, "written")
	}
	if err := refuseRecent(why, command, "written"); err != nil {
		return err
	}
	st, err := openStoreForRead()
	if errors.Is(err, store.ErrNoStore) {
		return errors.New("nothing has been recorded here yet, so there is no store to hold the switch")
	}
	if err != nil {
		return err
	}
	c, err := store.UpdateConfig(st.Root(), func(c *store.Config) { c.Shield = to })
	if errors.Is(err, store.ErrConfigUnreadable) {
		return unreadableConfigText(st.Root(), err)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, shieldLine(c))
	return err
}
