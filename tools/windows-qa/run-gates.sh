#!/usr/bin/env bash
set -euo pipefail

# Repeatable host + Windows ARM64 build, vet, unit, race, and codesign gate runner.
# Never leaves build binaries or untracked artifacts in the repository.
#
# Usage:
#   bash tools/windows-qa/run-gates.sh [--artifacts-dir DIR] [--skip-full-test]

CALLER_PWD="$PWD"
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
ARTIFACTS_DIR=""
SKIP_FULL_TEST=0

resolve_path() {
	local p="$1"
	if [[ "$p" = /* ]]; then
		printf '%s\n' "$p"
	else
		printf '%s/%s\n' "$CALLER_PWD" "$p"
	fi
}

while [[ $# -gt 0 ]]; do
	case "$1" in
	--artifacts-dir)
		if [[ $# -lt 2 || -z "$2" ]]; then
			echo "error: --artifacts-dir requires a non-empty directory argument" >&2
			exit 2
		fi
		ARTIFACTS_DIR="$(resolve_path "$2")"
		shift 2
		;;
	--artifacts-dir=*)
		val="${1#--artifacts-dir=}"
		if [[ -z "$val" ]]; then
			echo "error: --artifacts-dir requires a non-empty directory argument" >&2
			exit 2
		fi
		ARTIFACTS_DIR="$(resolve_path "$val")"
		shift
		;;
	--skip-full-test)
		SKIP_FULL_TEST=1
		shift
		;;
	-h | --help)
		sed -n '4,8p' "$0"
		exit 0
		;;
	*)
		echo "unknown argument: $1" >&2
		exit 2
		;;
	esac
done

canonical_path() {
	local p="$1"
	local tail=""
	while [[ ! -d "$p" ]]; do
		local base dir
		base="$(basename "$p")"
		dir="$(dirname "$p")"
		if [[ "$dir" == "$p" ]]; then
			break
		fi
		tail="/$base$tail"
		p="$dir"
	done
	local phys
	phys="$(cd "$p" && pwd -P)"
	if [[ "$phys" == "/" ]]; then
		printf '%s\n' "${tail:-/}"
	else
		printf '%s%s\n' "$phys" "$tail"
	fi
}

if [[ -n "$ARTIFACTS_DIR" ]]; then
	ARTIFACTS_DIR="$(canonical_path "$ARTIFACTS_DIR")"
	ROOT_PHYS="$(cd "$ROOT" && pwd -P)"
	case "$ARTIFACTS_DIR" in
	"$ROOT_PHYS" | "$ROOT_PHYS"/*)
		echo "error: --artifacts-dir ($ARTIFACTS_DIR) must be outside repository root ($ROOT_PHYS)" >&2
		exit 2
		;;
	esac
fi

TMP_OUT="$(mktemp -d /tmp/cove-winqa-gates.XXXXXX)"
cleanup() {
	rm -rf "$TMP_OUT"
}
trap cleanup EXIT

cd "$ROOT"

CHECK_GIT_CLEAN=0
if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
	CHECK_GIT_CLEAN=1
	git status --porcelain --untracked-files=all >"$TMP_OUT/git-status-before"
fi

echo "==> [1/6] go build ./..."
go build ./...

echo "==> [2/6] go vet ./..."
go vet ./...

echo "==> [3/6] Host build + codesign (cmd/cove/vz.entitlements)"
go build -o "$TMP_OUT/cove" ./cmd/cove
codesign -s - -f --entitlements cmd/cove/vz.entitlements "$TMP_OUT/cove"
ENTITLEMENTS_OUT="$(codesign -dv --entitlements - "$TMP_OUT/cove" 2>&1)"
if ! grep -Fq "com.apple.security.virtualization" <<<"$ENTITLEMENTS_OUT"; then
	echo "error: signed binary missing com.apple.security.virtualization entitlement" >&2
	exit 1
fi
echo "    verified com.apple.security.virtualization entitlement on $TMP_OUT/cove"

echo "==> [4/6] Windows ARM64 CGO_ENABLED=0 build, vet, and test compilation"
WIN_TEST_DIR="$TMP_OUT/win-arm64-tests"
mkdir -p "$WIN_TEST_DIR"
WIN_ARM64_PKGS=(
	./cmd/vz-agent
	./cmd/cove-screen
	./cmd/cove-audio
	./internal/winclipboard
	./internal/wintransport
)
GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go build "${WIN_ARM64_PKGS[@]}"
GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go vet "${WIN_ARM64_PKGS[@]}"
GOOS=windows GOARCH=arm64 CGO_ENABLED=0 go test -c -o "$WIN_TEST_DIR/" "${WIN_ARM64_PKGS[@]}"

REQUIRED_WIN_TESTS=(
	vz-agent.test.exe
	cove-screen.test.exe
	cove-audio.test.exe
	wintransport.test.exe
)
for bin in "${REQUIRED_WIN_TESTS[@]}"; do
	if [[ ! -f "$WIN_TEST_DIR/$bin" ]]; then
		echo "error: expected compiled Windows ARM64 test binary missing: $bin" >&2
		exit 1
	fi
done
ls -lh "$WIN_TEST_DIR/"

if [[ -n "$ARTIFACTS_DIR" ]]; then
	mkdir -p "$ARTIFACTS_DIR/win-arm64-tests"
	for bin in "${REQUIRED_WIN_TESTS[@]}"; do
		cp -f "$WIN_TEST_DIR/$bin" "$ARTIFACTS_DIR/win-arm64-tests/"
	done
fi

echo "==> [5/6] Targeted race tests"
go test -race \
	./agentsandbox \
	./internal/... \
	./cmd/cove-screen \
	./cmd/cove-windows-tools \
	./cmd/vz-agent \
	./cmd/cove-audio \
	./tools/windows-qa
go test -race ./cmd/cove -run 'Test(VZDisplay|VZLaunch|Windows|CloneVMWindows|Screenshot|Headless|GUI)'

if [[ "$SKIP_FULL_TEST" -eq 0 ]]; then
	echo "==> [6/6] Full go test ./..."
	go test ./... -count=1 -timeout 300s
else
	echo "==> [6/6] Skipped full go test ./... (--skip-full-test)"
fi

if [[ "$CHECK_GIT_CLEAN" -eq 1 ]]; then
	git status --porcelain --untracked-files=all >"$TMP_OUT/git-status-after"
	if ! diff -u "$TMP_OUT/git-status-before" "$TMP_OUT/git-status-after" >"$TMP_OUT/git-status-diff"; then
		echo "error: run-gates.sh polluted repository working tree:" >&2
		cat "$TMP_OUT/git-status-diff" >&2
		exit 1
	fi
fi

echo "PASS: all build, vet, cross-compile, codesign, and test gates succeeded"
