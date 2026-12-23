# Alex 3

[简体中文](README.zh-CN.md) · [Deploy](docs/deploy.md) · [Backup](docs/backup.md) · [Release](docs/release.md) · [Contributing](CONTRIBUTING.md)

Alex is a self-hosted workspace for conversations, projects and goals. The Hub stores the work history. Paired Nodes run local tools. Independent checks and delivery receipts show whether a change has reached its destination.

**Source review status.** Alex has no selected open-source license. Access to the source alone grants no redistribution rights. See [third-party notices](NOTICE) for the terms of included assets.

## Local quickstart

Use Go 1.27.4, Node.js 24 or later, npm, Git, Make and Bash. In the repository root, run the following commands in a shell where you can leave the server running.

```sh
npm --prefix web ci
make build
./bin/alex version
export ALEX_HOME="$(mktemp -d)"
./bin/alex hub init
./bin/alex hub serve --addr 127.0.0.1:19740 --local-harnesses fake
```

Open [the local demo](http://127.0.0.1:19740/). This example uses an isolated home and a simulated executor. Normal installations use `~/.alex` and the loopback port `9740`. Set `ALEX_HOME` to choose a different data directory, or `ALEX_HUB` to target a specific Hub from the CLI.

## Working with Alex

- **Progress** separates ongoing work, decisions, external conditions and deliveries. A reply alone does not verify delivery.
- **Conversations** group by status and display streaming updates alongside collapsible tools.
- **Projects** can link multiple repositories, select a primary repository, and keep separate aliases for the same repository in different projects. The editor suggests candidates using names and dependency manifests. The owner’s web assistant can prepare a review link. In a dedicated recognition run the Hub independently checks exact anchors and direct manifest dependencies before adding metadata-only links. Ambiguous matches require confirmation. Saving the project verifies executable folders again. A metadata-only reference never grants access to the checkout.
- **Missions** groups the progress overview and the searchable list. Open an item to check its current status, evidence and linked conversations.
- **Knowledge** offers a searchable directory, Markdown pages, linked records and revision history.
- **Settings** separates system-managed capabilities, manual imports and configurations discovered on selected devices. Scanning never enables a tool. Authorize MCP tools individually and test supported hooks before activation.
- **Personal profile** in Settings combines authorized Codex and Claude Code sessions across devices. Supported findings go directly into the editable profile. Manual edits take precedence. Expand the sources to check evidence, withdraw access, schedule updates, or include new first-person statements in Alex. Sharing is separate. Regeneration bypasses caches. A one-time opt-in sends filtered, de-identified excerpts of your messages to the selected model providers for synthesis by Codex and review by Claude Code. The profile retains summaries. The generation thread records progress and usage. Browse source sessions by project, device, topic or session ID. Scheduled runs use local rules only.
- **Appearance** in Settings has the theme, which follows the system until you pick one, and separate text sizes for conversations and for code and command output. It applies to the current browser only.
- **Repositories** groups Git checkouts by normalized origin. Browse by project or device, then open a repository to see its projects, branches, worktrees and directory permissions. Use **Scan devices** to refresh the inventory or schedule hourly updates. A scan by itself leaves projects unchanged.
- **Import projects by directory** in Repositories creates a project for each selected checkout under a paired node’s authorized roots. Hourly import of newly discovered checkouts is optional.
- **Nodes** pair a device with a single-use code. Configure its working directories and native executors locally.
- **Channels** configures Feishu.

Read [Security](SECURITY.md) before exposing a listener. An explicitly configured private HTTPS origin requires the owner's login. The staging spectator mode permits unauthenticated remote reads, so use it only in an isolated trusted network.

Run `make regression` for the full isolated test suite. See [the regression guide](tests/scenarios/README.md) and [the v3 plan](docs/design/execution-plan.md).
