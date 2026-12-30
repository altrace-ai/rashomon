package main

import (
	"encoding/json"
	"fmt"
	"io"
)

// verbNamed is the command a person types that run's switch does not list
// case by case, nil for none: its default branch looks a name up here, so a
// new verb costs main.go no line (Law 10's ratchet on main.go). A switch
// rather than a map, which every hook entry would build at start-up.
func verbNamed(name string) func(args []string, stdout io.Writer) error {
	switch name {
	case "diagnose":
		return cmdDiagnose
	case "status":
		return cmdStatusVerb
	case "lessons":
		return cmdLessons
	case "summary":
		return cmdSummary
	case "edit-marks":
		return cmdEditMarks
	case "shield":
		return cmdShield
	case "steer":
		return cmdSteer
	case "measure":
		return cmdMeasure
	case "scorecard":
		return cmdScorecard
	case "why":
		return cmdWhy
	case "audit":
		return cmdAudit
	case "demo":
		return cmdDemo
	case "xray":
		return cmdXray
	case "wrap":
		return cmdWrap
	case "mcp":
		return cmdMCP
	case "client-audit":
		return cmdClientAudit
	}
	return nil
}

// Tiered usage sections for `rashomon help --all` (C6 section 2.2 item 2):
// Tier 1 (install, status & switches), Tier 2 (read-only audit & diagnostics),
// and Tier 3 (rules, learning, graph & agent integrations), keeping main.go's
// usage under Law 10's shrink-only ratchet.
const tier1SwitchUsage = summaryUsage +
	steerUsage +
	shieldUsage +
	editMarksUsage

const tier2Usage = reportUsage +
	xrayUsage +
	diagnoseUsage +
	spendUsage +
	auditUsage +
	measureUsage +
	measurePairUsage +
	measureGuardrailsUsage +
	scorecardUsage +
	whyUsage +
	digestUsage +
	receiptUsage +
	clientAuditUsage

const tier3AgentUsage = mcpUsage +
	wrapUsage +
	shareUsage

const verbUsage = tier1SwitchUsage +
	tier2Usage +
	lessonsUsage +
	tier3AgentUsage +
	demoUsage

const digestUsage = `  rashomon digest [--session S] [--prompt P] [--last-assistant-message TEXT]
                  [--stdin]
                               render one turn's projection as JSON: what one
                               prompt_id recorded, read-only and never larger
                               than 8 KiB; --session and --prompt default to
                               the most recent session and its most recently
                               started turn. --stdin reads a JSON payload
                               ({"last_assistant_message": "..."}) from
                               stdin for the final message instead of the
                               flag; omitted by default, because reading
                               stdin unless told to is how a caller that
                               never closes its pipe gets hung forever.
`

const spendUsage = `  rashomon spend [--days N] [--json]
                               estimate what the last N days (default 30, at
                               most 36500) of Claude Code usage would cost at
                               API list prices, from Claude Code's own
                               transcripts: by agent, model, token kind and
                               session, cache re-written after a gap,
                               refusals by category and model, retry
                               attempts and pre-output refusals in tokens
                               (out of the total, the cost unknown), the
                               responses a fallback model served, and the
                               spend in turns with a failed call the
                               summary never mentioned, over the transcripts
                               its records name (the sessions holding the
                               not-covered spend named); the totals read usage
                               fields only; the silent-failure line also
                               decodes, in memory, the text blocks of every
                               assistant line of each recorded turn with a
                               failed call, keeping only the last, and the
                               content block types (never the text) of user
                               lines with no promptId; a subagent's spend is
                               tied to its turn by the promptId on its own
                               transcript's user lines, and a sidechain
                               response in the main transcript counts toward
                               the prompt before it (a sidechain user line
                               does not end the tie); a response after a line
                               that cannot be decoded (any in a subagent
                               transcript; in the main transcript, unless it
                               is a sidechain line) is not counted; a failed
                               turn with no final message to judge is counted
                               as not checked, never as clean;
                               writes nothing
`

const shareUsage = `  rashomon share build outcomes --out FILE
                               counts of the notes rashomon gave the agent,
                               by pattern, any under 5 as <5: printed in full
                               with its sha256, then written to FILE (0600);
                               needs rashomon consent share.outcomes

`

const lessonsUsage = `  rashomon lessons [--json]      list this project's lessons by tier, proven
                               first, each with the day it entered and its
                               fires; a ledger written by anything but
                               rashomon is said quarantined first

`

// jsonFlag reads a verb's arguments, of which --json is the only one.
func jsonFlag(args []string) (bool, error) {
	for _, a := range args {
		if a != "--json" {
			return false, fmt.Errorf("unknown argument %q", a)
		}
	}
	return len(args) > 0, nil
}

// printJSON is a verb's --json: one object, indented as report's is.
func printJSON(stdout io.Writer, v any) error {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
