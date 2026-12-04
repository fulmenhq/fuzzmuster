#!/usr/bin/env python3
# SPDX-License-Identifier: MIT OR Apache-2.0
# Ported from github.com/fulmenhq/tableprims scripts/release-workflow-pin.py at f747c47.
"""Check the reviewed digests of every workflow.

config/release/release-workflow.sha256 lists every file under
.github/workflows/ and .github/actions/ with its digest (a workflow runs local
actions, so editing one changes what the workflow does). Triggers are not classified: any workflow
can be changed into one that runs on a tag, so all of them are pinned. Every
workflow must also declare top-level `permissions: contents: read` and grant
nothing wider in any job. A changed or unlisted workflow, a listed workflow
that is missing, or an edited pin fails; changing a workflow and its pin
together is a reviewed trust-file change.

Added for fuzzmuster, on the parsed YAML of every pinned file: every `uses:`
is a full-commit-SHA reference or a local ./.github/actions path; every job
container and service image is digest-pinned; no ${{ }} expression names the
secrets context and no key is `secrets`; no run step invokes the GitHub CLI, however it is spelled, or calls
a release or upload endpoint. The release workflow triggers only on a push
of tags.

Usage:
  release-workflow-pin.py check                 working tree (make check)
  release-workflow-pin.py verify-commit COMMIT  git blobs at COMMIT (ceremony)
"""

import hashlib
import re
import subprocess
import sys

# Import PyYAML from the installed environment only: never from this script's
# directory or the working directory (a yaml.py there would be the parser).
import os  # noqa: E402

sys.dont_write_bytecode = True
_untrusted = {
    os.path.realpath(p)
    for p in (os.path.dirname(os.path.abspath(__file__)), os.getcwd())
}
sys.path[:] = [
    p for p in sys.path if p not in ("", ".") and os.path.realpath(p) not in _untrusted
]
try:
    import yaml  # noqa: E402
except ModuleNotFoundError:
    sys.exit(
        "error: the workflow pin check needs PyYAML "
        "(install pyyaml or set PYTHON to a Python 3 interpreter with PyYAML)"
    )

PIN = "config/release/release-workflow.sha256"
WORKFLOWS = ".github/workflows/"
ACTIONS = ".github/actions/"
RELEASE_WORKFLOW = WORKFLOWS + "release.yml"
PINNED_USES = re.compile(
    r"[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_./-]+)?@[0-9a-f]{40}|\./\.github/actions/[A-Za-z0-9_./-]+"
)
PINNED_IMAGE = re.compile(r"[^\s@]+@sha256:[0-9a-f]{64}")
# gh as a command however it is spelled: a path, a leading backslash, or
# quoted (/usr/bin/gh, \gh, $'gh', "gh"). From canonprims'
# release-workflow-permissions.py.
GITHUB_CLI = re.compile(
    r"(?i)(^|[\s;&|(`$=])[\\$'\"]*(?:[^\s;&|()`'\"]*/)?['\"]?gh['\"]?(\s|$)"
)
# A ${{ }} expression naming the secrets context in any form (secrets.X,
# secrets['X'], toJSON(secrets)), and a `secrets:` key (secrets: inherit).
# Comments are not parsed values, so prose may mention secrets.
EXPRESSION = re.compile(r"\$\{\{(.*?)\}\}", re.DOTALL)
SECRETS_IDENTIFIER = re.compile(r"(?<![\w.-])secrets(?![\w-])")
RELEASE_ENDPOINT = re.compile(
    r"(?i)uploads\.github\.com|api\.github\.com/repos/[^\s\"']*/releases"
)


def fail(reason):
    raise ValueError(reason)


def read_only(path, text):
    """Top-level contents: read, and no job grants anything wider."""
    data = yaml.safe_load(text)
    if not isinstance(data, dict) or data.get("permissions") != {"contents": "read"}:
        fail(f"{path} must declare top-level permissions: contents: read")
    for name, job in (data.get("jobs") or {}).items():
        permissions = job.get("permissions") if isinstance(job, dict) else None
        if permissions is None:
            continue
        if not isinstance(permissions, dict) or any(
            str(value).strip().lower() not in ("read", "none")
            for value in permissions.values()
        ):
            fail(f"{path}: job {name} grants more than read")


def walk(node):
    """Every (key, value) pair in a parsed YAML document."""
    if isinstance(node, dict):
        for key, value in node.items():
            yield key, value
            yield from walk(value)
    elif isinstance(node, list):
        for item in node:
            yield from walk(item)


def image_of(spec):
    return spec.get("image") if isinstance(spec, dict) else spec


