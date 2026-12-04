<!-- SPDX-License-Identifier: MIT OR Apache-2.0 -->
<!-- Ported from github.com/3leaps/docpresser RELEASE_CHECKLIST.md at 21e0cad. -->

# Release Checklist

How a maintainer cuts a fuzzmuster release. The release signing pin and
its fingerprint anchors are committed (see
[docs/security/README.md](docs/security/README.md)); they change only through
review, as described under [Public Pin Maintenance](#public-pin-maintenance).

A release is a signed annotated Git tag `vX.Y.Z` on the merged `main`
commit, plus binary archives for every release platform, a `SHA256SUMS`
manifest with a detached GPG signature, and a CycloneDX SBOM, attached to a
GitHub release by the maintainer.

## Pre-Release

### Version Planning

- [ ] All planned changes merged to `main` and tested
- [ ] Breaking changes documented
- [ ] Version number decided (semantic versioning: MAJOR.MINOR.PATCH)

### Code Quality

- [ ] Linux gate passing: `make check`
- [ ] Pre-push gate passing: `make prepush`
- [ ] Release tooling suites passing (throwaway keys only; needs gpg, git,
      python3, jq, GNU Make and Decernor on `PATH` or in
      `FUZZMUSTER_DECERNOR_BIN`; the surface-scan suite also needs
      limensafe and is skipped without it): `make release-tooling-test`
- [ ] Committed public pin agrees with both fingerprint anchors:
      `make release-anchors-check`
- [ ] Public-surface scan with the catalog passing for the release pull
      request: `make pr-final` (needs `LIMENSAFE_CATALOG_PATH` and
      `FUZZMUSTER_SURFACE_PR_TEXT`)
- [ ] Sensitive local data reviewed against the
      [Sensitive Local Data Policy](https://github.com/3leaps/oss-policies/blob/dee9d320f5b7045a44c92b200cc1c92ca83ae843/SENSITIVE-LOCAL-DATA.md);
      none is stored inside the repository tree relying only on `.gitignore`.

### Documentation

- [ ] `README.md` reviewed and updated
- [ ] CLI help text accurate
- [ ] `CHANGELOG.md` has a dated `## [X.Y.Z] - YYYY-MM-DD` section with the
      release entries
- [ ] Release notes written at `docs/releases/vX.Y.Z.md`, and
      `RELEASE_NOTES.md` updated

### Dependencies

- [ ] `go.mod` dependencies reviewed; no local `replace` directives
- [ ] `go mod tidy` leaves no diff
- [ ] Every compiled-in module listed: `make deps-check`
- [ ] Dependency licences pass: `make license-audit`
- [ ] No known vulnerabilities in dependencies

## Release Preparation

### Version Updates

- [ ] Set the version in `VERSION` and the app identity:
      `make version-set V=X.Y.Z`
- [ ] Sync the changelog compare links: `make sync-changelog-links`. For the
      first release, write the footer by hand instead:
      `[Unreleased]: https://github.com/fulmenhq/fuzzmuster/compare/vX.Y.Z...HEAD`
      and `[X.Y.Z]: https://github.com/fulmenhq/fuzzmuster/releases/tag/vX.Y.Z`.
- [ ] Changelog matches `VERSION`: `make release-guard-release-surfaces`
- [ ] Version sanity check:
      `FUZZMUSTER_RELEASE_TAG=vX.Y.Z make release-guard-tag-version`

### Git Hygiene

- [ ] Release preparation merged to `main`; local checkout is on `main`,
      fast-forwarded to `origin/main`: `make release-sync-main`
- [ ] `git status` clean
- [ ] Every commit carries the attribution trailers

## Release Execution

### Signing Inputs

The tag is signed with the pinned signing subkey by the committed tagger
identity. Public trust material is committed:
`config/release/tagger-identity.txt`, `config/release/signing-subkey.txt`,
`docs/security/release-signing-keys.asc`, and
`keys/expected-fingerprints.{txt,ndjson}`. See
[docs/security/README.md](docs/security/README.md).

Set in the shell, never in the repository:

| Variable                             | Purpose                                                                                  |
| ------------------------------------ | ---------------------------------------------------------------------------------------- |
| `FUZZMUSTER_RELEASE_TAG`             | Release tag `vX.Y.Z`; must match `VERSION`                                               |
| `FUZZMUSTER_DECERNOR_BIN`            | Absolute path to `decernor` 0.1.8 or newer                                               |
| `FUZZMUSTER_TAG_MESSAGE_DIR`         | Absolute directory outside the repository whose last component is the tag                |
| `FUZZMUSTER_TAGGER_NAME`             | Tagger name; must match `config/release/tagger-identity.txt`                             |
| `FUZZMUSTER_TAGGER_EMAIL`            | Tagger email; must match `config/release/tagger-identity.txt`                            |
| `FUZZMUSTER_GPG_SIGNING_FINGERPRINT` | Approved primary fingerprint (40 uppercase hex)                                          |
| `FUZZMUSTER_PGP_KEY_ID`              | Signing subkey selector `<subkey>!` matching `config/release/signing-subkey.txt`         |
| `FUZZMUSTER_GPG_HOMEDIR`             | Dedicated `0700` GnuPG home outside the repository; never the default GnuPG home         |
| `FUZZMUSTER_RELEASE_ANCHOR_FILE`     | Absolute ceremony anchor path outside the repository, written once per release           |
| `LIMENSAFE_CATALOG_PATH`             | Public-surface catalog file outside the repository; required by `make release-preflight` |

The catalog must have `catalog_id: fuzzmuster-release` and exactly one
entity whose `replacement_suggestion` is `FuzzmusterCanary`, with one alias:
the scan refuses to trust a catalog that does not block its own canary.

Optional inputs (unset means the default shown):

| Variable                           | Default           | Purpose and constraints                                                                                                                                                                                 |
| ---------------------------------- | ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `FUZZMUSTER_APPROVED_ENV_LOADER`   | unset             | Maintainer shell file sourced by the tag targets before their guards run. When set it must be an absolute, readable regular file (not a symlink) outside the repository, and it must exit successfully. |
| `FUZZMUSTER_REQUIRE_TAG`           | `0`               | `1` makes the tag version guard also require a clean detached checkout of the pushed tag, matching remote and `origin/main` (needs `GH_TOKEN`).                                                         |
| `FUZZMUSTER_LIMENSAFE_BIN`         | `limensafe`       | Absolute path to the public-surface scanner when it is not on `PATH`.                                                                                                                                   |
| `FUZZMUSTER_SURFACE_SCOPE`         | `pr`              | `release` scans every commit message in history; the pull-request and release targets set it themselves.                                                                                                |
| `FUZZMUSTER_SURFACE_BASE`          | `origin/main`     | Base commit for the pull-request commit-message scan.                                                                                                                                                   |
| `FUZZMUSTER_SURFACE_PR_TEXT`       | unset             | Non-empty file holding the pull-request title and body to scan.                                                                                                                                         |
| `FUZZMUSTER_SURFACE_SCAN_REQUIRED` | `0`               | `1` fails instead of skipping when `LIMENSAFE_CATALOG_PATH` is unset; `make pr-final` and the release targets set it themselves.                                                                        |
| `FUZZMUSTER_RELEASE_RUN_ID`        | unset             | Release workflow run to download when more than one successful run exists for the tag.                                                                                                                  |
| `FUZZMUSTER_RELEASE_RUN_ATTEMPT`   | unset             | Required current attempt of that run; the download refuses another.                                                                                                                                     |
| `PYTHON`                           | first with PyYAML | Python 3 used by the release scripts; the workflow pin check needs PyYAML. The Makefile picks the first of `python3`, `python3.14`, `python3.13`, `python3.12` that has it.                             |

Must stay unset: `FUZZMUSTER_SURFACE_RELEASE_BASE` (the release scan refuses
any override of its base), `FUZZMUSTER_TEST_FAIL_ANCHOR_INSTALL` (a
fault-injection hook used only by the tooling tests), and
`FUZZMUSTER_SURFACE_BASELINE_ONLY` and `FUZZMUSTER_SURFACE_BRANCH_NAME` (set
only by the CI baseline scan).

The tag comes only from `FUZZMUSTER_RELEASE_TAG`. The version guard and the
tag targets refuse to start while the generic `RELEASE_TAG` is set, even to an
empty value, so `unset RELEASE_TAG` first.

### Tagging (maintainer machine)

- [ ] Remote tag-protection ruleset and immutable-releases setting:
      `make release-github-preflight` (needs a GitHub token with repository
      admin access, which can read the ruleset's bypass list)
- [ ] Update the checkout to the merged `main` commit: `make release-sync-main`
      (refuses a dirty tree, another branch or a diverged `main`)
- [ ] Pre-tag gate on the merged `main` commit (committed anchor verification,
      `make surface-scan-release`, changelog and compare links, GitHub
      preflight, content-check, dates check, clean-clone test outside the home
      directory, and `make check`): `make release-preflight`
- [ ] Prepare and review the external tag message:
      `make release-prepare-tag-message`. A new message is drafted from the
      dated `CHANGELOG.md` section, copied as written once the changelog
      passes `make release-guard-release-surfaces`. Edit the draft into the
      release summary, delete the review-marker line, and complete the
      attribution footer. Tagging refuses the message until the marker line
      is deleted and the footer is complete; it cannot tell whether the
      summary was edited. An existing message is never overwritten.
- [ ] Create and verify the local signed tag: `make release-tag`
- [ ] Verify the local tag against the committed pin: `make release-verify-tag`
- [ ] Publish and verify the tag (local signature against the committed pin,
      remote object, GitHub `valid`): `make release-push-tag`. The push reports
      the tag ruleset but does not enforce it; `make release-preflight` does,
      so rerun it if anything changed since.
- [ ] Compare the local and remote tag objects: `make release-verify-remote-tag`
- [ ] Before detaching, record the approved tag object and commit to the absent
      `FUZZMUSTER_RELEASE_ANCHOR_FILE`:
      `FUZZMUSTER_EXPECTED_TAG_OBJECT="$(git rev-parse "$FUZZMUSTER_RELEASE_TAG")" FUZZMUSTER_EXPECTED_COMMIT="$(git rev-parse "$FUZZMUSTER_RELEASE_TAG^{commit}")" make release-record-anchor`.
      It verifies the published tag against both values first and never
      overwrites an existing anchor.
- [ ] Detach this checkout at the tag: `make release-detach`. It re-verifies
      the published tag (`make release-verify-published-tag`, which installs
      the verified object as the local tag), checks that the tag's commit is on
      `origin/main`, records the current branch, and checks out the tag's
      commit detached. It refuses a dirty tree.

### Artifacts (maintainer machine)

Pushing the tag starts `.github/workflows/release.yml`, which builds the five
archives and the SBOM read-only and uploads them as workflow artifacts with
the tag identity. CI holds no signing key. The maintainer downloads one exact
successful run, checks every byte against the recorded tag, adds the public
material from the tagged commit, regenerates `SHA256SUMS` over the whole set,
signs it and publishes. Each step after the anchor refuses to start unless
HEAD is the clean, detached commit of `FUZZMUSTER_RELEASE_TAG`
(`make release-guard-detached`) and the staged anchor matches the one
`make release-record-anchor` recorded, re-verifying the published tag
against it. GitHub steps run against github.com only and refuse `GH_REPO`.

- [ ] Wait for the release workflow run for the tag to succeed, then start
      from an empty staging area: `make release-clean`
- [ ] Download the CI build: `make release-download`. It selects the single
      successful run for the tag and commit (or the one named by
      `FUZZMUSTER_RELEASE_RUN_ID` and `FUZZMUSTER_RELEASE_RUN_ATTEMPT`),
      requires its identity artifact to equal the recorded anchor, checks the
      archives against the workflow's `SHA256SUMS` and then discards that
      manifest. Output in `dist/release/`: the archives and
      `fuzzmuster.cdx.json`.
- [ ] Stage the public material from the tagged commit:
      `make release-stage-public` (`expected-fingerprints.{txt,ndjson}`, the
      pin as `fuzzmuster-release-signing-key.asc` once
      `scripts/verify-public-key.sh` accepts it, and
      `docs/releases/vX.Y.Z.md` as `release-notes-vX.Y.Z.md`)
- [ ] Write `SHA256SUMS` over the staged set: `make release-checksums`
- [ ] Sign it: `make release-sign` with the same `FUZZMUSTER_GPG_HOMEDIR`,
      `FUZZMUSTER_PGP_KEY_ID`, `FUZZMUSTER_GPG_SIGNING_FINGERPRINT` and
      `FUZZMUSTER_DECERNOR_BIN` as the tag step. It signs with the committed
      signing subkey only and verifies `SHA256SUMS.asc` in a fresh keyring
      imported only from `docs/security/release-signing-keys.asc`.
- [ ] Verify the staged set (inventory, checksums, public material against
      the tagged commit, signature): `make release-verify`
- [ ] Create the draft release at the tag's commit with every asset:
      `make release-create-draft`. It refuses an existing release.
- [ ] Publish: `make release-publish`. It byte-compares the draft's assets
      with `dist/release`, publishes, and requires GitHub to report the
      release published and immutable: assets cannot change after this.
- [ ] Download and verify the published release into `dist/published`:
      `make release-stage-published`
- [ ] Return to the branch `make release-detach` recorded (`main` if none):
      `make release-reattach`, then `make release-sync-main`

Fallback when the release workflow cannot produce the build: in place of
`make release-download`, build and stage locally from the detached tag with
`make release-stage-local-build`, then continue at `make release-stage-public`.
It requires the same recorded anchor and an empty `dist/release`, builds with
`make package` and `make dependencies` using the Go toolchain CI tests (the
`GO_TOOLCHAIN` pinned in `.github/workflows/ci.yml`,
`make release-guard-go-toolchain`), refuses a dirty tree or one the build
changes, checks the archives against the `SHA256SUMS` that packaged them and
then discards it. The Makefile sets `GOTOOLCHAIN=local`, so when `go` on
`PATH` is another version, name the pinned one:
`make release-stage-local-build GO=/path/to/goX.Y.Z/bin/go`. A `GOTOOLCHAIN`
in the environment does not change the toolchain (the Makefile warns that it is
ignored); only `GO=` does. Every later step,
signing and publication included, is the same. `make package-sign` still
packages and signs locally but is not a publish path.

### Public Pin Maintenance

Once before the first release, and again only when the release signing key
changes. Each target refuses to overwrite existing material; replacing a pin
or anchor is a reviewed change that deletes the old file first.

- [ ] Export the approved public key to an absent pin: `make release-export-pin`
- [ ] Validate the existing pin (read-only): `make release-validate-pin`
- [ ] Derive absent fingerprint anchors from the validated pin:
      `make release-insert-anchors`
- [ ] Write `config/release/signing-subkey.txt` (the signing subkey
      fingerprint, the value of `FUZZMUSTER_PGP_KEY_ID` without `!`) and
      `config/release/tagger-identity.txt` (`Name <email>`), one line each
- [ ] Check the committed pin: `make release-anchors-check`, and merge the
      pin through review before tagging

## Post-Release

- [ ] `go install github.com/fulmenhq/fuzzmuster/cmd/fuzzmuster@vX.Y.Z`
      resolves the tagged source
- [ ] A downloaded archive verifies against `SHA256SUMS` and its signature
- [ ] Monitor GitHub issues for release-related bugs

## Notes

- Never skip tests, hooks, or review to speed up a release.
- Signing, tag publication and the release upload are maintainer actions.
  CI holds no release, signing or registry authority.
