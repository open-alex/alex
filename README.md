<h1 align="center">
<picture>
  <source media="(max-width: 640px) and (prefers-color-scheme: dark)" srcset="docs/readme/hero-phone.en.dark.svg">
  <source media="(max-width: 640px)" srcset="docs/readme/hero-phone.en.light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/hero.en.dark.svg">
  <img alt="Alex. Hand it over. You decide. A MacBook, a Mac mini, a mini PC, an old laptop and a cloud machine stand around the mark of Alex. The blank login page goes to the Mac mini, the least busy right now, the company report to the MacBook on the company network, the nightly backup to the old laptop, and each lights up in turn. Last is the blue ball of the mark: Alex comes back with one question, CSV or Excel?" src="docs/readme/hero.en.light.svg" width="100%">
</picture>
</h1>

<p align="center">
  <a href="https://open-alex.github.io/alex/"><b>Website with a live demo</b></a> ·
  <a href="#quickstart">Quickstart</a> ·
  <a href="#architecture">Architecture</a> ·
  <a href="#plugins">Plugins</a> ·
  <a href="docs/how-it-works.md">How it works</a> ·
  <a href="README.zh-CN.md">简体中文</a>
</p>

Alex turns all your computers into one **personal cloud** for the Claude Code and Codex you already use. Say one sentence. Alex picks the machine, keeps the work going, checks the result and remembers what matters. **It comes back to you for one thing: the decision.**

```sh
git clone https://github.com/open-alex/alex.git && cd alex
npm --prefix web ci && make build
./bin/alex hub init
./bin/alex hub serve     # open http://127.0.0.1:9740, it starts in Chinese: 设置 → 语言 / Language
```

