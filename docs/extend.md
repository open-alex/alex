# Extend Alex

[简体中文](extend.zh-CN.md) · [Back to the README](../README.md)

Three levels, from no files at all to writing Go. Start at the first one that does what you need.

| Level | You change | You write |
| --- | --- | --- |
| [1. Settings](#1-settings) | Who does the work, where, how it is checked and what is allowed | Nothing, or one command line |
| [2. Packages](#2-packages) | What Alex knows how to do | A `SKILL.md`, a server address, a plugin repository or one expression |
| [3. Code](#3-code) | Which executors and which IM exist | Go, in this repository |

## 1. Settings

| You want to | Where |
| --- | --- |
| Choose who does which work, and who takes over | The model settings: four tiers, each with its executors and models in order |
| Send jobs to the right machine | Devices → a device → labels, such as `display=yes`. An `alias` label gives it a name you can say |
| Have changes checked | Project page → automatic checks. The device also has to list the directory in its `workspace-grant.json`. [The rules](design/hosting-loop.md) (Chinese) |
| Decide what "done" means | Project settings: commit only, open a pull request, or release the way you describe |
| Tell Alex who you are and how you like to work | Settings → Profile and Global instructions. Both keep their history |
| Limit what an executor may do | Settings → Permissions: full access, auto or ask |
| Run something on time | Automations: once, at an interval or by cron |
| Connect the small model that listens for meaning | The model settings → classifier: Ollama, llama.cpp, an OpenAI-compatible address, or a model from Claude or Codex |

## 2. Packages

All four are under **Settings → Skills and tools**. Nothing is on after it is installed.

### Skills

A skill is a way of doing something, written down. Import a `SKILL.md`, a directory, a ZIP, or pick one that a device already has.

```markdown
---
name: daily-review
description: Review what was delivered today
---
Start with the acceptance records, then list what is still open.
```

- The header takes `name`, `description`, `license` and `allowed-tools`. Any other key is refused, and `allowed-tools` grants nothing.
- Text files in `references`, `assets`, `templates` and `scripts` come along. Alex never starts a script by itself.
- It is saved as a draft. Executors get it once you switch it on. Replacing it keeps the old version, and you can go back.

### MCP servers

Paste the configuration you already have, fill in a form, or scan a device for what Claude Code and Codex use there.

```json
{ "mcpServers": { "docs": { "url": "https://example.org/mcp" } } }
```

Two sides have to agree before a tool is called:

1. **The device** lists the same server in `connectors.json` in its own directory (`~/.alex/nodes/local/` on a single computer). A web page alone cannot make a device start a program.

   ```json
   { "docs": { "url": "https://example.org/mcp" } }
   ```

2. **You** look at the tools it offers and grant them one by one, as read-only or as "ask me each time".

- Commands over stdio and streamable HTTP work. Addresses need HTTPS, except on the same computer. The old SSE transport does not work.
- If a tool changes its description or its parameters, its grant is gone until you look again.
- A call may take 12 seconds and returns text.
- Claude Code and Codex can use these tools. Antigravity cannot yet.
- Claude Code under Alex does not load the MCP servers of your own Claude settings. Import the ones you want.

### Plugins

A plugin is a Git repository that packs skills and MCP servers. Alex reads the formats that are already out there, so a plugin needs no edition for Alex:

| File | Read as |
| --- | --- |
| `.claude-plugin/marketplace.json`, `.agents/plugins/marketplace.json` | A marketplace: the list of plugins |
| `plugin.json`, `.claude-plugin/plugin.json`, `.codex-plugin/plugin.json` | One plugin. The first one found counts |

1. Under **Plugin marketplace** add the Git address of a marketplace and choose a device. The device fetches it with its own Git login.
2. Look at the preview: files, skills, services, and what will be skipped.
3. Install it, then switch on its skills and grant its tools.

- **Pinned.** What you looked at is fixed by commit and content hash. Every call runs from a fresh copy that is compared first, and a file that changed does not run.
- **Updates are yours.** Alex looks for a new version when you ask. After an update, skills and tools have to be allowed again. There is no way back to an earlier version yet.
- **Skipped, and shown as skipped:** agents, commands, native hooks, LSP servers, output styles, themes and workflows.
- **Refused:** servers that need custom headers or carry fixed values for environment variables.

### Hooks

A hook is one [Starlark](https://github.com/bazelbuild/starlark) expression over `text`. It answers `"pass"` or `"deny"`.

```python
"deny" if text == "alex_im_user_dm" else "pass"
```

| Event | `text` is | Can it stop things? |
| --- | --- | --- |
| `SessionStart` | The executor's name | Yes |
| `PreToolUse` | The name of the tool | Yes |
| `PostToolUse` | The name of the tool | No, it only records |
| `Stop` | How the work ended | No, it only records |

It runs in a process of its own for at most two seconds, without files, network or modules, and has to pass a dry run before you can switch it on. If a hook that can stop things fails, the answer is no.

> [!WARNING]
> Hooks stand in front of the tools that go through Alex, in your own chats. They do **not** see the Bash commands and file edits an executor runs with its own tools. To limit those, use the permission settings.

Native command hooks of Claude Code and Codex are listed when a device is scanned. Alex does not run them.

## 3. Code

### Another executor

Every executor sits behind the same small interface, [`HarnessAdapter`](../internal/protocol/adapter.go): start or resume, steer, interrupt, answer an approval, report events, close. To add one, implement it in [`internal/adapter`](../internal/adapter), say what it can do in `capabilities.go`, and register it in `cmd/alex/cmd_hub_node.go`. There is no way to add one by configuration.

Keep the adapter thin: run the official tool with the user's own login, and say so where it cannot do something.

### Another IM

Feishu / Lark is the only IM today, and it is built into the Hub. **There is no channel interface to implement yet**, so Slack or Telegram is a real piece of work and not a plugin.

| Already independent of Feishu | Still tied to Feishu |
| --- | --- |
| Chats and outgoing messages are stored by channel | Receiving messages and knowing who the owner is |
| Routing, scheduling, checks, knowledge | Sending, and retrying what was not sent |
| Approvals and choices as records | How cards look, and how they update while work runs |

The first step would be to lift an interface out of what is there, with Feishu as its first implementation. If you want to do this, open an issue first.

### Another source of messages

To have what others write to you in another chat app on the Messages page, write a source: a program on your device that hands over what comes in. Alex itself is not changed. [Connect a source of messages](message-sources.md) (in Chinese) has the format, the limits and an example that runs. Feishu is the first one connected this way.

[alex-sdk](https://github.com/open-alex/alex-sdk) describes events and actions more generally, and [alex-ext](https://github.com/open-alex/alex-ext) has an example. Carrying out actions through the SDK is not connected.

### From your own scripts

The `alex` command covers chats, goals, schedules and approvals, for example `alex chat send --wait "…"`. The HTTP API under `/api/v1` is the one the app uses. It can change without notice.
