#!/usr/bin/env bash
# Copia los datos viejos a <data>/ (nunca mueve ni borra). Idempotente:
# saltea el destino que existe y no es más viejo que el origen.
set -euo pipefail
home="${USERPROFILE:-$HOME}"
cfg="${REARGENTICS_HOME:-$home/.reargentics}/config.json"
data=$(sed -n 's/.*"data"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$cfg" | head -1)
data="${data:-~/.reargentics/data}"
data="${data/#\~/$home}"
copy() {
  local src="$1" dst="$2"
  [ -f "$src" ] || return 0
  if [ -f "$dst" ] && [ ! "$src" -nt "$dst" ]; then echo "skip $dst"; return 0; fi
  mkdir -p "$(dirname "$dst")"
  cp -p "$src" "$dst"
  echo "copied $src -> $dst"
}
for f in events.jsonl topics.jsonl config.json; do
  copy "$home/.claude/time-tracking/$f" "$data/time/$f"
done
for f in queue.jsonl processed.jsonl candidates.jsonl; do
  copy "$home/.claude/learning/$f" "$data/learning/$f"
done
