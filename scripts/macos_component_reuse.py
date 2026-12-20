"""PR-only Apple Silicon acceptance of an actual Manager component in two package layouts.

Uses the pinned assembler's frozen asset, unpack, signature, copy and provenance checks
without manufacturing SDK receipts or claiming to assemble a full emulator package.
"""

import argparse
import importlib.util
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import tempfile


PACKAGE_VERSIONS = ("0.56.0", "0.56.1")
CORE_BUILD = "0.55.0"  # Layout metadata only, not a packaged core.


def need(condition, reason):
    if not condition:
        raise RuntimeError(reason)


def reject(call, kind, expected):
    try:
        call()
    except kind as error:
        need(expected in str(error), f"Unexpected rejection, wanted {expected!r}: {error}")
        return
    raise RuntimeError(f"Expected rejection: {expected}")


def load_assembler(checkout):
    path = checkout / "ports/macos/package.py"
    spec = importlib.util.spec_from_file_location("pinned_macos_assembler", path)
    assembler = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(assembler)
    return assembler


def frozen(assembler, version, tag, revision):
    table = assembler.pins.load_pins()
    for name, row in table["components"].items():
        if name == "manager":
            row.update(tag=tag, commit=revision)
        else:
            # Syntactically valid but unrelated records: these components are never fetched or used.
            row.update(tag=row.get("tag") or "v1.0.0", commit="1" * 40)
    table["version"] = version
    return table


def options(version, cache, source, revision, dest, frozen_file, work):
    # The positive case verifies only the Manager unit. The real assemble entry point is also
    # tested below: missing/wrong frozen inputs must fail before it looks for the SDK or core.
    return argparse.Namespace(version=version, resolved_components=frozen_file, output=dest,
                              manager_component=True, components_dir=cache, component_cache=None,
                              manager_source=source, manager_revision=revision, runtime_root=work / "no-sdk",
                              emulator=work / "no-core")


def copy_layout(assembler, unpacked, receipt, pin, artifact, version, output):
    component = assembler.mgr_component
    stats = {"copiedFiles": 0, "clonedFiles": 0}
    output.mkdir()
    for directory in ("ModAVD.app", "tools"):
        assembler.copy_tree(unpacked / directory, output / directory, stats)
    provenance = output / "provenance/manager"
    provenance.mkdir(parents=True)
    for name in ("LICENSE", "NOTICE", component.CHECKSUMS, component.RECEIPT):
        assembler.copy_file(unpacked / name, provenance / name, stats)
    assembler.write_json(output / "provenance/components.json",
                         {"manager": {**pin, **artifact, "platform": assembler.PLATFORM}})
    identity = {"schema": 1, "platform": assembler.PLATFORM, "version": version, "build": CORE_BUILD,
                "channel": "local-development", "profile": "custom",
                "components": {"manager": {**{k: pin[k] for k in ("repo", "commit", "tag")},
                                          "version": receipt["managerVersion"], **artifact}}}
    identity_path = output / "modavd-manifest.json"
    assembler.write_json(identity_path, identity)
    assembler.verify_component_provenance(output, receipt, component.read_json(identity_path))
    component.native(output, receipt["managerVersion"], receipt["protocol"], probe=True)
    return {path: assembler.digest(output / path)
            for path in sorted(n for n in component.FILES if n.startswith(("ModAVD.app/", "tools/")))}


