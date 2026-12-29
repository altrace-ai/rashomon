package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/altrace-ai/rashomon/v2/internal/regfile"
	"github.com/altrace-ai/rashomon/v2/internal/wrap"
)

// maxSnapshotBytes caps the snapshot JSON read by `wrap verify`.
const maxSnapshotBytes = 64 << 20

// errVerifyFailed signals a tampered test file, spec tamper, broken rule,
// inconclusive coverage, or bad snapshot seal after the receipt is printed.
type errVerifyFailed string

func (e errVerifyFailed) Error() string { return string(e) }

// wrapSnapshot implements `rashomon wrap snapshot --agent NAME`. It emits the
// sealed snapshot JSON on stdout (and the external seal digest on stderr) so
// zero new disk write sites (TRU-23) or subprocesses (TRU-40) are required.
func wrapSnapshot(args []string, stdout io.Writer) error {
	agent, err := parseSnapshotArgs(args)
	if err != nil {
		return err
	}
	o, withheld, err := wrapOptions("snap-" + strings.ToLower(rand.Text()))
	if err != nil {
		return err
	}
	snap, err := wrap.TakeSnapshot(o, agent, withheld)
	if err != nil {
		return err
	}
	if withheld != "" {
		fmt.Fprintln(os.Stderr, "rashomon:", withheld)
	}
	fmt.Fprintf(os.Stderr, "rashomon: snapshot seal: %s\n", snap.Seal)
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(snap)
}

func parseSnapshotArgs(args []string) (string, error) {
	agent := "cursor"
	seen := false
	for i := 0; i < len(args); i++ {
		if args[i] == "--agent" && i+1 < len(args) && args[i+1] != "" && !seen {
			i++
			agent = args[i]
			seen = true
			continue
		}
		return "", fmt.Errorf("unknown argument %q", args[i])
	}
	if !wrap.ValidAgent(agent) {
		return "", fmt.Errorf("%w: %q (want one of %s)", wrap.ErrUnknownAgent, agent, strings.Join(wrap.SupportedAgents(), ", "))
	}
	return agent, nil
}

// wrapVerify implements `rashomon wrap verify [--agent NAME] [--snapshot FILE|-] [--seal S] [--json]`.
func wrapVerify(args []string, stdin io.Reader, stdout io.Writer) error {
	agent, snapPath, expectedSeal, asJSON, err := parseVerifyArgs(args)
	if err != nil {
		return err
	}
	raw, err := readSnapshotInput(snapPath, stdin)
	if err != nil {
		return err
	}
	snap, err := wrap.ParseSnapshot(raw)
	if err != nil {
		return err
	}
	if agent == "" {
		agent = snap.Agent
	}
	o, postWithheld, err := wrapOptions("verify-" + agent + "-" + strings.ToLower(rand.Text()))
	if err != nil {
		return err
	}
	receipt, err := wrap.VerifySnapshot(o, snap, agent, expectedSeal, postWithheld)
	if err != nil {
		return err
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(receipt); err != nil {
			return err
		}
	} else {
		printVerifyReceipt(stdout, receipt)
	}
	return verifyOutcomeError(receipt)
}

func parseVerifyArgs(args []string) (agent, snapPath, expectedSeal string, asJSON bool, err error) {
	snapPath = "-"
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--agent" && i+1 < len(args) && args[i+1] != "":
			i++
			agent = args[i]
		case args[i] == "--snapshot" && i+1 < len(args) && args[i+1] != "":
			i++
			snapPath = args[i]
		case args[i] == "--seal" && i+1 < len(args) && args[i+1] != "":
			i++
			expectedSeal = args[i]
		case args[i] == "--json":
			asJSON = true
		default:
			return "", "", "", false, fmt.Errorf("unknown argument %q", args[i])
		}
	}
	if agent != "" && !wrap.ValidAgent(agent) {
		return "", "", "", false, fmt.Errorf("%w: %q (want one of %s)", wrap.ErrUnknownAgent, agent, strings.Join(wrap.SupportedAgents(), ", "))
	}
	return agent, snapPath, expectedSeal, asJSON, nil
}

