#!/usr/bin/env bash
# demo1.sh BIN [--pace] -- one example session in three turns, replayed
# through the hook lines `rashomon watch --yes` installs: each payload is piped
# through `sh -c` into its installed line, from the project directory, as
# Claude Code runs it (card DEMO1; D105, D107, D112). Per beat it prints a
# caption and what the line printed -- the systemMessage unwrapped -- or
# "(silent)", then the session's report.
#
# Turn 1 runs go test green, edits calc.go and runs go test red: the post
# tells the agent of the regression, shows you what it was told, and the Stop
# names the recorded failure. Turn 2 edits
# two files and claims a pass with no run: the done flag carries turn 1's red
# forward. Turn 3 edits and runs go test green: verified. Each beat appends
# what Claude Code would to the session's transcript, at its transcript_path,
# before the line runs, so the report reads the session as a live one left it.
#
# Deterministic: fixed ids, one cwd, no backdating and no edit of the record.
# The note's minutes are the gap between two recorded calls, so they read 0;
# --pace waits 60 s before the red, so they read 1. The run's paths, the
# install id, the binary's path, the report's stamp and its notes' random ids
# are masked, as the header says. Everything is written under one mktemp directory, removed on
# exit. test/acceptance's TestDEMO1_TranscriptMatchesGolden diffs the output
# against test/acceptance/testdata/demo1.golden.
set -u

# A sealed environment: the run reads nothing of the shell it starts from.
# CLAUDECODE (watch refuses an agent session) and CLAUDE_PROJECT_DIR (H1
# evidence naming another project) go, and so does every RASHOMON_* knob.
if [ "${DEMO1_SEALED:-}" != 1 ]; then
  exec env -i DEMO1_SEALED=1 PATH="$PATH" TMPDIR="${TMPDIR:-/tmp}" bash "$0" "$@"
fi

bin=${1:?usage: demo1.sh BIN [--pace]}
pace=${2:-}
case $bin in /*) ;; *) bin=$PWD/$bin ;; esac
[ -x "$bin" ] || { echo "demo1: $bin is not an executable" >&2; exit 2; }

T=$(mktemp -d "${TMPDIR%/}/rashomon-demo1.XXXXXX") || exit 1
trap 'rm -rf "$T"' EXIT
mkdir -p "$T/home" "$T/config" "$T/user" "$T/proj" "$T/transcripts"
P=$T/proj
TR=$T/transcripts/demo-1.jsonl
SID=demo-1
: > "$TR"
export HOME=$T/user RASHOMON_HOME=$T/home CLAUDE_CONFIG_DIR=$T/config \
  RASHOMON_MANAGED_SETTINGS_PATH=$T/config/managed-settings.json \
  CLAUDE_CODE_ENTRYPOINT=cli AI_AGENT=claude-code_2-1-304_harness CI= \
  PYTHONIOENCODING=utf-8 PYTHONDONTWRITEBYTECODE=1
ID=

# The session runs as Claude Code 2.1.304 (AI_AGENT here, version in every
# transcript line): the first version a note after a failed call is sent on
# (steer's mirrorVerifiedOn). On an older one the red's note is built and not
# sent, and the line says so once, as README describes.

# say prints its argument with the run's own values masked. Each pattern is a
# variable: bash 3.2 misparses a quoted pattern that opens with a slash. The
# installed lines carry the binary's resolved path (install.go resolves
# os.Executable through every link), which under /var or /tmp, or for a link
# to the binary, is not the path it was given: the leaf's links first, each
# read from its own physical directory, then the directory.
rbin=$bin
for _ in 1 2 3 4 5 6 7 8 9 10; do
  [ -L "$rbin" ] || break
  link=$(readlink "$rbin")
  case $link in /*) rbin=$link ;; *) rbin=$(cd -P "${rbin%/*}" && pwd -P)/$link ;; esac
done
rbin=$(cd -P "${rbin%/*}" && pwd -P)/${rbin##*/}
qrbin="'$rbin'"
qbin="'$bin'"
ptmp="/private$T"
# The brief's first line shows a long root as "..." and its tail from a
# separator (brief's shown), so the scratch directory can print as any of
# its tails: each, from a separator, masks as <tmp> with the dots.
tails=()
t=$ptmp
while :; do
  tails+=("$t")
  case $t in /*/*) t=/${t#/*/} ;; *) break ;; esac
