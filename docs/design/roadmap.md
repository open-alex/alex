# Alex 3 工程设计索引与内核演进记录

> Alex 3.0 的当前计划见 [执行计划](execution-plan.md)。以下早期里程碑作为设计背景和回归编号保留，部署见 [部署 Alex](../deploy.md)。
> 配套文档：[philosophy-and-concepts.md](philosophy-and-concepts.md) · [lifecycle.md](lifecycle.md) · [storage-and-knowledge.md](storage-and-knowledge.md) · [runtime-and-permissions.md](runtime-and-permissions.md) · [uml-core-models.md](uml-core-models.md) · [e2e-testing.md](e2e-testing.md)

本文定义 Alex 的版本号语义、各阶段发布边界、能力矩阵、验收退出门禁（Exit Gate），以及已确定的 `P1` 取舍。原则是**从 Day 0 起支持多 Node 注册与原生双主力 CLI 对等，先把最小闭环跑通并用 E2E 固化，再渐进解锁飞书、小模型打分、外域群与 SAG2**。

---

## 发布判断

以下是各阶段的增量范围。发布时累积检查历史门禁，区分规划、离线覆盖和实际交付。编号按场景目录计算，合计 24 项。`G33`（网页预览）已删，编号不再用。构建号只标示开发阶段。

| 阶段 | 新增验收 | 仍需核实或完成 |
|---|---|---|
| 0.1 | 12 项 G01–G12。G04 检查同一节点并发会话、终态回收和续聊重建。远程文件访问同时检查 Hub 与 Node | 同一发布候选须用真实 cc、codex 复验 G03、G04、G08。旧构建的结果只作历史参考 |
| 0.2 | 7 项 G21、G23–G28。另查小模型路由、已验证私聊与网页续聊、协议回放 | 飞书真实沙箱联调单列。触发器合并状态仍在内存，需证明重启后尾随任务不丢、不重复派发 |
| 0.3 | 5 项 G22、G31、G32、G34、G35。另查 Git Undo 与登录身份 | Pi 已有协议回放与本机回环文本续聊，仍缺真实工具调用。插件只有设置里导入的受限脚本一种，旧的插件登记和网页预览没有入口用过，已删。复用 Claude Code、Codex 的插件市场还没做 |
| 0.4 | SAG2、预算、RSI 审批与重启、Litestream 配置、便携备份、迁移和协议检查 | 本地 WAL 恢复已用 Litestream 0.3.13 演练。仍需核对实际备份目标、工作台多胶囊操作和交付追踪。配置存在不能证明复制运行，SQLite 副本不含个人档案、知识 Markdown 和附件 |
| 1.0 | 用冻结候选验证 SQLite 主表与升级、Wire、Adapter 和 MCP 兼容性，完成连续 72 小时混合负载 | 未冻结。现有 `make soak-quick` 使用模拟时钟，只能用于快速回归 |

```mermaid
flowchart LR
  A[0.1 至 0.4 累计回归] --> B[补齐实机与恢复证据]
  B --> C[审查契约差异与迁移]
  C --> D[固定 RC 构建和校验和]
  D --> E[连续 72 小时混合运行]
  E --> F[核对证据后决定是否发布 1.0]
```

## 一、版本号语义与兼容性承诺

### 1.1 三位版本号语义：`MAJOR.MINOR.PATCH`（X.Y.Z）

| 位 | 名称 | 含义与递增条件 | 数据与协议策略 |
|---|---|---|---|
| **X (`MAJOR`)** | 架构与契约代际 | `0` = `v1.0.0` 前的增量演进代际；`1+` = 冻结 SQLite 主表 Schema、Hub-Node WSS 协议、Adapter ACP+ext 契约与 MCP 工具面，**仅破坏性契约变更时递增** | `1+` 跨大版本须提供显式迁移工具与兼容说明 |
| **Y (`MINOR`)** | 能力里程碑与门禁层级 | 每递增一位对应一个完整能力面交付，必须通过对应 `Gxx` 场景门禁且 `eval` 基准不回退 | **强制向后兼容的增量 SQLite 迁移**（`PRAGMA table_info` + 幂等 `ALTER TABLE`），保留 `v0.1` 已有数据 |
| **Z (`PATCH`)** | 第几次改动 | 等于到这个提交为止的提交总数。构建时由 `scripts/ldflags.sh` 和提交号一起写进程序，不用手改。后面的提交总比前面的大，升 `MINOR` 时不清零 | 支持原地替换 `./bin/alex` 二进制平滑重启 |

