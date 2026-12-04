#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Install the checksum-pinned Decernor release binary for CI.
# Usage: install-decernor.sh DIR   (prints the installed path)
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
pin="$root/config/release/decernor-ci-sha256.txt"
dir="${1:?usage: install-decernor.sh DIR}"

# The pin holds one checksum line, after '#' comment lines, naming the archive
# decernor_X.Y.Z_<os>_<arch>.tar.gz.
pinline="$(grep -v '^#' "$pin")"
[[ "$pinline" =~ ^[0-9a-f]{64}\ \ [^[:space:]]+$ ]] || {
    echo "error: the Decernor pin must hold exactly one checksum line" >&2
    exit 1
}
name="${pinline##* }"
[[ "$name" =~ ^decernor_([0-9]+\.[0-9]+\.[0-9]+)_[a-z0-9]+_[a-z0-9]+\.tar\.gz$ ]] || {
    echo "error: unexpected Decernor pin: $name" >&2
    exit 1
}
version="${BASH_REMATCH[1]}"
# The pinned archive runs only on its own platform, never under emulation.
[[ "$name" == *_linux_amd64.tar.gz && "$(uname -s)/$(uname -m)" == Linux/x86_64 ]] || {
    echo "error: the Decernor pin ($name) does not match this host ($(uname -s)/$(uname -m))" >&2
    exit 1
}

mkdir -p "$dir"
printf '%s\n' "$pinline" > "$dir/$name.sha256"
curl --proto '=https' --tlsv1.2 --fail --silent --show-error --location --retry 3 \
    "https://github.com/3leaps/decernor/releases/download/v${version}/${name}" \
    --output "$dir/$name"
(cd "$dir" && sha256sum --check --status "$name.sha256") || {
    echo "error: Decernor download does not match the pinned checksum" >&2
    exit 1
}
tar -xzf "$dir/$name" -C "$dir" decernor
[[ -f "$dir/decernor" && ! -L "$dir/decernor" ]] || {
    echo "error: the Decernor archive holds no regular decernor file" >&2
    exit 1
}
chmod +x "$dir/decernor"
printf '%s\n' "$dir/decernor"
