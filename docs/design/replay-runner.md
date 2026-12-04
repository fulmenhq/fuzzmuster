# Replay runner: `fuzzmuster replay`, go-native

Status: implemented by `fuzzmuster replay`. The records `replay` writes,
the checks `verify` applies to them and the exit codes are specified in
[records-v0 § Replay](records-v0.md#replay). This document covers how the
runner produces those records: what it runs, with which environment, how it
stops a process, where harness output goes and how the bundle is written.

```text
fuzzmuster replay --plan <trusted plan> --out <bundle dir> [--project <project file>] [--format text|json]
```

Only the `go-native` adapter is supported. A plan for any other adapter is
refused with 60 before anything runs.

## Stages

`replay` runs four stages in order. Nothing is written to `--out` before the
bundle stage, and every refusal before it leaves no bundle (records-v0 exit
codes 64, 51, 60, 54, 21, 24, 92). On a refusal, `--format json` writes no
document and stdout stays empty; the reason goes to stderr, as for the other
commands.

1. **Admit.**
   - The plan is read with the same admission rules as `verify --plan`. It
     must be a replay plan for `go-native` that requires
     `worker_deadline_kill`, or the command exits 60. `replay` never runs a
     target without a deadline. This check is independent of `plan`, which
     also refuses such a replay profile with 60 (a code change in this
     slice). Each refusal has its own test.
   - The plan must claim only what `replay` demonstrates: engine
     `go-fuzz-native`, no sanitizer (absent or `none`), and each control
     named once. Anything else exits 60, so a bundle never reports an
     engine, an instrumentation or a limit the run did not use.
   - The project file (default `fuzzmuster.yaml` in the current directory)
     must have the byte digest the plan pins as `project.file_digest`, or the
     command exits 60. The project file supplies each target's package
     `path` and its `seeds` sources, which the plan does not carry.
   - `--out` must not exist, and its parent must be a writable directory, or
     the command exits 54. It is never replaced, apart from the one gap
     described under Bundle, and there is no `--force`.
   - The plan's `source.revision` is not checked against the checkout, and
     `replay` does not run git, as with `plan`. The revision is the caller's
     assertion. The test binary digest the attempt reports is what names the
     build.
2. **Host.** See Environment and Controls. Every check here runs before
   any build, and a failure exits 21 or 24 with no bundle.
3. **Build.**
   - The module mode is set explicitly on every `go list` and `go test -c`:
     `-mod=vendor` when the module root holds `vendor/modules.txt`,
     otherwise `-mod=readonly`. Go's own default is not relied on, since it
     ignores the vendor directory of a module whose `go.mod` declares a
     version before 1.14. In vendor mode nothing is compiled from the
     module cache, and an inconsistent vendor directory is a build failure
     (92). Otherwise `go mod verify` runs from the module root first, so the
     module cache's extracted sources are checked against their recorded
     hashes before anything from them is compiled; a failure exits 92.
   - Each distinct package among the plan's jobs is compiled once with
     `go test -c -mod=… -buildvcs=false -trimpath -o <private>/bin/<n>.test`
     from its package directory. `-buildvcs=false` means no version control
     tool runs to stamp the binary. This is the only stage that may use the network, for module
     downloads. `-trimpath` makes the binary independent of where the
     checkout lives, and keeps `runtime.Caller` paths from naming the real
     tree.
   - A package whose build embeds (`//go:embed`) a seed file is refused
     with 60: embedded bytes would bypass the snapshot. This covers the
     package's files, its test files and every package it imports
     (`go list -test -deps -json` supplies the embedded file lists). An
     embedded file matches when it lies under a seed source, or when it is
     the same file (device and inode) as any seed file, so a hard link is
     found too. The seed files are listed depth first, each source once, up
     to the plan's seed entry limit and nesting depth. Each directory is
     opened without blocking and without following a link and must be the
     directory that was listed; it is read in batches, so the walk holds one
     open directory and one batch per level. A directory that changed, or a
     listing past the limits, means the seeds changed since planning, and
     replay exits 24.
   - A build failure, or a build command that outlives the deadline, exits
     92 with no bundle. A package that needs cgo fails here, since
     `CGO_ENABLED=0`. The compiler's output goes to the private log, never to
     the console.
   - The subject binary digest is the byte digest of the compiled test
     binary. Jobs in the same package share it.
4. **Run, then write.**
   - Jobs run one at a time in plan order. Each job runs its target's binary
     once against a seed snapshot (see Seeds) and produces one attempt.
   - After the last job, or on an interrupt, the bundle is written (see
     Bundle). `replay` then verifies the bundle it wrote, in process and
     against the same plan, and exits with that verdict's code. The exit
     code therefore always equals `verify`'s for the bundle, except that an
     operator interrupt exits with the signal code (records-v0).

## Environment

The child processes do not inherit the caller's environment. Each is given
an environment built from the table below, so credentials, `GOFLAGS`, a
user `go env` file and any `GOTOOLCHAIN` setting in the caller's
environment never reach `go` or the harness.

Some values come from the caller's own Go configuration. `replay` reads
them once, with `go env` run in the caller's environment, and then passes
them explicitly. That keeps a warmed module cache and the caller's
private-module settings working while the user `go env` file stays off.

| Variable                                                                               | Build (`go env`, `go mod verify`, `go list`, `go test -c`) | Run (test binary) |
| -------------------------------------------------------------------------------------- | ---------------------------------------------------------- | ----------------- |
| `PATH`                                                                                 | inherited                                                  | not set           |
| `HOME`, `TMPDIR`, `GOTMPDIR` (`TMP`, `TEMP` on Windows)                                | private directory                                          | private directory |
| `XDG_CONFIG_HOME`                                                                      | private directory                                          | not set           |
| `GOENV`                                                                                | `off`                                                      | `off`             |
| `GOWORK`                                                                               | `off`                                                      | not set           |
| `GOTOOLCHAIN`                                                                          | `local`                                                    | not set           |
| `GOFLAGS`                                                                              | not set                                                    | not set           |
| `GOCACHE`                                                                              | private, empty                                             | private, empty    |
| `GOMODCACHE`                                                                           | the caller's effective value                               | not set           |
| `GOPROXY`, `GOSUMDB`, `GOPRIVATE`, `GONOPROXY`, `GONOSUMDB`                            | the caller's effective values                              | `GOPROXY=off`     |
| `GOAUTH`                                                                               | `off`                                                      | not set           |
| `GOVCS`                                                                                | `*:off`                                                    | not set           |
| `CGO_ENABLED`                                                                          | `0`                                                        | not set           |
| `SYSTEMROOT`, `COMSPEC` (Windows only)                                                 | inherited                                                  | inherited         |
| Anything else, including `GOOS`, `GOARCH`, `GOINSECURE`, `GOCACHEPROG`, `GOEXPERIMENT` | not set                                                    | not set           |

- `GOFLAGS` is not set; the module mode is passed explicitly instead (see
  Stages, Build).
- `GOWORK=off` stops a `go.work` file in a parent directory from switching
  the build to workspace mode.
- `GOVCS=*:off` means the go command never runs a version control tool
  to download a module, so git and ssh, which read credentials and keys a
  private `HOME` does not hide, are never started. `GOAUTH=off` and the
  private `HOME` mean no credential helper or `.netrc` is consulted. A
  module that needs authentication or a version control tool to download
  is a build failure (92) unless it is already in the module cache. The
  build log that says so is private, so `--help` states the remedy: put
  such modules in the module cache in a step of your own before replay
  (`go mod download`), or vendor them.
- A `GOPROXY` value is refused with 24, before any child starts, when any of
  its URLs (each element of the comma- or pipe-separated list) carries user
  information. So is a `GOSUMDB` value with user information in its URL
  (any `@`, which neither a database name nor a key contains): the go
  command would send it as Basic authentication even with `GOAUTH=off`. A credential in it then never reaches a child process or an
  error message.
- The module cache is refused with 24 if it lies inside an enclosing
  checkout. This check runs on every replay (see
  `outputs_outside_worktree`).
- An inconsistent `vendor/` directory is a build failure (92), never a
  fallback to the module cache.
- After the build environment is assembled, `go env -json` is run in it,
  and the effective values are checked: the toolchain version equals the
  plan's pin; `GOOS` and `GOARCH` equal `GOHOSTOS` and `GOHOSTARCH`;
  `GOFLAGS`, `GOINSECURE`, `GOCACHEPROG` and `GOEXPERIMENT` are empty;
  `GOWORK`, `GOTOOLCHAIN` and `CGO_ENABLED` are as set above. This catches
  defaults that a Go installation's own `go.env` file supplies. Any
  difference exits 24.
- The test binary gets no `PATH`. A harness that starts other programs needs
  a later, reviewed extension.
- Go telemetry is off for the build: `replay` writes mode `off` to the
  telemetry directory under the private `HOME` (with `XDG_CONFIG_HOME` set to
  its `.config`). In its default mode the go command starts a sidecar
  process in a new session, which the process-group kill would not reach.
  The one `go env` run in the caller's environment follows the caller's own
  telemetry setting, as any go command they run does.

The toolchain probe and its exit codes:

- No `go` on `PATH` is 21.
- `go env` failing, for example because the module asks for a newer Go
  than the local one, is 24.
- A `GOVERSION` different from the plan's `toolchain.toolchain` is 24.

The platform claim is `GOOS` and `GOARCH` from the same `go env` output,
which is what the binary is built for. It is not the fuzzmuster binary's
own platform, which can differ (for example under emulation). A platform
outside the schema's set, one that differs from the plan's `platform`, or
a plan whose platform names an `image_digest` is refused with 24.

## Controls

A replay plan must require `worker_deadline_kill` (see Admit) and may
require `outputs_outside_worktree`. Any other required control is refused
with 24.

- **`worker_deadline_kill` (supervisor).**
  - Each external process, `go` and the test binary alike, is started as
    the leader of a new process group.
  - When the deadline runs out, the runner sends SIGKILL to the whole group
    from outside the process. The group is also killed when its leader
    exits for any other reason, before the leader is reaped, so the group id
    cannot have been reused. No child outlives its target and holds its
    output open.
  - After the kill, the runner reads remaining output for at most a fixed
    grace period, then stops.
  - The deadline is the control's `duration`. It applies separately to each
    target run and to each build command, and starts when the process
    starts.
  - If the deadline timer fires before the leader's exit is observed, or
    the leader's exit is observed when the deadline has passed (measured on
    the monotonic clock), the outcome is `deadline`, even when the leader
    was exiting at the same moment.
  - On Linux the test binary is also started with a parent-death signal of
    SIGKILL, so it dies if fuzzmuster does.
  - The control is demonstrated on Linux and macOS. On Windows there is no
    process-group kill without a job object, which needs a module that is
    not yet a dependency. Since every replay plan requires this control,
    **`replay` is not supported on Windows** in this version: it exits 24,
    and the message names `worker_deadline_kill`. The README's platform
    statement and `replay --help` say so. Windows support, when it comes, is
    a reviewed `golang.org/x/sys/windows` dependency with a job object,
    listed in `config/dependencies.txt`.
