#!/bin/sh
# FenC installer final screen — access prompt for the coding agent.
# Usage: ready.sh [path-to-fenc-binary]
# Design: Dark Technical / Compact. Amber prompt, green done, dim rules.
set -u

BIN="${1:-fenc}"
AMBER=$(printf '\033[38;5;214m')
CYAN=$(printf '\033[38;5;80m')
GREEN=$(printf '\033[32m')
DIM=$(printf '\033[2m')
BOLD=$(printf '\033[1m')
RESET=$(printf '\033[0m')

rule() { printf '  %s────────────────────────────────────────────%s\n' "$DIM" "$RESET"; }

rule
printf '  %s%sFenC coding agent ready%s\n' "$BOLD" "$GREEN" "$RESET"
printf '  %s→%s %s%s%s   interactive agent shell (prompts, tools, skills)\n' "$AMBER" "$RESET" "$CYAN" 'fenc' "$RESET"
printf '  %s→%s %s%s%s   one-shot: %srun "<prompt>"%s\n' "$AMBER" "$RESET" "$CYAN" 'fenc' "$RESET" "$BOLD" "$RESET"
printf '  %s→%s %s%s%s   local AI: %slocal list%s\n' "$AMBER" "$RESET" "$CYAN" 'fenc' "$RESET" "$BOLD" "$RESET"
rule

if [ "$FENC_NO_LAUNCH" = "1" ]; then
  exit 0
fi

if [ ! -t 0 ] && [ ! -t 1 ]; then
  printf '  %sStart it later with: %sfenc%s\n' "$DIM" "$CYAN" "$RESET"
  exit 0
fi

printf '  %sOpen the coding agent now? [y/N]%s ' "$DIM" "$RESET"
answer=""
if [ -r /dev/tty ]; then
  read -r answer < /dev/tty || answer=""
elif [ -t 0 ]; then
  read -r answer || answer=""
fi
case "$answer" in
  y|Y|yes|YES)
    printf '\n'
    exec "$BIN"
    ;;
  *)
    printf '\n  %sStart it later with: %sfenc%s\n' "$DIM" "$CYAN" "$RESET"
    ;;
esac
