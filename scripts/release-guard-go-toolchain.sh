#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Release binaries are built with the Go toolchain CI tests: the single
# workflow-level GO_TOOLCHAIN in .github/workflows/ci.yml. The go command is
# $GO (default: go on PATH), run with GOTOOLCHAIN=local so it never switches
# or downloads a toolchain itself.
set -euo pipefail
die() {
    echo "error: $*" >&2
    exit 1
}
root="$(cd "$(dirname "$0")/.." && pwd -P)"
ci="$root/.github/workflows/ci.yml"
[[ -f "$ci" && ! -L "$ci" ]] || die '.github/workflows/ci.yml is missing'
pins="$(grep -cE '^  GO_TOOLCHAIN:' "$ci" || true)"
[[ "$pins" == 1 ]] || die "expected one GO_TOOLCHAIN in .github/workflows/ci.yml, found $pins"
want="$(sed -nE 's/^  GO_TOOLCHAIN: ([0-9]+\.[0-9]+\.[0-9]+)$/\1/p' "$ci")"
[[ -n "$want" ]] || die 'GO_TOOLCHAIN in .github/workflows/ci.yml is not X.Y.Z'
go_bin="${GO:-go}"
have="$(GOTOOLCHAIN=local "$go_bin" env GOVERSION 2> /dev/null)" || die "cannot run $go_bin"
[[ "$have" == "go$want" ]] ||
    die "release builds need go$want (CI's GO_TOOLCHAIN) but $go_bin is $have; pass GO=/path/to/go$want/bin/go"
echo "[ok] Go toolchain is go$want, as CI tests"
