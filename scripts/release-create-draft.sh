#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Ported from github.com/3leaps/canonprims scripts/release-create-draft.sh at defcc88.
# Create the draft GitHub release from the complete, verified, signed release
# set, targeting the anchored commit. The release stays a draft.
# Usage: release-create-draft.sh TAG [DIR]
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$root"
# shellcheck source=scripts/release-common.sh
source "$root/scripts/release-common.sh"
export FUZZMUSTER_RELEASE_TAG="${1:?canonical tag required}"
directory="${2:-dist/release}"
tag="$(release_tag)"
"$root/scripts/validate-release-assets.sh" "$directory" signed
"$root/scripts/verify-checksums.sh" "$directory"
"$root/scripts/verify-staged-public.sh" "$directory"
"$root/scripts/verify-signatures.sh" "$directory"
[[ -z "${GH_REPO+x}" ]] || {
    echo 'error: GH_REPO must be unset; repository authority is fixed' >&2
    exit 1
}
# Only "release not found" proves absence (gh also finds drafts by tag);
# transport or auth failures are not absence.
err="$(mktemp)"
trap 'rm -f "$err"' EXIT
if release_gh release view "$tag" --repo "$FUZZMUSTER_REPOSITORY" --json tagName > /dev/null 2> "$err"; then
    echo 'error: a release (or draft) for this tag already exists' >&2
    exit 1
fi
grep -q 'release not found' "$err" || {
    echo 'error: release absence unknown' >&2
    cat "$err" >&2
    exit 1
}
files=()
while IFS= read -r name; do files+=("$directory/$name"); done < <(release_signed_assets)
require_published_anchor "$directory"
commit="$(awk -F= '$1=="commit" {print $2}' "$directory.anchor")"
release_gh release create "$tag" --repo "$FUZZMUSTER_REPOSITORY" --verify-tag --draft --target "$commit" \
    --title "$tag" --notes-file "$directory/release-notes-$tag.md" ${files[@]+"${files[@]}"}
assert_github_release_state release_signed_assets
echo "[ok] draft release $tag created at $commit with the signed release set; review it, then make release-publish"
