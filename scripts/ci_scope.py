"""Choose optional PR checks. Only skip work for a verified, nonempty diff."""
import json
import os
from pathlib import Path
import re
import subprocess


def changed_paths(pr, preview):
    def git(*args):
        return subprocess.check_output(["git", *args])

    head = pr["head"]["sha"]
    if not re.fullmatch("[0-9a-f]{40}", head):
        return []
    if preview:
        # Release previews check out the PR head with full history.
        base = pr["base"]["sha"]
        if not re.fullmatch("[0-9a-f]{40}", base) or git("rev-parse", "HEAD").decode().strip() != head:
            return []
        start = base + "...HEAD"
    else:
        # CI checks out the merge result. The base may have advanced since the event.
        parents = git("rev-list", "--parents", "-1", "HEAD").decode().split()
        if len(parents) != 3 or parents[2] != head:
            return []
        start = "HEAD^1..HEAD"
    return git("diff", "--name-only", "--no-renames", "-z", start, "--").decode().split("\0")[:-1]


def scope(paths):
    # Keep embedded resources even if their names look like tests or docs.
    embedded = ("internal/ui/web/", "internal/guest/proxyd/", "internal/i18n/locales/")
    code = [p for p in paths if p.startswith(embedded) or not (p.endswith(".md") or p.startswith("changelog.d/"))]
    docs = bool(paths) and not code
    no_mac = bool(paths) and all(not p.startswith(embedded) and
                                 p.endswith(("_windows.go", "_linux.go", "_windows_test.go", "_linux_test.go"))
                                 for p in code)
    tests = bool(code) and all(not p.startswith(embedded) and p.endswith("_test.go") for p in code)
    return {"docs_only": docs, "skip_macos": no_mac, "tests_only": tests}


if __name__ == "__main__":
    paths = []
    if os.environ["GITHUB_EVENT_NAME"] == "pull_request":
        try:
            event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_text(encoding="utf-8"))
            paths = changed_paths(event["pull_request"], os.environ.get("PREVIEW") == "true")
        except (KeyError, OSError, ValueError, subprocess.CalledProcessError):
            print("Could not establish the PR diff, running all checks.")
    with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as output:
        for name, value in scope(paths).items():
            line = f"{name}={str(value).lower()}"
            print(line)
            print(line, file=output)
