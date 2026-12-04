#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Ported from github.com/3leaps/canonprims scripts/verify-signatures.sh at defcc88.
# SHA256SUMS.asc must be exactly one valid OpenPGP signature, made by the one
# signing subkey of the anchored primary in the staged public key. The staged
# key and anchors are bound to the tagged commit by verify-staged-public.sh.
# Usage: verify-signatures.sh [DIR]
set -euo pipefail
dir="${1:-dist/release}"
die() {
    echo "error: $*" >&2
    exit 1
}
[[ -d "$dir" ]] || die "directory $dir does not exist"
for file in SHA256SUMS SHA256SUMS.asc fuzzmuster-release-signing-key.asc expected-fingerprints.txt; do
    [[ -f "$dir/$file" && -s "$dir/$file" && ! -L "$dir/$file" ]] || die "required $file missing"
done
GNUPGHOME="$(mktemp -d)"
export GNUPGHOME
trap 'gpgconf --homedir "$GNUPGHOME" --kill all > /dev/null 2>&1 || true; rm -rf "$GNUPGHOME"' EXIT
chmod 700 "$GNUPGHOME"
gpg --batch --quiet --import "$dir/fuzzmuster-release-signing-key.asc" 2> /dev/null || die 'staged public key does not import'
primary="$(awk '$1=="gpg" {print $2}' "$dir/expected-fingerprints.txt")"
listing="$(gpg --batch --with-colons --with-subkey-fingerprint --list-keys 2> /dev/null)"
pub_count="$(awk -F: '$1=="pub"' <<< "$listing" | wc -l | tr -d ' ')"
first_fpr="$(awk -F: '$1=="fpr" {print $10; exit}' <<< "$listing")"
[[ "$pub_count" == 1 && "$first_fpr" == "$primary" ]] ||
    die 'staged public key is not exactly the anchored primary'
subkey="$(awk -F: '$1=="sub" && $12 ~ /s/ {s=1; next} s && $1=="fpr" {print $10; s=0}' <<< "$listing")"
[[ "$primary" =~ ^[0-9A-F]{40}$ && "$subkey" =~ ^[0-9A-F]{40}$ ]] ||
    die 'staged public key does not hold exactly one signing subkey of the anchored primary'
gpg --batch --status-fd 1 --verify "$dir/SHA256SUMS.asc" "$dir/SHA256SUMS" 2> /dev/null |
    awk -v primary="$primary" -v subkey="$subkey" '
        $1=="[GNUPG:]" && $2=="VALIDSIG" {valid++; signer=$3; signer_primary=$NF}
        $1=="[GNUPG:]" && $2=="GOODSIG" {good++}
        $1=="[GNUPG:]" && $2 ~ /^(EXPKEYSIG|EXPSIG|REVKEYSIG|KEYREVOKED|BADSIG|ERRSIG)$/ {bad++}
        END {exit !(valid == 1 && good == 1 && !bad && signer == subkey && signer_primary == primary)}' ||
    die 'SHA256SUMS.asc is invalid or not by the signing subkey of the anchored primary'
echo "[ok] SHA256SUMS.asc verified (signing subkey $subkey)"