def reviewed_structure(path, text):
    """The structural rules every pinned workflow and local action follows."""
    data = yaml.safe_load(text)
    if not isinstance(data, dict):
        fail(f"{path} is not a YAML mapping")
    for key, value in walk(data):
        if key == "secrets" or any(
            SECRETS_IDENTIFIER.search(expression)
            for item in (key, value)
            if isinstance(item, str)
            for expression in EXPRESSION.findall(item)
        ):
            fail(f"{path} references the secrets context")
    for key, value in walk(data):
        if key == "uses" and not (
            isinstance(value, str) and PINNED_USES.fullmatch(value)
        ):
            fail(
                f"{path}: uses {value!r} is not pinned to a full commit SHA or a local action"
            )
        if key == "run" and isinstance(value, str):
            if GITHUB_CLI.search(value):
                fail(f"{path}: a run step invokes the GitHub CLI")
            if RELEASE_ENDPOINT.search(value):
                fail(f"{path}: a run step calls a release or upload endpoint")
    for name, job in (data.get("jobs") or {}).items():
        if not isinstance(job, dict):
            continue
        images = [image_of(job["container"])] if "container" in job else []
        images += [image_of(spec) for spec in (job.get("services") or {}).values()]
        for image in images:
            if not (isinstance(image, str) and PINNED_IMAGE.fullmatch(image)):
                fail(f"{path}: job {name} image is not digest-pinned")
    if path == RELEASE_WORKFLOW:
        # PyYAML reads the bare key `on` as the boolean True.
        trigger = data.get(True, data.get("on"))
        if not (
            isinstance(trigger, dict)
            and list(trigger) == ["push"]
            and isinstance(trigger["push"], dict)
            and list(trigger["push"]) == ["tags"]
        ):
            fail(f"{path} must trigger only on a push of tags")


def read_pin(text):
    pins = {}
    for line in text.splitlines():
        match = re.fullmatch(
            r"([0-9a-f]{64})  (\.github/(?:workflows/[A-Za-z0-9._-]+|actions/[A-Za-z0-9._/-]+))",
            line,
        )
        if not match or match.group(2) in pins:
            fail(f"malformed or duplicate pin line: {line!r}")
        pins[match.group(2)] = match.group(1)
    if not pins:
        fail("the workflow pin lists no workflow")
    return pins


def verify(files, pin_text):
    """files: {path: bytes} for every workflow file."""
    pins = read_pin(pin_text)
    if not files:
        fail("no workflows found")
    for path, data in files.items():
        if path not in pins:
            fail(f"{path} is not pinned in {PIN}")
        if hashlib.sha256(data).hexdigest() != pins[path]:
            fail(f"{path} differs from its reviewed digest in {PIN}")
        if path.startswith(WORKFLOWS):
            read_only(path, data.decode("utf-8"))
        reviewed_structure(path, data.decode("utf-8"))
    for path in pins:
        if path not in files:
            fail(f"pinned workflow {path} is missing")


def git(*args):
    return subprocess.run(["git", *args], check=True, capture_output=True).stdout


def main():
    args = sys.argv[1:]
    if args == ["check"]:
        import pathlib

        files = {
            p.as_posix(): p.read_bytes()
            for p in sorted(pathlib.Path(WORKFLOWS).iterdir())
            if p.is_file()
        }
        if pathlib.Path(ACTIONS).is_dir():
            files.update(
                {
                    p.as_posix(): p.read_bytes()
                    for p in sorted(pathlib.Path(ACTIONS).rglob("*"))
                    if p.is_file()
                }
            )
        verify(files, pathlib.Path(PIN).read_text())
    elif len(args) == 2 and args[0] == "verify-commit":
        commit = args[1]
        names = (
            git("ls-tree", "-r", "--name-only", commit, "--", WORKFLOWS, ACTIONS)
            .decode()
            .splitlines()
        )
        files = {n: git("cat-file", "blob", f"{commit}:{n}") for n in names}
        verify(files, git("cat-file", "blob", f"{commit}:{PIN}").decode())
    else:
        fail("usage: release-workflow-pin.py check | verify-commit COMMIT")
    print("[ok] every workflow matches its reviewed digest and is read-only")


if __name__ == "__main__":
    try:
        main()
    except (
        ValueError,
        OSError,
        yaml.YAMLError,
        subprocess.CalledProcessError,
        UnicodeDecodeError,
    ) as error:
        detail = (
            str(error)
            if isinstance(error, ValueError)
            else "unreadable workflow or pin"
        )
        sys.exit("error: " + detail)
