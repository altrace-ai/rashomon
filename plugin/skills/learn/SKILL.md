---
name: learn
description: 'Show what rashomon learned from past sessions: lessons, and rules drafted from what the user keeps stopping or turning back, with the commands that put them to work. Use when the user says "rashomon learn", "learn from my corrections", "stop making that mistake", "turn that into a rule", or asks which lessons are kept.'
---

The split matters here: you may read what was learned, and only the user may
make it count. What is kept becomes notes to you, so every command that writes
one refuses an agent session, and a `!` line typed into Claude Code counts as
one. Do not look for a way round a refusal.

1. The binary is `${CLAUDE_PLUGIN_ROOT}/bin/rashomon` — it ships with this
   plugin, so there is nothing to search for. Set `$RASHOMON` to that path.

2. Run what answers the question, and show the output. These only read:
   - `$RASHOMON learn corrections` — the acts the user stopped, refused or
     turned back, and the rule drafted for each one corrected in 3 sessions on
     2 days
   - `$RASHOMON learn corrections --draft` — those drafts as a spec file
   - `$RASHOMON lessons` — this project's lessons by tier
   - `$RASHOMON learn report` — each lesson's effect, and its interval

3. For what has to be written, hand the user the command to run in a terminal
   outside Claude Code, with `$RASHOMON` written out as the full path you set it
   to:
   - `$RASHOMON learn mine` — read this project's recent sessions. The commands
     above know only what it has read, so it comes first when they have nothing
     to show.
   - `$RASHOMON learn corrections --apply` — put the drafted rules into this
     project's `.claude/rashomon/spec.json`, beside what it holds. With
     `--local` they go into the user's own local spec, outside the repository.
   - `$RASHOMON spec trust` — show that spec and ask for the first 8 characters
     of its digest; `$RASHOMON spec trust --local` for the local one. Until
     then the rules reach nobody but the user, and any later edit to the file
     takes the trust away.
   - `$RASHOMON learn approve <id>` — let one lesson reach the agent, once the
     code it shows is typed back
   - for a rule of the user's own, in one line:

         $RASHOMON spec compile --id <id> --kind protect_path --path '<glob>' --trust

   If one says a tool call naming rashomon was just recorded, that was yours:
   they wait two minutes and run it again.

4. Do not write `.claude/rashomon/spec.json` yourself in place of `--apply`, and
   do not say a rule is active because it was written. It counts once the user
   says the trust ran.
