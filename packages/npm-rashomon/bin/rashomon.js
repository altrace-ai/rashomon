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
  if (binName === "rashomon" && isPersistentPathInvocation(args) && isEphemeralRunnerPath(__dirname)) {
    console.error(
      "rashomon: refusing to register an ephemeral npx/dlx/bunx cache path with `watch` or `wrap` (cache cleanup would break your hooks).\n" +
        "Install durably and start watching in one command:\n" +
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

function isEphemeralRunnerPath(dir) {
  const norm = String(dir || "").replace(/\\/g, "/");
  if (process.env.npm_lifecycle_event === "npx" && !isDurableGlobalInstall(norm)) {
    return true;
  }
  return (
    norm.includes("/_npx/") ||
    norm.includes("/pnpm/dlx/") ||
    norm.includes("/pnpm-dlx/") ||
    /\/\.pnpm-store\/.*\/dlx\//.test(norm) ||
    norm.includes("/.bun/install/cache/") ||
    /\/bunx-[^/]+\//.test(norm)
  );
}

function isDurableGlobalInstall(norm) {
  return norm.includes("/lib/node_modules/@altrace/rashomon/") && !norm.includes("/_npx/");
}

function isWatchInvocation(args) {
  return Array.isArray(args) && args.length > 0 && args[0] === "watch";
}

function isPersistentPathInvocation(args) {
  if (!Array.isArray(args) || args.length === 0) return false;
  if (args[0] === "watch") return true;
  if (args[0] !== "wrap") return false;
  if (args[1] === "--print-shell") return true;
  if (args[1] === "pre-commit") {
    for (let i = 2; i < args.length; i += 1) {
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

module.exports = { PLATFORMS, isEphemeralRunnerPath, isWatchInvocation, isPersistentPathInvocation, runBinary };
