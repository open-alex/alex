# 会话复用与缓存计量验收

基线 `5bfad2508a31`，保留已有 G1 改动。使用临时 SQLite、模拟节点和协议夹具。未访问运行库、私人会话或供应商。当前授权工具无匿名用量汇总读取能力，无法独立核实网页所示大数或确认其为跨轮累计。

## 数据口径

逻辑会话按 Thread 组织。每轮可以有多次运行，重试的已报告用量计入总成本。原生续接表示派发时请求使用已绑定的 session，供应商读取缓存另计。旧记录保留未知。会话详情汇总已加载运行，用量页按创建时间汇总窗口内最近至多 5,000 次运行。费用使用驱动报告或已有估价，订阅估算不代表账单。

| 协议 | 本轮处理 |
| --- | --- |
| Codex exec JSONL | 取 turn.completed.usage，输入已含读取，写入仅在明确报告时展示。按分类估价一次。原夹具不能判定续接语义。下节补充 0.174.0 官方 CLI 回放，仅按经验证的原生会话基线结算。历史记录不变。 |
| Claude | result.usage 的普通输入、读取和创建分别上报，三项合成总输入。优先使用已有非零 total_cost_usd。 |
| AGY | result.usage 的读取属于输入，思考计入输出。无写入字段则未知。 |
| ACP | 当前驱动使用 session/new。进度快照不累加，优先用 prompt 结果，缺少该用量时取末次 token 快照。上下文容量不算输入。重复 80/10 两次、最终 100/15 的夹具由原算法 160/20 变为 100/15。未证明只发增量的第三方扩展符合该口径。 |

读取率为有效样本读取之和除以有效样本输入之和。未命中输入包含写入，写入不再加到总输入上。覆盖度为有相应报告且输入为正的运行数占全部运行数。离线样本输入 100、900、4000，读取 90、0、未知，写入 5、未知、未知。总输入 5000，读取 90/1000 = 9%，未命中 910，读写覆盖分别为 2/3、1/3。分日、驱动、模型和节点沿用相同计数。旧节点无法补报缺失字段。

## 输入减量对照

原查找键取自挂载解析前的空目录，停放键却使用解析后的仓库。现由调度结果固定工作区标识，查找、停放和失效清理共用。附加校验主体、来源、面具、节点、驱动、仓库组合和读写范围。切回旧挂载时若中间已有其他运行完成，重新装配上下文。静态 L0、末尾动态 L3 和已有工具排序保持原状，保留最新目标及权限约束。

`TestFrontDeskMountedSessionCache` 以同一总台目标话题、合成回复和 mock 调度对照原冷启动函数与实际派发载荷，检查原空键无法命中。单位为 Prompt 的 UTF-8 字节，不含工具定义、附件、原生历史、系统指令及转发开销。

| 轮次 | 原逻辑重建 | 修改后 |
| --- | ---: | ---: |
| 首次冷启动 | 12 | 12 |
| 同仓续接 | 6073 | 12 |
| 同仓续接 | 12105 | 12 |
| 换仓失效 | 18137 | 18137 |
| 合计 | 36327 | 18173 |

减少 18154 字节（49.97%）。这是发送端正文对照，无法推算模型 token、真实缓存读取或同任务账单节省。首次使用新挂载键需重新建立绑定。

## 复验

```sh
go test -race -count=1 -v ./internal/engine -run 'TestFrontDeskMountedSessionCache|TestGoalRetryKeepsOriginalSource|TestStaleParkedSession|TestGoalRouteKeepsOriginalWorkspace|TestSendThreadTurnSticky'
go test -race -count=1 ./internal/driver -run 'WireGolden|TestACPRepeatedUsageSnapshots|TestCacheWire|TestParseAGYStream|TestClaudeCache|TestCodexCached'
go test -race -count=1 ./internal/node ./internal/server -run 'TestGoalRoutedReload|TestJournalPersistence|TestCacheWeightedCoverage|TestAggregateRunUsage'
(cd web && node scripts/check-frontdesk.mjs)
```

上述专项通过。验证显式零与缺失、非法读取、不同序号重复终态、重开日志回放、失效后单次冷重试、跨仓切换及未绑定 ID 拒绝。首次回归发现旧测试直接指定未登记的过期 ID，改为先登记来源隔离的绑定，保留原冷重试和私有目标不外泄断言。契约重生成哈希稳定，Go 与 Web 构建、TypeScript、Hooks、目标及总台脚本、vet、lint 通过。未进行真实浏览器或在线模型压测。

相关包竞态回归通过。engine 修正后复跑 126.862 秒，首轮 server、domain、store/sqlite、node、reactor 均通过，最后再跑来源隔离与会话专项。全量门禁仍未通过，go fix -diff 有 26 个既有文件建议，此前受拒的嵌套沙箱测试未重试。缺少受控重启后对账路径，未提交、推送、部署或修改运行数据、预算、模型。

