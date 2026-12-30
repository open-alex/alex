<h1 align="center">
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/hero-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/hero.en.dark.svg">
  <img alt="Alex. One sentence in, checked work out. Animation: one sentence picks the chat, the device and the model. They meet in one run, which is checked and then committed." src="docs/readme/hero.en.light.svg" width="100%">
</picture>
</h1>

<p align="center">
  <a href="README.zh-CN.md">简体中文</a> ·
  <a href="#quickstart">Quickstart</a> ·
  <a href="docs/guide.md">Guide</a> ·
  <a href="docs/deploy.md">Deploy</a> ·
  <a href="SECURITY.md">Security</a>
</p>

Alex is a self-hosted home for the coding agents you already use. Say one sentence on the web, on your phone or in Feishu. Alex finds the chat it belongs to, picks a device and a model, runs Claude Code, Codex or Antigravity there, checks the result and tells you. There is no Alex cloud: records, code and logins stay on your machines.

## Say it once, it lands in the right chat

There is no project, directory or chat to pick first. Alex settles where a sentence goes in three steps:

1. **What you pointed at.** A quote, a chat id, a button or the chat you have open goes straight there, without a model call.
2. **What you mean.** A small model picks one of your chats or a few fixed actions. It cannot answer with anything that was not on offer. There are no keyword lists in the code.
3. **Not sure? It asks.** Below even odds you get buttons. Talking into work that is running takes 70%, stopping it takes 95%.

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/route-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/route.en.dark.svg">
  <img alt="Animation: five sentences come in from the web, the phone and Feishu. One quotes a message and goes straight there. Three go where they are meant to. For the last one Alex is not sure and shows two buttons." src="docs/readme/route.en.light.svg" width="100%">
</picture>

<sub>Measured with a self-hosted 8B classifier: 20 of 20 built-in test sentences right at a median of 0.31 s, and a median of 0.84 s over 32 everyday sentences, seven in ten under a second (December 2026). The classifier is off until you connect one on the Models page. Without it, a sentence that points nowhere goes on with the chat you last spoke in within a day, or starts a new one.</sub>

## Many machines, used like one

Give your devices labels such as `display=yes`, `gpu=a100` or `net=corp`. A job brings its conditions, Alex checks them one by one, and of the devices left the one with the smallest share in use gets the job. You can also just say "on the one with a screen".

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/devices-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/devices.en.dark.svg">
  <img alt="Animation: three jobs arrive in turn. Online, labels and directory, executor and load are checked. Devices that do not fit fade and say what they lack. The least busy of the rest takes the job." src="docs/readme/devices.en.light.svg" width="100%">
</picture>

- **Parallel work follows the hardware.** Every 2 cores with 4 GiB of memory make one slot, and you can change that. Background work such as schedules leaves one slot free for you.
- **Waiting for approval frees the slot.** While one job waits for your yes, the next one runs.
- **No fights over a repository.** When two chats change the same Git repository at once, the second gets its own worktree. Merging it back is your call.
- **It says no early.** If no device fits, you hear before the start whether a label, a directory or a sign-in is missing.

## The right model for the work, and a relay when it stops

Each kind of work has a tier with models in order. When the first is rate limited or out of quota, the next one takes over.

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/models-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/models.en.dark.svg">
  <img alt="Animation: four kinds of work and their four tiers. In the everyday tier Codex runs out of quota after step five and leaves a handover note. Claude Code goes on from step six until the checks pass." src="docs/readme/models.en.light.svg" width="100%">
</picture>

| Tier | Good for | Order it ships with |
| --- | --- | --- |
| Strongest | Architecture, hard bugs | Codex high → Claude Code extra high |
| Everyday | Code and fixes. The default for new chats | Codex medium → Claude Code medium |
| Second opinion | A review by a model from another maker | Claude Code high → Codex high |
| Quick and cheap | The default for schedules and chat titles | Codex low → Claude Code low |

Pick the tier in the composer, or just say "let Codex do this". You can change the executors, models, effort and devices of every tier.

- **The handover note comes from the record, not from a model.** It holds your first request, the last turns, the changed files, the steps taken and the attachments.
- **No guessing about half-done steps.** If nobody can tell whether the last step went through, Alex asks you to look instead of having it done twice.
- **Nobody left? It waits.** If the executor said when its quota is back, Alex goes on by itself at that time, except for a turn with full access.

## A reply is not a delivery

