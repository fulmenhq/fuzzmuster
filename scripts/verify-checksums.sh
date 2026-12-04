#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Ported from github.com/3leaps/canonprims scripts/verify-checksums.sh at defcc88.
# SHA256SUMS lists exactly the signable release set, and every digest matches.
# Usage: verify-checksums.sh [DIR]
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
# shellcheck source=scripts/release-common.sh
source "$root/scripts/release-common.sh"
directory="${1:-dist/release}"
files=()
while IFS= read -r name; do files+=("$name"); done < <(release_signable_assets)
python3 -I - "$directory" ${files[@]+"${files[@]}"} << 'PY'
import hashlib
import pathlib
import re
import sys
directory = pathlib.Path(sys.argv[1])
expected = sorted(sys.argv[2:])
path = directory / 'SHA256SUMS'
if not path.is_file() or path.is_symlink():
    sys.exit('error: unsafe or absent checksum manifest')
entries = {}
for line in path.read_text().splitlines():
    digest, sep, name = line.partition('  ')
    if not sep or not re.fullmatch('[0-9a-f]{64}', digest) or name in entries:
        sys.exit('error: malformed or duplicate checksum entry')
    entries[name] = digest
if sorted(entries) != expected:
    sys.exit('error: checksum inventory differs from exact release set')
for name in expected:
    asset = directory / name
    if not asset.is_file() or asset.is_symlink() or not asset.stat().st_size:
        sys.exit('error: missing or unsafe checksummed asset')
    if hashlib.sha256(asset.read_bytes()).hexdigest() != entries[name]:
        sys.exit('error: checksum mismatch for ' + name)
print('[ok] SHA256SUMS matches the exact release set')
PY
