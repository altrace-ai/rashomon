---
name: xray
description: 'Write the rashomon X-Ray: one offline page of what the coding agents on this machine knew, were told and missed in this repository, with a page that draws its code graph. Use when the user says "rashomon xray", "x-ray this repo", "show me what my agents missed", "draw the code graph", or wants a picture of past sessions with no setup.'
---

It needs no store and no recording: it reads the sessions coding agents (Claude
Code, Codex, Cursor, Antigravity) already left on this machine for this
repository, and the code itself. It opens no connection.

1. The binary is `${CLAUDE_PLUGIN_ROOT}/bin/rashomon` — it ships with this
   plugin, so there is nothing to search for. Set `$RASHOMON` to that path.

2. Run it from the repository's root, and pass through any flag the user named:
   - default: `$RASHOMON xray` — writes `rashomon-xray.html`, and
     `rashomon-graph.html` beside it, in the working directory
   - somewhere else: `--out <file>`; its directory has to be there already
   - no graph page: `--explorer ""`
   - another repository: `--root <dir>`

   To draw the code graph alone, run `$RASHOMON graph view`. To ask who depends
   on one symbol, contract or table, run `$RASHOMON graph impact <name>`.

3. Show the line it prints. It names the page to open, and the command opens
   nothing itself: tell the user to open that file in a browser. If it says no
   session was found, the page shows the code alone; say so.

4. Say that both pages are files in their repository now. The graph page
   replays the session with the most edits, so it holds their requests and the
   agent's commands: they should read it before they share it, and leave both
   out of a commit unless they want them there.

For what one recorded session did, use `/rashomon:report`; for what keeps going
wrong and what to change, `/rashomon:diagnose`.
