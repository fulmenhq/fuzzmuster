#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Ported from github.com/3leaps/canonprims scripts/validate-release-assets.sh at defcc88.
# Validate the exact release inventory of a directory at one ceremony stage.
# Usage: validate-release-assets.sh DIR base|signable|checksummed|signed
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/release-common.sh
source "$SCRIPT_DIR/release-common.sh"

directory="${1:-dist/release}"
mode="${2:-base}"

release_tag > /dev/null

case "$mode" in
    base) assert_exact_directory_inventory "$directory" release_base_assets ;;
    signable) assert_exact_directory_inventory "$directory" release_signable_assets ;;
    checksummed) assert_exact_directory_inventory "$directory" release_checksummed_assets ;;
    signed) assert_exact_directory_inventory "$directory" release_signed_assets ;;
    *)
        echo "usage: validate-release-assets.sh DIR base|signable|checksummed|signed" >&2
        exit 1
        ;;
esac

echo "[ok] exact $mode release asset inventory verified"
