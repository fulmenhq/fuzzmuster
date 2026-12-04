#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Controls for the post-tag ceremony on workflow-built artifacts: download
# from one exact run, staging the public material, SHA256SUMS, signing,
# verification, the draft, publication and the published re-check. gh is a
# stateful double (scripts/testdata/fake-gh-release.sh); the published-tag
# gate is a stub that honours the anchor inputs (its own suite covers the
# cryptography); signing uses a throwaway key (release-sign-manifest.sh has
# its own suite). The staged public material, the signature check and every
# checksum are real.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
scratch="$(cd "$(mktemp -d)" && pwd -P)"
cleanup() {
    local home
    for home in "$scratch/gpg" "$scratch/other-gpg"; do
        [[ -d "$home" ]] && gpgconf --homedir "$home" --kill all > /dev/null 2>&1 || true
    done
    rm -rf "$scratch"
}
trap cleanup EXIT
unset RELEASE_TAG GH_REPO FUZZMUSTER_RELEASE_RUN_ID FUZZMUSTER_RELEASE_RUN_ATTEMPT

keys() {
    local home="$1" primary
    mkdir -m 700 "$home"
    gpg --homedir "$home" --batch --pinentry-mode loopback --passphrase '' --quick-generate-key \
        'Release Fixture <release-fixture@example.invalid>' ed25519 cert 1d > /dev/null 2>&1
    primary="$(gpg --homedir "$home" --batch --with-colons --fingerprint --list-keys | awk -F: '$1=="fpr" {print $10;exit}')"
    gpg --homedir "$home" --batch --pinentry-mode loopback --passphrase '' --quick-add-key "$primary" ed25519 sign 1d > /dev/null 2>&1
    printf '%s %s\n' "$primary" "$(gpg --homedir "$home" --batch --with-colons --with-subkey-fingerprint --list-keys "$primary" |
        awk -F: '$1=="sub" {s=1;next} s && $1=="fpr" {print $10;exit}')"
}
read -r primary subkey < <(keys "$scratch/gpg")
read -r _ other_subkey < <(keys "$scratch/other-gpg")

# The fixture checkout: the ceremony scripts, a throwaway pin and its
# anchors, release notes and an annotated v1.2.3 tag.
repo="$scratch/repo"
mkdir -p "$repo/scripts" "$repo/docs/security" "$repo/docs/releases" "$repo/keys"
cp "$root/scripts/"{release-common.sh,release-gh.sh,release-fetch-ci-artifacts.sh,release-stage-public.sh,generate-checksums.sh} "$repo/scripts/"
cp "$root/scripts/release-stage-local-build.sh" "$repo/scripts/"
cp "$root/scripts/"{validate-release-assets.sh,verify-checksums.sh,verify-staged-public.sh,verify-signatures.sh} "$repo/scripts/"
cp "$root/scripts/"{sign-release-assets.sh,release-create-draft.sh,release-publish.sh,release-stage-published.sh} "$repo/scripts/"
cp "$root/scripts/"{verify-public-key.sh,pubkey-check.py} "$repo/scripts/"
cat > "$repo/scripts/release-verify-published-tag.sh" << 'SH'
#!/usr/bin/env bash
# Stub: the published tag is FIXTURE_OBJECT at FIXTURE_COMMIT unless MOVED=1.
# IGNORE_EXPECTED=1 makes it skip the anchor comparison, so a caller's own
# check is exercised.
set -euo pipefail
[[ "${MOVED:-0}" == 0 ]] || { echo 'error: remote tag object differs' >&2; exit 1; }
object="$FIXTURE_OBJECT"
commit="$FIXTURE_COMMIT"
[[ "${IGNORE_EXPECTED:-0}" == 1 ]] || {
[[ -z "${FUZZMUSTER_EXPECTED_TAG_OBJECT:-}" || "$FUZZMUSTER_EXPECTED_TAG_OBJECT" == "$object" ]] || { echo 'error: remote tag object differs from the recorded anchor' >&2; exit 1; }
[[ -z "${FUZZMUSTER_EXPECTED_COMMIT:-}" || "$FUZZMUSTER_EXPECTED_COMMIT" == "$commit" ]] || { echo 'error: tagged commit differs from the recorded anchor' >&2; exit 1; }
}
if [[ "${IGNORE_EXPECTED:-0}" == 1 ]]; then object=4444444444444444444444444444444444444444; fi
if [[ -n "${FUZZMUSTER_ANCHOR_OUT:-}" ]]; then
    printf 'tag=v1.2.3\nobject=%s\ncommit=%s\n' "$object" "$commit" > "$FUZZMUSTER_ANCHOR_OUT"
