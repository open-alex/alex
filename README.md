<h1 align="center">
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/hero-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/hero.en.dark.svg">
  <img alt="Alex. Say it once and stop babysitting. Animation: one sentence picks the chat, the device and the model. They meet in one run, which is checked and then committed." src="docs/readme/hero.en.light.svg" width="100%">
</picture>
</h1>

<p align="center">
  <a href="README.zh-CN.md">简体中文</a> ·
  <a href="#quickstart">Quickstart</a> ·
  <a href="docs/guide.md">Guide</a> ·
  <a href="docs/deploy.md">Deploy</a> ·
  <a href="SECURITY.md">Security</a>
</p>

Alex is a self-hosted home for the coding agents you already use: Claude Code, Codex and Antigravity, working on your own machines. Say one sentence on the web, in a client or over IM. Sorting, queueing, handing over, checking and following up are its job. There is no Alex cloud: records, code and logins stay on your machines.

## What is different from a typical ADE

A typical ADE puts its effort into running many agents at once: a worktree per task, while watching them, nudging them and verifying them is mostly left to you. Alex puts its effort at the other end: **you should not have to babysit.**

- **[No sorting](#no-sorting)**: no project to pick and no session to open. A sentence finds its chat and its device.
- **[No babysitting](#no-babysitting)**: another model takes over when one stops, evidence says whether work is done, and you are only asked what only you can decide.
- **[No overstepping](#no-overstepping)**: when the meaning is unclear it asks, and neither programs nor other people can widen your permissions.
- **[It gets to know you](#it-gets-to-know-you)**: what it learns about you comes with your own words as evidence, and nothing is saved unless you save it.

## No sorting

There is no project, directory or chat to pick first. Alex settles where a sentence goes in three steps:

1. **What you pointed at.** A quote, a chat id, a button or the chat you have open goes straight there, without a model call.
2. **What you mean.** A small model picks one of your chats or a few fixed actions. It cannot answer with anything that was not on offer. There are no keyword lists in the code.
3. **Not sure? It asks.** Below even odds you get buttons. Talking into work that is running takes 70%, stopping it takes 95%.

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/route-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/route.en.dark.svg">
  <img alt="Animation: five sentences come in from the web, a client and IM. One quotes a message and goes straight there. Three go where they are meant to. For the last one Alex is not sure and shows two buttons." src="docs/readme/route.en.light.svg" width="100%">
</picture>

<sub>Measured with a self-hosted 8B classifier: 20 of 20 built-in test sentences right at a median of 0.31 s, and a median of 0.84 s over 32 everyday sentences, seven in ten under a second (December 2026). The classifier is off until you connect one on the Models page. Without it, a sentence that points nowhere goes on with the chat you last spoke in within a day, or starts a new one.</sub>

- **It knows what "that one" means.** A new chat starts with the last few things you said elsewhere within a day, and how each of them stands.
- **One Alex behind every door.** What you say on the web, in a client or over IM lands on one timeline. Come back after a while and you first see what got done, what did not and what waits for you.
- **Chats hear about each other.** If another chat is changing files in the same repository, the executor is told which ones before it starts.

### Many machines, used like one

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

## No babysitting

### It picks up where it broke off

Each kind of work has its own tier. You decide which executors and models are in a tier and in what order. When one is rate limited or out of quota, the next one takes over.

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/models-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/models.en.dark.svg">
  <img alt="Animation: four kinds of work and their four tiers. Say Codex in the everyday tier runs out of quota after step five and leaves a handover note. Claude Code goes on from step six until the checks pass." src="docs/readme/models.en.light.svg" width="100%">
</picture>

| Tier | Good for |
| --- | --- |
| Strongest | Architecture, hard bugs |
| Everyday | Code and fixes. The default for new chats |
| Second opinion | A review by a model from another maker |
| Quick and cheap | The default for schedules and chat titles |

Pick the tier in the composer, or just say "let Codex do this".

- **The handover note comes from the record, not from a model.** It holds your first request, the last turns, the changed files, the steps taken and the attachments.
- **No guessing about half-done steps.** If nobody can tell whether the last step went through, Alex asks you to look instead of having it done twice.
- **Nobody left? It waits.** In auto and ask mode, if the executor said when its quota is back, Alex goes on by itself at that time.
- **Restarts do not end the work.** After an upgrade, a reboot or a crash the device goes on in the same session. Where it has to be checked first, it stops and asks.
- **Compaction does not lose your words.** After an executor compacts its context, the next message brings your first request and what you said since, verbatim, not a model's summary.

### A reply is not a delivery

A model saying "fixed" does not make it fixed. Once a project has a check command, the device runs it on its own in a clean copy of the change. A failure goes back with its output, a pass is committed, and you get a receipt.

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/loop-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/loop.en.dark.svg">
  <img alt="Animation: a request is worked on, fails its first check, goes back with the output, passes the second check, is committed, sleeps while CI runs, wakes up and ends with a receipt." src="docs/readme/loop.en.light.svg" width="100%">
</picture>

- **Only this job's changes are committed.** Other files that were uncommitted before it began are not swept in.
- **Waiting costs no tokens.** For CI, a commit, a time or another piece of work, Alex writes down the condition and wakes the same session when it is met.
- **The Hub writes the receipts from its records.** What was done, which step failed and what it waits for can all be traced.

> [!NOTE]
> Automatic checks have to be switched on: register the directory in `workspace-grant.json` on the device, and run the chat in auto or ask mode. The default, full access, only records which files changed until you press "check and commit". Your own check command currently runs on a Mac only. The rules are in the [design of hosted delivery](docs/design/hosting-loop.md) (Chinese).

### It comes to you only when it needs you

- **One sentence clears the backlog.** "Finish everything that is not done": unfinished, interrupted, answered but unconfirmed and noted but not started work is handed out one by one, two at a time at most, in auto mode at the widest, and ends with a receipt written from the records.
- **When it needs a decision, it offers choices.** Two to four ways, each with its consequence. One tap and the same session goes on. No device is held while it waits.
- **Answer once, gone everywhere.** Approve, choose or confirm on the web, in a client or over IM. What you have not seen on the web reaches you in a private message, with quiet hours if you want them.

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/app-phone.en.webp">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/app.en.dark.webp">
  <img alt="The Alex home page: chats grouped by project on the left, the timeline in the middle, and what waits for you or is in progress on the right." src="docs/readme/app.en.light.webp" width="100%">
</picture>

<sub>The real app with made-up data.</sub>

## No overstepping

- **Open by default, and only you widen it.** Your new chats start with full access, so an executor can do whatever your account can. Switch to auto or ask under the permission settings. Only your own click on the web page widens permissions, and a turn that Alex resumes later takes the narrower of then and now. A program on your own account that deliberately forges page requests cannot be stopped, see [permissions](docs/design/runtime-and-permissions.md) (Chinese).
- **Other people's words cannot borrow your rights.** What cannot be proven to be yours can read a hosted project, not change it.
- **Group chats get a room of their own.** Questions from a group are answered in an isolated setting that reads only the knowledge you ticked and the committed code. A local classifier checks each answer before it is sent, and without one nothing is answered. Asking in the group does not raise your own rights either.

## It gets to know you

- **With evidence.** If you agree, Alex reads on each device what you recently said to your coding tools, masks secrets and contact details first, and drafts a profile. You can open the evidence, edit the draft, and it is written only when you save. Old versions can be restored.
- **Memory is files you can see.** Markdown with history that you can search, edit and make it forget.
- **Decisions keep your words.** Save something you said as a decision, with the premise it rests on. With the local topic classifier on, you are pointed back to it when a new message no longer fits the premise.

## How it is built

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/plan-phone.en.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/plan.en.dark.svg">
  <img alt="Animation: web, clients, IM and the terminal hand sentences to the Hub. The Hub handles routing, scheduling, delivery, permission and records, and runs nothing itself. The Node on each device dials out to the Hub and runs Claude Code, Codex and Antigravity locally." src="docs/readme/plan.en.light.svg" width="100%">
</picture>

One binary, two roles. The **Hub** decides and records, a **Node** on each device does the work. On a single computer both start together.

| We hold on to | So |
| --- | --- |
| Control apart from execution | The Hub runs no work. Devices dial out and open no port. Offline, they keep a journal and catch up in order |
| Native executors, no agent loop of our own | The official command line tools run with your own logins and plans. Alex appends a short note and never overrides their system prompt. `alex node resume` takes a Claude Code or Codex chat back into the terminal at any time |
| Facts first, models second | Code decides what is online, labelled and allowed. A model only picks among valid options |
| Records outlive processes | Goals and conditions live in the database and survive a restart, another device or another model |
| Executors never handle vault secrets | Secrets in the vault are encrypted and never reach an executor's environment |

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

Open <http://127.0.0.1:9740>. New chats start with full access. To tighten that first, change it under the permission settings. To add a device, choose **Pair device** on the Devices page, run the command it shows on that machine, then give the device its labels.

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