**里程碑映射**：

| 版本段 | 定位与门禁 | 说明 |
|---|---|---|
| `0.1.x` | 单 Owner + 多 Node 闭环骨架（`G01–G12`） | 范围包括 `cc` + `codex` 双主力、UDS `mcp-shim`、DB Mission、仿 Alex 节点与多层模型 ADE |
| `0.2.x` | **双主线体验与触达（`G21`、`G23–G28`）** | 本轮包含：`cc` token 级流式输出、总台分类器档（固定规则 + 可选的 `Jev` / 本机模型 / Claude / Codex）、`agy` Adapter、`paused_quota` 自动降级续跑、`detached_external` 接管、`Trigger` 引擎、飞书 Connector + `<external_data>` 包裹 + `im_history`/`im_search`；**`pi`（`G22`）后置至 `0.3.x`** |
| `0.3.x` | 外域群隔离、插件、跨节点转发与 `pi`（`G22`、`G31`、`G32`、`G34`、`G35`） | 收紧 Fail-Closed 与外域隔离策略，补齐开源兜底 Harness `pi` |
| `0.4.x` | SAG2 完整管道、RSI 与 Litestream | 独立演进 `sag2.db` 与巡检提案流程，不影响主会话稳定性 |
| `1.0.0` | 兼容性冻结基线 | 冻结 SQLite 主表、Wire 协议、Adapter 与 MCP 契约，通过 72h Soak Test |
| Pre-release | `-alpha.N` / `-beta.N` / `-rc.N` | `rc` 阶段禁止非修复类 Schema/API 改动，必须通过对应层级门禁 |

> 约束：设计文档中大阶段简写使用 `v0.1`、`v0.2`、`v0.3`、`v0.4`、`v1.0`，实际构建/API/CLI 统一输出三位 `MAJOR.MINOR.PATCH`，前两位手写在 `internal/version/version.go`。两条分支上的不同提交可能数出同一个 `PATCH`，所以命令和页面总把提交号写在版本后面。浅克隆数不全，构建会直接报错；直接 `go build` 的程序没有提交号，版本是 `X.Y.0`。

---

## 二、各版本目标、范围与 Exit Gate

### 2.1 `v0.1` · 单 Owner + 多 Node 最小闭环

**核心目标**：在多台机器（Hub + 同机及远程多个 `Node`）上，用 `cc` 和 `codex` 两个主力 CLI 跑通「总台规则路由 + 并发 worktree + 不可删除 DB Mission + 断线重连对账 + 零 CLI ENV Token」。

- **包含范围**：
  - **控制面与数据面（Day 0 多 Node）**：Hub（Go + SQLite WAL `synchronous=NORMAL`，断电可能丢最后约 1 秒已提交事务，个人使用可接受；对外暴露走用户自己的 Tailscale 或反向代理，不内置 TLS）+ 多 Node（同机与远程 `PairingToken` 换 `NodeCredential`、主动出站 WSS、心跳与 `NodeState`、`protocol_version` 握手不兼容即拒连并提示升级）；跨 Node 附件经 Hub 中转为 `Asset`。
  - **双主力 CLI 原生对等 Adapter**：实现 `cc`（Claude Code）和 `codex` 两个 Adapter（用两家不同协议形态验证通用抽象层，不自研 Go Loop；协议优先级 `官方 SDK / 官方服务模式 > ACP > Headless 输出流`）。
  - **总台规则路由与多 Session 调度**：`Intake ⟹ Working ⟹ Warm` 槽位轮转；会话路由按规则（显式引用 → 最近焦点会话 → 否则 `ASK_CLARIFY` 或开新会话）；Node 路由按规则（显式指定 → 目录所在 Node → 标签 → 空闲度 → `[NO_CAPABLE]`）；同 Workdir 并发写规则（Git 目录自动开 `git worktree`，非 Git 目录单写者排队）。
  - **安全基线**：每会话短路径 UDS（`/tmp/alex-<uid>/<8位hash>.sock`）+ `alex mcp-shim`、CLI `ENV` 零 Token、剥离宿主机高敏环境变量、Hub 校验 `Host/Origin`、Git 探测禁用 hooks、工具注册必须声明 Policy（单测守卫）。
  - **DB Mission**：`missions` + `mission_revisions`（追加写）+ `tasks`；不提供删除 API（仅归档或取消），前两张表挂 `BEFORE DELETE` 触发器防程序 bug；经 `mission_instruct` 单写者 + 单飞 FIFO `Mailbox`（带已处理标记，崩溃未处理下次重取）推进；连败 3 次暂停；回合结束即视为等待。
  - **历史与审批**：`alex_history_recent` / `alex_history_search` 热 FTS5 + 知识库基础 FTS（单 Owner 全部视为 private）；简单 `Approval`（`approval_id`、`expires_at`、先点先生效；`v0.1` 只有 Owner 登录）。
  - **重连对账与简化恢复**：`node_event_seq` 补传、Node 侧 `inbound_commands` 有限窗口幂等去重、Hub 落库后 ACK、`hub_stream_seq`、断连不杀进程、对不上账标 `outcome_unknown`；首次启动导出恢复密钥文件并提示保存；`alex hub restore` 全局暂停 `Trigger`、未发 `Outbox` 标 `needs_review` 等 Owner 确认后重发，未知会话标 `outcome_unknown`、Client 拉全量快照。
  - **基础可观测与基础 Web ADE**：基础 `Usage` 采集；Web ADE 基础对话界面（**受原型门禁约束：写前端业务代码前必须先产出可交互 HTML 原型并经用户确认**）。
