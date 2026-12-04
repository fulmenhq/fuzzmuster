#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Ported from github.com/3leaps/canonprims scripts/generate-checksums.sh at defcc88.
# Write SHA256SUMS over the complete signable release set, only once it is staged.
# Usage: generate-checksums.sh [DIR]
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
# shellcheck source=scripts/release-common.sh
source "$root/scripts/release-common.sh"
directory="${1:-dist/release}"
"$root/scripts/validate-release-assets.sh" "$directory" signable
"$root/scripts/verify-public-key.sh" "$directory/fuzzmuster-release-signing-key.asc"
files=()
while IFS= read -r name; do files+=("$name"); done < <(release_signable_assets | LC_ALL=C sort)
(
    cd "$directory"
    # Never write through a link: the manifest is created, not followed.
    [[ ! -e SHA256SUMS && ! -L SHA256SUMS ]] || {
        echo "error: SHA256SUMS already exists" >&2
        exit 1
    }
    python3 -I - ${files[@]+"${files[@]}"} > SHA256SUMS << 'PY'
import hashlib
import sys
for name in sys.argv[1:]:
    with open(name, 'rb') as handle:
        print(hashlib.sha256(handle.read()).hexdigest() + '  ' + name)
PY
)
"$root/scripts/verify-checksums.sh" "$directory"
