#!/usr/bin/env bash
set -euo pipefail

# Repeatable host + Windows ARM64 build, vet, unit, race, and codesign gate runner.
# Never leaves build binaries in the repository root.
#
# Usage:
#   bash tools/windows-qa/run-gates.sh [--artifacts-dir DIR] [--skip-full-test]

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
ARTIFACTS_DIR=""
SKIP_FULL_TEST=0

while [[ $# -gt 0 ]]; do
	case "$1" in
	--artifacts-dir)
		ARTIFACTS_DIR="$2"
		shift 2
		;;
	--skip-full-test)
		SKIP_FULL_TEST=1
		shift
		;;
	-h | --help)
		sed -n '3,10p' "$0"
		exit 0
		;;
	*)
		echo "unknown argument: $1" >&2
		exit 2
		;;
	esac
done

TMP_OUT="$(mktemp -d /tmp/cove-winqa-gates.XXXXXX)"
cleanup() {
	rm -rf "$TMP_OUT"
}
trap cleanup EXIT

cd "$ROOT"

echo "==> [1/6] go build ./..."
go build ./...

echo "==> [2/6] go vet ./..."
go vet ./...

echo "==> [3/6] Host build + codesign (cmd/cove/vz.entitlements)"
go build -o "$TMP_OUT/cove" ./cmd/cove
codesign -s - -f --entitlements cmd/cove/vz.entitlements "$TMP_OUT/cove"
codesign -dv --entitlements - "$TMP_OUT/cove" 2>&1 | grep -q "com.apple.security.virtualization"
echo "    verified com.apple.security.virtualization entitlement on $TMP_OUT/cove"

echo "==> [4/6] Windows ARM64 CGO_ENABLED=0 build, vet, and test compilation"
WIN_TEST_DIR="$TMP_OUT/win-arm64-tests"
mkdir -p "$WIN_TEST_DIR"
GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go build ./cmd/vz-agent ./cmd/cove-screen ./cmd/cove-audio ./internal/winclipboard
GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go vet ./cmd/vz-agent ./cmd/cove-screen ./cmd/cove-audio ./internal/winclipboard
GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go test -c -o "$WIN_TEST_DIR/" ./cmd/vz-agent ./cmd/cove-screen ./cmd/cove-audio
ls -lh "$WIN_TEST_DIR/"

if [[ -n "$ARTIFACTS_DIR" ]]; then
	mkdir -p "$ARTIFACTS_DIR/win-arm64-tests"
	cp -f "$WIN_TEST_DIR"/*.test.exe "$ARTIFACTS_DIR/win-arm64-tests/"
fi

echo "==> [5/6] Targeted race tests"
go test -race ./agentsandbox ./internal/... ./cmd/cove-screen ./cmd/cove-windows-tools ./cmd/vz-agent ./cmd/cove-audio
go test -race ./cmd/cove -run 'Test(VZDisplay|VZLaunch|WindowsMachineIdentifier|CloneVMWindows|Screenshot|Headless|GUI|Windows)'

if [[ "$SKIP_FULL_TEST" -eq 0 ]]; then
	echo "==> [6/6] Full go test ./..."
	go test ./... -count=1 -timeout 300s
else
	echo "==> [6/6] Skipped full go test ./... (--skip-full-test)"
fi

echo "PASS: all build, vet, cross-compile, codesign, and test gates succeeded"
