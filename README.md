# Alex 3

[简体中文](README.zh-CN.md) · [Deploy](docs/deploy.md) · [Backup](docs/backup.md) · [Release](docs/release.md) · [Contributing](CONTRIBUTING.md)

Alex is a self-hosted workspace for conversations, projects and goals. The Hub stores the work history. Paired Nodes run local tools. Independent checks and delivery receipts show whether a change has reached its destination.

**License.** Alex is licensed under the [Apache License 2.0](LICENSE). Third-party materials keep their own terms, listed in [NOTICE](NOTICE). Four files, `web/src/components/affect/agent-inbox.tsx`, `web/src/components/affect/agent-tree.tsx`, `web/src/components/affect/approval-card.tsx` and `web/src/components/affect/model-picker.tsx`, are part of affectUI Pro and are not covered by the Apache license. You may run and modify Alex with them, but using any of these files in anything else needs your own [affectUI Pro license](https://www.affectui.com/license).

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
- **Conversations** group by status and show streaming updates alongside collapsible tools. Open a branch under **Subtasks and summary** to inspect its instructions, tools and reply, then return to the same round’s summary.
- **Self-checks** in Usage & health show the three most common issues over 14 days, grouped by device, executor and error. Open the latest occurrence or review the goal and checks before saving an investigation as a mission. You decide when to dispatch it. Hide reminders for 30 days or restore them at any time.
- **Usage & health** shows usage by mission, conversation, executor and device. A reported zero is distinct from an unknown price. Totals and budgets include only reported amounts. The CSV keeps `cost_usd` blank for unknown amounts and adds `cost_reports` for the number of priced records.
- **Projects** can link multiple repositories, select a primary repository, and keep separate aliases for the same repository in different projects. The editor suggests candidates using names and dependency manifests. The owner’s web assistant can prepare a review link. In a dedicated recognition run the Hub independently checks exact anchors and direct manifest dependencies before adding metadata-only links. A new project can get a new directory on a device of your choice, use existing repositories and directories, or go without. Of several copies on a device, one is used. Ambiguous matches require confirmation. Saving the project verifies executable folders again. A metadata-only reference never grants access to the checkout.
- **Missions** groups the progress overview and the searchable list. Open an item to check its current status, evidence and linked conversations.
- **Knowledge** offers a searchable directory, Markdown pages, linked records and revision history.
- **Settings** separates system-managed capabilities, manual imports and configurations discovered on selected devices. Scanning never enables a tool. Authorize MCP tools individually and test supported hooks before activation.
- **Personal profile** starts with a short conversation the first time you open Alex, and you can do it again from Settings. With your consent, one conversation per device reads what you typed into Codex and Claude Code lately, with passwords, keys and contact details masked first, using the model Alex picks at that time. You edit, drop or check the evidence of every line of the draft, and only saving writes it. The last five versions can be restored. Sharing is separate
- **Task results** link directly to the original reply. On phones the task sheet closes as you follow the link. Tables in incomplete replies keep the rows that arrived and disclose why a complete export is unavailable.
- **Chat shortcuts** include ⌘⇧P or ⌘K for commands and ⌘⌥A for the next chat needing attention. Use Ctrl and Alt on Windows or Linux. Press ↑ in an empty main chat composer to edit your last confirmed message from the current page. Reloading or signing back in clears this shortcut’s history.
- **Appearance** in Settings has the theme, which follows the system until you pick one, and separate text sizes for conversations and for code and command output. Open tabs on the same origin in this browser pick up the changes immediately.
- **Repositories** groups Git checkouts by normalized origin. Browse by project or device, then open a repository to see its projects, branches, worktrees and directory permissions. Use **Scan devices** to refresh the inventory or schedule hourly updates. A scan by itself leaves projects unchanged.
- **Import projects by directory** in Repositories creates a project for each selected checkout under a paired node’s authorized roots. Hourly import of newly discovered checkouts is optional.
- **Nodes** pair a device with a single-use code. Configure its working directories and native executors locally.
- **Channels** configures Feishu.

Read [Security](SECURITY.md) before exposing a listener. An explicitly configured private HTTPS origin requires the owner's login. The staging spectator mode permits unauthenticated remote reads, so use it only in an isolated trusted network.

Run `make regression` for the full isolated test suite. See [the regression guide](tests/scenarios/README.md) and [the v3 plan](docs/design/execution-plan.md).
