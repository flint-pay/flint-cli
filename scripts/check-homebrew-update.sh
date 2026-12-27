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
if [[ -z "$old" || -z "$new" ]]; then
  echo "Cannot read the Homebrew formula version." >&2
  exit 1
fi
printf '["%s"]\n' "$old" | node "$(dirname "$0")/check-release-channel.mjs" "$new" Homebrew
if [[ "$old" == "$new" ]]; then
  echo "Refusing to replace different Homebrew bytes at version $old." >&2
  exit 1
fi
