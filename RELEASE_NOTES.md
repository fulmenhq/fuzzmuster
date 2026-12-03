# Release notes

> This file holds the latest 3 releases, newest first. The complete history
> is in `CHANGELOG.md`, and each release's notes are in `docs/releases/`.

---

## v0.1.0 - 2026-12-03

**Status:** Experimental

First release. It replays the reviewed seeds of Go fuzz targets and verifies
the result offline.

- `init`, `doctor`, `plan`, `replay` and `verify`, each with `--format json`.
- `replay`: go-native plans on Linux and macOS, run under the plan's
  deadline against a read-only copy of the seeds. It writes a result bundle
  that `verify` checks against the trusted plan.
- Draft v0 formats for the project file, plan and result bundle, with JSON
  schemas.
- Mutation runs (`fuzzmuster run`) are not implemented yet.

Details: [docs/releases/v0.1.0.md](docs/releases/v0.1.0.md).
