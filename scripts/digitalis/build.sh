#!/usr/bin/env bash
# Linux x86_64, Clang and static libc++. Use a dedicated Droiduin checkout.
set -euo pipefail
ulimit -c 0
export PYTHONDONTWRITEBYTECODE=1
if (( $# != 1 )); then
    echo "usage: LIBCXX=/prefix $0 DROIDUIN_CHECKOUT" >&2
    exit 2
fi
here=$(cd -- "$(dirname -- "$0")" && pwd -P)
source "$here/revisions.sh"
droiduin=0c0841ffd1cdd9133c1eb4e3ae12023be3491f6b
repo=$(cd -- "$1" && pwd -P)
bridge="$repo/target/bridge"
LIBCXX=${LIBCXX:-$bridge/libcxx/usr}
if [[ ! -d "$LIBCXX/include/c++/v1" || ! -f "$LIBCXX/lib/libc++.a" || ! -f "$LIBCXX/lib/libc++abi.a" ]]; then
    echo "Set LIBCXX to the prefix containing include/c++/v1, lib/libc++.a and lib/libc++abi.a" >&2
    exit 2
fi
LIBCXX=$(cd -- "$LIBCXX" && pwd -P)
# Droiduin generates unquoted paths in make recipes.
if [[ ! -f "$repo/bridge/tools/bp.py" || "$repo$LIBCXX" =~ [[:space:]] ]]; then
    echo "Provide a Droiduin checkout and toolchain paths without whitespace" >&2
    exit 2
fi
mkdir -p "$bridge/dl"
work=$(mktemp -d "$bridge/compare.XXXXXX")
echo "Working directory: $work"

# Export pinned Droiduin tools privately. Select the upstream commit before
# Droiduin applies its glibc compatibility changes. Share only its downloads.
git -C "$repo" archive "$droiduin" bridge | tar -xf - -C "$work"
export_variant() {
    local name=$1 revision=$2 input="$work/input-$1"
    mkdir "$input"
    ln -s "$bridge/dl" "$input/dl"
    sed "s/^DIGITALIS_BT=.*/DIGITALIS_BT=$revision/" "$work/bridge/build.sh" > "$work/bridge/$name.sh"
    grep -Fxq "DIGITALIS_BT=$revision" "$work/bridge/$name.sh"
    DROIDUIN_BRIDGE_DIR="$input" sh "$work/bridge/$name.sh" src
}
bt=frameworks/libs/binary_translation

# Keep the host ABI and initialization semantics used by bridge/build.sh.
flags="-O2 -g1 -fPIC -DANDROID -DNDEBUG -UDEBUG -fno-exceptions -fno-strict-aliasing"
flags+=" -ffp-contract=off -ftrivial-auto-var-init=zero -fno-omit-frame-pointer -Wno-everything"
build_variant() {
    local src=$1 out=$2
    cat "$here/pass.bp" >> "$src/Android.bp"
    cp "$here/latency.cc" "$src/"
    mkdir -p "$out"
    "${CXX:-clang++}" --version > "$out/toolchain.flags"
    python3 -I "$work/bridge/tools/bp.py" "$src" "$out" libberberis_arm64 \
        berberis_program_runner_arm64 berberis_arm64_host_tests context_latency > "$out/build.mk"
    make -s -j"${JOBS:-6}" -f "$out/build.mk" CC="${CC:-clang}" CXX="${CXX:-clang++}" AR="${AR:-llvm-ar}" \
        CFLAGS="$flags" ASFLAGS="-fPIC" CXXFLAGS="$flags -nostdinc++ -isystem $LIBCXX/include/c++/v1" \
        LDFLAGS="-Wl,-z,noexecstack -nostdlib++ -L$LIBCXX/lib -Wl,-Bstatic -lc++ -lc++abi -Wl,-Bdynamic -lpthread -ldl -lrt -lm"
    # The full upstream test binary resolves these relative to its own directory.
    (cd "$src/$bt" && cp --parents cpu_emulation/decoder/arm64_test/arm64_decoder_{encodings,undefined_baseline}.txt \
        cpu_emulation/heavy_optimizer/arm64/arm64_tier_coverage.txt "$out/bin")
}
export_variant baseline "$digitalis_base"
export_variant candidate "$digitalis_candidate"
for name in baseline candidate; do
    build_variant "$work/input-$name/src" "$work/$name"
done
"$here/measure.sh" "$work"
