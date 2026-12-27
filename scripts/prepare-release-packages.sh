#!/usr/bin/env bash
set -euo pipefail

(cd dist && sha256sum --check --strict checksums.txt)
node scripts/package-npm.mjs
node scripts/pack-npm.mjs
node scripts/render-homebrew-formula.mjs "$FLINT_CLI_VERSION" "$1" dist/checksums.txt > dist/flint.rb
