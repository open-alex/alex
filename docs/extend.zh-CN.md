# 扩展 Alex

[English](extend.md) · [回到首页](../README.zh-CN.md)

从一个文件都不用写，到要写 Go，分三层。从上往下找，够用就停。

| 层 | 改的是什么 | 要写什么 |
| --- | --- | --- |
| [1. 改设置](#1-改设置) | 谁来做、在哪做、怎么检查、能动什么 | 不用写，或者一行命令 |
| [2. 装东西](#2-装东西) | Alex 会做什么 | 一份 `SKILL.md`、一个服务地址、一个插件仓库，或一条表达式 |
| [3. 写代码](#3-写代码) | 有哪些执行器、接哪些 IM | 在本仓库里写 Go |

## 1. 改设置

| 想做什么 | 在哪改 |
| --- | --- |
| 定哪类活谁做、谁接手 | 模型设置里的四个档位，每档的执行器和模型按顺序排 |
| 让活去对的机器 | 设备 → 选一台 → 编辑标签，比如 `display=yes`。`alias` 标签是它的别名，说话时能直接叫 |
| 让改动先过检查 | 项目页 → 自动检查。设备上还要用 `workspace-grant.json` 登记这个目录，[规则在这](design/hosting-loop.md) |
| 定「做完」是什么意思 | 项目设置 → 做完怎么交：只提交、开 PR，或按你写的办法上线 |
| 告诉 Alex 你是谁、喜欢怎么配合 | 设置 → 个人档案、全局指令，都留历史版本 |
| 限制执行器能动什么 | 设置 → 权限：完全放开、自动、询问 |
| 到点做事 | 自动化：一次、按间隔，或 cron |
| 接上听意思的小模型 | 模型设置 → 分类器：Ollama、llama.cpp、兼容 OpenAI 的地址，或 Claude、Codex 里的模型 |

## 2. 装东西

四样都在**设置 → 技能与工具**里。装好以后都是关着的。

### Skill

把一种做事的方法写下来，就是一个 Skill。可以导入 `SKILL.md`、目录、ZIP，也可以从设备上已有的里面选。

```markdown
---
name: daily-review
description: 复盘今天交付了什么
---
先核对验收记录，再列出还没完的。
```

- 文件头只收 `name`、`description`、`license` 和 `allowed-tools`，写了别的会被拒绝；`allowed-tools` 不会带来任何授权。
- `references`、`assets`、`templates`、`scripts` 里的文本文件会一起带上。Alex 不会自己启动脚本。
- 先存成草稿，启用以后执行器才拿得到。替换时旧版留着，能退回。

### MCP 服务

把手头的配置贴进来、填表单，或者扫描一台设备上 Claude Code 和 Codex 正在用的。

```json
{ "mcpServers": { "docs": { "url": "https://example.org/mcp" } } }
```

要两边都点头，工具才调得动：

1. **设备**在自己目录的 `connectors.json` 里写上同一个服务（只有一台电脑时在 `~/.alex/nodes/local/`）。光凭网页，不能让设备启动程序。

   ```json
   { "docs": { "url": "https://example.org/mcp" } }
   ```

2. **你**看过它给的工具，逐个授权：只读，或者每次问你。

- 支持 stdio 命令和 streamable HTTP。地址要用 HTTPS，本机除外。旧的 SSE 方式不支持。
- 工具的说明或参数一变，授权就失效，等你重新看过。
- 一次调用最长 12 秒，返回文本。
- Claude Code 和 Codex 能用这些工具，Antigravity 还不能。
- Claude Code 由 Alex 启动时，不会加载你自己 Claude 设置里的 MCP 服务，要用的请导入。

### Plugin

Plugin 是一个 Git 仓库，里面打包了 Skill 和 MCP 服务。Alex 直接读已有的格式，不需要专门为它出一版：

| 文件 | 当作 |
| --- | --- |
| `.claude-plugin/marketplace.json`、`.agents/plugins/marketplace.json` | 市场，也就是插件清单 |
| `plugin.json`、`.claude-plugin/plugin.json`、`.codex-plugin/plugin.json` | 一个插件，先找到哪个算哪个 |

1. 在**插件市场**里填市场的 Git 地址，选一台设备。设备用自己的 Git 登录去拉。
2. 看预览：有哪些文件、技能、服务，哪些会跳过。
3. 安装，再启用技能、授权工具。

- **锁定。** 你看过的内容按提交和内容哈希固定。每次调用都从新拷贝的一份里跑，先比对，文件变过就不运行。
- **更新由你来。** 你点了才检查新版本。更新以后，技能和工具要重新允许。目前还不能退回旧版。
- **会跳过并写明：** agents、commands、原生 hooks、LSP 服务、输出样式、主题和 workflows。
- **会拒绝：** 需要自定义请求头，或者把环境变量的值写死在配置里的服务。

### Hook

Hook 是一条关于 `text` 的 [Starlark](https://github.com/bazelbuild/starlark) 表达式，回答 `"pass"` 或 `"deny"`。

```python
"deny" if text == "alex_im_user_dm" else "pass"
```

| 事件 | `text` 是什么 | 拦得住吗 |
| --- | --- | --- |
| `SessionStart` | 执行器的名字 | 能 |
| `PreToolUse` | 工具的名字 | 能 |
| `PostToolUse` | 工具的名字 | 不能，只记录 |
| `Stop` | 任务怎么结束的 | 不能，只记录 |

它在单独的进程里跑，最长两秒，碰不到文件、网络和模块，试运行通过才能启用。能拦的 Hook 自己出错时，按「不行」算。

> [!WARNING]
> Hook 守的是经过 Alex 的工具，而且只在你自己的对话里生效。执行器用自带工具跑的 Bash 命令和文件改动，它**看不到**。要管那些，用「权限」设置。

扫描设备时会列出 Claude Code 和 Codex 的原生命令 Hook，Alex 不会运行它们。

## 3. 写代码

### 接新的执行器

每个执行器都在同一个小接口 [`HarnessAdapter`](../internal/protocol/adapter.go) 后面：启动或续接、插话、打断、回应审批、上报事件、关闭。要加一个，在 [`internal/adapter`](../internal/adapter) 里实现它，在 `capabilities.go` 里写明它会什么，再到 `cmd/alex/cmd_hub_node.go` 里登记。目前不能靠配置添加。

适配层要薄：用使用者自己的登录去跑官方工具，做不到的如实写明。

### 接新的 IM

目前只接了飞书，代码写在 Hub 里。**还没有可以实现的渠道接口**，所以接 Slack 或 Telegram 是一件正经的工程，不是装个插件。

| 已经和飞书无关 | 还和飞书绑在一起 |
| --- | --- |
| 对话和待发消息按渠道存 | 收消息、认出谁是本人 |
| 分流、调度、检查、知识库 | 发消息、没发出去的重试 |
| 审批和选择的记录 | 卡片长什么样、干活时怎么刷新 |

第一步应该是从现有代码里抽出接口，让飞书成为第一个实现。想做的话，先开一个 issue。

### 接新的消息来源

想让别人在另一个聊天应用里发给你的消息也进「消息」页，写一个在你设备上运行的来源就行，不用改 Alex。格式、边界和能直接跑的例子见[接一个消息来源](message-sources.md)。飞书就是第一个这样接进来的。

更通用的事件和动作由 [alex-sdk](https://github.com/open-alex/alex-sdk) 约定，[alex-ext](https://github.com/open-alex/alex-ext) 里有例子。Alex 自己还没有接通用它执行动作。

### 从自己的脚本里用

`alex` 命令能管对话、事项、定时任务和审批，比如 `alex chat send --wait "……"`。`/api/v1` 下的 HTTP 接口是给页面用的，可能随时变。
