#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Ported from github.com/3leaps/canonprims scripts/sign-release-assets.sh at defcc88.
# Sign SHA256SUMS of the staged, checksummed release set (OpenPGP only).
# Usage: sign-release-assets.sh [DIR]
#
# Environment: FUZZMUSTER_RELEASE_TAG, FUZZMUSTER_PGP_KEY_ID (the committed
# signing subkey followed by !), FUZZMUSTER_GPG_SIGNING_FINGERPRINT,
# FUZZMUSTER_GPG_HOMEDIR, FUZZMUSTER_DECERNOR_BIN and
# FUZZMUSTER_RELEASE_ANCHOR_FILE.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$root"
# shellcheck source=scripts/release-common.sh
source "$root/scripts/release-common.sh"
directory="${1:-dist/release}"
release_tag > /dev/null
require_published_anchor "$directory"
"$root/scripts/validate-release-assets.sh" "$directory" checksummed
"$root/scripts/verify-checksums.sh" "$directory"
"$root/scripts/verify-staged-public.sh" "$directory"
"$root/scripts/release-sign-manifest.sh" "$directory"
"$root/scripts/validate-release-assets.sh" "$directory" signed
