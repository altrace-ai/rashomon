package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/altrace-ai/rashomon/v2/internal/harness"
	"github.com/altrace-ai/rashomon/v2/internal/hook"
	"github.com/altrace-ai/rashomon/v2/internal/selfguard"
	"github.com/altrace-ai/rashomon/v2/internal/settings"
	"github.com/altrace-ai/rashomon/v2/internal/steer"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// steerEnv is the post's steer step's port, read from this process (card 2.3
// R1): the hook package reads no environment, so cmd does it here.
//   - The harness and surface are the host guard's identity, and the in-band
//     mirror is what Caps says that pair verifies.
//   - AI_AGENT carries the client's version (steer.ClientVersion reads it).
//   - CI set to anything is an unattended run.
//   - config.json's steer_headless is the person's switch over notes in a
//     session nobody watches, on unless they set it off (headlessOptIn). No
//     variable stands for it: a repository's committed settings can set one for
//     every session opened in it, and the switch is the person's alone.
//   - RASHOMON_HOLDOUT (hook.EnvHoldout) set to "on" draws the field holdout
//     where no spec's holdout object sets it, which is off by default, and
//     "off" skips the draw: the operator's two switches (card 2.5).
//   - RASHOMON_STEER_ARM (hook.EnvSteerArm) set to "off" or "steer" forces
//     the paired run's arm (card MEASURE1). It is honoured on a lab store
//     only (operatorArm), so it can never take the holdout's place on a
//     normal install.
//   - RASHOMON_STEER_LEVEL (hook.EnvSteerLevel) names one held pattern and
//     kind whose notes keep their own level (W-M3.4). It is read under a
//     forced arm only (operatorLevel), so it counts where the arm does.
//   - Consent is the steer_disclosure marker, never consent.json: the marker
//     is the hook path's view of it (D49, D84), which the SessionStart probe
//     keeps in step.
//   - ProjectDir and ManagedDir are specDirs'.
//   - Blast is the blast-radius read's port (blastPort, card ARCH-INLINE1).
func steerEnv(id harness.Identity, now time.Time, root string) hook.SteerEnv {
	return steerEnvFrom(id, now, root, promptProject{})
}

func steerEnvFrom(id harness.Identity, now time.Time, root string, proj promptProject) hook.SteerEnv {
	projectDir, managedDir := specDirs()
	arm := operatorArm(root)
	headless := headlessOptInFrom(id, root, proj)
	return hook.SteerEnv{
		HarnessID:    string(id.ID),
		Surface:      string(id.Surface),
		MirrorInBand: mirrorRead(id, headless),
		AIAgent:      os.Getenv("AI_AGENT"),
		CI:           os.Getenv("CI") != "",
		Headless:     headless,
		HoldoutOff:   hook.HoldoutOff(os.Getenv(hook.EnvHoldout)),
		HoldoutOn:    hook.HoldoutOn(os.Getenv(hook.EnvHoldout)),
		Arm:          arm,
		Level:        hook.SteerLevel(operatorLevel(arm)),
		Consent:      store.SteerDisclosureMarker,
		Now:          now,
		ProjectDir:   projectDir,
		ManagedDir:   managedDir,
		Plan:         planPort(),
	}
}

// headlessOptIn is whether this is a session nobody watches whose notes are on:
// the SDK surface (claude -p, an Agent SDK program) or a run under CI, with
// steer_headless not set off. Any other session is answered no before
// config.json is opened, so it pays nothing. A config.json that does not read
// answers no, and it clamps every note besides (hook.Post's steerOff).
func headlessOptIn(id harness.Identity, root string) bool {
	return headlessOptInFrom(id, root, promptProject{})
}

func headlessOptInFrom(id harness.Identity, root string, proj promptProject) bool {
	if id.Surface != harness.SurfaceSDK && os.Getenv("CI") == "" {
		return false
	}
	if proj.cfgRead {
		return proj.cfgErr == nil && proj.cfg.SteerHeadlessOn()
	}
	c, err := store.ReadConfig(root)
	return err == nil && c.SteerHeadlessOn()
}

// mirrorRead is whether the in-band mirror stands for this session: where
// harness.Cap verifies it, and with headless notes on, on the SDK surface and on
// one that could not be read. There the mirror's one gap is that nobody may read
// it, which steer_headless accepts; the note itself reaches the model, since
// P-TRU-1 sets each event's floor on a claude -p run (test/live/p-tru-1.sh). A
// harness Cap answers no for stays closed.
func mirrorRead(id harness.Identity, headless bool) bool {
	switch harness.Cap(id.ID, id.Surface, harness.CapMirrorInBand) {
	case harness.Yes:
		return true
	case harness.Unverified:
		return headless && (id.Surface == harness.SurfaceSDK || id.Surface == harness.SurfaceUnknown)
	}
	return false
}

// operatorArm is the operator's forced arm as the store at root lets it
// count. A repository's committed settings can set RASHOMON_STEER_ARM for
// every session opened in it, and every hook inherits it, so it is honoured
// only when root holds the lab marker `rashomon measure --prepare` writes
// (store.Lab, card MEASURE1). Elsewhere it reads as unset, with no print and
// no error, as hook.SteerArm already reads a value it does not know: a forced
// arm skips the holdout's draw, so on a normal store it would switch the
// holdout off. The marker is checked only when the variable names an arm, so
// an install without it pays nothing.
func operatorArm(root string) steer.Arm {
	arm := hook.SteerArm(os.Getenv(hook.EnvSteerArm))
	if arm == "" || store.Lab(root) {
		return arm
	}
	return ""
}

