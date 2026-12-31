package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/altrace-ai/rashomon/v2/internal/consent"
	"github.com/altrace-ai/rashomon/v2/internal/install"
	"github.com/altrace-ai/rashomon/v2/internal/safe"
	"github.com/altrace-ai/rashomon/v2/internal/selfguard"
	"github.com/altrace-ai/rashomon/v2/internal/store"
)

// autoWatchDetectedAgents is the last part of a bare `rashomon watch`, once
// Claude Code's install is in place: it discloses and answers each other agent
// this machine has whose files lack this install's entries. Unlike --agent all
// it says nothing of an agent that is not here, one whose files do not read, or
// one answered already, so a repeated watch prints what it always did. The
// question is a person's to answer, so where askConsent refuses an agent the
// others are left as they are and nothing is said: Claude Code's own install,
// which watch was run for, stands.
func autoWatchDetectedAgents(args []string, program func() (string, error), stdout io.Writer) error {
	yes, show, full, err := consentFlags(args)
	if err != nil || show || full {
		return err
	}
	p := detectedAgents(program)
	if len(p.agents) == 0 {
		return nil
	}
	var screen bytes.Buffer
	ans, err := askConsent("watch", agentScreen(agentAll, p.agents), yes, false, p.wt, &screen, consent.QuestionInstall)
	if selfguard.Refused(err) {
		return nil
	}
	if _, werr := screen.WriteTo(stdout); werr != nil {
		return werr
	}
	if err != nil {
		if err.Error() == nothingWritten {
			return nil
		}
		return err
	}
	if ans == nil {
		return nil
	}
	gate := startSignalGateHolding(os.Stderr)
	defer gate.stop()
	for _, a := range p.agents {
		if gate.heldSignal() != nil {
			break
		}
		one := agentsPlan{agents: []agent{a}, exe: p.exe, root: p.root}
		appliedID, err := one.apply(ans)
		if err != nil {
			fmt.Fprintf(stdout, "rashomon: %s left out: %v\n", a.shown, err)
			continue
		}
		fmt.Fprintf(stdout, "rashomon: answering %s (install %s) via %s\n", a.shown, appliedID, a.file)
		fmt.Fprintf(stdout, "rashomon: %s starts rashomon mcp from %s\n", a.shown, a.mcpFile)
		if a.approve != "" {
			fmt.Fprintf(stdout, "rashomon: %s\n", a.approve)
		}
	}
	if s := gate.heldSignal(); s != nil {
		return fmt.Errorf("%s arrived while watch was writing; it was held until the install above completed", s)
	}
	return nil
}

func startSignalGateHolding(stderr io.Writer) *signalGate {
	g := &signalGate{holding: true, ch: make(chan os.Signal, 2), done: make(chan struct{}), stderr: stderr}
	if !demoOwnsSignals.Load() {
		signal.Notify(g.ch, os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)
	}
	safe.Go(g.loop, func(error) { signal.Stop(g.ch) })
	return g
}

func detectedAgents(program func() (string, error)) (p agentsPlan) {
	root, err := store.DefaultRoot()
	if err != nil {
		return p
	}
	id, err := store.ReadInstallID(root)
	if err != nil {
		return p
	}
	exe, err := program()
	if err != nil {
		return p
	}
	all, err := agentsUnder(agentAll)
	if err != nil {
		return p
	}
	top, err := store.WorkTreeTop(root)
	if err != nil {
		return p
	}
	if top != "" {
		confirmed, err := store.RecordedRootInWorkTree(root)
		if err != nil {
			return p
		}
		if confirmed != top {
			p.wt = workTreeQuestion{root: root, top: top}
		}
	}
	p.exe, p.root = exe, root
	for _, a := range all {
		if !a.here() {
			continue
		}
		if _, changes, err := a.plan(install.Spec{Executable: exe, InstallID: id}); err == nil && changes {
			p.agents = append(p.agents, a)
		}
	}
	return p
}