fi
SH
cat > "$repo/scripts/release-sign-manifest.sh" << 'SH'
#!/usr/bin/env bash
# Stub: sign with the throwaway subkey.
set -euo pipefail
[[ ! -e "$1/SHA256SUMS.asc" ]] || { echo 'error: SHA256SUMS.asc already exists' >&2; exit 1; }
gpg --homedir "$FIXTURE_SIGN_HOME" --batch --quiet --armor --local-user "$FIXTURE_SIGN_KEY!" \
    --detach-sign -o "$1/SHA256SUMS.asc" "$1/SHA256SUMS"
SH
chmod +x "$repo/scripts/"*.sh
gpg --homedir "$scratch/gpg" --batch --armor --export "$primary" > "$repo/docs/security/release-signing-keys.asc"
printf 'gpg %s\n' "$primary" > "$repo/keys/expected-fingerprints.txt"
printf '{"kind":"gpg","fingerprint":"%s"}\n' "$primary" > "$repo/keys/expected-fingerprints.ndjson"
printf '# fuzzmuster v1.2.3\n\nSynthetic notes.\n' > "$repo/docs/releases/v1.2.3.md"
printf '1.2.3\n' > "$repo/VERSION"
printf 'dist/\nsbom/\nbin/\n' > "$repo/.gitignore"
# Stands in for the real package, dependencies and toolchain-guard targets.
# LOCAL_GUARD_FAIL, LOCAL_TAMPER, LOCAL_DIRTY and LOCAL_NO_SBOM inject faults.
{
    printf 'V := 1.2.3\n'
    printf 'release-guard-go-toolchain:\n\t@test -z "$$LOCAL_GUARD_FAIL" || { echo "error: go is not the pinned toolchain" >&2; exit 1; }\n'
    printf 'package:\n\t@mkdir -p "$$PACKAGE_OUT_DIR"\n'
    printf '\t@for n in linux_amd64.tar.gz linux_arm64.tar.gz darwin_arm64.tar.gz windows_amd64.zip windows_arm64.zip; do printf "local %%s\\n" $$n > "$$PACKAGE_OUT_DIR/fuzzmuster_$(V)_$$n"; done\n'
    printf '\t@cd "$$PACKAGE_OUT_DIR" && shasum -a 256 fuzzmuster_* > SHA256SUMS\n'
    printf '\t@test -z "$$LOCAL_TAMPER" || printf x >> "$$PACKAGE_OUT_DIR/fuzzmuster_$(V)_linux_amd64.tar.gz"\n'
    printf '\t@test -z "$$LOCAL_DIRTY" || touch stray.txt\n'
    printf 'dependencies:\n\t@test -n "$$LOCAL_NO_SBOM" || { mkdir -p sbom && printf "{\\"bomFormat\\":\\"CycloneDX\\",\\"local\\":true}\\n" > sbom/fuzzmuster.cdx.json; }\n'
} > "$repo/Makefile"
git init -q -b main "$repo"
git -C "$repo" add -A
git -C "$repo" -c user.name=fixture -c user.email=fixture@example.invalid commit -qm fixture
git -C "$repo" -c user.name=fixture -c user.email=fixture@example.invalid -c tag.gpgsign=false tag -a -m 'Release 1.2.3' v1.2.3
FIXTURE_COMMIT="$(git -C "$repo" rev-parse HEAD)"
FIXTURE_OBJECT=1111111111111111111111111111111111111111

# The workflow artifacts of the run.
art="$scratch/artifacts"
mkdir -p "$art/release-packages" "$art/sbom" "$art/release-identity"
for name in fuzzmuster_1.2.3_linux_amd64.tar.gz fuzzmuster_1.2.3_linux_arm64.tar.gz fuzzmuster_1.2.3_darwin_arm64.tar.gz \
    fuzzmuster_1.2.3_windows_amd64.zip fuzzmuster_1.2.3_windows_arm64.zip; do
    printf 'archive %s\n' "$name" > "$art/release-packages/$name"
done
(cd "$art/release-packages" && shasum -a 256 fuzzmuster_* > SHA256SUMS)
printf '{"bomFormat":"CycloneDX"}\n' > "$art/sbom/fuzzmuster.cdx.json"
printf '{"tag":"v1.2.3","object":"%s","commit":"%s"}\n' "$FIXTURE_OBJECT" "$FIXTURE_COMMIT" > "$art/release-identity/release-identity.json"
cp -R "$art" "$scratch/artifacts.good"

