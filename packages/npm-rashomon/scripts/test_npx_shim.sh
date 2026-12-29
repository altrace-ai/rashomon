#!/usr/bin/env bash
set -euo pipefail

# Test @altrace/rashomon JS shims without copying multi-MB binaries into npm-rashomon/.
# Symlinks ~/.local/bin/{rashomon,pgraph} into a temporary directory and cleans up on exit.

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
ROOT_DIR=$(cd "$SCRIPT_DIR/.." && pwd)
LOCAL_RASHOMON="${RASHOMON_BIN:-$HOME/.local/bin/rashomon}"
LOCAL_PGRAPH="${PGRAPH_BIN:-$HOME/.local/bin/pgraph}"

if [ ! -x "$LOCAL_RASHOMON" ]; then
  echo "test_npx_shim: missing executable $LOCAL_RASHOMON" >&2
  exit 1
fi
if [ ! -x "$LOCAL_PGRAPH" ]; then
  echo "test_npx_shim: missing executable $LOCAL_PGRAPH" >&2
  exit 1
fi

TMP=$(mktemp -d "${TMPDIR:-/tmp}/rashomon-npx-test.XXXXXX")
trap 'rm -rf "$TMP"' EXIT INT TERM HUP

mkdir -p "$TMP/bin"
ln -s "$LOCAL_RASHOMON" "$TMP/bin/rashomon"
ln -s "$LOCAL_PGRAPH" "$TMP/bin/pgraph"

# 1. JS syntax checks
node --check "$ROOT_DIR/bin/rashomon.js"
node --check "$ROOT_DIR/bin/pgraph.js"
echo "PASS: syntax checks"

# 2. JSON manifest checks (meta + 4 os/cpu platform packages)
node -e '
  const fs = require("fs");
  const path = require("path");
  const root = process.argv[1];
  const meta = JSON.parse(fs.readFileSync(path.join(root, "package.json"), "utf8"));
  if (meta.name !== "@altrace/rashomon") throw new Error("unexpected meta name");
  if (!meta.publishConfig || meta.publishConfig.access !== "public") {
    throw new Error("missing publishConfig.access=public in meta package.json");
  }
  if (!meta.optionalDependencies || Object.keys(meta.optionalDependencies).length !== 4) {
    throw new Error("expected 4 optionalDependencies");
  }
  const want = {
    "darwin-arm64": ["darwin", "arm64"],
    "darwin-x64": ["darwin", "x64"],
    "linux-arm64": ["linux", "arm64"],
    "linux-x64": ["linux", "x64"],
  };
  for (const [dir, [osName, cpuName]] of Object.entries(want)) {
    const p = JSON.parse(fs.readFileSync(path.join(root, "packages", dir, "package.json"), "utf8"));
    if (p.name !== `@altrace/rashomon-${dir}`) throw new Error(`bad name in ${dir}`);
    if (!p.publishConfig || p.publishConfig.access !== "public") throw new Error(`missing publishConfig.access=public in ${dir}`);
    if (JSON.stringify(p.os) !== JSON.stringify([osName])) throw new Error(`bad os in ${dir}`);
    if (JSON.stringify(p.cpu) !== JSON.stringify([cpuName])) throw new Error(`bad cpu in ${dir}`);
    if (p.version !== meta.version) throw new Error(`version mismatch in ${dir}`);
  }
' "$ROOT_DIR"
echo "PASS: package manifests (meta + 4 os/cpu packages)"

# 3. Normal shim execution via symlinked binary (version passthrough)
ver_out=$(RASHOMON_NPM_BIN_DIR="$TMP/bin" node "$ROOT_DIR/bin/rashomon.js" version)
case "$ver_out" in
  [0-9]*.[0-9]*.[0-9]*|*rashomon*) echo "PASS: rashomon version passthrough ($ver_out)" ;;
  *) echo "FAIL: unexpected version output: $ver_out" >&2; exit 1 ;;
esac

