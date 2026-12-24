# Alex 核心承重墙 UML 模型

> 状态：**设计基线 rev.3（2026-12-19，已按"去过度设计"评审精简；多 Node 纳入 v0.1）**
> 范围边界：刻画 `v0.1`（多 Node 闭环、`cc` / `codex` Adapter、并发 `worktree` 与 DB Mission）、`v0.2`（`agy`、飞书与 `external_data`、`Trigger`、分类器档）以及 `v0.3` 接口挂点（`pi`、外部群、`visibility_rank`、`Plugin`）。
> 关联文档：[philosophy-and-concepts.md](philosophy-and-concepts.md) · [lifecycle.md](lifecycle.md) · [storage-and-knowledge.md](storage-and-knowledge.md) · [runtime-and-permissions.md](runtime-and-permissions.md) · [roadmap.md](roadmap.md) · [e2e-testing.md](e2e-testing.md)

---

## UML 1 · 核心领域类图（Domain Class Diagram）

> 关键 `rev.3` 收敛落点：
> - **`HubInstance`**：SQLite WAL `synchronous=NORMAL`、`Host/Origin` 校验、恢复密钥文件，恢复时暂停 `Trigger` 与挂起未发 `Outbox`；
> - **`Chat` & `Message`**：`hub_stream_seq` 与 `node_event_seq` 双序列域；`[v0.3]` 启用 `trust_domain`（`owner | ext:<chat_id>`）；
> - **`HotHistoryAndKB`**：`v0.1` 热表采用 `alex_history_recent` / `alex_history_search`；`v0.2` 新增 `im_history` / `im_search`（返回 `coverage` 并包裹进带 `nonce` 的 `<external_data>`）；`[v0.3]` 启用整型 `visibility_rank`（`0|1|2`）与外部群禁写 `kb_write`；
> - **`Mission`（纯 DB，不提供删除 API）**：`missions` + 追加写 `mission_revisions` + `tasks`，前两张表挂 `BEFORE DELETE RAISE(ABORT)` 防程序 bug；通过 `mission_instruct` 单写者 + 单飞 FIFO `Mailbox` 推进，连续失败 3 次暂停；
> - **`MCPGateway` & `Node`**：Day 0 支持多 Node；每会话短路径 UDS（零 CLI `ENV` Token）；工具注册声明 Policy（单测守卫）；`[v0.3]` 外部群直接禁用 `session_send`；`HarnessAdapter` 先落地 `cc` 与 `codex`（`v0.1`），`agy` 放 `v0.2`，`pi` 放 `v0.3`，明确不做自研 Go Loop 与 `Code-as-Workflow`。