mkdir -p "$scratch/bin" "$scratch/state"
ln -s "$root/scripts/testdata/fake-gh-release.sh" "$scratch/bin/gh"
printf 'tag=v1.2.3\nobject=%s\ncommit=%s\n' "$FIXTURE_OBJECT" "$FIXTURE_COMMIT" > "$scratch/ceremony.anchor"
export PATH="$scratch/bin:$PATH" FIXTURE_CALLS="$scratch/calls" FIXTURE_STATE="$scratch/state" \
    FIXTURE_ARTIFACTS="$art" FIXTURE_COMMIT FIXTURE_OBJECT FUZZMUSTER_RELEASE_TAG=v1.2.3 \
    FUZZMUSTER_RELEASE_ANCHOR_FILE="$scratch/ceremony.anchor" FIXTURE_SIGN_HOME="$scratch/gpg" FIXTURE_SIGN_KEY="$subkey"
cd "$repo"
dist="$repo/dist/release"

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
reset_artifacts() {
    rm -rf "$art"
    cp -R "$scratch/artifacts.good" "$art"
}
fetch_into() {
    rm -rf "$1" "$1.anchor"
    ./scripts/release-fetch-ci-artifacts.sh v1.2.3 "$1"
}
bad="$scratch/bad"

# Local build: the fallback for the download, bound the same way, rejoining
# the same staging, signing and verification steps.
local_dir="$repo/dist/local"
local_into() {
    rm -rf "$local_dir" "$local_dir.anchor"
    ./scripts/release-stage-local-build.sh v1.2.3 "$local_dir"
}
refuse 'a local build without a recorded anchor' 'recorded ceremony anchor' env -u FUZZMUSTER_RELEASE_ANCHOR_FILE ./scripts/release-stage-local-build.sh v1.2.3 "$local_dir"
printf 'tag=v1.2.3\nobject=%s\ncommit=%s\n' 5555555555555555555555555555555555555555 "$FIXTURE_COMMIT" > "$scratch/differs.anchor"
refuse 'a local build for another recorded object' 'differs from the recorded anchor' env FUZZMUSTER_RELEASE_ANCHOR_FILE="$scratch/differs.anchor" bash -c "$(declare -f local_into); local_dir=$local_dir; local_into"
refuse 'a local build of a replaced tag' 'remote tag object differs' env MOVED=1 bash -c "$(declare -f local_into); local_dir=$local_dir; local_into"
refuse 'a local build whose gate ignores the anchor' 'verified tag differs from the recorded ceremony anchor' env IGNORE_EXPECTED=1 bash -c "$(declare -f local_into); local_dir=$local_dir; local_into"
refuse 'a local build with another Go toolchain' 'pinned toolchain' env LOCAL_GUARD_FAIL=1 bash -c "$(declare -f local_into); local_dir=$local_dir; local_into"
printf 'edit\n' >> "$repo/VERSION"
refuse 'a local build from a dirty tree' 'working tree must be clean' local_into
git -C "$repo" checkout -q -- VERSION
git -C "$repo" -c user.name=fixture -c user.email=fixture@example.invalid commit -q --allow-empty -m later
refuse 'a local build away from the anchored commit' 'HEAD is not the anchored commit' local_into
git -C "$repo" reset -q --hard "$FIXTURE_COMMIT"
refuse 'a local build that changes the tree' 'the build changed the working tree' env LOCAL_DIRTY=1 bash -c "$(declare -f local_into); local_dir=$local_dir; local_into"
rm -f "$repo/stray.txt"
refuse 'local archives that differ from their SHA256SUMS' 'local packages do not match their SHA256SUMS' env LOCAL_TAMPER=1 bash -c "$(declare -f local_into); local_dir=$local_dir; local_into"
mkdir -p "$repo/sbom"
printf 'stale\n' > "$repo/sbom/fuzzmuster.cdx.json"
refuse 'a local build that leaves only a stale SBOM' 'the build produced no sbom/fuzzmuster.cdx.json' env LOCAL_NO_SBOM=1 bash -c "$(declare -f local_into); local_dir=$local_dir; local_into"
mkdir -p "$local_dir"
printf 'stale\n' > "$local_dir/stale"
refuse 'a local build into a non-empty destination' 'destination must be empty' ./scripts/release-stage-local-build.sh v1.2.3 "$local_dir"
pass 'a local build stages the archives and SBOM of the anchored commit' local_into
[[ ! -e "$local_dir/SHA256SUMS" ]] || {
    echo "error: the local package SHA256SUMS was staged" >&2
    exit 1
}
grep -q '"local":true' "$local_dir/fuzzmuster.cdx.json"
[[ "$(sed -n 1,3p "$local_dir.anchor")" == "$(printf 'tag=v1.2.3\nobject=%s\ncommit=%s' "$FIXTURE_OBJECT" "$FIXTURE_COMMIT")" ]]
grep -qx 'run=local' "$local_dir.anchor" && grep -qx 'attempt=local' "$local_dir.anchor"
pass 'the local anchor is accepted by the later steps' bash -c 'source scripts/release-common.sh && require_published_anchor "$1"' _ "$local_dir"
refuse 'a second local build over the staged set' 'already exists' ./scripts/release-stage-local-build.sh v1.2.3 "$local_dir"
pass 'the local set takes the public material' ./scripts/release-stage-public.sh "$local_dir"
pass 'the local set takes SHA256SUMS' ./scripts/generate-checksums.sh "$local_dir"
pass 'the local set is signed' ./scripts/sign-release-assets.sh "$local_dir"
pass 'the signed local set verifies' bash -c './scripts/validate-release-assets.sh "$1" signed && ./scripts/verify-checksums.sh "$1" && ./scripts/verify-staged-public.sh "$1" && ./scripts/verify-signatures.sh "$1"' _ "$local_dir"
rm -rf "$local_dir" "$local_dir.anchor" "$repo/sbom"

