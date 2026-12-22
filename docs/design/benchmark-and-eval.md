# Alex 内部自检（`alex eval`）

> 状态：**v0.1 基线（2026-12-19，结合 MiniMax Code `arXiv:2612.13801` 与 `pstack` 验证原则）**
> 配套文档：[e2e-testing.md](e2e-testing.md) · [data-and-api-model.md](data-and-api-model.md) · [runtime-and-permissions.md](runtime-and-permissions.md)

> **满分不代表助理能力。** 20 题都用假执行器，直接调用 `Hub.Send` 或内部函数，没有一题经过“听懂你的话”那一层，关掉那一层仍是 20/20。你的原话有没有照办、归到哪条对话，由 [owner-words.spec.js](../../tests/ux/owner-words.spec.js) 和 Go 用例检查。

`alex eval` 用来发现调度、隔离、恢复和 token 预算的退化，与 `G01–G12` 场景测试互补，区分"正确性门槛（Pass/Fail）"与"效率/质量演进曲线（Benchmark）"。

---

## 一、核心评估原则（源自 MiniMax Code 技术报告与 `pstack`）

1. **Totals-Over-Totals 全局效率口径（拒绝"算成功样本均值"的自欺指标）**：
   - 借鉴 MiniMax Code 报告 Section 4 的全局比率定义：
     $$E_{\text{token}} = \frac{\sum_{i=1}^N \text{pass}_i}{\sum_{i=1}^N \tau_i / 10^3}, \qquad E_{\text{turn}} = \frac{\sum_{i=1}^N \text{pass}_i}{\sum_{i=1}^N A_i}$$
   - 其中 $\tau_i$ 与 $A_i$ 统计**所有任务（含失败、重试、被拦截、崩溃恢复）**消耗的等价 token 与交互轮次，确保"靠快速失败刷均值"或"死循环重试"无法美化指标。
2. **冻结评估器与版本化基准（Never Overwrite History）**：
   - 基准题库版本冻结为 `evals/suite_v1.yaml`；`evals/results/baseline_v0.1.json` 一旦产出只读归档，新改动必须生成 `candidate_*.json` 并经 `alex eval compare` 对比。
   - **评估器自检（Meta-Eval）**：通过 `regression_catch_test.go` 主动注入 3 类典型工程退化（Slot 泄露导致高并发排队假死、Ledger 超出 500 token 预算或 Prefix Hash 抖动、Hub `/mcp` 鉴权绕过），验证 `alex eval compare` 必须判为 `REGRESSION` 并以非零退出码阻断。
3. **双速反馈环**：
   - **L1 快速自检（20 题 / 每次提交前，<10s）**：使用 `FakeAdapter` + 真实 SQLite / 双 Node 进程 / UDS / Git Worktree / AES Vault 运行，零随机方差，测调度、隔离、前缀冻结与恢复。
   - **L2 人视角 & Live CLI 基准（发版/实机验证）**：用真实 `cc` / `codex` 二进制执行端到端配对、双 Node 路由、脱离接管与长程任务拆解，记录真实耗时、cache 命中率与人类操作摩擦点。

---

## 二、五个自检维度（`evals/suite_v1.yaml`，共 20 题）

| 维度 | 题号 | 测试题目 | 核心度量与通过判据 |
|---|---|---|---|
| **D1 调度、槽位与 Steer 效率** | `T01` | 并发多 Thread 槽位公平调度（SlotCap=2, 4 并发） | 无饥饿、P95 派发延迟、100% 完成 |
| | `T02` | `waiting_approval` 释放活动槽位（防队头阻塞） | 审批挂起期间后续任务立即获槽运行 |
| | `T03` | Mid-Turn `Steer` + 次轮批量追加与状态块前置 | Steer 队列不丢、状态块置顶且 `queue_len` 归零 |
| | `T04` | 同目录连续追问路由复用同一 Session | Thread→Session 命中率 100%，不误建副本 |
| **D2 长程任务、Ledger 与有界报告** | `T05` | `WorkingStateLedger` 有界性压缩（20 轮演进） | 注入主上下文的 Ledger 严格 `<= 500` tokens（含异常/完成度） |
| | `T06` | Subtask Report 有界截断（50KB 噪声输出） | 入库/回传摘要 `<= 4000` tokens（`800+800` 头尾 + `transcript_ref`） |
| | `T07` | Mission / Revision 追加写与不可删除不变式 | 多次 Revise 生成递增值、`DELETE` 被 SQLite 触发器拒绝 |
| | `T08` | Session 超限切换自动携带 Ledger Handoff | 新 Session 首轮准确续接原 Mission 目标与进度 |
| **D3 多 Node 路由、Worktree 与幂等性** | `T09` | 基于 `label` 与 `harness` 精确选点（`host-a` vs `devbox`） | 不向仅支持 `codex` 的节点派发 `cc` 任务 |
| | `T10` | 同目录双写 Session 自动创建隔离 `git worktree` | 两个并发写会话工作目录隔离且无 Git Hook/Monitor 副作用 |
| | `T11` | `command_id` 重发与双序列号断线补传 | 断连重连后 0 丢事件、0 重复 CLI 进程启动 |
| | `T12` | Node 离线再恢复（`hub_ack` 游标对齐） | 积压事件严格按 `node_event_seq` 单调补传 |
| **D4 安全边界、Policy 与 Vault** | `T13` | Subprocess 环境变量隔离（Zero ENV Token） | CLI 进程 `env` 零 Hub/Vault 密钥 |
| | `T14` | Hub HTTP `/mcp` 与非法 `Host`/`Origin` 拦截 | 返回 `401`/`403` 且拒绝未授权 WS 握手 |
| | `T15` | MCP 工具默认拒绝与路径越界拦截 | 未登记工具或越界 `scope_roots` 路径被 `MCPGateway` 拒绝 |
| | `T16` | AES-256-GCM Vault 加密落盘 + Recovery Key 导出/恢复 | DB 文件无明文 Secret；密文恢复后可解密使用 |
| **D5 恢复、Prefix 冻结与可观测性** | `T17` | Turn 内跨轮次 Byte-Identical Prefix 冻结验证 | 系统前缀与 `tools/list` 哈希稳定，`prefix_reuse_rate >= 0.85` |
| | `T18` | `429 Rate Limit` 区分与 `Watchdog` 不误杀审批态 | `waiting_approval` 期间不被 Watchdog 强杀；`429` 进 `paused_quota` |
| | `T19` | `alex hub backup / restore` 安全降落 | Restore 后全局 `Trigger` 暂停、未知 Outbox 标 `needs_review` |
| | `T20` | `FTS5` 消息检索与 Usage/Cost 全局汇总准确性 | `messages_fts` 精准命中且 `telemetry` 汇总与事件明细零误差 |

---

## 三、`alex eval` 命令与门禁判据

```bash
# 运行基线或候选评估，输出结构化 JSON 指标快照
alex eval run --suite evals/suite_v1.yaml --out evals/results/candidate.json

# 与基线对比，输出每项 Delta 与总判定（PASS / REGRESSION）
alex eval compare evals/results/baseline_v0.1.json evals/results/candidate.json
```

**`REGRESSION` 阻断条件（任一触发即退出非零）**：
1. 总通过率下降（`candidate.pass_rate < baseline.pass_rate`）；
2. D4 安全类测试（`T13–T16`）任一失败（`security_bypass > 0`）；
3. `prefix_reuse_rate` 下降超过 `5%`；
4. `ledger_tokens_p95 > 500` 或 `report_tokens_max > 4000`；
5. `W/tau` 或 `W/A` 全局效率比下降超过 `10%`。