# 4. pgraph shim execution (help/flag passthrough)
pgraph_rc=0
RASHOMON_NPM_BIN_DIR="$TMP/bin" node "$ROOT_DIR/bin/pgraph.js" --help >/dev/null 2>&1 || pgraph_rc=$?
if [ "$pgraph_rc" -eq 0 ] || [ "$pgraph_rc" -eq 2 ]; then
  echo "PASS: pgraph shim execution (rc=$pgraph_rc)"
else
  echo "FAIL: unexpected pgraph rc=$pgraph_rc" >&2
  exit 1
fi

# 5. Ephemeral npm_lifecycle_event=npx watch refusal guard
set +e
npx_out=$(npm_lifecycle_event=npx RASHOMON_NPM_BIN_DIR="$TMP/bin" node "$ROOT_DIR/bin/rashomon.js" watch 2>&1)
npx_rc=$?
set -e
if [ "$npx_rc" -ne 1 ] || ! echo "$npx_out" | grep -q "ephemeral npx/dlx/bunx cache path"; then
  echo "FAIL: npm_lifecycle_event=npx guard did not refuse watch (rc=$npx_rc, out=$npx_out)" >&2
  exit 1
fi
echo "PASS: npm_lifecycle_event=npx watch refusal guard"

# 6. Ephemeral _npx, pnpm dlx, and bunx path watch refusal guards
mkdir -p "$TMP/_npx/pkg/bin"
cp "$ROOT_DIR/bin/rashomon.js" "$TMP/_npx/pkg/bin/rashomon.js"
set +e
npx_path_out=$(RASHOMON_NPM_BIN_DIR="$TMP/bin" node "$TMP/_npx/pkg/bin/rashomon.js" watch 2>&1)
npx_path_rc=$?
set -e
if [ "$npx_path_rc" -ne 1 ] || ! echo "$npx_path_out" | grep -q "ephemeral npx/dlx/bunx cache path"; then
  echo "FAIL: _npx path guard did not refuse watch (rc=$npx_path_rc, out=$npx_path_out)" >&2
  exit 1
fi
node -e '
  const { isEphemeralRunnerPath } = require(process.argv[1]);
  if (!isEphemeralRunnerPath("/home/u/.cache/pnpm/dlx/abc/node_modules/@altrace/rashomon/bin")) throw new Error("pnpm dlx missed");
  if (!isEphemeralRunnerPath("/home/u/.bun/install/cache/@altrace/rashomon/bin")) throw new Error("bunx cache missed");
  if (!isEphemeralRunnerPath("/tmp/bunx-1000-@altrace/rashomon/bin")) throw new Error("bunx temp missed");
  if (isEphemeralRunnerPath("/usr/local/lib/node_modules/@altrace/rashomon/bin")) throw new Error("global install falsely flagged");
' "$ROOT_DIR/bin/rashomon.js"
echo "PASS: _npx / pnpm dlx / bunx path watch refusal guards"

# 6b. CLI-aligned isWatchInvocation (exact verb at args[0], help/flags exempted)
node -e '
  const { isWatchInvocation } = require(process.argv[1]);
  if (!isWatchInvocation(["watch"])) throw new Error("watch missed");
  if (!isWatchInvocation(["watch", "--agent", "all"])) throw new Error("watch with flags missed");
  if (isWatchInvocation(["help", "watch"])) throw new Error("help watch falsely matched");
  if (isWatchInvocation(["spec", "lock", "--why", "watch"])) throw new Error("spec lock arg falsely matched");
  if (isWatchInvocation(["-C", "/repo", "watch"])) throw new Error("invalid global flag falsely matched");
' "$ROOT_DIR/bin/rashomon.js"
echo "PASS: CLI-aligned watch guard + help watch exemption"

