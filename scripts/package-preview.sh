#!/usr/bin/env bash
# Local-only release package preview for open-alex/alex.
set -euo pipefail

die() { printf 'package-preview: %s\n' "$*" >&2; exit 1; }
if [ "${1:-}" = "-h" ] || [ "${1:-}" = "--help" ]; then printf 'Usage: %s [path/to/alex]\n' "$0"; exit 0; fi
[ "$#" -le 1 ] || die "expected at most one argument: [path/to/alex]"

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BIN="${1:-${REPO_ROOT}/bin/alex}"
[ -f "$BIN" ] && [ -s "$BIN" ] && [ -x "$BIN" ] || die "executable binary not found: $BIN"
BIN="$(cd "$(dirname "$BIN")" && pwd)/$(basename "$BIN")"

if command -v sha256sum >/dev/null 2>&1; then
	sha256_file() { sha256sum "$1" | awk '{print $1}'; }
	sha256_check() { (cd "$1" && LC_ALL=C sha256sum -c "$2"); }
elif command -v shasum >/dev/null 2>&1; then
	sha256_file() { shasum -a 256 "$1" | awk '{print $1}'; }
	sha256_check() { (cd "$1" && LC_ALL=C shasum -a 256 -c "$2"); }
else
	die "neither sha256sum nor shasum found in PATH"
fi

TMP_BASE="${TMPDIR:-/tmp}"
WORK=""
cleanup() { if [ -n "$WORK" ]; then rm -rf "$WORK"; fi; }
trap cleanup EXIT
WORK="$(mktemp -d "${TMP_BASE%/}/alex-package-preview.XXXXXX")"
mkdir "$WORK/home" "$WORK/stage" "$WORK/dist" "$WORK/unpack" "$WORK/tamper"

# 1. Inspect source binary (SHA-256 + version under isolated ALEX_HOME).
src_sha="$(sha256_file "$BIN")"
[ "${#src_sha}" -eq 64 ] || die "invalid source SHA-256: $src_sha"
src_ver="$(ALEX_HOME="$WORK/home" "$BIN" version)"
[ -n "$src_ver" ] || die "binary returned empty version output"

os="$(uname -s | tr '[:upper:]' '[:lower:]')"
arch="$(uname -m | tr '[:upper:]' '[:lower:]')"
case "$arch" in x86_64) arch="amd64" ;; aarch64) arch="arm64" ;; esac
ver_label="$(printf '%s\n' "$src_ver" | awk 'NR==1 {print (NF>=2 && $1=="alex") ? $2 : $1}' | tr -c 'A-Za-z0-9._+-' '-' | sed 's/\.\.*/./g;s/^[.-]*//;s/[.-]*$//')"
[ -n "$ver_label" ] || ver_label="dev"

# 2. Package .tar.gz and SHA256SUMS in isolated temp workspace.
stem="alex_${ver_label}_${os}_${arch}"
archive_name="${stem}.tar.gz"
stage="$WORK/stage/$stem"
archive="$WORK/dist/$archive_name"
mkdir "$stage"
cp -L "$BIN" "$stage/alex" && chmod 0755 "$stage/alex"
for doc in LICENSE LICENSE.md NOTICE README.md; do
	if [ -f "$REPO_ROOT/$doc" ] && [ ! -L "$REPO_ROOT/$doc" ]; then cp "$REPO_ROOT/$doc" "$stage/$doc"; fi
done
COPYFILE_DISABLE=1 tar -C "$WORK/stage" -czf "$archive" "$stem"
archive_sha="$(sha256_file "$archive")"
archive_size="$(wc -c <"$archive" | tr -d '[:space:]')"
printf '%s  %s\n' "$archive_sha" "$archive_name" >"$WORK/dist/SHA256SUMS"

# 3. Verify archive SHA-256, unpack cleanly, verify unpacked binary SHA-256 & version.
sha256_check "$WORK/dist" "SHA256SUMS" >/dev/null
if tar -tzf "$archive" | grep -E '(^/|(^|/)\.\.(/|$)|(^|/)\._)' >/dev/null; then
	die "archive contains unsafe or AppleDouble entry"
fi
tar -xzf "$archive" -C "$WORK/unpack"
unpacked="$WORK/unpack/$stem/alex"
[ -f "$unpacked" ] && [ ! -L "$unpacked" ] && [ -x "$unpacked" ] || die "unpacked binary missing or not executable"
[ "$(sha256_file "$unpacked")" = "$src_sha" ] || die "unpacked binary SHA-256 mismatch"
[ "$(ALEX_HOME="$WORK/home" "$unpacked" version)" = "$src_ver" ] || die "unpacked binary version mismatch"

# 4. Flip 1 byte in place on a temp copy (same byte length) and confirm rejection.
tamper="$WORK/tamper/$archive_name"
cp "$archive" "$tamper" && cp "$WORK/dist/SHA256SUMS" "$WORK/tamper/SHA256SUMS"
sha256_check "$WORK/tamper" "SHA256SUMS" >/dev/null
first_hex="$(od -An -tx1 -N 1 "$tamper" | tr -d '[:space:]' | tr '[:upper:]' '[:lower:]')"
if [ "$first_hex" = "00" ]; then printf '\377'; else printf '\000'; fi | dd of="$tamper" bs=1 count=1 conv=notrunc 2>/dev/null
[ "$(wc -c <"$tamper" | tr -d '[:space:]')" = "$archive_size" ] || die "tampered copy size changed"
tamper_sha="$(sha256_file "$tamper")"
[ "$tamper_sha" != "$archive_sha" ] || die "tampered copy SHA-256 did not change"
if sha256_check "$WORK/tamper" "SHA256SUMS" >"$WORK/tamper.out" 2>&1; then
	die "tampered archive unexpectedly passed SHA-256 verification"
fi
grep -Eqi 'failed|did not match|mismatch' "$WORK/tamper.out" || die "tamper check failed without checksum mismatch"
sha256_check "$WORK/dist" "SHA256SUMS" >/dev/null

printf 'PASS: %s (%s bytes)\n  version        : %s\n  binary sha256  : %s (source == unpacked)\n  archive sha256 : %s (verified; 1-byte tamper %s rejected)\n' \
	"$archive_name" "$archive_size" "$src_ver" "$src_sha" "$archive_sha" "$tamper_sha"
