#!/usr/bin/env bash
# Both targets use the same source. Keep binaries outside the manager checkout.
set -euo pipefail
src=$(cd -- "$(dirname -- "$0")" && pwd -P)
cd -- "${1:?usage: workloads/build.sh COMPARISON_DIRECTORY}"
mkdir -p workloads
cd workloads
zig=${ZIG:-zig}
for arch in aarch64 x86_64; do
    flags=(-target "$arch-linux-gnu" -ffreestanding -fno-pie -fno-stack-protector
           -O3 -ffp-contract=off -Wall -Wextra -Werror)
    if [[ $arch == x86_64 ]]; then flags+=(-mcpu=native); fi
    "$zig" cc "${flags[@]}" -c "$src/cpu.c" -o "$arch.o"
    "$zig" ld.lld -static -e _start "$arch.o" -o "cpu-$arch"
done