```mermaid
classDiagram
    direction TB

    class HubInstance {
        <<v0.1 Hub Truth>>
        +int schema_version
        +bool global_trigger_paused
        +string public_base_url
        +List~CIDR~ trusted_proxy_cidrs
        +bool recovery_key_exported
        +RestoreHoldOutbox() void
        +ValidateHostAndOrigin(req) error
    }

    class Principal {
        <<v0.1 Auth>>
        +string principal_id
        +string role_Owner_or_External
        +List~IdentityBinding~ bindings
        +List~HashedCred~ client_creds
        +List~HashedCred~ node_creds
        +RevokeAndDropConns(cred_id) error
    }

    class AgentAndPersona {
        <<v0.1 Logical / v0.3 visibility_rank & Multi>>
        +string agent_id
        +string persona_id
        +int kb_max_visibility_rank_v03
        +bool allow_kb_write
        +List~string~ allowed_tools
        +string cross_session_mode
        +EffectiveCap(principal, chat, node) EffectiveCap
    }

    class HotHistoryAndKB {
        <<v0.1 HotFTS / v0.3 visibility_rank / v0.4 SAG2>>
        +FTS5Index messages_fts
        +string doc_id
        +string path_in_knowledge_git
        +int visibility_rank_v03
        +string trust_origin
        +string status_active_superseded
        +ALEXHistoryRecent(chat_id, limit) List~Message~
        +ALEXHistorySearch(chat_id, query) List~Hit~
        +IMHistoryRealtime(chat_id, before) IMResult
        +KBSearch(query) List~Hit~
        +ForgetOrPurgeHonest(doc_id, mode) Report
    }

    class Chat {
        <<v0.1 Hub Truth / v0.3 trust_domain>>
        +string chat_id
        +string trust_domain_v03
        +bool is_owner_frontdesk
        +int64 hub_stream_seq
        +string last_focused_session_id
        +AppendMessage(binding, msg) int64
        +SyncNonWebToWeb() void
    }

    class ChannelBinding {
        <<v0.1 Web / v0.2 Feishu>>
        +string binding_id
        +string channel_kind_web_feishu_cli
        +string external_chat_id
        +bool allow_inbound_to_frontdesk
    }

    class Mailbox {
        <<v0.1 FIFO Queue>>
        +string target_id_chat_or_mission
        +string state_pending_processed
        +string coalesce_key_v02
        +Enqueue(item) error
        +TakeBatchSingleFlight() MsgBatch
        +MarkProcessed(batch_id) void
    }

    class Approval {
        <<v0.1 Governance>>
        +string approval_id
        +string kind_perm_q_gate_rsi
        +time expires_at
        +int lock_version
        +ResolveFirstClick(actor_id, ver, decision) error
        +CollapseCardsViaOutbox() error
    }

    class Mission {
        <<v0.1 DB-Only NoDelete>>
        +string mission_id
        +int64 latest_revision_no
        +string status
        +int consecutive_fail_count
        +InstructAppendRevision(patch) int64
        +Archive() void
    }

    class MissionRevision {
        <<v0.1 Append-Only>>
        +string mission_id
        +int64 revision_no
        +string content_snapshot
        +string created_by_session_id
    }

    class Task {
        <<v0.1 Orchestration>>
        +string task_id
        +string status
        +AutoEnqueueReceiptToMission() error
    }

    class Trigger {
        <<v0.2 Automation>>
        +string trigger_id
        +string source_once_cron_event
        +string timezone
        +string check_script_node_id
        +string action_new_or_enqueue
        +int consecutive_fails
        +FireIdempotent(fire_key) error
        +AutoPauseOn3Fails() void
    }

    class MCPGateway {
        <<v0.1 UDS / v0.3 L7Proxy>>
        +Map~string,Policy~ tool_policy_registry
        +EffectiveCap cap_snapshot
        +List~ToolSchema~ frozen_tools_list
        +int cross_send_max_hop
        +CheckToolPolicies() error
        +AuthorizeToolCall(sid, tool, args) error
        +SessionSendSameDomain(src, dst, msg) error
    }

    class Node {
        <<v0.1 MultiNode>>
        +string node_id
        +string state_5_fsm
        +Map~string,string~ labels
        +List~Path~ allowed_roots
        +DedupTable inbound_commands
        +ExecutionJournal journal_node_seq
        +Reconcile() error
        +OpenSessionUDSSocket(sid) Path
    }

    class HarnessAdapter {
        <<v0.1 cc_codex / v0.2 agy / v0.3 pi>>
        +string engine_cc_codex_v01_agy_v02_pi_v03
        +string transport_sdk_acp_stream
        +CapabilityFlags cap_flags
        +string auth_state_ok_or_expired
        +CircuitBreaker quota_breaker
        +Boot(uds_sock, static_cfg) SessionHandle
        +Interrupt(grace_to_kill) InterruptResult
        +ResumeEscapeCmd() string
    }

    class Session {
        <<v0.1 Live Process>>
        +string session_id
        +string owner_kind_4_types
        +string write_mode_direct_or_worktree
        +string optional_cwd
        +List~Path~ scope_roots
        +int compact_count
        +UsageMetrics usage_known_and_src
        +SteerOrQueue(msg) DeliveryMode
        +WatchdogTick(paused_on_approval_or_quota) void
    }

    HubInstance "1" --> "1..n" Principal : 鉴权主体
    HubInstance "1" --> "1..n" Node : 管理节点
    Principal "1" --> "1..n" Chat : 绑定所有权
    Principal "1" --> "0..n" Approval : Owner拍板
    AgentAndPersona "1" --> "1..n" Chat : 约束逻辑会话与群上限
    AgentAndPersona "1" --> "1..n" HotHistoryAndKB : 权限与密级约束
    AgentAndPersona "1" --> "1..n" MCPGateway : 计算EffectiveCap
    Chat "1" *-- "1..n" ChannelBinding : 私有总台多端绑定
    Chat "1" *-- "1" Mailbox : 统一输入队列
    Chat "1" ..> "1" HotHistoryAndKB : 写入热messages_fts
    Mission "1" *-- "1..n" MissionRevision : 追加不可删版本
    Mission "1" *-- "1" Mailbox : 单飞回执队列
    Mission "1" *-- "0..n" Task : 动态工作项
    Mission "1" --> "0..n" Session : 短命Reconcile回合
    Task "1" --> "0..n" Session : 派发Worker进程
    Trigger "0..n" --> "0..1" Mailbox : enqueue唤醒
    Trigger "0..n" ..> "0..n" Session : new_session隔离跑
    Approval "0..n" ..> "1" Mailbox : 阻塞暂停/解锁
    Approval "0..n" ..> "1" Session : 暂停Watchdog计时
    Mailbox "1" --> "0..n" Session : 派发与槽位调度
    MCPGateway "1" <--> "1..n" Node : WSS承载每会话UDS
    MCPGateway "1" --> "1" HotHistoryAndKB : 按需Pull检索
    MCPGateway "1" --> "0..n" Mission : mission_instruct单写者
    Node "1" *-- "1..n" HarnessAdapter : 探测本地CLI与Adapter
    HarnessAdapter "1" --> "0..n" Session : 启动与管理活进程
```