- **Limits of the supervisor.** These are recorded here and are not
  detected:
  - A child that leaves the group, by starting a new session or by changing
    its process group, is not killed. The leader itself is: after the group
    kill it is also killed by its pid, which cannot have been reused while
    it is unreaped, so a leader that moved to another group still ends at
    the deadline. Children it starts after moving are not killed.
  - If fuzzmuster itself is killed or crashes, its deadline timer goes with
    it. On macOS the target group keeps running, and on Linux any children
    of the test binary do. Where bounded execution must survive the loss of
    the supervisor, an outer limit is needed, such as the CI job's own
    timeout.
- **`outputs_outside_worktree` (supervisor).** The checks below run on
  every replay, before any build, whether or not the plan lists this
  control. Listing the control records the claim in the attempt; it does
  not turn the checks on. Without them, a snapshot placed inside the
  checkout would let `../` reads reach files the seed manifest does not
  cover.
  - The private directory holds the snapshot, the test binaries, the caches
    and the log. It is always created with mode 0700 under the system
    temporary directory.
  - Before anything is written into it, `replay` finds every enclosing
    checkout. These are the directories at or above the project file's
    directory, and above the module root, that hold a `.git`, `.hg`,
    `.svn`, `.jj` or `.bzr` entry.
  - The private directory and the module cache are refused with 24 if
    either lies within one of them. The comparison uses resolved paths
    (links followed) and file identity of the ancestors, so a link or a
    case-folding file system cannot hide an enclosing checkout.

