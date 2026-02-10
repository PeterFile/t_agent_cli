#!/usr/bin/env bash
set -euo pipefail

content=$(cat | tr -d '\r')
tmux set-buffer -w -- "$content"

if command -v pbcopy >/dev/null 2>&1; then
  printf '%s' "$content" | pbcopy || true
elif command -v wl-copy >/dev/null 2>&1; then
  printf '%s' "$content" | wl-copy || true
elif command -v xclip >/dev/null 2>&1; then
  printf '%s' "$content" | xclip -selection clipboard || true
elif command -v xsel >/dev/null 2>&1; then
  printf '%s' "$content" | xsel --clipboard --input || true
elif command -v clip.exe >/dev/null 2>&1; then
  printf '%s' "$content" | iconv -t UTF-16LE | clip.exe || true
fi
