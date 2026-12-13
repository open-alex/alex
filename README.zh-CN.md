# Alex

[English](README.md) · [快速入门](docs/quickstart.md) · [构建与升级](docs/upgrade.md) · [本地打包校验](docs/package-preview.md) · [备份与换机核对](docs/backup.md)

Alex 是一个自托管的个人工作中枢。你可以在笔记本上发起对话，让配对的工作站在本地仓库执行任务，再从另一台设备回到 Hub 查看结果。Hub 保存工作记录，你决定哪些设备和工具可以参与执行。

**当前处于源码审阅阶段。** Alex 尚未选定开源许可。能查看源码并不代表已获准再分发项目。affectUI Pro 独立授权，构建或分发 Web 界面前，请先确认你对相关组件的使用权。

## 如何跨设备协作

```text
浏览器 ── HTTP(S) ──► Hub ◄── 主动连接 WS(S) ── 工作站上的 Node
                       ▲                         └─ 工作区和本地 CLI
                       └──── 主动连接 WS(S) ── 另一台设备上的 Node
                                                 └─ 工作区和本地 CLI
```

1. 简单问题可以留在对话里。需要制订计划时，将对话转为**事项（Matter）**，拆成步骤并标明依赖关系。
2. Hub 根据执行能力和可用容量选择在线 Node。每次执行尝试都对应一条**运行记录（Run）**。Node 在自己的环境里调用选定的命令行代理。
3. 回到 Hub 查看运行记录、处理待审批请求、检查结果。值得复用的结论可以写入支持检索的 Markdown 知识库 **Brain**。

Hub 和 Node 可以同机运行。跨设备时，由 Node 主动连接 Hub 并接收任务。各 Node 需要能访问对应的仓库或目录。配对不会自动同步任意文件夹，也不会迁移 CLI 登录状态。

## 从源码构建

| 用途 | 所需条件 |
| --- | --- |
| 构建内嵌 Web 资源的二进制文件 | 按仓库构建与 CI 配置准备 Go 1.27、Make、Node.js 22 和 pnpm 10 |
| 在沙箱内运行代理进程 | macOS 使用 Seatbelt（`sandbox-exec`），Linux 使用 Bubblewrap（`bwrap`）。当前沙箱封装没有 Windows 实现。 |
| 使用仓库工作树和 Brain 版本记录 | 执行相应操作的机器需要 Git |
| 运行代理 | 在 Node 上安装所选 CLI 并完成认证。已有 Claude Code、Codex、`agy` 和可配置的 ACP 驱动。内置 `mock` 可模拟执行，无需模型。 |

确认具备所需资源和授权后，在仓库根目录运行以下命令。

```sh
pnpm --dir web install --frozen-lockfile
make build
./bin/alex version
./bin/alex doctor --preflight
./bin/alex hub --help
./bin/alex pair --help
./bin/alex node --help
```

这些命令构建单个可执行文件并显示版本和帮助，不会启动服务。安装依赖可能需要联网。

Hub 默认监听 `127.0.0.1:9740`。跨设备使用时，需提供其他设备可达、受保护且支持 WebSocket 的 HTTPS 入口。在 Hub 所在机器上，`alex pair` 可签发一次性配对令牌，Node 用它换取可撤销的设备凭据。所有者访问凭据和 Node 凭据应分开保管。替换二进制文件或重启服务前，请阅读[升级指南](docs/upgrade.md)。

## 数据与权限

Alex 使用 `$ALEX_HOME`，默认为 `~/.alex`。Hub 在 `hubs/<hub-id>/` 下保存 SQLite 状态、Brain 文档、运行记录、产物和密钥库数据。Node 在 `nodes/<node-id>/hubs/<hub-ref>/` 下按 Hub 分开保存凭据、执行日志和工作区。两端目录及其备份都需要保护。

建议从只读任务开始，按需授予写权限。可写任务还可能修改获准访问的 CLI 状态和缓存。即使自托管 Hub，模型服务商、MCP 服务和消息渠道也可能收到提示词、文件片段或执行结果。外部服务可能产生费用。

信任边界和私下报告方式见[安全说明](SECURITY.md)，审阅和验证方法见[贡献指南](CONTRIBUTING.md)。
