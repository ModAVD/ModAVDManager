#!/usr/bin/env bash
# Copyright 2026 3265204
# Build Linux x64 entry points separately. Only the desktop GUI needs GTK.
set -euo pipefail
cd -- "$(dirname -- "$0")"
out=${OUT_DIR:-out/linux-x64}
mkdir -p "$out"

build_cli() {
    CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$out/modavd" .
}

build_gui() {
    pkg-config --exists gtk+-3.0 webkit2gtk-4.1 || {
        echo 'Desktop GUI requires pkg-config, GTK 3 and WebKitGTK 4.1 development files.' >&2
        exit 1
    }
    CGO_ENABLED=1 go build -trimpath -buildvcs=false -tags gtk3 -o "$out/modavd-gui" ./cmd/modavd-gui
}

case "${1:-all}" in
    all) build_cli; build_gui ;;
    cli) build_cli ;;
    gui) build_gui ;;
    browser) CGO_ENABLED=0 go build -trimpath -buildvcs=false -o "$out/modavd-gui-browser" ./cmd/modavd-gui ;;
    *) echo "Usage: $0 [all|cli|gui|browser]" >&2; exit 2 ;;
esac
