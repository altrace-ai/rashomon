# @altrace/rashomon

Zero-network coding agent flight recorder, 9-language blast-radius graph (`24ms–213ms`), Zero-Day Agent Harness X-Ray (`.mcp.json` `MCPoison`, `.venv` `.pth` hooks, `Shai-Hulud` `package.json` `preinstall`/`postinstall` & CI/OIDC hooks, planted binaries, `Trojan Source / BiDi Unicode` prompt rules), and `<4ms` `AutoSteer` engine — shipped as pure-Go static binaries via npm `optionalDependencies` (**zero `postinstall` network scripts**).

## First 60 Seconds

```bash
# 1. Instant read-only X-Ray (run from outside untrusted repos with --root <repo>
#    so repo-local .npmrc registry overrides or committed node_modules/.bin shims cannot run)
npx -y @altrace/rashomon xray --root /path/to/repo --out /tmp/rashomon-xray.html

# 2. Durable install for `<4ms` Causal Notes & Smart Completion (0 nagging on comment/doc edits)
# Run in a standard OS terminal tab (selfguard blocks execution from inside an agent session):
npm install -g @altrace/rashomon
rashomon watch --agent all --index
```

## Platform Packages

Each platform package ships both `rashomon` and `pgraph` (`CGO_ENABLED=0 -trimpath` pure-Go binaries) from the corresponding GoReleaser archive:

| Package | `os` / `cpu` | GoReleaser Archive |
| --- | --- | --- |
| `@altrace/rashomon-darwin-arm64` | `darwin` / `arm64` | `rashomon_<ver>_darwin_arm64.tar.gz` |
| `@altrace/rashomon-darwin-x64` | `darwin` / `x64` | `rashomon_<ver>_darwin_amd64.tar.gz` |
| `@altrace/rashomon-linux-arm64` | `linux` / `arm64` | `rashomon_<ver>_linux_arm64.tar.gz` |
| `@altrace/rashomon-linux-x64` | `linux` / `x64` | `rashomon_<ver>_linux_amd64.tar.gz` |

Native Windows hook registration is refused cleanly with WSL2 guidance because POSIX single-quoted hook commands fail under `cmd.exe`.

## Safety Guards

- **No `postinstall` downloads:** binaries ship inside the npm registry tarball and run completely offline.
- **Ephemeral `_npx` guard:** `rashomon watch`, `rashomon wrap --print-shell`, and `rashomon wrap pre-commit --hook` refuse to persist an ephemeral `_npx` cache path into hooks or wrapper scripts.
- **Exact exit-code, signal & stdio passthrough:** forwards `SIGTERM`/`SIGHUP` to the child binary, preserves interactive TTY prompts (`rashomon spec trust`), and propagates exact exit codes and signal termination statuses.

## Staging & Testing

```bash
# Stage binaries from a GoReleaser dist/ directory after verifying checksums.txt
scripts/stage_from_goreleaser.sh /path/to/dist 2.3.0

# Test the JS shims without copying multi-MB binaries into this repo
scripts/test_npx_shim.sh
```
