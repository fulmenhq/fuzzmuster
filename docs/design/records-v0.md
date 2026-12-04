# Records v0: project file, plan and result

Status: draft. `init`, `doctor`, `plan` (mutate and replay profiles),
`replay` (go-native targets, Linux and macOS) and `verify` are implemented;
`run` is not yet. The schemas are in [`schemas/fuzzmuster/v0/`](../../schemas/fuzzmuster/v0/), the
fixtures in [`testdata/fixtures/v0/`](../../testdata/fixtures/v0/) and the
synthetic project in [`examples/toyparse/`](../../examples/toyparse/).

fuzzmuster reads one hand-written file and writes two kinds of document:

| Document                         | Written by                                     | Trusted by                                                         |
| -------------------------------- | ---------------------------------------------- | ------------------------------------------------------------------ |
| Project file (`fuzzmuster.yaml`) | The maintainer, checked in                     | Everyone who reviews the repository                                |
| Plan (`*.plan.json`)             | `fuzzmuster plan`, then reviewed               | The person who verifies a result; they keep their own copy         |
| Result bundle (a directory)      | `fuzzmuster run` or `replay`, then a collector | Nobody, until `fuzzmuster verify` checks it against a trusted plan |

## Three separate facts

`verify` reports three facts about a bundle, independently:

- **Validity.** The bundle is intact and consistent with the trusted plan:
  every pinned record is present and matches its digest, every bundled body
  matches its digest, every record names the trusted plan, every required job
  has exactly one disposition, and the attempt records do not contradict each
  other or the disposition that cites them.
- **Completeness.** Every required job reached its planned budget, or for a
  replay plan, ran every expected case against the pinned seeds.
- **Observations.** What the attempts reported: findings, executions and
  coverage, each with the engine, unit and subject build that produced it.

A bundle can be valid and incomplete, and still hold a finding. Example: three
jobs, two reached their budget and one of them found a crash, and the third
was interrupted when its host was lost. That bundle is valid, it is
incomplete, and the finding is reported. A finished budget is a bounded
observation. It never means that no defects remain.

When a bundle is invalid, completeness and observations are reported as
`not_assessed`: nothing in an invalid bundle is relied on.

## Identities and digests

| Item            | Definition                                                                                                                          | Source                                 |
| --------------- | ----------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------- |
| Digest          | `sha256:` and 64 lowercase hex digits                                                                                               | durable-record/v1 `$defs.digest`       |
| Document digest | SHA-256 over the RFC 8785 (JCS) bytes of the JSON document                                                                          | durable-record/v1 revision digest rule |
| Byte digest     | SHA-256 over the exact bytes of a file                                                                                              | durable-record/v1 `bodyRef.digest`     |
| Plan digest     | Document digest of the plan                                                                                                         | local, as above                        |
| Task id         | `sha256(JCS({"authority": A, "invocation_key": K, "v": 0}))`, with `A` = `fuzzmuster-plan-` + the plan digest hex, `K` = the job id | durable-runner/v0 task identity        |
| Attempt id      | `sha256(JCS({"attempt_n": N, "task_id": T, "v": 0}))`                                                                               | durable-runner/v0 attempt identity     |
| Duration        | Fixed-unit ISO 8601 subset (`PT10S`, `PT1H`, `P1D`)                                                                                 | durable-runner/v0 `$defs.duration`     |
| Instant         | UTC with exactly six fractional digits (`2026-11-26T09:00:00.000000Z`)                                                              | durable-record/v1 `$defs.instant`      |

A retry of a job gets the next attempt number under the same task id, so the
plan digest is an input to every attempt identity. Running the same plan again
continues the same tasks; changing the plan starts new ones. Operators should
know the consequence: two independent runs of the same plan, started without
seeing each other's attempts, both produce attempt 1 of each task. Collecting
them into one bundle is an `attempt_conflict`. Run a plan from one place, or
change the plan (for example its budget) for an independent run.

## Bundle layout

A result bundle is a directory:

```text
bundle.json          one durable-record/v1 record carrying a record-collection/v0 set
records/<hex>.json   one durable-record/v1 record per member, named by its digest hex
bodies/<hex>         optional bytes for a body reference, named by its byte digest hex
```

The members are one campaign record and the attempt records it cites, plus
any earlier attempts it retains. The collection's `closure_claim` is `none`:
under record-collection/v0 a `complete_at_write` claim needs resolver
evidence from the time of writing, which a file bundle does not carry. A later
offline read establishes only that every pin resolves now. Required
membership is checked against the trusted plan instead.

A body in `bodies/` is either a public artifact or the ciphertext of an
encrypted one. A private artifact that is not encrypted appears only as a
digest, a length and a media type, never as bytes.

Encryption uses the durable-record/v1 `bodyRef.encryption` fields. For an
encrypted body the digest, length and media type describe the ciphertext.
`key_ref` names the key-custody record; the key never appears in a bundle.
`verify` never decrypts and does not interpret `scheme`. Encryption is
required on:

- a finding's `input` and `minimized`, and on artifacts with the role
  `finding_input` or `finding_minimized` (schema);
- the final corpus manifest, `observations.corpus` and every
  `corpus_manifest` artifact, when the plan's profile mode is `mutate`
  (check 13).

A `mutate` profile never has an artifact with public custody (check 13). A
`replay` attempt has no artifacts at all (see Replay). Reviewed seeds are pinned by the seed manifest and are
not covered by these rules.

Streams and record ids:

| Record   | Stream                | Record id                    | Payload contract                   |
| -------- | --------------------- | ---------------------------- | ---------------------------------- |
| Bundle   | `fuzzmuster.bundle`   | `bundle-<plan digest hex>`   | `contract: record-collection/v0`   |
| Campaign | `fuzzmuster.campaign` | `campaign-<plan digest hex>` | `contract: fuzzmuster-campaign/v0` |
| Attempt  | `fuzzmuster.attempt`  | `attempt-<attempt id hex>`   | `contract: fuzzmuster-attempt/v0`  |

An attempt record is written once (revision 1). When a later collection adds
a retry, the campaign and bundle records get a new revision that supersedes
the previous one.

## Verification rules

`verify <bundle> --plan <trusted plan>` reads only local files and never uses
the network. The trusted plan is the operator's own file: `--plan` follows a
symbolic link to it, and what it names must be a regular file within 16 MiB.
The bundle is the untrusted input, and no link in it is followed. `verify`
checks, in this order, and reports every problem it finds:

1. `bundle.json` is a valid durable-record/v1 record whose payload is a valid
   record-collection/v0 `set` (canonical order, `member_count`, no repeats)
   (`bundle_invalid`).
2. Each member resolves to `records/<hex>.json` whose recomputed digest equals
   the pin (`member_unresolved`, `member_digest_mismatch`).
3. Each member is a valid durable-record/v1 record with a known payload
   contract and a valid payload (`record_invalid`).
4. Each bundled body matches its byte digest and length
   (`body_digest_mismatch`). Each bundled body is referenced by at least one
   member artifact (`body_unreferenced`), and every member artifact that
   references it is public or encrypted (`body_not_encrypted`). An absent
   body is counted as withheld, not reported as a problem.
5. Exactly one campaign record, naming the trusted plan digest
   (`campaign_missing`, `campaign_duplicate`, `plan_mismatch`).
6. Every attempt names the trusted plan digest and a job in it, and its task
   id and attempt id recompute (`plan_mismatch`, `job_not_in_plan`,
   `identity_mismatch`).
7. Every required job has exactly one disposition, and no disposition names a
   job outside the plan (`disposition_missing`, `disposition_duplicate`,
   `job_not_in_plan`).
8. Every attempt a disposition cites, as its supplying attempt or as an
   earlier attempt, is a member and belongs to that disposition's job and
   task. The disposition's state, reason and `budget_reached` equal the
   supplying attempt's `result`, `outcome_code` and `budget.reached`
   (`disposition_attempt_mismatch`).
9. Two attempt records with the same attempt id or the same attempt number
   for one task are a conflict that cannot be reconciled
   (`attempt_conflict`).
10. Every attempt member is cited by exactly one disposition, so membership
    and citations agree before anything is counted (`attempt_not_cited`). A
    record already reported in a conflict is not reported again here.
11. Each attempt's planned budget equals the trusted plan's budget for its
    job, and `budget.reached` is true exactly when `budget.used` is at least
    the planned budget (`budget_mismatch`). Two worker-supplied flags that
    agree with each other are not enough.
12. Every required control in the plan appears in each attempt's reported
    limits with a value at least as strict (`limit_not_demonstrated`). This
    check is consistency only: limits are worker claims.
13. When the trusted plan's profile mode is `mutate`, no artifact has public
    custody (`public_custody_in_mutate`), and the final corpus manifest is
    encrypted (`encryption_missing`).

The problem codes that come from record-collection/v0 keep its spelling.

What each check covers beyond the one-line rule:

- Check 1 admits only `bundle.json`, `records/<hex>.json` and
  `bodies/<hex>`, as regular files with lowercase hex names; links are never
  followed. Any other entry, a record file that no member pins, or a bundle
  over the size limits is `bundle_invalid`. A file that is no longer the one
  the listing admitted when it is read (another file, another size, not a
  regular file, a file that can no longer be opened for any reason, or a path
  or directory that is no longer the listed entry after it is opened) also
  makes the bundle invalid; no read goes past the listed size, and each file
  is read once. On Windows the listing carries no file identity, so the same
  file means the same type, size and modification time. The bundle record is in stream `fuzzmuster.bundle`, its collection is
  a `set` with closure claim `none` that pins each digest at most once (one
  record file can match only one pin), and its record id names the plan of
  the campaign it collects (`bundle-<hex>`). An invalid bundle is reported as
  `bundle_invalid` alone, because its membership cannot be trusted.
- Every JSON document is admitted only within a bounded subset before it is
  canonicalised: I-JSON with no duplicate member names, where every number is
  an integer literal within ±(2^53 − 1), within the size limit for its kind.
  A member file outside that subset or limit has no digest to compare, and is
  `record_invalid` (check 3); a missing file is `member_unresolved`, and an
  admitted file whose digest differs from its pin is `member_digest_mismatch`.
  A trusted plan outside the subset or its schema is a command error, not a
  report.
- Check 3 also holds a member to its pin (stream, record id, revision) and to
  the stream and record id table above. Attempts are revision 1. A
  superseding revision names the revision exactly one before it. Members are
  campaign or attempt records only.
- Check 6 also recomputes each disposition's task id; a mismatch is
  `identity_mismatch` against the campaign record.
- Check 3 also refuses an attempt that repeats a `finding_id`.
- Check 8 also refuses a disposition that cites a pin that is not a member,
  or the same attempt twice. A citation of a member already reported is not
  judged again; the disposition's other citations and its state still are. Check 10 counts a citation only from a
  disposition of the attempt's own job and task, and does not report an
  attempt already reported for a conflict, a plan, job or identity mismatch,
  or whose job's disposition is missing or duplicated.
