#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Ported from github.com/3leaps/canonprims scripts/release-stage-public.sh at defcc88.
# Stage the public signing key, its fingerprint anchors and the release notes
# from the verified tagged commit (git objects, not the working tree).
# Usage: release-stage-public.sh [DIR]
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$root"
# shellcheck source=scripts/release-common.sh
source "$root/scripts/release-common.sh"
directory="${1:-dist/release}"
tag="$(release_tag)"
require_published_anchor "$directory" > /dev/null
"$root/scripts/validate-release-assets.sh" "$directory" base > /dev/null
commit="$(awk -F= '$1=="commit" {print $2}' "$directory.anchor")"
copy_blob() {
    local path="$1" output="$2" mode
    mode="$(git ls-tree "$commit" -- "$path" | awk '{print $1}')"
    [[ "$mode" == 100644 || "$mode" == 100755 ]] || {
        echo "error: $path is not a regular committed file" >&2
        exit 1
    }
    [[ ! -e "$output" && ! -L "$output" ]] || {
        echo "error: $output already exists" >&2
        exit 1
    }
    git cat-file blob "$commit:$path" > "$output"
    [[ -s "$output" ]] || {
        echo "error: $path is empty" >&2
        exit 1
    }
}
for ext in txt ndjson; do
    copy_blob "keys/expected-fingerprints.$ext" "$directory/expected-fingerprints.$ext"
done
copy_blob docs/security/release-signing-keys.asc "$directory/fuzzmuster-release-signing-key.asc"
copy_blob "docs/releases/$tag.md" "$directory/release-notes-$tag.md"
"$root/scripts/verify-public-key.sh" "$directory/fuzzmuster-release-signing-key.asc"
"$root/scripts/validate-release-assets.sh" "$directory" signable
