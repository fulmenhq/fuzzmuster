# fuzzmuster

Plan, run and verify fuzz campaigns over the native fuzzing engines your
project already uses.

**Lifecycle phase**: `experimental` · no release yet

## Status

This repository is at an early step. The binary builds and implements seven
commands: `version` (with `--extended` and `--format json`), `envinfo`,
`init`, `doctor`, `plan`, `replay` and `verify`. `init` writes a starter
project file listing the fuzz targets it finds. `doctor` checks the
installation, the project file, its seeds and profiles, and whether the
toolchains its targets need are on `PATH`; it runs no tool and does not yet
check host controls. `plan` derives a plan from a mutate or replay profile
and a revision you name, for example `--revision "$(git rev-parse HEAD)"`.
`replay` runs a replay plan for Go fuzz targets: it builds each target's
test binary, runs every reviewed seed once under the plan's deadline in a
private directory, and writes a result bundle (Linux and macOS only).
`verify` checks a result bundle against a trusted plan, including whether a
replay ran every reviewed case. The other commands in "What we are building"
are not implemented yet. The draft formats for the project file, plan and
result are in [docs/design/records-v0.md](docs/design/records-v0.md), with
schemas, a synthetic example project and hand-checked fixtures; the replay
runner is described in
[docs/design/replay-runner.md](docs/design/replay-runner.md).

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

| Command (planned)   | What it gives a maintainer                                                                                                         |
| ------------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| `fuzzmuster init`   | A small, reviewable project file listing the discovered fuzz targets. Discovery suggests; the checked-in file decides.             |
| `fuzzmuster doctor` | The installed engines and toolchains, the controls this host can enforce, and a remedy for each missing requirement.               |
| `fuzzmuster plan`   | The exact targets, pins, required limits and budget before anything runs.                                                          |
| `fuzzmuster run`    | A bounded run that records the limits it actually enforced, or refuses to run when the host cannot enforce what the plan requires. |
| `fuzzmuster replay` | Deterministic replay of reviewed inputs with no mutation, safe on a contributor machine and in public CI.                          |
| `fuzzmuster verify` | An offline check of a saved result against a plan you trust: is it intact, is it complete, and what was observed.                  |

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

`plan` returns `51` when the project file does not exist, `52` when a seed
directory does not exist, `60` when the project, profile or seeds cannot
produce a plan, and `54` when an output file exists or cannot be written.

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
