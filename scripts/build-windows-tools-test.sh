#!/usr/bin/env bash
# Exercise the release script's signing policy without compiling or signing.
set -euo pipefail

script=$(cd "$(dirname "$0")" && pwd)/build-windows-tools.sh
tmp=$(mktemp -d)
trap 'rm -r "$tmp"' EXIT
bin="$tmp/bin"
mkdir "$bin"
for cmd in dirname mkdir date rm shasum; do
    ln -s "$(command -v "$cmd")" "$bin/$cmd"
done

cat >"$bin/go" <<'GO'
#!/bin/bash
set -eu
action=$1
while (( $# )); do
    case "$1" in
        -o) file=$2 ;;
        -signing-status) status=$2 ;;
        -manifest-out) manifest=$2 ;;
    esac
    shift
done
: >"$file"
if [[ "$action" == run ]]; then
    : >"${manifest%/*}/install.ps1"
    echo "$status" >"$manifest"
fi
GO
chmod +x "$bin/go"

run() {
    env -i PATH="$bin" COVE_VERSION=test LLD_LINK="$tmp/missing" \
        COVE_WINDOWS_SIGN_CMD="$1" REJECT="$2" /bin/bash "$script" "$out" >"$tmp/log" 2>&1
}

out="$tmp/unsigned"
run "" ""
grep -qx unsigned "$out/manifest.json"

out="$tmp/missing verifier"
if run : ""; then exit 1; fi
grep -q 'require osslsigncode' "$tmp/log"
test ! -e "$out/manifest.json"

cat >"$bin/osslsigncode" <<'VERIFY'
#!/bin/bash
set -eu
[[ $# == 3 && $1 == verify && $2 == -in && -f "$3" ]] || exit 1
[[ ${3##*/} != "$REJECT" ]]
VERIFY
chmod +x "$bin/osslsigncode"

out="$tmp/signer failure"
if run false ""; then exit 1; fi
test ! -e "$out/manifest.json"

for exe in cove-screen.exe vz-agent.exe cove-audio.exe; do
    out="$tmp/reject $exe"
    if run : "$exe"; then exit 1; fi
    grep -Fq "verification failed for $out/$exe" "$tmp/log"
    test ! -e "$out/manifest.json"
done

out="$tmp/verified"
run : ""
grep -qx signed "$out/manifest.json"
