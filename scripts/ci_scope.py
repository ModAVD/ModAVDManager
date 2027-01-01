"""Choose optional PR checks. Only skip work for a verified, nonempty diff."""
import argparse
from fnmatch import fnmatchcase
import json
import os
from pathlib import Path, PurePosixPath
import re
import subprocess


def git(*args):
    return subprocess.check_output(["git", *args]).decode("utf-8")


def changed_paths(pr, preview):
    parents = git("rev-list", "--parents", "-1", "HEAD").split()
    if len(parents) != 3 or parents[2] != pr["head"]["sha"]:
        return []
    # A depth-two checkout retains the first parent's header even when its own
    # parents are shallow. Accept a single verified advance, otherwise run all.
    if preview and parents[1] != pr["base"]["sha"]:
        header = git("cat-file", "commit", "HEAD^1").partition("\n\n")[0]
        if f"parent {pr['base']['sha']}" not in header.splitlines():
            return []
    # Include both sides of base drift because previews build the raw PR head.
    end = "HEAD^2" if preview else "HEAD"
    paths = git("diff", "--name-only", "--no-renames", "-z", "HEAD^1", end, "--").split("\0")
    return paths if paths.pop() == "" else []


def embed_patterns(ref):
    # Go accepts double-quoted and raw strings for paths containing spaces.
    lines = git("grep", "-z", "-E", r"^[[:space:]]*//go:embed[[:space:]]+", ref, "--", "*.go")
    patterns = []
    for line in lines.splitlines():
        source, directive = line.split("\0")
        folder = PurePosixPath(source.removeprefix(ref + ":")).parent
        for token in re.findall(r'"[^"]*"|`[^`]*`|\S+', directive)[1:]:
            if len(token) >= 2 and token[0] in '"`' and token[-1] == token[0]:
                token = token[1:-1]
            token = token.removeprefix("all:")
            if not re.fullmatch(r"[\w./*? -]+", token):
                # Embeds cannot escape their package directory. For unfamiliar
                # glob syntax or escapes, protect the whole subtree.
                print(f"Unrecognized go:embed syntax in {source!r}. Checking the entire package directory.")
                patterns.append((folder / "*").as_posix())
                break
            patterns.append((folder / token).as_posix())
    return patterns


def scope(paths, patterns):
    if not paths or any(fnmatchcase(p, pat) or fnmatchcase(p, pat + "/*") for p in paths for pat in patterns):
        return dict(docs_only=False, skip_macos=False, tests_only=False)
    code = [p for p in paths if not (p.endswith(".md") or p.startswith("changelog.d/"))]
    other = [p for p in code if p != "tests/verify/test_verify_compact_process.py"
             and not re.fullmatch(r"tests/guards/test_[^/]+\.py", p)
             and not re.fullmatch(r"scripts/test_[^/]+\.(py|mjs)", p)]
    no_mac = all(p.endswith(("_windows.go", "_linux.go", "_windows_test.go", "_linux_test.go")) for p in other)
    tests = bool(code) and all(p.endswith("_test.go") for p in other)
    return dict(docs_only=not code, skip_macos=no_mac, tests_only=tests)


def preview_flags(merged, head, merge_patterns, head_patterns):
    # release.yml also handles portable-only PRs. Keep its former preview path
    # filter here, using the merge diff for routing and the raw head for builds.
    inputs = ("scripts/", "tests/guards/", "tests/verify/", "cmd/", "internal/")
    relevant = not merged or any(
        p == ".github/workflows/release.yml" or p.startswith(inputs) or p.endswith(".go")
        or ("/" not in p and p.startswith(("build.", "go.")))
        for p in merged
    )
    flags = scope(head, head_patterns)
    flags["skip_portable"] = scope(merged, merge_patterns)["skip_macos"]
    flags["skip_preview"] = not relevant or flags["tests_only"]
    return flags


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--preview", action="store_true")
    args = parser.parse_args()
    flags = scope([], [])
    if os.environ["GITHUB_EVENT_NAME"] == "pull_request":
        try:
            event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_text(encoding="utf-8"))
            paths = changed_paths(event["pull_request"], args.preview)
            if args.preview:
                merged = changed_paths(event["pull_request"], False)
                flags = preview_flags(merged, paths, embed_patterns("HEAD") if merged else [],
                                      embed_patterns("HEAD^2") if paths else [])
            elif paths:
                flags = scope(paths, embed_patterns("HEAD"))
        except (KeyError, OSError, ValueError, subprocess.CalledProcessError):
            print("Could not establish the PR diff or embedded resources, running all checks.")
    with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as output:
        for name, value in flags.items():
            line = f"{name}={str(value).lower()}"
            print(line)
            print(line, file=output)
