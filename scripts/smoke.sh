#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Smoke-test a built fuzzmuster binary outside the repository with a clean
# environment: data and reports on stdout, diagnostics on stderr, the
# documented exit codes, and version output that matches the build.
# Usage: smoke.sh BINARY VERSION COMMIT
set -euo pipefail
bin="$1" version="$2" commit="$3"
name="$(basename "$bin")"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$work/userhome" "$work/tmp"
cp "$bin" "$work/$name"
cd "$work"
clean() { env -i PATH="$PATH" HOME="$work/userhome" USERPROFILE="$work/userhome" TMPDIR="$work/tmp" TEMP="$work/tmp" TMP="$work/tmp" SYSTEMROOT="${SYSTEMROOT:-}" "./$name" "$@"; }
fail() {
    echo "smoke: $*" >&2
    exit 1
}

clean version > out 2> err || fail "version exited $?"
[ "$(tr -d '\r' < out)" = "fuzzmuster $version" ] || fail "version printed '$(cat out)'"
[ ! -s err ] || fail "version wrote to stderr: $(cat err)"

clean version --extended > out 2> err || fail "version --extended exited $?"
grep -q "^Commit:  *$commit" out || fail "version --extended does not report commit $commit"
grep -q "^cgo:  *no" out || fail "version --extended does not report cgo off"

clean version --format json --extended > out 2> err || fail "version --format json exited $?"
"${PYTHON:-python3}" -I -B - "$version" "$commit" out << 'PY' || fail "version JSON did not match"
import json, sys
version, commit, path = sys.argv[1:4]
doc = json.load(open(path, encoding="utf-8"))
assert doc["$schema"] == "https://schemas.fulmenhq.dev/fuzzmuster/v0/version.schema.json", doc["$schema"]
assert doc["name"] == "fuzzmuster" and doc["version"] == version and doc["extended"] is True, doc
assert doc["commit"] == commit and doc["cgo_enabled"] is False, doc
PY

clean --help > out 2> err || fail "--help exited $?"
grep -q "version" out || fail "--help does not list version"

for level in info error; do
    clean envinfo --log-level "$level" > out 2> err || fail "envinfo --log-level $level exited $?"
    [ ! -s out ] || fail "envinfo wrote diagnostics to stdout"
    [ -s err ] || fail "envinfo --log-level $level printed no report"
    # doctor's report is its output, on stdout.
    clean doctor --log-level "$level" > out 2> err || fail "doctor --log-level $level exited $?"
    grep -q '^exit: 0' out || fail "doctor --log-level $level does not report its result"
    grep -q '^project: not_checked' out || fail "doctor checked a project file that is not there"
done

# init writes a starter project file that doctor accepts, and never
# replaces it.
mkdir -p proj/pkg
printf 'package pkg\n\nimport "testing"\n\nfunc FuzzParse(f *testing.F) {}\n' > proj/pkg/p_test.go
clean init --name smoke proj > out 2> err || fail "init exited $?"
[ "$(tr -d '\r' < out | tr '\\' /)" = "proj/fuzzmuster.yaml" ] || fail "init printed '$(cat out)'"
clean doctor --format json --project proj/fuzzmuster.yaml > out 2> err || fail "doctor on the starter file exited $?"
"${PYTHON:-python3}" -I -B - out << 'PY' || fail "doctor JSON did not match"
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
checks = {c["id"]: c["status"] for c in doc["checks"]}
assert doc["exit_code"] == 0 and checks["project"] == "ok" and checks["host_controls"] == "not_checked", doc
PY
status=0
clean init --name smoke proj > out 2> err || status=$?
[ "$status" -eq 54 ] || fail "init over an existing file exited $status, want 54"

status=0
clean nosuchcommand > out 2> err || status=$?
[ "$status" -eq 64 ] || fail "unknown command exited $status, want 64"
[ ! -s out ] || fail "unknown command wrote to stdout"
grep -q "Run 'fuzzmuster --help' for usage." err || fail "usage error does not point to --help"

# A configuration with an unknown key: version still runs, doctor exits 20.
vendor=fulmenhq
cfgdir="$work/userhome/.config/$vendor"
mkdir -p "$cfgdir"
printf 'unknown_key: 1\n' > "$cfgdir/fuzzmuster.yaml"
clean version > out 2> err || fail "version refused to run with a bad configuration"
status=0
clean doctor > out 2> err || status=$?
[ "$status" -eq 20 ] || fail "doctor with a bad configuration exited $status, want 20"
grep -q '^config: fail (exit 20)' out || fail "doctor did not report the bad configuration"

echo "[ok] smoke: $name $version"
