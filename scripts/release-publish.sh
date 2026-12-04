#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Ported from github.com/3leaps/canonprims scripts/release-publish.sh at defcc88.
# Promote the draft only when every remote asset is byte-identical to the
# verified local signed set, then require a published, immutable release.
# Usage: release-publish.sh [DIR]
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$root"
# shellcheck source=scripts/release-common.sh
source "$root/scripts/release-common.sh"
directory="${1:-dist/release}"
tag="$(release_tag)"
"$root/scripts/validate-release-assets.sh" "$directory" signed
"$root/scripts/verify-checksums.sh" "$directory"
"$root/scripts/verify-staged-public.sh" "$directory"
"$root/scripts/verify-signatures.sh" "$directory"
verify_remote_release_bytes "$directory"
require_published_anchor "$directory"
release_gh release edit "$tag" --repo "$FUZZMUSTER_REPOSITORY" --draft=false
assert_published_immutable
echo "[ok] release $tag published and immutable"