- Checks 7, 8 and 10 need exactly one campaign naming the trusted plan.
  `campaign_duplicate` is reported once per campaign record.
  `campaign_missing` and `body_unreferenced` are not reported while any
  member could not be read, since that member may be the campaign or the
  reference. Bodies that are referenced are still checked.
- `body_digest_mismatch` names the first referencing record and no job: the
  bytes may be shared across jobs.
- Durations are compared as exact integer microseconds (durable-runner/v0),
  not as strings.

Reporting rules, so that one fault yields one problem:

- A member that is unresolved, fails its digest or is not a valid record is
  reported once. Checks that need its content are skipped.
- A record that names a different plan is reported once as `plan_mismatch`.
  Its identities, citations, budget, limits and custody are not checked
  against the trusted plan.
- `body_not_encrypted` is reported once per body, against the first
  referencing member whose reference is private and not encrypted. `body_unreferenced` is a body that no member artifact
  references; the problem names it by its byte digest (`body`), carries no
  record id, and comes last within check 4, by digest.
- `public_custody_in_mutate` and `encryption_missing` are reported once per
  attempt record.
- Problems are listed in check order. Within one check they are sorted by job
  id, then record id; a campaign problem comes before attempt problems.
- `bodies_withheld` counts the distinct body digests referenced by member
  artifacts whose bytes are not in `bodies/`.

Completeness, for a valid bundle: a required job is complete when its
supplying attempt succeeded and its budget is reached by check 11, that is,
measured against the trusted plan.

What the observations contain, for a valid bundle:

- Findings from every cited attempt, including earlier attempts that were
  later retried. A finding is never dropped because its attempt was replaced.
  `finding_id` is unique only within its attempt, so every reported finding
  carries its `attempt_id`. Findings are listed by job id, then attempt
  number, then finding id.
- For each job, executions and the last coverage sample from the attempt that
  supplied its disposition, with that attempt's id and its reported subject
  binary digest, so every metric names the build that produced it. Jobs that
  never started are not listed.
- Every observation is labelled `basis: worker_claim`.

What a verified bundle establishes: the records are mutually consistent and
consistent with the plan the verifier trusts. Internal digest consistency
does not authenticate the collector: anyone who can write a bundle can write a
consistent one. It also does not establish that a particular host ran a
particular binary. Platform, limits, toolchain and binary digest are labelled
as worker claims in every report.

## Exit codes

The exit code reports the first fact that is not clean, in this order. The
codes come from the Fulmen exit-code catalog as supplied by gofulmen v0.3.6
(`foundry` package); the Go code uses those constants, never literals. Some
codes carry a narrower local meaning here, stated in the table:

| Order | Condition                     | Code                       | Local meaning                                                      |
| ----- | ----------------------------- | -------------------------- | ------------------------------------------------------------------ |
| 1     | Bundle invalid                | 63 `EXIT_DATA_CORRUPT`     | At least one validity problem                                      |
| 2     | Valid, at least one finding   | 91 `EXIT_TEST_FAILURE`     | An attempt reported a finding                                      |
| 3     | Valid, no finding, incomplete | 93 `EXIT_TEST_INTERRUPTED` | No finding, and at least one required job did not reach its budget |
| 4     | Valid, complete, no finding   | 0 `EXIT_SUCCESS`           |                                                                    |

`run` returns 24 `EXIT_ENVIRONMENT_INVALID` when the host cannot demonstrate a
required control, and writes a bundle whose jobs are all `not_started` with
reason `unsupported_host`. That bundle verifies as valid and incomplete (93).
A missing toolchain or engine is 21 `EXIT_MISSING_DEPENDENCY`, not 24.

The exit code is a summary for shells. Automation should read the verify
report (`--format json`), which states each fact separately, rather than infer
them from the code alone.

## Field mapping

Every field of the project file, plan, campaign and attempt documents, marked
with the contract it comes from or why it is local. Record contracts are pinned to
3leaps Crucible v0.2.14 and exit codes to gofulmen v0.3.6; the schemas used directly are copied unedited into
[`schemas/third_party/crucible/`](../../schemas/third_party/crucible/).

### Project file (`fuzzmuster.yaml`)

All local: the project file is product configuration, versioned with the tool.

| Field                               | Source                     | Notes                                                                 |
| ----------------------------------- | -------------------------- | --------------------------------------------------------------------- |
| `version`                           | local                      | Project file format, `0`                                              |
| `project`                           | local                      | Project name                                                          |
| `targets[].name`                    | local                      | Target name, unique in the file                                       |
| `targets[].adapter`                 | local                      | `cargo-fuzz` or `go-native`                                           |
| `targets[].path`                    | local                      | Repository-relative directory of the fuzz package                     |
| `targets[].entry`                   | local                      | cargo-fuzz target name or Go `Fuzz` function                          |
| `targets[].seeds`                   | local                      | A seed directory, or a list of seed files and directories; see Replay |
| `targets[].expected_cases`          | local                      | Cases the harness runs, as reviewed; replay plans need it             |
| `profiles.<name>.mode`              | local                      | `replay` (never mutates) or `mutate`                                  |
| `profiles.<name>.targets`           | local                      | Optional subset of target names                                       |
| `profiles.<name>.platform`          | local                      | Required `os` and `arch`                                              |
| `profiles.<name>.toolchain`         | local                      | Required toolchain and sanitizer                                      |
| `profiles.<name>.budget.per_target` | durable-runner/v0 duration | Grammar only                                                          |
| `profiles.<name>.requires[]`        | local                      | Required controls; see the control vocabulary below                   |

Worker addresses, credentials and private storage locations never appear in
the project file. They belong to operator configuration.