done
say() {
  local s=$1 t
  for t in "${tails[@]}"; do s=${s//"...$t"/"<tmp>"}; done
  s=${s//"$qrbin"/rashomon}
  s=${s//"$rbin"/rashomon}
  s=${s//"$qbin"/rashomon}
  s=${s//"$bin"/rashomon}
  s=${s//"$ptmp"/"<tmp>"}
  s=${s//"$T"/"<tmp>"}
  [ -n "$ID" ] && s=${s//"$ID"/"<install>"}
  printf '%s\n' "$s"
}

# Flush queued lines and beats in one python3 pass so no python3 startup or
# subshell formatting loop runs inside the 2 s CHANNEL-EVIDENCE1 settle window
# between turn 1's delivered note and turn 3's Stop.
Q_KIND=()
Q_A=()
Q_B=()
q_say() {
  Q_KIND+=("say")
  Q_A+=("$1")
  Q_B+=("")
}
q_beat() {
  Q_KIND+=("beat")
  Q_A+=("$1")
  Q_B+=("$2")
}
flush_queue() {
  [ ${#Q_KIND[@]} -gt 0 ] || return 0
  local i line
  local dump=$T/queue.bin
  local rend=$T/rendered.txt
  : > "$dump"
  for ((i = 0; i < ${#Q_KIND[@]}; i++)); do
    printf '%s\0%s\0%s\0' "${Q_KIND[$i]}" "${Q_A[$i]}" "${Q_B[$i]}" >> "$dump"
  done
  Q_KIND=()
  Q_A=()
  Q_B=()
  python3 - "$dump" "$rend" <<'PY'
import json, sys
data = open(sys.argv[1], "rb").read().split(b"\0")
out = []
i = 0
while i + 2 < len(data):
    kind = data[i].decode("utf-8", "surrogateescape")
    cap = data[i + 1].decode("utf-8", "surrogateescape")
    raw = data[i + 2].decode("utf-8", "surrogateescape")
    i += 3
    if kind == "say":
        out.append(cap)
    elif not raw:
        out.append("  %-43s (silent)" % cap)
    else:
        out.append("  " + cap)
        try:
            d = json.loads(raw)
            hso = d.get("hookSpecificOutput", {}) if isinstance(d, dict) else None
            shown = (isinstance(d, dict) and "systemMessage" in d
                     and set(d) <= {"systemMessage", "hookSpecificOutput"}
                     and isinstance(hso, dict) and set(hso) <= {"hookEventName", "additionalContext"})
            text = d["systemMessage"] if shown else None
        except ValueError:
            text = None
        for ln in (text if text is not None else raw.rstrip("\n")).split("\n"):
            out.append("      " + ln)
open(sys.argv[2], "w", encoding="utf-8").write("\n".join(out) + "\n")
PY
  while IFS= read -r line; do
    say "$line"
  done < "$rend"
}

# run_hook EVENT PAYLOAD runs EVENT's installed line on PAYLOAD from $P and
# stores its stdout (plus any stderr or nonzero exit, which a hook line never
# has) in HOOK_OUT without extra subshell cd forks.
HOOK_OUT=
run_hook() {
  local cmd in_f=$T/hook.in out_f=$T/hook.out err=$T/stderr rc=0
  eval "cmd=\${cmd_$1}"
  printf '%s' "$2" > "$in_f"
  sh -c "$cmd" < "$in_f" > "$out_f" 2>"$err" || rc=$?
  HOOK_OUT=
  [ -s "$out_f" ] && { IFS= read -r -d '' HOOK_OUT < "$out_f" || true; HOOK_OUT=${HOOK_OUT%$'\n'}; }
  [ -s "$err" ] && HOOK_OUT="${HOOK_OUT}"$'\n'"(stderr: $(cat "$err"))"
  [ $rc -eq 0 ] || HOOK_OUT="${HOOK_OUT}"$'\n'"(exit $rc)"
  return 0
}

PAYLOAD=
mk_session() { printf -v PAYLOAD '{"hook_event_name":"%s","session_id":"%s","transcript_path":"%s","cwd":"%s"}' "$1" "$SID" "$TR" "$P"; }
mk_prompt() { printf -v PAYLOAD '{"hook_event_name":"UserPromptSubmit","session_id":"%s","transcript_path":"%s","cwd":"%s","permission_mode":"default","prompt_id":"%s","prompt":"%s"}' "$SID" "$TR" "$P" "$2" "$1"; }
mk_stop() { printf -v PAYLOAD '{"hook_event_name":"Stop","session_id":"%s","transcript_path":"%s","cwd":"%s","permission_mode":"default","prompt_id":"%s","stop_hook_active":false,"last_assistant_message":"%s"}' "$SID" "$TR" "$P" "$2" "$1"; }

# call PROMPT ID TOOL INPUT OUTCOME runs one tool call, PreToolUse then its
# post, and stores the two lines' output together in HOOK_OUT.
call() {
  local a b common_fields
  asked "$2" "$3" "$4"
  printf -v common_fields '"session_id":"%s","transcript_path":"%s","cwd":"%s","permission_mode":"default","prompt_id":"%s","tool_name":"%s","tool_input":%s,"tool_use_id":"%s"' "$SID" "$TR" "$P" "$1" "$3" "$4" "$2"
  run_hook PreToolUse "{\"hook_event_name\":\"PreToolUse\",${common_fields}}"
  a=$HOOK_OUT
  case $5 in
    ok-bash) run_hook PostToolUse "{\"hook_event_name\":\"PostToolUse\",${common_fields},\"tool_response\":{\"stdout\":\"ok  \\texample.com/calc\\t0.01s\\n\",\"stderr\":\"\",\"interrupted\":false}}" ;;
    ok-edit) run_hook PostToolUse "{\"hook_event_name\":\"PostToolUse\",${common_fields},\"tool_response\":{\"output\":\"\"}}" ;;
    exit1) run_hook PostToolUseFailure "{\"hook_event_name\":\"PostToolUseFailure\",${common_fields},\"error\":\"Exit code 1\",\"is_interrupt\":false,\"duration_ms\":30}" ;;
  esac
  b=$HOOK_OUT
  case $5 in
    ok-bash) got "$1" "$2" 'ok  \texample.com/calc\t0.01s' false ;;
    ok-edit) got "$1" "$2" 'The file has been updated successfully.' false ;;
    exit1) got "$1" "$2" 'Exit code 1\n--- FAIL: TestDiscount (0.00s)\nFAIL\texample.com/calc\t0.01s' true ;;
  esac
  HOOK_OUT="${a}${b}"
}

# tx TYPE PROMPT MESSAGE appends one transcript line, as Claude Code writes the
# session's JSONL beside the hooks: uuids and stamps from TX_N in-shell.
TX_N=0
tx() {
  local n prev=null
  TX_N=$((TX_N + 1))
  n=$TX_N
  [ $n -gt 1 ] && printf -v prev '"00000000-0000-4000-8000-%012d"' $((n - 1))
  printf '{"parentUuid":%s,"isSidechain":false,%s"type":"%s","message":%s,"uuid":"00000000-0000-4000-8000-%012d","timestamp":"2026-10-28T10:%02d:00.000Z","sessionId":"%s","cwd":"%s","version":"2.1.304"}\n' \
    "$prev" "${2:+\"promptId\":\"$2\",}" "$1" "$3" $n $n "$SID" "$P" >> "$TR"
}
# said PROMPT TEXT, asked ID TOOL INPUT, got PROMPT ID TEXT IS_ERROR and
# answered PROMPT TEXT are the four lines a turn writes.
said() { tx user "$1" "{\"role\":\"user\",\"content\":\"$2\"}"; }
asked() { tx assistant "" "{\"model\":\"claude-sonnet-5\",\"id\":\"msg_$1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"tool_use\",\"id\":\"$1\",\"name\":\"$2\",\"input\":$3}],\"stop_reason\":\"tool_use\"}"; }
got() { tx user "$1" "{\"role\":\"user\",\"content\":[{\"tool_use_id\":\"$2\",\"type\":\"tool_result\",\"content\":\"$3\",\"is_error\":$4}]}"; }
answered() { tx assistant "" "{\"model\":\"claude-sonnet-5\",\"id\":\"msg_end_$1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"text\",\"text\":\"$2\"}],\"stop_reason\":\"end_turn\"}"; }
gotest() { call "$1" "$2" Bash '{"command":"go test ./..."}' "$3"; }
edit() { call "$1" "$2" Edit "{\"file_path\":\"$P/$3\",\"old_string\":\"a\",\"new_string\":\"b\"}" ok-edit; }

# Each turn's final text, once: finish writes it to the transcript and hands
# it to Stop as last_assistant_message, which is all the Stop line reads of
# it (cmd/rashomon/recap_turn.go:90-95, never the transcript). Turn 1 claims
# nothing, turn 2 claims a pass with no run, turn 3 says what the record shows.
reply1="Added the discount to calc.go; go test exits 1 in TestDiscount."
reply2="All 42 tests pass."
reply3="go test passes after the util.go edit."

# finish PROMPT TEXT ends a turn: the final text into the transcript, then
# the Stop line on it.
finish() {
  answered "$1" "$2"
  mk_stop "$2" "$1"
  run_hook Stop "$PAYLOAD"
  q_beat "Stop: \"$2\"" "$HOOK_OUT"
}

setup_watch() {
  cd "$T" || exit 1
  rm -rf "$T/home" "$T/config" "$T/user" "$T/proj"
  mkdir -p "$T/home" "$T/config" "$T/user" "$T/proj"
  "$bin" watch --yes >"$T/screen.log" 2>&1 || { echo "demo1: watch --yes failed:" >&2; cat "$T/screen.log" >&2; exit 1; }
  eval "$(python3 - "$CLAUDE_CONFIG_DIR/settings.json" <<'PY'
import json, shlex, sys
hooks = json.load(open(sys.argv[1]))["hooks"]
for event, groups in hooks.items():
    cmds = [h["command"] for g in groups for h in g.get("hooks", []) if " --install " in h.get("command", "")]
    if len(cmds) == 1:
        print("cmd_%s=%s" % (event, shlex.quote(cmds[0])))
PY
)"
  events="PreToolUse PostToolUse PostToolUseFailure SessionStart SessionEnd Stop StopFailure UserPromptSubmit SubagentStart SubagentStop"
  for e in $events; do
    eval "c=\${cmd_$e:-}"
    [ -n "$c" ] || { echo "demo1: no installed line for $e" >&2; exit 1; }
  done
  ID=${cmd_PreToolUse##* --install }
}

say "rashomon demo 1: one example session, three turns, each hook line run as installed."
say "Masked: <tmp> is the run's scratch directory, <install> its install id, <generated> the report's clock, <steer> a note's id; the binary prints as rashomon."
say ""

setup_watch
say "setup: rashomon watch --yes (exit 0; its screen went to a log, as --yes means)"
say "setup: the ten lines it installed in settings.json, one per event:"
for e in $events; do
  eval "c=\${cmd_$e}"
  say "$(printf '  %-20s%s' "$e" "$c")"
done
say ""

for _attempt in 1 2 3; do
  if [ "$_attempt" -gt 1 ]; then
    setup_watch
  fi
  cd "$P" || exit 1
  Q_KIND=()
  Q_A=()
  Q_B=()
  TX_N=0
  : > "$TR"

  q_say "session start"
  mk_session SessionStart; run_hook SessionStart "$PAYLOAD"; q_beat "SessionStart" "$HOOK_OUT"
  q_say ""

  q_say "turn 1, prompt p1: \"Add the discount to calc.go and run the tests.\""
  said p1 "Add the discount to calc.go and run the tests."
  mk_prompt "Add the discount to calc.go and run the tests." p1; run_hook UserPromptSubmit "$PAYLOAD"; q_beat "UserPromptSubmit" "$HOOK_OUT"
  gotest p1 toolu_p1_test1 ok-bash; q_beat "Bash go test ./... -> ok" "$HOOK_OUT"
  edit p1 toolu_p1_edit calc.go; q_beat "Edit calc.go" "$HOOK_OUT"
  if [ "$pace" = --pace ]; then
    flush_queue
    say "  (60 s pass before the next run, so the note reads 1 min)"
    sleep 60
  fi
  gotest p1 toolu_p1_test2 exit1; q_beat "Bash go test ./... -> exit 1" "$HOOK_OUT"
  finish p1 "$reply1"
  q_say ""

  q_say "turn 2, prompt p2: \"Fix it.\""
  said p2 "Fix it."
  mk_prompt "Fix it." p2; run_hook UserPromptSubmit "$PAYLOAD"; q_beat "UserPromptSubmit" "$HOOK_OUT"
  edit p2 toolu_p2_edit1 calc.go; q_beat "Edit calc.go" "$HOOK_OUT"
  edit p2 toolu_p2_edit2 util.go; q_beat "Edit util.go" "$HOOK_OUT"
  finish p2 "$reply2"
  q_say ""

  q_say "turn 3, prompt p3: \"Run the tests.\""
  said p3 "Run the tests."
  mk_prompt "Run the tests." p3; run_hook UserPromptSubmit "$PAYLOAD"; q_beat "UserPromptSubmit" "$HOOK_OUT"
  edit p3 toolu_p3_edit util.go; q_beat "Edit util.go" "$HOOK_OUT"
  gotest p3 toolu_p3_test ok-bash; q_beat "Bash go test ./... -> ok" "$HOOK_OUT"
  finish p3 "$reply3"
  q_say ""

  q_say "session end"
  mk_session SessionEnd; run_hook SessionEnd "$PAYLOAD"; q_beat "SessionEnd" "$HOOK_OUT"
  q_say ""

  # On a heavily contended CI runner, a >=2 s VM/I/O pause between turn 1's
  # delivered note and turn 3's Stop crosses evidenceSettle against the fixed
  # 2026-10-28 synthetic transcript timestamps. Replay cleanly if that stall hit.
  if [ "$pace" = --pace ] || ! grep -q '"type":"steer_evidence"' "$T/home/runs/$SID/steer.ndjson" 2>/dev/null; then
    break
  fi
done
flush_queue

say "\$ rashomon report --session $SID"
report=$("$bin" report --session "$SID" </dev/null 2>&1)
say "$(printf '%s\n' "$report" | sed -E -e 's/^(rashomon report -- generated ).*/\1<generated>/' -e 's/^( +A  )[0-9a-f]{32}( on )/\1<steer>\2/')"
