<h1 align="center">
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/hero-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/hero.zh.dark.svg">
  <img alt="Alex。一句话交代，检查过再交付。动画：一句话选出对话、设备和模型，汇成一次执行，检查通过后提交。" src="docs/readme/hero.zh.light.svg" width="100%">
</picture>
</h1>

<p align="center">
  <a href="README.md">English</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="docs/guide.zh-CN.md">使用说明</a> ·
  <a href="docs/deploy.md">部署</a> ·
  <a href="SECURITY.md">安全</a>
</p>

Alex 是自托管的个人工作中枢，让 Claude Code、Codex 和 Antigravity 在你自己的几台机器上替你干活。你在网页、手机或飞书里说一句话，Alex 找到它属于哪条对话，选好设备和模型，动手，检查，然后告诉你结果。没有云端服务，记录、代码和登录都在你的机器上。

## 说一句，就到对的那条对话

不用先选项目、目录或对话，直接说。Alex 分三步判断这句话该去哪：

1. **先看你指明了什么。** 引用、对话编号、按钮，或者正开着的对话，直接送到，不调用模型。
2. **再听意思。** 小模型只在现有对话和几个固定动作里挑一个，答不出选项以外的东西。代码里没有关键词表。
3. **没听准就问。** 把握不到一半，就摆出按钮让你点。插进正在跑的对话要七成把握，停掉任务要九成五。

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/route-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/route.zh.dark.svg">
  <img alt="动画：五句话从网页、手机和飞书进来。一句带引用，直接送到；三句按意思分到对应的对话；最后一句没听准，摆出两个按钮让本人选。" src="docs/readme/route.zh.light.svg" width="100%">
</picture>

<sub>自建的 8B 分类器实测：20 道内置试题全对，中位 0.31 秒；日常 32 句中位 0.84 秒，七成在 1 秒内（2026 年 12 月）。分类器默认关闭，在「模型」页接上。关着的时候，没指明去处的话接着你一天内最后说过的那条，没有就新开。</sub>

## 几台机器，当一台用

给设备贴上标签，比如 `display=yes`、`gpu=a100`、`net=corp`。活带着条件来，Alex 逐条筛，从剩下的设备里挑占用比例最低的一台。你也可以直接说「用带屏幕的那台跑」。

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/devices-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/devices.zh.dark.svg">
  <img alt="动画：三件活依次到来，按在线、标签和目录、执行器、占用比例四个条件筛设备。不符合的变暗并写明缺什么，剩下里占用比例最低的一台接活。" src="docs/readme/devices.zh.light.svg" width="100%">
</picture>

- **几件一起做，按硬件算。** 每 2 核加 4 GiB 内存算一个位置，也可以手动改。定时任务这类后台活会给你留出一个位置。
- **等批准不占位置。** 一件活停下来等你点头时，后面的先跑。
- **同一个仓库不打架。** 两条对话同时改一个 Git 仓库，后来的自动进单独的工作副本，合不合由你定。
- **做不了就早说。** 没有合适的设备，开工前就告诉你缺哪个标签、哪个目录，还是哪个执行器没登录。

## 按活选模型，断了有人接

每类活有自己的档位，档位里排好先后。前一个限流或额度用完，后一个接手。

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/models-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/models.zh.dark.svg">
  <img alt="动画：四类活对应四个档位。日常主力里的 Codex 做完第五步时额度用完，写出交接单，Claude Code 拿着它从第六步接着做，直到检查通过。" src="docs/readme/models.zh.light.svg" width="100%">
</picture>

| 档位 | 适合 | 出厂顺序 |
| --- | --- | --- |
| 最强推理 | 架构设计、疑难排查 | Codex 高 → Claude Code 极高 |
| 日常主力 | 写代码、改问题。新对话默认用它 | Codex 中 → Claude Code 中 |
| 独立把关 | 换一家模型来复核 | Claude Code 高 → Codex 高 |
| 便宜快速 | 定时任务和起标题默认用它 | Codex 低 → Claude Code 低 |

档位在输入框里选，也可以直接说「让 Codex 来做」。每一档的执行器、模型、思考强度和可用设备都能改。

- **交接单照记录写，不让模型总结。** 里面是最初的要求、最近几轮对话、改过的文件、做过的步骤和附件。
- **说不清的不硬接。** 停下的那一刻还有一步不知道做没做成，就先请你核对，不换人重做。
- **没人能接就等。** 执行器报了恢复时间，Alex 到点自己接着做，「完全放开」的一轮除外。

## 回复了不算，查过才算