### Plan

| Field                                                | Source                     | Notes                                                         |
| ---------------------------------------------------- | -------------------------- | ------------------------------------------------------------- |
| `v`, `kind`                                          | local                      | `0`, `fuzzmuster.plan`                                        |
| `project.name`                                       | local                      | From the project file                                         |
| `project.file_digest`                                | durable-record/v1 digest   | Byte digest of the project file                               |
| `source.vcs`, `source.revision`                      | local                      | Subject revision; no contract carries a VCS pin               |
| `profile.name`, `profile.mode`                       | local                      |                                                               |
| `platform.os`, `platform.arch`                       | local                      |                                                               |
| `platform.image_digest`                              | durable-record/v1 digest   | Optional; the platform-specific OCI image digest              |
| `toolchain.*`                                        | local                      | Adapter, adapter version, engine, toolchain, sanitizer        |
| `required_controls[]`                                | local                      | Required controls with their values                           |
| `budget.per_job`, `budget.total`                     | durable-runner/v0 duration | Grammar only                                                  |
| `jobs[].expected_cases`                              | local                      | Replay only, in place of `jobs[].budget`; see Replay          |
| `jobs[].job_id`                                      | local                      | Becomes the durable-runner invocation key                     |
| `jobs[].target`, `jobs[].entry`                      | local                      |                                                               |
| `jobs[].required`                                    | local                      | A required job without a disposition makes the bundle invalid |
| `jobs[].budget`                                      | durable-runner/v0 duration | Grammar only                                                  |
| `jobs[].seeds.manifest_digest`, `jobs[].seeds.count` | durable-record/v1 digest   | Document digest of the seed manifest; see below               |

A plan is not a durable-runner task definition: it has no task-kind pin,
outcome mapping or retry policy, so `task_spec_digest` is not used. The plan
digest takes its place as the authority namespace of the task id, and the
plan digest is never called a `task_spec_digest`. The use case is sent to the
durable-runner owner as feedback.

### Campaign payload (`contract: fuzzmuster-campaign/v0`)

| Field                                                                                                                              | Source                                                 | Notes                                                                                                                       |
| ---------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------- |
| Envelope (`v`, `stream`, `record_id`, `revision`, `supersedes`, `payload_contract`, `provenance`, `produced_at`, `classification`) | durable-record/v1 record                               | Unchanged meaning                                                                                                           |
| `v`                                                                                                                                | local                                                  | Payload version `0`                                                                                                         |
| `plan_digest`                                                                                                                      | durable-record/v1 digest                               | Must equal the trusted plan's digest                                                                                        |
| `host_check.status`                                                                                                                | local                                                  | `supported` or `unsupported`                                                                                                |
| `host_check.missing[]`                                                                                                             | local                                                  | Required controls the host could not demonstrate                                                                            |
| `jobs[].job_id`                                                                                                                    | local                                                  |                                                                                                                             |
| `jobs[].task_id`                                                                                                                   | durable-runner/v0 task identity                        | Recomputed by `verify`                                                                                                      |
| `jobs[].state`                                                                                                                     | durable-runner/v0 attempt `result`, plus `not_started` | `succeeded`, `failed`, `cancelled`, `abandoned`; `not_started` is local because a task that never ran has no attempt result |
| `jobs[].reason`                                                                                                                    | durable-runner/v0 `outcome_code` grammar               | Local vocabulary, for example `budget_reached`, `finding_stop`, `host_lost`, `unsupported_host`; for replay, see Replay     |
| `jobs[].budget_reached`                                                                                                            | local                                                  | Collector's copy of the attempt flag; `verify` recomputes completeness from the trusted plan                                |
| `jobs[].cases_complete`                                                                                                            | local                                                  | Replay only, in place of `budget_reached`; see Replay                                                                       |
| `jobs[].attempt`                                                                                                                   | durable-record/v1 pin                                  | The attempt that supplied the disposition                                                                                   |
| `jobs[].earlier_attempts[]`                                                                                                        | durable-record/v1 pin                                  | Retained earlier attempts                                                                                                   |

### Attempt payload (`contract: fuzzmuster-attempt/v0`)

| Field                                  | Source                                   | Notes                                                                                                                                                      |
| -------------------------------------- | ---------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Envelope                               | durable-record/v1 record                 | Revision 1 only                                                                                                                                            |
| `v`                                    | local                                    | Payload version `0`                                                                                                                                        |
| `plan_digest`                          | durable-record/v1 digest                 |                                                                                                                                                            |
| `job_id`                               | local                                    |                                                                                                                                                            |
| `task_id`, `attempt_n`, `attempt_id`   | durable-runner/v0 identities             | Recomputed by `verify`                                                                                                                                     |
| `result`                               | durable-runner/v0 attempt `result`       | `succeeded`, `failed`, `cancelled`, `abandoned`                                                                                                            |
| `outcome_code`                         | durable-runner/v0 `outcome_code` grammar | Local vocabulary                                                                                                                                           |
| `budget.planned`, `budget.used`        | durable-runner/v0 duration               | Grammar only                                                                                                                                               |
| `budget.reached`                       | local                                    |                                                                                                                                                            |
| `cases`                                | local                                    | Replay only, in place of `budget`: expected, seed manifest digest, evidence, run, failed, complete, failure entries; see Replay                            |
| `worker_claims.platform`               | local                                    | Reported by the worker; labelled as a claim                                                                                                                |
| `worker_claims.subject_binary`         | durable-record/v1 digest                 | Byte digest of the fuzz binary; a claim. Required, so every metric names its build                                                                         |
| `worker_claims.toolchain`              | local                                    | A claim                                                                                                                                                    |
| `worker_claims.limits[]`               | local                                    | Control, value, `enforced_by`; a claim                                                                                                                     |
| `worker_claims.started_at`, `ended_at` | durable-record/v1 instant                | A claim, like `produced_at`                                                                                                                                |
| `observations.executions`              | local                                    | Engine-reported count                                                                                                                                      |
| `observations.coverage[]`              | local                                    | `engine`, `unit`, `at` (elapsed duration), `value`. Engine coverage stays local; coverage-attestation/v0 is a proposed external assessment and is not used |
| `observations.corpus`                  | durable-record/v1 `bodyRef`              | Final corpus manifest, by digest only; encrypted in a `mutate` profile                                                                                     |
| `observations.findings[]`              | local, with durable-record/v1 `bodyRef`  | See below                                                                                                                                                  |
| `artifacts[]`                          | durable-record/v1 `bodyRef`              | `role` and `custody` are local; finding roles are encrypted                                                                                                |

