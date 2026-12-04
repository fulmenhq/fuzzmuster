#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Controls for release-sign-manifest.sh on a fixture checkout with a
# throwaway committed pin: it signs SHA256SUMS with the committed signing
# subkey and verifies the result against the pin alone, and it refuses a
# missing manifest, an existing signature, another subkey, another primary,
# an anchor that does not match the pin, and a GPG home inside the checkout,
# leaving no signature behind.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
bin="${FUZZMUSTER_DECERNOR_BIN:-$(command -v decernor || true)}"
[[ -n "$bin" && -x "$bin" && "$bin" == /* ]] || {
    echo 'error: FUZZMUSTER_DECERNOR_BIN required (absolute path to decernor >= 0.1.8)' >&2
    exit 1
}
export FUZZMUSTER_DECERNOR_BIN="$bin"
scratch="$(cd "$(mktemp -d)" && pwd -P)"
cleanup() {
    local home
    for home in "$scratch/gpg" "$scratch/repo/gpg-inside"; do
        [[ -d "$home" ]] && gpgconf --homedir "$home" --kill all > /dev/null 2>&1 || true
    done
    rm -rf "$scratch"
}
trap cleanup EXIT
unset RELEASE_TAG GNUPGHOME

home="$scratch/gpg"
mkdir -m 700 "$home"
gen() {
    gpg --homedir "$home" --batch --pinentry-mode loopback --passphrase '' --quick-generate-key "$1" ed25519 cert 1d > /dev/null 2>&1
    gpg --homedir "$home" --batch --with-colons --fingerprint --list-keys "$1" | awk -F: '$1=="fpr" {print $10;exit}'
}
add_sub() {
    gpg --homedir "$home" --batch --pinentry-mode loopback --passphrase '' --quick-add-key "$1" ed25519 sign 1d > /dev/null 2>&1
    gpg --homedir "$home" --batch --with-colons --with-subkey-fingerprint --list-keys "$1" |
        awk -F: '$1=="sub" {s=1;next} s && $1=="fpr" {f=$10} END {print f}'
}
primary="$(gen 'Release Fixture <release-fixture@example.invalid>')"
subkey="$(add_sub "$primary")"
second_subkey="$(add_sub "$primary")"
other="$(gen 'Other Fixture <other-fixture@example.invalid>')"
other_subkey="$(add_sub "$other")"

repo="$scratch/repo"
mkdir -p "$repo/scripts" "$repo/config/release" "$repo/docs/security" "$repo/keys"
cp "$root/scripts/"{release-sign-manifest.sh,release-tag-common.sh,release-decernor.sh,release-gh.sh} "$repo/scripts/"
cp "$root/scripts/release-verify-committed-anchors.sh" "$repo/scripts/"
gpg --homedir "$home" --batch --armor --export "$primary" > "$repo/docs/security/release-signing-keys.asc"
"$bin" fingerprint "$repo/docs/security/release-signing-keys.asc" --class public --kind gpg \
    --format ndjson --path-mode none --gpg-role primary > "$repo/keys/expected-fingerprints.ndjson"
printf 'gpg %s\n' "$primary" > "$repo/keys/expected-fingerprints.txt"
printf '%s\n' "$subkey" > "$repo/config/release/signing-subkey.txt"
printf '%s\n' 'Release Fixture <release-fixture@example.invalid>' > "$repo/config/release/tagger-identity.txt"
git init -q -b main "$repo"
git -C "$repo" add -A
git -C "$repo" -c user.name=fixture -c user.email=fixture@example.invalid commit -qm fixture

export FUZZMUSTER_GPG_HOMEDIR="$home" FUZZMUSTER_PGP_KEY_ID="$subkey!" FUZZMUSTER_GPG_SIGNING_FINGERPRINT="$primary"
dir="$scratch/out-dir"
mkdir "$dir"
printf '%064d  fuzzmuster_1.2.3_linux_amd64.tar.gz\n' 0 > "$dir/SHA256SUMS"
out="$scratch/out"
signer=("$repo/scripts/release-sign-manifest.sh" "$dir")
sign() { "${signer[@]}"; }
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
    [[ ! -e "$dir/SHA256SUMS.asc" || "$label" == 'an existing signature' ]] || {
        echo "error: $label left a signature behind" >&2
        exit 1
    }
    echo "[ok] refused: $label"
}

refuse 'another signing subkey of the pinned primary' 'differs from committed selector' env FUZZMUSTER_PGP_KEY_ID="$second_subkey!" "${signer[@]}"
refuse 'a subkey of another primary' 'differs from committed' env FUZZMUSTER_PGP_KEY_ID="$other_subkey!" FUZZMUSTER_GPG_SIGNING_FINGERPRINT="$other" "${signer[@]}"
refuse 'an approved primary that is not the anchor' 'differs from committed anchor' env FUZZMUSTER_GPG_SIGNING_FINGERPRINT="$other" "${signer[@]}"
mkdir -m 700 "$repo/gpg-inside"
refuse 'a GPG home inside the checkout' 'GPG home' env FUZZMUSTER_GPG_HOMEDIR="$repo/gpg-inside" "${signer[@]}"
mv "$dir/SHA256SUMS" "$scratch/sums"
refuse 'a missing SHA256SUMS' 'SHA256SUMS is missing' sign
mv "$scratch/sums" "$dir/SHA256SUMS"

sign > "$out" 2>&1 || {
    cat "$out" >&2
    echo 'error: signing with the committed subkey failed' >&2
    exit 1
}
status="$(GNUPGHOME="$scratch/verify" bash -c 'mkdir -m 700 "$GNUPGHOME" && gpg --batch --quiet --import "$1" 2>/dev/null && gpg --batch --status-fd 1 --verify "$2/SHA256SUMS.asc" "$2/SHA256SUMS" 2>/dev/null; gpgconf --kill all' _ "$repo/docs/security/release-signing-keys.asc" "$dir")"
[[ "$(awk '$2=="VALIDSIG" {print $3, $NF}' <<< "$status")" == "$subkey $primary" ]] || {
    echo 'error: SHA256SUMS.asc is not by the committed subkey of the pinned primary' >&2
    exit 1
}
echo '[ok] signs with the committed subkey and verifies against the pin alone'
refuse 'an existing signature' 'already exists' sign

# An anchor that does not match the committed pin stops signing.
rm "$dir/SHA256SUMS.asc"
printf 'gpg %s\n' "$other" > "$repo/keys/expected-fingerprints.txt"
refuse 'anchors that do not match the pin' 'anchor' env FUZZMUSTER_GPG_SIGNING_FINGERPRINT="$other" "${signer[@]}"
echo '[ok] release-sign-manifest controls passed'
