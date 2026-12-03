#!/bin/sh
# FenC CLI installer — source build with a deliberate terminal UI.
#   curl -fsSL https://raw.githubusercontent.com/wippsanrinthailand80-commits/fenc-agent/main/install.sh | sh
# Requires: go, cargo, zig, cc, make. Override install dir with PREFIX=/somewhere.
# FENC_NO_LAUNCH=1 skips the final "open the agent" prompt (for CI).
set -eu

REPO="wippsanrinthailand80-commits/fenc-agent"
PREFIX="${PREFIX:-$HOME/.local}"
AMBER=$(printf '\033[38;5;214m')
CYAN=$(printf '\033[38;5;80m')
GREEN=$(printf '\033[32m')
RED=$(printf '\033[31m')
DIM=$(printf '\033[2m')
BOLD=$(printf '\033[1m')
RESET=$(printf '\033[0m')

rule() { printf '  %s────────────────────────────────────────────%s\n' "$DIM" "$RESET"; }
head_line() { printf '  %s%s❯%s %sFenC installer%s  %s0.2.0%s\n' "$BOLD" "$AMBER" "$RESET" "$BOLD" "$RESET" "$DIM" "$RESET"; }
step() { printf '  %s❯%s %s\n' "$AMBER" "$RESET" "$1"; }
ok() { printf '  %s✓%s %-12s %s\n' "$GREEN" "$RESET" "$1" "$2"; }
fail() { printf '  %s✗%s %s\n' "$RED" "$RESET" "$1" >&2; exit 1; }

head_line
rule

# 1. source
tmp=""
cleanup() { [ -n "$tmp" ] && rm -rf "$tmp"; }
trap cleanup EXIT INT TERM

if [ -f ./Makefile ] && [ -d ./host-go ]; then
  step "source      local checkout"
  src="$(pwd)"
  local_build=1
else
  step "source      github.com/$REPO"
  tmp=$(mktemp -d)
  curl -fsSL "https://github.com/$REPO/archive/refs/heads/main.tar.gz" | tar xz -C "$tmp" || fail "download failed"
  src="$tmp/fenc-agent-main"
  local_build=0
fi
ok "source" "$src"

# 2. toolchain
step "toolchain   checking go / cargo / zig / cc / make"
for t in go cargo zig cc make; do
  command -v "$t" >/dev/null 2>&1 || fail "missing toolchain: $t (apt-get install golang-go cargo zig gcc make)"
done
ok "toolchain" "$(go version | awk '{print $3}') · $(cargo --version | awk '{print $2}') · $(zig version)"

# 3. build
step "build       make build"
(cd "$src" && make build >/dev/null 2>&1) || fail "build failed"
ok "build" "gen + zig + rust + go"

# 4. install
step "install     $PREFIX/bin/fenc"
(cd "$src" && FENC_INSTALL_QUIET=1 make install PREFIX="$PREFIX" >/dev/null 2>&1) || fail "install failed"
ok "install" "$PREFIX/bin/fenc"

# 5. verify
step "verify      fenc version"
ver=$("$PREFIX/bin/fenc" version) || fail "verification failed"
ok "verify" "$ver"

# 6. hand off to the access prompt
if [ -f "$src/scripts/ready.sh" ]; then
  sh "$src/scripts/ready.sh" "$PREFIX/bin/fenc"
else
  rule
  printf '  %s%s Coding agent ready → %sfenc%s\n' "$BOLD" "$GREEN" "$CYAN" "$RESET"
fi
