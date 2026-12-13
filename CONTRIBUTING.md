# Contributing to Alex

Alex is being prepared for review. No open-source license has been selected. Before sending code, confirm with the maintainer how the contribution may be used and shared. Exclude restricted components, private design resources and vendor downloads from patches and examples. Document any new third-party assets in [NOTICE](NOTICE).

For a suspected vulnerability, follow [Security](SECURITY.md) and keep the report private.

## Scope a change

Describe the task from the owner's perspective, the current behavior and the expected result. For a cross-device issue, distinguish the Hub host from the executing Node. Include the OS, relevant tool versions and a minimal example with synthetic data. Omit personal paths, credentials, real transcripts and private repository names.

Keep each change focused. For a substantial change, agree on the design, boundaries and verification plan first. For a new page or a major interaction change, review a previewable prototype before implementation. See [AGENTS.md](AGENTS.md) for repository rules.

## Choose the right layer

- Keep domain rules and state transitions in `internal/domain`. Have the Hub schedule work through Nodes. Keep local agent execution in `internal/node` and `internal/driver`.
- Preserve owner and space boundaries. Commit state changes, events and outbox records in one transaction. Use explicit SQL migrations for schema changes.
- Edit [OpenAPI](api/openapi.yaml) or the [Node protocol](api/proto/node.proto) at the source. Regenerate affected bindings and review the resulting diff.

## Verify and hand off

Use the [build prerequisites](README.md) and check the [CI workflow](.github/workflows/ci.yml) for tool versions. For documentation alone, check relative links, command names, formatting and the diff. Keep the English and Chinese homepages aligned.

For code changes, start with a focused regression test. Prefer the mock driver and synthetic fixtures for tests that need no provider. With dependencies installed, the main local checks include:

```sh
gofmt -s -l .
go vet ./...
golangci-lint run ./...
go test -race -count=1 ./...
pnpm --dir web run typecheck
pnpm --dir web exec node scripts/check-frontdesk.mjs
make build
bash scripts/smoke-local.sh
bash scripts/package-preview_test.sh
bash scripts/package-preview.sh
```

Formatting should list no files. For contract changes, run `make gen`, review and stage the intended generated changes, then run `make check-drift`. Both targets write generated files and require `protoc`, `protoc-gen-go`, `oapi-codegen` and the web dependencies.

Use a Conventional Commit title such as `docs(node): explain pairing requirements`. Include the reason for the change, affected boundaries, checks performed, results and any untested platforms or integrations. Flag migration or permission changes explicitly.
