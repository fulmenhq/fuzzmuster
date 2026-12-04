#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Ported from github.com/3leaps/canonprims scripts/release-common.sh at defcc88.
# Shared release asset and repository invariants for the post-tag ceremony.
# Source this file.
set -euo pipefail
# Read git objects as stored: no caller repository or object-store redirects
# (GIT_*), and no replacement refs.
for _git_var in $(compgen -e); do
    case "$_git_var" in
        GIT_COMMITTER_NAME | GIT_COMMITTER_EMAIL | GIT_AUTHOR_NAME | GIT_AUTHOR_EMAIL | GIT_CONFIG_NOSYSTEM) ;;
        GIT_*) unset "$_git_var" ;;
    esac
done
unset _git_var
export GIT_NO_REPLACE_OBJECTS=1

# shellcheck source=scripts/release-gh.sh
source "$(dirname "${BASH_SOURCE[0]}")/release-gh.sh"

FUZZMUSTER_REPOSITORY="fulmenhq/fuzzmuster"

release_repo_root() {
    (cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)
}

release_tag() {
    local tag="${1:-${FUZZMUSTER_RELEASE_TAG:-}}"
    if [[ -z "$tag" ]]; then
        echo "error: FUZZMUSTER_RELEASE_TAG is required" >&2
        return 1
    fi
    if [[ ! "$tag" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
        echo "error: release tag must be canonical vX.Y.Z" >&2
        return 1
    fi
    printf '%s\n' "$tag"
}

# The archives scripts/package-artifacts.sh writes for every release platform.
release_archive_assets() {
    local version
    version="$(release_tag)" || return 1
    version="${version#v}"
    printf 'fuzzmuster_%s_%s.tar.gz\n' "$version" linux_amd64 "$version" linux_arm64 "$version" darwin_arm64
    printf 'fuzzmuster_%s_%s.zip\n' "$version" windows_amd64 "$version" windows_arm64
}

# What the release workflow builds: the archives and the SBOM.
release_base_assets() {
    release_archive_assets || return 1
    printf '%s\n' fuzzmuster.cdx.json
}

# Plus the public material staged from the tagged commit.
release_signable_assets() {
    local tag
    tag="$(release_tag)" || return 1
    release_base_assets || return 1
    printf 'release-notes-%s.md\n' "$tag"
    printf '%s\n' expected-fingerprints.txt expected-fingerprints.ndjson fuzzmuster-release-signing-key.asc
}

release_checksummed_assets() {
    release_signable_assets || return 1
    printf '%s\n' SHA256SUMS
}

release_signed_assets() {
    release_checksummed_assets || return 1
    printf '%s\n' SHA256SUMS.asc
}

assert_exact_directory_inventory() (
    local directory="$1"
    local producer="$2"
    if [[ ! -d "$directory" || -L "$directory" ]]; then
        echo "error: release directory is absent or unsafe" >&2
        return 1
    fi

    local expected_file actual_file
    expected_file="$(mktemp "${TMPDIR:-/tmp}/fuzzmuster-expected.XXXXXX")"
    actual_file="$(mktemp "${TMPDIR:-/tmp}/fuzzmuster-actual.XXXXXX")"
    trap 'rm -f "$expected_file" "$actual_file"' EXIT

    "$producer" | LC_ALL=C sort > "$expected_file"
    find "$directory" -mindepth 1 -maxdepth 1 -print |
        while IFS= read -r entry; do basename "$entry"; done |
        LC_ALL=C sort > "$actual_file"

    if ! cmp -s "$expected_file" "$actual_file"; then
        echo "error: release directory inventory mismatch" >&2
        diff -u "$expected_file" "$actual_file" >&2 || true
        return 1
    fi
    while IFS= read -r name; do
        if [[ ! -f "$directory/$name" || ! -s "$directory/$name" || -L "$directory/$name" ]]; then
            echo "error: release asset is not a regular file: $name" >&2
            return 1
        fi
    done < "$expected_file"
)

# check_package_set DIR: DIR holds exactly the release archives and the
# SHA256SUMS that packaged them, each archive a non-empty regular file whose
# digest matches its entry. The manifest itself is never shipped: the release
# SHA256SUMS is regenerated over the whole staged set.
check_package_set() {
    local directory="$1" archives=() name
    while IFS= read -r name; do archives+=("$name"); done < <(release_archive_assets)
    [[ ${#archives[@]} -gt 0 ]] || return 1
    python3 -I - "$directory" "${archives[@]}" << 'PY'
import hashlib
import pathlib
import re
import sys
directory = pathlib.Path(sys.argv[1])
expected = sorted(sys.argv[2:])
present = sorted(p.name for p in directory.iterdir())
if present != sorted(expected + ['SHA256SUMS']):
    sys.exit(f'error: release packages inventory {present} is not {expected} plus SHA256SUMS')
entries = {}
for line in (directory / 'SHA256SUMS').read_text().splitlines():
    digest, sep, name = line.partition('  ')
    if not sep or not re.fullmatch('[0-9a-f]{64}', digest) or name in entries:
        sys.exit('error: malformed or duplicate package checksum entry')
    entries[name] = digest
if sorted(entries) != expected:
    sys.exit('error: package checksum inventory differs from the release archives')
for name in expected:
    path = directory / name
    if not path.is_file() or path.is_symlink() or not path.stat().st_size:
        sys.exit('error: missing or unsafe archive ' + name)
    if hashlib.sha256(path.read_bytes()).hexdigest() != entries[name]:
        sys.exit('error: package checksum mismatch for ' + name)
PY
}

# The GitHub release for the tag is a draft at the tagged commit whose assets
# are exactly (or, with "resume", a subset of) the producer's list.
assert_github_release_state() (
    local expected_assets_producer="$1" inventory_mode="${2:-exact}"
    local tag repo_path tag_commit
    tag="$(release_tag)"
    repo_path="$(release_repo_root)"
    tag_commit="$(git -C "$repo_path" rev-parse "refs/tags/${tag}^{commit}")"

    if [[ -n "${GH_REPO+x}" ]]; then
        echo "error: GH_REPO must be unset; repository authority is fixed" >&2
        return 1
    fi
    for command_name in gh jq; do
        command -v "$command_name" > /dev/null 2>&1 || {
            echo "error: required release command is unavailable" >&2
            return 1
        }
    done
    if [[ "$(release_gh repo view "$FUZZMUSTER_REPOSITORY" \
        --json nameWithOwner --jq .nameWithOwner)" != "$FUZZMUSTER_REPOSITORY" ]]; then
        echo "error: GitHub repository identity mismatch" >&2
        return 1
    fi

    local state expected actual
    state="$(mktemp "${TMPDIR:-/tmp}/fuzzmuster-release-state.XXXXXX")"
    expected="$(mktemp "${TMPDIR:-/tmp}/fuzzmuster-remote-expected.XXXXXX")"
    actual="$(mktemp "${TMPDIR:-/tmp}/fuzzmuster-remote-actual.XXXXXX")"
    trap 'rm -f "$state" "$expected" "$actual"' EXIT
    release_gh release view "$tag" --repo "$FUZZMUSTER_REPOSITORY" \
        --json tagName,targetCommitish,isDraft,assets > "$state"

    if ! jq -e --arg tag "$tag" --arg commit "$tag_commit" \
        '.tagName == $tag and .targetCommitish == $commit and .isDraft == true' "$state" > /dev/null; then
        echo "error: GitHub release tag, target, or draft state mismatch" >&2
        return 1
    fi
    "$expected_assets_producer" | LC_ALL=C sort > "$expected"
    jq -r '.assets[].name' "$state" | LC_ALL=C sort > "$actual"
    python3 -I - "$expected" "$actual" "$inventory_mode" << 'PYTHON'
from pathlib import Path
import sys
expected = Path(sys.argv[1]).read_text().splitlines()
actual = Path(sys.argv[2]).read_text().splitlines()
mode = sys.argv[3]
if len(actual) != len(set(actual)) or mode not in ('exact', 'resume'):
    sys.exit('error: invalid remote inventory or validation mode')
if (mode == 'exact' and actual != expected) or (mode == 'resume' and not set(actual) <= set(expected)):
    sys.exit('error: remote draft asset inventory mismatch')
PYTHON
)

# Bind operator work to the staged annotated object and peeled commit.
require_published_anchor() {
    local directory="$1" anchor tag object commit
    tag="$(release_tag)" || return 1
    anchor="$directory.anchor"
    [[ -s "$anchor" && -f "$anchor" && ! -L "$anchor" ]] || {
        echo 'error: staged anchor missing' >&2
        return 1
    }
    [[ "$(awk -F= '$1=="tag" {print $2}' "$anchor")" == "$tag" ]] || {
        echo 'error: staged tag mismatch' >&2
        return 1
    }
    object="$(awk -F= '$1=="object" {print $2}' "$anchor")"
    commit="$(awk -F= '$1=="commit" {print $2}' "$anchor")"
    [[ "$object" =~ ^[0-9a-f]{40}$ && "$commit" =~ ^[0-9a-f]{40}$ ]] || {
        echo 'error: malformed staged identity anchor' >&2
        return 1
    }
    # The staged anchor is a working copy; the recorded ceremony anchor outside
    # the checkout is the authority, and every staged field must equal it.
    (
        load_ceremony_anchor || exit 2
        [[ "$object" == "$FUZZMUSTER_EXPECTED_TAG_OBJECT" && "$commit" == "$FUZZMUSTER_EXPECTED_COMMIT" ]] || {
            echo 'error: staged anchor differs from the recorded ceremony anchor' >&2
            exit 1
        }
    ) || return 1
    FUZZMUSTER_RELEASE_TAG="$tag" FUZZMUSTER_EXPECTED_TAG_OBJECT="$object" FUZZMUSTER_EXPECTED_COMMIT="$commit" \
        "$(release_repo_root)/scripts/release-verify-published-tag.sh"
}

# The ceremony anchor recorded right after the tag push (release-record-anchor)
# is the identity every later step must still match.
load_ceremony_anchor() {
    local anchor="${FUZZMUSTER_RELEASE_ANCHOR_FILE:-}" identity canonical repo_path
    [[ "$anchor" == /* && -f "$anchor" && -s "$anchor" && ! -L "$anchor" ]] || {
        echo 'error: recorded ceremony anchor (FUZZMUSTER_RELEASE_ANCHOR_FILE) required' >&2
        return 1
    }
    canonical="$(cd "$(dirname "$anchor")" && pwd -P)/$(basename "$anchor")"
    repo_path="$(release_repo_root)"
    case "$canonical" in "$repo_path" | "$repo_path"/*)
        echo 'error: ceremony anchor must be outside the checkout' >&2
        return 1
        ;;
    esac
    identity="$(
        python3 -I - "$anchor" "$(release_tag)" << 'PYTHON'
from pathlib import Path
import re
import sys
entries = {}
for line in Path(sys.argv[1]).read_text().splitlines():
    key, sep, value = line.partition('=')
    if not sep or key in entries or key not in ('tag', 'object', 'commit'):
        sys.exit('error: malformed ceremony anchor')
    entries[key] = value
if entries.get('tag') != sys.argv[2] or any(not re.fullmatch('[0-9a-f]{40}', entries.get(key, '')) for key in ('object', 'commit')):
    sys.exit('error: ceremony tag/object/commit mismatch or missing')
print(entries['object'], entries['commit'])
PYTHON
    )" || return 1
    read -r FUZZMUSTER_EXPECTED_TAG_OBJECT FUZZMUSTER_EXPECTED_COMMIT <<< "$identity"
    export FUZZMUSTER_EXPECTED_TAG_OBJECT FUZZMUSTER_EXPECTED_COMMIT
}

# Every asset of the remote draft is byte-identical to the verified local set.
verify_remote_release_bytes() (
    local directory="$1" remote_dir name
    remote_dir="$(mktemp -d)"
    trap 'rm -rf "$remote_dir"' EXIT
    assert_github_release_state release_signed_assets
    release_gh release download "$(release_tag)" --repo "$FUZZMUSTER_REPOSITORY" --pattern '*' --dir "$remote_dir"
    assert_exact_directory_inventory "$remote_dir" release_signed_assets
    while IFS= read -r name; do
        cmp -s "$directory/$name" "$remote_dir/$name" || {
            echo 'error: remote draft asset bytes differ from verified local set' >&2
            return 1
        }
    done < <(release_signed_assets)
)

# A published release is no longer a draft and is immutable.
assert_published_immutable() {
    local tag release_json
    tag="$(release_tag)" || return 1
    release_json="$(release_gh api "repos/$FUZZMUSTER_REPOSITORY/releases/tags/$tag")" || {
        echo "error: published release $tag is not readable" >&2
        return 1
    }
    jq -e --arg tag "$tag" '.tag_name == $tag and .draft == false and .immutable == true' \
        <<< "$release_json" > /dev/null || {
        echo "error: release $tag must be published and immutable ($(jq -r '"draft=\(.draft) immutable=\(.immutable)"' <<< "$release_json"))" >&2
        return 1
    }
}
