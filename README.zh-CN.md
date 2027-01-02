<h1 align="center">
<picture>
  <source media="(max-width: 640px) and (prefers-color-scheme: dark)" srcset="docs/readme/hero-phone.zh.dark.svg">
  <source media="(max-width: 640px)" srcset="docs/readme/hero-phone.zh.light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/hero.zh.dark.svg">
  <img alt="Alex：事情交给它，主意留给你。MacBook、Mac mini、迷你主机、旧笔记本和云主机围着 Alex 的标志。登录白屏交给最闲的 Mac mini，公司报表交给连着公司网络的 MacBook，夜里的备份交给旧笔记本，它们依次亮起。最后亮的是标志上的蓝色圆球：Alex 只回来问你一句，CSV 还是 Excel？" src="docs/readme/hero.zh.light.svg" width="100%">
</picture>
</h1>

<p align="center">
  <a href="https://open-alex.github.io/alex/zh/"><b>官网，能直接试</b></a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#架构">架构</a> ·
  <a href="#插件">插件</a> ·
  <a href="docs/how-it-works.zh-CN.md">工作原理</a> ·
  <a href="README.md">English</a>
</p>

Alex 把你所有的电脑连成一朵**个人智云**，带着你已经在用的 Claude Code 和 Codex 干活。你说一句话，它挑机器、盯进度、核对结果、记住要紧的事，**只有拿主意这一件会回来找你。**

```sh
git clone https://github.com/open-alex/alex.git && cd alex
npm --prefix web ci && make build
./bin/alex hub init
./bin/alex hub serve     # 打开 http://127.0.0.1:9740，说一句话
```