A model saying "fixed" does not make it fixed. Once a project has check commands, the device runs them on its own after every round of changes. A failure goes back with its output, a pass is committed, and you get a receipt.

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/loop-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/loop.en.dark.svg">
  <img alt="Animation: a request is worked on, fails its first check, goes back with the output, passes the second check, is committed, sleeps while CI runs, wakes up and ends with a receipt." src="docs/readme/loop.en.light.svg" width="100%">
</picture>

- **Waiting costs no tokens.** For CI, a commit, a time or another piece of work, Alex writes down the condition and wakes the same session when it is met.
- **The Hub writes the receipts from its records.** What was done, which step failed and what it waits for can all be traced.
- **You are only asked what only you can decide.** Approve, choose or confirm on the web, the phone or in Feishu, and the question is gone everywhere else.

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/app-phone.en.webp">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/app.en.dark.webp">
  <img alt="The Alex home page: chats grouped by project on the left, the timeline in the middle, and what waits for you or is in progress on the right." src="docs/readme/app.en.light.webp" width="100%">
</picture>

<sub>The real app with made-up data.</sub>

## How it is built

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/plan-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/plan.en.dark.svg">
  <img alt="Animation: web, phone, Feishu and the terminal hand sentences to the Hub. The Hub handles routing, scheduling, delivery, permission and records, and runs nothing itself. The Node on each device dials out to the Hub and runs Claude Code, Codex and Antigravity locally." src="docs/readme/plan.en.light.svg" width="100%">
</picture>

One binary, two roles. The **Hub** decides and records, a **Node** on each device does the work. On a single computer both start together.

| We hold on to | So |
| --- | --- |
| Control apart from execution | The Hub runs no work. Devices dial out and open no port. Offline, they keep a journal and catch up in order |
| Native executors, no agent loop of our own | The official command line tools run with your own logins and plans. `alex node resume` takes a Claude Code or Codex chat back into the terminal at any time |
| Facts first, models second | Code decides what is online, labelled and allowed. A model only picks among valid options |
| Ask when unsure | Every judgement comes with its odds, and the more a mistake would cost, the higher the bar |
| Evidence decides | Exit codes, commits and version numbers say whether work is done, not the model |
| Records outlive processes | Goals and conditions live in the database and survive a restart, another device or another model |
| Permissions only narrow | Secrets in the vault are encrypted and never reach an executor's environment. Work that comes out of somebody else's words cannot borrow your rights |

## Quickstart

You need Go 1.27.4, Node.js 24 or later, npm, Git, Make and Bash, on macOS or Linux. Try it first with a temporary home and a simulated executor, which calls no model:

```sh
git clone https://github.com/open-alex/alex.git && cd alex
npm --prefix web ci
make build
export ALEX_HOME="$(mktemp -d)"
./bin/alex hub init
./bin/alex hub serve --addr 127.0.0.1:19740 --local-harnesses fake
```

Open <http://127.0.0.1:19740>. The app starts in Chinese, English is under 设置 → 语言 / Language.

For real use, open another terminal without `ALEX_HOME`. The data goes to `~/.alex`, and Claude Code, Codex and Antigravity are picked up if they are installed and signed in:

```sh
./bin/alex hub init
./bin/alex hub serve
```

Open <http://127.0.0.1:9740>. To add a device, choose **Pair device** on the Devices page, run the command it shows on that machine, then give the device its labels.

## Where to go next

| You want to | Read |
| --- | --- |
| Learn what each page does | [Guide](docs/guide.md) |
| Use a domain, add devices | [Deploy](docs/deploy.md) (Chinese) |
| Back up, move to another computer | [Backup](docs/backup.md) (Chinese) |
| Update to a new version | [Release](docs/release.md) (Chinese) |
| Open it to a network | [Security](SECURITY.md) |
| Know why it is built this way | [Design](docs/design/philosophy-and-concepts.md) (Chinese) |
| Contribute | [Contributing](CONTRIBUTING.md) |

## License

Alex is licensed under the [Apache License 2.0](LICENSE). Third-party materials keep their own terms, listed in [NOTICE](NOTICE). Four files, `web/src/components/affect/agent-inbox.tsx`, `web/src/components/affect/agent-tree.tsx`, `web/src/components/affect/approval-card.tsx` and `web/src/components/affect/model-picker.tsx`, are part of affectUI Pro and are not covered by the Apache license. You may run and modify Alex with them, but using any of these files in anything else needs your own [affectUI Pro license](https://www.affectui.com/license).