### Findings

| Field        | Source                                 | Notes                                                                                                                                    |
| ------------ | -------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| `finding_id` | local                                  | Unique within the attempt                                                                                                                |
| `kind`       | local                                  | `crash`, `timeout`, `out_of_memory`, `leak`, `slow_input`                                                                                |
| `input`      | durable-record/v1 `bodyRef`, encrypted | Digest, length and media type of the ciphertext. The plaintext is never in a bundle; a body bundled for this reference is the ciphertext |
| `minimized`  | durable-record/v1 `bodyRef`, encrypted | Optional                                                                                                                                 |
| `first_seen` | durable-runner/v0 duration             | Elapsed time into the attempt                                                                                                            |

A finding never carries the input, a dump, a stack trace or a log excerpt.
A replay failure is not a finding. Its public output, in public CI, is the
target, the failure kind and the label when one is published (see Replay).

### Not used in v0

| Contract                             | Why                                                                                                                       |
| ------------------------------------ | ------------------------------------------------------------------------------------------------------------------------- |
| durable-runner/v0 transition records | v0 records the attempt result, not the transition history. A runner that keeps transitions can add them as members later  |
| durable-runner/v0 task definition    | See the plan section above                                                                                                |
| process-run/v0                       | Live progress is optional and not part of a result                                                                        |
| data-acquisition/v0                  | Seeds are local and pinned by content manifest; data-acquisition applies when a corpus is acquired from a governed source |
| coverage-attestation/v0              | Proposed, not ratified                                                                                                    |

## Control vocabulary

| Control                    | Value       | Meaning                                                                                                                                                         |
| -------------------------- | ----------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `engine_input_timeout`     | `duration`  | The engine aborts an input that runs longer (libFuzzer `-timeout`)                                                                                              |
| `engine_rss_limit`         | `mebibytes` | The engine aborts when resident memory exceeds the limit (libFuzzer `-rss_limit_mb`)                                                                            |
| `memory_ceiling`           | `mebibytes` | A hard ceiling enforced when an allocation happens: a container or VM memory controller with swap off, one worker per ceiling                                   |
| `worker_deadline_kill`     | `duration`  | At the deadline the worker is killed from outside the call; the record keeps a `deadline` entry, labelled with the in-flight case when known, but no input body |
| `outputs_outside_worktree` | none        | Corpus, cache and findings are written outside the source checkout                                                                                              |

A required control is either demonstrated on the host or the run does not
start. `enforced_by` in an attempt records what enforced each control:
`engine`, `kernel`, `vm` or `supervisor`.

## Seed manifest

A seed directory is pinned by the document digest of its manifest
([`seed-manifest.schema.json`](../../schemas/fuzzmuster/v0/seed-manifest.schema.json)):

```json
{ "v": 0, "entries": [{ "path": "a.txt", "digest": "sha256:…", "length": 12 }] }
```

Entries are sorted by `path` (a forward-slash path relative to the seed
directory). Only regular files are included.

## Deriving a plan

`plan --profile <name> --out <plan.json>` derives a plan from the project
file, one profile, the seed directories of its targets and a revision. The
same inputs always give the same plan digest. The digest is the contract: a
run and `verify` are bound to it, and the bytes of the written file
(indentation, key order) are not.

- **Project root.** Target paths and seeds resolve against the project
  root: the project file's directory, or the directory `--root` names on
  `doctor`, `plan` and `replay` when the file is kept outside the tree. The
  root is not recorded: a plan is bound to the project file's bytes and to
  seed manifests with relative paths, so it holds wherever the tree is
  checked out. Nothing checks that the tree at the root is the plan's
  revision. Seeds must be inside the root; seeds kept beside a project file
  outside the tree are not reachable in v0. When `--root` is not given and
  the project file's directory holds none of the target paths, a missing
  seed directory refusal says to pass `--root`.
- **Profile.** v0 plans cover a `mutate` profile with a `platform` and a
  `toolchain`, and a `replay` profile with a `toolchain` and a
  `worker_deadline_kill` requirement (see Replay). A
  profile missing what its mode needs, and a profile whose targets use more
  than one adapter, are refused, with every gap in the profile listed in
  one refusal. The
  toolchain must name exactly the adapter's toolchain (`rust` for
  `cargo-fuzz`, `go` for `go-native`); its value becomes
  `toolchain.toolchain`.
- **Toolchain.** The engine follows from the adapter (`cargo-fuzz` →
  `libfuzzer`, `go-native` → `go-fuzz-native`). `adapter_version` is
  recorded only when given with `--adapter-version`; fuzzmuster does not
  detect it.
