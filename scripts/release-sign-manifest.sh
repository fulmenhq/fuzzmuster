#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Sign DIR/SHA256SUMS as DIR/SHA256SUMS.asc with the committed signing subkey,
# then verify the signature in a fresh keyring holding only the committed pin:
# exactly one valid signature, by that subkey of the pinned primary. Shared by
# make package-sign (local build) and make release-sign (workflow build).
# Fails closed; never overwrites a signature.
# Usage: release-sign-manifest.sh DIR
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
dir="${1:?usage: release-sign-manifest.sh DIR}"
[[ -d "$dir" && ! -L "$dir" ]] || {
    echo "error: $dir is not a directory" >&2
    exit 1
}
dir="$(cd "$dir" && pwd -P)"
[[ -f "$dir/SHA256SUMS" && -s "$dir/SHA256SUMS" && ! -L "$dir/SHA256SUMS" ]] || {
    echo "error: $dir/SHA256SUMS is missing" >&2
    exit 1
}
[[ ! -e "$dir/SHA256SUMS.asc" && ! -L "$dir/SHA256SUMS.asc" ]] || {
    echo "error: $dir/SHA256SUMS.asc already exists" >&2
    exit 1
}
command -v gpg > /dev/null 2>&1 || {
    echo "error: signing requires gpg" >&2
    exit 1
}
# shellcheck source=scripts/release-tag-common.sh
source "$root/scripts/release-tag-common.sh"
trap 'tag_cleanup_homes' EXIT
tag_key_selector || exit 1
tag_prepare_signing_home || exit 1
gpg --batch --armor --local-user "${FUZZMUSTER_PGP_KEY_ID}" \
    --detach-sign -o "$dir/SHA256SUMS.asc" "$dir/SHA256SUMS" || {
    rm -f "$dir/SHA256SUMS.asc"
    echo "error: signing SHA256SUMS failed" >&2
    exit 1
}
refuse() {
    rm -f "$dir/SHA256SUMS.asc"
    echo "error: $*" >&2
    exit 1
}
# Verify against the committed pin only, in a fresh keyring.
tag_fresh_verify_gnupg_home || refuse 'no fresh verification keyring'
gpg --homedir "$TAG_VERIFY_GNUPGHOME" --batch --quiet --import \
    "$root/docs/security/release-signing-keys.asc" 2> /dev/null || refuse 'committed public pin failed to import'
status="$(gpg --homedir "$TAG_VERIFY_GNUPGHOME" --batch --status-fd 1 \
    --verify "$dir/SHA256SUMS.asc" "$dir/SHA256SUMS" 2> /dev/null)" ||
    refuse 'SHA256SUMS.asc does not verify against the committed pin'
[[ "$(grep -c '^\[GNUPG:\] VALIDSIG ' <<< "$status")" == 1 ]] ||
    refuse 'SHA256SUMS.asc must carry exactly one valid signature'
signer="$(awk '$2=="VALIDSIG" {print $3}' <<< "$status")"
primary="$(awk '$2=="VALIDSIG" {print $12}' <<< "$status")"
[[ "$signer" == "${FUZZMUSTER_PGP_KEY_ID%!}" && "$primary" == "$FUZZMUSTER_GPG_SIGNING_FINGERPRINT" ]] ||
    refuse 'SHA256SUMS.asc is not signed by the committed signing subkey of the pinned key'
tag_discard_verify_home
echo "[ok] signed and verified SHA256SUMS -> SHA256SUMS.asc"