# Download: exact run, attempt, identity and workflow checksums.
refuse 'download without a recorded anchor' 'recorded ceremony anchor' env -u FUZZMUSTER_RELEASE_ANCHOR_FILE ./scripts/release-fetch-ci-artifacts.sh v1.2.3 "$bad"
printf 'tag=v1.2.3\nobject=%s\ncommit=%s\n' 5555555555555555555555555555555555555555 "$FIXTURE_COMMIT" > "$scratch/other.anchor"
refuse 'download for another recorded object' 'differs from the recorded anchor' env FUZZMUSTER_RELEASE_ANCHOR_FILE="$scratch/other.anchor" bash -c "$(declare -f fetch_into); fetch_into $bad"
printf 'tag=v1.2.3\nobject=%s\ncommit=%s\nextra=1\n' "$FIXTURE_OBJECT" "$FIXTURE_COMMIT" > "$scratch/other.anchor"
refuse 'a malformed recorded anchor' 'malformed ceremony anchor' env FUZZMUSTER_RELEASE_ANCHOR_FILE="$scratch/other.anchor" bash -c "$(declare -f fetch_into); fetch_into $bad"
cp "$scratch/ceremony.anchor" "$repo/inside.anchor"
refuse 'a recorded anchor inside the checkout' 'outside the checkout' env FUZZMUSTER_RELEASE_ANCHOR_FILE="$repo/inside.anchor" bash -c "$(declare -f fetch_into); fetch_into $bad"
rm "$repo/inside.anchor"
refuse 'a replaced tag' 'remote tag object differs' env MOVED=1 bash -c "$(declare -f fetch_into); fetch_into $bad"
refuse 'two successful runs, none selected' 'select an exact successful run' env FIXTURE_RUNS='[7,8]' bash -c "$(declare -f fetch_into); fetch_into $bad"
refuse 'a selected run that is not successful' 'selected run is not successful' env FUZZMUSTER_RELEASE_RUN_ID=9 bash -c "$(declare -f fetch_into); fetch_into $bad"
refuse 'a stale requested attempt' 'not the current downloadable attempt' env FUZZMUSTER_RELEASE_RUN_ATTEMPT=1 bash -c "$(declare -f fetch_into); fetch_into $bad"
refuse 'an attempt that changes during download' 'run attempt changed' env FIXTURE_ATTEMPT_AFTER=3 bash -c "$(declare -f fetch_into); fetch_into $bad"
printf '{"tag":"v1.2.3","object":"%s","commit":"%s"}\n' 3333333333333333333333333333333333333333 "$FIXTURE_COMMIT" > "$art/release-identity/release-identity.json"
refuse 'an artifact identity for another object' 'artifact tag object or commit mismatch' fetch_into "$bad"
reset_artifacts
printf '{"tag":"v1.2.3","object":"%s","commit":"%s","extra":"x"}\n' "$FIXTURE_OBJECT" "$FIXTURE_COMMIT" > "$art/release-identity/release-identity.json"
refuse 'an artifact identity with an extra field' 'artifact tag object or commit mismatch' fetch_into "$bad"
reset_artifacts
rm "$art/release-packages/fuzzmuster_1.2.3_windows_arm64.zip"
refuse 'a missing archive' 'do not match the workflow SHA256SUMS' fetch_into "$bad"
reset_artifacts
printf 'tampered\n' >> "$art/release-packages/fuzzmuster_1.2.3_linux_amd64.tar.gz"
refuse 'an archive that differs from the workflow checksums' 'do not match the workflow SHA256SUMS' fetch_into "$bad"
reset_artifacts
printf 'extra\n' > "$art/release-packages/extra.txt"
refuse 'an extra file in the packages' 'do not match the workflow SHA256SUMS' fetch_into "$bad"
reset_artifacts
printf 'extra\n' > "$art/sbom/extra.json"
refuse 'an extra file in the SBOM artifact' 'unexpected entries in the SBOM artifact' fetch_into "$bad"
reset_artifacts
mkdir -p "$bad"
printf 'stale\n' > "$bad/stale"
refuse 'a non-empty destination' 'destination must be empty' ./scripts/release-fetch-ci-artifacts.sh v1.2.3 "$bad"
rm -rf "$bad"
pass 'a selected successful run among several' env FIXTURE_RUNS='[7,8]' FUZZMUSTER_RELEASE_RUN_ID=8 bash -c "$(declare -f fetch_into); fetch_into $bad"
pass 'download stages the archives and SBOM of the exact run' fetch_into "$dist"
[[ ! -e "$dist/SHA256SUMS" ]] || {
    echo "error: the workflow's SHA256SUMS was staged" >&2
    exit 1
}
grep -qx 'run=7' "$dist.anchor" && grep -qx 'attempt=2' "$dist.anchor"
pass 'base inventory' ./scripts/validate-release-assets.sh "$dist" base

