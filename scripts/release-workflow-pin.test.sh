#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Ported from github.com/fulmenhq/tableprims scripts/release-workflow-pin.test.sh at f747c47.
# Every workflow and local action matches its reviewed digest and is
# read-only; each listed mutation of a workflow, an action or the pin is
# refused, and the ceremony reads the committed tree, not the working tree.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
py="${PYTHON:-python3}"
"$py" -c 'import yaml' 2> /dev/null || {
    echo 'error: the workflow pin test needs PyYAML' >&2
    exit 1
}
(cd "$root" && "$py" -B -E scripts/release-workflow-pin.py check) > /dev/null
# Pin controls, on a scratch repository holding the real workflows and pin.
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
repo="$scratch/repo"
mkdir -p "$repo/.github/workflows" "$repo/.github/actions/make-check" "$repo/config/release"
cp "$root"/.github/workflows/*.yml "$repo/.github/workflows/"
cp "$root/.github/actions/make-check/action.yml" "$repo/.github/actions/make-check/"
cp "$root/config/release/release-workflow.sha256" "$repo/config/release/"
git -C "$repo" init -q -b main
git -C "$repo" config user.name fixture
git -C "$repo" config user.email fixture@example.invalid
git -C "$repo" config commit.gpgsign false
git -C "$repo" config core.autocrlf false
git -C "$repo" add -A
git -C "$repo" commit -qm base
# Edit in place without leaving a backup file among the workflows.
sed_in_place() {
    local script="$1" file="$2"
    sed "$script" "$file" > "$file.tmp" && mv "$file.tmp" "$file"
}
pin() { (cd "$repo" && PYTHONDONTWRITEBYTECODE=1 "$py" -B -E "$root/scripts/release-workflow-pin.py" "$@") > "$scratch/out" 2>&1; }
refused() {
    if pin "${@:2}"; then
        echo "error: workflow pin accepted: $1" >&2
        exit 1
    fi
    grep -q "$1" "$scratch/out" || {
        cat "$scratch/out" >&2
        exit 1
    }
}
pin_with() {
    (cd "$repo" && for f in .github/actions/make-check/action.yml .github/workflows/ci.yml .github/workflows/release.yml .github/workflows/surface-scan.yml; do
        printf '%s  %s\n' "$("$py" -c 'import hashlib, sys; print(hashlib.sha256(open(sys.argv[1], "rb").read()).hexdigest())' "$f")" "$f"
    done) > "$repo/config/release/release-workflow.sha256"
}
pin check
pin verify-commit HEAD
# A workflow edited without its pin fails, however small the edit.
sed_in_place 's/timeout-minutes: 20/timeout-minutes: 21/' "$repo/.github/workflows/ci.yml"
refused 'differs from its reviewed digest' check
git -C "$repo" checkout -q -- .github
# A local action edited without its pin fails: it changes what a workflow runs.
printf '# changed\n' >> "$repo/.github/actions/make-check/action.yml"
refused 'action.yml differs from its reviewed digest' check
git -C "$repo" checkout -q -- .github
printf 'name: x\n' > "$repo/.github/actions/make-check/extra.yml"
refused 'extra.yml is not pinned' check
rm "$repo/.github/actions/make-check/extra.yml"
# A pinned workflow that is deleted fails.
rm "$repo/.github/workflows/ci.yml"
refused 'pinned workflow .github/workflows/ci.yml is missing' check
git -C "$repo" checkout -q -- .github
# The pin edited without the workflow fails.
git -C "$repo" checkout -q -- .github
# Flip the first hex digit (to one it is not), so the edit always changes it.
sed_in_place '1{s/^0/1/;t
s/^./0/;}' "$repo/config/release/release-workflow.sha256"
refused 'differs from its reviewed digest' check
git -C "$repo" checkout -q -- config
# Both edited together, as one reviewed change, passes.
sed_in_place 's/timeout-minutes: 20/timeout-minutes: 21/' "$repo/.github/workflows/ci.yml"
pin_with
pin check
git -C "$repo" checkout -q -- .
# Every workflow file is pinned, whatever its triggers (a plain push, push
# with no filter, create, or anything else can run on a tag).
for body in 'on: push' 'on: [push]' 'on:\n  push:\n' 'on:\n  push: {}\n' 'on:\n  push:\n    paths: [x]\n' 'on: create' 'on:\n  workflow_dispatch:\n'; do
    printf "$body\npermissions:\n  contents: read\njobs: {}\n" > "$repo/.github/workflows/extra.yml"
    refused 'extra.yml is not pinned' check
done
rm "$repo/.github/workflows/extra.yml"
# A pinned workflow must be read-only, at the top and in every job.
sed_in_place 's/^  contents: read$/  contents: write/' "$repo/.github/workflows/ci.yml"
pin_with
refused 'ci.yml must declare top-level permissions: contents: read' check
git -C "$repo" checkout -q -- .
"$py" -c 'import sys; p = sys.argv[1]; s = open(p).read(); open(p, "w").write(s.replace("    timeout-minutes: 20\n", "    timeout-minutes: 20\n    permissions:\n      id-token: write\n", 1))' "$repo/.github/workflows/ci.yml"
pin_with
refused 'grants more than read' check
git -C "$repo" checkout -q -- .
pin check
# Structural rules on every pinned file, each checked with the pin updated so
# that only the rule can refuse: mutate FILE OLD NEW replaces the first OLD.
mutate() {
    "$py" -c 'import sys; p, old, new = sys.argv[1:]; s = open(p).read(); assert old in s, old; open(p, "w").write(s.replace(old, new, 1))' \
        "$repo/$1" "$2" "$3"
}
structural() {
    local want="$1" file="$2" old="$3" new="$4"
    mutate "$file" "$old" "$new"
    pin_with
    refused "$want" check
    git -C "$repo" checkout -q -- .
}
release=.github/workflows/release.yml
checkout_sha='actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1'
image_digest='@sha256:9bd9e41febba7c68ec0e1879fe92afb270a6779e29ea4fdee10fbd24c09e8a10'
# The release workflow runs only on a push of tags.
structural 'release.yml must trigger only on a push of tags' "$release" '    tags: ["v*"]' $'    tags: ["v*"]\n  workflow_dispatch:'
structural 'release.yml must trigger only on a push of tags' "$release" '    tags: ["v*"]' $'    tags: ["v*"]\n    branches: [main]'
structural 'release.yml must trigger only on a push of tags' "$release" $'  push:\n    tags: ["v*"]' '  release: {types: [published]}'
# Actions are pinned to a full commit SHA, or local.
structural 'is not pinned to a full commit SHA' "$release" "$checkout_sha" 'actions/checkout@v7'
structural 'is not pinned to a full commit SHA' "$release" "$checkout_sha" 'actions/checkout@3d3c42e'
structural 'is not pinned to a full commit SHA' .github/workflows/ci.yml "$checkout_sha" 'docker://alpine'
# Job container and service images are digest-pinned.
structural 'job verify image is not digest-pinned' "$release" "$image_digest" ''
structural 'image is not digest-pinned' "$release" $'    container:\n' $'    services:\n      cache:\n        image: redis:7\n    container:\n'
# Nothing references the secrets context.
structural 'release.yml references the secrets context' "$release" '      PYTHONUTF8: "1"' $'      PYTHONUTF8: "1"\n      LEAK: ${{ secrets.ANY }}'
structural 'surface-scan.yml references the secrets context' .github/workflows/surface-scan.yml 'permissions:' $'env:\n  TOKEN: ${{ secrets.GITHUB_TOKEN }}\npermissions:'
structural 'release.yml references the secrets context' "$release" '      PYTHONUTF8: "1"' $'      PYTHONUTF8: "1"\n      LEAK: ${{ secrets[\'ANY\'] }}'
structural 'release.yml references the secrets context' "$release" '      PYTHONUTF8: "1"' $'      PYTHONUTF8: "1"\n      LEAK: ${{ toJSON(secrets) }}'
structural 'release.yml references the secrets context' "$release" '      PYTHONUTF8: "1"' $'      PYTHONUTF8: "1"\n      LEAK: "${{\n        secrets.ANY }}"'
structural 'release.yml references the secrets context' "$release" $'    needs: verify\n' $'    needs: verify\n    secrets: inherit\n'
# Prose may mention secrets: a comment is not a parsed value.
mutate "$release" 'permissions:' $'# This workflow reads no secrets.\npermissions:'
pin_with
pin check || {
    cat "$scratch/out" >&2
    echo 'error: a comment mentioning secrets was refused' >&2
    exit 1
}
git -C "$repo" checkout -q -- .
# No run step invokes the GitHub CLI, however it is spelled, in any workflow
# or local action.
for spelling in 'gh release create v1' '/usr/bin/gh release create v1' '\gh release upload v1 x' '"gh" api repos/x/y' "\$'gh' api x" 'out=$(gh release view v1)' 'GH_TOKEN=x gh release edit v1'; do
    structural 'a run step invokes the GitHub CLI' "$release" $'          make dependencies\n' $'          make dependencies\n          '"$spelling"$'\n'
done
structural 'ci.yml: a run step invokes the GitHub CLI' .github/workflows/ci.yml $'          make check\n' $'          make check\n          gh api repos/x/y\n'
structural 'action.yml: a run step invokes the GitHub CLI' .github/actions/make-check/action.yml 'run: make check-platform PYTHON=python' 'run: make check-platform PYTHON=python; gh release list'
# No run step calls a release or upload endpoint.
structural 'a run step calls a release or upload endpoint' "$release" $'          make dependencies\n' $'          make dependencies\n          curl -X POST https://api.github.com/repos/x/y/releases\n'
structural 'a run step calls a release or upload endpoint' "$release" $'          make dependencies\n' $'          make dependencies\n          curl --data-binary @a https://uploads.github.com/repos/x/y/releases/1/assets\n'
# The job token reaches release-restore-tag-ref.sh through env, and is allowed.
grep -q 'GITHUB_TOKEN: ${{ github.token }}' "$repo/$release"
pin check
# A yaml.py or yaml/__init__.py beside the checker or in the working directory
# is never imported by the checker or by Makefile's PYTHON auto-selection probe
# (-P -B -E).
mkdir -p "$scratch/shadow" "$repo/scripts" "$repo/yaml"
cp "$root/scripts/release-workflow-pin.py" "$scratch/shadow/"
cp "$root/scripts/release-workflow-pin.py" "$repo/scripts/"
printf 'raise SystemExit("shadow yaml imported")\n' > "$scratch/shadow/yaml.py"
printf 'raise SystemExit("cwd shadow yaml imported")\n' > "$repo/yaml.py"
printf 'raise SystemExit("cwd shadow yaml package imported")\n' > "$repo/yaml/__init__.py"
(cd "$repo" && "$py" -P -B -E "$scratch/shadow/release-workflow-pin.py" check) > "$scratch/out" 2>&1 || true
if grep -q 'shadow' "$scratch/out"; then
    echo 'error: a yaml.py beside the pin checker or in cwd was imported' >&2
    exit 1
fi
grep -q 'every workflow matches' "$scratch/out" || {
    cat "$scratch/out" >&2
    exit 1
}
(cd "$repo" && env -u PYTHON make -f "$root/Makefile" workflow-pin) > "$scratch/out" 2>&1 || {
    cat "$scratch/out" >&2
    exit 1
}
if grep -q 'shadow' "$scratch/out"; then
    echo 'error: Makefile PYTHON probe imported yaml from the working directory' >&2
    exit 1
fi
grep -q 'every workflow matches' "$scratch/out" || {
    cat "$scratch/out" >&2
    exit 1
}
rm -rf "$repo/yaml.py" "$repo/yaml" "$repo/scripts"
# The ceremony reads the tagged commit, not the working tree: an uncommitted
# fix does not rescue a bad commit, and an uncommitted edit does not break a
# good one.
sed_in_place 's/timeout-minutes: 20/timeout-minutes: 21/' "$repo/.github/workflows/ci.yml"
pin verify-commit HEAD
git -C "$repo" add .github/workflows/ci.yml
git -C "$repo" commit -qm unreviewed
git -C "$repo" checkout -q HEAD~1 -- .github/workflows/ci.yml
refused 'differs from its reviewed digest' verify-commit HEAD
# Without PyYAML (e.g. -S without site-packages), the checker reports a single
# clean error line rather than an uncaught ModuleNotFoundError traceback.
if (cd "$repo" && "$py" -B -E -S "$root/scripts/release-workflow-pin.py" check) > "$scratch/out" 2>&1; then
    echo 'error: workflow pin check succeeded without site-packages' >&2
    exit 1
fi
[[ "$(cat "$scratch/out")" == "error: the workflow pin check needs PyYAML (install pyyaml or set PYTHON to a Python 3 interpreter with PyYAML)" ]] || {
    cat "$scratch/out" >&2
    exit 1
}
echo '[ok] read-only workflow boundary and mutation controls'