---

## UML 2 · 总台多 Node 调度与跨会话续聊时序图

> 解决的核心矛盾：
> 1. **去掉 Web/CLI 空闲时的 `1.5s` 防抖税**：仅对 IM（飞书 `[v0.2]`）连发碎片做自适应防抖；
> 2. **消灭跨 Session 失忆**：当另一端续问路由到新 `Session` 时，经 `/mcp` 调用热表 **`alex_history_recent` / `alex_history_search`**（`[v0.1]`）拉回讨论摘要，与 `[v0.4]` SAG2 解耦；
> 3. **资源选型分层**：按规则路由（显式指定 → 有目录或项目的 Node → 标签 → 空闲度）；话里点名的设备和项目由分类器听，把握低于 0.85 当没有指定。

```mermaid
sequenceDiagram
    actor Owner as Owner（Web ADE / 飞书私聊）
    participant Bind as ChannelBinding（1:n 总台）
    participant Hub as Hub Ingress & Chat（hub_stream_seq）
    participant Route as 路由层（L0 / 规则路由）
    participant Slot as SlotManager & Mailbox
    participant Node as 目标 Node（Session #2）
    participant MCP as Hub /mcp（alex_history FTS5）

    Note over Owner,Hub: 前置：10 分钟前 Owner 在 Web ADE 与 Session #1 讨论了接口方案（已落 messages_fts）

    Owner->>Bind: 在手机飞书发：「刚才电脑上讨论的接口方案定了吗？」
    Bind->>Hub: 鉴权 open_id == Owner → 写入同一默认总台 Chat（分配 hub_stream_seq）
    Hub-->>Owner: 实时单向同步到 Web ADE 总台（Web 普通消息不反推飞书）

    alt 显式引用卡片 / 具体 Session 内 / 按钮回调
        Hub->>Route: L0 0ms 直接锁定 session_id（跳过防抖与分类），被引用的内容随这句话一起下发
    else IM 裸发消息
        Hub->>Hub: 自适应防抖（Web 空闲 0ms；仅 IM 短窗合批；按钮和 /stop 立即清空缓冲）
        Hub->>Route: 分类器在“接着哪条说、停哪件、停全部、没说清是哪件、看全部进度、闲聊、新事”里选一个（材料是最近 8 条对话的标题、状态、最近一问一答；这 8 条都对不上时，按字词从最近 200 条里找出最多 4 条更早的，再问一次是不是其中一条）
        Hub->>Route: 有两台以上设备或有项目时，同时问“派到哪台、在哪个项目”（材料只有这句话）
    end

    alt 把握不够（停止低于 0.95，往在跑的对话里说低于 0.7，其他不过半），或引用的消息认不出是哪条
        Route-->>Owner: ASK_CLARIFY（按钮里点一下，这句话存着，点了才办；没说清是哪件时一律先问哪件）
    else 闲聊
        Route->>Slot: 入队最近那条以闲聊开头的对话，没有就新开一条「闲聊」
    else 命中已有 Session #1
        Route->>Slot: 入队 Session #1 Mailbox（Turn 2..N 常态 0 字节注入）
    else 新开或路由至 Session #2（例如 Session #1 所在笔记本已休眠）
        Route->>Route: 规则路由：① 有目录或项目的 Node / 点名的设备 / 标签硬过滤 → ② 空闲度与 Harness×Model
        Route->>Slot: 移槽并派发 Session #2（启动静态提示含按需查历史指引）
        Slot->>Node: 下发用户原话（不拼全量历史，保护 Cache）
        Node->>MCP: 经本地 UDS 代理调 alex_history_recent / alex_history_search("接口方案")
        MCP->>MCP: 从 DB 查 Caller 权限范围并检索热对话表
        MCP-->>Node: 返回 10 分钟前讨论的关键轮次摘要（带 trust_origin）
        Node-->>Hub: 生成准确续答（回发飞书 + 单向对齐 Web 总台）
    end
```

