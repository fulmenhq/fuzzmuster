# fuzzmuster

Plan, run and verify fuzz campaigns over the native fuzzing engines your
project already uses.

**Lifecycle phase**: `experimental` · latest release `v0.1.0`

## Status

Experimental. v0.1.0 replays the reviewed seeds of Go fuzz targets and
verifies the result offline; mutation runs are not implemented yet. The
commands that exist:

- `init` writes a starter project file listing the fuzz targets it finds.
- `doctor` checks the installation, the project file, its seeds and
  profiles, and whether the toolchains its targets need are on `PATH`. It
  runs no tool and does not check host controls.
- `plan` derives a plan from a mutate or replay profile and a revision you
  name, for example `--revision "$(git rev-parse HEAD)"`.
- `replay` runs a replay plan for Go fuzz targets (Linux and macOS only). It
  builds each target's test binary, runs every reviewed seed once under the
  plan's deadline against a read-only copy of the seeds, and writes a result
  bundle.
- `verify` checks a result bundle against a trusted plan, including whether
  a replay ran every reviewed case.
- `version` (with `--extended` and `--format json`) and `envinfo`.

The formats for the project file, plan and result are drafts, in
[docs/design/records-v0.md](docs/design/records-v0.md), with schemas, a
synthetic example project and hand-checked fixtures. The replay runner is
described in [docs/design/replay-runner.md](docs/design/replay-runner.md).

## Why

Fuzzing finds crashes, hangs and wrong answers that ordinary tests miss, by
feeding a program large numbers of generated inputs. The engines are mature:
libFuzzer (through cargo-fuzz for Rust) and Go's built-in `go test -fuzz`.
What is often missing is the workflow around them: deciding what to run and
for how long, running it on a machine that can contain a runaway input,
keeping crash inputs private until they are fixed, and being able to say
afterwards exactly what ran and what was observed.

fuzzmuster aims to make that workflow smooth and repeatable, in the way
[goneat](https://github.com/fulmenhq/goneat) does for formatting, linting and
other checks. It drives the engines; it does not contain or replace one.

## What we are building

| Command             | In v0.1.0                           | What it gives a maintainer                                                                                                         |
| ------------------- | ----------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| `fuzzmuster init`   | Yes                                 | A small, reviewable project file listing the discovered fuzz targets. Discovery suggests; the checked-in file decides.             |
| `fuzzmuster doctor` | Yes, without host controls          | The installed engines and toolchains, the controls this host can enforce, and a remedy for each missing requirement.               |
| `fuzzmuster plan`   | Yes                                 | The exact targets, pins, required limits and budget before anything runs.                                                          |
| `fuzzmuster run`    | Not yet                             | A bounded run that records the limits it actually enforced, or refuses to run when the host cannot enforce what the plan requires. |
| `fuzzmuster replay` | Go fuzz targets, on Linux and macOS | Deterministic replay of reviewed inputs with no mutation, safe on a contributor machine and in public CI.                          |
| `fuzzmuster verify` | Yes                                 | An offline check of a saved result against a plan you trust: is it intact, is it complete, and what was observed.                  |

Design rules that hold from the first release:

- A result is a file. There is no server, daemon, dashboard or database.
- Public output names a target and a failure kind; it never prints a crash
  input, a dump or a stack trace by default.
- A run never quietly weakens a plan: if a required limit cannot be enforced
  on a host, the run reports an unsupported host instead.
- Reports describe bounded observations (build, budget, engine, coverage
  units). Finishing a budget is not a claim that no defects remain.
- The shipped binary is pure Go, built with cgo off, with
  permissively licensed dependencies listed in
  [config/dependencies.txt](config/dependencies.txt).

## Install

```sh
go install github.com/fulmenhq/fuzzmuster/cmd/fuzzmuster@v0.1.0
```

`go install` builds from source fetched through the Go module proxy and
checked against the Go checksum database; the release signature covers the
tag and the archives, not that build.

Or download an archive for your platform from the
[v0.1.0 release](https://github.com/fulmenhq/fuzzmuster/releases/tag/v0.1.0).
Before you use an archive, check it against `SHA256SUMS` and that file's
signature; see [docs/security/README.md](docs/security/README.md).

## Replay reviewed seeds

For a Go project:

```sh
fuzzmuster init        # writes fuzzmuster.yaml; review it
# Give each target its reviewed seeds and expected_cases, and the replay
# profile a Go toolchain and a deadline (worker_deadline_kill).
# examples/toygo/fuzzmuster.yaml is a complete example.
fuzzmuster doctor --profile public
fuzzmuster plan --profile public --revision "$(git rev-parse HEAD)" --out plan.json
fuzzmuster replay --plan plan.json --out bundle
fuzzmuster verify bundle --plan plan.json
```

`replay` exits 0 only when every expected case ran and none failed. `verify`
checks the same bundle again later, offline, against the plan you trust.

## Build

Requires Go 1.26.9 or newer and Make.

```sh
make build        # bin/fuzzmuster
make check-platform
bin/fuzzmuster version --extended
```

`make help` lists every target. `make bootstrap` installs
[goneat](https://github.com/fulmenhq/goneat) and the formatting and lint
tools that `make check` uses.

## Exit codes

Codes follow the Fulmen exit-code catalog. Every command: `0` success, `1`
failure, `20` invalid configuration, `64` usage error (unknown command or
flag, bad flag value, unexpected argument).

`init` returns `52` when the directory does not exist, `54` when the file
exists or cannot be written, and `60` when no target is found or one cannot
be written as found.

`doctor` reports the first failing check: `1` the app identity is
incomplete, `20` the operator configuration cannot be loaded, `21` a
toolchain the `--profile` needs is not on `PATH`, `51` the project file does
not exist, `52` a seed directory or source does not exist, `60` the project
file, a seed or a profile is invalid.

`plan` returns `51` when the project file does not exist, `52` when a seed
directory does not exist, `60` when the project, profile or seeds cannot
produce a plan, and `54` when an output file exists or cannot be written.

`replay` returns `verify`'s code for the bundle it wrote (`0`, `91` or
`93`), or `130`/`143` after SIGINT/SIGTERM. It refuses, writing nothing,
with `51` (plan or project file missing), `60` (plan or project cannot be
replayed), `54` (`--out` exists or cannot be written), `21` (no `go`
command), `24` (host or toolchain does not match the plan, or Windows) or
`92` (a build failed).

`verify` reports the first fact that is not clean, in this order: `63` the
bundle is invalid, `91` an attempt reported a finding, `93` the bundle is
valid but incomplete, `0` valid, complete and no finding. It returns `51`
when the plan or bundle path does not exist and `60` when the plan cannot be
used. The exit code is a summary; automation should read the report
(`--format json`). See [docs/design/records-v0.md](docs/design/records-v0.md).

## Contributing and security

See [CONTRIBUTING.md](CONTRIBUTING.md) and [SECURITY.md](SECURITY.md).
Never put a crash input or other material from a private fuzzing campaign in
a public issue or pull request.

## License

Licensed under either of [MIT](LICENSE-MIT) or [Apache-2.0](LICENSE-APACHE)
at your option. See [NOTICE](NOTICE).
