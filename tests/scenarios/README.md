# E2E 运行与验收

使用 Go、golangci-lint、Python 3、Node.js 22.13+（内置 node:sqlite）和 npm。
在仓库根运行。脚本在临时目录构建，保留原工作区的 Web 嵌入文件和在用二进制。

| 入口 | 范围 |
| --- | --- |
| `make e2e` | 静态检查、Go 竞态、S 场景和 R 回放、离线评测、本机 Chromium 全量用例 |
| `make regression-mbp` | 同上，向同平台的 MBP 传输同一份二进制、浏览器测试和 Go 工具链。在临时目录实际跑托管检查，回收报告后清理，不依赖 MBP 安装 Go |
| `make e2e-live` | 本机 E2E 加真实 CLI 订阅层 L，需已授权使用订阅，单独记录 live.log |

回归目录由命令输出。按以下顺序复核。

1. 对照 `docs/design/e2e-testing.md` 第 5 节。0.1 为 G01–G12，0.2 新增 G21、G23–G28，0.3 新增 G22、G31、G32、G34、G35，共 24 项。0.4 专项逐条核对 `V04_*`，版本归属见 `gates.json` 的 `milestones`。YAML 是场景目录，实际断言在 Go 测试中。G23–25 共用组合用例。逐项结果见 `gates.json` 和 `go-events.jsonl`。默认离线轮只允许跳过要连真实模型或执行器的用例（名字以 `TestLive` 开头，或在 `tests/ux/gates.py` 里写明）。只有一种系统做得了的用例，跳过时写 `only on darwin`，在别的系统上可以跳过，列在 `gates.json` 的 `elsewhere`；在那种系统上必须真的跑。只有单独运行成功的 L 层可以证明真实订阅链路。
2. 查 `local/flows.json` 和 `mbp/flows.json` 及各自的 `report/index.html`。完整运行不允许跳过或重试。G08 的两条强杀路径使用临时 Hub、独立 Node 加可控 Claude 标准流，或 Hub 内的 fake 节点。核对节点 journal、执行次数、回复定位和人工核对。真实 CLI 层单独断开测试 WebSocket，检查恢复引用、用量与未确认事件。
3. 查 `feishu/` 卡片序列、动图，以及 `eval.log`。离线卡片不能证明飞书客户端实际显示。G22 的 Pi 回放与本地替身、G34 的插件落盘均不能证明真实工具执行。模拟时钟压测不能替代 72 小时实跑。门禁覆盖不等于设计全部交付。

## Litestream 恢复演练

将 Litestream 0.3.13 放入临时目录，使用 Hub 生成的配置复制临时 SQLite。先从本地副本恢复初始值，继续写入后再次恢复到另一文件，逐次核对内容和 `integrity_check`。命令未找到 Litestream 时失败。普通回归只验配置。

```sh
tools=$(mktemp -d)
GOBIN="$tools" go install github.com/benbjohnson/litestream/cmd/litestream@v0.3.13
PATH="$tools:$PATH" make litestream-check
```

本测试不启用常驻任务，不连接外部存储。另为生产副本记录目标、最近成功时间与实际恢复结果。模拟时钟用例在回执中标为 `SimulatedSoak`。