---

## UML 3 · 每会话 UDS `/mcp`、简化审批与 `Session` 状态机

### 3.1 Node 本地每会话短路径 UDS `/mcp` 代理与审批时序

> 核心边界：
> - **CLI `ENV` 零 Token**：仅挂载短路径 `/tmp/alex-<uid>/<8位hash>.sock`（`0600`，路径即会话身份），Hub 外部 HTTP 拒绝会话级 `/mcp` 直连；Hub 不可用时 shim 返回可重试 `hub_unavailable`；
> - **单 Session 内冻结 `tools/list`**：节点离线调用返回 `node_offline`，注册工具必须声明 Policy（单测守卫）；
> - **简化 `Approval`**：`v0.1` 仅 Owner 登录，按 `expires_at` 与先点先生效仲裁。

```mermaid
sequenceDiagram
    participant CLI as 原生 CLI（cc/codex · 无 ENV Token）
    participant UDS as Node 短路径 mcp.sock (0600 路径即身份)
    participant WSS as Node ⇄ Hub 认证 WSS 隧道
    participant Gate as Hub MCPGateway (Policy 守卫)
    participant Appr as Approval 中心 (expires_at + 互斥)
    actor Owner as Owner (ADE / 飞书卡片)

    Note over CLI,UDS: CLI 仅运行 alex mcp-shim，ENV 绝不含 ALEX_SESSION_TOKEN；tools/list 冻结

    CLI->>UDS: MCP tools/call(tool, args)
    UDS->>UDS: 按 socket 路径绑定 session_id（若 Hub 暂不可达返回 hub_unavailable）
    UDS->>WSS: 经 Node 认证 WSS 转发 ToolCall(session_id, tool, args)
    WSS->>Gate: 从 DB 查 Caller (EffectiveCap, [v0.3] trust_domain) + 核对工具 Policy

    alt 越权工具 / [v0.3] 外部群调用 kb_write 或 session_send / 超 Persona 上限
        Gate-->>UDS: 物理拒绝 403 Forbidden（记录 SystemAnomaly）
        UDS-->>CLI: 返回权限拒绝错误
    else 命中需人工拍板操作（如 tool_perm / mission_gate）
        Gate->>Appr: 创建 Approval(expires_at, lock_version)
        Gate->>UDS: 通知暂停该 Session Watchdog 墙钟计时
        Appr-->>Owner: 推送审批卡片（脱敏摘要 + 一键确认/拒绝）
        Owner->>Appr: 点击批准（携带 lock_version）
        Appr->>Appr: 校验未过期 (expires_at) + 先点先生效互斥锁
        Appr-->>Owner: 经 Outbox 收起其余端按钮
        Appr->>Gate: 放行执行并恢复 Watchdog 计时
        Gate-->>CLI: 返回脱敏后的工具执行结果
    else 正常授权只读工具（如 alex_history_search / im_history / kb_search）
        Gate-->>CLI: 返回结果（[v0.2] 外部内容包裹进随机 nonce 的 <external_data> 标签；远端离线返回 node_offline）
    end
```

### 3.2 `Session` 运行态完整状态机（诚实按 `HarnessAdapter` 分流，无自研 Go Loop）