- **明确不做**：飞书、`agy`、`pi`、`Trigger`、小模型打分、外部群、插件、SAG2 多跳、`Litestream`（`agy` 放 `v0.2`）。
- **Exit Gate**：`G01–G12` 在 `S` 层全部通过；`G03`、`G04`、`G08` 在 `L` 层对 `cc` 和 `codex` 都通过。

### 2.2 `v0.2` · 飞书触达、`agy` 与小模型调度

**核心目标**：接入 `agy`，上线飞书 IM 渠道、自动化 `Trigger` 与小模型打分路由器，补齐录制回放测试层。

- **新增范围**：
  - **补充执行器**：接入 `agy` Adapter；支持 `paused_quota` 跨订阅开新会话并携带交接摘要；支持 `cli_resume_cmd` 脱离接管态 `detached_external`。
  - **飞书 Connector**：`im_history` / `im_search` 实时调平台 API 并返回 `coverage`；`@bot` 确定性拉取被引用消息与前 N 条群聊；外部内容统一按 `<external_data nonce="..." source="..." coverage="...">` 第一层包裹并转义伪造闭合标签；撤回消息在 Web 上直接隐藏。
  - **自动化与小模型调度**：上线 `Trigger`（`once/cron/event` + `coalesce_key` 合并，支持 `new_session` / `enqueue`）；模型档位加「分类器」，在合法集合内选一个。
  - **测试补强**：新增 `R` 层（录制回放真实 CLI 协议流）。
- **Exit Gate**：保留 0.1 门禁，新增 `G21`、`G23–G28`，累计 19 项。协议回放通过，完成至少一次真实飞书沙箱联调。

### 2.3 `v0.3` · Pi 兜底、外部群隔离、生态插件与多主体

**核心目标**：安全开放外部群聊与多 `Principal` 协作，启用密级过滤与节点隔离分级，上线 Node 插件与跨节点 MCP 转发。

- **新增范围**：
  - **开源兜底执行器**（`G22`）：通过 `Provider` 配置拉起 `pi`，验证原生续聊、用量和工具调用。
  - **外部群与信任域**：`Chat` 启用 `trust_domain`（`owner | ext:<chat_id>`）；外部群禁用 `session_send` 和 `kb_write`，能力上限严格等于群 `Persona` 上限（Owner 在群内发言也不提权）。
  - **密级与隔离分级**：上线 `visibility_rank`（`0=external_safe | 1=internal | 2=private`）与 `Node.isolation`（`L0/L1`）Fail-Closed 调度。
  - **发布、生态与跨节点工具**：`/p/{id}` 独立 Origin CSP 沙箱预览（早先的接口没有入口用过，已删，要做时重做）；Node 侧插件落盘与运行；跨 Node MCP 转发；多 `Principal` 权限矩阵；回合级 Git Undo（临时索引和快照 ref）。
- **Exit Gate**：保留 0.2 门禁，新增 `G22`、`G31`、`G32`、`G34`、`G35`，累计 24 项。Pi 工具调用和插件实际执行需单独留证。

### 2.4 `v0.4` · SAG2 完整管道、RSI 与 Litestream

**核心目标**：升级完整知识检索与自进化提案闭环，增强连续备份与多胶囊前端工作台。

- **新增范围**：SAG2 完整管道（2-hop 确定性链接、Query Rewrite、`EvidenceSelector`、沉淀与遗忘机制）；周期性低 Token RSI 巡检（`Approval(rsi_proposal)`）；`Litestream` 增量 WAL 备份；多胶囊总台 ADE 与可观测看板（**先出交互式 HTML 原型并经用户确认**）。

