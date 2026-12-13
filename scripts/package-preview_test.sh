#!/usr/bin/env bash
# Self-contained mock tests for scripts/package-preview.sh.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PREVIEW="${SCRIPT_DIR}/package-preview.sh"
TMP_BASE="${TMPDIR:-/tmp}"
ROOT=""
cleanup() { if [ -n "$ROOT" ]; then rm -rf "$ROOT"; fi; }
trap cleanup EXIT
ROOT="$(mktemp -d "${TMP_BASE%/}/alex-pkg-preview-test.XXXXXX")"
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }

make_mock() {
	cat >"$1" <<EOF
#!/usr/bin/env sh
set -eu
[ "\${1:-}" = "version" ] || exit 2
case "\${ALEX_HOME:-}" in */home) ;; *) echo "ALEX_HOME not isolated" >&2; exit 3 ;; esac
${2}
EOF
	chmod 0755 "$1"
}

# 1. Zero-arg default bin/alex discovery, repeatability, and temp cleanup.
repo="$ROOT/repo" ptmp="$ROOT/ptmp"
mkdir "$repo" "$repo/scripts" "$repo/bin" "$ptmp"
cp "$PREVIEW" "$repo/scripts/package-preview.sh"
make_mock "$repo/bin/alex" 'echo "alex v0.1.0-mock (commit abc123, built 2026-12-13T00:00:00Z, go1.27.4)"'
printf 'MIT\n' >"$repo/LICENSE"
for run in 1 2; do
	out="$(cd "$repo" && TMPDIR="$ptmp" ./scripts/package-preview.sh)"
	printf '%s\n' "$out" | grep -Fq "PASS: alex_v0.1.0-mock_" || fail "run $run missing PASS"
	printf '%s\n' "$out" | grep -Fq "source == unpacked" || fail "run $run missing binary sha256 match"
	printf '%s\n' "$out" | grep -Fq "1-byte tamper" || fail "run $run missing tamper check"
	[ -z "$(ls -A "$ptmp")" ] || fail "run $run left temp files behind"
done

# 2. Invalid binaries and version drift fail cleanly and remove temp dir.
! TMPDIR="$ptmp" "$PREVIEW" "$ROOT/no-such-bin" >/dev/null 2>&1 || fail "missing bin should fail"
printf '#!/bin/sh\necho hi\n' >"$ROOT/noexec"
! "$PREVIEW" "$ROOT/noexec" >/dev/null 2>&1 || fail "non-executable bin should fail"
make_mock "$ROOT/empty-ver" 'true'
! "$PREVIEW" "$ROOT/empty-ver" >/dev/null 2>&1 || fail "empty version should fail"
make_mock "$ROOT/drift-ver" 'echo "alex v0.1.0 ($0)"'
if TMPDIR="$ptmp" "$PREVIEW" "$ROOT/drift-ver" >"$ROOT/drift.out" 2>&1; then fail "version drift should fail"; fi
grep -Fq "version mismatch" "$ROOT/drift.out" || fail "unexpected drift error"
[ -z "$(ls -A "$ptmp")" ] || fail "failed run left temp files behind"

# 3. Tamper gate fails if checksum verifier blindly accepts corrupted files.
fakebin="$ROOT/fakebin"
mkdir "$fakebin"
if real_sha="$(command -v sha256sum 2>/dev/null)"; then real_cmd="exec \"$real_sha\" \"\$@\""
else real_cmd="exec \"$(command -v shasum)\" -a 256 \"\$@\""; fi
cat >"$fakebin/sha256sum" <<EOF
#!/usr/bin/env sh
[ "\${1:-}" = "-c" ] && exit 0
${real_cmd}
EOF
chmod 0755 "$fakebin/sha256sum"
if PATH="$fakebin:$PATH" "$PREVIEW" "$repo/bin/alex" >"$ROOT/blind.out" 2>&1; then fail "blind pass must fail"; fi
grep -Fq "unexpectedly passed" "$ROOT/blind.out" || fail "unexpected tamper gate error"

# 4. System /bin/bash compatibility (macOS Bash 3.2).
if [ -x /bin/bash ]; then /bin/bash "$PREVIEW" "$repo/bin/alex" >/dev/null; fi
printf 'PASS: all package-preview mock tests passed\n'
