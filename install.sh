#!/bin/sh
# One-line installer for the FenC `fenc` CLI (builds from source).
#   curl -fsSL https://raw.githubusercontent.com/wippsanrinthailand80-commits/fenc-agent/main/install.sh | sh
# Requires: go, cargo, zig, cc, make. Override install dir with PREFIX=/somewhere.
set -eu
REPO="wippsanrinthailand80-commits/fenc-agent"
PREFIX="${PREFIX:-$HOME/.local}"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
echo "Downloading $REPO ..."
curl -fsSL "https://github.com/$REPO/archive/refs/heads/main.tar.gz" | tar xz -C "$tmp"
cd "$tmp/fenc-agent-main"
make install PREFIX="$PREFIX"
echo "fenc installed to $PREFIX/bin/fenc"
echo "Add $PREFIX/bin to your PATH if needed."
