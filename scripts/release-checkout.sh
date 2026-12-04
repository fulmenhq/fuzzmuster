#!/usr/bin/env bash
# SPDX-License-Identifier: MIT OR Apache-2.0
# Move the maintainer checkout between main and the release tag, in place.
#
#   sync-main       fast-forward main to origin/main (before the pre-tag gate)
#   detach          check out the release tag's commit detached, remembering
#                   the branch to return to (after the tag is published)
#   guard-detached  HEAD is the clean, detached commit of the release tag
#   reattach        return to the branch detach left (main if none recorded)
#
# make release-detach first runs release-verify-published-tag, which installs
# the published tag object as the local tag only after it verifies against
# its committed pin and GitHub; detach then refuses anything but an annotated
# local tag whose commit is on origin/main.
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
die() {
    echo "error: $*" >&2
    exit 1
}
ok() { echo "[ok] $*"; }
root="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$root"
# Per worktree, inside the git directory: never part of the tree.
record="$(git rev-parse --path-format=absolute --git-path fuzzmuster-release-return)"

clean() { [[ -z "$(git status --porcelain --untracked-files=normal)" ]]; }

current_branch() { git symbolic-ref --quiet --short HEAD; }

fetch_main() {
    git fetch --quiet --no-tags origin '+refs/heads/main:refs/remotes/origin/main' ||
        die 'could not fetch origin/main'
}

release_tag() {
    [[ -z "${RELEASE_TAG+x}" ]] || die 'generic RELEASE_TAG alias is forbidden; use FUZZMUSTER_RELEASE_TAG'
    tag="${FUZZMUSTER_RELEASE_TAG:-}"
    [[ "$tag" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] ||
        die 'canonical FUZZMUSTER_RELEASE_TAG=vX.Y.Z required'
    [[ "$(git cat-file -t "refs/tags/$tag" 2> /dev/null)" == tag ]] ||
        die "local $tag is not an annotated tag; run make release-verify-published-tag"
    commit="$(git rev-parse --verify --quiet "refs/tags/$tag^{commit}")" || die "$tag does not name a commit"
}

valid_branch() {
    [[ "$1" =~ ^[A-Za-z0-9._/-]+$ && "$1" != -* ]] &&
        git check-ref-format "refs/heads/$1" &&
        git show-ref --verify --quiet "refs/heads/$1"
}

sync_main() {
    local branch
    branch="$(current_branch)" || die 'HEAD is detached; run make release-reattach first'
    [[ "$branch" == main ]] || die "on branch $branch; switch to main first"
    clean || die 'working tree is not clean'
    fetch_main
    git merge --quiet --ff-only refs/remotes/origin/main 2> /dev/null ||
        die 'main has diverged from origin/main'
    [[ "$(git rev-parse HEAD)" == "$(git rev-parse refs/remotes/origin/main)" ]] ||
        die 'main is not origin/main'
    ok "main is origin/main ($(git rev-parse --short HEAD))"
}

guard_detached() {
    release_tag
    ! current_branch > /dev/null || die "HEAD is on a branch; run make release-detach"
    [[ "$(git rev-parse HEAD)" == "$commit" ]] || die "HEAD is not the $tag commit; run make release-reattach, then make release-detach"
    clean || die 'working tree is not clean'
    ok "HEAD is the detached $tag commit ($commit)"
}

detach() {
    local branch
    release_tag
    if ! branch="$(current_branch)"; then
        [[ "$(git rev-parse HEAD)" == "$commit" ]] ||
            die 'HEAD is detached at another commit; run make release-reattach first'
        guard_detached
        return
    fi
    clean || die 'working tree is not clean'
    fetch_main
    git merge-base --is-ancestor "$commit" refs/remotes/origin/main ||
        die "$tag ($commit) is not on origin/main"
    printf '%s\n' "$branch" > "$record"
    git switch --quiet --detach "$commit"
    guard_detached
    ok "make release-reattach returns to $branch"
}

reattach() {
    local branch=main
    if branch="$(current_branch)"; then
        rm -f "$record"
        ok "already on $branch"
        return
    fi
    branch=main
    clean || die 'working tree is not clean'
    if [[ -f "$record" ]]; then
        branch="$(< "$record")"
    fi
    valid_branch "$branch" || die "branch to return to is not a local branch: $branch"
    git switch --quiet "$branch"
    rm -f "$record"
    ok "on $branch ($(git rev-parse --short HEAD)); make release-sync-main fast-forwards main"
}

case "${1:-}" in
    sync-main) sync_main ;;
    detach) detach ;;
    guard-detached) guard_detached ;;
    reattach) reattach ;;
    *) die 'usage: release-checkout.sh sync-main|detach|guard-detached|reattach' ;;
esac
