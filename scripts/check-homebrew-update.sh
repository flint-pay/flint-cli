#!/usr/bin/env bash
set -euo pipefail
current="${1:?Pass the tap checkout}/Formula/flint.rb"
candidate="${2:?Pass the verified formula}"

if [[ ! -e "$current" ]] || cmp -s "$current" "$candidate"; then
  exit 0
fi
version() {
  sed -nE 's/^  version "([0-9]+\.[0-9]+\.[0-9]+)"$/\1/p' "$1"
}
old="$(version "$current")"
new="$(version "$candidate")"
if [[ -z "$old" || -z "$new" || "$old" == "$new" || "$(printf '%s\n' "$old" "$new" | sort -V | tail -1)" != "$new" ]]; then
  echo "Refusing to replace the existing Homebrew formula (current: $old, requested: $new)." >&2
  exit 1
fi
