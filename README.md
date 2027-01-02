<h1 align="center">
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/hero-phone.en.svg">
  <img alt="Alex. Close the tabs in your head. Your coding agents, on your own machines. Animation: eleven things on your mind, such as whether CI is green, are drawn into Alex one by one, until only the one you have to decide is left." src="docs/readme/hero.en.svg" width="100%">
</picture>
</h1>

<p align="center">
  <a href="https://open-alex.github.io/alex/"><img alt="Website" src="https://img.shields.io/badge/website-open--alex.github.io-ff9d4d?style=flat-square&labelColor=0d1117"></a>
  <img alt="Works with Claude Code, Codex and Antigravity" src="https://img.shields.io/badge/works_with-Claude_Code_·_Codex_·_Antigravity-339cff?style=flat-square&labelColor=0d1117">
  <img alt="macOS and Linux" src="https://img.shields.io/badge/runs_on-macOS_·_Linux-2ed3b7?style=flat-square&labelColor=0d1117">
  <a href="LICENSE"><img alt="Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-a08cff?style=flat-square&labelColor=0d1117"></a>
</p>

<p align="center">
  <a href="https://open-alex.github.io/alex/"><b>Website</b></a> ·
  <a href="README.zh-CN.md">简体中文</a> ·
  <a href="#quickstart">Quickstart</a> ·
  <a href="#architecture">Architecture</a> ·
  <a href="#plugins">Plugins</a> ·
  <a href="docs/how-it-works.md">How it works</a>
</p>

Alex is a self-hosted chief of staff for the coding agents you already use. Say one sentence. Alex finds the right chat, machine and model, keeps the work going, checks the result and remembers what matters. **It comes back to you for one thing: the decision.**

There is no Alex cloud. Records, code and logins stay on your machines.

## Cognitive offloading, not cognitive transfer

Agents took the typing. In return you got the watching, the nudging, the checking and the remembering. That is *transfer*: the load changed shape and stayed in your head.

