#!/usr/bin/env bash
set -euo pipefail

# Stage GoReleaser tar.gz archives into npm-rashomon/packages/<platform>/bin/
# after verifying SHA-256 digests against dist/checksums.txt.
#
# Usage:
#   scripts/stage_from_goreleaser.sh <goreleaser-dist-dir> <version>

if [ $# -lt 2 ]; then
  echo "usage: $0 <goreleaser-dist-dir> <version>" >&2
  exit 2
fi

DIST_DIR=$1
VERSION=$2
SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
ROOT_DIR=$(cd "$SCRIPT_DIR/.." && pwd)
CHECKSUMS="$DIST_DIR/checksums.txt"

if [ ! -f "$CHECKSUMS" ]; then
  echo "stage_from_goreleaser: missing $CHECKSUMS" >&2
  exit 1
fi

# Verify VERSION matches meta package.json, optionalDependencies, and all 4 platform manifests.
node -e '
  const fs = require("fs");
  const path = require("path");
  const root = process.argv[1];
  const want = process.argv[2];
  const meta = JSON.parse(fs.readFileSync(path.join(root, "package.json"), "utf8"));
  if (meta.version !== want) {
    throw new Error(`package.json version ${meta.version} != requested ${want}`);
  }
  for (const dir of ["darwin-arm64", "darwin-x64", "linux-arm64", "linux-x64"]) {
    const pkgName = `@altrace/rashomon-${dir}`;
    if (!meta.optionalDependencies || meta.optionalDependencies[pkgName] !== want) {
      throw new Error(`optionalDependencies[${pkgName}] != ${want}`);
    }
    const p = JSON.parse(fs.readFileSync(path.join(root, "packages", dir, "package.json"), "utf8"));
    if (p.version !== want) {
      throw new Error(`packages/${dir}/package.json version ${p.version} != ${want}`);
    }
  }
' "$ROOT_DIR" "$VERSION"

sha256_check() {
  local archive="$1"
  local base
  base=$(basename "$archive")
  local expected
  expected=$(awk -v f="$base" '$2 == f || $2 == "*" f { print $1 }' "$CHECKSUMS")
  if [ -z "$expected" ]; then
    echo "stage_from_goreleaser: no checksum entry for $base in $CHECKSUMS" >&2
    exit 1
  fi
  local actual
  if command -v sha256sum >/dev/null 2>&1; then
    actual=$(sha256sum "$archive" | awk '{ print $1 }')
  else
    actual=$(shasum -a 256 "$archive" | awk '{ print $1 }')
  fi
  if [ "$expected" != "$actual" ]; then
    echo "stage_from_goreleaser: checksum mismatch for $base (expected $expected, got $actual)" >&2
    exit 1
  fi
}

TMP=$(mktemp -d "${TMPDIR:-/tmp}/rashomon-npm-stage.XXXXXX")
trap 'rm -rf "$TMP"' EXIT INT TERM HUP

TARGETS=(
  "darwin:arm64:darwin-arm64"
  "darwin:amd64:darwin-x64"
  "linux:arm64:linux-arm64"
  "linux:amd64:linux-x64"
)

for entry in "${TARGETS[@]}"; do
  IFS=: read -r goos goarch npm_dir <<< "$entry"
  archive="$DIST_DIR/rashomon_${VERSION}_${goos}_${goarch}.tar.gz"
  if [ ! -f "$archive" ]; then
    echo "stage_from_goreleaser: missing archive $archive" >&2
    exit 1
  fi
  sha256_check "$archive"

  extract="$TMP/$npm_dir"
  mkdir -p "$extract"
  tar -xzf "$archive" -C "$extract"

  pkg_dir="$ROOT_DIR/packages/$npm_dir"
  mkdir -p "$pkg_dir/bin"
  install -m 0755 "$extract/rashomon" "$pkg_dir/bin/rashomon"
  install -m 0755 "$extract/pgraph" "$pkg_dir/bin/pgraph"
  cp "$extract/LICENSE" "$pkg_dir/LICENSE"
  cp "$extract/THIRD_PARTY_NOTICES" "$pkg_dir/THIRD_PARTY_NOTICES"
  if [ ! -f "$ROOT_DIR/LICENSE" ]; then
    cp "$extract/LICENSE" "$ROOT_DIR/LICENSE"
  fi

  echo "staged @altrace/rashomon-$npm_dir ($VERSION)"
done

# Smoke-test host platform if staged
HOST_OS=$(uname -s | tr '[:upper:]' '[:lower:]')
HOST_ARCH=$(uname -m)
case "$HOST_ARCH" in
  x86_64) HOST_ARCH="x64" ;;
  aarch64) HOST_ARCH="arm64" ;;
esac
HOST_PKG="$ROOT_DIR/packages/${HOST_OS}-${HOST_ARCH}"
if [ -x "$HOST_PKG/bin/rashomon" ]; then
  out=$(RASHOMON_NPM_BIN_DIR="$HOST_PKG/bin" node "$ROOT_DIR/bin/rashomon.js" version)
  case "$out" in
    *"$VERSION"*|rashomon*) echo "smoke check PASS: $out" ;;
    *)
      echo "stage_from_goreleaser: unexpected smoke-test output for version $VERSION: $out" >&2
      exit 1
      ;;
  esac
fi