- **Jobs.** One job per selected target (the profile's `targets`, or every
  target), sorted by `job_id`, which is the target name. Every job is
  `required: true`.
- **Controls.** The profile's `requires`, sorted by control name; a control
  named twice is refused.
- **Budget.** Every job, and `budget.per_job`, get the profile's
  `per_target`, or the `--budget` override. `budget.total` is that budget
  times the number of jobs, computed in exact integer microseconds, refused
  past the durable-runner ceiling (2^53 − 1 microseconds), and written as one
  component in the smallest unit the per-target budget uses: `PT1H` × 3 is
  `PT3H`, `PT30M` × 3 is `PT90M`, `PT1H30M` × 3 is `PT270M`. An override does
  not change `project.file_digest`, which is always the byte digest of the
  project file as read.
- **Seeds.** Each job's manifest is built from its target's seed directory,
  or from its list of seed files and directories (see Replay), relative to
  the project root. The seed directory and every
  directory on the way to it must be a real directory; below it, entries are
  walked recursively, and a link or special file is refused, not skipped.
  Every path must be a `relPath` (no segment starting with `.`), so a file
  such as `.gitkeep` is refused. Every directory and file is opened without
  following a link and without blocking on a FIFO, and it and every
  directory above it must still be the entries that were listed, none of
  them a link; a seed is read up to its listed size only, and one that
  changes size or modification time while it is read is refused. On
  Windows, where a listing carries no file identity, a seed is the same file
  when it has the same type, size and modification time, and a directory
  is the same when it is still a directory. A seed directory shared by
  several targets is read once. A target without `seeds` gets the empty
  manifest; a declared directory that does not exist is refused.
  `--seed-manifests <dir>` also writes each manifest as `<job_id>.json`; the
  plan is the same either way.
- **Revision.** `--revision` is required: a full lowercase commit id (40 or
  64 hex digits), recorded as `source.revision`. It is asserted by the
  caller. `plan` does not run git and does not check the checkout against
  it; from a clean git checkout, pass `--revision "$(git rev-parse HEAD)"`.
- **Limits.** The seed walk visits at most 100,000 files and directories and
  reads at most 1 GiB of seed bytes per plan; a seed directory nests at most
  32 levels and holds at most 100,000 files, the manifest's limit.
  Directories are listed in bounded batches, and a file is never read past
  its listed size.

`--out` and any manifest file are never replaced. Every output is first
written to a temporary file in its directory; only when all are written is
each linked into place, in one step that fails if the name exists. If a link
fails because another writer took the name in the meantime, the outputs this
run already linked are named in the error and left in place: removing a file
by name cannot be made safe against a concurrent writer. Two outputs in one
directory, however it is reached, whose names differ at most in case, are
refused before anything is written. An output has the mode any new file of
the user's gets: 0666 less the umask. The plan is the file `verify` trusts,
so keep it where only its owner can change it.

## Replay

A `replay` profile runs the reviewed seeds through each target's native
harness once, with no mutation. It is the profile meant for public CI. Its
plan, attempts and dispositions follow the rules above, except where this
section says otherwise. What counts as done is not a budget: it is whether
every case the reviewer expected ran against the pinned seeds.

- **Seeds as sources.** A target's `seeds` is either one directory, as
  above, or a list of files and directories (`relPath`, at most 64). The list
  form exists because a harness often builds its cases from files that are
  not a seed directory, such as a JSON Lines file of conformance vectors with
  each line used several times. Its manifest lists every regular file under
  each source, with the same walk rules and limits. Entry paths are relative
  to the project root, sorted. A source inside another, or two
  sources naming one file or directory, are refused: first as strings in the
  project file, then by file identity, so a file system that folds case (or
  a hard link) cannot list a file twice on one host and refuse it on
  another. The one-directory form keeps paths relative to that
  directory, so existing manifests and plans do not change. A list holding
  one directory is a different manifest from the same directory given as a
  string.
- **Expected cases.** `targets[].expected_cases` is the number of cases the
  target's harness runs over those sources, as reviewed (1 to
  1,000,000). A replay plan refuses a target without it. It is declared,
  not derived: the plan stays a function of files, and a reviewer sees the
  number. A harness that builds cases from its sources (one per line per
  option, say) can run a different number of cases than there are seed
  files. Only the count says what "every case" means.
- **Plan.** A replay profile needs a `toolchain`, which names the adapter's
  toolchain as for mutate. `platform` is optional: a replay plan without one
  runs on any platform. Each attempt then reports the platform it ran on,
  so a replay result holds for one bundle on one platform. The plan has no
  `budget`, and its jobs carry `expected_cases` in place of one; the plan
  schema makes these mode-specific. Controls are carried as declared;
  `worker_deadline_kill` is the per-target deadline. A new replay is
  admitted only when its plan requires it: `plan` refuses a replay profile
  without it (60), and `replay` checks the plan it is given independently
  (60), before any build or bundle output. A requirement the host cannot
  enforce is 24. This is admission for new replays only: `verify` still
  reads a bundle under the plan it was written for. A target without seeds
  is allowed. Its manifest is empty, so only the count and the test binary
  pin its cases. The binary digest names the executable bytes, and the
  project and seed digests name their own inputs; none of them proves that
  the binary was built from the plan's asserted revision.
