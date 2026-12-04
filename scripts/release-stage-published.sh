#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Ported from github.com/3leaps/canonprims scripts/release-stage-published.sh at defcc88.
# Download the published, immutable GitHub release for FUZZMUSTER_RELEASE_TAG
# into a new directory and verify it independently: the live tag is still the
# recorded ceremony anchor, the release and the tag name the same commit, the
# asset set is exact, the public key, anchors and notes equal the tagged
# commit's, SHA256SUMS.asc is by the committed signing subkey, and every
# checksum matches.
# Usage: release-stage-published.sh [TAG] [OUT_DIR]
set -euo pipefail

die() {
    echo "error: $*" >&2
    exit 1
}

root="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$root"
# shellcheck source=scripts/release-common.sh
source "$root/scripts/release-common.sh"

tag="$(release_tag "${1:-${FUZZMUSTER_RELEASE_TAG:-}}")"
export FUZZMUSTER_RELEASE_TAG="$tag"
out_dir="${2:-dist/published}"
[[ ! -e "$out_dir" && ! -L "$out_dir" ]] || die "$out_dir already exists; run make release-clean first"

# The recorded ceremony anchor is required: the live tag must still be the
# tag object and commit approved at the ceremony.
load_ceremony_anchor || die 'the recorded ceremony anchor (FUZZMUSTER_RELEASE_ANCHOR_FILE) is required'
scratch="$(mktemp -d "${TMPDIR:-/tmp}/fuzzmuster-published.XXXXXX")"
trap 'rm -rf "$scratch"' EXIT
FUZZMUSTER_ANCHOR_OUT="$scratch/verified.anchor" "$root/scripts/release-verify-published-tag.sh"
object="$(awk -F= '$1=="object" {print $2}' "$scratch/verified.anchor")"
commit="$(awk -F= '$1=="commit" {print $2}' "$scratch/verified.anchor")"
[[ "$object" =~ ^[0-9a-f]{40}$ && "$commit" =~ ^[0-9a-f]{40}$ ]] || die 'verification returned no valid anchor'
[[ "$object" == "$FUZZMUSTER_EXPECTED_TAG_OBJECT" && "$commit" == "$FUZZMUSTER_EXPECTED_COMMIT" ]] ||
    die 'live tag differs from the recorded ceremony anchor'

if [[ "$(release_gh repo view "$FUZZMUSTER_REPOSITORY" --json nameWithOwner --jq .nameWithOwner)" != "$FUZZMUSTER_REPOSITORY" ]]; then
    die 'GitHub repository identity mismatch'
fi

state="$scratch/state.json"
expected="$scratch/expected.txt"
actual="$scratch/actual.txt"
release_gh release view "$tag" --repo "$FUZZMUSTER_REPOSITORY" \
    --json tagName,targetCommitish,isDraft,assets > "$state"
if ! jq -e --arg tag "$tag" --arg commit "$commit" \
    '.tagName == $tag and .targetCommitish == $commit and .isDraft == false' "$state" > /dev/null; then
    die 'GitHub release must be published (non-draft) at the verified tagged commit'
fi
assert_published_immutable

release_signed_assets | LC_ALL=C sort > "$expected"
jq -r '.assets[].name' "$state" | LC_ALL=C sort > "$actual"
if ! cmp -s "$expected" "$actual"; then
    diff -u "$expected" "$actual" >&2 || true
    die 'published GitHub release asset inventory mismatch'
fi

stage="$scratch/stage"
mkdir -p "$stage"
release_gh release download "$tag" --repo "$FUZZMUSTER_REPOSITORY" --pattern '*' --dir "$stage"
assert_exact_directory_inventory "$stage" release_signed_assets

compare_blob() {
    local path="$1" file="$2" mode
    mode="$(git ls-tree "$commit" -- "$path" | awk '{print $1}')"
    [[ "$mode" == 100644 || "$mode" == 100755 ]] || die "committed public file missing: $path"
    git cat-file blob "$commit:$path" > "$scratch/blob"
    if [[ ! -s "$scratch/blob" || ! -f "$file" || -L "$file" ]] || ! cmp -s "$scratch/blob" "$file"; then
        die "published release public material differs from the verified commit ($path)"
    fi
}
for ext in txt ndjson; do
    compare_blob "keys/expected-fingerprints.$ext" "$stage/expected-fingerprints.$ext"
done
compare_blob docs/security/release-signing-keys.asc "$stage/fuzzmuster-release-signing-key.asc"
compare_blob "docs/releases/$tag.md" "$stage/release-notes-$tag.md"
"$root/scripts/verify-public-key.sh" "$stage/fuzzmuster-release-signing-key.asc" > /dev/null
"$root/scripts/verify-signatures.sh" "$stage"
"$root/scripts/verify-checksums.sh" "$stage"

printf 'tag=%s\nobject=%s\ncommit=%s\n' "$tag" "$object" "$commit" > "$stage.anchor"
mkdir -p "$(dirname "$out_dir")"
mv "$stage" "$out_dir"
mv "$stage.anchor" "$out_dir.anchor"
echo "[ok] verified published release $tag staged in $out_dir"
