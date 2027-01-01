#!/usr/bin/env bash
set -euo pipefail

dist="${1:?Pass the verified release directory}"
tag="${GITHUB_REF_NAME:?}"
repo="${GITHUB_REPOSITORY:?}"
version="${CLI_VERSION:?}"
marker="<!-- flint-release-manifest: ${MANIFEST_SHA256:?} -->"
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT

check_tag() {
  node "$(dirname "$0")/check-release-tag.mjs" "$tag"
}

# The authenticated releases list includes drafts. A failed lookup is fatal.
find_release() {
  gh api --paginate --slurp "repos/$repo/releases?per_page=100" |
    jq -ce --arg tag "$tag" '[.[][] | select(.tag_name == $tag)] |
      if length > 1 then error("Multiple releases for the tag") else .[0] // {} end'
}

release="$(find_release)"
if [[ "$release" == '{}' ]]; then
  changelog="https://github.com/$repo/blob/$GITHUB_SHA/CHANGELOG.md"
  notes="$(printf 'See the [Flint CLI changelog](%s).\n\n%s' "$changelog" "$marker")"
  if [[ -n "${SANDBOX_WAIVER:-}" ]]; then
    notes="$(printf 'Known issue: %s\n\n%s' "$SANDBOX_WAIVER" "$notes")"
  fi
  flags=()
  if [[ "$IS_PRERELEASE" == true ]]; then
    flags+=(--prerelease)
  fi
  check_tag
  gh release create "$tag" --repo "$repo" --title "Flint CLI $version" \
    --notes "$notes" --generate-notes --verify-tag --draft "${flags[@]}"
  # GitHub can take a few seconds to list a new draft.
  for delay in 1 2 4 8 16 0; do
    release="$(find_release)"
    [[ "$release" == '{}' ]] || break
    sleep "$delay"
  done
  if [[ "$release" == '{}' ]]; then
    echo "GitHub doesn't list the new draft for $tag yet. Rerun this job to continue with it." >&2
    exit 1
  fi
fi

release_id="$(jq -er '.id' <<< "$release")"
draft="$(jq -r '.draft' <<< "$release")"
jq -e --argjson prerelease "$IS_PRERELEASE" '.prerelease == $prerelease' <<< "$release" > /dev/null
if [[ "$draft" == true ]]; then
  jq -e --arg marker "$marker" '.body | contains($marker)' <<< "$release" > /dev/null
fi

assets=("$dist"/*.tar.gz "$dist"/*.zip "$dist/checksums.txt")
# Refuse unexpected assets before uploading anything. Never touch a published asset.
expected="$(printf '%s\n' "${assets[@]##*/}" | jq -R . | jq -s .)"
jq -e --argjson names "$expected" 'all(.assets[]; .name as $name | $names | index($name) != null)' <<< "$release" > /dev/null

for file in "${assets[@]}"; do
  name="${file##*/}"
  asset="$(jq -ce --arg name "$name" '[.assets[] | select(.name == $name)] |
    if length > 1 then error("Duplicate asset") else .[0] // {} end' <<< "$release")"
  if [[ "$(jq -r '.state' <<< "$asset")" == starter && "$draft" == true ]]; then
    # GitHub can leave an empty starter record after a failed upload.
    asset_id="$(jq -er 'select(.size == 0) | .id' <<< "$asset")"
    check_tag
    gh api --method DELETE "repos/$repo/releases/assets/$asset_id"
    asset='{}'
  fi
  if [[ "$asset" == '{}' && "$draft" == true ]]; then
    check_tag
    gh release upload "$tag" "$file" --repo "$repo"
    asset="$(gh api "repos/$repo/releases/$release_id" |
      jq -ce --arg name "$name" '.assets[] | select(.name == $name)')"
  fi
  asset_id="$(jq -er 'select(.state == "uploaded") | .id' <<< "$asset")"
  gh api --allow-escape-sequences -H 'Accept: application/octet-stream' \
    "repos/$repo/releases/assets/$asset_id" > "$scratch/$name"
  cmp "$file" "$scratch/$name"
done

if [[ "$draft" == true ]]; then
  make_latest=true
  if [[ "$IS_PRERELEASE" == true ]]; then
    make_latest=false
  fi
  check_tag
  gh api --method PATCH "repos/$repo/releases/$release_id" -F draft=false -f "make_latest=$make_latest" --silent
fi
