# Changelog

All notable changes to this project are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project
uses [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Release targets that run the post-tag steps in the maintainer's checkout:
  `make release-sync-main` fast-forwards `main` to `origin/main` before the
  pre-tag gate, `make release-detach` verifies the published tag and checks
  out its commit detached, and `make release-reattach` returns to the branch
  it left.
- A release workflow that builds the release archives and SBOM from a pushed
  tag, without signing keys, and maintainer targets that turn that build into
  a signed, immutable GitHub release: `make release-record-anchor`,
  `release-download`, `release-stage-public`, `release-checksums`,
  `release-sign`, `release-verify`, `release-create-draft`, `release-publish`,
  `release-stage-published` and `release-clean`. The release adds the SBOM,
  release notes and fingerprint anchors to the signed `SHA256SUMS`.
  When the workflow cannot build, `make release-stage-local-build` stages a
  local build in place of `release-download`, bound to the same anchor.
- `init --out FILE` writes the starter project file outside the scanned
  tree, and `doctor`, `plan` and `replay` take `--root DIR`, the directory
  target paths and seeds resolve against when the project file is kept
  outside the tree. Without `--root`, nothing changes. A missing seed
  directory refusal points at `--root` when the project file's directory
  holds none of the target paths.
- `make release-verify-published-tag` can check the published tag against a
  recorded tag object and commit.
- A reviewed digest pin for every workflow and local action
  (`config/release/release-workflow.sha256`, `make workflow-pin`, run by
  `make check`), also checked in the tagged commit by tag verification.
  Pinned workflows must be read-only, use only full-SHA or local actions and
  digest-pinned images, reference no secrets, and run no GitHub CLI or release
  upload; the release workflow runs only on a pushed tag.

### Changed

- `make package-sign` runs only from the clean, detached commit of
  `FUZZMUSTER_RELEASE_TAG`, and only with the Go toolchain CI tests, the
  `GO_TOOLCHAIN` in `.github/workflows/ci.yml`
  (`make release-guard-go-toolchain`).
- `make package-sign` is no longer the documented publish path; the local
  fallback is `make release-stage-local-build`.
- `init` lists paired Rust and Go targets of the same name. When it finds
  targets of both adapters, every name takes its toolchain's prefix and a
  dot (`rust.load`, `go.load`), and it writes a replay profile per toolchain
  (`go.public`, `rust.public`). Targets of one adapter that share a name
  take the last element of their path (`go.kv.load`). With one adapter and
  no shared names, names are as before. No schema changes; existing project
  files stay valid, and `init` still never rewrites one.
- `init`'s starter profiles say what `plan` needs before it accepts them,
  and `plan` lists every gap in a profile in one refusal instead of the
  first.
- Builds from the Makefile record whether the tree had changes, so
  `version --extended` reports the modified state instead of `unknown`.
- The Makefile warns that a `GOTOOLCHAIN` in the environment is ignored and
  that `GO=` names another toolchain.

## [0.1.0] - 2026-12-03

First release.

### Added

- `init [dir]`: writes a starter `fuzzmuster.yaml` listing the fuzz targets
  found below `dir` (cargo fuzz candidates by layout, and Go fuzz tests found
  with `go/parser`) with one `replay` profile. It reads files only, follows no
  link, never replaces a file, and refuses names or paths a project file
  cannot hold rather than renaming them (`--format json`,
  `schemas/fuzzmuster/v0/init-output.schema.json`).
- `doctor` checks the project file (`--project`), every declared seed
  directory with the plan's rules, each mutate profile against the v0 plan
  rules and its seeds against the per-plan limits, and whether `cargo` and
  `go` are on `PATH` for the adapters in use. Each check is `ok`, `warn`,
  `fail` or `not_checked`; a missing toolchain fails (21) only for the
  `--profile` that needs it. Host controls are reported as not checked. The
  report goes to stdout (`--format json`,
  `schemas/fuzzmuster/v0/doctor-report.schema.json`).
- `plan --profile NAME --revision COMMIT --out PLAN`: derives a
  plan from a mutate or replay profile of the project file, the selected
  targets' seeds and the caller's revision, and prints its digest
  (`--format json`, `schemas/fuzzmuster/v0/plan-output.schema.json`).
  Output files are never replaced. `--budget`, `--adapter-version` and
  `--seed-manifests` are optional.
- `replay --plan PLAN --out BUNDLE_DIR`: runs a go-native replay
  plan. Each target's package is built once with `go test -c -trimpath` in a
  private environment (no caller `GOFLAGS`, credentials or `go env` file,
  no version control downloads, Go telemetry off, an explicit module mode,
  the module cache checked with `go mod verify`), and each
  job runs every reviewed seed once against a read-only copy of its seeds,
  under the plan's deadline, in its own process group. Harness output goes
  to a private log, never to the console or the bundle. The bundle is
  verified as written, and the exit code is `verify`'s (0, 91 or 93), or
  130/143 after an interrupt; refusals exit 51, 54, 60, 21, 24 or 92 and
  write nothing (`--format json`,
  `schemas/fuzzmuster/v0/replay-output.schema.json`). Linux and macOS only.
- `plan` refuses a replay profile that does not require
  `worker_deadline_kill`.
- `verify BUNDLE_DIR --plan PLAN`: checks a result bundle against a
  trusted plan and reports validity, completeness and observations
  separately (`--format json`, `schemas/fuzzmuster/v0/verify-report.schema.json`),
  with exit codes 0, 91, 93 and 63. It reads only local files, admits only
  the expected bundle entries and a bounded JSON subset, and never decrypts
  or prints body bytes. JCS digests come from `github.com/3leaps/canonprims`.
- Replay plans and results: a target's `seeds` may be a list of files and
  directories, and `expected_cases` declares how many cases its harness runs.
  A replay plan has no budget and an optional platform. A replay attempt
  reports its cases (expected, run, failed, the seed digest it hashed and
  failure entries of kind and ordinal label only) in place of a budget, and
  `verify` holds them to the plan: a job is complete only when every
  expected case ran against the pinned seeds. New problem codes
  `cases_mismatch` and `mode_mismatch`. A synthetic Go example,
  `examples/toygo`, carries the replay fixtures.
- The runtime schemas are embedded from `schemas/`; validation never reads
  the working directory or the network.
- An attempt record requires `worker_claims.subject_binary`.
- Draft v0 formats for the project file, plan and result bundle
  (`docs/design/records-v0.md`), with JSON schemas, a synthetic example
  project (`examples/toyparse`) and fixtures with hand-written expected
  verification outcomes. Results are durable-record/v1 records in a
  record-collection/v0 set; the crucible schemas used are copied unedited with
  checksums.
- `envinfo` writes its report to stderr at every log level;
  a configuration that fails to load stops every command except `version`,
  help, `envinfo` and `doctor`, which reports it (exit 20).
- Release-artifact signing that fails closed and is bound to the committed
  signing pin; whole-file public-key validation; an import-parsing cgo check
  and a refusal of `replace` directives in the dependency gate; the release
  tag is always an explicit input.
- Go module and `fuzzmuster` binary on the Fulmen microtool structure.
- `version` with `--extended` and `--format json`
  (`schemas/fuzzmuster/v0/version.schema.json`), `envinfo`, and `doctor`.
- Exit codes from the Fulmen catalog, with `64` for usage errors.
- Checks: no cgo and a hand-listed dependency closure (`make deps-check`),
  committed-content check, standalone smoke run, CI on Linux (x86_64,
  aarch64), macOS (arm64) and Windows (x86_64, aarch64).
- Release tooling: signed-tag ceremony and verification against a committed
  public signing pin (`RELEASE_CHECKLIST.md`), licence-file check, and a
  public-surface scan of the tree, commit messages, PR text and branch name
  (`make surface-scan`, baseline scan in CI).
- The release signing pin (`docs/security/release-signing-keys.asc`) and its
  fingerprint anchors (`keys/`), with the signing subkey and tagger identity
  under `config/release/`.

[Unreleased]: https://github.com/fulmenhq/fuzzmuster/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/fulmenhq/fuzzmuster/releases/tag/v0.1.0