- **Exit Gate**：累计 24 项、四家 Adapter 回放、`gates.json` 中全部 `V04_*` 检查和浏览器工作流通过。另跑 `make litestream-check`，核对初始快照和后续提交两次恢复的内容与完整性，保留结果。确认多胶囊、巡检和可观测页面的用户操作与终态。

### 2.5 `v1.0` · 兼容性冻结与长期运行认证

**核心目标**：完成 72 小时混合长稳压测（Soak Test），冻结 `1.x` 数据库迁移契约、Hub-Node Wire 协议、Adapter 与 MCP 契约。

---

### 2.6 进入 RC 前的顺序

1. [受控自举](mission-autonomy.md) 已完成两项真实研发任务与交付边界的重启接续。接下来验收执行期间断连和自动接收独立测试反馈。补齐 0.2 的持久派发。覆盖触发前、派发后未收到回执、合并后重启，结局必须可查。结果不明时保留人工核对入口。
2. 补齐 0.3 的真实工具执行与交付追踪。用同一个事项串起指令、派发、审批、回复、产物、用量和验收，对照指令 ID 查重。
3. 对照旧库与旧客户端样本检查新旧双向兼容、未知字段及错误降级。明确版本支持窗口、迁移和回退步骤，再固定候选。主表 schema 版本与产品版本独立计数。
4. 同构建双机复验。用隔离环境连续运行 72 小时，混合多节点对话、断线重连、触发器、事项、审批、限额恢复和备份。记录开始与结束、进程存活、队列积压、重复及遗漏、资源趋势和恢复校验。中断或换构建后重新计时。未授权的实机项目标为待验。

## 三、能力 × 版本总览矩阵

| 能力域 | `v0.1` | `v0.2` | `v0.3` | `v0.4` | `v1.0` |
|---|---|---|---|---|---|
| Hub 控制面（SQLite WAL `NORMAL`） | 单 Hub 骨架 | + `Trigger` 引擎 | 多 `Principal` | + `Litestream` | 契约冻结 |
| 多 `Node` 数据面 | **同机 + 远程配对 + 补传对账** | 同 `v0.1` | + `isolation` `L0/L1` + 插件 | 同左 | 协议冻结 |
| 主力与兜底 Harness | `cc` + `codex` | + `agy` + `paused_quota` | + `pi` 和 `Provider` | 同左 | 兼容性认证 |
| Selector / 调度 | 规则路由（会话 + Node） | + 分类器档（会话、停止、点名的设备与项目） | + `L1` 硬过滤 | + `EvidenceSelector` | 规则+打分稳定 |
| `Project` / `Workdir` / `worktree` | 探测（禁 hooks）+ `git worktree` 并发保护 | 同 `v0.1` | + 回合 Git Undo (`P1`) | 同左 | 稳定支持 |
| 交互渠道 (Surface) | Web ADE 基础对话（先原型） | + 飞书 IM + `@bot` + nonce 包裹 | + 外部群隔离 | + 多胶囊 ADE（先原型） | 稳定支持 |
| 历史与记忆 | `alex_history_*` + 基础 FTS | + `im_history` / `im_search` | + `visibility_rank` + 禁写 | + SAG2 完整管道 | 迁移兼容 |
| 长程 `Mission` | `missions`+`mission_revisions`+`tasks` | + `Trigger` 唤醒 | 同左 | + RSI 复盘建议 | 长稳认证 |
| 安全与生态 | 短路径 UDS shim + 零 ENV Token + `Host/Origin` | + `external_data` 第一层防护 | + `/p/{id}` + 跨 Node MCP + 插件 | 同左 | 安全基线 |

---

## 四、P1 议题结论（已拍板）

以下 4 项已完成决策，验收范围见上文：

1. **回合级 Git Undo 机制（目标 `v0.3` / `v0.4`）**：
   - **已拍板 — 轻量 snapshot `ref`**：每轮前通过临时 `GIT_INDEX_FILE` + `write-tree` + `commit-tree` 写入 `refs/alex/turns/<session_id>/<turn_no>`（绝不使用 `git stash`，全程禁用 hooks/fsmonitor）。当工作区存在外部未提交冲突时默认拒绝回滚并展示差异，仅在显式 `force=true` 时覆盖。