- **Seed digest.** `cases.seed_manifest_digest` is the manifest of the seed
  files as the harness read them. The worker copies the sources to a private
  snapshot, hashes the copy, runs the harness from that same copy, and
  hashes it again afterwards. Either hash differing from the plan's is
  `seeds_changed`, and that outcome then takes precedence over every other;
  the attempt reports the digest that differed, the first if both did.
  A readable but changed manifest is reported as its measured digest. When
  the worker cannot read the manifest at all (a missing source, or a link
  or special file where the plan saw a file), it reports the fixed value
  `sha256:ff29f858a7fd2a9adea287b772ed277b43e448d95da77d1b55ef33508c1429b0`,
  the digest of the JCS document `{"unreadable":true,"v":0}`, which no
  manifest can equal; it means the worker could not measure the manifest,
  and the outcome is `seeds_changed`.
  It is a worker claim, not a content attestation. `verify` compares it with
  the plan and never reads seed files, so a worker that copies the plan's
  digest verifies. A reviewer who has the sources recomputes the manifest
  with the same walk and compares it to the plan; that check is outside the
  bundle.
- **Attempt.** A replay attempt has `cases` in place of `budget`; the
  attempt schema admits exactly one of the two. `cases` holds:
  - `expected`;
  - `seed_manifest_digest`;
  - `evidence`, `per_case` or `unavailable`;
  - with per-case evidence only, `run` (cases that reached a verdict) and
    `failed`;
  - `complete`;
  - `failures`.

  `observations.executions` is `run`, or 0 when evidence is unavailable.
  `findings`, `coverage`, `corpus` and `artifacts` are absent, not empty: the
  seeds are pinned by the plan, and logs never enter a bundle.

- **Replay failures.** A failure is not a finding and carries no input. Each
  entry is `{kind, label}`. Test messages, logs, stacks and dumps never
  appear.
  - `fail`: a case reached a verdict and failed, including a case on which
    the harness itself died (a panic that ends the test binary, an exit, a
    memory kill). Such a case counts in `run` and in `failed`.
  - `deadline`: the case in flight when the attempt was killed at its
    deadline. It reached no verdict and is not counted in `run`.
  - `interrupt`: the case in flight when the operator stopped the attempt.
    It is not counted in `run` either.
  - `label` is present only when it is an ordinal, matching
    `^seed#(0|[1-9][0-9]{0,6})$`. A qualified name such as
    `FuzzLoad/seed#12` is not published: the target is already named. Any other label, such as a corpus file
    name, is withheld by leaving the field out. A published label is unique
    within its attempt. It means something only together with the pinned
    binary and sources, and is never used for a mutate finding.
  - At most 1,000 `fail` entries are listed, plus at most one in-flight
    entry: 1,001 in all. With per-case evidence, the `fail` entries number
    exactly `failed`, or 1,000 when `failed` is larger. With
    unavailable evidence there is at most one `fail` entry, unlabelled,
    meaning that the harness reported a failure. At most one entry is
    `deadline` or `interrupt`.
- **Disposition.** A replay disposition has `cases_complete` in place of
  `budget_reached`; the campaign schema admits exactly one of the two, and a
  `not_started` disposition has it false. Check 8 compares it to the
  supplying attempt's `cases.complete`.
- **Results.** Each outcome has exactly one result, and the
  `deadline`/`interrupt` entries are tied to it:

  | Outcome                | Result      | When                                                                                                |
  | ---------------------- | ----------- | --------------------------------------------------------------------------------------------------- |
  | `cases_ran`            | `succeeded` | The harness ran to the end and ran `expected` cases. Failed cases are observations, as findings are |
  | `case_count_differs`   | `succeeded` | The harness ran to the end and ran a different number of cases                                      |
  | `evidence_unavailable` | `succeeded` | The harness ended without per-case evidence, or with a failure no case explains                     |
  | `harness_aborted`      | `failed`    | The harness died on a case, which is a `fail` entry                                                 |
  | `seeds_changed`        | `failed`    | A seed hash differed from the plan's, before or after the run                                       |
  | `host_lost`            | `abandoned` | The worker lost the host; no verdict on the cases in flight                                         |
  | `deadline`             | `failed`    | Killed at the deadline. Exactly when there is a `deadline` entry                                    |
  | `interrupted`          | `cancelled` | Stopped by the operator. Exactly when there is an `interrupt` entry                                 |

  Failure kinds name an event; outcomes name the state the attempt ended in.
  The replay outcomes are local vocabulary, as the mutate ones are.

Verify, for a replay plan:

- Check 11 holds `cases` to the trusted plan (`cases_mismatch`):
  - `expected` equals the plan's `expected_cases` for the job;
  - `failed` ≤ `run`, both present exactly when the evidence is `per_case`;
  - `observations.executions` equals `run`, or 0 when evidence is
    unavailable;
  - the failure entries are within the bounds above, and the outcome and its
    `deadline`/`interrupt` entry agree as in the table;
  - `complete` is true exactly when the result is `succeeded`, the evidence
    is `per_case`, `seed_manifest_digest` equals the plan's manifest digest
    for the job, and `run` equals `expected`.

  `run` may differ from `expected` either way. That makes the job
  incomplete, not the record invalid. As with budgets, a worker's flag that
  agrees with itself is not enough.

- A record shaped for the other mode is `mode_mismatch`, also check 11:
  - an attempt with `budget`, or a disposition with `budget_reached`, under
    a replay plan;
  - `cases` or `cases_complete` under a mutate plan;
  - a replay attempt with any of the keys `findings`, `coverage`, `corpus` or
    `artifacts`, even when empty.

  An attempt with neither `budget` nor `cases`, or both, fails its schema
  (`record_invalid`, check 3). Check 13 is unchanged and applies to mutate
  plans only.

- **Completeness:** a required job is complete when its supplying attempt's
  cases are complete by check 11. That includes the attempt having
  succeeded.