There is no Alex cloud: records, code and logins stay on your own machines. New chats start with full access, so an executor can do whatever your account can. [Tighten that first](#quickstart) if you want to.

## Forget which computer

At work, at home or gathering dust in a drawer: a machine that runs Alex joins the same pool. New work first looks at what it needs, then goes to the least busy machine that has it. Chats, progress and memory are the same on all of them.

<p>
<picture>
  <source media="(max-width: 640px) and (prefers-color-scheme: dark)" srcset="docs/readme/cloud-phone.en.dark.svg">
  <source media="(max-width: 640px)" srcset="docs/readme/cloud-phone.en.light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/cloud.en.dark.svg">
  <img alt="Animation: five machines, three jobs. The blank login page can go anywhere and goes to the Mac mini, which is used least. The company report needs the company network, which only the work Mac has. After the Mac mini is switched off, the upgrade goes to the mini PC, which is free." src="docs/readme/cloud.en.light.svg" width="100%">
</picture>
</p>

- **Any machine you have.** macOS and Linux, on Intel, AMD or ARM: laptops, mini PCs, cloud machines. Every 2 cores with 4 GiB can run one job.
- **Conditions are labels.** `net=corp`, `display=yes`, `gpu=a100`. Company work stays on the company machine, and a screenshot goes where there is a screen. Work on a project goes to machines that have it.
- **One is switched off, new work goes elsewhere.** If no machine fits, Alex says what is missing before it starts.
- **Each machine you add lets more jobs run at once.** One job still runs on one machine: small ones do not combine into a big one. The phone is for talking and deciding, not for computing.

## Cognitive offloading, not cognitive transfer

Agents took the typing. In return you got the machines, the watching, the quotas and the checking. The load changed shape and stayed with you: that is *transfer*.

Alex is built for *[offloading](https://doi.org/10.1016/j.tics.2016.07.002)*: everything but the decision goes to something you can trust to hold it.

| What was on your mind | Now |
| --- | --- |
| Which chat, which machine is this for? | **Sorted.** One message reaches the right chat and machine. If Alex is not sure what you mean, it asks with buttons. Sorting by meaning needs a small model |
| How far is it, and will the quota last? | **Watched.** One model stops at step five, the next goes on at step six. Waiting for CI costs no tokens |
| It says “fixed”. Is it? | **Checked.** Once checks are on for a project, your command runs on its own in a clean copy, and only what passes is committed |
| I have explained this before | **Remembered.** Versioned Markdown that you can read, edit or delete |
| CSV or Excel? Tonight or tomorrow? | **Still you.** You get the options, each with its consequence, and tap one |

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/app-phone.en.webp">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/app.en.dark.webp">
  <img alt="The Alex home page: chats grouped by project on the left, the timeline in the middle, and what waits for you or is in progress on the right." src="docs/readme/app.en.light.webp" width="100%">
</picture>
</p>

<sub>The real app, with sample data. The decisions that wait for you are at the top right.</sub>

## One job, all the way

<p>
<picture>
  <source media="(max-width: 640px) and (prefers-color-scheme: dark)" srcset="docs/readme/way-phone.en.dark.svg">
  <source media="(max-width: 640px)" srcset="docs/readme/way-phone.en.light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/way.en.dark.svg">
  <img alt="Animation: the record of one job. At 21:04 it goes to the Mac mini. Codex runs out of quota after step five and Claude Code goes on from step six. The first check fails and sends the job back. The second one passes, the job is committed, waits for CI without tokens and ends with a receipt written from the record." src="docs/readme/way.en.light.svg" width="100%">
</picture>
</p>

The handover note and the receipt are written from the record, not from a model's summary: what was done, what did not work, what is still pending. [How it works](docs/how-it-works.md) has the numbers, thresholds and limits.

> [!NOTE]
> Automatic checks are switched on per project, and the chat has to run in auto or ask mode. In the default, full access, nothing is checked until you press "check and commit". [How to switch it on](docs/how-it-works.md#a-reply-is-not-a-delivery)

## Architecture

<p>
<picture>
  <source media="(max-width: 640px) and (prefers-color-scheme: dark)" srcset="docs/readme/plan-phone.en.dark.svg">
  <source media="(max-width: 640px)" srcset="docs/readme/plan-phone.en.light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/plan.en.dark.svg">
  <img alt="Architecture: a phone and a tablet are channels and are wired to the Hub, a round base that carries the mark of Alex. Skill, MCP, Plugin and Hook are docked on it. Blue cables run from the Hub to five machines, each with a Node that runs Claude Code, Codex or Antigravity." src="docs/readme/plan.en.light.svg" width="100%">
</picture>
</p>

| Part | Its one job | What it never does |
| --- | --- | --- |
| **Channel** | Takes messages in, sends replies and choices out | Decide what a message means |
| **Hub** | Decides and records: routing, scheduling, delivery, permission, knowledge | Run an agent |
| **Node** | Works on a device. Dials out, and keeps a journal while offline | Open a port |
| **Executor** | Claude Code, Codex or Antigravity, the official command line with your own login | See the secrets Alex keeps |

**IM is a channel, not the foundation.** Web, phone and terminal work without it. Feishu / Lark is the one IM connected so far. All channels share one timeline: settle it in one, and it is settled everywhere.

**You are never locked in.** There is no agent loop of our own, and the official system prompt is never overridden. `alex node resume` takes a Claude Code or Codex chat back to your terminal at any time.

## Plugins

Write what you keep repeating as a skill, and what must never happen as a hook. Then stop thinking about it. All four kinds start switched off, and installing never grants anything.

| | You bring | Where it runs | You approve |
| --- | --- | --- | --- |
| **Skill** | `SKILL.md` with its text files | In the executor's context. Scripts never start by themselves | Switching it on |
| **MCP&nbsp;server** | A command or an HTTPS address | On the device you choose | Every tool, one by one. A changed tool loses its grant |
| **Plugin** | A Git repository. Claude Code and Codex plugin formats are read as they are | On the device you choose | Each service, then each tool |
| **Hook** | One expression that says `pass` or `deny` | In a sandbox without files or network | A test run, then switching it on |

From a plugin, Alex loads only the skills and MCP servers. Everything else is listed as skipped, never run silently. A rule is one line. This one keeps executors from sending private messages in your name through Alex:

```python
"deny" if text == "alex_im_user_dm" else "pass"
```

[Extend Alex](docs/extend.md) has every step, and says what hooks cannot see.

## One core, shaped by you

| | The same for everyone | Yours |
| --- | --- | --- |
| **Where a message goes** | What you point at, then a small model, then a question | Your projects, device names and choice of small model |
| **Who does it** | One fails, the next in line takes over | Which models do which kind of work, and in what order |
| **Where it runs** | Conditions, then the least busy device | Labels and how many jobs run at once |
| **When it is done** | Check, commit, a receipt from the record | Your check command, and whether it ends in a commit, a pull request or a release |
| **What is allowed** | New chats start with full access. Once tightened, only your own click widens it | Full access, auto or ask, and a grant for each tool |
| **What it knows** | Versioned Markdown with sources | Your memories, profile and instructions |

Most things are a setting, and the next step is an extension. Neither needs Go code. Only another executor or another IM means [writing code](docs/extend.md#3-code).

## Quickstart

You need macOS or Linux with Go 1.27.4 and Node.js 24 (or later), npm, Git, Make and Bash, and Claude Code or Codex installed and signed in. Then run the four lines at the top. The app starts in Chinese. For English, go to 设置 → 语言 / Language.

**Add a machine.** On the Devices page choose **Pair device** and run the command it shows on that machine. Before you connect a company computer, check what your company allows.

> [!IMPORTANT]
> New chats start with full access: an executor can do what your account can. To tighten that first, choose auto or ask under the permission settings.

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

- It is for **one person**, not for a team. You build it from source; there are no packages yet.
- It does not run natively on Windows.
- Antigravity runs jobs, but without Alex's own tools.
- Routing by meaning needs a small model: local, or one from Claude or Codex. Until you connect one, Alex goes by what you quote or name, and the chat you last spoke in.
- Your own check commands run on macOS only for now.
- Some of the deeper documentation is in Chinese.

**Read on:** [What each page does](docs/guide.md) · [Deploy and add devices](docs/deploy.md) (Chinese) · [Backup](docs/backup.md) (Chinese) · [Security](SECURITY.md) · [Why it is built this way](docs/design/philosophy-and-concepts.md) (Chinese) · [Contributing](CONTRIBUTING.md)

<p align="center"><sub><a href="LICENSE">Apache-2.0</a> · <a href="NOTICE">Third-party notices</a></sub></p>
