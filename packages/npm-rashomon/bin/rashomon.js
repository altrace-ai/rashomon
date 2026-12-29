#!/usr/bin/env node
"use strict";

const { spawn } = require("node:child_process");
const fs = require("node:fs");
const path = require("node:path");

const PLATFORMS = {
  "darwin-arm64": "@altrace/rashomon-darwin-arm64",
  "darwin-x64": "@altrace/rashomon-darwin-x64",
  "linux-arm64": "@altrace/rashomon-linux-arm64",
  "linux-x64": "@altrace/rashomon-linux-x64",
};

function runBinary(binName) {
  if (process.platform === "win32") {
    console.error(
      `${binName}: native Windows hooks are not supported yet because POSIX single-quoted hook commands fail under cmd.exe.\n` +
        `Run inside WSL2 right now:\n` +
        `  wsl npx -y @altrace/rashomon xray`
    );
    process.exit(1);
  }

  const key = `${process.platform}-${process.arch}`;
  const pkg = PLATFORMS[key];
  if (!pkg) {
    console.error(`${binName}: unsupported platform ${key}. Build from source with Go 1.25+.`);
    process.exit(1);
  }

  const overrideDir = process.env.RASHOMON_NPM_BIN_DIR;
  let binPath;
  if (overrideDir) {
    binPath = path.join(overrideDir, binName);
  } else {
    try {
      const pkgJson = require.resolve(`${pkg}/package.json`);
      binPath = path.join(path.dirname(pkgJson), "bin", binName);
    } catch {
      console.error(`${binName}: optional package ${pkg} missing. Reinstall without --no-optional.`);
      process.exit(1);
    }
  }

  if (!fs.existsSync(binPath)) {
    console.error(`${binName}: expected binary missing at ${binPath}. Reinstall ${pkg}.`);
    process.exit(1);
  }

  const args = process.argv.slice(2);
  const isEphemeralNpx =
    process.env.npm_lifecycle_event === "npx" ||
    __dirname.includes(`${path.sep}_npx${path.sep}`);
  if (binName === "rashomon" && isPersistentPathInvocation(args) && isEphemeralNpx) {
    console.error(
      "rashomon: refusing to register an ephemeral npx cache path with `watch` or `wrap` (npm cache cleanup would break your saved hooks/scripts).\n" +
        "Install durably first:\n" +
        "  npm i -g @altrace/rashomon && rashomon watch --agent all --index\n" +
        "  # or: brew install altrace-ai/rashomon/rashomon && rashomon watch --agent all --index"
    );
    process.exit(1);
  }

  const child = spawn(binPath, args, { stdio: "inherit" });
  const forward = (sig) => {
    try {
      child.kill(sig);
    } catch {
      /* child already exited */
    }
  };
  for (const sig of ["SIGTERM", "SIGHUP"]) {
    process.on(sig, () => forward(sig));
  }
  // Terminal sends SIGINT directly to the foreground process group; keep the
  // shim alive until the child exits so the child can clean up and report status.
  process.on("SIGINT", () => {});

  child.on("error", (err) => {
    console.error(`${binName}: failed to launch ${binPath}: ${err.message}`);
    process.exit(1);
  });
  child.on("exit", (code, sig) => {
    if (!sig) {
      process.exit(typeof code === "number" ? code : 1);
    }
    process.removeAllListeners(sig);
    process.kill(process.pid, sig);
  });
}

function leadingSubcommandIndex(args) {
  for (let i = 0; i < args.length; i += 1) {
    const a = args[i];
    if (a === "--") return i + 1 < args.length ? i + 1 : -1;
    if (a === "-C" || a === "--store" || a === "--config") {
      i += 1;
      continue;
    }
    if (a.startsWith("-")) continue;
    return i;
  }
  return -1;
}

function isWatchInvocation(args) {
  const idx = leadingSubcommandIndex(args);
  return idx >= 0 && args[idx] === "watch";
}

function isPersistentPathInvocation(args) {
  const idx = leadingSubcommandIndex(args);
  if (idx < 0) return false;
  const cmd = args[idx];
  if (cmd === "watch") return true;
  if (cmd !== "wrap") return false;
  const sub = args[idx + 1];
  if (sub === "--print-shell") return true;
  if (sub === "pre-commit") {
    for (let i = idx + 2; i < args.length; i += 1) {
      if (args[i] === "--hook" || args[i].startsWith("--hook=")) {
        return true;
      }
    }
  }
  return false;
}

if (require.main === module) {
  runBinary("rashomon");
}

module.exports = { PLATFORMS, isWatchInvocation, isPersistentPathInvocation, runBinary };
