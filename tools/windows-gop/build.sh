#!/bin/bash
set -euo pipefail
export LC_ALL=C
export TZ=UTC

src=$(cd "$(dirname "$0")" && pwd)
out=${1:?usage: build.sh output-directory [--verify-reproducible]}
verify=0
if [[ ${2:-} == "--verify-reproducible" ]]; then
    verify=1
fi
mkdir -p "$out"
linker=${LLD_LINK:-/opt/homebrew/opt/lld/bin/lld-link}
if [[ ! -x "$linker" ]]; then
    echo "lld-link not found at $linker (install Homebrew lld or set LLD_LINK)" >&2
    exit 1
fi

build_pair() {
    local dest=$1
    mkdir -p "$dest"
    for mode in SHIM INSTALLED; do
        local flag=-UINSTALLED_BOOT
        if [[ $mode == INSTALLED ]]; then flag=-DINSTALLED_BOOT; fi
        xcrun clang -target aarch64-unknown-windows -ffreestanding -fshort-wchar \
            -mno-red-zone -fno-stack-protector -fno-stack-check -fno-builtin \
            -g0 -ffile-prefix-map="$src=tools/windows-gop" \
            -Wall -Wextra -Os "$flag" -c "$src/shim.c" -o "$dest/$mode.o"
        "$linker" /subsystem:efi_application /entry:efi_main /machine:arm64 \
            /nodefaultlib /Brepro /debug:none "/out:$dest/$mode.EFI" "$dest/$mode.o"
        rm -f "$dest/$mode.o"
    done
}

build_pair "$out"
if [[ $verify -eq 1 ]]; then
    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' EXIT
    build_pair "$tmp"
    for mode in SHIM INSTALLED; do
        cmp -s "$out/$mode.EFI" "$tmp/$mode.EFI" || {
            echo "error: $mode.EFI is not byte-reproducible" >&2
            exit 1
        }
    done
fi
shasum -a 256 "$out/"*.EFI