2. **飞书语音消息 ASR 处理链路（目标 `v0.2` / `v0.3`）**：
   - **已拍板 — 暂缓（deferred）**：本阶段不接入本地 Whisper/SenseVoice 或云端 ASR；入站飞书 `audio`/`media` 消息返回诚实占位提示 `[飞书语音消息暂未启用 ASR 转写，请发送文字]`。
3. **费用硬上限与 `usage_unknown` 回合策略（目标 `v0.2` / `v0.4`）**：
   - **已拍板（2026-12-23 改定）— 只有每日上限会停自动任务**：花到 `daily_cost_limit_usd` 时暂停后台 `Trigger` 与 `Mission` Mailbox 派发并推送 `budget.paused`，首页和自动化页写明原因并给恢复入口；恢复后再花满一个上限才会再停，第二天自动恢复。连续 `max_consecutive_usage_unknown`（默认 `3`）轮拿不到用量只提醒，不停。人工交互 Owner 回合始终放行。
4. **Web ADE 前端交互原型门禁（`v0.1`、`v0.2.1` 与 `v0.4` 均适用）**：
   - 受限于全局协作约定：**无论是基础 Web ADE 对话页面、自托管工作区改版，还是多胶囊总台与 RSI 看板，在编写任何前端业务代码前，必须先制作带真实数据密度的可交互 HTML 原型并经用户确认**。

## 2026-12-21 追加 · 0.5 托管闭环

**当时的演练版本是 `0.5.0-rc.4`，运行提交 `42eb368`。** 上文的 0.4 是冻结起点。0.5 沿用原有事项、修订、指令、触发器及节点，新增独立回执核对和升级看护。CLI 提示候选名，兼容旧调用方的数值字段保持三段，另附候选标记。实际发布与后续确认点见 [执行计划](execution-plan.md)。

```mermaid
flowchart LR
  A[一句话交代] --> B[关联项目与目标]
  B --> C[原生执行器工作]
  C --> D[独立检查]
  D -->|失败且仍可返修| C
  D -->|同一候选通过| E[集成和构建]
  E --> F[演练站切换]
  F --> G[版本与健康回读]
  G -->|失败| H[回滚并保留新库]
  G -->|回执一致且任务齐全| I[已核验完结]
  B -->|需要等条件| J[无模型轮询]
  J -->|条件满足| C
  J -->|一小时没有进展| K[等你]
  K -->|指定延长| J
  K -->|自然语言干预| C
  D -->|返修到限或需授权| K
```

- 0.1 至 0.4 的旧场景作回归底线。0.5 补全权限边界、普通对话关联目标、检查与返修、交付回读、条件等待、跨重启对账和统一进度。通过本地测试仅代表被测路径有效。
- 实际交付仅到独立演练站。真实订阅、回环替身、飞书模拟端分别记录。已确认个人画像要定期更新，保留在阶段 3。稳定发布、正式站切换、独立飞书接入、公司节点授权、旧版数据归档和长期稳定性验收各按执行计划单独验收。
- 截至本次记录，真实隔日交接、满七天的原对话追问和完整任务缓存命中率仍待核实或改善。继续冻结新增能力，直到阶段 1 的出口全部达到。正式站切换遵循最新授权。

## 2026-12-21 追加 · 进度、会话与等待记录

演练站已切到 `0.5.0-rc.6`（`84390c6`）。对话以状态分组。进度页把系统可推进的工作、需本人决定的事情、外部等待、交付记录分开。收到回复、尚未安排工作、结果不明也分别保留。原始记录不迁移到另一套表，不按来源另列状态。

| 用例 | 验收口径 |
| --- | --- |
| 原交接清单 | 保留原范围，七项逐条可回查。三次纯回复不算交付，一个未安排工作的新项目和一次未确认中断各自标明状态 |
| 等待 | 具体名称、项目和分支、下次检查或触发时间可见，依赖事项可直接打开。单次等待的历史只读，人工接管不算触发，和条件同时到达时只出一条指令 |
| 会话和结果 | 运行中看流式输出，按公开进度分段折叠工具。按状态、时间线、目录和搜索找回记录。事项本机预览和原对话支持 Markdown，旁观模式可定位原回复 |
| 连续十题 | 两轮使用同一组原话、顺序和执行器。第二轮从 rc.4 起步，10/10、零代批、零代做、一次自动返修。修正只读权限后两家纯查询均无额外改动。界面修复由外层完成，另列 |
| 阶段出口 | 最早两份决策 12 月 28 日 05:05 后可验满七天。真实次日交接、实际隔周问答和缓存命中率的不足均保留，见[执行计划](execution-plan.md)。暂未切换正式实例或 Alex |
