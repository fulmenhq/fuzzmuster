<!-- SPDX-License-Identifier: MIT OR Apache-2.0 -->
<!-- Ported from github.com/3leaps/docpresser docs/security/README.md at 21e0cad. -->

# Release verification

This page states the fuzzmuster release trust model and its trust files.
The signing pin and fingerprint anchors are committed and change only
through review.

Each release is a GPG-signed annotated Git tag `vX.Y.Z`, plus binary
archives whose `SHA256SUMS` manifest carries a detached GPG signature
(`SHA256SUMS.asc`) from the same key.

Establish the expected GPG primary and exact signing subkey through an
independently trusted maintainer channel before accepting a downloaded public
key. A key distributed beside a signature is not independent authentication.

## Committed trust material

Created once by a maintainer and changed only through review (see Public
Pin Maintenance in [RELEASE_CHECKLIST.md](../../RELEASE_CHECKLIST.md)):

| File                                     | Holds                                                      |
| ---------------------------------------- | ---------------------------------------------------------- |
| `docs/security/release-signing-keys.asc` | Public pin: one primary and one signing subkey             |
| `keys/expected-fingerprints.txt`         | Primary fingerprint anchor, `gpg <fingerprint>`            |
| `keys/expected-fingerprints.ndjson`      | The same anchor as a Decernor fingerprint record           |
| `config/release/signing-subkey.txt`      | Fingerprint of the one permitted signing subkey            |
| `config/release/tagger-identity.txt`     | Tagger identity `Name <email>` every release tag uses      |
| `config/release/release-workflow.sha256` | Reviewed SHA-256 digest of every workflow and local action |

Tag verification extracts these from the verified tagged commit as inert
blobs, not from the current checkout.

## Release assets

From the release after 0.1.0, every GitHub release carries exactly these
assets. The 0.1.0 release carries the archives, `SHA256SUMS`,
`SHA256SUMS.asc`, the public key and the SBOM; its `SHA256SUMS` lists only
the archives.

| Asset                                        | What it is                                                          | Covered by                                          |
| -------------------------------------------- | ------------------------------------------------------------------- | --------------------------------------------------- |
| `fuzzmuster_X.Y.Z_<os>_<arch>.tar.gz`/`.zip` | One archive per release platform                                    | `SHA256SUMS`                                        |
| `fuzzmuster.cdx.json`                        | CycloneDX SBOM of the module's dependencies                         | `SHA256SUMS`                                        |
| `release-notes-vX.Y.Z.md`                    | Release notes, `docs/releases/vX.Y.Z.md` from the tagged commit     | `SHA256SUMS`                                        |
| `expected-fingerprints.txt`                  | Primary fingerprint anchor from the tagged commit                   | `SHA256SUMS`                                        |
| `expected-fingerprints.ndjson`               | The same anchor as a Decernor record                                | `SHA256SUMS`                                        |
| `fuzzmuster-release-signing-key.asc`         | The committed public pin, `docs/security/release-signing-keys.asc`  | `SHA256SUMS`; equal to the pin in the tagged commit |
| `SHA256SUMS`                                 | SHA-256 of every asset except itself and `SHA256SUMS.asc`           | `SHA256SUMS.asc`                                    |
| `SHA256SUMS.asc`                             | Detached GPG signature of `SHA256SUMS` by the pinned signing subkey | The pin and its fingerprint anchors                 |

The release workflow builds the archives and the SBOM without any signing
key (a local build from the detached tag is the fallback). The maintainer
checks them against the verified tag, adds the public material from the
tagged commit, regenerates `SHA256SUMS` over the whole set and signs it.
The anchors and key shipped with a release confirm what the tagged commit
holds; they do not replace an independently trusted fingerprint.

## Checks

The text and NDJSON anchors record the pinned primary under Decernor's
`openpgp-fingerprint-v1` scheme. Check the pin against both anchors with
Decernor 0.1.8 or newer:

```sh
make release-anchors-check
```

The check re-derives the primary fingerprint record from the pin with
`decernor fingerprint --class public --kind gpg --gpg-role primary` and
requires both anchor files to match it exactly.

Tag verification (`scripts/verify-pinned-tag.sh`, `make release-verify-tag`)
uses an isolated keyring and requires the exact signing subkey and the
committed tagger identity. It also requires every workflow and local action
in the tagged commit to match its digest in
`config/release/release-workflow.sha256` and to follow the reviewed workflow
rules (`scripts/release-workflow-pin.py`, `make workflow-pin`). GitHub Verified
with reason `valid` is an additional check
(`make release-verify-published-tag`).

To check downloaded archives, import the pin into an empty, isolated GnuPG
home, verify `SHA256SUMS.asc` against `SHA256SUMS`, confirm the signature
was made by the pinned signing subkey, then check each archive against
`SHA256SUMS`.
