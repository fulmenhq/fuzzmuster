#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Test double for the gh commands the post-tag release ceremony runs: workflow
# runs and their artifacts, and one GitHub release kept as files under
# FIXTURE_STATE. Every call is appended to FIXTURE_CALLS.
#
#   FIXTURE_ARTIFACTS/<name>/...   the workflow artifacts of run 7 (and 8)
#   FIXTURE_COMMIT                 head_sha of the runs
#   FIXTURE_RUNS                   JSON list of run ids (default [7])
#   FIXTURE_ATTEMPT_AFTER          run_attempt reported after the download
#   FIXTURE_IMMUTABLE              immutable after publication (default true)
#   FIXTURE_VIEW_ERROR             answer `release view` with this error text
#
# Unknown commands exit 2 so a test notices an unexpected call.
set -euo pipefail
printf '%s\n' "$*" >> "${FIXTURE_CALLS:?}"
state="${FIXTURE_STATE:?}"
release="$state/release"
repo=fulmenhq/fuzzmuster
not_found() {
    echo 'gh: Not Found (HTTP 404)' >&2
    exit 1
}
opt() {
    # opt NAME ARGS...: the value after --NAME.
    local name="$1"
    shift
    while [[ $# -gt 0 ]]; do
        [[ "$1" != "--$name" ]] || {
            printf '%s\n' "$2"
            return 0
        }
        shift
    done
    return 1
}
has_flag() {
    local flag="$1"
    shift
    local arg
    for arg in "$@"; do [[ "$arg" != "$flag" ]] || return 0; done
    return 1
}
emit() {
    local json="$1" expr
    if expr="$(opt jq "${args[@]}")"; then
        jq -r "$expr" <<< "$json"
    else
        printf '%s\n' "$json"
    fi
}
release_json() {
    python3 -I - "$release" << 'PY'
import json, pathlib, sys
r = pathlib.Path(sys.argv[1])
meta = json.loads((r / 'meta.json').read_text())
assets = sorted(p.name for p in (r / 'assets').iterdir())
print(json.dumps({'tagName': meta['tag'], 'targetCommitish': meta['target'], 'isDraft': meta['draft'],
                  'assets': [{'name': a} for a in assets]}))
PY
}
args=("$@")
case "${1:-} ${2:-}" in
    'repo view')
        emit "{\"nameWithOwner\":\"$repo\"}"
        ;;
    'run list')
        runs="${FIXTURE_RUNS:-[7]}"
        emit "$(jq -c --arg sha "$FIXTURE_COMMIT" '[.[] | {databaseId: ., headSha: $sha, conclusion: "success", event: "push"}]' <<< "$runs")"
        ;;
    'run download')
        name="$(opt name "$@")"
        dir="$(opt dir "$@")"
        [[ -d "$FIXTURE_ARTIFACTS/$name" ]] || {
            echo "no artifact $name" >&2
            exit 1
        }
        mkdir -p "$dir"
        cp -R "$FIXTURE_ARTIFACTS/$name/." "$dir/"
        ;;
    'release view')
        if [[ -n "${FIXTURE_VIEW_ERROR:-}" ]]; then
            echo "$FIXTURE_VIEW_ERROR" >&2
            exit 1
        fi
        [[ -f "$release/meta.json" ]] || {
            echo 'release not found' >&2
            exit 1
        }
        emit "$(release_json)"
        ;;
    'release create')
        [[ ! -e "$release" ]] || {
            echo 'a release with the same tag name already exists' >&2
            exit 1
        }
        has_flag --draft "$@" && has_flag --verify-tag "$@" || exit 3
        target="$(opt target "$@")"
        mkdir -p "$release/assets"
        jq -n --arg tag "$3" --arg target "$target" '{tag: $tag, target: $target, draft: true, immutable: false}' > "$release/meta.json"
        shift 3
        while [[ $# -gt 0 ]]; do
            case "$1" in
                --repo | --target | --title | --notes-file) shift 2 ;;
                --*) shift ;;
                *)
                    cp "$1" "$release/assets/"
                    shift
                    ;;
            esac
        done
        ;;
    'release download')
        [[ -f "$release/meta.json" ]] || not_found
        dir="$(opt dir "$@")"
        mkdir -p "$dir"
        cp "$release/assets/"* "$dir/"
        ;;
    'release edit')
        [[ -f "$release/meta.json" ]] || not_found
        has_flag --draft=false "$@" || exit 3
        jq --argjson immutable "${FIXTURE_IMMUTABLE:-true}" '.draft = false | .immutable = $immutable' \
            "$release/meta.json" > "$release/meta.next" && mv "$release/meta.next" "$release/meta.json"
        ;;
    api\ *)
        path="$2"
        case "$path" in
            repos/$repo/actions/runs/*)
                run="${path##*/}"
                jq -e --argjson run "$run" 'index($run) != null' <<< "${FIXTURE_RUNS:-[7]}" > /dev/null || not_found
                attempt=2
                if [[ -n "$(opt jq "$@" || true)" && -n "${FIXTURE_ATTEMPT_AFTER:-}" ]]; then
                    attempt="$FIXTURE_ATTEMPT_AFTER"
                fi
                emit "$(jq -nc --argjson attempt "$attempt" --arg sha "$FIXTURE_COMMIT" \
                    '{run_attempt: $attempt, status: "completed", conclusion: "success", event: "push", head_sha: $sha,
                      head_branch: "v1.2.3", path: ".github/workflows/release.yml"}')"
                ;;
            repos/$repo/releases/tags/*)
                # GitHub answers drafts with 404 on this endpoint.
                [[ -f "$release/meta.json" && "$(jq -r .draft "$release/meta.json")" == false ]] || not_found
                emit "$(jq -c '{tag_name: .tag, draft: .draft, immutable: .immutable}' "$release/meta.json")"
                ;;
            *)
                echo "fake gh: unsupported api path: $path" >&2
                exit 2
                ;;
        esac
        ;;
    *)
        echo "fake gh: unsupported command: $*" >&2
        exit 2
        ;;
esac
