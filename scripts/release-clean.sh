#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Remove the staged release sets and their anchors: dist/release,
# dist/published and the two .anchor files beside them. Fixed paths inside
# this checkout only; a symlink at any of them is refused, never followed.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$root"
[[ ! -L dist ]] || {
    echo 'error: dist is a symlink' >&2
    exit 1
}
for path in dist/release dist/release.anchor dist/published dist/published.anchor; do
    [[ ! -L "$path" ]] || {
        echo "error: $path is a symlink" >&2
        exit 1
    }
done
for path in dist/release.anchor dist/published.anchor; do
    [[ ! -e "$path" ]] || rm -f -- "$path"
done
for path in dist/release dist/published; do
    [[ ! -e "$path" ]] || rm -r -f -- "$path"
done
echo '[ok] dist/release, dist/published and their anchors removed'
