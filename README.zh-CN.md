<h1 align="center">
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/hero-phone.zh.svg">
  <img alt="Alex。关掉脑子里那堆标签页。你的智能体，在你自己的机器上干活。动画：十一件惦记的事，比如 CI 过了没，一件接一件被吸进 Alex，最后只剩一件要你拿主意。" src="docs/readme/hero.zh.svg" width="100%">
</picture>
</h1>

<p align="center">
  <a href="https://open-alex.github.io/alex/zh/"><img alt="官网" src="https://img.shields.io/badge/官网-open--alex.github.io-ff9d4d?style=flat-square&labelColor=0d1117"></a>
  <img alt="支持 Claude Code、Codex 和 Antigravity" src="https://img.shields.io/badge/支持-Claude_Code_·_Codex_·_Antigravity-339cff?style=flat-square&labelColor=0d1117">
  <img alt="macOS 和 Linux" src="https://img.shields.io/badge/运行在-macOS_·_Linux-2ed3b7?style=flat-square&labelColor=0d1117">
  <a href="LICENSE"><img alt="Apache-2.0" src="https://img.shields.io/badge/许可-Apache--2.0-a08cff?style=flat-square&labelColor=0d1117"></a>
</p>

<p align="center">
  <a href="https://open-alex.github.io/alex/zh/"><b>官网</b></a> ·
  <a href="README.md">English</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#架构">架构</a> ·
  <a href="#插件">插件</a> ·
  <a href="docs/how-it-works.zh-CN.md">工作原理</a>
</p>

Alex 是自托管的工程参谋，带着你已经在用的编程智能体干活。你说一句话，它找到对的对话、机器和模型，让活一直往前走，核对结果，记住要紧的事。**只有一件事会回来找你：拿主意。**

没有 Alex 云端。记录、代码和登录都留在你的机器上。

## 认知卸载，不是认知转移

智能体接走了敲代码，换回来的是盯进度、催、核对和记事。这叫**转移**：担子换了个样子，还压在你脑子里。