```mermaid
stateDiagram-v2
    [*] --> booting : Hub 派发 StartSession（Node inbound_commands 去重）
    booting --> running : 短路径 mcp.sock 就绪 + Adapter 握手通过（同 Git 冲突则开 worktree）
    booting --> failed : 认证失败 / Policy 拒绝 / 无可用 Workdir

    running --> waiting_approval : 触发 Approval（暂停 Watchdog 墙钟）
    waiting_approval --> running : Owner 批准（未过期且先点生效）
    waiting_approval --> interrupted : Owner 拒绝 / 中途 Interrupt / 过期

    running --> paused_quota : 429 退避耗尽（暂停 Watchdog 墙钟 · 打入冷却）
    paused_quota --> running : 同订阅切模型（Adapter capability_flags 允许）
    paused_quota --> rolled_over : 跨订阅（[v0.2] 含 agy，[v0.3] 加入 pi 兜底）→ 摘要开干净新 Session

    running --> auth_expired : 捕获 CLI 401（瞬时移出 HardFilter）
    auth_expired --> [*] : 通知 Owner 本机重登

    running --> interrupted : Hard Interrupt（SIGINT → SIGKILL 进程组）
    interrupted --> running : Adapter 支持安全恢复并补齐中断占位
    interrupted --> rolled_over : Adapter/CLI 不支持继续或报残缺工具 → 摘要开新 Session

    running --> warm : Turn 正常完成（归还 Intake，进入 Warm TTL）
    warm --> running : 命中追问（冷高水位则优先 rolled_over）
    warm --> archived : TTL 过期 / 权限收紧强制轮转 / 压缩触顶

    running --> detached_external : [v0.2] Owner 复制 cli_resume_cmd 终端接管，Hub 不再写入
    detached_external --> warm : Owner 在网页上交还给 Alex，下一轮从同一份原生记录续聊
    running --> outcome_unknown : 断连超对账窗口 / 对不上账（严禁自动重试）

    rolled_over --> archived
    detached_external --> archived
    outcome_unknown --> archived
    failed --> archived
    archived --> [*]
```

---

## UML 4 · 多 `Node` 断连对账、双 `seq` 域与简化恢复时序图

> 解决的核心分布式问题：
> 1. **彻底拆清两个 `seq` 域**：`node_event_seq`（Node→Hub 补传与去重）vs `hub_stream_seq`（Hub→多端 Client 补帧）；
> 2. **Node 侧入站 `inbound_commands`**：Hub 重放相同指令时 Node 按 `command_id` 有限窗口幂等去重；
> 3. **简化恢复语义（`alex hub restore`）**：恢复旧快照后只做两件事——**全局暂停 `Trigger`、未发出 `Outbox` 标为 `needs_review` 等 Owner 确认后再发**；Node 上报 Hub 不认识的会话一律标 `outcome_unknown`，Client 拉取全量快照。

```mermaid
sequenceDiagram
    participant Client as 多端 ADE Client（持有 hub_stream_seq）
    participant Hub as Hub Server（alex.db SQLite WAL NORMAL）
    participant Node as 远程/本地 Node（journal.db · node_event_seq + inbound_commands）

    Note over Hub,Node: 场景 A · 多 Node 命令派发与防重复启动
    Hub->>Hub: 单事务落库 Session + Outbox(command_id="cmd_101")
    Hub->>Node: 下发 StartSession(command_id="cmd_101")
    Node->>Node: 查本地 inbound_commands("cmd_101") 不存在 → 写入并启动 CLI
    Note over Hub: 若 Hub 闪断未收到回执，重启后重发 cmd_101
    Hub->>Node: 重发 StartSession(command_id="cmd_101")
    Node->>Node: 命中 inbound_commands("cmd_101") → 直接返回已有 session_id（仅 1 个 CLI 进程）

    Note over Hub,Node: 场景 B · Node 断连期间继续执行，落库后返回 ACK
    Node->>Node: 断连不断活，事件落 journal.db(node_event_seq = 101..120)
    Node->>Hub: 重连握手(protocol_version, last_seq=100) → 进入 reconciling
    Node->>Hub: 补传 node_event_seq 101..120
    Hub->>Hub: SQLite (NORMAL) 落库事件并分配新 hub_stream_seq
    Hub-->>Node: 落库成功后返回 ACK(node_event_seq=120；Node 保留有限窗口)
    Hub-->>Client: 推送新 hub_stream_seq 增量帧

    Note over Client,Node: 场景 C · 宿主机重建，用首次导出的恢复密钥文件解密 Vault 恢复快照
    Hub->>Hub: alex hub restore → 全局暂停 Trigger；未发出 Outbox 标为 needs_review 等确认再发
    Node->>Hub: 重连并上报当前活跃会话列表
    Hub-->>Node: Hub 不认识的会话一律标 outcome_unknown（不盲目重放）
    Client->>Hub: 携带旧游标请求同步
    Hub-->>Client: 下发全量最新快照供 Client 重建本地状态
```

