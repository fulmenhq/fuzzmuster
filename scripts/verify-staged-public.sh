#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Ported from github.com/3leaps/canonprims scripts/verify-staged-public.sh at defcc88.
# The staged key, anchors and notes equal the verified tagged commit's files.
# Usage: verify-staged-public.sh [DIR]
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$root"
# shellcheck source=scripts/release-common.sh
source "$root/scripts/release-common.sh"
directory="${1:-dist/release}"
tag="$(release_tag)"
require_published_anchor "$directory" > /dev/null
commit="$(awk -F= '$1=="commit" {print $2}' "$directory.anchor")"
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
compare_blob() {
    local path="$1" file="$2" mode
    mode="$(git ls-tree "$commit" -- "$path" | awk '{print $1}')"
    [[ "$mode" == 100644 || "$mode" == 100755 ]] || {
        echo "error: committed public file missing: $path" >&2
        exit 1
    }
    git cat-file blob "$commit:$path" > "$scratch/blob"
    if [[ ! -s "$scratch/blob" || ! -f "$file" || -L "$file" ]] || ! cmp -s "$scratch/blob" "$file"; then
        echo "error: staged public material differs from the verified commit ($path)" >&2
        exit 1
    fi
}
for ext in txt ndjson; do compare_blob "keys/expected-fingerprints.$ext" "$directory/expected-fingerprints.$ext"; done
compare_blob docs/security/release-signing-keys.asc "$directory/fuzzmuster-release-signing-key.asc"
compare_blob "docs/releases/$tag.md" "$directory/release-notes-$tag.md"
"$root/scripts/verify-public-key.sh" "$directory/fuzzmuster-release-signing-key.asc" > /dev/null
echo '[ok] staged public material matches the verified commit'
