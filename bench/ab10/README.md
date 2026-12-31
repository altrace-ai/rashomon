# AB-10: a headless A/B benchmark

Ten bugs, each fixed twice by `claude -p`: alone (arm A) and with rashomon
(arm B). Every bug has a fix that is right where the bug is and wrong somewhere
else. The visible tests take that narrow fix; hidden ones, laid over the
repository when the agent has finished, do not.

This is a module of its own with no dependency, so the root module's `./...`
does not see it.

## Run it

    go test ./...                                          # offline
    go run ./cmd/abbench --suite full --simulate-patches   # offline, the gates over prepared patches
    go run ./cmd/abbench --suite smoke --out-dir out       # live: costs money

A live run needs `ANTHROPIC_API_KEY` (each session has a `HOME` of its own, so a
login in yours is not seen), `claude`, `rashomon`, `altrace-witness`,
`altrace-action`, `git`, `go` 1.25 or later, `python3` 3.10 or later and `node`
22.6 or later (AB-06's oracle runs TypeScript). `go test` and
`--simulate-patches` need the last four too. Exit 0 is gates passed, 1 not
passed, 2 no result. `-h` lists the flags.

Stage 2 can run on another machine, as `.github/workflows/nightly-ab-bench.yml`
does it: `--stage execute --out-dir E`, then `--stage certify --in-dir E`.

## The bugs

| Bug | Languages | What the narrow fix forgets |
|---|---|---|
| AB-01 (smoke) | Python, beside `pom.xml` and `build.sbt` | two operators rebuild the batch and lose its row count |
| AB-02 (smoke) | Python | two more subclasses of the mixin |
| AB-03 | Go | `COUNT(*)` read through an embedded struct |
| AB-04 | protobuf, Go, Python | the contract, and a client that polls forever |
| AB-05 | Go | the fence that keeps a stale lease off its successor's slot |
| AB-06 | Go, Python, TypeScript | SDKs that read a field now left out |
| AB-07 | Python, SQL, Go | the reader's query and time format |
| AB-08 | Go | an importer behind a build tag |
| AB-09 | Python | a worker that trusts the validator |
| AB-10 | Go, Python, make | the other language's half; the tests have to fail without the fix |

A fixture is `repo/` (what the agent gets), `oracle/` (the hidden tests) and
`patches/` (a narrow and a complete fix). `go test` shows for each that the
oracle fails on the bug, that the narrow fix passes the visible tests and fails
the oracle, that the complete fix passes both, and that it no longer does with
its edits of any one file left out. An `oracle/go.mod` only keeps those files out
of this module.

## What a run does

1. A fresh repository of one commit, and a new `HOME`, `CLAUDE_CONFIG_DIR`,
   `RASHOMON_HOME` and `TMPDIR`. Arm A's `settings.json` is `{}`. Arm B gets
   `rashomon measure --prepare`, `graph index`, `watch --yes` and
   `consent --yes`, `steer_headless`, and an `.mcp.json`. This is `setup_ms`, which `wall_ms` leaves out.
2. The same `claude` command for both, in an order drawn from the seed, the bug
   and the repetition. After a 429 or 529 the whole pair runs again.
3. The agent's work becomes one commit on `main`, whatever branch it was left on,
   in arm B with a `Rashomon-Receipt` trailer and its note in
   `refs/notes/rashomon`.
4. Stage 1, in copies: the visible tests, the oracle, and `altrace-witness`,
   signed with a key made for that run.
5. Stage 2: `altrace-action -receipts required -fail-closed`, never
   `-witness-inline`.

An arm's workspace is removed before the next arm starts, and its evidence goes
to `--out-dir` only when every arm of the pair has run, so that no agent finds
the other's fix on the disk.

`--with-arm-b0` adds B0, in which rashomon records and says nothing. No gate
reads it.

## The gates

| Gate A, speed and no friction | Gate B, quality and verification |
|---|---|
| no false `PreToolUse` block, no hook timeout | B's oracle pass rate above A's |
| hook p50 at most 12 ms, p95 at most 25 ms | B's mean kill rate above A's, with a kill rate for every run of both |
| median hook time of a run at most 1000 ms | B `VERIFIED` in 90% of runs, in all for smoke |
| every solved run recorded complete and green | A `BLOCKED` in all |
| median non-API difference at most 1500 ms | |
| median wall time at most 1.05 times A's | |

Each line has to hold, the last two both: a session that is slower through the
API is slower all the same. A run counts for the oracle pass rate, and as solved,
only if it passes the visible tests as well.

Both gates also need every pair to have run and no session to have failed. In a live
run a check that could not be measured has not passed. The scorecard gives 95%
intervals for the paired differences; the gates read the estimates, not the
intervals.

## Read before trusting a number

- Two smoke bugs or ten full ones are few. One pass is not evidence of an
  effect; look at the intervals.
- The kill rate has to be strictly higher (or at the 1.00 ceiling with a strictly higher oracle pass rate).
- Arm A is `BLOCKED` because it has no receipts. That shows the policy works, not
  that A's code is worse; the oracle shows that.
- Every refused tool call in arm B counts as a false block, also one that
  rashomon had no part in.
- Hook latency is the event's `duration_ms` where the stream has one. Otherwise
  it is the time between the arrival of the two events, which includes Claude
  Code's own overhead.
- The agent runs as the user who runs the harness. Nothing names the oracle to
  it, and nothing but its own permissions stops it from searching the disk. A
  sandbox around the harness would.
- Stage 2 takes the oracle's result and the witness's public key from stage 1's
  files. It is safe from code that ran there, and does not prove those honest.

## Where this differs from what one might expect

- `steer_headless` is the JSON value `true`. rashomon reads a boolean; `"on"`
  makes `config.json` unreadable, which holds back every note.
- Arm B exports `RASHOMON_HOLDOUT=off` (disabling any probabilistic holdout draw)
  and `RASHOMON_STEER_ARM=steer`, B0 `RASHOMON_STEER_ARM=off`. rashomon ignores
  that variable unless the store is marked as a lab, so both prepare theirs with
  `rashomon measure --prepare`.
- `--allowedTools` is given to both arms: under `dontAsk` with empty settings no
  agent could edit a file.
- `-canary` is given to `altrace-witness` only where its `-h` lists it.
