#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Stage a local build of the verified tag in place of the release workflow's
# artifacts, when the workflow cannot produce them. The checkout must be the
# clean, detached commit of the recorded ceremony anchor, built with the Go
# toolchain CI tests. The archives must match the SHA256SUMS that packaged
# them; that manifest is then dropped, exactly as for the workflow download.
# The release continues at release-stage-public.
# Usage: release-stage-local-build.sh TAG [DIR]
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
sbom="sbom/fuzzmuster.cdx.json"
[[ ! -L "$dest" && ! -L "$dest.anchor" ]] || die 'unsafe staging destination'
[[ ! -e "$dest.anchor" ]] || die "$dest.anchor already exists; run make release-clean first"
mkdir -p "$dest"
[[ -z "$(find "$dest" -mindepth 1 -maxdepth 1 -print)" ]] || die 'destination must be empty; run make release-clean first'
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
# The recorded ceremony anchor binds the build, as it binds the download.
load_ceremony_anchor || die 'the recorded ceremony anchor (FUZZMUSTER_RELEASE_ANCHOR_FILE) is required'
FUZZMUSTER_ANCHOR_OUT="$scratch/anchor" "$root/scripts/release-verify-published-tag.sh"
commit="$(awk -F= '$1=="commit" {print $2}' "$scratch/anchor")"
object="$(awk -F= '$1=="object" {print $2}' "$scratch/anchor")"
[[ "$commit" =~ ^[0-9a-f]{40}$ && "$object" =~ ^[0-9a-f]{40}$ ]] || die 'verification returned no valid anchor'
[[ "$object" == "$FUZZMUSTER_EXPECTED_TAG_OBJECT" &&
    "$commit" == "$FUZZMUSTER_EXPECTED_COMMIT" ]] || die 'verified tag differs from the recorded ceremony anchor'
# The build reads the working tree: it must be exactly the anchored commit.
clean_at_anchor() {
    [[ "$(git rev-parse HEAD)" == "$commit" ]] || die "HEAD is not the anchored commit of $tag; run make release-detach"
    [[ -z "$(git status --porcelain)" ]] || die "$1"
}
clean_at_anchor 'working tree must be clean'
make --no-print-directory release-guard-go-toolchain
# A stale SBOM from another build is never staged.
[[ ! -L "$sbom" ]] || die "$sbom is a symlink"
rm -f -- "$sbom"
packages="$scratch/package"
PACKAGE_OUT_DIR="$packages" make --no-print-directory package
make --no-print-directory dependencies
clean_at_anchor 'the build changed the working tree'
check_package_set "$packages" || die 'local packages do not match their SHA256SUMS'
rm -f "$packages/SHA256SUMS"
[[ -f "$sbom" && -s "$sbom" && ! -L "$sbom" ]] || die "the build produced no $sbom"
while IFS= read -r name; do
    cp "$packages/$name" "$dest/$name"
done < <(release_archive_assets)
cp "$sbom" "$dest/fuzzmuster.cdx.json"
"$root/scripts/validate-release-assets.sh" "$dest" base
cp "$scratch/anchor" "$dest.anchor"
printf 'run=local\nattempt=local\n' >> "$dest.anchor"
require_published_anchor "$dest"
echo "[ok] staged a local build of the verified tag object and commit"