// operatorLevel is RASHOMON_STEER_LEVEL's value as arm lets it count: read
// under a forced arm only, which operatorArm gives on a lab store alone, so
// a repository's settings cannot let a held note through on a normal
// install, and an install with no forced arm makes no read. Both arms read
// it: the off arm makes the steer arm's decision and withholds only its
// effect, and a pair let through under one arm and held under the other
// would leave the paired run no control for that pair. Elsewhere it reads
// as unset, with no print and no error.
func operatorLevel(arm steer.Arm) string {
	if arm == "" {
		return ""
	}
	return os.Getenv(hook.EnvSteerLevel)
}

// armOff reports operatorArm as off for the store at root: every hook print
// is withheld from everyone and the records are written as in every arm (card
// MEASURE1), so the off arm differs from the steer arm only in what printed.
func armOff(root string) bool {
	return operatorArm(root) == steer.ArmOff
}

// specDirs is hook.DiscoverSpec's two directories from this process (card 3.1
// (c)): CLAUDE_PROJECT_DIR as claudeEnv reads it, and the managed-settings
// directory, under which the managed spec is rashomon/spec.json.
func specDirs() (projectDir, managedDir string) {
	return os.Getenv("CLAUDE_PROJECT_DIR"), settings.ManagedDir()
}

// The person's commands over the switches read above, `steer headless` and
// `steer continue-untested`; cmdSteer (verbs_steer.go) dispatches them.

// guardSteerSwitchOff refuses command, which turns one of the headless switches
// off, in an agent session, as steerSet's off is refused.
func guardSteerSwitchOff(why, command string) error {
	if s := selfguard.AgentSignal(os.Getenv); s != "" {
		return selfguard.Refusal(s, why, command, "written")
	}
	return refuseRecent(why, command, "written")
}

// onOff is args' switch and what follows it: nil where args do not open with
// one.
func onOff(args []string) (to *bool, rest []string) {
	if len(args) == 0 || args[0] != store.SwitchOn && args[0] != store.SwitchOff {
		return nil, args
	}
	on := args[0] == store.SwitchOn
	return &on, args[1:]
}

func switchedOff(to *bool) bool { return to != nil && !*to }

func onOffWord(on bool) string {
	if on {
		return store.SwitchOn
	}
	return store.SwitchOff
}

// steerHeadless is `steer headless [on|off] [--continue [on|off]]`: with no
// switch it says the state. --continue alone means on.
func steerHeadless(stdout io.Writer, args []string) error {
	to, rest := onOff(args)
	var cont *bool
	if len(rest) > 0 && rest[0] == "--continue" {
		if cont, rest = onOff(rest[1:]); cont == nil {
			on := true
			cont = &on
		}
	}
	if len(rest) > 0 {
		return fmt.Errorf("unknown argument %q", rest[0])
	}
	var change func(*store.Config)
	if to != nil || cont != nil {
		change = func(c *store.Config) {
			if to != nil {
				c.SteerHeadless = to
			}
			if cont != nil {
				c.ContinueHeadless = cont
			}
		}
	}
	return steerToggle(stdout, "steer "+strings.Join(append([]string{"headless"}, args...), " "),
		switchedOff(to) || switchedOff(cont), change, func(c store.Config) string {
			return fmt.Sprintf("steer headless: %s (claude -p, Agent SDK programs and CI); continue: %s (claude -p and Agent SDK programs)",
				onOffWord(c.SteerHeadlessOn()), onOffWord(c.ContinueHeadlessOn()))
		})
}

// steerUntested is `steer continue-untested [on|off]`: with no switch it says
// the state.
func steerUntested(stdout io.Writer, args []string) error {
	to, rest := onOff(args)
	if len(rest) > 0 {
		return fmt.Errorf("unknown argument %q", rest[0])
	}
	var change func(*store.Config)
	if to != nil {
		change = func(c *store.Config) { c.ContinueUntested = to }
	}
	return steerToggle(stdout, "steer continue-untested off", switchedOff(to), change, func(c store.Config) string {
		return "steer continue-untested: " + onOffWord(c.ContinueUntestedOn())
	})
}

// steerToggle says a switch's state in line's words, after change where there
// is one. The value set is written, on included, so it outlives a build whose
// default is the other. Where every note is off the line says so, since no
// switch here lifts that one.
func steerToggle(stdout io.Writer, command string, off bool, change func(*store.Config), line func(store.Config) string) error {
	if off {
		if err := guardSteerSwitchOff("the steer switch sets what your agent is told", command); err != nil {
			return err
		}
	}
	st, err := openStoreForRead()
	var c store.Config
	switch {
	case errors.Is(err, store.ErrNoStore) && change == nil:
		_, err = fmt.Fprintln(stdout, line(c)+"; nothing has been recorded here, so no switch is set")
		return err
	case errors.Is(err, store.ErrNoStore):
		return errors.New("nothing has been recorded here yet, so there is no store to hold the switch")
	case err != nil:
		return err
	case change == nil:
		c, err = store.ReadConfig(st.Root())
	default:
		c, err = store.UpdateConfig(st.Root(), change)
	}
	said := line(c)
	switch {
	case errors.Is(err, store.ErrConfigUnreadable) && change == nil:
		said = unreadableLine(st.Root(), err)
	case errors.Is(err, store.ErrConfigUnreadable):
		return unreadableConfigText(st.Root(), err)
	case err != nil:
		return err
	case c.SteerOffUser():
		said += "; every note is off until `rashomon steer on`"
	}
	_, err = fmt.Fprintln(stdout, said)
	return err
}
