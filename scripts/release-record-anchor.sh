#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Ported from github.com/3leaps/canonprims scripts/release-record-anchor.sh at defcc88.
# Record the approved original tag identity, outside the checkout, without
# overwriting. Run right after release-push-tag: FUZZMUSTER_EXPECTED_TAG_OBJECT
# and FUZZMUSTER_EXPECTED_COMMIT name the tag object and commit the maintainer
# created and verified, and the published tag must still be exactly that.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$root"
file="${FUZZMUSTER_RELEASE_ANCHOR_FILE:?approved external anchor destination required (FUZZMUSTER_RELEASE_ANCHOR_FILE)}"
[[ "$file" == /* && ! -e "$file" && ! -L "$file" ]] || {
    echo 'error: absent absolute ceremony anchor destination required' >&2
    exit 1
}
[[ -d "$(dirname "$file")" ]] || {
    echo 'error: the ceremony anchor directory does not exist' >&2
    exit 1
}
destination="$(cd "$(dirname "$file")" && pwd -P)/$(basename "$file")"
case "$destination" in "$root" | "$root"/*)
    echo 'error: ceremony anchor must be outside the checkout' >&2
    exit 1
    ;;
esac
[[ "${FUZZMUSTER_EXPECTED_TAG_OBJECT:-}" =~ ^[0-9a-f]{40}$ && "${FUZZMUSTER_EXPECTED_COMMIT:-}" =~ ^[0-9a-f]{40}$ ]] || {
    echo 'error: original approved tag object and commit required' >&2
    exit 1
}
scratch="$(mktemp)"
trap 'rm -f "$scratch"' EXIT
FUZZMUSTER_ANCHOR_OUT="$scratch" "$root/scripts/release-verify-published-tag.sh"
set -C
cat "$scratch" > "$file"
echo '[ok] original approved ceremony anchor recorded; keep it until the release is published'
