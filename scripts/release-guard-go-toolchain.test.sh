#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Controls for release-guard-go-toolchain.sh with a fake go command and
# fixture workflows, plus a check that the real workflow has one parseable pin.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
scratch="$(cd "$(mktemp -d)" && pwd -P)"
trap 'rm -rf "$scratch"' EXIT
unset GO

[[ "$(grep -cE '^  GO_TOOLCHAIN: [0-9]+\.[0-9]+\.[0-9]+$' "$root/.github/workflows/ci.yml")" == 1 ]] || {
    echo 'error: .github/workflows/ci.yml must pin one GO_TOOLCHAIN X.Y.Z' >&2
    exit 1
}
echo '[ok] the CI workflow pins one Go toolchain'

repo="$scratch/repo"
mkdir -p "$repo/scripts" "$repo/.github/workflows" "$scratch/bin"
cp "$root/scripts/release-guard-go-toolchain.sh" "$repo/scripts/"
cat > "$scratch/bin/go" << 'SH'
#!/usr/bin/env bash
[[ "${GOTOOLCHAIN:-}" == local && "$*" == "env GOVERSION" ]] || exit 3
[[ "${FAKE_GOVERSION:-}" != fail ]] || exit 1
printf '%s\n' "$FAKE_GOVERSION"
SH
chmod +x "$scratch/bin/go"
workflow() {
    printf 'name: CI\nenv:\n%s\n  GOTOOLCHAIN: local\njobs: {}\n' "$1" > "$repo/.github/workflows/ci.yml"
}
out="$scratch/out"
guard=(env PATH="$scratch/bin:$PATH" "$repo/scripts/release-guard-go-toolchain.sh")
pass() {
    local label="$1"
    shift
    "$@" > "$out" 2>&1 || {
        cat "$out" >&2
        echo "error: expected success: $label" >&2
        exit 1
    }
    echo "[ok] $label"
}
refuse() {
    local label="$1" want="$2"
    shift 2
    if "$@" > "$out" 2>&1; then
        echo "error: expected refusal: $label" >&2
        exit 1
    fi
    grep -qF -- "$want" "$out" || {
        cat "$out" >&2
        echo "error: refusal for '$label' lacks: $want" >&2
        exit 1
    }
    echo "[ok] refused: $label"
}

workflow '  GO_TOOLCHAIN: 1.26.11'
pass 'go on PATH matches the pin' env FAKE_GOVERSION=go1.26.11 "${guard[@]}"
pass 'GO names a matching go' env FAKE_GOVERSION=go1.26.11 GO="$scratch/bin/go" "$repo/scripts/release-guard-go-toolchain.sh"
refuse 'a newer go' 'release builds need go1.26.11' env FAKE_GOVERSION=go1.27.4 "${guard[@]}"
refuse 'an older patch' 'release builds need go1.26.11' env FAKE_GOVERSION=go1.26.1 "${guard[@]}"
refuse 'a go that fails' 'cannot run' env FAKE_GOVERSION=fail "${guard[@]}"
refuse 'a missing GO' 'cannot run' env GO="$scratch/nope" "$repo/scripts/release-guard-go-toolchain.sh"
workflow '  GOFLAGS: -mod=readonly'
refuse 'no pin' 'found 0' env FAKE_GOVERSION=go1.26.11 "${guard[@]}"
workflow $'  GO_TOOLCHAIN: 1.26.11\n  GO_TOOLCHAIN: 1.27.4'
refuse 'two pins' 'found 2' env FAKE_GOVERSION=go1.26.11 "${guard[@]}"
workflow '  GO_TOOLCHAIN: stable'
refuse 'a pin that is not X.Y.Z' 'is not X.Y.Z' env FAKE_GOVERSION=go1.26.11 "${guard[@]}"
rm "$repo/.github/workflows/ci.yml"
refuse 'no workflow' 'ci.yml is missing' env FAKE_GOVERSION=go1.26.11 "${guard[@]}"
echo '[ok] release-guard-go-toolchain controls passed'