func readSnapshotInput(snapPath string, stdin io.Reader) ([]byte, error) {
	if snapPath == "-" {
		b, err := io.ReadAll(io.LimitReader(stdin, maxSnapshotBytes+1))
		if err != nil {
			return nil, err
		}
		if len(b) > maxSnapshotBytes {
			return nil, errors.New("wrap: snapshot exceeds maximum size")
		}
		return b, nil
	}
	return regfile.ReadNoLink(snapPath, maxSnapshotBytes)
}

func printVerifyReceipt(stdout io.Writer, r wrap.VerifyReceipt) {
	fmt.Fprintf(stdout, "rashomon wrap verify (%s): %s\n", r.Agent, changedWords(r.Changes))
	fmt.Fprintf(stdout, "  seal: %v\n", r.SealValid)
	if r.Withheld != "" {
		fmt.Fprintf(stdout, "  withheld: %s\n", shown(r.Withheld))
	}
	fmt.Fprintf(stdout, "  before: %s\n", r.BeforeDigest)
	fmt.Fprintf(stdout, "  after:  %s\n", r.AfterDigest)
	if len(r.EditMarks) > 0 {
		fmt.Fprintf(stdout, "  edit_marks: %d file(s) flagged (tampered=%v)\n", len(r.EditMarks), r.Tampered)
		for _, m := range r.EditMarks {
			fmt.Fprintf(stdout, "    - %s: +%d skips, -%d assertions, -%d tests, +%d suppressions (unsure=%v, moved=%v)\n",
				shown(m.Path), m.AddedSkips, m.RemovedAssertions, m.RemovedTests, m.AddedSuppressions, m.Unsure, m.Moved)
		}
	}
	if len(r.RuleViolations) > 0 {
		fmt.Fprintf(stdout, "  rule_violations: %d\n", len(r.RuleViolations))
		for _, v := range r.RuleViolations {
			fmt.Fprintf(stdout, "    - %s (%s): %s\n", shown(v.Row), shown(v.Subject), shown(v.Reason))
		}
	}
	if len(r.UnknownRules) > 0 {
		fmt.Fprintf(stdout, "  unknown_rules: %d\n", len(r.UnknownRules))
	}
	if len(r.PartialRules) > 0 {
		fmt.Fprintf(stdout, "  partial_rules: %d\n", len(r.PartialRules))
	}
	if len(r.Limits) > 0 {
		fmt.Fprintln(stdout, "  limits:")
		for _, l := range r.Limits {
			fmt.Fprintf(stdout, "    - %s\n", shown(l))
		}
	}
	fmt.Fprintf(stdout, "  receipt_digest: %s\n", r.ReceiptDigest)
}

func verifyOutcomeError(r wrap.VerifyReceipt) error {
	var violated []string
	if !r.SealValid {
		violated = append(violated, "snapshot seal mismatch")
	}
	if r.SpecTampered {
		violated = append(violated, "trusted rule set changed during turn")
	}
	if r.Tampered {
		violated = append(violated, "assertion/test tampering detected")
	}
	if len(r.RuleViolations) > 0 {
		violated = append(violated, counted(len(r.RuleViolations), "rule violation"))
	}
	if len(violated) > 0 {
		return errVerifyFailed("wrap verify failed: " + strings.Join(violated, "; "))
	}
	var inconclusive []string
	if strings.HasPrefix(r.Withheld, notJudged) || strings.Contains(r.Withheld, "; post-turn: "+notJudged) {
		inconclusive = append(inconclusive, "untrusted or unreadable rules withheld")
	}
	if r.TreeIncomplete {
		inconclusive = append(inconclusive, "tree reading incomplete")
	}
	if r.MarksIncomplete {
		inconclusive = append(inconclusive, "test file marks unreadable or unsure")
	}
	if len(r.UnknownRules) > 0 {
		inconclusive = append(inconclusive, counted(len(r.UnknownRules), "unknown rule verdict"))
	}
	if len(r.PartialRules) > 0 {
		inconclusive = append(inconclusive, counted(len(r.PartialRules), "partial hold"))
	}
	if len(inconclusive) > 0 {
		return errVerifyFailed("wrap verify inconclusive: " + strings.Join(inconclusive, "; "))
	}
	return nil
}
