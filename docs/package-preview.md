# Local Release Package Preview

`scripts/package-preview.sh` runs a repeatable, local-only release packaging rehearsal against a pre-built `bin/alex`. It never builds, commits, pushes, publishes, or touches `$HOME/.alex`.

## Usage

From the repository root after building `bin/alex` (e.g. `make build` or `go build -o bin/alex ./cmd/alex`):

```bash
./scripts/package-preview.sh
```

Pass an optional path (`./scripts/package-preview.sh /path/to/alex`) to test another binary.

## Checks

1. Records source `alex` SHA-256 and `alex version` under an isolated temporary `ALEX_HOME`.
2. Packages `alex` (plus root `LICENSE`/`LICENSE.md`/`NOTICE`/`README.md` if present) into `.tar.gz` and `SHA256SUMS`.
3. Verifies `SHA256SUMS`, unpacks cleanly, and asserts unpacked `alex` matches the source SHA-256 and `version`.
4. Flips 1 byte in place on a temporary archive copy (same length), confirms SHA-256 rejects it, and deletes all temporary files on exit.

## Mock Self-Test

```bash
./scripts/package-preview_test.sh
```
