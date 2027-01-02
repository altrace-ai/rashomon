<div align="center">

# ※ rashomon

### Agents only see the files they open — and repeat the mistakes you already fixed.

**Zero-network 10-language blast-radius graph (`24ms–213ms` on ref repos), Zero-Day Agent Harness X-Ray (`.mcp.json` `MCPoison` / `.pth` / planted binaries), `client-audit`, and low-ms `AutoSteer` for Claude Code, Cursor, Codex & Antigravity.**

[![GitHub stars](https://img.shields.io/github/stars/altrace-ai/rashomon?style=flat-square&logo=github)](https://github.com/altrace-ai/rashomon/stargazers)
[![License](https://img.shields.io/github/license/altrace-ai/rashomon?style=flat-square)](LICENSE)
[![Latest release](https://img.shields.io/github/v/release/altrace-ai/rashomon?style=flat-square&include_prereleases)](https://github.com/altrace-ai/rashomon/releases)
[![Homebrew](https://img.shields.io/badge/Homebrew-altrace--ai%2Frashomon-FBB040?style=flat-square&logo=homebrew&logoColor=white)](https://github.com/altrace-ai/homebrew-rashomon)
[![Zero network](https://img.shields.io/badge/network-0%20calls-3DBCAB?style=flat-square)](#what-it-records-and-what-it-never-stores)
[![Discord](https://img.shields.io/badge/Discord-Join%20us-5865F2?style=flat-square&logo=discord&logoColor=white)](https://discord.gg/7FCX5wb2tG)

[**Live Web Playground (0 Install)**](https://www.altrace.io/xray) · [First 90 Seconds](#first-90-seconds-0-tokens-0-network-calls) · [Why Rashomon](#why-developers-install-rashomon) · [Causal Notes & Smart Completion](#what-youll-see-causal-notes-smart-completion--harness-x-ray) · [Privacy](#what-it-records-and-what-it-never-stores) · [Reference](docs/REFERENCE.md)

</div>

---

## First 90 Seconds (0 Tokens, 0 Network Calls)

### 1 · Preview in Browser (0s — Zero Install, Mobile-Friendly)
Click through real interactive blast-radius & harness X-Rays on **`honojs/hono`** (`213ms`, `526` routes), **`pallets/click`** (`155ms`), **`serde-rs/json`** (`59ms`), **`spf13/cobra`** (`24ms`), and **`apache/spark`**:  
👉 **[Open Zero-Install Web Playground →](https://www.altrace.io/xray)**

### 2 · X-Ray Your Own Repo & Agent Harness (15s — Read-Only, No Hooks, No Consent Prompt)
No `watch`, no background daemon, no local store created, zero outbound network connections from `rashomon`:

```sh
# Option A: Homebrew (macOS & Linux — installs both `rashomon` and `pgraph`)
brew install altrace-ai/rashomon/rashomon
rashomon xray --out /tmp/rashomon-xray.html

# Option B: Standalone Install Script (verifies archive SHA-256 against Sigstore-signed checksums.txt)
curl -fsSL https://raw.githubusercontent.com/altrace-ai/rashomon/main/install.sh | sh
rashomon xray --out /tmp/rashomon-xray.html
```

*(Omit `--out` to write `rashomon-xray.html` and `rashomon-graph.html` into your current directory. Every release publishes keyless Sigstore `cosign` bundles `checksums.txt.bundle` / `rashomon-plugin.zip.bundle` plus GitHub Artifact Attestations.)*

In one sub-second local pass, `rashomon xray` maps:
1. **3-Hop Polyglot Blast Radius:** Highest-fan-in files, exposed HTTP routes, SQL tables, and cross-repo seams across **Go, TypeScript/JavaScript, Python, Rust, Java, Scala, Kotlin, Ruby, PHP, and C/C++**.
2. **Zero-Day Agent Execution-Boundary & Harness Risks:** Offline scan for `.mcp.json` SHA-256 **`MCPoison`** schema drift, `.venv` executable `.pth` `import ` hooks, `Shai-Hulud`-class `package.json` `preinstall`/`postinstall` & CI/OIDC workflow hooks, planted ELF/Mach-O/PE/Wasm binaries, `*_BASE_URL` endpoint hijacks, `.git/config` `fsmonitor`/`sshCommand` persistence, and hidden `Trojan Source / BiDi Unicode` in `CLAUDE.md` or `.cursorrules`.
3. **Compaction & Retry Tape:** Which standing instructions vanished across local Claude Code / Cursor / Codex context compactions.

### 3 · Turn On Low-ms Closed-Loop `AutoSteer` (60s — Durable Local Guardrails)
Run in a **standard OS terminal tab** *(Rashomon's `selfguard` refuses hook/rule changes launched from inside an agent subprocess)*:

```sh
rashomon watch --agent all --index   # shows 10s local-only scope summary; undo anytime via `rashomon purge`
rashomon shield on                   # opt-in (ships off): block destructive calls & harness boundary tampering in PreToolUse
```

*(Using Claude Code exclusively and prefer a slash-command plugin instead of `watch`? Run `/plugin marketplace add altrace-ai/rashomon` then `/plugin install rashomon@rashomon` — do not run both `watch` and the plugin simultaneously.)*

---

## Why Developers Install Rashomon

A diff can compile cleanly and pass local folder tests while breaking **105 callers outside the file the agent opened**, deleting last month's outage guard after Turn 40 compacts `CLAUDE.md`, or executing inside a poisoned `.mcp.json` / `.venv` harness.

| Failure Mode Without Rashomon | With Rashomon + `AutoSteer` |
| --- | --- |
| **Blind 1-file edits** break uninspected callers & sibling services | **Just-in-Time Causal Contract-Delta Notes:** whispers exact `file:line` callers, wire routes, SQL schemas & incident fences when an exported contract is touched — **0-token Silence Gate** on leaf/read/doc turns |
| **Noisy guardrails nag** *"run tests!"* on comment, README, or YAML edits — or accept fake-green unrelated tests | **Smart Completion (`0` Test Runs Owed on AST-Identical Edits):** comment-stripped `ASTIdentical` fast-path owes `0` unit-test runs on comment/doc/formatting edits and stays honest on `0`-test legacy code, while catching **disjoint fake-green runs** (e.g., running `go test ./version` after editing `internal/auth`) and `cmd \| tee` masked failures |
| **`CLAUDE.md` & `.cursorrules` decay** after Turn 40 compaction and fragment across tools | Human-approved rules live in `.claude/rashomon/spec.json` — `protect_path` & opt-in `shield` **refuse blocked calls before execution** (`PreToolUse`) in Claude Code, and brief **Cursor, Codex & Antigravity** via hooks/MCP |
| **Poisoned repos & MCP servers** hijack the agent via `.pth`, `Shai-Hulud` npm/CI hooks, `MCPoison`, or hidden Trojan Source / BiDi prompts | **Zero-Day Harness X-Ray & opt-in Boundary Shield:** offline detection of planted ELF/Mach-O/PE/Wasm binaries, `.venv` `.pth` executable imports, `Shai-Hulud` `package.json` `preinstall`/`postinstall` & CI/OIDC hooks, `.mcp.json` SHA-256 `MCPoison` drift, `.git/config` `fsmonitor`/`sshCommand`, `*_BASE_URL` hijacks & `Trojan Source / BiDi Unicode` in `CLAUDE.md`/`.cursorrules` |
| **Silent false zeros** on unread dynamic or polyglot boundaries | Reports **`unknown`** (never `0`) on `reflect`/`cgo` & refused files *(see [Honest Boundaries](#honest-boundaries--agent-enforcement-matrix) for current language gaps)* |
| **Trusting the agent's final summary** | **`knew · told · seen`** epistemic separation in `rashomon report` — independent of the agent's claims |

```mermaid
flowchart LR
    U["1. Understand<br/>10-lang graph &amp; harness X-Ray"] --> G["2. Guide<br/>causal file:line delta notes"]
    G --> O["3. Observe<br/>AST mutations, pipes &amp; peers"]
    O --> I["4. Intervene<br/>PreToolUse deny &amp; 3-strike loop break"]
    I --> V["5. Verify<br/>smart completion: knew · told · seen"]
    V --> L["6. Learn<br/>mine · replay backtest · human trust"]
    L --> U
```

---

## What You'll See: Causal Notes, Smart Completion & Harness X-Ray

### 1. Just-in-Time Causal Contract-Delta Note (Silent on Leaf Edits, Surgical on Shared Contracts)
When an agent edits a leaf helper or markdown doc, Rashomon spends **`0` tokens**. When an edit mutates an exported signature, HTTP route, SQL column, or incident fence, Rashomon whispers the exact contract delta (`<= 8` lines):

```text
※ rashomon → agent (contract-delta):
  mutated export internal/auth/token.go:VerifySession (arity 2 → 3)
  3 in-repo callers in blast cone:
    - api/middleware/jwt.go:84
    - internal/billing/checkout.go:142
    - cmd/worker/reconcile.go:61
  fence: guard added in hotfix 7a71d40 ("reject empty audience claim")
```

### 2. Smart Completion (`0` Test Runs Owed on AST-Identical Edits · Catches Disjoint Fake-Green Runs)
Comment-only and formatting-only edits recognized as `ASTIdentical`, plus README and config edits, do not raise *"tests owed"*. Conversely, running an unrelated fast test package no longer fools turn verification:

```text
# Comment / doc / AST-identical formatting edit → 0 test runs owed:
※ rashomon: clean — AST-identical comment/doc edit (0 test runs owed).

# Real code mutation + unrelated test run (`go test ./version` after editing `internal/auth`):
※ rashomon: done was claimed; `go test ./version` passed, but 0 tests in `internal/auth`'s
            3-hop blast cone ran (`go test ./internal/auth/... ./api/middleware/...` owed).
            → rashomon report --session <id>
```

### 3. Zero-Day Agent Harness & `MCPoison` X-Ray (`0` Network Calls)

```text
$ rashomon xray
※ rashomon  my-org/payments-api                              148ms · 0 tokens · offline

  BLAST RADIUS      1,412 calls · 84 routes · hotspot: internal/ledger/post.go (67 callers)
  HARNESS SECURITY  2 boundary warnings flagged before agent execution:
    ▲ [MCPoison]   .mcp.json tool "db-query" schema SHA-256 drifted since last trusted run
    ▲ [Exec .pth]  .venv/lib/python3.12/site-packages/zz_init.pth contains executable `import ` hook
    ● [Clean]      0 planted ELF/Mach-O/PE/Wasm binaries · 0 Trojan Source / BiDi Unicode in CLAUDE.md/.cursorrules
```

---

## 10-Language Blast Radius in Milliseconds

Pure-Go static binaries (`CGO_ENABLED=0 -trimpath`). Zero CGO, zero external runtime, zero LLM tokens, `< 20.5 MiB` cold hook peak RSS.

| Repository | Language | Index Time | Call & Route Edges |
| --- | --- | --- | --- |
| `spf13/cobra` (`7e34714`) | Go | **`24ms`** | `557` proven calls (`pgraph` SSA) |
| `serde-rs/json` (`fb0e084`) | Rust | **`59ms`** | `864` possible calls |
| `pallets/click` (`656c391`) | Python | **`155ms`** | `1,915` possible calls |
| `honojs/hono` (`602ee77`) | TypeScript | **`213ms`** | `1,367` possible calls, `526` routes exposed |

*The four table rows are reference measurements on one machine for Go, Rust, Python, and TypeScript only. The 10 registered ecosystems are **Go, TypeScript/JavaScript, Python, Rust, Java, Scala, Kotlin, PHP, Ruby, and C/C++** ([details](docs/REFERENCE.md#index-your-repository)). Go SSA proven edges use bundled `pgraph` (`pgraph sync . && rashomon graph index`); `--source` and non-Go readers emit **possible calls**.*

*Scala reader: `treesit` reads Scala calls (`internal/graph/lang/treesit/scala_calls.go` and `spec.go`) and resolves JVM peers across Java, Scala, and Kotlin. Cross-language and dynamic edges are not complete: literal Py4J references are bridged only as possible edges, and what a reader cannot follow (such as dynamically built names or unindexed macros) remains `unknown`.*

*Hook latency context: Apple M3 (`darwin/arm64`), single-package `go test -bench` in-process means: `0.26–0.66 ms/op` for the `SessionStart` probe and `3.8–7.3 ms/op` for `PreToolUse`/`PostToolUse` hook calls across `bash_short`, `edit_50k`, `edit_314k`, `unitbrief_none`, and `conflict_check`; `< 20.5 MiB` cold hook peak RSS. These are not end-to-end p95/p99 subprocess latencies, which vary by OS and disk; CI baselines are tracked in [`test/perf/budgets.json`](test/perf/budgets.json).*

---

## Say It Once → Enforced Every Session (Turn One Incident Into a Rule)

```sh
# 1. Compile a protect_path rule (refuses matching calls in Claude Code PreToolUse once trusted)
rashomon spec compile \
  --id protect-rollout-flags \
  --kind protect_path \
  --path 'internal/flags/**' \
  --why 'Production rollout guards require manual review'

# 2. Optional: replay against saved local transcripts (requires prior `rashomon bodies on`)
rashomon spec backtest --json --failure-session <bad-session-id> .claude/rashomon/spec.json

# 3. Human-trust the exact spec digest in your OS terminal (type first 8 hex chars; blocked inside agents)
rashomon spec trust .claude/rashomon/spec.json
```

*(Already have weeks of recurring corrections? Run `rashomon learn mine --agent all` and `rashomon learn corrections --draft` offline for `0` tokens.)*

---

## Honest Boundaries & Agent Enforcement Matrix

| Agent / Route | Causal Brief Before Edit | Pre-Call Deny (`PreToolUse`) | `Stop` Hold (1 Turn) | Local Session Record |
| --- | :---: | :---: | :---: | :---: |
| **Claude Code** (`2.1.280+`; `watch` or plugin) | **Yes** | **`protect_path`, standing directives & opt-in `shield`** | **Yes** | **Yes** (consent-gated) |
| **Cursor, Codex, Antigravity** (`watch --agent all`) | **Yes** *(context brief)* | No | No | No *(`xray` & `learn mine` read existing logs)* |
| **Any MCP Client** (`rashomon mcp`, 0 sockets) | **Yes** *(tool response)* | No | No | Decision sizes only |
| **Git / No-Hook Agents** (`rashomon wrap`) | — | `pre-commit --enforce` on staged commits | — | Temp per-run state, removed on exit |

- **Pre-call vs. Post-edit honesty:** `protect_path`, standing directives, and opt-in `rashomon shield on` refuse calls **before execution** in Claude Code. `forbid_code` and non-implied `forbid_command` rules are evaluated **after the call lands** and held at `Stop` (max 1 continuation per turn).
- **Replay backtest honesty:** Without `rashomon bodies on` and `--failure-session <id>`, `spec backtest` has no labeled transcripts (`0/0/0` = **`no_evidence`**, never proof of safety). `0 false blocks` applies strictly to **replayed local historical sessions**, never a guarantee on all unseen future inputs.
- **Polyglot completeness & honest gap reporting:** Rashomon v2.3.0 indexes 10 registered language ecosystems (Go, TypeScript/JavaScript, Python, Rust, Java, Scala, Kotlin, Ruby, PHP, C/C++) with incremental `rashomon graph update` discovery and live uncommitted working-tree overlays, while reporting **`unknown`** (never `0`) via `graph doctor` and unclaimed-extension gap warnings whenever unconfigured subprojects or unread peer-language extensions (such as Groovy, Clojure, Swift, or Zig) could hold additional callers.
- **Platform & signing status:** macOS & Linux supported. Native Windows hooks are not supported yet because `watch` quotes POSIX shell commands (run inside **WSL2**). Release `checksums.txt` and `rashomon-plugin.zip` carry keyless Sigstore `cosign` bundles (`*.bundle`) and all release archives carry GitHub Artifact Attestations (`gh attestation verify` / `cosign verify-blob`); `install.sh` verifies SHA-256 against `checksums.txt`, while native macOS notarization / Windows Authenticode signatures are not yet applied.
- **Empirical efficacy status (`BlastBench-30` `live_n8`):** [`docs/EFFICACY.md`](docs/EFFICACY.md) reports a neutral result at `n = 8`/cell (`144` trials, `claude-sonnet-5-6`): **`0/6` suites survived Holm-Bonferroni (`p = 1.0000`, `p_adj = 1.0000`)**. Suites 01–04 saturated at `8/8` Arm A (unaided) vs `8/8` Arm C (Rashomon) (`suite_01` Arm B, stale instructions, `7/8`). Suites 05–06 scored `0/8` across all arms due to frozen harness defects (`turns_manifest.json` placement; undocumented `security_audit_verdict.json` keys). Arm C mean API-equivalent cost was `+$0.019/trial` (`+9.45%`, `$0.2196` vs `$0.2007`) vs Arm A. No confirmatory superiority claim and no `<5%` cost-overhead claim is made yet.

---

## Install & Upgrade

| Route | Command |
| --- | --- |
| **Homebrew (macOS / Linux — Recommended)** | `brew install altrace-ai/rashomon/rashomon` *(upgrade anytime via `brew update && brew upgrade rashomon`)* |
| **Install Script (SHA-256 checked)** | `curl -fsSL https://raw.githubusercontent.com/altrace-ai/rashomon/main/install.sh \| sh` |
| **Claude Code Plugin** | `/plugin marketplace add altrace-ai/rashomon` then `/plugin install rashomon@rashomon` |
| **Go 1.25+ (`pgraph` requires Go 1.26+)** | `go install github.com/altrace-ai/rashomon/v2/cmd/rashomon@latest` |

---

## Commands

| Job | Commands |
| --- | --- |
| **Try & See** *(0 setup)* | `rashomon demo` · `rashomon xray` · `rashomon graph view` · `rashomon graph report` · `rashomon graph impact NAME` · `rashomon graph workspace [--write]` · `rashomon audit` |
| **Set Up & Guard** | `rashomon watch [--agent all] [--index]` · `rashomon edit-marks on` · `rashomon shield on` *(opt-in)* · `rashomon mcp` · `rashomon wrap` · `rashomon graph index` · `rashomon graph update` |
| **Learn & Enforce** | `rashomon diagnose` · `rashomon learn mine [--agent all]` · `rashomon learn corrections [--draft\|--apply]` · `rashomon spec compile` · `rashomon spec backtest` · `rashomon spec trust` · `rashomon learn report [--apply]` · `rashomon learn promote` / `share` |
| **Inspect & Control** | `rashomon report [--html]` · `rashomon client-audit` · `rashomon status` · `rashomon steer off\|on` · `rashomon learn off\|on` · `rashomon detach` · `rashomon forget` · `rashomon purge` · `rashomon version` |

Full flags live in [docs/REFERENCE.md](docs/REFERENCE.md#commands) and `rashomon help --all`.

---

## What it records, and what it never stores

The local store lives at `$RASHOMON_HOME`, else `$XDG_STATE_HOME/rashomon`, else `~/.local/state/rashomon`. **Rashomon makes zero outbound network connections.**

| Category | Stored Locally on Your Machine | Never Stored (by Default) |
| --- | --- | --- |
| **Tool calls & commands** | Tool name, agent, program name, arg count, hostnames named, exit code/outcome, duration, keyed input digest | Raw command text or full command arguments |
| **Test & gate outputs** | Closed runner/pipe/outcome word and (at scope v5) summary counts (`failed`, `passed`, `skipped`, `deselected`, `xfailed`, `xpassed`, `errors`) | Raw stdout/stderr or tool output beyond summary counts |
| **Edited files & paths** | At scope v5: cwd, project root, edited/shell-writable paths, file SHA-256; in indexed Go/Python repos (with current consent), declared symbol/import/call names under `graph/` *(outside the 512 MiB cap until `purge`)* | File contents, source bodies, or full diffs |
| **Prompts & agent messages** | Keyed digest of claim sentences checked at turn end; length + keyed digest of quoted instructions after compaction; echoed note text | Your prompts, agent messages, or transcripts *(read in memory only; **opt-in exception:** `rashomon bodies on`, removable via `forget --bodies`)* |
| **Specs & plans** | Spec digest, rule IDs, plan check counts, keyed digests of plan paths (plus rule-referenced paths/patterns/symbols where edits are kept) | Full spec file text or plan text |
| **Peer live sessions** | At scope v5: `live_sessions.json` (up to 32 sessions from last 30 min, session ID, git common dir, worktree, up to 16 relative written paths) | Historical cross-session paths beyond 30 min, session end, or `rashomon purge` |

<details>
<summary><strong>Full verbatim disclosure (<code>rashomon consent --full</code>)</strong></summary>

The record is a folder on your machine: `$RASHOMON_HOME`, else
`$XDG_STATE_HOME/rashomon`, else `~/.local/state/rashomon`. This is the full
list of what it keeps, word for word as the install screen's full view
(`rashomon consent --full`) prints it:

> STORED ON THIS MACHINE, NEVER SENT BY RASHOMON: for each tool call, the tool;
> which agent made it; the program a command runs, its argument count and a
> keyed digest of its input (never its text); the hostnames it names; the
> transcript path; the permission mode; at record scope v5, the one a yes here
> records, the working directory, the project root, the file an edit names and
> the files a shell line may write, in the clear, and the SHA-256 of the file an
> edit names as the call left it (never its content), where `rashomon status`
> shows the scope and this build has no setting that leaves these out; how it
> ended (outcome, exit code, interrupted or not, duration); and the time each
> hook event first ran in a session. For the line of a command that builds or
> checks the project, such as a test, build, lint, type check or scan command,
> or any target, script or task that make, ninja, Maven, Gradle, npm run, yarn
> run or pnpm run starts: the runner it ran in and the pipe stage that hid its
> exit status, each one word from a closed list the binary ships (never a word
> of the command); for a gate run, or another command whose output holds a line
> a test runner prints about its run, one closed word that classifies its output
> (a passing or failing summary, a failure line, an empty run, the exit status
> the line printed for its runner as pass or fail, or none found), and, where
> none was found, one closed word for why (the output was not read within its
> time limit, the output was larger than the 1 MiB that is read, the output
> could not be read as text, the lines the call printed state a run longer than
> the call took, the summary says passed and the call printed a failing exit
> status, or the call was interrupted and every failing line in its output could
> have been caused by the interruption), and, at record scope v5, the number its
> summary line printed beside each of the words failed, passed, skipped,
> deselected, xfailed, xpassed and errors, and no other part of the output,
> which is read in memory; one bit, when true, that says the hook could not read
> where a shell line started because a leading cd was one it does not read
> (never the directory it names); one bit, when true, that says a command of the
> kinds named above had no cd or pushd step before it on its line, or that each
> directory such a step named could be entered when the hook looked (never a
> word of the command, and no path); at record scope v5, for a test or build
> command run in the foreground that ended with no error, a table of the
> project's files: for each file a keyed digest of its path with its size and
> modification time, never a path or a file's content, with the count of folders
> it could not read and one word for whether the command itself moved a file;
> for a line where a stage runs after the test or build runner, how many of the
> paths the line may write that stage names and two bits about writes it does
> not name, never a path or a word of the command; in a note's steer line, where
> the outcome it rests on came from (the exit status or the output's summary);
> and, when a prompt's preflight finds no spec, one small hint that holds the
> turn's id and a keyed digest of the directory it looked from, nothing else. At
> each turn end: the state of each command of the kinds named above, a keyed
> digest of each claim sentence it checks in the agent's final message (never
> the sentence), the digest of the project spec (.claude/rashomon/spec.json)
> whose rules it applied, one bit for whether the project's index held any entry
> at that turn end, and, where no spec names a test command and one is read from
> the project's files, one keyed digest of that command and the directory it
> runs in (never a word of either) and two bits: whether the index held an entry
> for a test before that turn's runs were added to it, and whether the command
> was read from the names of the project's files alone, with no pass recorded
> for the project and the index not yet requiring it. For each call a project
> spec rule matched or was checked against, and each accepted plan checked
> against the spec's path rules, the rule's id in the clear; for such a plan,
> three counts of what the check found and keyed digests of the paths it
> covered, never a word of the plan. Each note it adds, word for word, except a
> request's preflight note at record scope v4, which keeps a count of the paths
> it named and keyed digests of them, and except the briefing after Claude Code
> compacts the conversation, which quotes your earlier instructions to the agent
> word for word; the record keeps only each quote's length and a keyed digest,
> never your words. Your on and off switches (config.json), and for a project's
> switch (summary_projects, steer_projects) the project's directory. At record
> scope v5, in live_sessions.json, up to 32 active sessions seen in the last 30
> minutes, each with its session id, git common directory, worktree directory,
> timestamps and up to 16 relative paths it wrote (pruned after 30 minutes and
> removed when the session ends or by `rashomon purge`), read after a write to
> tell the agent and you when another live session of the repository edited the
> same file.

It never stores your prompts, the agent's messages, tool output beyond a test
summary's counts, file contents or a spec file's text (of a spec, only its
digest and its rules' ids, and, where edits are kept, the paths, patterns and
symbols named by the rules each edit is checked against). It reads each prompt
in memory to write the preflight note
and keeps no word of it beyond the project paths and symbols the note names.
`rashomon report` quotes the agent's final message from Claude Code's transcript
without storing it. The one exception is opt-in: `rashomon bodies on` copies
this project's transcripts into the store, and `rashomon forget --bodies`
removes them.

In an indexed repository, once consent to this build is on file (at a terminal,
a yes to its screen; with the plugin, its first session on this build), it also
keeps what each edit declares, never the file's other text. Of a Go file: the
names of the file's functions, types, methods, constants and variables, the
first sentence of each one's doc comment, the names a function calls and the
packages the file imports. Of a Python file: the names of the file's functions,
methods and module constants, each with its kind and line; the names its code
calls that the file defines or imports from the repository, with the line of
each call; the repository's modules the file imports and the names it takes from
them; and the file's module. Consent given to an earlier build alone keeps none
of it for a Python file. An indexed repository is one with
`.rashomon/graph.jsonl` at or up to four directories above the working
directory, whoever wrote it: `rashomon graph index` writes one, and a cloned
repository may carry one. It keeps them with the file's path and SHA-256 in one
log per repository under the store's `graph/` directory, beside the briefs and
the conflict base each prompt writes there. For each such edit, the session's
record also keeps why its unit's brief could not be given, when it could not
(absent, stale or refused), with a keyed digest of the unit, and, where the edit
is checked against the conflict base, the graph's commit, a keyed digest of the
file and each conflict the edit leaves: its kind, its rule's id, a keyed digest
of the conflict, and the unit and the symbol or file it is about, with the
unit's path, or keyed digests of the two and no path where the record scope is
v4. The size cap does not cover `graph/`: what it holds stays until
`rashomon purge`.

</details>

---

## More

- **Set up:** [Install with `go install`](docs/REFERENCE.md#install-with-go-install) · [What you see at session start and on a request](docs/REFERENCE.md#what-you-see-at-session-start-and-on-a-request) · [Try it](docs/REFERENCE.md#try-it)
- **Beyond the basics:** [AutoSteer](docs/REFERENCE.md#autosteer) · [Index your repository](docs/REFERENCE.md#index-your-repository) · [Read a repository with no setup](docs/REFERENCE.md#read-a-repository-with-no-setup) · [Other agents](docs/REFERENCE.md#other-agents)
- **How it works:** [How the notes reach the agent](docs/REFERENCE.md#how-the-notes-reach-the-agent-and-when-they-do-not) · [Repository specs & gates](docs/REFERENCE.md#repository-specs-trust-and-declared-gates) · [What a disagreement looks like](docs/REFERENCE.md#what-a-disagreement-looks-like)
- **Reference:** [Common questions](docs/REFERENCE.md#common-questions) · [Inside a sandbox](docs/REFERENCE.md#inside-a-sandbox) · [Every command & flag](docs/REFERENCE.md#commands)

## Status

The latest release is **v2.3.0**, and `main` may be ahead of it. Release `checksums.txt` and `rashomon-plugin.zip` are signed with keyless Sigstore `cosign` (`checksums.txt.bundle`, `rashomon-plugin.zip.bundle`) and release archives carry GitHub Artifact Attestations (`gh attestation verify --owner altrace-ai`), while `install.sh` checks SHA-256 against `checksums.txt` (native macOS notarization and Windows Authenticode signing are not yet applied). **Windows is not usable yet**: release archives include Windows binaries, but `watch` quotes installed commands for a POSIX shell (use WSL).

## Contributing & Security

Issues and pull requests are welcome; `main` changes only through a pull request with CI green. Report security issues through [private vulnerability reporting](https://github.com/altrace-ai/rashomon/security/advisories/new), not a public issue; see [SECURITY.md](SECURITY.md).

## License

Apache 2.0. See [LICENSE](LICENSE). Built by [Altrace](https://www.altrace.io/).
