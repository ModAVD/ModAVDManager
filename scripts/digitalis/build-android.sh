#!/usr/bin/env bash
# Linux x86_64 only. All writes, including the upstream Soong build, use a new directory.
set -euo pipefail
ulimit -c 0
mode=candidate
if [[ ${1:-} == --baseline ]]; then
    mode=baseline
    shift
fi
if (( $# != 5 )); then
    echo "usage: $0 [--baseline] PACKAGING AOSP FRAMEWORK_LIBS ARM64_LIBS WORK_PARENT" >&2
    exit 2
fi
here=$(cd -- "$(dirname -- "$0")" && pwd -P)
packaging=631dc9b3fae1a55bff2aa9f67bc546a09c3365fc
source "$here/revisions.sh"
bt=$digitalis_candidate
if [[ $mode == baseline ]]; then
    bt=$digitalis_base
fi
source_top=$(cd -- "$2" && pwd -P)
parent=$(cd -- "$5" && pwd -P)
if [[ "$parent/" == "$source_top/"* || "$parent" =~ [[:space:]] ]]; then
    echo "Choose a work parent outside the input tree with no whitespace in its path" >&2
    exit 2
fi
work=$(mktemp -d "$parent/digitalis-$mode.XXXXXX")
echo "Working directory: $work"
top="$work/aosp"
tools="$work/packaging/scripts"
mkdir -p "$top" "$work/packaging" "$work/home"
if [[ $mode == candidate ]]; then
    cp "$here/lite-fp32.patch" "$here/vk-layer-enumeration.patch" "$work/"
fi
# Extract only the pinned tools, including when the provided checkout is dirty.
git -C "$1" archive "$packaging" | tar -xf - -C "$work/packaging"
export PYTHONDONTWRITEBYTECODE=1
python3 -I - "$source_top" "$work" "$3" "$4" "$mode" "$bt" "$digitalis_base" "$packaging" <<'PY'
import hashlib
import json
from pathlib import Path
import sys

src, work, framework, guest = map(Path, sys.argv[1:5])
mode, bt, base, tools = sys.argv[5:]
sys.path.insert(0, str(work / 'packaging/scripts'))
from fetch_aosp_libs import FRAMEWORK_LIBS, GUEST_LIBS_FROM_IMAGE, elf_machine
from fetch_source import fetch_project
import lock

manifest = json.loads((src / '.digitalis-sources.json').read_text())
project = manifest['projects'][lock.TRANSLATOR_PATH]
pinned = lock.get_project(lock.get_version(lock.load_lock(), 'android17'), lock.TRANSLATOR_PATH)
if ((manifest['android'], manifest['api']) != ('android17', 37)
        or project['url'] != pinned['url'] or project['commit'] not in (base, bt)):
    raise SystemExit('Expected the pinned Digitalis Android 17 reduced source tree')
# Reuse the same AOSP download for both builds. Fetch only the translator
# from the locked upstream URL, never from a URL supplied by the caller.
if project['commit'] != bt:
    fetch_project(work / 'override', dict(pinned, commit=bt), (), ())
    project.update(commit=bt, ref=bt)
inputs = {}
for directory, libs, arch, dest in ((framework, FRAMEWORK_LIBS, 62, 'framework'),
                                    (guest, GUEST_LIBS_FROM_IMAGE, 183, 'guest')):
    (work / dest).mkdir()
    for name in libs:
        data = (directory / name).read_bytes()
        if data[4:6] != b'\x02\x01' or elf_machine(data) != arch:
            raise SystemExit(f'Wrong ELF architecture for {directory / name}')
        (work / dest / name).write_bytes(data)
        inputs[f'{dest}/{name}'] = hashlib.sha256(data).hexdigest()
manifest['modavd'] = dict(mode=mode, packaging=tools, libraries=inputs)
if mode == 'candidate':
    for name in ('lite-fp32', 'vk-layer-enumeration'):
        key = name.replace('-', '_') + '_patch_sha256'
        manifest['modavd'][key] = hashlib.sha256((work / f'{name}.patch').read_bytes()).hexdigest()
(work / 'sources.json').write_text(json.dumps(manifest, indent=2) + '\n')
PY

# Never hand a caller's checkout or output tree to the upstream build script.
for path in "$source_top"/*; do
    [[ ${path##*/} == out ]] || cp -a --reflink=auto -- "$path" "$top/"
done
translation="$top/frameworks/libs/binary_translation"
if [[ -d "$work/override" ]]; then
    mv "$translation" "$work/input-translation"
    mv "$work/override/frameworks/libs/binary_translation" "$translation"
fi
if [[ $mode == candidate ]]; then
    for name in lite-fp32 vk-layer-enumeration; do
        patch --batch --forward --fuzz=0 -d "$translation" -p1 < "$work/$name.patch"
    done
fi

# Isolate Soong from any parent go.mod. Limit build parallelism on large hosts.
export HOME="$work/home" GOWORK=off GOTOOLCHAIN=local LANG=C.UTF-8 LC_ALL=C.UTF-8
export BUILD_HOSTNAME=local-build BUILD_USERNAME=digitalis-ci
export GOMAXPROCS="${JOBS:-4}" GOMEMLIMIT="${GOMEMLIMIT:-4GiB}"
[[ $GOMAXPROCS =~ ^[1-9][0-9]*$ ]] || exit 2
printf 'module local.digitalis.build\n\ngo 1.25\n' > "$top/go.mod"
sed -e 's/^m --skip-ninja /m --skip-ninja -j"$GOMAXPROCS" /' \
    -e 's/-j"$(nproc)"/-j"$GOMAXPROCS"/' "$tools/build.sh" > "$tools/build-local.sh"
bash "$tools/build-local.sh" "$top" "$work/framework"
bash "$tools/run-host-tests.sh" "$top" "$work/tests"
config="$translation/berberis_config.mk"
python3 "$tools/package_bundle.py" package --config-mk "$config" \
    --product-out "$top/out/target/product/digitalis_prebuilts" --guest-libs "$work/guest" \
    --out "$work/bundle" --android android17 --date "$(date -u +%F)" --username local-build \
    --sources "$work/sources.json" --license "$top/digitalis/LICENSE" --bt-ref "$bt"
python3 "$tools/verify_bundle.py" "$work"/bundle/digitalis-prebuilts-*.tar.gz \
    --top "$top" --config-mk "$config"
sha256sum "$work/bundle/digitalis-prebuilts/system/lib64/libberberis_arm64.so"