Each attempt reports the controls the plan requires in
`worker_claims.limits` with `enforced_by: supervisor`.

## Seeds

The snapshot is what the harness runs from, and it is hashed twice
(records-v0 § Replay, Seed digest):

1. The project's seed sources for the job's target are copied into
   `<private>/snapshot/`, keeping their paths relative to the project root
   (the project file's directory, or `--root`), with the plan's walk rules: regular files only, and no links.
   An empty directory is created for the target's package `path`.
2. The copy is made read-only. Its manifest is computed in the plan's form,
   which keeps paths relative to the seed directory for the one-directory
   form and relative to the project root for the list form.
   The manifest is compared with the plan's `seeds.manifest_digest` for the
   job.
3. If it differs, the binary is not run. The attempt is `seeds_changed`,
   with evidence `unavailable`, no failure entries, 0 executions and the
   digest that differed.
   A manifest that cannot be read at all (a missing source, or a link or
   special file where the plan saw a file) is reported as the fixed
   unreadable value that records-v0 § Replay, Seed digest, defines; a
   readable but changed one is reported as its measured digest.
4. Otherwise the binary runs with its working directory set to
   `<private>/snapshot/<path>`. Relative reads such as
   `../testdata/cases.jsonl` therefore resolve inside the snapshot.
5. After the run, the manifest is computed again, through a handle on the
   snapshot taken when it was made, so a harness that moves the snapshot
   or the private directory aside and leaves a link or a FIFO at its path
   neither redirects nor blocks the hash. If it differs, the
   outcome is `seeds_changed` whatever else happened. The counts and `fail`
   entries are kept, and any `deadline` or `interrupt` entry is dropped,
   since records-v0 ties those entries to their own outcomes.

The snapshot is per job. It is created, made read-only, restored and
removed through handles: one on the private directory, taken when that
directory is created and before anything runs, and one on the snapshot,
taken when it is created. A harness that renames the private directory and
leaves a link or a FIFO in its place therefore cannot redirect a later
job's snapshot, its permission changes or its removal, and cannot make any
of them block. The private directory itself is removed by path at the end;
a link or FIFO at that path is removed, not followed, and a directory a
harness moved aside is left where it was moved. A later job's test binary
and working directory are still named by path, so such a harness can make
a later job fail to start or run another binary. That is not defended: a
harness is the project's own code, and replay's results already rest on
it reporting its cases honestly.

Seeds are read for every job through a handle on the project root, taken
before anything runs, so a link or FIFO a harness leaves at the project
root's path cannot redirect or block a later job's copy.

The snapshot records the directories and files it is made of as it makes
them, so it is bounded by the seed manifest. Making it read-only, before
the harness runs, changes exactly those entries, however deep the seeds
are, without walking anything; each must still be the directory or
regular file that was made, or the job fails and is not run. The
directories are recorded with their identities. Before it is
removed, write permission is restored on those directories only, through
the same handle, which cannot reach outside the snapshot, each opened
without following a final link and changed only if it is still the
directory recorded; nothing a harness added is walked or changed, however
large. What a harness added, moved or replaced is removed with the
snapshot unless it is read-only, in which case it is left in the private
directory.

**The seed-access contract.** The harness reads its seeds by paths relative
to its package directory, and Go reads `testdata/fuzz/<entry>` the same
way. Several consequences follow:

- The declared sources must be complete. A file that is not among the
  target's `seeds` is not in the snapshot, so a harness that reads it fails.
  That makes an incomplete `seeds` list visible, instead of letting the
  manifest under-pin the cases.
- Go's corpus directory replays only if `<path>/testdata/fuzz/<entry>` is
  declared in `seeds`. If it is not declared, its files are not run, and the
  count differs from what `go test` runs in the checkout.
- A harness that reads seeds by absolute path, or from a location it
  computes itself, bypasses the snapshot. The read-only bits are not an
  isolation boundary either, since the harness runs as the same user.
- Embedded seed files are refused (see Build).

Like every attempt field, the seed digest is a worker claim about a
reviewed harness.

Go writes into `testdata/fuzz` only when fuzzing, not on a seed-only run,
so no such writes are expected.

## Counting cases

The binary runs as:

```text
<bin> -test.run '^<entry>$' -test.v=test2json -test.paniconexit0 -test.timeout=0 -test.parallel=1
```

- `-test.paniconexit0` matches `go test`.
- `-test.timeout=0` leaves the deadline to the supervisor, so an internal
  timeout cannot turn a deadline into a panic.
- `-test.parallel=1` keeps at most one case running. A case that calls
  `t.Parallel()` is paused first (`RUN`, then `PAUSE`), and the paused cases
  are continued one at a time (`CONT`).

With `-test.v=test2json`, the Go testing package marks each of its own
events on stdout with a `0x16` byte. Output a test writes itself is not
marked. A marker can follow such output on the same line, so the stream is
split at every `0x16` byte, wherever it appears, and only the text from a
marker to the next newline is an event.

- A marked event longer than 64 KiB makes the job's evidence unavailable.
- Case names are tracked by digest, at most 2,000,000 of them. Beyond that,
  evidence is unavailable.
- Cases in flight are tracked by name, at most 4,096 of them and 4 MiB of
  names. Beyond either, which cases are in flight is unknown: the job is
  treated as having more than one in flight, and evidence is unavailable.
- Once evidence is unavailable, case names are no longer kept; the counts
  still are.

The events read are:

- `=== RUN   <entry>/<name>` and `=== CONT  <entry>/<name>`: case `<name>`
  is in flight.
- `=== PAUSE <entry>/<name>`: it is no longer in flight.
- `--- PASS:`, `--- SKIP:` or `--- FAIL: <entry>/<name>`: case `<name>`
  reached a verdict. These are **case verdicts**.
- `--- PASS:`, `--- SKIP:` or `--- FAIL: <entry>`: the **entry verdict**.
- A final `PASS` or `FAIL` line: the **final line**.
- `=== NAME` lines and everything else are ignored.

How cases are counted:

- Only direct children of `<entry>` are cases. A subtest that a fuzz
  function starts itself (`<entry>/<name>/<sub>`) is part of its case.
- `SKIP` counts in `run` and not in `failed`, because the case reached a
  verdict. A harness that skips every case still counts as having run them.
- An `f.Skip`, or an entry that matches nothing (`no tests to run`), gives
  `run` 0.

A **repeated case name** within one run makes the evidence `unavailable`,
whatever the outcome. The cases can no longer be told apart, and labels
would repeat. Go produces a repeat when a corpus file is named like an
`f.Add` seed (`testdata/fuzz/<entry>/seed#0`).

The binary **ran to the end** when a final line was read and the exit
status agrees with it: 0 after `PASS`, 1 after `FAIL`. A final `PASS`
followed by a non-zero exit, or any exit after a signal that was not the
supervisor's kill, did not run to the end.

The **last case verdict** is the last case verdict read before the binary
ended. Entry verdicts, `=== NAME` lines and the final line do not count.
When a case panics or calls `os.Exit`, Go prints the case's `--- FAIL`,
then the entry's `--- FAIL`, then nothing more. The last case verdict is
then that case's `FAIL`.

The outcome is the first row that applies:

| #   | When                                                                                                                                                                                                                                                            | Outcome                | Failure entries                                                                                                       |
| --- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------- | --------------------------------------------------------------------------------------------------------------------- |
| 1   | A seed hash differed (see Seeds)                                                                                                                                                                                                                                | `seeds_changed`        | each failed case; no `deadline` or `interrupt` entry                                                                  |
| 2   | Stopped by the operator                                                                                                                                                                                                                                         | `interrupted`          | each failed case, then one `interrupt` entry, labelled with the in-flight case, or unlabelled when none was in flight |
| 3   | Killed at the deadline                                                                                                                                                                                                                                          | `deadline`             | each failed case, then one `deadline` entry, labelled the same way                                                    |
| 4   | Did not run to the end, and either a case was in flight at exit or the last case verdict was `FAIL` (a panic, an `os.Exit` in a case, a memory kill)                                                                                                            | `harness_aborted`      | each failed case; a case in flight at exit is a `fail`, counted in `run` and `failed`                                 |
| 5   | Did not run to the end, for any other reason (an `f.Fatal` while adding seeds, a `TestMain` that exits before or after running, no events at all); or ran to the end with an entry verdict `FAIL` that no case verdict explains; or the evidence is unavailable | `evidence_unavailable` | one unlabelled `fail` when the binary did not run to the end or an entry `FAIL` is unexplained                        |
| 6   | Ran to the end, `run` = `expected`                                                                                                                                                                                                                              | `cases_ran`            | each failed case                                                                                                      |
| 7   | Ran to the end, `run` ≠ `expected`                                                                                                                                                                                                                              | `case_count_differs`   | each failed case                                                                                                      |

- **Evidence** is `per_case` unless it was made unavailable (a repeated
  name, an over-long event, too many names, or row 5). When it is
  unavailable, `run` and `failed` are left out, executions are 0, and no
  labels are published. The `fail` entries are reduced to one unlabelled
  entry:
  - under `harness_aborted`, exactly one, since verify requires a `fail`
    entry for that outcome;
  - under every other outcome, one when the row's own failures, or any
    failed case, would have produced one, and otherwise none.
- **Row 5 and exit 0.** A binary that exits 0 without a final line, such as
  a `TestMain` that exits before running anything, did not end cleanly. It
  gets the unlabelled `fail` entry, so verify exits 91 for it rather than 93.
- **Row 5 versus records-v0.** Records-v0 described `evidence_unavailable`
  as a harness that "ran to the end". It now also covers a harness that
  ended without per-case evidence, or with a failure no case explains. The
  attempt's result stays `succeeded`, while the `fail` entry makes verify
  exit 91.
- **Labels** follow records-v0. `<name>` is published only when it matches
  `^seed#(0|[1-9][0-9]{0,6})$`, and otherwise left out. At most 1,000 `fail`
  entries are kept, in the order they occurred.
- **The framing is not authenticated.** A harness can write a marker and an
  event itself. The counts are worker claims about a reviewed harness, like
  the rest of the attempt.

## Output

- **Harness output.** The binary's stdout and stderr, and the output of
  every `go` command, are written to a log file (mode 0600) in the private
  directory. The event parser reads stdout as it is written. Nothing from
  the log is ever copied to the console, the bundle or the `--format json`
  document, and no error message quotes it.
- **Log size.** The log keeps at most 64 MiB. Beyond that, output is still
  read, so the harness never blocks, but it is discarded.
- **The private directory** is removed when every job's outcome is
  `cases_ran` with no failure entries. Otherwise it is kept, and its path is
  printed to stderr, once. The decision is made when a job does not pass
  cleanly, so a later failure (the bundle cannot be written, for example)
  still keeps the log and names it; replay then exits 1 if no refusal
  code applies. It is the only line on stderr that names a file.
  CI never uploads it.
- **Console (stdout).** One line per job: the job id, the outcome, the
  counts (`expected`, `run`, `failed`) and each failure entry's kind and
  published label. Then the bundle path and the exit code. No test message,
  log line, stack or seed byte appears.
- **`--format json`** writes one document matching a new closed schema,
  `schemas/fuzzmuster/v0/replay-output.schema.json`: `v`, `plan_digest`,
  `bundle` (the path as given to `--out`, not a resolved path) and
  `exit_code`. The document is written whenever a bundle is, including on an
  interrupt, so the schema closes `exit_code` to 0, 91, 93, 130 and 143. The
  per-job detail is in the bundle, and `verify --format json` reports it.

## Bundle

The bundle is written into a new temporary directory beside `--out`, then
renamed to `--out`. A crash leaves either no `--out` or a complete bundle,
plus possibly the temporary directory, whose name marks it as one.

There is one gap in the no-replace rule. A rename onto an existing empty
directory replaces it on POSIX. So if an empty directory appears at `--out`
between the check and the rename, it is replaced. Such a directory holds
nothing that could be lost, and the gap is accepted.

What the bundle contains:

- **Records.** Each record carries the same envelope fields as the v0
  fixtures (provenance, `produced_at`, classification). The classification
  is `1-confidential`, as for every v0 record: reviewing seeds does not make
  a campaign's metadata public, and `replay` has no authority to
  declassify. Publishing a bundle is the operator's decision.
- **Attempts.** There is one attempt record per job that started, with
  `attempt_n` 1, and the task and attempt ids derived from the plan digest
  (records-v0 identities).
  - The attempt carries `cases`, `worker_claims` and
    `observations.executions`. `worker_claims` holds the platform, the
    subject binary digest, the toolchain and the limits. Its `started_at`
    and `ended_at` are when the test binary started and when its group was
    reaped. Executions are `run`, or 0 when the evidence is unavailable.
  - The attempt has no `budget`, and no `findings`, `coverage`, `corpus` or
    `artifacts` keys.
- **Campaign.** There is one campaign record, with `host_check.status`
  `supported` and one disposition per job.
  - A job that started gets the state its outcome implies, `cases_complete`
    from its attempt and a pin to its attempt.
  - A job that never started, because an operator interrupt came first, is
    `not_started`, with reason `interrupted` and `cases_complete` false.
    This includes an interrupt during the job's snapshot preparation.
- **Bundle record.** A record-collection/v0 `set` of the campaign and its
  attempts, with closure claim `none`.
- **No `bodies/` directory**, because a replay attempt has no artifacts.

## Interrupts

The first SIGINT or SIGTERM is handled as follows:

1. It kills the process group of whatever is running.
2. During the run stage, it records the running job as `interrupted` and
   marks the remaining jobs `not_started`.
3. It writes the bundle and exits with the signal's code: 130 for SIGINT,
   143 for SIGTERM.

`verify` then reports that bundle as 93 when it carries no `fail` entry,
or 91 when a case failed before the interrupt. `replay --help` states both
the shell exit and that verdict.

Before the run stage, it kills the running `go` command's group, writes no
bundle and exits with the signal's code.

After the last job, while the bundle is written and checked and the report
is printed, a signal stops nothing: the bundle is complete, and `replay`
still exits with the signal's code. A JSON document already written then
states the code as it was when written.

A second signal during the bundle write exits immediately. That leaves no
`--out`, though the temporary directory may remain.

## Tests

- **Golden runs.**
  - Each test writes a small Go module into a temporary directory, with a
    project file whose `go-native` profile pins the running Go toolchain.
    It then derives a plan and runs `replay`.
  - A test-only option lets the golden runs share one warmed build cache,
    to keep the suite's build time bounded. It is not a flag.
  - The cases, each with its exact expected outcome:
    - complete: `cases_ran`, exit 0;
    - `expected_cases` one higher than the harness runs:
      `case_count_differs`, 93;
    - a seed file changed after planning: `seeds_changed`, with the binary
      not run, 93;
    - a failing seed: `fail` with label `seed#N`, 91;
    - a panicking seed: `harness_aborted`, with a `fail` for that seed, 91;
    - an `os.Exit(1)` inside a case, and an `os.Exit(0)` inside a case
      (their streams differ): `harness_aborted`, 91, for both;
    - a `TestMain` that exits 0 before running: `evidence_unavailable`, one
      unlabelled `fail`, 91;
    - `f.Skip` in the fuzz function: `case_count_differs` with `run` 0, 93;
    - `t.Parallel()` cases with a deadline: `deadline`, 93. Go resumes
      the paused seed cases before the deadline can fall between them, so
      the entry is labelled with the resumed case in flight;
    - a harness that restores write permission and changes a seed file
      during the run, with a failing case: `seeds_changed`, its `fail`
      entry kept, no in-flight entry, 91;
    - more than 1,000 failing seeds: 1,000 entries, with `failed` the full
      count, 91;
    - failing corpus files, whose case names are their file names: their
      labels withheld;
    - a target that sleeps past a short deadline: `deadline`, with an entry
      for the in-flight seed, 93;
    - a deadline while adding seeds: `deadline`, with an unlabelled entry,
      93;
    - a harness that `f.Fatal`s because a file is not among its declared
      seeds: `evidence_unavailable`, 91;
    - output without a final newline before every event: `cases_ran`, 0;
    - a module with a dependency through a local `replace`: `cases_ran`, 0;
    - a module with a vendored dependency, an empty module cache and
      `GOPROXY=off`: `cases_ran`, 0, with `go mod verify` not run.
  - A seed file name cannot contain `#` (the plan's name rule), so a
    corpus file can neither repeat nor mimic an `f.Add` case name. Repeated
    names, `seed#`-like corpus names, and a deadline or an interrupt with
    unavailable evidence are therefore tested on recorded streams and in
    the classifier property test, not as golden runs.
  - Every golden run asserts that `replay`'s exit code equals `verify`'s for
    the written bundle. It also compares each attempt's `result`,
    `outcome_code` and `cases` with expectations written by hand.
- **Classifier property test.** The outcome classifier is a pure function
  of the stream facts (the final line, the exit status, a kill or
  interrupt, the case in flight, the last case verdict, the counts, the
  failed cases, a repeated name) and the seed hashes. A table-driven test
  enumerates every combination of those facts. It asserts that each result
  is accepted by verify's check 11 and is the row the table names.
- **Hygiene.**
  - The failing, panicking and deadline harnesses print a marker string,
    with their input bytes, to stdout and stderr, and panic with the marker.
  - The tests assert that neither the marker nor the input bytes appear in
    `replay`'s stdout, its stderr, the bundle or the JSON document, and that
    the log exists only in the kept private directory.
- **Interrupt.** A test sends SIGINT to a `replay` subprocess while a target
  sleeps. It asserts:
  - exit 130;
  - a bundle that verifies as 93;
  - an `interrupt` entry;
  - the not-started jobs;
  - that no process from the group survives.

  Another interrupts after a case has failed, and asserts exit 130 with a
  bundle that verifies as 91. A further test interrupts the build stage and
  asserts that no `go` process survives and no `--out` exists.

- **Refusals.** One test for each of the following, each asserting that no
  `--out` exists afterwards and that stdout is empty, with and without
  `--format json`:
  - 64;
  - 51;
  - 60: not a replay plan, wrong adapter, no deadline control, project
    digest mismatch, or an embedded seed;
  - 54;
  - 21;
  - 24: toolchain differs, platform differs, an uncheckable control, a
    `GOPROXY` with credentials, or the private directory inside a checkout;
  - 92.
- **Windows.** The Windows cells assert that a plan requiring
  `worker_deadline_kill`, pinned to the running toolchain, exits 24 because
  of the control.

## CI

- **The example's project files.** The contract fixtures keep
  `examples/toygo/fuzzmuster.yaml` and its go1.26.9 pin unchanged. A second
  committed project file, `examples/toygo/fuzzmuster.ci.yaml`, carries the
  same targets and a replay profile pinned to the toolchain CI installs. A
  CI step checks that pin against the workflow's toolchain, so a toolchain
  bump changes one line and no fixture. A Go test asserts that both files
  declare the same `targets`, so drift fails locally. The file's header
  comment says its name has no special meaning: any file works with
  `--project`.
- **Replay.** On the Linux and macOS cells, CI runs `plan` with
  `--project examples/toygo/fuzzmuster.ci.yaml` and the commit under test,
  then `replay`. It uploads the plan and the bundle, and never the private
  directory or any log.
- **Offline verify.** A separate job, on another runner, builds fuzzmuster
  and derives its own plan from the same commit. It then runs `verify` on
  each cell's bundle inside a `docker run --network none` step, and expects 0.