- **Observations:** each failure is reported with its job, attempt, kind and
  label, when one is published. The completeness entry of a replay job also
  carries its case counts: `expected` from the trusted plan, and the
  evidence, `run` and `failed` its supplying attempt reported. The exit code is 91 when there is a finding
  or a `fail` entry. `deadline` and `interrupt` entries make the job
  incomplete (93), not failed.

`replay` exit codes:

- Once a bundle is written, the exit code is the one `verify` returns for
  it, with one exception: an operator interrupt always exits with the signal
  code (130 for SIGINT, 143 for SIGTERM). The shell exit and the offline
  verdict differ: a bundle closed on an interrupt verifies as incomplete
  (93) when it carries no `fail` entry, and as 91 when a case failed before
  the interrupt.
- Before a bundle exists, no bundle is written:
  - 64 for usage;
  - 51 when the plan is missing;
  - 60 when the plan is invalid, not a replay plan for a supported adapter,
    or does not require `worker_deadline_kill`;
  - 54 when `--out` exists or cannot be written;
  - 21 when the toolchain is missing;
  - 24 when the toolchain differs from the pin, the host platform differs
    from the plan's, or the host cannot demonstrate a required control. Unlike `run`, `replay` writes no
    not-started bundle;
  - 92 when the build fails.

## Starter project file

`init [dir]` writes `<dir>/fuzzmuster.yaml`, or the file `--out` names,
listing the fuzz targets it finds below `dir`, with target paths relative to
`dir`. Discovery suggests; the reviewed file decides. With `--out` it names,
on stderr, the `--project` and `--root` pair to pass to `doctor`, `plan` and
`replay`.

- **Discovery.** Files are read; nothing is run, fetched or compiled, and no
  link is followed, whether directory, marker file or source. Hidden
  directories, `vendor`, `testdata`, `target` and `node_modules` are skipped.
  A `cargo-fuzz` target is each `fuzz_targets/<name>.rs` beside a
  `Cargo.toml`: a candidate by layout, since the manifest is not read. A
  `go-native` target is each package-level `func FuzzXxx(f *testing.F)` in a
  `_test.go` file that imports `testing` (under any name but `_` or `.`);
  methods and functions with results or type parameters are not targets, and
  build tags are not evaluated. Its name is `Xxx` in snake case
  (`FuzzParseRecord` → `parse_record`). A Go test file is opened without
  blocking on a FIFO and must be the file its directory listing named; one
  swapped since is refused.
- **Names.** A `cargo-fuzz` name is the file's stem. When targets of both
  adapters are found, every name takes its toolchain's prefix and a dot
  (`rust.load`, `go.load`), so paired Rust and Go targets are both listed.
  Targets of one adapter that share a name also take the last element of
  their path (`go.kv.load`). Names are suggestions: profiles and records
  refer to targets by name, so the operator settles them before the file is
  committed, and `init` says so on stderr. The `adapter` field, not the
  name, decides how a target runs. Pairing is not inferred from names.
- **Refusals.** A discovered name or path the project file cannot hold, or
  two targets that still share a name, is refused with the candidates
  named. A Go fuzz test in `dir` itself is refused: a v0 project file
  cannot name its own directory as a target path.
- **Content.** The file names each target and one `replay` profile,
  `public`, or with targets of both adapters one per toolchain listing its
  targets (`go.public`, `rust.public`), as a plan has one toolchain. Nothing
  else: no seeds, platform, toolchain, budget or mutate profile, which are
  the operator's decisions. A comment on each profile says what a plan
  needs before it accepts the profile. It loads as the project file it is,
  and is written with every value quoted.
- **Limits.** The walk visits at most 100,000 files and directories, 32
  levels deep. A Go test file over 4 MiB, or more than 256 MiB of them in
  all, is refused.
- **Output.** An existing file is never replaced (54), so `init` never
  renames a target in a project file; targets added later are named by
  hand. stdout carries the
  path written, or with `--format json` a document
  ([`init-output.schema.json`](../../schemas/fuzzmuster/v0/init-output.schema.json)).

## Doctor report

`doctor` runs a fixed list of checks, in this order, each `ok`, `warn`,
`fail` or `not_checked`
([`doctor-report.schema.json`](../../schemas/fuzzmuster/v0/doctor-report.schema.json)):
`identity`, `config`, `project`, `seeds`, `profiles`, `tool.cargo`, `tool.go`
and `host_controls`. A failing check carries its exit code; the report's exit
code is the first failing check's, and a `warn` never changes it. A check
that depends on one that could not run is `not_checked`, with the reason.

- **Project.** `--project` defaults to `fuzzmuster.yaml`. Only when that
  default does not exist is the check `not_checked`; one that exists and
  cannot be read or loaded fails, as an explicit one would.
- **Seeds.** Every declared target's seeds, a directory or a list of
  sources, are checked with the rules and limits of a plan, and the detail
  counts the distinct seed sources. A plan checks only its profile's targets, so
  the per-plan limits are applied to each mutate profile's seed directories
  together, never to every target's at once.
- **Profiles.** Each `mutate` profile is checked against the v0 plan rules.
- **Toolchains.** `cargo` and `go` are looked for on `PATH` for the adapters
  the project's targets use; nothing is run, so versions are not known, and
  `cargo fuzz` itself is not checked. A tool found only relative to the
  current directory counts as missing. A missing tool is a `warn`, or a
  `fail` (21) when `--profile` names a profile whose targets need it.
- **Host controls.** `not_checked` in this build. Passing checks are
  preflight evidence; they do not show that a run would be contained or its
  limits enforced.