模型说「改好了」，不等于改好了。给项目登记检查命令以后，设备在每轮改动后独立跑一遍：没过，带着失败输出回去改；过了才提交，并留下回执。

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/loop-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/loop.zh.dark.svg">
  <img alt="动画：交代一件事，第一轮检查没过，带着失败输出回去改，第二轮通过后提交，睡着等 CI，通过后醒来给出回执。" src="docs/readme/loop.zh.light.svg" width="100%">
</picture>

- **等待不花 token。** 等 CI、等提交、等时间，或者等另一件事做完，都由 Alex 记下条件，条件到了再叫醒原来的会话。
- **回执由 Hub 按记录写。** 做了什么、哪一步没做成、在等什么，都有出处。
- **只有你能定的事才来找你。** 批准、二选一、确认做完，在网页、手机或飞书任一处点了，别处一起收起。

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/app-phone.zh.webp">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/app.zh.dark.webp">
  <img alt="Alex 的总台：左边是按项目分组的对话，中间是时间线，右边是等你决定的事和正在做的事。" src="docs/readme/app.zh.light.webp" width="100%">
</picture>

<sub>真实界面，数据是虚构的。</sub>

## 结构

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/plan-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/plan.zh.dark.svg">
  <img alt="动画：网页、手机、飞书和命令行把话交给 Hub。Hub 管分流、调度、交付、把关和记录，自己不执行。每台设备上的 Node 主动连到 Hub，在本机运行 Claude Code、Codex 和 Antigravity。" src="docs/readme/plan.zh.light.svg" width="100%">
</picture>

一个二进制文件，两种角色。**Hub** 管判断和记录，**Node** 在每台设备上管执行。只有一台电脑时，两者一起启动。

| 坚持什么 | 所以 |
| --- | --- |
| 控制和执行分开 | Hub 不跑任何任务。设备主动连出，不开端口。断网时先记在本地，连上以后按顺序补齐 |
| 用原生执行器，不自造智能体 | 直接运行官方命令行，用你自己的登录和订阅。Claude Code 和 Codex 的对话，随时能用 `alex node resume` 回到终端接着干 |
| 事实先筛，模型后选 | 在线、标签和权限由代码判断，模型只在合法的选项里挑 |
| 拿不准就问 | 每个判断都带着把握，弄错的代价越大，门槛越高 |
| 结果看证据 | 做没做完，看退出码、提交和版本号，不看模型怎么说 |
| 记录比进程可靠 | 目标和等待条件都在数据库里，重启、换设备、换模型都接得上 |
| 权限只收不放 | 保险库里的密钥加密保存，不进执行器的环境变量。别人的话引出的活，借不到你的权限 |

## 快速开始

需要 Go 1.27.4、Node.js 24 或更新版本、npm、Git、Make 和 Bash，支持 macOS 和 Linux。先用临时目录和模拟执行器试一遍，不调用真实模型：

```sh
git clone https://github.com/open-alex/alex.git && cd alex
npm --prefix web ci
make build
export ALEX_HOME="$(mktemp -d)"
./bin/alex hub init
./bin/alex hub serve --addr 127.0.0.1:19740 --local-harnesses fake
```

打开 <http://127.0.0.1:19740>。

正式使用时换一个终端，不设 `ALEX_HOME`。数据放在 `~/.alex`，本机装好并登录过的 Claude Code、Codex 和 Antigravity 会自动识别：

```sh
./bin/alex hub init
./bin/alex hub serve
```

打开 <http://127.0.0.1:9740>。要加一台设备，在「设备」页点「配对设备」，把给出的命令拿到那台机器上运行，再给它贴上标签。

## 接下来看什么

| 想做什么 | 看这里 |
| --- | --- |
| 每个页面怎么用 | [使用说明](docs/guide.zh-CN.md) |
| 用域名访问、接入更多设备 | [部署](docs/deploy.md) |
| 备份、换电脑 | [备份与恢复](docs/backup.md) |
| 换新版本 | [发布](docs/release.md) |
| 对外开放之前 | [安全](SECURITY.md) |
| 为什么这样设计 | [设计理念与核心概念](docs/design/philosophy-and-concepts.md) |
| 参与开发 | [开发说明](CONTRIBUTING.md) |

## 许可

Alex 采用 [Apache License 2.0](LICENSE)。第三方素材按各自的许可使用，见 [NOTICE](NOTICE)。其中 `web/src/components/affect/agent-inbox.tsx`、`web/src/components/affect/agent-tree.tsx`、`web/src/components/affect/approval-card.tsx` 和 `web/src/components/affect/model-picker.tsx` 属于 affectUI Pro，不在 Apache 许可范围内。你可以随 Alex 运行和修改它们，单独用到别处需要自己购买 [affectUI Pro 许可](https://www.affectui.com/license)。
