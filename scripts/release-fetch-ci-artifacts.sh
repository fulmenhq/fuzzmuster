#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Ported from github.com/3leaps/canonprims scripts/release-fetch-ci-artifacts.sh at defcc88.
# Stage the release workflow's archives and SBOM for the verified tag from one
# exact successful run and attempt.
# Usage: release-fetch-ci-artifacts.sh TAG [DIR]
set -euo pipefail
die() {
    echo "error: $*" >&2
    exit 1
}
root="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$root"
# shellcheck source=scripts/release-common.sh
source "$root/scripts/release-common.sh"
export FUZZMUSTER_RELEASE_TAG="${1:?canonical tag required}"
tag="$(release_tag)"
dest="${2:-dist/release}"
[[ ! -L "$dest" && ! -L "$dest.anchor" ]] || die 'unsafe artifact destination'
mkdir -p "$dest"
[[ -z "$(find "$dest" -mindepth 1 -maxdepth 1 -print)" ]] || die 'destination must be empty; run make release-clean first'
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
# The recorded ceremony anchor (tag object and commit) binds the download: a
# tag replaced since the ceremony, even re-signed by the approved key at the
# same commit, fails here before anything is staged.
load_ceremony_anchor || die 'the recorded ceremony anchor (FUZZMUSTER_RELEASE_ANCHOR_FILE) is required'
FUZZMUSTER_ANCHOR_OUT="$scratch/anchor" "$root/scripts/release-verify-published-tag.sh"
commit="$(awk -F= '$1=="commit" {print $2}' "$scratch/anchor")"
object="$(awk -F= '$1=="object" {print $2}' "$scratch/anchor")"
[[ "$commit" =~ ^[0-9a-f]{40}$ && "$object" =~ ^[0-9a-f]{40}$ ]] || die 'verification returned no valid anchor'
[[ "$object" == "$FUZZMUSTER_EXPECTED_TAG_OBJECT" &&
    "$commit" == "$FUZZMUSTER_EXPECTED_COMMIT" ]] || die 'verified tag differs from the recorded ceremony anchor'
runs="$(release_gh run list --repo "$FUZZMUSTER_REPOSITORY" --workflow release.yml --branch "$tag" --limit 100 \
    --json databaseId,headSha,conclusion,event \
    --jq "[.[] | select(.headSha == \"$commit\" and .conclusion == \"success\" and .event == \"push\") | .databaseId]")"
run="${FUZZMUSTER_RELEASE_RUN_ID:-}"
if [[ -n "$run" ]]; then
    [[ "$run" =~ ^[1-9][0-9]*$ ]] || die 'invalid selected run'
    jq -e --argjson run "$run" 'index($run) != null' <<< "$runs" > /dev/null || die 'selected run is not successful for this tag and commit'
else
    [[ "$(jq length <<< "$runs")" == 1 ]] || die 'select an exact successful run with FUZZMUSTER_RELEASE_RUN_ID'
    run="$(jq -r '.[0]' <<< "$runs")"
fi
release_gh api "repos/$FUZZMUSTER_REPOSITORY/actions/runs/$run" > "$scratch/run.json"
attempt="$(jq -r .run_attempt "$scratch/run.json")"
[[ "$attempt" =~ ^[1-9][0-9]*$ ]] || die 'invalid run attempt'
[[ -z "${FUZZMUSTER_RELEASE_RUN_ATTEMPT:-}" || "$FUZZMUSTER_RELEASE_RUN_ATTEMPT" == "$attempt" ]] || die 'requested attempt is not the current downloadable attempt'
jq -e --arg commit "$commit" --arg tag "$tag" \
    '.status == "completed" and .conclusion == "success" and .event == "push" and .head_sha == $commit and .head_branch == $tag and .path == ".github/workflows/release.yml"' \
    "$scratch/run.json" > /dev/null || die 'workflow identity mismatch'
for artifact in release-packages sbom release-identity; do
    release_gh run download "$run" --repo "$FUZZMUSTER_REPOSITORY" --name "$artifact" --dir "$scratch/download/$artifact"
done
# A successful rerun during download must not silently change the attempt.
[[ "$(release_gh api "repos/$FUZZMUSTER_REPOSITORY/actions/runs/$run" --jq .run_attempt)" == "$attempt" ]] || die 'run attempt changed during download'
jq -e --arg tag "$tag" --arg object "$object" --arg commit "$commit" \
    '(keys == ["commit", "object", "tag"]) and .tag == $tag and .object == $object and .commit == $commit' \
    "$scratch/download/release-identity/release-identity.json" > /dev/null || die 'artifact tag object or commit mismatch'
[[ "$(find "$scratch/download/release-identity" -mindepth 1 -print | wc -l | tr -d ' ')" == 1 ]] ||
    die 'unexpected entries in the release identity artifact'
# The archives must match the workflow's own SHA256SUMS exactly. That manifest
# is then dropped: the shipped SHA256SUMS is regenerated over the whole release
# set once the public material is staged.
packages="$scratch/download/release-packages"
check_package_set "$packages" || die 'release packages do not match the workflow SHA256SUMS'
rm -f "$packages/SHA256SUMS"
[[ "$(find "$scratch/download/sbom" -mindepth 1 -print | wc -l | tr -d ' ')" == 1 ]] ||
    die 'unexpected entries in the SBOM artifact'
while IFS= read -r -d '' file; do
    [[ -f "$file" && ! -L "$file" ]] || die 'unsafe artifact entry'
    name="${file##*/}"
    [[ "$name" != release-identity.json ]] || continue
    [[ ! -e "$dest/$name" ]] || die 'duplicate artifact basename'
    cp "$file" "$dest/$name"
done < <(find "$scratch/download" -mindepth 1 ! -type d -print0)
"$root/scripts/validate-release-assets.sh" "$dest" base
cp "$scratch/anchor" "$dest.anchor"
printf 'run=%s\nattempt=%s\n' "$run" "$attempt" >> "$dest.anchor"
require_published_anchor "$dest"
echo "[ok] staged the verified tag object and commit from run $run attempt $attempt"
