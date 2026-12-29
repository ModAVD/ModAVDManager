#!/usr/bin/env bash
# Copyright 2026 3265204
# Build the Linux x64 programs. Neither needs a C compiler or a graphics library.
set -euo pipefail
cd -- "$(dirname -- "$0")"
out=${OUT_DIR:-out/linux-x64}
mkdir -p "$out"

build() {
    CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$out/$1" "$2"
}

case "${1:-all}" in
    all) build modavd .; build modavd-gui ./cmd/modavd-gui ;;
    cli) build modavd . ;;
    gui) build modavd-gui ./cmd/modavd-gui ;;
    *) echo "Usage: $0 [all|cli|gui]" >&2; exit 2 ;;
esac
