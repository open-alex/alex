<h1 align="center">
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/hero-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/hero.zh.dark.svg">
  <img alt="Alex。一句话交代，不用守着。动画：一句话选出对话、设备和模型，汇成一次执行，检查通过后提交。" src="docs/readme/hero.zh.light.svg" width="100%">
</picture>
</h1>

<p align="center">
  <a href="README.md">English</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="docs/guide.zh-CN.md">使用说明</a> ·
  <a href="docs/deploy.md">部署</a> ·
  <a href="SECURITY.md">安全</a>
</p>

Alex 是自托管的个人工作中枢，让 Claude Code、Codex 和 Antigravity 在你自己的几台机器上替你干活。你在网页、客户端或 IM 里说一句话，分拣、排队、换人、记事、核对和跟进由它来做。没有 Alex 云端，记录、代码和登录都在你的机器上。

## 和常见的 ADE 有什么不同

常见的 ADE 把力气花在同时开很多智能体上：一个任务一个工作副本，看哪个、催哪个、验哪个，多半还得你来。Alex 把力气花在另一头：**让你不用守着。**

- **[智能筛选](#智能筛选)**：能确定的代码定，要听意思的让小模型做选择题，做错代价越大要的把握越高。
- **[不用你分拣](#不用你分拣)**：不选项目、不开会话，说一句就到该去的对话和设备。
- **[不用你盯着](#不用你盯着)**：断了换人接着做，做没做完看证据，只有你能定的事才来找你。
- **[不会自作主张](#不会自作主张)**：意思拿不准就问，程序和别人放不宽你的权限。
- **[知识库](#知识库越用越认识你)**：记下的东西是你看得见的文件，开工时自己带上；对你的了解带着原话依据。

## 智能筛选

Alex 有很多地方要判断：这句话接哪条对话、停哪一件、换不换执行器、派到哪台设备、这段回答能不能发进群。用的是同一套办法：

1. **能确定的，代码直接定。** 引用、对话编号、按钮和正开着的对话直接送到；离线、没授权目录、没装执行器的设备先划掉。
2. **要听意思的，小模型做选择题。** 它看不到工具，不替你写字，只能从给出的选项里挑。代码里没有关键词表。
3. **按做错的代价定门槛。** 把握不够就问你，或者保持原样。

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/select-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/select.zh.dark.svg">
  <img alt="动画：三句话依次到来。代码先划掉归档的对话、离线的设备和做完的任务，小模型在剩下的选项里打分。接对话要过半，派设备要 85%，停任务要 95%；最后一句只有 58%，不停任务，摆按钮问本人。" src="docs/readme/select.zh.light.svg" width="100%">
</picture>

| 判断什么 | 要多大把握 | 不够时 |
| --- | --- | --- |
| 这句话接哪条对话 | 过半 | 摆按钮让你选 |
| 插话进正在跑的对话 | 70% | 摆按钮 |
| 停掉哪件事 | 95% | 摆按钮 |
| 换哪个执行器做 | 95% | 不换，有几分像就问你 |
| 话里点名了哪台设备、哪个项目 | 85% | 当你没指定，按事实和忙闲派 |
| 等批准的那一步还要不要做 | 70% | 照旧等你点 |
| 回答能不能发进群 | 每项检查 93% | 不发 |

这个小模型叫「分类器」，可以接本机的 Ollama、llama.cpp、兼容 OpenAI 的接口，或直接用 Claude、Codex 里的模型。接上以后先跑内置试题，试出过误停的不让它判断停止。

<sub>自建的 8B 分类器实测：20 道内置试题全对，中位 0.31 秒；日常 32 句中位 0.84 秒，七成在 1 秒内（2026 年 12 月）。分类器默认关闭，在「模型」页接上。关着的时候，没指明去处的话接着你一天内最后说过的那条，没有就新开。</sub>

## 不用你分拣

不用先选项目、目录或对话，直接说。引用、编号、按钮或正开着的对话直接送到；其余按意思分到现有对话，或者新开一条；没听准就摆按钮问一句。

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/route-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/route.zh.dark.svg">
  <img alt="动画：五句话从网页、客户端和 IM 进来。一句带引用，直接送到；三句按意思分到对应的对话；最后一句没听准，摆出两个按钮让本人选。" src="docs/readme/route.zh.light.svg" width="100%">
</picture>

- **「刚才那个」听得懂。** 新开一件事时，带上你一天内在别处说的最近几句和各自做到哪了。
- **几个入口是一个 Alex。** 网页、客户端和 IM 里说的话排成一条时间线。离开一阵子回来，先看到做完几件、没做完几件、几件等你。
- **对话之间通气。** 别的对话正在改同一个仓库的哪些文件，开工时会告诉执行器。

### 几台机器，当一台用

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

## 不用你盯着

### 断了接得上

每类活有自己的档位。档位里用哪些执行器和模型、谁先谁后，由你排；前一个限流、额度用完、登录失效或连不上模型，后一个接手。

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/models-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/models.zh.dark.svg">
  <img alt="动画：四类活对应四个档位。比如日常主力里的 Codex 做完第五步时额度用完，写出交接单，Claude Code 拿着它从第六步接着做，直到检查通过。" src="docs/readme/models.zh.light.svg" width="100%">
</picture>

| 档位 | 适合 |
| --- | --- |
| 最强推理 | 架构设计、疑难排查 |
| 日常主力 | 写代码、改问题。新对话默认用它 |
| 独立把关 | 换一家模型来复核 |
| 便宜快速 | 定时任务和起标题默认用它 |

档位在输入框里选，也可以直接说「让 Codex 来做」。

- **交接单照记录写，不让模型总结。** 里面是最初的要求、最近几轮对话、改过的文件、做过的步骤和附件。
- **说不清的不硬接。** 停下的那一刻还有一步不知道做没做成，就先请你核对，不换人重做。
- **没人能接就等。** 「自动」和「询问」档下，执行器报了恢复时间，Alex 到点自己接着做。
- **重启接着做。** 升级、重启、崩溃以后，设备回来在原来的会话里接着做；该停下核对的，停下等你。
- **压缩不丢话。** 执行器压缩过上下文，下一句会重新带上你最初的要求和后来说过的话，用原话，不用模型的摘要。

### 回复了不算，查过才算

模型说「改好了」，不等于改好了。给项目登记检查命令以后，设备在改动的干净副本里独立跑一遍：没过，带着失败输出回去改；过了才提交，并留下回执。

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/loop-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/loop.zh.dark.svg">
  <img alt="动画：交代一件事，第一轮检查没过，带着失败输出回去改，第二轮通过后提交，睡着等 CI，通过后醒来给出回执。" src="docs/readme/loop.zh.light.svg" width="100%">
</picture>

- **只提交这件事改的。** 动手之前就没提交的别的文件，不会被带进提交。
- **等待不花 token。** 等 CI、等提交、等时间，或者等另一件事做完，都由 Alex 记下条件，条件到了再叫醒原来的会话。
- **回执由 Hub 按记录写。** 做了什么、哪一步没做成、在等什么，都有出处。

> [!NOTE]
> 自动检查要先开启：设备上用 `workspace-grant.json` 登记这个目录，对话用「自动」或「询问」档。默认的「完全放开」只记下改了哪些文件，等你点「检查并提交」。自己写的检查命令目前只能在 Mac 上跑。规则见[托管闭环设计](docs/design/hosting-loop.md)。

### 需要你时才找你

- **一句「没完成的都做掉」。** 上次没做完的、被打断的、回复过没人确认的、记下还没开始的，一件件派下去，最多两件同时做，最高只用「自动」档，最后按记录给一份回执。
- **要你拿主意时给选项。** 两到四个做法，各写一句后果，点一下原来的会话接着做。等你的时候不占设备。
- **一处点了，处处收起。** 批准、选择和确认做完，网页、客户端或 IM 任一处处理即可。网页上没看到的会私聊提醒你，可以设免打扰时段。

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/app-phone.zh.webp">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/app.zh.dark.webp">
  <img alt="Alex 的总台：左边是按项目分组的对话，中间是时间线，右边是等你决定的事和正在做的事。" src="docs/readme/app.zh.light.webp" width="100%">
</picture>

<sub>真实界面，数据是虚构的。</sub>

## 不会自作主张

- **默认放开，放权只认你。** 你的新对话默认「完全放开」，执行器能动你账号能动的一切，可以在设置的「权限」里改成「自动」或「询问」。放宽权限只认你在网页上的点击；晚点由 Alex 自己接着做的一轮，取当时和现在两档里更窄的。同一账号下刻意伪造网页请求的程序防不住，见[权限设计](docs/design/runtime-and-permissions.md)。
- **别人的话借不到你的权限。** 认不出是你本人的话，在托管项目里只能看，不能改。
- **群里另关一间房。** 群聊里的提问在隔离环境回答，只读你勾选给它的知识和已提交的代码，发出前过一道本机分类器检查，没开分类器就不回答。你本人在群里问也不提权。

## 知识库：越用越认识你

说一句「记住……」，或者执行器干活时写下一条，都落成一篇带版本的 Markdown。你在网页上能搜、能改、能忘。

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/know-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/know.zh.dark.svg">
  <img alt="动画：知识库里有记忆和文档。开工时相关的两条记忆跟着这句话交给执行器；执行器搜到发布手册，再沿链接走两跳拿到回滚步骤和值班名单；说一句记住，对应的条目出现第二版，旧版保留。" src="docs/readme/know.zh.light.svg" width="100%">
</picture>

- **开工自动带上。** 你说一句话，Alex 按它找出最相关的记忆（最多 3 条），跟个人档案一起交给执行器。只带你本人记下、还没过期的；后来改过的以改后为准。
- **要细查，执行器自己翻。** 它能搜索和读原文，文档之间的 `[[链接]]` 往外走两跳。
- **不靠模型也能用。** 中文分词全文检索加链接，在本机完成，不调模型，不联网，不用向量库。
- **来源分得清。** 每条带出处。别人对话里让它记的标为外部来源，盖不掉你说过的。
- **能忘。** 忘记后立刻不再使用，24 小时内能撤销；回收区里可以彻底清理，原对话和已有备份不受影响。
- **给别人看要你点。** 群里的机器人只读你勾选给它的条目。

除了知识库，还有两样专门记「你」的东西：

- **个人档案，认识要有依据。** 经你同意，Alex 在每台设备上看你最近和编程工具说过的话，密钥和联系方式先遮住，写一份画像草稿。依据可以展开看，你改完点保存才写入，旧版本能退回。
- **决定记原话。** 对话里的一句话可以记成「决定与经验」并写上适用前提。开了本机话题分类器，新消息和前提对不上时提醒你回看。

## 还有这些

| | |
| --- | --- |
| 事项和定时任务 | 跨几天的事记成事项，有目标、步骤和验收标准；定时任务按时间派活 |
| 技能 | 从设备导入，启用了才给执行器用；有历史版本，能撤销授权 |
| MCP 和 Hooks | 在各台设备上扫描，扫描不等于授权 |
| 多仓库项目 | 一个项目挂几个仓库，可以让 Alex 按依赖找出相关的 |
| 翻旧账 | 执行器能搜你以前的对话，不用你复述 |
| 用量 | 按事项、对话、执行器和设备看花了多少 |

## 结构

<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/plan-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/plan.zh.dark.svg">
  <img alt="动画：网页、客户端、IM 和命令行把话交给 Hub。Hub 管分流、调度、交付、把关和记录，自己不执行。每台设备上的 Node 主动连到 Hub，在本机运行 Claude Code、Codex 和 Antigravity。" src="docs/readme/plan.zh.light.svg" width="100%">
</picture>

一个二进制文件，两种角色。**Hub** 管判断和记录，**Node** 在每台设备上管执行。只有一台电脑时，两者一起启动。

| 坚持什么 | 所以 |
| --- | --- |
| 控制和执行分开 | Hub 不跑任何任务。设备主动连出，不开端口。断网时先记在本地，连上以后按顺序补齐 |
| 用原生执行器，不自造智能体 | 直接运行官方命令行，用你自己的登录和订阅，只追加一小段说明，不覆写它的系统提示词。Claude Code 和 Codex 的对话，随时能用 `alex node resume` 回到终端接着干 |
| 事实先筛，模型后选 | 在线、标签和权限由代码判断，模型只在合法的选项里挑 |
| 记录比进程可靠 | 目标和等待条件都在数据库里，重启、换设备、换模型都接得上 |
| 密钥不过手执行器 | 保险库里的密钥加密保存，不进执行器的环境变量 |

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

打开 <http://127.0.0.1:9740>。新对话默认「完全放开」，想先收紧，在设置的「权限」里改。要加一台设备，在「设备」页点「配对设备」，把给出的命令拿到那台机器上运行，再给它贴上标签。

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

<p align="center"><sub><a href="LICENSE">Apache-2.0</a> · <a href="NOTICE">第三方声明</a></sub></p>
