#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Controls for release-checkout.sh against a real fixture repository and a
# local bare origin: sync-main, detach, guard-detached and reattach, each with
# its refusals.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
scratch="$(cd "$(mktemp -d)" && pwd -P)"
trap 'rm -rf "$scratch"' EXIT
unset RELEASE_TAG FUZZMUSTER_RELEASE_TAG

g() { git -c user.name=fixture -c user.email=fixture@example.invalid -c commit.gpgsign=false -c tag.gpgsign=false "$@"; }
repo="$scratch/repo"
mkdir -p "$repo/scripts"
cp "$root/scripts/release-checkout.sh" "$repo/scripts/"
printf 'dist/\n' > "$repo/.gitignore"
printf 'one\n' > "$repo/file.txt"
g init -q -b main "$repo"
g -C "$repo" add -A
g -C "$repo" commit -qm one
g init -q --bare -b main "$scratch/origin.git"
g -C "$repo" remote add origin "$scratch/origin.git"
g -C "$repo" push -q origin main
g clone -q "$scratch/origin.git" "$scratch/other"

run() { "$repo/scripts/release-checkout.sh" "$@"; }
out="$scratch/out"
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
head_of() { git -C "$repo" rev-parse HEAD; }
on_branch() { [[ "$(git -C "$repo" symbolic-ref --quiet --short HEAD)" == "$1" ]]; }

# sync-main
printf 'two\n' > "$scratch/other/file.txt"
g -C "$scratch/other" commit -qam two
g -C "$scratch/other" push -q origin main
pass 'sync-main fast-forwards main to origin/main' run sync-main
[[ "$(head_of)" == "$(git -C "$scratch/other" rev-parse HEAD)" ]]
printf 'dirty\n' >> "$repo/file.txt"
refuse 'sync-main with a dirty tree' 'working tree is not clean' run sync-main
g -C "$repo" checkout -q -- file.txt
printf 'untracked\n' > "$repo/new.txt"
refuse 'sync-main with an untracked file' 'working tree is not clean' run sync-main
rm "$repo/new.txt"
g -C "$repo" switch -q -c work
refuse 'sync-main off main' 'switch to main first' run sync-main
g -C "$repo" switch -q main
printf 'local\n' > "$repo/file.txt"
g -C "$repo" commit -qam local
printf 'remote\n' > "$scratch/other/file.txt"
g -C "$scratch/other" commit -qam remote
g -C "$scratch/other" push -q origin main
refuse 'sync-main when main has diverged' 'diverged' run sync-main
g -C "$repo" fetch -q origin
g -C "$repo" reset -q --hard origin/main
g -C "$repo" branch -q -f work main

# detach
tagged="$(head_of)"
g -C "$repo" tag -a -m 'Release 1.2.3' v1.2.3
g -C "$repo" tag v1.2.4
printf 'side\n' > "$repo/file.txt"
g -C "$repo" switch -q -c side
g -C "$repo" commit -qam side
g -C "$repo" tag -a -m 'Release 1.2.5' v1.2.5
g -C "$repo" switch -q work
refuse 'detach without a tag' 'canonical FUZZMUSTER_RELEASE_TAG' run detach
refuse 'detach with RELEASE_TAG set' 'RELEASE_TAG alias is forbidden' env RELEASE_TAG= FUZZMUSTER_RELEASE_TAG=v1.2.3 "$repo/scripts/release-checkout.sh" detach
refuse 'detach to a non-canonical tag' 'canonical FUZZMUSTER_RELEASE_TAG' env FUZZMUSTER_RELEASE_TAG=v01.2.3 "$repo/scripts/release-checkout.sh" detach
refuse 'detach to a missing tag' 'not an annotated tag' env FUZZMUSTER_RELEASE_TAG=v9.9.9 "$repo/scripts/release-checkout.sh" detach
refuse 'detach to a lightweight tag' 'not an annotated tag' env FUZZMUSTER_RELEASE_TAG=v1.2.4 "$repo/scripts/release-checkout.sh" detach
refuse 'detach to a tag off origin/main' 'is not on origin/main' env FUZZMUSTER_RELEASE_TAG=v1.2.5 "$repo/scripts/release-checkout.sh" detach
printf 'dirty\n' >> "$repo/file.txt"
refuse 'detach with a dirty tree' 'working tree is not clean' env FUZZMUSTER_RELEASE_TAG=v1.2.3 "$repo/scripts/release-checkout.sh" detach
g -C "$repo" checkout -q -- file.txt
on_branch work
export FUZZMUSTER_RELEASE_TAG=v1.2.3
refuse 'guard-detached on a branch' 'HEAD is on a branch' run guard-detached
pass 'detach checks out the tag commit detached' run detach
! git -C "$repo" symbolic-ref --quiet HEAD > /dev/null
[[ "$(head_of)" == "$tagged" ]]
grep -qF 'returns to work' "$out"
pass 'detach again is a no-op' run detach
pass 'guard-detached at the tag commit' run guard-detached
mkdir -p "$repo/dist"
printf 'artifact\n' > "$repo/dist/archive"
pass 'guard-detached ignores ignored build output' run guard-detached
printf 'dirty\n' >> "$repo/file.txt"
refuse 'guard-detached with a dirty tree' 'working tree is not clean' run guard-detached
refuse 'reattach with a dirty tree' 'working tree is not clean' run reattach
g -C "$repo" checkout -q -- file.txt
refuse 'guard-detached for another tag' 'HEAD is not the v1.2.5 commit' env FUZZMUSTER_RELEASE_TAG=v1.2.5 "$repo/scripts/release-checkout.sh" guard-detached
refuse 'detach to another tag while detached' 'detached at another commit' env FUZZMUSTER_RELEASE_TAG=v1.2.5 "$repo/scripts/release-checkout.sh" detach
refuse 'sync-main while detached' 'run make release-reattach first' run sync-main

# reattach
pass 'reattach returns to the recorded branch' run reattach
on_branch work
[[ ! -e "$(git -C "$repo" rev-parse --path-format=absolute --git-path fuzzmuster-release-return)" ]]
pass 'reattach on a branch is a no-op' run reattach
on_branch work
g -C "$repo" switch -q --detach "$tagged"
pass 'reattach without a record returns to main' run reattach
on_branch main
g -C "$repo" switch -q --detach "$tagged"
printf -- '-x\n' > "$(git -C "$repo" rev-parse --path-format=absolute --git-path fuzzmuster-release-return)"
refuse 'reattach to an invalid recorded branch' 'not a local branch' run reattach
printf 'gone\n' > "$(git -C "$repo" rev-parse --path-format=absolute --git-path fuzzmuster-release-return)"
refuse 'reattach to a missing recorded branch' 'not a local branch' run reattach
refuse 'unknown subcommand' 'usage:' run nope
echo '[ok] release-checkout controls passed'