Alex 要做的是 **[卸载](https://doi.org/10.1016/j.tics.2016.07.002)** ：担子真的离开你，交给一个信得过的地方拿着。

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/shift-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/shift.zh.dark.svg">
  <img alt="两栏动画。转移：智能体写代码，拆活、盯进度、催、核对、记事堆到你身上。卸载：同样五件事落到 Alex 那边，你手里只剩拿主意。" src="docs/readme/shift.zh.light.svg" width="100%">
</picture>
</p>

| 你惦记的 | 只是转移 | 卸给 Alex |
| --- | --- | --- |
| 哪条对话、哪台机器、哪个模型？ | 每次都你来选 | 先按事实筛，小模型在剩下的里面挑，拿不准就问 |
| 是不是卡住了？ | 隔一会儿看一眼 | 额度用完、登录失效，下一个模型拿着交接单接着做 |
| 真的修好了？ | 信它，或者自己从头看 | 你的检查命令在干净副本里独立跑，没过就带着输出退回去 |
| 还有什么没完？ | 靠脑子记 | 回执照记录写；说一句「没完成的都做掉」就接着推 |
| 又要从头讲一遍？ | 再打一遍字 | 你最初的原话和要紧的记忆自动带上 |
| 该不该这么做？ | 你 | **还是你。** 两到四个选项，各写一句后果，点一下 |

最后一行才是重点。Alex 接走的是操心，不是判断：做错代价大、意思又不清楚的时候，它问你，不猜。

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/app-phone.zh.webp">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/app.zh.dark.webp">
  <img alt="Alex 的总台：左边是按项目分组的对话，中间是时间线，右边是等你决定的事和正在做的事。" src="docs/readme/app.zh.light.webp" width="100%">
</picture>
</p>

<sub>真实界面，数据是虚构的。</sub>

## 替你卸下什么

### 分拣

不选项目，不开会话。指明了的直接送到，其余的送到你说的那条对话。几台机器当一台用：贴上 `display=yes`、`gpu=a100` 这样的标签，活会自己找到合适又最闲的那台。

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/route-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/route.zh.dark.svg">
  <img alt="动画：五句话从网页、手机和 IM 进来。一句带引用，直接送到；三句按意思分到对应的对话；最后一句没听准，摆出两个按钮让本人选。" src="docs/readme/route.zh.light.svg" width="100%">
</picture>
</p>

### 盯着

一个模型做到一半额度用完，你排的下一个从停下的那步接着做。交接单照记录写，不靠谁来总结。等 CI 不花 token：Alex 记下条件，条件到了再叫醒原来的会话。

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/models-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/models.zh.dark.svg">
  <img alt="动画：四类活对应四个档位。Codex 做完第五步时额度用完，写出交接单，Claude Code 拿着它从第六步接着做，直到检查通过。" src="docs/readme/models.zh.light.svg" width="100%">
</picture>
</p>

### 核对

「改好了」只是一句话。给项目登记检查命令以后，设备在改动的干净副本里独立跑一遍，过了才提交，而且只提交这件事改过的文件。

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/loop-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/loop.zh.dark.svg">
  <img alt="动画：交代一件事，第一轮检查没过，带着失败输出回去改，第二轮通过后提交，睡着等 CI，通过后醒来给出回执。" src="docs/readme/loop.zh.light.svg" width="100%">
</picture>
</p>

<sub>检查要按项目开启，<a href="docs/how-it-works.zh-CN.md#回复了不算查过才算">怎么开、目前能在哪跑</a>。</sub>

### 记着

说一句「记住……」，就落成一篇带版本的 Markdown，你能看、能改、能让它忘掉。下次开工，要紧的那几条自己跟上。每条都写明出处，检索不靠模型，也不用联网。

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/know-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/know.zh.dark.svg">
  <img alt="动画：开工时相关的两条记忆跟着这句话交给执行器；执行器搜到发布手册，再沿链接走两跳；说一句记住，对应的条目出现第二版，旧版保留。" src="docs/readme/know.zh.light.svg" width="100%">
</picture>
</p>

四件事背后的数字、门槛和限制，见[工作原理](docs/how-it-works.zh-CN.md)。

## 架构

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/plan-phone.zh.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/plan.zh.dark.svg">
  <img alt="动画：网页、手机、命令行和 IM 都是渠道，把话送进 Hub。Hub 管分流、调度、交付、把关和记录。每台设备上的 Node 主动连到 Hub，运行 Claude Code、Codex 和 Antigravity。Skills、MCP、Plugins 和 Hooks 从下方接入。" src="docs/readme/plan.zh.light.svg" width="100%">
</picture>
</p>

一个二进制文件，四个部分，各管一件事：

| 部分 | 只管一件事 | 从来不做 |
| --- | --- | --- |
| **渠道** | 把话带进来，把回复和选项带出去 | 判断一句话是什么意思 |
| **Hub** | 判断和记录：分流、调度、交付、把关、知识库 | 跑智能体 |
| **Node** | 在设备上干活。主动连到 Hub，断网先记在本地 | 开端口 |
| **执行器** | Claude Code、Codex 或 Antigravity 的官方命令行，用你自己的登录 | 看到保险库里的密钥 |

**IM 是渠道，不是地基。** 没有它，网页、手机和命令行照常用。目前接好的 IM 是飞书，私聊、群聊、审批和选择卡片都能用。在一个渠道说的话，可以到另一个渠道去答：时间线只有一条，一处定了，处处都定了。

Alex 不自造智能体循环，只给官方工具追加一小段说明，不覆写系统提示词。Claude Code 和 Codex 的对话，随时能用 `alex node resume` 拿回终端接着干。

## 插件

教 Alex 新本事有四种办法。装上时全是关着的，安装不等于授权。

| | 你提供 | 在哪运行 | 你批准什么 | 内容变了 |
| --- | --- | --- | --- | --- |
| **Skill** | `SKILL.md` 和它的文本文件 | 执行器的上下文里，脚本不会自己启动 | 启用 | 有历史，能退回 |
| **MCP 服务** | 一条命令，或一个 HTTPS 地址 | 你选的设备上 | 每个工具：只读，或每次问你 | 工具变了，授权自动失效 |
| **Plugin** | 一个 Git 仓库，用 Claude Code 或 Codex 的插件格式 | 你选的设备上 | 先是每个服务，再是每个工具 | 锁定到提交和内容哈希 |
| **Hook** | 一条只回答 `pass` 或 `deny` 的表达式 | 沙箱里，碰不到文件和网络 | 试跑通过，再启用 | 有历史，能退回 |

Plugin 就是 Skill 和 MCP 服务的打包装，所以给 Claude Code 或 Codex 做的插件仓库，不用再为 Alex 单出一版。Alex 只用这两部分，其余的（agents、commands、原生 hooks）会列成「已跳过」，不会悄悄运行。

一个 Skill 只要几行：

```markdown
---
name: daily-review
description: 复盘今天交付了什么
---
先核对验收记录，再列出还没完的。
```

一条规则也是。这个 Hook 不让执行器经 Alex 以你的名义发私信：

```python
"deny" if text == "alex_im_user_dm" else "pass"
```

四种办法的完整步骤，以及 Hook 看不到什么，见[扩展 Alex](docs/extend.zh-CN.md)。

## 通用的是机制，自定义的是内容

机制人人一样，写在代码里；往里面放什么归你，写在设置和文件里。

| | 通用：人人一样 | 自定义：你说了算 |
| --- | --- | --- |
| **话送到哪** | 先看事实，再问小模型，最后问你 | 你的项目、设备名，用哪个小模型 |
| **谁来做** | 前一个不行，顺位接手 | 四个档位里各放谁，谁先谁后 |
| **在哪做** | 先按条件筛，再挑最闲的 | 设备标签，一台同时做几件 |
| **怎样算完** | 独立检查、提交、回执 | 你的检查命令，做完是提交、开 PR 还是上线 |
| **能动什么** | 只有你在网页上点了才会放宽 | 完全放开、自动或询问，每个工具单独授权 |
| **知道什么** | 带版本、有出处的 Markdown | 你的记忆、个人档案和全局指令 |
| **会做什么** | 自带的和你加的工具，都过同一道关 | 你的 Skill、MCP 服务、Plugin 和 Hook |

要改到哪一步，分三层：

1. **改设置。** 档位、标签、检查、权限、档案、定时任务。不用写文件。
2. **装东西。** Skill、MCP 服务、Plugin、Hook。不用写 Go。
3. **写代码。** 接新的执行器或新的 IM，目前都要写 Go：执行器有现成接口可以实现，IM 还没有抽出接口。[具体要做什么](docs/extend.zh-CN.md#3-写代码)。

## 快速开始

需要 macOS 或 Linux，装好 Go 1.27.4、Node.js 24 或更新版本、npm、Git、Make 和 Bash，以及已经登录的 Claude Code 或 Codex。

```sh
git clone https://github.com/open-alex/alex.git && cd alex
npm --prefix web ci && make build
./bin/alex hub init
./bin/alex hub serve
```

打开 <http://127.0.0.1:9740>，说一句话。

> [!IMPORTANT]
> 新对话默认「完全放开」：你的账号能做什么，执行器就能做什么。想先收紧，在设置的「权限」里改成「自动」或「询问」。

**再加一台机器。** 在「设备」页点「配对设备」，把给出的命令拿到那台机器上运行，再贴上标签。

<details>
<summary><b>只想先看看？不调用模型也能试</b></summary>

用临时目录和一个只会复述的模拟执行器：

```sh
export ALEX_HOME="$(mktemp -d)" ALEX_HUB=http://127.0.0.1:19740
./bin/alex hub init
./bin/alex hub serve --addr 127.0.0.1:19740 --local-harnesses fake &
sleep 5
./bin/alex chat send --harness fake --wait "hello"
```

这条对话随后出现在 <http://127.0.0.1:19740>。在页面上新开对话需要真正的执行器。

</details>

## 现在到哪一步了

Alex 还年轻，改得很快。用之前先知道这些：

- 只服务**一个主人**，不是团队产品。
- 要从源码构建，还没有安装包。
- Claude Code 和 Codex 能用 Alex 的全部工具；Antigravity 能干活，但用不了这些工具。
- 按意思分流需要接一个小模型，本机的、Claude 或 Codex 里的都行。没接之前，按你指明的去处和最近说话的那条对话走。
- 自己写的检查命令目前只能在 macOS 上跑。

## 接着看

| 想做什么 | 看这里 |
| --- | --- |
| 弄清它怎么判断、交接和核对 | [工作原理](docs/how-it-works.zh-CN.md) |
| 加技能、工具、插件和规则 | [扩展 Alex](docs/extend.zh-CN.md) |
| 每个页面怎么用 | [使用说明](docs/guide.zh-CN.md) |
| 用域名访问、接入更多设备 | [部署](docs/deploy.md) |
| 备份、换电脑 | [备份与恢复](docs/backup.md) |
| 对外开放之前 | [安全](SECURITY.md) |
| 为什么这样设计 | [设计理念与核心概念](docs/design/philosophy-and-concepts.md) |
| 参与开发 | [开发说明](CONTRIBUTING.md) |

<p align="center"><sub><a href="LICENSE">Apache-2.0</a> · <a href="NOTICE">第三方声明</a></sub></p>
