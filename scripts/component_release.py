"""Manager component release: Git identity, read-only preview and the final exact asset set."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import zipfile

sys.path.insert(0, str(Path(__file__).resolve().parent))
from prepare_component_version import version_parts

REPO = "ModAVD/ModAVDManager"
TOOLS = "ModAVD/ModAVD"
PLATFORMS = ("win-x64", "macos-arm64", "linux-x64")
SHA = r"[0-9a-f]{40}"
DIGEST = r"[0-9a-f]{64}"
PREVIEW = "v1.0.0"


def require(condition, message):
    if not condition:
        raise ValueError(message)


def git(repo, *args):
    return subprocess.check_output(["git", "-C", str(repo), *args], encoding="utf-8").strip()


def api(path, *args):
    output = subprocess.check_output(["gh", "api", "--hostname", "github.com", *args, path],
                                     encoding="utf-8")
    return json.loads(output)


def all_releases():
    return [rel for page in api(f"repos/{REPO}/releases?per_page=100", "--paginate", "--slurp") for rel in page]


def parts(tag):
    require(isinstance(tag, str) and tag.startswith("v"), "expected a vX.Y.Z tag")
    return version_parts(tag[1:])


def formal_tag(tag):
    try:
        parts(tag)
        return True
    except ValueError:
        return False


def remote_tag(tag):
    parts(tag)
    obj = api(f"repos/{REPO}/git/ref/tags/{tag}")["object"]
    # A lightweight ref points to the commit; an annotated (possibly nested) ref points to a tag object.
    for _ in range(12):
        require(re.fullmatch(SHA, obj["sha"]), "unexpected Git object identity")
        if obj["type"] == "commit":
            return obj["sha"]
        require(obj["type"] == "tag", "tag does not refer to a commit")
        obj = api(f"repos/{REPO}/git/tags/{obj['sha']}")["object"]
    raise ValueError("too many nested tag objects")


def commit_for(repo, ref):
    return git(repo, "rev-parse", "--verify", f"{ref}^{{commit}}")


def ancestor(repo, parent, child):
    subprocess.run(["git", "-C", str(repo), "merge-base", "--is-ancestor", parent, child],
                   check=True)


def validate(repo, tag, checked, published):
    number = parts(tag)
    require(number[0] >= 1, "independent Manager releases start at v1.0.0; 0.x is the historical layout")
    require(re.fullmatch(SHA, checked), "expected exact commit")
    commit = commit_for(repo, "refs/tags/" + tag)
    require(commit == checked == commit_for(repo, "HEAD"), "tag, source and checkout must match")
    ancestor(repo, commit, "refs/remotes/origin/main")
    for seen in git(repo, "tag", "--list").splitlines():
        if seen != tag and formal_tag(seen):
            require(parts(seen) < number, f"{tag} must be greater than occupied {seen}")
    require(not any(r["tag_name"] == tag for r in published), "release already exists (includes drafts)")
    formal = [r["tag_name"] for r in published if not r["draft"] and not r["prerelease"] and formal_tag(r["tag_name"])]
    previous = max(formal, key=parts, default="")
    prevcommit = ""
    if previous:
        require(parts(previous) < number, "not newer than the previous official release")
        prevcommit = commit_for(repo, "refs/tags/" + previous)
        ancestor(repo, prevcommit, commit)
    return dict(tag=tag, version=tag[1:], commit=commit, previous=previous, previous_commit=prevcommit)


def tag_event(repo, event, payload, ref, sha):
    require(payload["repository"]["full_name"] == REPO, "not the organization repository")
    if event == "push":
        require(ref.startswith("refs/tags/") and ref == payload["ref"]
                and payload["created"] is True and payload["deleted"] is False
                and payload["forced"] is False and payload["before"] == "0" * 40,
                "only a new tag push is allowed; deletion/rewrite refused")
        tag = ref.removeprefix("refs/tags/")
        parts(tag)
        after = payload["after"]
        require(re.fullmatch(SHA, after) and re.fullmatch(SHA, sha), "invalid pushed object")
        tag_ref = "refs/tags/" + tag
        # GitHub can report a peeled SHA for an annotated tag.
        require(after in (git(repo, "rev-parse", tag_ref), commit_for(repo, tag_ref))
                and commit_for(repo, sha) == commit_for(repo, after), "pushed tag object does not match")
        return tag, commit_for(repo, after)
    require(event == "workflow_dispatch" and ref == "refs/heads/main", "retry only from organization main")
    tag = payload["inputs"]["tag"]
    parts(tag)
    return tag, commit_for(repo, "refs/tags/" + tag)


def preview_clone(repo, dest, commit):
    require(re.fullmatch(SHA, commit), "expected exact preview commit")
    # Synthetic refs belong exclusively to this fresh local clone, never to a remote or the original checkout.
    subprocess.run(["git", "clone", "--quiet", "--no-local", "--no-tags", "--no-checkout", str(repo), str(dest)],
                   check=True)
    git(dest, "checkout", "--quiet", "--detach", commit)
    git(dest, "update-ref", "refs/remotes/origin/main", commit)
    git(dest, "-c", "tag.gpgSign=false", "tag", PREVIEW, commit)


def builder_pin(repo):
    path = repo / "scripts/macos-builder.sha"
    if path.is_symlink() or not path.is_file():
        return ""
    match = re.fullmatch(rb"([0-9a-f]{40})\n?", path.read_bytes())
    return match[1].decode("ascii") if match else ""


def validate_retry_runs(runs, tag, commit, current_id, omitted):
    earlier = [r for r in runs if str(r["id"]) != current_id and r["event"] in ("push", "workflow_dispatch")
               and r.get("display_title") == f"Release {tag}" and r.get("repository", {}).get("full_name") == REPO]
    confirmed = False
    for run in earlier:
        require(run["status"] == "completed" and run["conclusion"] in ("failure", "cancelled", "timed_out",
                "action_required", "startup_failure", "stale"), "an earlier run is active or already succeeded")
        if run["event"] == "push":
            require(run["head_sha"] == commit, "prior push tag commit differs from current tag")
            confirmed = True
        else:
            require(run.get("head_branch") == "main", "prior dispatch did not run from main")
            pages = api(f"repos/{REPO}/actions/runs/{int(run['id'])}/jobs?filter=latest&per_page=100",
                        "--paginate", "--slurp")
            jobs = [job for page in pages for job in page["jobs"] if job["name"].startswith("Verified ")]
            passed = [job for job in jobs if job.get("conclusion") == "success"]
            # A dispatch cancelled before validation published no identity. It neither proves a match nor
            # invalidates a verified prior run. A positively identified different commit is never ignored.
            if passed:
                require(len(passed) == 1 and passed[0]["name"] == f"Verified {tag} {commit}",
                        "prior dispatch has no matching verified tag commit")
                confirmed = True
    require(not omitted or confirmed, "omitting a platform requires a verified previous run of this tag commit")


def verify_preview_builder(pin):
    require(re.fullmatch(SHA, pin), "preview needs an exact builder commit")
    comparison = api(f"repos/{TOOLS}/compare/{pin}...main")
    if comparison["merge_base_commit"]["sha"] == pin:
        return
    pages = api(f"repos/{TOOLS}/commits/{pin}/pulls?per_page=100", "--paginate", "--slurp")
    matches = [pr for page in pages for pr in page if pr.get("state") == "open" and pr["head"]["sha"] == pin
               and pr["base"]["ref"] == "main" and pr["base"]["repo"]["full_name"] == TOOLS]
    require(matches, "preview builder is neither on organization main nor the exact head of its open PR")


def identify(repo, event, payload, ref, sha):
    pin = builder_pin(repo)
    if event == "pull_request":
        pr = payload["pull_request"]
        commit, base = pr["head"]["sha"], pr["base"]["sha"]
        require(re.fullmatch(SHA, base) and commit_for(repo, "HEAD") == commit, "wrong PR checkout")
        baseline = git(repo, "merge-base", commit, base)
        with tempfile.TemporaryDirectory() as tmp:
            src = Path(tmp) / "preview"
            preview_clone(repo, src, commit)
            git(src, "-c", "tag.gpgSign=false", "tag", "v0.0.1", baseline)
            identity = validate(src, PREVIEW, commit, [dict(tag_name="v0.0.1", draft=False, prerelease=False)])
        return dict(**identity, channel="preview", builder=pin)
    tag, expected = tag_event(repo, event, payload, ref, sha)
    if event == "workflow_dispatch":
        # display_title is our validated tag contract; head_sha on a manual run is main, NOT the tag commit.
        pages = api(f"repos/{REPO}/actions/workflows/release.yml/runs?per_page=100",
                    "--paginate", "--slurp")
        old = [r for page in pages for r in page["workflow_runs"]]
        omitted = any(str(payload["inputs"].get(k, "true")).lower() == "false" for k in ("build_macos", "build_linux"))
        validate_retry_runs(old, tag, expected, os.environ["GITHUB_RUN_ID"], omitted)
    identity = validate(repo, tag, expected, all_releases())
    require(remote_tag(tag) == expected, "live tag differs from the checked commit")
    require(pin, "release blocked: pin the merged macOS builder in scripts/macos-builder.sha")
    # Comparing a fixed commit against main (not building from main) rejects an unmerged builder PR.
    compare = api(f"repos/{TOOLS}/compare/{pin}...main")
    require(compare["merge_base_commit"]["sha"] == pin, "macOS builder not in organization main history")
    return dict(**identity, channel="release", builder=pin)


def output(values):
    with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8", newline="\n") as out:
        for key, value in values.items():
            require("\r" not in value and "\n" not in value, "invalid multi-line job output")
            print(f"{key}={value}", file=out)


def notes(repo, previous, commit):
    require(re.fullmatch(SHA, commit) and (not previous or re.fullmatch(SHA, previous)), "invalid notes revision")
    args = (["diff", "-z", "--name-only", "--diff-filter=A", "--no-renames", previous, commit, "--", "changelog.d"]
            if previous else ["ls-tree", "-z", "-r", "--name-only", commit, "--", "changelog.d"])
    files = subprocess.check_output(["git", "-C", str(repo), *args]).decode().split("\0")
    kinds = {"feat": ("新增", "Added"), "fix": ("修复", "Fixed"),
             "change": ("变更", "Changed"), "remove": ("移除", "Removed")}
    groups = {k: [] for k in kinds}
    for path in sorted(files):
        match = re.fullmatch(r"changelog\.d/[^/]+\.(feat|fix|change|remove)\.md", path)
        if not match:
            continue
        lines = git(repo, "show", f"{commit}:{path}").splitlines()
        require(len(lines) == 2 and all(line.strip() for line in lines), f"expected two non-empty lines in {path}")
        groups[match[1]].append(lines)
    blocks = [f"## {labels[i]}\n\n" + "\n".join("- " + line[i] for line in groups[kind])
              for i in range(2) for kind, labels in kinds.items() if groups[kind]]
    return "\n\n".join(blocks) or "无用户可见改动 / No user-visible changes"


def filehash(path):
    with open(path, "rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def filename(version, platform):
    version_parts(version)
    require(platform in PLATFORMS, "unsupported manager platform")
    return f"ModAVDManager-{version}-{platform}.zip"


def unique(entries):
    data = {}
    for key, value in entries:
        require(key not in data, f"duplicate JSON key {key}")
        data[key] = value
    return data


def check_zip(path, platform, version, commit, builder=None):
    with zipfile.ZipFile(path) as z:
        names = z.namelist()
        require(len(names) == len(set(names)), "duplicate ZIP members")
        metadata = ".modavd-manager-build.json" if platform == "macos-arm64" else "modavd-manager.json"
        m = json.loads(z.read(metadata), object_pairs_hook=unique)
        if platform == "macos-arm64":
            require(m.get("schema") == 4 and m.get("platform") == platform and m.get("revision") == commit
                    and m.get("tag") == "v" + version and m.get("managerVersion") == version
                    and m.get("builderRepo") == TOOLS and isinstance(builder, str) and re.fullmatch(SHA, builder)
                    and m.get("builderCommit") == builder
                    and "version" not in m and "build" not in m, "wrong macOS component identity")
            required = {"ModAVD.app/Contents/Info.plist", "tools/modavd", "tools/modavd-manager",
                        "ModAVD.app/Contents/MacOS/ModAVD", "ModAVD.app/Contents/_CodeSignature/CodeResources",
                        "LICENSE", "NOTICE", metadata, "SHA256SUMS.json"}
            require(set(names) == required, "unexpected or incomplete macOS archive")
            # Full architecture, signing, plist and guest checks run in the native builder.
            mac_files = {n for n in names if not n.endswith("/") and n != "SHA256SUMS.json"}
            hashes = json.loads(z.read("SHA256SUMS.json"), object_pairs_hook=unique)
            require(isinstance(hashes, dict) and set(hashes) == mac_files, "incomplete macOS checksum manifest")
            for n in sorted(mac_files):
                with z.open(n) as f:
                    require(hashlib.file_digest(f, "sha256").hexdigest() == hashes[n], f"wrong macOS SHA-256 for {n}")
            return
        require(m.get("version") == version, "wrong manager version in archive")
        if platform == "win-x64":
            required = {"ModAVD.exe", "tools/modavd.exe", "LICENSE", "NOTICE", "LICENSES/Go-LICENSE.txt"}
            require(set(names) == required | {metadata}, "unexpected Windows ZIP member set")
        else:
            require(m.get("platform") == platform and m.get("revision") == commit, "wrong Linux component identity")
            required = {"modavd", "modavd-gui", "LICENSE", "NOTICE", "README.txt", "LICENSES/Go-LICENSE.txt"}
            require(required <= set(names), "incomplete Linux archive")
            require(all(n in required | {metadata} or re.fullmatch(r"LICENSES/[A-Za-z0-9_.-]+\.txt", n)
                        for n in names), "unexpected Linux ZIP member")
        hashes = m.get("files")
        require(isinstance(hashes, dict) and set(hashes) == set(names) - {metadata}, "incomplete checksum manifest")
        for member, expected in hashes.items():
            with z.open(member) as f:
                require(hashlib.file_digest(f, "sha256").hexdigest() == expected, f"wrong SHA-256 for {member}")


def assemble(assets, version, commit, states, expected, existing=False, builder=None):
    require(states["win-x64"] == "success", "Windows must succeed")
    require(all(s in ("success", "failure", "skipped") for s in states.values()),
            "cancelled or unrecognized build result")
    selected = {filename(version, p): p for p in PLATFORMS if states[p] == "success"}
    require(all(p.is_file() and not p.is_symlink() for p in assets.iterdir())
            and set(p.name for p in assets.iterdir()) == (set(selected) | ({"SHA256SUMS.txt"} if existing else set())), "unexpected or missing release artifact")
    sums = {}
    for name in sorted(selected):
        p = selected[name]
        digest = filehash(assets / name)
        require(re.fullmatch(DIGEST, expected.get(p, "")) and digest == expected[p],
                f"ZIP differs from the natively accepted {p} artifact")
        check_zip(assets / name, p, version, commit, builder)
        sums[name] = digest
    checks = assets / "SHA256SUMS.txt"
    table = "".join(f"{h}  {n}\n" for n, h in sums.items()).encode("ascii")
    if existing:
        require(checks.read_bytes() == table, "assembled checksum table changed")
    else:
        checks.write_bytes(table)


def platform_notes(states, preview=False):
    lines = ["## 平台 / Platforms", ""]
    reason = {"success": "已包含 / included", "failure": "构建或验收失败 / build or validation failed",
              "skipped": "预览未选择此平台 / omitted from preview" if preview else "重试时未选择 / omitted on manual retry"}
    for p in PLATFORMS:
        lines.append(f"- {p}: {reason[states[p]]}")
    if states["macos-arm64"] == "success":
        lines.append("- macOS: 仅 ad-hoc 完整性签名，未经 Developer ID 签名或公证。 "
                     "Ad-hoc integrity signature only; not Developer ID signed or notarized.")
    if states["linux-x64"] == "success":
        lines.append("- Linux: 实验性管理器后端（命令行、HTTP API 和 MCP），管理页面在浏览器里打开，不含整包。 "
                     "Experimental manager back end (CLI, HTTP API and MCP) with its page in the browser, not an emulator bundle.")
    return "\n".join(lines)


def confirm_published(release, assets, tag):
    require(release["tag_name"] == tag and not release["draft"] and not release["prerelease"], "not a final release")
    by_name = {a["name"]: a for a in release["assets"]}
    require(len(by_name) == len(release["assets"]) and set(by_name) == {p.name for p in assets.iterdir()},
            "published release asset set mismatch")
    for name, a in by_name.items():
        path = assets / name
        require(a.get("state") == "uploaded" and a.get("size") == path.stat().st_size
                and a.get("digest") == "sha256:" + filehash(path), f"published asset mismatch: {name}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="action", required=True)
    sub.add_parser("identify")
    preview = sub.add_parser("preview-clone")
    preview.add_argument("destination", type=Path)
    preview.add_argument("commit")
    builder = sub.add_parser("verify-preview-builder")
    builder.add_argument("pin")
    digest = sub.add_parser("job-digest")
    digest.add_argument("path", type=Path)
    for action in ("assemble", "publish"):
        p = sub.add_parser(action)
        if action == "assemble":
            p.add_argument("--incoming", type=Path, required=True)
            p.add_argument("--preview", action="store_true")
        p.add_argument("--version", required=True)
        p.add_argument("--commit", required=True)
        p.add_argument("--previous", required=False, default="")
        p.add_argument("--assets", required=True, type=Path)
        p.add_argument("--notes", required=True, type=Path)
    args = parser.parse_args()
    repo = Path.cwd()
    if args.action == "identify":
        event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_bytes())
        values = identify(repo, os.environ["GITHUB_EVENT_NAME"], event, os.environ["GITHUB_REF"], os.environ["GITHUB_SHA"])
        toolchain = re.findall(r"^toolchain go([0-9]+\.[0-9]+\.[0-9]+)$", (repo / "go.mod").read_text(), re.M)
        require(len(toolchain) == 1, "invalid go.mod toolchain")
        output(dict(**values, go=toolchain[0]))
    elif args.action == "preview-clone":
        preview_clone(repo, args.destination, args.commit)
    elif args.action == "verify-preview-builder":
        verify_preview_builder(args.pin)
    elif args.action == "job-digest":
        output({"sha256": filehash(args.path)})
    else:
        states = dict(zip(PLATFORMS, (os.environ[k + "_RESULT"] for k in ("WIN", "MAC", "LINUX"))))
        hashes = dict(zip(PLATFORMS, (os.environ.get(k + "_SHA", "") for k in ("WIN", "MAC", "LINUX"))))
        tag = "v" + args.version
        parts(tag)
        require(commit_for(repo, "HEAD") == args.commit, "assembly must run at the validated commit")
        if args.action == "publish":
            # Never grant a PR a publish path, even if a workflow edit accidentally calls the wrong mode.
            payload = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_bytes())
            source_tag, resolved = tag_event(repo, os.environ["GITHUB_EVENT_NAME"], payload,
                                             os.environ["GITHUB_REF"], os.environ["GITHUB_SHA"])
            require(source_tag == tag and resolved == args.commit, "unexpected publish source")
            identity = validate(repo, tag, args.commit, all_releases())
            require(identity["previous_commit"] == args.previous, "previous official release changed")
            require(remote_tag(tag) == args.commit, "tag moved before publish")
        if args.action == "assemble":
            args.assets.mkdir(parents=True, exist_ok=False)
            selected = {p for p in PLATFORMS if states[p] == "success"}
            require({d.name for d in args.incoming.iterdir()} == selected, "unexpected artifact directories")
            for p in selected:
                folder = args.incoming / p
                name = filename(args.version, p)
                require(not folder.is_symlink() and list(folder.iterdir()) == [folder / name]
                        and (folder / name).is_file() and not (folder / name).is_symlink(), "invalid platform artifact")
                (folder / name).rename(args.assets / name)
        assemble(args.assets, args.version, args.commit, states, hashes, existing=args.action == "publish", builder=builder_pin(repo))
        preview = args.action == "assemble" and args.preview
        body = (notes(repo, args.previous, args.commit) + "\n\n" + platform_notes(states, preview) + "\n").encode()
        if args.action == "assemble":
            args.notes.write_bytes(body)
        else:
            require(args.notes.read_bytes() == body, "assembled release notes changed")
        if args.action == "publish":
            subprocess.run(["gh", "release", "create", tag, "--repo", f"github.com/{REPO}", "--verify-tag",
                            "--title", f"ModAVDManager {args.version}", "--notes-file", str(args.notes),
                            *map(str, sorted(args.assets.iterdir()))], check=True)
            require(remote_tag(tag) == args.commit, "tag moved after publish; investigate, do not overwrite")
            confirm_published(api(f"repos/{REPO}/releases/tags/{tag}"), args.assets, tag)


if __name__ == "__main__":
    main()