# 7. Native win32 WSL2 refusal guard
set +e
win_out=$(node -e '
  Object.defineProperty(process, "platform", { value: "win32" });
  const { runBinary } = require(process.argv[1]);
  runBinary("rashomon");
' "$ROOT_DIR/bin/rashomon.js" 2>&1)
win_rc=$?
set -e
if [ "$win_rc" -ne 1 ] || ! echo "$win_out" | grep -q "WSL2"; then
  echo "FAIL: win32 WSL2 guard did not fire (rc=$win_rc, out=$win_out)" >&2
  exit 1
fi
echo "PASS: win32 WSL2 refusal guard"

# 8. Exact non-zero exit code passthrough (using deterministic fake binary exiting 42)
mkdir -p "$TMP/fakebin"
cat > "$TMP/fakebin/rashomon" <<'EOF'
#!/usr/bin/env bash
case "${1:-}" in
  exit42) exit 42 ;;
  killself) kill -9 $$ ;;
  trap-term)
    marker="$2"
    trap 'echo got-term > "$marker"; exit 0' TERM
    echo ready > "${marker}.ready"
    while :; do sleep 0.1; done
    ;;
  *) exit 0 ;;
esac
EOF
chmod +x "$TMP/fakebin/rashomon"

set +e
RASHOMON_NPM_BIN_DIR="$TMP/fakebin" node "$ROOT_DIR/bin/rashomon.js" exit42 >/dev/null 2>&1
exact_rc=$?
set -e
if [ "$exact_rc" -ne 42 ]; then
  echo "FAIL: expected exact exit code 42, got $exact_rc" >&2
  exit 1
fi
echo "PASS: exact exit-code passthrough (rc=$exact_rc)"

# 9. Child killed by SIGKILL preserves signal termination (128+9=137) without false launch error
set +e
kill_err=$(RASHOMON_NPM_BIN_DIR="$TMP/fakebin" node "$ROOT_DIR/bin/rashomon.js" killself 2>&1)
kill_rc=$?
set -e
if [ "$kill_rc" -ne 137 ] || echo "$kill_err" | grep -q "failed to launch"; then
  echo "FAIL: expected SIGKILL exit 137 without launch error (rc=$kill_rc, err=$kill_err)" >&2
  exit 1
fi
echo "PASS: child SIGKILL propagation (rc=$kill_rc)"

# 10. SIGTERM sent to shim is forwarded to child process cleanly
term_marker="$TMP/term.marker"
RASHOMON_NPM_BIN_DIR="$TMP/fakebin" node "$ROOT_DIR/bin/rashomon.js" trap-term "$term_marker" &
shim_pid=$!
for _ in $(seq 1 50); do
  [ -f "${term_marker}.ready" ] && break
  sleep 0.05
done
if [ ! -f "${term_marker}.ready" ]; then
  kill -9 "$shim_pid" 2>/dev/null || true
  echo "FAIL: trap-term child never became ready" >&2
  exit 1
fi
kill -TERM "$shim_pid"
set +e
wait "$shim_pid"
term_rc=$?
set -e
if [ ! -f "$term_marker" ] || ! grep -q "got-term" "$term_marker"; then
  echo "FAIL: SIGTERM was not forwarded to child (rc=$term_rc)" >&2
  exit 1
fi
echo "PASS: SIGTERM forwarded to child cleanly (rc=$term_rc)"

# 9. Child signal exit forwarding (SIGTERM -> 143 on POSIX)
cat >"$TMP/bin/sigchild" <<'EOF'
#!/bin/sh
kill -TERM $$
EOF
chmod +x "$TMP/bin/sigchild"
set +e
RASHOMON_NPM_BIN_DIR="$TMP/bin" node -e '
  const { runBinary } = require(process.argv[1]);
  runBinary("sigchild");
' "$ROOT_DIR/bin/rashomon.js" >/dev/null 2>&1
sig_rc=$?
set -e
if [ "$sig_rc" -le 128 ]; then
  echo "FAIL: expected signal exit code > 128, got $sig_rc" >&2
  exit 1
fi
echo "PASS: child signal exit forwarding (rc=$sig_rc)"

echo "ALL @altrace/rashomon shim tests passed (no binaries copied into package tree)."