# Public material, checksums and the signature.
pass 'stage the public key, anchors and notes from the tagged commit' ./scripts/release-stage-public.sh "$dist"
refuse 'staging the public material twice' 'inventory mismatch' ./scripts/release-stage-public.sh "$dist"
pass 'staged public material matches the commit' ./scripts/verify-staged-public.sh "$dist"
cp "$dist/release-notes-v1.2.3.md" "$scratch/notes"
printf 'edited\n' >> "$dist/release-notes-v1.2.3.md"
refuse 'edited staged notes' 'differs from the verified commit' ./scripts/verify-staged-public.sh "$dist"
cp "$scratch/notes" "$dist/release-notes-v1.2.3.md"
refuse 'signing before checksums' 'inventory mismatch' ./scripts/sign-release-assets.sh "$dist"
pass 'SHA256SUMS over the whole signable set' ./scripts/generate-checksums.sh "$dist"
[[ "$(wc -l < "$dist/SHA256SUMS" | tr -d ' ')" == 10 ]]
refuse 'writing SHA256SUMS twice' 'inventory mismatch' ./scripts/generate-checksums.sh "$dist"
cp "$dist/fuzzmuster_1.2.3_darwin_arm64.tar.gz" "$scratch/archive"
printf 'x' >> "$dist/fuzzmuster_1.2.3_darwin_arm64.tar.gz"
refuse 'an archive changed after SHA256SUMS' 'checksum mismatch' ./scripts/verify-checksums.sh "$dist"
cp "$scratch/archive" "$dist/fuzzmuster_1.2.3_darwin_arm64.tar.gz"
pass 'sign SHA256SUMS' ./scripts/sign-release-assets.sh "$dist"
pass 'signed inventory' ./scripts/validate-release-assets.sh "$dist" signed
pass 'the signature is by the anchored signing subkey' ./scripts/verify-signatures.sh "$dist"
cp "$dist/SHA256SUMS.asc" "$scratch/asc"
gpg --homedir "$scratch/other-gpg" --batch --quiet --yes --armor --local-user "$other_subkey!" \
    --detach-sign -o "$dist/SHA256SUMS.asc" "$dist/SHA256SUMS"
refuse 'a signature by another key' 'not by the signing subkey' ./scripts/verify-signatures.sh "$dist"
cp "$scratch/asc" "$dist/SHA256SUMS.asc"
cp "$dist/SHA256SUMS" "$scratch/sums"
printf '%s  extra\n' "$(printf '0%.0s' $(seq 64))" >> "$dist/SHA256SUMS"
refuse 'SHA256SUMS changed after signing' 'not by the signing subkey' ./scripts/verify-signatures.sh "$dist"
cp "$scratch/sums" "$dist/SHA256SUMS"

