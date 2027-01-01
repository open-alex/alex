# Guide

[简体中文](guide.zh-CN.md) · [Back to the front page](../README.md)

Find the page for what you want to do. For the first start see [Quickstart](../README.md#quickstart).

## Progress and results

- **Progress** separates ongoing work, decisions, external conditions and deliveries. A reply alone does not verify delivery.
- **Missions** groups the progress overview and the searchable list. Open an item to check its current status, evidence and linked conversations.
- **`/goal what you want`**, in a conversation or a private Feishu chat, has Alex list what counts as done and go on round after round until there is evidence for all of it. The line above the input shows how far it is. What you add on the way does not end it; "stop" or **Pause** does. You confirm that it is done.
- **Conversations** group by status and show streaming updates alongside collapsible tools. Open a branch under **Subtasks and summary** to inspect its instructions, tools and reply, then return to the same round’s summary.
- **Task results** link directly to the original reply. On phones the task sheet closes as you follow the link. Tables in incomplete replies keep the rows that arrived and disclose why a complete export is unavailable.

## Usage and errors

- **Health → Usage and limits** shows usage by mission, conversation, executor and device. A reported zero is distinct from an unknown price. Totals and budgets include only reported amounts. The CSV keeps `cost_usd` blank for unknown amounts and adds `cost_reports` for the number of priced records.
- **Health → Status** shows the three most common issues over 14 days, grouped by device, executor and error. Open the latest occurrence or review the goal and checks before saving an investigation as a mission. You decide when to dispatch it. Hide reminders for 30 days or restore them at any time.

## Projects and repositories

- **Projects** can link multiple repositories, select a primary repository, and keep separate aliases for the same repository in different projects. The editor suggests candidates using names and dependency manifests. The owner’s web assistant can prepare a review link. In a dedicated recognition run the Hub independently checks exact anchors and direct manifest dependencies before adding metadata-only links. A new project can get a new directory on a device of your choice, use existing repositories and directories, or go without. Of several copies on a device, one is used. Ambiguous matches require confirmation. Saving the project verifies executable folders again. A metadata-only reference never grants access to the checkout.
- **Automatic checks** are set on a project page: one command line that must pass before changes are committed. The device has to list the directory in `workspace-grant.json`, and the chat has to run in auto or ask mode. A turn with full access is not checked until you answer “check and commit”.
- **When work is done** is chosen in the settings of a project. By default a change is committed and stays on the device, and the list of what was made says that it was not pushed. "Push and open PR" pushes the branch of the conversation and opens a pull request, and never touches the main branch or merges. "Release" follows the steps you write down. What you say in a conversation goes first. A commit made by the automatic check is not pushed.
- **Repositories** groups Git checkouts by normalized origin. Browse by project or device, then open a repository to see its projects, branches, worktrees and directory permissions. Use **Scan devices** to refresh the inventory or schedule hourly updates. A scan by itself leaves projects unchanged.
- **Import projects by directory** in Repositories creates a project for each selected checkout under a paired node’s authorized roots. Hourly import of newly discovered checkouts is optional.

## Devices, channels and capabilities

- **Devices** pair a computer with a single-use code. Configure its working directories and native executors locally. Choose **Edit labels** on a device to add, change or remove its labels. What you remove stays away when the device reconnects. The system, architecture and host name come from the device.
- **Channels** configures Feishu.
- **Settings** separates system-managed capabilities, manual imports and configurations discovered on selected devices. Scanning never enables a tool. Authorize MCP tools individually and test supported hooks before activation.

## Knowledge and personal settings

- **Knowledge** offers a searchable directory, Markdown pages, linked records and revision history.
- **Personal profile** starts with a short conversation the first time you open Alex, and you can do it again from Settings. With your consent, one conversation per device reads what you typed into Codex and Claude Code lately, with passwords, keys and contact details masked first, using the model Alex picks at that time. You edit, drop or check the evidence of every line of the draft, and only saving writes it. The last five versions can be restored. Sharing is separate.
- **Chat shortcuts** include ⌘⇧P or ⌘K for commands and ⌘⌥A for the next chat needing attention. Use Ctrl and Alt on Windows or Linux. Press ↑ in an empty main chat composer to edit your last confirmed message from the current page. Reloading or signing back in clears this shortcut’s history.
- **Appearance** in Settings has the theme, which follows the system until you pick one, and separate text sizes for conversations and for code and command output. Open tabs on the same origin in this browser pick up the changes immediately.

## Addresses and data

The data directory is `~/.alex` and the port is `9740` unless you say otherwise. Set `ALEX_HOME` to choose a different data directory, or `ALEX_HUB` to target a specific Hub from the CLI.

Read [Security](../SECURITY.md) before exposing a listener. An explicitly configured private HTTPS origin requires the owner's login. The staging spectator mode permits unauthenticated remote reads, so use it only in an isolated trusted network.
