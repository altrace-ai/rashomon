---
name: diagnose
description: 'Say what this project''s agent sessions keep getting wrong, what it cost, and which gate or rule would catch it. Use when the user says "rashomon diagnose", "why does my agent keep failing", "what keeps going wrong", "what should I change", or asks for repeated failures or missed gates.'
---

This command reads the sessions every coding agent left on this machine for
this project. As run here it writes nothing, opens no connection and spends no
tokens of its own.

1. The binary is `${CLAUDE_PLUGIN_ROOT}/bin/rashomon` — it ships with this
   plugin, so there is nothing to search for. Set `$RASHOMON` to that path.

2. Pick flags from what the user asked for, passing through any they named:
   - default: `$RASHOMON diagnose` — the last 30 days, text for a terminal
   - another window: `--days <n>`
   - another project: `--project <dir>`
   - machine-readable: `--json`
   - to share outside the team: `--redact` (takes out paths and addresses)

3. Show the output, and keep its own distinctions when reading it for the user:
   - A drafted gate or rule comes with two counts: how many past failures it
     catches, and how many clean sessions it would have stopped. Give both; the
     first without the second oversells it.
   - A draft is a proposal. Nothing applies until the user puts it in a spec
     and trusts it.

4. If the user wants the drafts as files, they run this, not you: it refuses an
   agent session, and a `!` line typed into Claude Code counts as one. Tell the
   user to run it in a terminal outside Claude Code, with `$RASHOMON` written
   out as the full path you set it to:

       $RASHOMON diagnose --out-pack <dir>

   It writes the drafts into that directory, where none may be yet. If it says
   a tool call naming rashomon was just recorded, that was yours: they wait two
   minutes and run it again.

For a rule from what the user themselves keeps turning back, use
`/rashomon:learn`.