def prove(args, work):
    assembler = load_assembler(args.builder)
    builder = assembler.manager_module()
    component = assembler.mgr_component
    pin_commit = builder.manager_builder_pin(args.manager_source, args.revision)
    need(builder.checked_builder() == pin_commit, "Native preview is not running from the Manager's exact builder pin")
    state = builder.source_state(args.manager_source, args.revision)
    builder.checked_tag(args.manager_source, args.tag, args.revision)
    name = component.asset_name(args.tag)
    need(args.archive.is_file() and not args.archive.is_symlink() and args.archive.name == name,
         "Expected the actual build's named Mac ZIP")

    cache = work / "cache"
    assets = cache / "manager" / args.tag
    assets.mkdir(parents=True)
    cached = assets / name
    shutil.copyfile(args.archive, cached)
    digest = assembler.digest(args.archive)
    sums_file = assets / assembler.pins.MANAGER_SUMS
    windows_name = assembler.pins.manager_asset(args.tag, "win-x64")
    # This file represents a local preview Release, not GitHub or independently published bytes.
    rows = {name: digest, windows_name: "0" * 64}
    def sums(values):
        sums_file.write_text("".join(f"{h}  {n}\n" for n, h in sorted(values.items())), encoding="ascii", newline="\n")
    sums(rows)
    artifact = {"asset": name, "sha256": digest}
    checks = {}
    receipt = None
    for version in PACKAGE_VERSIONS:
        record = cache / f"resolved-{version}.json"
        assembler.write_json(record, frozen(assembler, version, args.tag, args.revision))
        output = work / f"layout-{version}"
        pin = assembler.release_records(options(version, cache, args.manager_source, args.revision, output, record, work))["manager"]
        checked = assembler.pins.fetch_manager_platform(cache, pin, assembler.PLATFORM, offline=True)
        extracted = work / f"zip-{version}"
        component.unpack(checked, extracted)
        picked = component.verify(extracted, args.tag, state, builder, expected_builder=pin_commit, probe=True)
        need(picked["toolchain"] == builder.pinned_go(args.manager_source),
             "Packaged Go toolchain differs from the frozen source")
        need(receipt is None or picked == receipt, "Manager receipt changed across the two package layouts")
        receipt = picked
        checks[version] = copy_layout(assembler, extracted, receipt, pin, artifact, version, output)
        need(checks[version] == {n: assembler.digest(extracted / n) for n in checks[version]},
             "Manager bytes changed while copying the signed payload")
        print(f"Verified Manager {args.tag} in package layout {version} (no SDK/core)", flush=True)

    first, second = PACKAGE_VERSIONS
    need(checks[first] == checks[second], "App, signatures or tools changed across package versions")
    other = work / "unexpected-output"
    record = cache / f"resolved-{second}.json"
    def forbidden(version=second, revision=args.revision, using=record, inputs=cache):
        assembler.assemble(options(version, inputs, args.manager_source, revision, other, using, work))
    reject(lambda: forbidden(version=first), ValueError, "Resolved component table is for")
    reject(lambda: forbidden(revision="0" * 40), RuntimeError, "differs from the frozen Manager release")
    sums({**rows, name: "0"*64})
    reject(forbidden, ValueError, "differs from SHA256SUMS.txt")
    missing = work / "windows-only"
    windows_assets = missing / "manager" / args.tag
    windows_assets.mkdir(parents=True)
    (windows_assets / windows_name).write_bytes(b"Unrelated Windows-only preview input")
    (windows_assets / assembler.pins.MANAGER_SUMS).write_text(
        f"{assembler.digest(windows_assets / windows_name)}  {windows_name}\n", encoding="ascii", newline="\n")
    reject(lambda: forbidden(inputs=missing), RuntimeError, "Mac distribution unavailable")
    reject(lambda: component.verify(work / f"zip-{second}", args.tag, state, builder, expected_builder="0"*40),
           ValueError, "frozen tag, source, builder or platform")
    # Mutate a staged copy only, never the source, downloaded archive or a machine installation.
    layout = work / f"layout-{second}"
    plist = layout / component.PLIST
    plist.write_bytes(plist.read_bytes() + b"\n")
    identity = component.read_json(layout / "modavd-manifest.json")
    reject(lambda: assembler.verify_component_provenance(layout, receipt, identity), RuntimeError,
           "Copied Manager file differs")
    reject(lambda: component.native(layout, receipt["managerVersion"], receipt["protocol"], probe=False),
           subprocess.CalledProcessError, "/usr/bin/codesign")
    need(not other.exists() and assembler.digest(args.archive) == digest, "Rejected output or changed accepted ZIP")
    return {"scope": "Native Manager-only reuse; no SDK, core, complete emulator assembly or release",
            "managerTag": args.tag, "managerRevision": args.revision, "builderCommit": pin_commit,
            "platform": assembler.PLATFORM, "protocol": receipt["protocol"], "signature": receipt["signature"],
            "appNotarized": receipt["appNotarized"], "zip": artifact, "unchanged": checks,
            "negativeChecks": ["wrong package freeze", "wrong Manager commit", "wrong transport SHA-256",
                               "Windows-only cache", "wrong builder pin", "copied plist hash and strict signature"]}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--builder", type=Path, required=True)
    parser.add_argument("--manager-source", type=Path, required=True)
    parser.add_argument("--revision", required=True)
    parser.add_argument("--tag", required=True)
    parser.add_argument("--archive", type=Path, required=True)
    parser.add_argument("--evidence", type=Path, required=True)
    args = parser.parse_args()
    need(sys.platform == "darwin" and platform.machine() == "arm64", "Manager reuse acceptance requires Apple Silicon")
    need(os.environ.get("GITHUB_ACTIONS") != "true" or os.environ.get("GITHUB_EVENT_NAME") == "pull_request",
         "This component reuse check is for PR previews only")
    args.builder, args.manager_source = args.builder.resolve(strict=True), args.manager_source.resolve(strict=True)
    args.evidence = args.evidence.absolute()
    parent = args.evidence.parent
    need(not args.evidence.exists() and not args.evidence.is_symlink()
         and all(not parent.resolve().is_relative_to(root) for root in (args.builder, args.manager_source)),
         "Use a fresh evidence path outside both source checkouts")
    parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="manager-reuse-", dir=parent) as directory:
        evidence = prove(args, Path(directory).resolve())
    data = json.dumps(evidence, indent=2) + "\n"
    with args.evidence.open("x", encoding="utf-8", newline="\n") as out:
        out.write(data)
    print(data, end="")


if __name__ == "__main__":
    main()
