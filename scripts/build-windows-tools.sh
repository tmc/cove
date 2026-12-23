#!/usr/bin/env bash
# Build versioned Windows ARM64 guest tools, reproducible GOP EFI shims,
# verified manifest.json, and optional guest tools USB image (.cdr).
#
# Does NOT bundle Windows 11 media or VB-CABLE.
set -euo pipefail

REPO_ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$REPO_ROOT"

VERSION=${COVE_VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo "dev")}
COMMIT=$(git rev-parse --short HEAD 2>/dev/null || echo "none")
DATE=${SOURCE_DATE_EPOCH:+$(date -u -r "$SOURCE_DATE_EPOCH" +%Y-%m-%dT%H:%M:%SZ)}
DATE=${DATE:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}
OUT_DIR=${1:-"$REPO_ROOT/dist/windows-tools-$VERSION"}

if [[ -n "${COVE_WINDOWS_SIGN_CMD:-}" ]] && ! command -v osslsigncode >/dev/null; then
    echo "error: signed Windows builds require osslsigncode to verify Authenticode signatures" >&2
    exit 1
fi

mkdir -p "$OUT_DIR"

LDFLAGS="-s -w -buildid= -X main.version=$VERSION -X main.commit=$COMMIT -X main.date=$DATE"

echo ">>> building Windows ARM64 guest tools ($VERSION) into $OUT_DIR"
GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "$LDFLAGS -H=windowsgui" -o "$OUT_DIR/cove-screen.exe" ./cmd/cove-screen
GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "$LDFLAGS -H=windowsgui" -o "$OUT_DIR/vz-agent.exe" ./cmd/vz-agent
GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "$LDFLAGS" -o "$OUT_DIR/cove-audio.exe" ./cmd/cove-audio

SHIM_FLAG=()
if [[ -x "${LLD_LINK:-/opt/homebrew/opt/lld/bin/lld-link}" ]] && command -v xcrun >/dev/null 2>&1; then
    echo ">>> building reproducible ARM64 GOP shims"
    bash "$REPO_ROOT/tools/windows-gop/build.sh" "$OUT_DIR" --verify-reproducible
    SHIM_FLAG=(-shim "$OUT_DIR/INSTALLED.EFI")
else
    echo ">>> skipping GOP shim build (lld-link or xcrun not available)"
fi

SIGN_STATUS="unsigned"
SIGNER=""
if [[ -n "${COVE_WINDOWS_SIGN_CMD:-}" ]]; then
    echo ">>> signing Windows ARM64 executables with COVE_WINDOWS_SIGN_CMD"
    exes=("$OUT_DIR/cove-screen.exe" "$OUT_DIR/vz-agent.exe" "$OUT_DIR/cove-audio.exe")
    for exe in "${exes[@]}"; do
        "$COVE_WINDOWS_SIGN_CMD" "$exe"
    done
    for exe in "${exes[@]}"; do
        if ! osslsigncode verify -in "$exe"; then
            echo "error: Authenticode verification failed for $exe" >&2
            exit 1
        fi
    done
    SIGN_STATUS="signed"
    SIGNER="${COVE_WINDOWS_SIGNER:-configured-signer}"
fi

IMAGE="$OUT_DIR/cove-windows-tools-$VERSION-arm64.cdr"
rm -f "$IMAGE"

TOOLS_ARGS=(
    -version "$VERSION"
    -screen "$OUT_DIR/cove-screen.exe"
    -agent "$OUT_DIR/vz-agent.exe"
    -audio "$OUT_DIR/cove-audio.exe"
    -signing-status "$SIGN_STATUS"
    -signer "$SIGNER"
    -manifest-out "$OUT_DIR/manifest.json"
    -o "$IMAGE"
)
if [[ ${#SHIM_FLAG[@]} -gt 0 ]]; then
    TOOLS_ARGS+=("${SHIM_FLAG[@]}")
fi

if [[ -n "${COVE_VIRTIO_ISO:-}" && -n "${COVE_UTM_ISO:-}" ]]; then
    TOOLS_ARGS+=(-virtio-iso "$COVE_VIRTIO_ISO" -utm-iso "$COVE_UTM_ISO")
else
    TOOLS_ARGS+=(-tools-only)
fi

echo ">>> packaging $IMAGE and manifest.json"
go run ./cmd/cove-windows-tools "${TOOLS_ARGS[@]}"

(
    cd "$OUT_DIR"
    shasum -a 256 ./*.exe ./*.cdr ./install.ps1 ./manifest.json ./*.EFI 2>/dev/null > checksums.txt || \
        shasum -a 256 ./*.exe ./*.cdr ./install.ps1 ./manifest.json > checksums.txt
)

echo ">>> ready: $OUT_DIR"