Alex is built for *[offloading](https://doi.org/10.1016/j.tics.2016.07.002)*: the load leaves, and something you can trust holds it.

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/shift-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/shift.en.dark.svg">
  <img alt="Animation in two columns. Transfer: agents write the code, while splitting, watching, nudging, checking and remembering pile up on you. Offloading: the same five land with Alex, and you keep one thing, deciding." src="docs/readme/shift.en.light.svg" width="100%">
</picture>
</p>

| On your mind | Transferred | Offloaded to Alex |
| --- | --- | --- |
| Which chat, which machine, which model? | You pick, every time | Facts narrow it down, a small model picks from what is left, and it asks when it is not sure |
| Is it stuck? | You keep looking | Out of quota or signed out? The next model takes over with a handover note |
| Did it really fix it? | You take its word, or read it all | Your check runs on its own, in a clean copy. A failure goes back with its output |
| What is still open? | You keep a list in your head | Receipts come from the records, and "finish everything that is open" is one sentence |
| Do I have to explain it all again? | You type it again | Your first words and the memories that matter come along |
| Should we do it this way? | You | **Still you.** Two to four options, each with its consequence, one tap |

The last row is the point. Alex carries the upkeep and never the judgment: when a mistake would be costly and the meaning is unclear, it asks instead of guessing.

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/app-phone.en.webp">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/app.en.dark.webp">
  <img alt="The Alex home page: chats grouped by project on the left, the timeline in the middle, and what waits for you or is in progress on the right." src="docs/readme/app.en.light.webp" width="100%">
</picture>
</p>

<sub>The real app with made-up data.</sub>

## What leaves your head

### Sorting

No project to pick, no session to open. What you point at goes straight there, the rest goes to the chat you mean. Your machines work like one: label them `display=yes` or `gpu=a100`, and a job finds the least busy one that fits.

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/route-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/route.en.dark.svg">
  <img alt="Animation: five sentences come in from the web, a phone and IM. One quotes a message and goes straight there. Three go where they are meant to. For the last one Alex is not sure and shows two buttons." src="docs/readme/route.en.light.svg" width="100%">
</picture>
</p>

### Watching

A model hits its limit halfway. The next one in your list goes on from the step where it stopped, with a note made from the record, not from anyone's summary. Waiting for CI costs no tokens: Alex writes down the condition and wakes the same session when it is met.

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/models-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/models.en.dark.svg">
  <img alt="Animation: four kinds of work and their four tiers. Codex runs out of quota after step five and leaves a handover note. Claude Code goes on from step six until the checks pass." src="docs/readme/models.en.light.svg" width="100%">
</picture>
</p>

### Checking

"Fixed" is a claim. Once a project has a check command, the device runs it in a clean copy of the change. Only what passes is committed, and only the files this job touched.

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/loop-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/loop.en.dark.svg">
  <img alt="Animation: a request is worked on, fails its first check, goes back with the output, passes the second check, is committed, sleeps while CI runs, wakes up and ends with a receipt." src="docs/readme/loop.en.light.svg" width="100%">
</picture>
</p>

<sub>Checks have to be switched on per project. <a href="docs/how-it-works.md#a-reply-is-not-a-delivery">How, and where they run today</a>.</sub>

### Remembering

Say "remember that …" and it becomes a versioned Markdown file you can read, edit and make Alex forget. The few entries that matter come along with your next job. Every entry says where it came from, and search needs no model and no network.

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/know-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/know.en.dark.svg">
  <img alt="Animation: two matching memories go to the executor with what you say. The executor finds the release runbook and follows its links two hops. Asked to remember something, the matching entry gets a second version and the old one is kept." src="docs/readme/know.en.light.svg" width="100%">
</picture>
</p>

The numbers, thresholds and limits behind all four are in [How it works](docs/how-it-works.md).

## Architecture

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/plan-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/plan.en.dark.svg">
  <img alt="Animation: web, phone, terminal and IM are channels that bring sentences to the Hub. The Hub routes, schedules, delivers, guards and records. The Node on each device dials out to the Hub and runs Claude Code, Codex and Antigravity. Skills, MCP, plugins and hooks plug in below." src="docs/readme/plan.en.light.svg" width="100%">
</picture>
</p>

One binary, four parts with one job each:

| Part | Its one job | What it never does |
| --- | --- | --- |
| **Channel** | Carries words in, and replies and choices out | Decide what a sentence means |
| **Hub** | Decides and records: routing, scheduling, delivery, permission, knowledge | Run an agent |
| **Node** | Works on a device. Dials out, and keeps a journal while offline | Open a port |
| **Executor** | Claude Code, Codex or Antigravity, the official command line with your own login | See the secrets in the vault |

**IM is a channel, not the foundation.** Web, phone and terminal work without it. Feishu / Lark is the one IM connected so far, with private chats, groups and cards to approve and choose. Say something in one channel and answer it in another: it is one timeline, and what you settled once is settled everywhere.

There is no agent loop of our own. Alex adds a short note to the official tools and never overrides their system prompt, and `alex node resume` takes a Claude Code or Codex chat back to your terminal at any time.

## Plugins

Four ways to teach Alex something new. All of them start switched off, and installing never grants anything.

| | You bring | It runs | You approve | When it changes |
| --- | --- | --- | --- | --- |
| **Skill** | `SKILL.md` with its text files | In the executor's context. Scripts never start by themselves | Switching it on | History, with a way back |
| **MCP server** | A command or an HTTPS address | On the device you choose | Every tool: read-only, or ask each time | A changed tool loses its grant |
| **Plugin** | A Git repository in the Claude Code or Codex plugin format | On the device you choose | Each service, then each tool | Pinned to a commit and a content hash |
| **Hook** | One expression that says `pass` or `deny` | In a sandbox without files or network | A test run, then switching it on | History, with a way back |

A plugin is a package of skills and MCP servers, so a repository made for Claude Code or Codex needs no edition for Alex. Alex takes those two parts, and lists the rest (agents, commands, native hooks) as skipped rather than running it quietly.

A skill is a few lines:

```markdown
---
name: daily-review
description: Review what was delivered today
---
Start with the acceptance records, then list what is still open.
```

So is a rule. This hook keeps executors from sending private messages in your name through Alex:

```python
"deny" if text == "alex_im_user_dm" else "pass"
```

[Extend Alex](docs/extend.md) walks through all four, and says what hooks cannot see.

## One core, shaped by you

The mechanisms are the same for everyone and live in code. What goes into them is yours, and lives in settings and files.

| | The core, same for everyone | Yours |
| --- | --- | --- |
| **Where a sentence goes** | Facts first, then a small model, then a question | Your projects, device names and choice of small model |
| **Who does it** | Work falls through to the next in line | What is in each of the four tiers, and in what order |
| **Where it runs** | Conditions, then the least busy device | Labels and how many jobs run at once |
| **When it is done** | Independent check, commit, receipt | Your check command, and whether it ends in a commit, a pull request or a release |
| **What is allowed** | Only your own click on the page widens it | Full access, auto or ask, and a grant for each tool |
| **What it knows** | Versioned Markdown with sources | Your memories, profile and instructions |
| **What it can do** | One gate in front of Alex's own and added tools | Your skills, MCP servers, plugins and hooks |

How far do you have to go?

1. **Settings.** Tiers, labels, checks, permissions, profile, schedules. No files.
2. **Packages.** Skills, MCP servers, plugins, hooks. No Go.
3. **Code.** Another executor or another IM. These are Go today: an executor implements one interface, and an IM does not have one yet. [What it would take](docs/extend.md#3-code).

## Quickstart

You need macOS or Linux with Go 1.27.4, Node.js 24 or later, npm, Git, Make and Bash, and Claude Code or Codex installed and signed in.

```sh
git clone https://github.com/open-alex/alex.git && cd alex
npm --prefix web ci && make build
./bin/alex hub init
./bin/alex hub serve
```

Open <http://127.0.0.1:9740> and say something. The app starts in Chinese, English is under 设置 → 语言 / Language.

> [!IMPORTANT]
> New chats start with full access: an executor can do what your account can. To tighten that first, choose auto or ask under the permission settings.

**Add a machine.** On the Devices page choose **Pair device**, run the command it shows on that machine and give it labels.

<details>
<summary><b>Only looking? Try it without calling a model</b></summary>

A temporary home and a simulated executor that repeats what you say:

```sh
export ALEX_HOME="$(mktemp -d)" ALEX_HUB=http://127.0.0.1:19740
./bin/alex hub init
./bin/alex hub serve --addr 127.0.0.1:19740 --local-harnesses fake &
sleep 5
./bin/alex chat send --harness fake --wait "hello"
```

The chat is then on <http://127.0.0.1:19740>. New chats on the page need a real executor.

</details>

## Where it stands

Alex is young and moves fast. Before you rely on it:

- It serves **one owner**. It is not a team product.
- You build it from source. There are no packages yet.
- Claude Code and Codex get all of Alex's tools. Antigravity runs jobs, without them.
- Routing by meaning needs a small model, local or from Claude or Codex. Until you connect one, Alex goes by what you point at and the chat you last spoke in.
- Your own check commands run on macOS only.
- Some of the deeper documentation is in Chinese.

## Read on

| You want to | Read |
| --- | --- |
| See how it decides, hands over and checks | [How it works](docs/how-it-works.md) |
| Add skills, tools, plugins and rules | [Extend Alex](docs/extend.md) |
| Learn what each page does | [Guide](docs/guide.md) |
| Use a domain, add devices | [Deploy](docs/deploy.md) (Chinese) |
| Back up, move to another computer | [Backup](docs/backup.md) (Chinese) |
| Open it to a network | [Security](SECURITY.md) |
| Know why it is built this way | [Design](docs/design/philosophy-and-concepts.md) (Chinese) |
| Contribute | [Contributing](CONTRIBUTING.md) |

<p align="center"><sub><a href="LICENSE">Apache-2.0</a> · <a href="NOTICE">Third-party notices</a></sub></p>