---

## UML 5 · 纯 DB 只改不删 `Mission`、单飞 FIFO `Mailbox` 与熔断时序图

> 核心长程设计：
> 1. **纯 DB + 不提供删除 API + 触发器防 bug**：彻底取消 `mission.md`；仅保留 `missions`、`mission_revisions`（追加写）与 `tasks` 三张表，只能归档或取消，前两表挂 `BEFORE DELETE ... RAISE(ABORT)` 防程序 bug；
> 2. **单写者 + 单飞 FIFO `Mailbox`**：修改意图经 `mission_instruct` 入队，短命 Reconcile 回合串行追加 revision；崩溃时未处理消息保留未处理标记，下次会被重新取出；
> 3. **极简熔断**：仅保留**连续失败 3 次暂停**，回合结束即视为等待。

```mermaid
sequenceDiagram
    participant Trg as Trigger[v0.2] / 子 Task / 用户 instruct
    participant Box as Hub Mailbox (单飞 FIFO + 已处理标记)
    participant DB as SQLite NORMAL (missions + mission_revisions + tasks)
    participant Rec as 短命 Reconcile Session (Node UDS)
    participant Wk as 子 Worker Session (Node 数据面)
    actor Owner as Owner (ADE / 飞书卡片)

    par 定时探测（v0.2 · 0-Token 检查）
        Trg->>Trg: 在目标 Node 跑 check_script
        alt exit 0 且 stdout 为空
            Trg->>Trg: 0 Token 静默退出
        else stdout 非空
            Trg->>Box: Enqueue(coalesce_key="pr_412", payload)
        end
    and 子任务回执 / 用户对话指令
        Wk->>Box: Task 终态或用户指令 → 入队 Mailbox（等待审批期间不消费）
    end

    DB->>Box: 检查 Mission 非 paused（连续失败 < 3）且非 waiting_approval
    Box->>Rec: 单飞取出未处理消息并注入最新 mission_revisions 快照
    Rec->>DB: 调用单写者 mission_instruct(patch) → 追加一行 mission_revisions（绝不 DELETE）

    alt 需派新子任务
        Rec->>Wk: 派发干净 Worker Session（Watchdog 守卫）
    else 需要人类拍板
        Rec->>Owner: 创建 Approval(mission_gate, expires_at) → waiting_approval（暂停 Watchdog）
    else Reconcile 意外崩溃
        Box->>Box: 本批消息仍未标已处理 → 下次调度自动重新取出
    end

    alt 连续失败达到 3 次
        DB->>DB: 自动置 Mission 为 paused 并通知 Owner
    else 回合正常结束
        Note over Rec,Box: 回合结束即视为进入等待态，无需额外终态工具调用
        Rec->>Box: 标记本批消息已处理
    end
```

---

## 附：`v0.1` 最小骨架实施锚点

审定本 `rev.3` 文档体系与全部 5 张 UML 后，后续推进严格遵守以下三条铁律：
1. **先对 `cc` 与 `codex` 做 `OD-1` 实测**：拿着 [runtime-and-permissions.md#七原生对等与-harness-adapter](runtime-and-permissions.md#七原生对等与-harness-adapter) 中的清单，用两家差异验证通用 Adapter 抽象；
2. **用 `alex-e2e` 锁定 `v0.1` 边界**：`v0.1` 起默认起双 Node 夹具，所有门禁严格对齐 [roadmap.md](roadmap.md) 的 `v0.1` 范围与 [e2e-testing.md](e2e-testing.md) 的 `G01–G12`（含 Web ADE 原型门禁）；
3. **落盘 `data-and-api-model.md`**：先建 `v0.1` 最小表集（含 `missions`/`mission_revisions` 防删触发器、`alex_history` FTS5、`inbound_commands`、并拍板 `Memory/Agent/Persona` 存储形式），再进入编码。