# Draft and publication.
refuse 'release absence unknown' 'release absence unknown' env FIXTURE_VIEW_ERROR='HTTP 403: Forbidden' ./scripts/release-create-draft.sh v1.2.3 "$dist"
refuse 'GH_REPO set' 'GH_REPO must be unset' env GH_REPO=other/repo ./scripts/release-create-draft.sh v1.2.3 "$dist"
refuse 'a draft for a replaced tag' 'remote tag object differs' env MOVED=1 ./scripts/release-create-draft.sh v1.2.3 "$dist"
[[ ! -e "$scratch/state/release" ]]
pass 'create the draft from the signed set' ./scripts/release-create-draft.sh v1.2.3 "$dist"
grep -qE "^release create v1\\.2\\.3 --repo fulmenhq/fuzzmuster --verify-tag --draft --target $FIXTURE_COMMIT " "$scratch/calls" || {
    echo 'error: draft not created against the anchored commit with --verify-tag' >&2
    exit 1
}
refuse 'a second draft' 'already exists' ./scripts/release-create-draft.sh v1.2.3 "$dist"
cp "$scratch/state/release/assets/fuzzmuster.cdx.json" "$scratch/sbom"
printf 'swapped\n' > "$scratch/state/release/assets/fuzzmuster.cdx.json"
refuse 'publishing a draft whose bytes differ' 'remote draft asset bytes differ' ./scripts/release-publish.sh "$dist"
cp "$scratch/sbom" "$scratch/state/release/assets/fuzzmuster.cdx.json"
[[ "$(jq -r .draft "$scratch/state/release/meta.json")" == true ]]
cp -R "$scratch/state" "$scratch/state-mutable"
refuse 'a published release that is not immutable' 'must be published and immutable' \
    env FIXTURE_STATE="$scratch/state-mutable" FIXTURE_IMMUTABLE=false ./scripts/release-publish.sh "$dist"
pass 'publish the byte-verified draft' ./scripts/release-publish.sh "$dist"
[[ "$(jq -r '.draft, .immutable' "$scratch/state/release/meta.json" | tr '\n' ' ')" == 'false true ' ]]
refuse 'publishing twice' 'draft state mismatch' ./scripts/release-publish.sh "$dist"

# The published release, re-downloaded and verified.
published="$repo/dist/published"
refuse 'a published re-check over an existing directory' 'already exists' ./scripts/release-stage-published.sh v1.2.3 "$dist"
refuse 'a published re-check without a recorded anchor' 'recorded ceremony anchor' env -u FUZZMUSTER_RELEASE_ANCHOR_FILE ./scripts/release-stage-published.sh v1.2.3 "$published"
refuse 'a published re-check whose live tag differs from the anchor' 'differs from the recorded anchor' env FUZZMUSTER_RELEASE_ANCHOR_FILE="$scratch/differs.anchor" ./scripts/release-stage-published.sh v1.2.3 "$published"
refuse 'a published re-check of a replaced tag' 'remote tag object differs' env MOVED=1 ./scripts/release-stage-published.sh v1.2.3 "$published"
refuse 'a published re-check whose gate ignores the anchor' 'live tag differs from the recorded ceremony anchor' env IGNORE_EXPECTED=1 ./scripts/release-stage-published.sh v1.2.3 "$published"
[[ ! -e "$published" && ! -e "$published.anchor" ]]
pass 'stage and verify the published release' ./scripts/release-stage-published.sh v1.2.3 "$published"
grep -qx "commit=$FIXTURE_COMMIT" "$published.anchor"
cmp -s "$published/SHA256SUMS" "$dist/SHA256SUMS"
rm -rf "$published" "$published.anchor"
printf 'extra\n' > "$scratch/state/release/assets/extra.txt"
refuse 'a published release with an extra asset' 'asset inventory mismatch' ./scripts/release-stage-published.sh v1.2.3 "$published"
rm "$scratch/state/release/assets/extra.txt"
printf 'x' >> "$scratch/state/release/assets/fuzzmuster_1.2.3_linux_arm64.tar.gz"
refuse 'a published archive that changed' 'checksum mismatch' ./scripts/release-stage-published.sh v1.2.3 "$published"
[[ ! -e "$published" ]]
echo '[ok] release ceremony controls passed'