## Codex 续接计量复核

### 官方 CLI 离线证据

本机 `codex-cli 0.174.0`。临时空 HOME、CODEX_HOME 和工作目录，环境未继承登录信息。仅为该回放配置无需认证的合成 Responses 提供方，地址为 IPv4 回环随机端口，关闭更新、分析、反馈和请求重试。无真实模型、密钥、用户日志或外部请求。执行一次 `codex exec --skip-git-repo-check --json`，随后两次独立进程以 `resume` 指定首轮返回的线程。每次仅发送 Return OK。合成端每次依序发送 response.created、output_item.added、output_item.done、response.completed，回复 OK，并在完成事件设置下表的 input_tokens、input_tokens_details.cached_tokens、output_tokens，写入和推理输出均为零。

三个进程均成功，每轮一次请求，同一 thread.started ID。实测 turn.completed.usage 的三项值均为累计值。下表顺序为输入、缓存读取、输出。

| 轮次 | 合成端返回 | CLI 原报 | Hub 重开后入账 |
| --- | --- | --- | --- |
| 新建 | 1100 / 800 / 31 | 1100 / 800 / 31 | 1100 / 800 / 31 |
| 续接一 | 230 / 100 / 7 | 1330 / 900 / 38 | 230 / 100 / 7 |
| 续接二 | 540 / 400 / 13 | 1870 / 1300 / 51 | 540 / 400 / 13 |

同一批三次成功响应，旧算法逐行相加得到输入 4300、读取 3000、未命中 1300、输出 120，默认 Codex 单价估算 0.00520 美元。修正后输入 1870、读取 1300、未命中 570、输出 51，读覆盖 3/3，加权命中 69.52%，估算 0.00226 美元。差额来自消除重复计量，没有降低这三次请求的实际推理量。数值为受控合成回放，不能代表用户真实命中率或订阅账单。

### 处理边界

- 沿用驱动发现时的版本探测，检查可执行文件身份、修改时间和大小。仅已确认版本的成功终态携带累计协议标识，随 Node Journal 持久化及重放。每次实际派发绑定原生会话的前序成功 Run，跳过无运行的系统回执。Hub 在同一事务内按原始输入、读取、写入、输出分别差分再估价。原报保留在运行记录，计量副本供运行、事项、指标和用量汇总使用。
- 前序运行必须来自同租户、同逻辑会话、同节点、同驱动、同工作区且原生 ID 一致。未确认协议、没有可比基线、计数回退或不一致时，明确标注口径未明，保守保留上报量和费用，不纳入命中率。此类记录仍可能高估用量。旧记录和旧预算设置不变，不对历史大数做推算或追溯改账。
- 会话详情区分冷启动、请求续接、失效后冷重试及累计差分，展示原报和未命中。失效重试是独立冷运行。协议累计、是否请求恢复以及缓存命中为三个不同事实。
- 另查到总台创建事项把同一请求写入 Intent 和首轮用户正文。仅当无历史且两者完全相同时省掉重复意图，保留用户正文及来源、验收标准、约束和动态目标。两条正式事项路由夹具验证只出现一次且只读限制仍在。相同合成任务正文从 3516 降至 1827 UTF-8 字节，少 1689 字节。未使用模型 tokenizer，不推断这项减量对应的真实输入、输出或成功率。

### 离线复验入口

```sh
go test -race -count=1 ./internal/driver -run 'TestCodexProtocolProbe|TestCodexCached|TestCacheWire'
go test -race -count=1 ./internal/server -run 'TestCodexCumulativeAccounting|TestCacheWeightedCoverage'
go test -race -count=1 -v ./internal/engine -run 'TestInitialIntentDedup|TestFrontDeskExplicitMatterSkipsInlineLookup|TestStaleParkedSession'
go test -race -count=1 ./internal/node -run TestJournalPersistence
(cd web && node scripts/check-frontdesk.mjs)
```

官方 CLI 验证与 Go 夹具分开。前者确认上报语义，后者经真实临时 SQLite、终态接收及 DTO 验证。三轮间重开库，重投原序号及更高序号终态，核日累计费用。覆盖基线缺失、输入或读取回退、协议及隔离键变化。

本轮上述专项及六包 race 均通过（domain、store/sqlite、engine、node、server、reactor）。加严原报 DTO、聚合及失效冷重试断言后专项再通过。Web 总台与目标脚本、Hooks、TypeScript、Vite、Go 构建、契约重生成哈希、格式、vet、lint 通过。go fix -diff 仍列出 26 个既有文件，未重试受拒的嵌套沙箱测试。全量门禁和受控升级仍未闭环，未提交、推送、部署或改账。未验证正式浏览器、在线使用和其他 CLI 版本。
