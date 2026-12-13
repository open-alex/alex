# Alex

[简体中文](README.zh-CN.md) · [Quickstart](docs/quickstart.md) · [Build and upgrade](docs/upgrade.md) · [Local package verification](docs/package-preview.md) · [Backup and recovery checks](docs/backup.md)

Alex is a self-hosted personal work hub. Start a conversation on a laptop, have a paired workstation run a task against its local repository, and return to the Hub from another device to review the result. The Hub keeps the work history. You choose which machines and tools can act on it.

**Source review status.** Alex has no selected open-source license. Access to the source alone grants no redistribution rights. See [third-party notices](NOTICE) for the terms of included assets.

## Try one project

Imagine preparing a release with work split between a laptop and a build machine. Keep a goal such as “a new contributor can start the app from a clean checkout” and link the relevant project and conversations. A conversation about installation and another about upgrades can share a topic without sharing a task.

| Question | Where to look |
| --- | --- |
| What needs my attention? | Open the front desk (总台) or its inbox. Running work, pending reviews and messages awaiting classification have different counts. |
| Why did the plan change? | Open Goals (目标) for the completion criteria, decision history and linked conversations. |
| What actually changed? | Follow a task (任务) to its conversation. Review the plan and any available branch, files and diff in that session. |
| Can I trust a result? | Trace a relationship back to its source in Memory (记忆). Check which device and tools were available under Capabilities (能力). |
| How much did it cost? | Open Statistics (统计) and check the measurement coverage before interpreting cache percentages or estimated costs. |

The [workspace guide](docs/workspace.md) describes the current limits. A completed run alone cannot establish that changes were pushed or deployed. Check the branch and the running version before accepting a release.

## How work moves between devices

```text
Browser ── HTTP(S) ──► Hub ◄── outbound WS(S) ── Workstation Node
                        ▲                         └─ workspace and local CLI
                        └──── outbound WS(S) ── Another Node
                                                  └─ workspace and local CLI
```

1. Keep a question in a conversation thread or promote it to a **Matter** for work that needs a plan. Break the plan into steps and specify their dependencies.
2. The Hub matches work to an online Node with suitable capabilities and capacity. A **Run** records one execution attempt. The Node runs the selected command-line agent in its own environment.
3. Review transcripts, resolve pending approvals and inspect results at the Hub. Save reusable notes in **Brain**, the searchable Markdown knowledge store.

The Hub and Node can share a machine. Across machines, the Node initiates the connection and receives work over it. Each Node needs access to the relevant repository or directory. Pairing does not synchronize arbitrary folders or transfer a CLI login.

## Build from a checkout

| Purpose | Requirements |
| --- | --- |
| Build the binary with embedded web assets | Go 1.27, Make, Node.js 22 and pnpm 10, following the repository build and CI configuration |
| Run confined agent processes | macOS with Seatbelt (`sandbox-exec`) or Linux with Bubblewrap (`bwrap`). The sandbox wrapper has no Windows backend. |
| Use repository worktrees and Brain history | Git on the machine performing the operation |
| Run an agent | Install and authenticate the chosen CLI on the Node. Drivers include Claude Code, Codex, `agy` and configurable ACP support. The built-in `mock` simulates work without a model. |

With the required assets and permissions in place, run these commands from the repository root.

```sh
pnpm --dir web install --frozen-lockfile
make build
bash scripts/smoke-local.sh
./bin/alex version
./bin/alex doctor --preflight
./bin/alex hub --help
./bin/alex pair --help
./bin/alex node --help
```

These commands build one executable, briefly start an isolated Hub for a smoke test, then display version and help information. The temporary Hub exits automatically. Installing dependencies may require network access.

The Hub defaults to `127.0.0.1:9740`. For remote devices, provide a reachable, protected HTTPS endpoint with WebSocket support. On the Hub host, `alex pair` issues a single-use pairing token. The Node exchanges it for a revocable credential. Keep owner access separate from Node credentials. Read the [upgrade guide](docs/upgrade.md) before replacing binaries or restarting services.

## Data and permissions

Alex uses `$ALEX_HOME` (default `~/.alex`). The Hub stores SQLite state, Brain documents, transcripts, artifacts and vault data under `hubs/<hub-id>/`. A Node keeps credentials, its execution journal and workspaces under `nodes/<node-id>/hubs/<hub-ref>/`. Protect both locations and their backups.

Start with read-only work and grant write access only where needed. Writable runs can also modify permitted CLI state and caches. Even with a self-hosted Hub, model providers, MCP servers and channel integrations may receive prompts, file excerpts or results. External services may charge for usage.

See [Security](SECURITY.md) for trust boundaries and private reporting, and [Contributing](CONTRIBUTING.md) for review and verification practices.