没有 Alex 云端，记录、代码和登录都留在你自己的机器上。新对话默认「完全放开」，执行器（Claude Code、Codex 这类工具）能做你账号能做的一切，[想先收紧看这里](#快速开始)。

## 别管哪台电脑，只管说

公司的、家里的、抽屉里吃灰的，装上 Alex 就进同一个池子。新活先看条件，再去最闲的那台。换到哪台，对话、进度和记忆都是同一份。

<p>
<picture>
  <source media="(max-width: 640px) and (prefers-color-scheme: dark)" srcset="docs/readme/cloud-phone.zh.dark.svg">
  <source media="(max-width: 640px)" srcset="docs/readme/cloud-phone.zh.light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/cloud.zh.dark.svg">
  <img alt="动画：五台机器，三件活。修登录白屏哪台都行，给了最闲的 Mac mini。改公司报表要公司网络，只有公司 MacBook 连得上。Mac mini 关机以后，升级依赖自己去了空着的迷你主机。" src="docs/readme/cloud.zh.light.svg" width="100%">
</picture>
</p>

- **Mac 和 Linux 都行。** x86 或 ARM，笔记本、迷你主机、云主机。每 2 核加 4 GiB 内存，能同时做一件。
- **条件贴个标签就行。** `net=corp`、`display=yes`、`gpu=a100`。公司的活只在公司那台上做，截图去有屏幕的那台。项目的活只去有这个项目的机器。
- **一台关了，新活去别的。** 一台符合的都没有，开工前就告诉你缺什么。
- **多接一台，就能多做几件。** 一件活只在一台上跑，几台小的拼不成一台大的。手机用来交代和拍板，不当算力。

## 认知卸载，不是认知转移

智能体接走了敲代码，换回来的是挑机器、盯进度、换模型、核对。担子换了个样子，还压在你这头，这叫**转移**。

Alex 做的是<b><a href="https://doi.org/10.1016/j.tics.2016.07.002">卸载</a></b>：除了拿主意，别的都放心交出去。

| 原来压在你脑子里的 | 现在 |
| --- | --- |
| 这事该在哪条对话、哪台机器上做 | **分拣。** 说一句就到。拿不准你说的是哪件，就摆按钮问你。按意思分拣要先接一个小模型 |
| 跑到哪了，额度还够不够 | **盯着。** 一个模型停在第五步，下一个从第六步接着做。等 CI 不花 token |
| 它说改好了，真的吗 | **核对。** 给项目开启检查后，你的检查命令在干净的副本里独立跑，过了才提交 |
| 上次说过的，又要讲一遍 | **记着。** 存成带版本的 Markdown，你能看、能改、能让它忘掉 |
| CSV 还是 Excel，今晚发还是明早发 | **还是你。** 它摆出选项，写明选了会怎样，你点一下 |

<p>
<picture>
  <source media="(max-width: 640px)" srcset="docs/readme/app-phone.zh.webp">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/app.zh.dark.webp">
  <img alt="Alex 的总台：左边是按项目分组的对话，中间是时间线，右边是等你决定的事和正在做的事。" src="docs/readme/app.zh.light.webp" width="100%">
</picture>
</p>

<sub>真实界面，数据是示例。右上角就是等你拿的主意。</sub>

## 一件活，怎么走完

<p>
<picture>
  <source media="(max-width: 640px) and (prefers-color-scheme: dark)" srcset="docs/readme/way-phone.zh.dark.svg">
  <source media="(max-width: 640px)" srcset="docs/readme/way-phone.zh.light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/way.zh.dark.svg">
  <img alt="动画：一件活的执行记录。21:04 交给 Mac mini。Codex 做完第五步额度用完，Claude Code 从第六步接着做。第一次检查没过，退回去改，第二次通过，提交，不花 token 地等 CI，最后给出照记录写的回执。" src="docs/readme/way.zh.light.svg" width="100%">
</picture>
</p>

换模型时的交接单、做完后的回执，都照执行记录写，不靠模型总结：做了什么、哪一步没成、还在等什么。背后的数字、门槛和限制，见[工作原理](docs/how-it-works.zh-CN.md)。

> [!NOTE]
> 自动检查要按项目开启，还要把对话的权限从默认的「完全放开」改成「自动」或「询问」。不改的话，要你点「检查并提交」才查。[怎么开](docs/how-it-works.zh-CN.md#回复了不算查过才算)

## 架构

<p>
<picture>
  <source media="(max-width: 640px) and (prefers-color-scheme: dark)" srcset="docs/readme/plan-phone.zh.dark.svg">
  <source media="(max-width: 640px)" srcset="docs/readme/plan-phone.zh.light.svg">
  <source media="(prefers-color-scheme: dark)" srcset="docs/readme/plan.zh.dark.svg">
  <img alt="架构：手机和平板是渠道，连到 Hub。Hub 是托着 Alex 标志的圆台，上面嵌着 Skill、MCP、Plugin 和 Hook。蓝色的线从 Hub 通到五台机器，每台上有一个 Node，运行 Claude Code、Codex 或 Antigravity。" src="docs/readme/plan.zh.light.svg" width="100%">
</picture>
</p>

| 部分 | 只管一件事 | 从来不做 |
| --- | --- | --- |
| **渠道** | 把话带进来，把回复和选项带出去 | 判断一句话是什么意思 |
| **Hub** | 判断和记录：分流、调度、交付、把关、知识库 | 跑智能体 |
| **Node** | 在设备上干活。主动连到 Hub，断网先记在本地 | 开端口 |
| **执行器** | Claude Code、Codex 或 Antigravity 的官方命令行，用你自己的登录 | 看到 Alex 代管的密钥 |

**IM 是渠道，不是地基。** 没有它，网页、手机和命令行照常用。目前接好的 IM 是飞书。几个渠道共一条时间线，一处定了，处处都定了。

**不锁住你。** 不自造智能体循环，不覆写官方的系统提示词。Claude Code 和 Codex 的对话，随时能用 `alex node resume` 拿回终端接着干。

## 插件

反复交代的写成 Skill，绝不许做的写成 Hook，定一次就不用再惦记。四种扩展装上时都关着，安装不等于授权。

| | 你提供 | 在哪运行 | 你批准什么 |
| --- | --- | --- | --- |
| **Skill** | `SKILL.md` 和它的文本文件 | 执行器的上下文里，脚本不会自己启动 | 启用 |
| **MCP** | 一条命令，或一个 HTTPS 地址 | 你选的设备上 | 每个工具，一个个来。工具变了，授权自动失效 |
| **Plugin** | 一个 Git 仓库，直接读 Claude Code 和 Codex 的插件格式 | 你选的设备上 | 先是每个服务，再是每个工具 |
| **Hook** | 一条只回答 `pass` 或 `deny` 的表达式 | 沙箱里，碰不到文件和网络 | 试跑通过，再启用 |

Plugin 里 Alex 只用 Skill 和 MCP 服务，其余的会列成「已跳过」，不会悄悄运行。Hook 的规则只要一行，比如这条不让执行器经 Alex 以你的名义发私信：

```python
"deny" if text == "alex_im_user_dm" else "pass"
```

完整步骤，以及 Hook 看不到什么，见[扩展 Alex](docs/extend.zh-CN.md)。

## 机制通用，内容归你

| | 通用：人人一样 | 自定义：你说了算 |
| --- | --- | --- |
| **话送到哪** | 先看你指明的，再问小模型，最后问你 | 你的项目、设备名，用哪个小模型 |
| **谁来做** | 前一个不行，顺位接手 | 哪类活用哪些模型，谁先谁后 |
| **在哪做** | 先按条件筛，再挑最闲的 | 设备标签，一台同时做几件 |
| **怎样算完** | 检查、提交，再照记录给一份回执 | 你的检查命令，做完是提交、开 PR 还是上线 |
| **能动什么** | 新对话默认完全放开；收紧以后，只有你点了才放宽 | 完全放开、自动或询问，每个工具单独授权 |
| **知道什么** | 带版本、有出处的 Markdown | 你的记忆、个人档案和全局指令 |

大多数事改设置就行，再往上是装扩展，都不用写 Go。接新的执行器或新的 IM 才要[写代码](docs/extend.zh-CN.md#3-写代码)。

## 快速开始

需要 macOS 或 Linux，装好 Go 1.27.4 和 Node.js 24（或更新）、npm、Git、Make 和 Bash，以及已经登录的 Claude Code 或 Codex。然后运行开头那四行。

**再加一台机器。** 在「设备」页点「配对设备」，把给出的命令拿到那台机器上运行。接公司电脑之前，先看公司允不允许。

> [!IMPORTANT]
> 新对话默认「完全放开」：你的账号能做什么，执行器就能做什么。想先收紧，在设置的「权限」里改成「自动」或「询问」。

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

- 只给**一个人**用，不是团队产品。要从源码构建，还没有安装包。
- 还不能在 Windows 上原生运行。
- Antigravity 能干活，但用不了 Alex 自带的工具。
- 按意思分流要先接一个小模型，本机的、Claude 或 Codex 里的都行。没接之前，按你指明的去处和最近说话的那条对话走。
- 自己写的检查命令目前只能在 macOS 上跑。

**接着看：** [每个页面怎么用](docs/guide.zh-CN.md) · [部署和更多设备](docs/deploy.md) · [备份、换电脑](docs/backup.md) · [安全](SECURITY.md) · [为什么这样设计](docs/design/philosophy-and-concepts.md) · [参与开发](CONTRIBUTING.md)

<p align="center"><sub><a href="LICENSE">Apache-2.0</a> · <a href="NOTICE">第三方声明</a></sub></p>
