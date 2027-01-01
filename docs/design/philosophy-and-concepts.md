# Alex 设计理念与核心概念对象

> 状态：**设计基线 rev.3（2026-12-19，已按"去过度设计"评审精简；多 Node 纳入 v0.1）**
> 目标：在写第一行业务代码之前，冻结 `alex` 的设计哲学、C/S 架构边界、核心概念对象、版本分期与安全不变量，确保后续像**搭积木**一样逐层构建，不再陷入概念摇摆、过度封装与反复推翻重构。配套文档：[lifecycle.md](lifecycle.md) · [storage-and-knowledge.md](storage-and-knowledge.md) · [runtime-and-permissions.md](runtime-and-permissions.md) · [uml-core-models.md](uml-core-models.md) · [roadmap.md](roadmap.md) · [e2e-testing.md](e2e-testing.md)

---

## 一、定位与反面教训（Why Alex）

### 1.1 一句话定位

`alex` 是一个**基于 C/S 架构的自托管多节点 ADE（Agent Development Environment）与可自进化的长期个人助理系统**：
- **整体拓扑**：纯控制面 **`Hub`** + 纯数据面执行节点 **`Node`** + 多端交互客户端 **`Client`**、富交互 **`Channel`** 与外部 **`Connector / MCP`**；
- **两大北极星**：
  1. **用户尽可能少负载**：默认总台一句话操盘产品与并发调度，只在不可逆或真歧义边界打扰人类，并量化追踪人类负载；
  2. **系统尽可能 RSI（Recursive Self-Improvement）**：用诚实的 Token 效率、人类负载与结构化指纹异常数据驱动低 Token 巡检，在 `Approval` 护栏下持续演化 `Skill`、`L0 规则` 与策略；
- **作为多节点 ADE**（对标 Codex App / Orca / T3 Code 的核心体验）：支持多 `Node` 注册与多端 `Client` 实时同步，随时在任意节点上拉起零封装降级的原生执行会话，并保留本机 CLI 逃生舱；
- **作为长期个人助理**（Claw-like）：常驻 ADE 与飞书等 IM 通道，对内懂你、主动从多信息源整理沉淀并推进跨天/跨周长程任务，对外按场景“千人千面”提供受控服务。

### 1.2 必须规避的 4 个历史教训

前两代实践（Steve / Alex 2）已经用真实代价验证了以下 4 类结构性陷阱，`alex` 从第 0 天起将其作为反面基线：

1. **过度封装导致能力退化**：在 Codex / AGY / Claude Code 等原生执行器之上堆叠过厚的分诊、合成上下文与跨工具代理，反而让单任务体验不如直接使用原生 CLI。
2. **混淆“活进程”与“长程任务”**：既试图让单个 `Session` 靠来回切上下文/蹭缓存无限续命，又试图用静态前置 DAG 框死需求会动态变化的跨周任务，导致长程任务在“怎么触发、怎么维护、谁去维护”三点上同时失控。
3. **控制面与数据面耦合 + 概念爆炸**：把 `Agent` 绑死在单台机器、把 `Hub` 和 `Node` 执行路径混为一谈，且顶层领域概念过度叠成深层嵌套树，造成 $O(N^2)$ 边界 Bug 与持续 Slop 堆积。
4. **脱离真实 Case 推进研发**：在核心日常 Case 未端到端跑顺并固化前，并行铺开庞大基建和重型前端，最终陷入反复推翻与全量止血。

---

## 二、核心设计理念（8 条不可妥协的铁律）

1. **C/S 严格分层：`Hub` 是控制面（提供控制），`Node` 是数据面（提供资源，含网络可达性）**
   - **`Hub`（Control Plane）** 只负责控制、状态真源、鉴权与权限裁决、消息路由与调度、不可变资产/插件包声明与分发、可观测与多端同步，**自身不持有计算/目录执行资源、不运行任何 `Session`、不执行第三方插件进程/脚本，也不硬依赖 Hub 具备全网代理或内网直连能力**。
   - **`Node`（Data / Resource Plane）** 负责提供一切物理执行与网络出口资源（宿主机算力、`Workdir`、本地 `HarnessInstance`、活 `Session` 进程、隔离目录内的插件落盘执行，以及本节点所处网域 `net:corp/home/proxy` 的受控工具/拉包/事件访问）。
   - **共部署不等于概念合并**：在运行 `Hub` 的同一台机器上可以同时部署一个普通 `Node`（实现单机开箱即用或 24/7 轻量常驻资源），但概念、协议与安全边界上它仍是标准 `Node`，**零特殊内置旁路**。

2. **尊重“一个 Session 就是一个独立服务进程” + 单入口多 Session 并发调度**
   - 每个 `Session` 进程锚定在某个 `Node` 的 `(Node, Harness, Workdir)` 上，拥有原生、连贯的上下文与 Prompt Cache；`Hub` 重启升级不打断运行中的 `Session`，且每个原生 `Session` 始终保留**本机 CLI 恢复命令（逃生舱）**。
   - 对总台 / 飞书私聊这类单入口 `Chat`，`Hub` 通过「**接待槽位（0..1） ⟹ Working 并发队列（0..k） ⟹ Warm 热窗口（TTL）**」在逻辑层调度多根 `Session` 轮转运行——**挪动的只是 `Hub` 调度槽位归属，底层 `Node` 进程原地不动**；同时死守底线：**严禁跨 `Chat` 共用同一个 `Session`**。

3. **总台优先零前置负担 + 长程任务靠“持久化档案 + Mailbox + 极简 Trigger”**
   - **一级入口永远是默认总台**：打开即说，**严禁把选 `Project / Node / Workdir` 放成第一级前置负担**。主 `Agent` 挂载 `Hub` 控制面工具替你识上下文、代办产品操作与并发调度；`Project / Workdir / Node` 降级为二级视图/抽屉，想看或手动直开原生 `Session` 时随时进入；总台任意任务胶囊 1 次点击即可全屏接管原生 `Session`（重度编码零绕路）。
   - 跨天、跨节点、需等待外部事件的长程工作，通过**持久化 `Mission` 档案 + 统一 `Mailbox` 输入队列 + 极简 `Trigger`（含可选 0-Token 检查脚本）+ 短生命周期回合**推进，不再依赖永生进程、静态 DAG 或复杂事件状态机。

4. **统一 `Selector` 决策原语：确定性硬过滤在前，小模型只在合法集合内打分**
   - 会话归属（`SessionSelector`）与资源选型（`ResourceSelector`）收敛为**同一套 `Selector` 引擎**：`HardFilter（确定性安全/可用性硬过滤） → ShortCircuit → Scorer（分类器档） → PolicyResolver → DecisionAudit`。
   - **一句话是什么意思，只由模型结合上下文判断，代码里不许有意图词表**。代码只认明确操作：按钮、`/stop`、`/new`、引用、正开着的对话。`Scorer` 是模型档位里的第五档「分类器」，默认关闭；候选按顺序用，可以填地址和 key（Jev、本机模型、网关），也可以选 Claude、Codex 里的模型。启用[总台主会话](front-desk.md)且设备可用时，网页和域名首页把认准的续话直接交给原对话，停止规则照旧，其余没指定去向的话交总台。其他情况下分类器关闭或全部不可用时，按最近说话记录和入口范围应用固定规则。引用了却认不出是哪条时用按钮反问，不落到别处。
   - 仅按风险区分低置信策略：选 `Session` 时，可用的总台主会话接手首页没把握的话，其余走 `ASK_CLARIFY`（防错杀/防串味）；选 `Resource` 走 `BaseScoreFallback`，并带 `[NO_CAPABLE]` 哨兵拒绝矮子里拔将军。
   - **选设备分两层**。先用确定的事实：接口里选的设备和项目、给的目录（没给设备就问在线的设备谁有这个目录）、对话或事项绑定的项目、标签、哪台装了要用的执行器。再听话里的意思：「派到 mbp 去做」「用有显示器的那台」「账单服务项目里跑一下」由分类器判断，选项是现有的设备和项目，说明里带名字、别名、标签和主机名，另有一项「没有指定」。把握低于 0.85、超时或没开分类器，都当没有指定，走事实和忙闲规则，不为此反问。话太长时只给它看开头和结尾各 200 字。别名是设备的 `alias` 标签，在设备页填。
   - **先按条件筛，在线是其中一个条件，筛剩的都能派**（2026-12-23）。执行器、标签、隔离和档位照旧全部生效，换设备不放宽任何一条。只有别的条件筛完只剩离线的那台，才说它不在线。说缺什么时看的是全部设备，不是排在最前的那台：
     - 点名了设备：只用那台。
     - 点名了项目：先用托管它的那台；它不行就用也有这个项目目录的在线设备，写明没有独立检查、不会自动提交；都没有才说不在线。目录算不算同一个项目看 Hub 登记的目录或仓库标识，只有路径相同不算。例外是本人给定时任务点名了设备：到点时没有人可问，那台有同一路径就用，除非已知两台上的仓库不同。
     - 普通话进默认项目：顺序同上，再没有就派给别的在线设备，写明不在项目目录里。
     - 接着一条对话说：上一轮已经停下、对话又没有工作目录的，换到别的在线设备接着说，带上之前的内容并写明换了设备。有工作目录的留在原设备，因为没提交的改动只在那里，提示里写可以换到哪台。上一轮还在跑或结果不明的不换。
   - **问设备不能拖慢说话**。只有一台设备又没有项目时不问；已经选了设备、给了标签、话是给正在跑的那一轮时也不问。在对话里说的话已经知道去哪条对话，只为设备问这一次，只用填了地址的候选，最多等 1.5 秒，到点就照原来的地方发；连着两句都没等到，歇一分钟再问。
   - 没有合适的设备，派出去之前就说缺什么：哪些设备上没有这个目录、哪台不在线、缺哪个标签、哪个执行器没装或没登录。目录不存在是请求写错，不记作执行器故障。

5. **确定性安全边界 + 零 CLI ENV 凭据 + 运行中硬熔断 + 全链路脱敏**
   - 权限交集（`Agent 授权 ∩ Persona 天花板 ∩ NodePolicy 上限`）、`Approval`、外发审查（Outbound Guard）、CLI 零 ENV Token（每会话 UDS）、全链路脱敏与 **Watchdog** 均由代码层强制兜底；外部内容以 nonce 标签标注为数据；细节见 [runtime-and-permissions.md](runtime-and-permissions.md)。

6. **透明可治理资产与纯 DB 不可删除长程档案**
   - `Memory`、`Skill`、`Persona` 采用人类和 Agent 均可直接查看、编辑与版本化的透明文本格式（Markdown + 元数据），支持显式来源追溯、人工审阅与**记忆「忘记」**；
   - **`Mission` 彻底取消 `mission.md` 文件**：人不会手改该文件，全部状态存储在 SQLite（`missions` + 追加写的 `mission_revisions` + `tasks`），通过对话走 `mission_instruct` 单写者追加修改，不提供删除 API（只能归档或取消），前两张表挂载 `BEFORE DELETE ... RAISE(ABORT)` 触发器防程序 bug。

7. **行动导向可观测与受控 RSI 自进化 + 真实 Case 搭积木演进**
   - 以 **Token 效率（Cache 命中 + 返工浪费）**、**人类负载（`Approval` 频次 + 路由反问/纠偏率）** 和 **`SystemAnomaly` 指纹归并** 为核心观测燃料；低 Token 周期巡检自动产出带量化证据的演化提案（修订 `Skill` / 新增 `L0 规则` / 调整工具白名单），**经 `Approval` 批准后生效并跟踪指标验证**，严禁静默自提权。
   - 研发以 [roadmap.md](roadmap.md) 的阶段边界与 [e2e-testing.md](e2e-testing.md) 的真实场景门禁为验收锚点，按垂直积木逐层跑通固化，严控概念膨胀。

8. **原生能力对等与薄 Adapter 架构（不自研 Agent Loop）**
   - 主力执行器严格复用日常主力订阅 CLI：`cc`（Claude Code）、`codex`（`v0.1`），`v0.2` 补充 `agy`，`v0.3` 补充开源 `pi` 兜底引擎；**明确不自研 Go Agent Loop / 自研 Harness**，避免陷入模型 RL 对齐与底层工具链重造泥潭。
   - 各家 CLI 与引擎之间的能力差异统一由 Node 侧标准化 **`HarnessAdapter`** 吸收，传输协议优先级为 **`官方 SDK / 官方服务模式 > ACP > Headless 输出流`**；对确实无法原生对齐的高阶操控，诚实降级或由总台终止并起干净新 `Session`，并在 `OD-1` 能力矩阵中显式登记。

---

## 三、整体 C/S 架构与核心概念对象

### 3.1 C/S 部署与生态全景拓扑

```mermaid
flowchart LR
    subgraph Surfaces["交互面与外部生态"]
        CLI["多端 Client\nDesktop / Web / Mobile / CLI"]
        CHN["富交互 Channel\n飞书 Text/Card/Reaction"]
        CON["外部 Connector\nGitHub / 告警 / 邮件 / 日历"]
        EMCP["外部 MCP & Plugin 源\nagent-plugins / Claude / Codex Git 仓"]
        PUB["沙箱预览与发布\n/p/{id} CSP · 文档发布器"]
    end

    HUB["Hub（中心 Server · 纯控制面）\nSQLite WAL (NORMAL) · 规则/统一 Selector · Slot 状态机\nDB-only Mission/Task/Mailbox · Trigger(v0.2)\nAgent/Persona/Memory/Skill/Asset/Project · Plugin(v0.3)\nalex_history 热 FTS5 · Vault & 恢复密钥文件 · Outbound Guard\nObservability & RSI 引擎"]

    subgraph Nodes["Node 数据面资源池（主动出站连接 Hub · 含同机与远程多 Node）"]
        N1["Node A（如与 Hub 同机共部署）\nNodePolicy · Watchdog · 每会话 UDS MCP · cc/codex Adapter"]
        N2["Node B（v0.1 远程开发机 · net:corp）\nWorkdirs(git/svn/none) · cc/codex · worktree 并发保护"]
        N3["Node C（v0.2 带屏 GUI 节点 · display:gui）\nDisplay/Browser · agy/Vision · 触发脚本与插件运行"]
    end

    CLI <== "HTTP(Host校验) / WS (hub_stream_seq)" ==> HUB
    CHN <== "Inbound / Outbound Guard (v0.2)" ==> HUB
    CON -- "标准化 InboundEvent (v0.2)" --> HUB
    HUB <== "直连或经指定 Node 代理 (v0.3 插件)" ==> EMCP
    HUB -- "独立 Origin CSP /p/{id} (v0.3)" --> PUB
    N1 & N2 & N3 -- "主动出站长连接 WSS (node_event_seq + inbound_commands 去重)\n免内网暴露 · UDS→MCP 转发 · 不开放公网 Session HTTP /mcp" --> HUB
```

---

### 3.2 概念对象分层与关系基数速查（核心代数）

```text
# C/S 拓扑（控制面 vs 数据面严分）
Hub : Node        = 1 : n    # [v0.1 多机] Hub 纯控制面；Node 纯数据面（共部署无特权旁路）
Hub : Client      = 1 : n    # [v0.1] 多端瘦客户端实时同步（hub_stream_seq 补帧 + Presence）
Hub : Channel     = 1 : n    # [v0.2] 双向富交互 IM 通道（如飞书）
Hub : Connector   = 1 : n    # [v0.2] 外部只读/事件源插件 → 标准化 InboundEvent

# 身份
Principal(Owner | External) : IdentityBinding = 1 : n   # [v0.1 Owner; v0.3 多主体]

# 虚拟逻辑面（归属 Hub 控制面）
Agent             = identity + memory(scoped) + authorization_pool(nodes, tools, mcp, secrets)
Persona           = style + rules + skill_loadout + hard_ceiling(tools, nodes, permission, [v0.3 visibility_rank])
Skill             = reusable_procedure (agentskills.io SKILL.md + optional scripts)
Plugin            = locked_bundle(source_ref@commit_sha, fetch_via, target_nodes, vault_cfg)   # [v0.3]
Agent : Persona   = m : n    # Persona 为通用可复用资产；在 Chat / Mission 上组合生效
Persona : Skill   = m : n
Agent : Node      = m : n    # 授权关系，绝不 1:1 绑死物理节点

Project           = optional_group(name, description, tags, default_memory_scope?)
Project : Workdir = m : n    # 横向聚合多节点、多 VCS 目录（canonical_key 归组），不强迫包裹短任务

Chat              = logical_conversation(agent_id, persona_id, [v0.3 trust_domain: owner|ext:<chat_id>]) + mailbox_queue
Chat : ChannelBinding = 1 : 1  # 网页、飞书私聊、每个群各记各的；Owner 各端说的由时间线合起来显示；外部群死守 1:1
Chat : Message    = 1 : n    # 人类视角时间线；带 trust_origin(owner|external)；进入 messages_fts (alex_history_*)
Message : Asset   = m : n    # 附件与产物走 Hub 不可变 Asset；[v0.3] /p/{id} 独立 Origin 沙箱预览

Approval          = unified_human_decision(kind: tool_perm|question|mission_gate|rsi_proposal[v0.4],
                                           expires_at, first_click_wins)   # v0.1 只有 Owner 登录
Mission           = db_only_durable_state(missions + append_only mission_revisions + BEFORE DELETE防bug + tasks)
                  + single_writer(mission_instruct → Mailbox FIFO)
Mission : Task    = 1 : n    # 轻量动态工作项；Task 结束/报错自动回投父 Mission Mailbox
Trigger           = (once|cron|event) → optional check_script → (new_session | enqueue(target_id))   # [v0.2]

# 调度、检索与观测原语（归属 Hub 控制面）
Selector          = HardFilter → ShortCircuit → Scorer(分类器档, 默认关闭) → PolicyResolver → DecisionAudit
                    ├── Pass 1: SessionSelector  (明确操作 → 分类器 → 把握不够就问；关闭时固定规则)
                    ├── Pass 2: ResourceSelector (事实: 指定→有目录或项目的Node→标签→执行器→空闲→[NO_CAPABLE]; 话里点名设备和项目由分类器听)
                    └── Pass 3: EvidenceSelector ([v0.4] SAG2 知识库多跳证据精排; v0.1 先用 alex_history_* 热 FTS5)
Telemetry         = Usage(tokens, cache, rework_waste, usage_known, cost_source)
                  + HumanLoad(approvals, clarify_rate, override_rate)
                  + SystemAnomaly(fingerprint_grouped_friction)

# 物理数据面与供给（归属 Node / Provider）
Node              = host + labels(os,arch,display,net,gpu,browser,[v0.3 isolation:L0|L1]) + node_policy + journal + watchdog + inbound_commands
Node : Workdir    = 1 : n    # Workdir = path + access_mode(ro|rw) + VCSInfo(git|svn|none, canonical_key; git探测禁用hooks)
Node : HarnessInstance  = 1 : n
Provider          = api_endpoint + vault_secret_ref + models   # [v0.3] 专供开源兜底 Harness `pi`，非自研 Go Loop
(HarnessInstance | Provider) : Model = m : n

Session           = immutable_anchor(node, harness, adapter_transport: sdk|acp|headless_stream, optional_cwd, optional_worktree)
                  + scope_roots(⊆ NodePolicy.allowed_roots)
                  + uds_mcp_socket   # 零 ENV Token
                  + mutable_runtime_cfg(model, effort, permission)
                  + runtime_handles(cli_resume_cmd, subagents, watchdog_limits)
                  + turn_event_stream(turns, tool_calls, diffs, usage)
                  + owner(Chat | Task | MissionReconcile | DirectADE)   # 严格单归属 XOR

Chat : Session    = 1 : n    # 单入口支持 1:k 并发轮转（Intake 0..1 ⟹ Working 0..k ⟹ Warm TTL）；严禁 n:1 跨 Chat 共用
Task : Session    = 1 : n    # 按需拉起的干净 Worker 进程
Chat : Client     = 1 : n    # 多端实时同步同一 Chat（hub_stream_seq 补帧）
Session : Client  = 1 : n    # 多端实时同步同一 Session（含后台 Task Session）
```

---

### 3.3 概念对象详述

#### 域 A · C/S 基础设施（`Hub` 控制面与 `Node` 数据面）

##### 1. `Hub`（中心 Server · 纯控制面 Control Plane） `[v0.1]`
- **定义**：整个 C/S 架构的唯一中心控制面与逻辑真源，只提供**控制、路由、调度、持久化与同步**，不提供执行资源。
- **核心模块职责**：
  - **真源与密钥**：采用 SQLite `WAL`（详见 [storage-and-knowledge.md](storage-and-knowledge.md)）持久化逻辑面实体、DB-only `Mission` 与 `alex_history` 热 FTS5；托管加密 **Vault（`Secret`）**、首次启动导出的恢复密钥文件与全链路脱敏器；
  - **单入口分流与调度**：会话归属、停止和话里点名的设备与项目由分类器档判断，关闭时走固定规则；Node 选点走规则 + `Slot Manager`；`v0.4` 接入 `EvidenceSelector`；
  - **安全 MCP 网关与工具策略门禁**：工具注册必须声明 Policy（单测守卫）；只承接由 `Node` 经认证 WSS 转发的会话 MCP 调用，Hub 外部 HTTP 拒绝会话级 `/mcp`；维护 `Agent ∩ Persona` 与 Outbound Guard；`[v0.3]` 承担 `Plugin` 声明分发（Hub 零插件进程执行）；
  - **生态接入与发布**：承接 `Client`（`hub_stream_seq` 补帧与 `Presence`）、富交互 `Channel`（`[v0.2]` 飞书）、外部 `Connector`（`[v0.2]`）以及独立 Origin `/p/{id}`（`[v0.3]`）；
  - **可观测与 RSI 引擎**：聚合 `Usage`、`HumanLoad` 与 `SystemAnomaly`，`[v0.4]` 驱动低 Token 巡检提案。
- **硬不变量**：
  - **零数据面执行**：`Hub` 进程自身绝不运行 `Session`、插件脚本或 `stdio` MCP；
  - **暴露与恢复边界**：默认仅监听 `127.0.0.1` 并强制校验 `Host`/`Origin`；对外暴露走用户自己的 Tailscale 或反向代理（不内置 TLS）；恢复与断连策略详见 [storage-and-knowledge.md](storage-and-knowledge.md)。

##### 2. `Node`（执行节点 · 纯数据面 / 资源面 Data Plane） `[v0.1 单机 / v0.1 多机]`
- **定义**：注册到 `Hub` 的执行与资源守护进程，Day 0 即支持多节点配对接入（本地与远程开发机），提供算力、`Workdir`、`HarnessInstance`、活 `Session` 进程等资源。
- **核心属性与本地防线**：
  - `node_id`、`owner_id`、独立可吊销 `NodeCredential`、`NodeState`（`offline | connecting | reconciling | online | draining`）、握手 `protocol_version`（不兼容则拒连，设备页写明更新哪一边）；
  - 多维 `labels`（`os`、`arch`、`display:gui|headless`、`browser`、`net:corp|home|public|proxy`、`gpu`，`[v0.3]` 增加 `isolation: L0 | L1`）。`display`、`browser`（`yes`，Mac 自带的 Safari 不算）、`gpu`（`nvidia|amd|apple`）由设备每次连上时自己查，只看文件在不在，不启动程序；Owner 手写、改过或删掉的以他的为准；
  - **每会话 UDS MCP 宿主与零 CLI ENV 凭据**：为每个 `Session` 分配短路径 UDS，挂载 `alex mcp-shim` 消灭 CLI `ENV` Token；完整传输与安全边界见 [runtime-and-permissions.md](runtime-and-permissions.md)；
  - **幂等去重与原生沙箱尊重**：维护有限窗口 `node_event_seq` 与本地持久化 `inbound_commands` 去重表；不嵌套外层 OS 沙箱、不锁死 `~/.claude`/`~/.codex`，Git 探测禁用 hooks；
  - `[v0.3]` 插件物理落盘执行（`$ALEX_HOME/node/plugins/<name>@<sha>/`）、`NodePolicy` 白名单、本地 `Watchdog` 与 `ExecutionJournal`。
- **明确不管什么**：不存储长期 `Memory`、不承载 `Persona` 业务规则、不直接连接飞书等外部 `Channel`。

---

#### 域 B · 身份与 Owner 识别

##### 3. `Principal`（主体）与 `IdentityBinding`（强身份绑定）
- **定义**：代表交互中的真实人，分为唯一的 **`Owner`** 与若干 **`External`**（同事、群成员等）。
- **双层 Owner 识别模型**（严格区分鉴权与认知）：
  - **层 1 · 鉴权层（100% 确定性，零推理）**：`Node` 经一次性 `PairingToken` 换取独立 `NodeCredential`；`Client` 经 `BootstrapToken` 或多端扫码配对签发独立可撤销登录凭据（与 `Node` 凭据分治）；外部 `Channel` 仅认平台不可伪造 ID（如飞书 `open_id` / `union_id`）显式确认绑定。未强验证为 `Owner` 者一律按 `External` 处理。
  - **层 2 · 认知与聚合层（建立在强绑定之上，允许推理）**：汇聚同一 `Owner` 跨 `Node` 活跃焦点与多端 `Client` 在场状态（实现防多端刷屏与跨节点指代解析）、周期聚合 Owner 画像、提出外部人物跨渠道实体对齐提案（权限层仍独立按渠道 ID 校验）。

---

#### 域 C · 虚拟逻辑面（归属 `Hub` 控制面）

##### 4. `Agent`（虚拟助理主体）
- **定义**：逻辑连续的记忆与授权主体，存在于 `Hub`，不绑定任何物理 `Node`。
- **核心属性**：`agent_id`、`name`、`owner_id`、`Memory` 根域、授权池（`allowed_nodes`、`allowed_tools`、`allowed_mcp`、`allowed_secrets`）、默认 `Persona`。
- **硬不变量**：`Agent` 存在的唯一必要边界是**记忆与授权的硬隔离**；个人日常默认仅需 **1 个主 `Agent`** 搭配多张通用 `Persona`。

##### 5. `Persona`（通用人格面具）
- **定义**：独立可复用的角色策略包，决定 `Agent` 在不同场景下的表达风格、协作规则、预装 `Skill` 以及硬权限天花板。
- **硬不变量**：
  - **权限单调收敛**：`实际生效能力 = Agent 授权 ∩ Persona 天花板 ∩ NodePolicy 上限 ∩ Session 覆盖`；
  - **收紧边界必换 `Session`**：同 `Chat` 切换 `Persona` 或收紧可见性/工具权限时，强制轮转到干净新 `Session`，禁止复用已吃进更高密级上下文的旧进程。

##### 6. `Memory`、`Skill` 与 `Plugin`（声明式记忆、过程式技能与标准分发包）
- **双轨检索演进（`v0.1` 热历史 vs `v0.4` SAG2）**：
  - **`alex_history_*` `[v0.1]`**：`alex.db` 内的热对话索引（`messages_fts`），提供 `alex_history_recent` 与 `alex_history_search` 只读当前 ADE 对话与已消化消息；
  - **`Memory` & SAG2 `[v0.1 基础 / v0.4 完整图谱管道]`**：归属 `Agent` 的 Git 托管透明 Markdown 资产（`$ALEX_HOME/hub/knowledge/`），`v0.1` 单 Owner 全部视为 private 仅做基础 FTS5 检索；`v0.3` 启用整型 `visibility_rank`（`0/1/2`）密级过滤与外部群禁写 `kb_write`；`v0.4` 激活完整 **SAG2 引擎**（2 跳确定性链接、Query Rewrite、`EvidenceSelector`、沉淀与遗忘机制，诚实 Purge 语义见 [storage-and-knowledge.md](storage-and-knowledge.md)）。
- **`Skill`（记住“某类事怎么一步步做”）** `[v0.1 基础 / v0.4 RSI]`：严格遵循 `agentskills.io`（`SKILL.md` + 可选 `scripts/`）的透明可复用领域规程，可按需渐进加载、预装到 `Persona` 上，或由 `v0.4` RSI 闭环演化。
- **`Plugin`（兼容式打包与分发层，非新运行时）** `[v0.3]`：复用 **Agent Plugins 开放标准（`plugin.json`）** 并兼容读取 **Claude Code（`.claude-plugin/`）** 与 **Codex（`.agents/plugins/marketplace.json` / `.codex-plugin/`）** 的 Git 静态清单，仅解包便携公共交集（`skills/` + `mcp.json`）与 `dev.alex/` 扩展，跳过厂商私有 `hooks` / `agents`；`Hub` 仅锁 Commit SHA 声明，物理落盘与执行 **100% 落在 `Node`**。

##### 7. `Asset` 与 `Publish`（统一附件、产物与沙箱发布）
- **`Asset`** `[v0.1]`：`Hub` 托管的不可变内容寻址二进制对象（`asset_id`、`sha256`、`mime`、`[v0.3 visibility_rank]`），消除跨 `Node` 路径失效并承载跨 Node 附件中转。
- **`Publish`（独立 Origin 沙箱预览）** `[v0.3]`：基于 `Asset` 提供严格独立 Origin（与 Hub 管理面域名隔离）与严格 CSP 的预览页（`/p/{id}`）及外部发布器接口。

##### 8. `Project`（可选横向逻辑分组）
- **定义**：`Hub` 上的轻量逻辑分组容器，按需聚合多台 `Node`、不同 VCS（`git` / `svn` / `none`）下的一组 `Workdir`，并在 ADE 提供按项目筛选 `Session / Mission / Memory` 的视角。
- **硬不变量**：严格保持横向与可选（不强迫短 `Session` 或事务型 `Mission` 归属项目）；跨 `Node` 同仓归组仅靠 `Workdir.VCSInfo.canonical_key`，不建重型 `Repo / BareMirror` 引擎；移除项目绝不删宿主机真实文件。

##### 9. `Chat`、`ChannelBinding` 与 `Message`
- **`Chat` 与 `ChannelBinding`（`1 : n`）**：`Chat` 是逻辑对话锚点（绑定 `agent_id`、`persona_id`、统一 `Mailbox`，`[v0.3]` 增加 `trust_domain`）。`Owner` 私有入口（`[v0.1]` Web/ADE & CLI、`[v0.2]` 飞书私聊）共享默认总台 `Chat`（非 Web 端单向汇聚 Web，Web 普通对话不反推）；`[v0.3]` 外部群聊绑定 `trust_domain = ext:<chat_id>` 死守 **`1 : 1` 独立 `Chat`**，且群会话能力上限等于群 `Persona` 上限（Owner 在群内发言也不提权）。
- **`Message`**：人类视角时间线单元，携带 `trust_origin(owner | external)` 与 `reply_to`；**不持久化全量未触达的 IM 群历史**。外部 IM 原文在 `v0.2` 由 `im_history` / `im_search` 实时调用平台 API 获取（仅返回 `coverage`、`@bot` 时拉取被引用消息与前 N 条群消息，并以随机 nonce 的 `<external_data>` 标签包裹标注为数据）；消息撤回后在 Web 上直接隐藏。

##### 10. `Approval`（统一人工决策入口） `[v0.1]`
- **定义**：`Hub` 托管的一等人工介入对象，统一收口全系统确认点：`tool_perm`、`question`、`mission_gate`、`rsi_proposal`（`[v0.4]`）。
- **硬不变量**：携带 `approval_id`、`expires_at` 与先点先生效互斥锁（多端同步消隐）；`v0.1` 只有 `Owner` 能登录，不做复杂签名与静态参数哈希。

##### 11. `Mission`、`Task`、`Mailbox` 与 `Trigger`（极简长程推进模型）
- **`Mission`（纯 DB 不可删除 + 追加版本）** `[v0.1]`：跨天/跨周存活的结构化目标档案，**彻底取消 `mission.md` 文件与 `hub/missions/` 目录**，由 SQLite `missions`、`mission_revisions`（追加写）与 `tasks` 三张表承载；不提供删除 API（只能归档或取消），在 `missions` 和 `mission_revisions` 挂载 `BEFORE DELETE ... RAISE(ABORT)` 触发器防止程序 bug 误删；等待时消耗 **0 Token**。
- **`Task`** `[v0.1]`：`Mission` 下的轻量动态工作项（`task : session = 1 : n`），**不做静态 DAG 引擎**。
- **单写者与简化 `Mailbox`（单飞 FIFO）** `[v0.1]`：一切异步修改、子 `Task` 回执或人类对话指令经 **`mission_instruct`** 进入 `Mailbox`（单飞 FIFO + 已处理标记；Reconcile 崩溃时未处理消息下次会被重新取出），由短命 Reconcile 回合追加一条 revision（单写者）；**熔断只保留“连续失败 3 次暂停”，回合结束即视为等待**。
- **极简 `Trigger`** `[v0.2]`：`[once | cron | 外部 Connector 事件]` → 可选 Node 侧 0-Token 检查脚本 → `new_session` 或 `enqueue(target_id)`；保持不重入、连败 3 次暂停、仅 Owner 可建与 ADE 全局一键暂停开关。外部事件还没有接入，2026-12-23 起界面、接口和命令行都不再提供；`enqueue` 现在只接着这个任务自己上次的对话。

##### 12. `Telemetry` 与 `RSI`（行动导向可观测与自进化闭环）
- **定义**：将可观测性从“展示图表”升级为同时服务于**用户减负**与**系统自进化（RSI）**的一等数据底座：
  - **`Usage`（效率与诚实计量）**：记录 Token、Cache 命中率、无效/返工浪费占比，严格标注 `usage_known` 与 `cost_source(reported | estimated | unknown)`；
  - **`HumanLoad`（人类负载）**：追踪 `Approval` 频次与重复类型、`SessionSelector` 歧义反问与人工改派率、通知忽略率；
  - **`SystemAnomaly`（指纹异常）**：将 `mcp_denied`、`selector_misroute`、`harness_tripped`、`watchdog_kill`、`worktree_error`、`outcome_unknown`、`agent_reported` 脱敏按 `fingerprint` 归并计数。
- **RSI 安全红线**：低频周期巡检只读聚合指标（低 Token），仅当某类摩擦达到显著阈值时产出带量化证据的 `rsi_proposal` 走 `Approval`；**严禁静默自提权，落地后继续跟踪同一指标验证改善效果**。

---

#### 域 D · 数据面执行、模型供给与接入生态

##### 13. `Workdir`（节点受管工作目录）
- 归属具体 `Node`（位于 `NodePolicy` 白名单内），含 `path`、`access_mode(ro|rw)` 与 `Node` 自动探测的 **`VCSInfo`**（`kind: git|svn|none`、`canonical_key`、`capabilities: [status, diff, worktree]`）。`Worktree` 仅在 `git` 且显式启用隔离时作为单 `Session` 执行期细节派生。

##### 14. `Harness`、`Provider` 与 `Model`
- **`HarnessSpec` / `HarnessInstance`（原生对等 + Adapter）**：`v0.1` 聚焦 **`cc`（Claude Code）与 `codex`** 两个主力 CLI（以双实现验证通用抽象），`v0.2` 补充 **`agy`**，`v0.3` 补充开源 **`pi`** 兜底；Node 侧按传输优先级 **`官方 SDK / 官方服务模式 > ACP > Headless 输出流`** 包装为标准化 `HarnessAdapter`（内部 Node↔Adapter 线协议优先 ACP+ext）。**明确不自研 Go Loop**。
- **`Provider`** `[v0.3]`：`Hub` 管理的直连 LLM API 供给配置（端点、Vault 密钥引用、可用模型），仅用于驱动 Node 上的开源兜底 Harness `pi`。
- **`Model`**：客观能力（`context_window`、`modalities`、`effort_levels`）与经济/配额属性（`pricing`、`quota_pool`、`rate_limit_state`）。

##### 15. `Session`（活服务进程）
- **锚点、目录与并发 `worktree`**：不可变进程锚点 `(node_id, harness_instance_id, optional_cwd, optional_worktree)` + 可扩展目录范围 `scope_roots ⊆ NodePolicy.allowed_roots`；同一 Git `Workdir` 上出现第二个可写 `Session` 时自动开 `git worktree` 隔离（非 Git 目录单写者排队），具体规则见 [runtime-and-permissions.md](runtime-and-permissions.md)。
- **零 ENV 凭据、每会话 UDS 与跨会话协同**：CLI `ENV` 绝不注入凭据，改由 Node 宿主每会话短路径 UDS（`0600`）经认证 WSS 转发至 Hub `/mcp`；同域跨会话可使用 `session_list` / `session_read` / `session_send`；`[v0.3]` 外部群会话直接禁用 `session_send` 和 `kb_write`（权限与 UDS 边界详见 [runtime-and-permissions.md](runtime-and-permissions.md)）。
- **可变运行参数**：`(model, effort, permission)`（受权限交集与 Harness 能力约束）。
- **运行中纠偏与打断契约（4 入口 × 3 语义）**：
  - **入口分级**：具体 `Session` 内、`Mission` 内及卡片引用回复走 L0 `0ms` 直达；总台里说的停，由分类器判断停哪件，把握低于 0.95 就用按钮反问；没试过或试出过误停的候选，不让它判断停止；
  - **按 Adapter 能力诚实分流**：`Queue Next Turn`（全 Adapter 支持）、`Mid-Turn Steer`（按各家实测能力决定：支持则原生注入，不支持就先存着，这一轮做完再作为下一轮发出，见 [runtime-and-permissions.md](runtime-and-permissions.md)）、`Hard Interrupt`（强杀进程组 + 合成占位 + 诚实结算 `Usage`）。
- **上下文压缩（Compact）与换新（Rollover）边界**：
  - **尊重原生压缩自治**：`cc` / `codex` 什么时候压缩由它们自己定，Alex 不触发也不拦。设备认出压缩通知后上报 `context.compacted`，那条对话里发生的位置写一行「前面的内容已压缩」，飞书卡片里不写；首页的总台只写总台自己的压缩，别的对话压缩了不在那里说；会话压缩过几次就是这样的行数。`agy` 和 `pi` 没有这个通知。
  - **压缩后的下一句**（`internal/hub/context_delta.go`、`handoff.go` 的 `inHisWords`）：摘要可能漏掉东西，所以平时说过一次就不再重发的内容都当作没发过，重带一次：目标的账本、个人档案和记忆，以及本人在这个对话里的原话（最初的要求和最近 40 句，撤回的和别人说的不带）。这一轮做完就不再带，直到下一次压缩。
  - **能续就续**：压缩过几次、隔了多久、占用多高，都不是换会话的理由，执行器自己压缩以后接得下去，而换会话会丢细节。
  - **何时换新 Session**：换了设备、执行器、模型或思考强度、目录；换了权限而原会话里改不了；全局指令、角色或技能和上一轮不同（从网页、域名还是飞书私聊说的不算不同）；本人删掉了记忆或个人档案里的内容，或明说要另起；上一轮还不能确定已经停下；原会话连着两次打不开。对话里写明原因，前面的内容用交接单带过去。因为本人删过记忆或档案而换的，丢下的只是旧会话，它可能还记得删掉的那条；在这条对话里说过、做过的照样带，并写明删过东西、对不上的旧说法不再沿用。本人选了重新开始，或者这一轮不能用个人档案，才什么都不带。
- **限流、额度与登录过期治理**：
  - 短时 429 在 `Node` 侧有界指数退避（最多 3 次 / ≤ 60s，可随时 `Interrupt`）；额度耗尽标 `paused_quota` + 熔断冷却，支持切模型或 `[v0.2]` 跨订阅摘要开新 `Session`；CLI 认证失效标 `auth_expired` 瞬时移出 `HardFilter`。
  - **自动换执行器**（`internal/hub/takeover.go`）：额度用完、限流、登录失效、模型服务出错、用不了所选的模型，都换档位里的下一个。执行器连不上模型时自己会一直重连，从不报错，所以由 `internal/hub/model_silent.go` 计时：90 秒没有回应，又确实有人能接手，就停下这一轮换过去；没有人能接手就让它接着重连，在对话里说一次原因和能怎么办。设备睡着、不在线的时间不算。本人点名的执行器登录失效、连不上、出错或用不了所选的模型时也换，接手的从默认档位里找，写明怎么用回原来的；它只是限流或额度用完时不换，等额度恢复。接手的用原来那条消息，不再存第二条，附件和已经做过的步骤一起带过去，只换一次，对话里写明换了谁、为什么。下面这些情况不换，停下来写明原因：不是本人的对话；停下的那一刻还有一步没有结果，又不是查看类的工具；派过助手；做过的步骤多到交接单写不下；已经动过手而能接手的不在同一台设备；本人选的是「询问」而接手的没法停下来问。
- **运行时句柄与硬不变量**：保留本机 `cli_resume_cmd`（`[v0.2]` 支持终端接管切 `detached_external`）、嵌套 `Subagent Cancel`、`Watchdog` 熔断及 `outcome_unknown`；严格单归属 XOR。

##### 16. `Channel`、`Client`、`Connector` 与 `MCP`
- **`Channel / ChannelAccount`** `[v0.2]`：双向 IM 传输域（如飞书），统一富交互原语并强制经 Outbound Guard 出站。
- **`Client`** `[v0.1]`：多端瘦终端，支持 `hub_stream_seq` 补帧、Presence、接管原生 `Session`。
- **`Connector`** `[v0.2]`：外部只读/事件源契约，转为标准化 `InboundEvent`。
- **`MCP Gateway`** `[v0.1]`：注册工具必须声明 Policy（由单测守卫保障），每个 `Session` 内 `/mcp tools/list` 冻结保持稳定，Node 离线调用返回 `node_offline`；向上跨节点转发 MCP 服务于 `v0.3`。

---

## 四、防膨胀红线（明确不做）

经过与 Steve / Alex 2 及多轮设计评审逐项对照，以下 8 类高熵能力明确**不纳入 `alex` 内核**：

1. **不做自研 Agent Loop（不自造 Go Loop）**：不重造模型工具循环或做与原厂 RL 对齐对抗的厚封装；主力能力依靠 `cc`/`codex`（`v0.1`）与 `agy`（`v0.2`）原生 Adapter，兜底用开源 `pi`（`v0.3`）。
2. **不做跨会话代码编排（不做 `Code-as-Workflow` / `ChildSession`）**：单任务内的多子代理编排直接依赖各家原生 CLI 自带的 Subagent 能力，跨步骤长程协调走 `Mission + Task`，不另建代码编排子会话网关，等真实需求出现再议。「没完成的都做掉」会跨对话排队，它只有一个队列，没有依赖图（见 [hosting-loop.md](hosting-loop.md) 第三节）。
3. **不做活进程跨机/跨 Harness 热搬家（Mid-flight Handoff + Workspace Bundle）**：额度耗尽或节点异常时，直接把进展落回 `Mission` 并切干净的新 `Session` 续跑。
4. **不做深层强制嵌套树与重型 Git 镜像引擎**：不堆 `Space → Project → Goal → Matter → Step`；不做内置 Merge Queue、BareMirror、Repo 自动画像与知识图谱大盘。
5. **不做静态 DAG 流程引擎或内嵌 JS 工作流运行时**：全部由 `Skill + Mission/Task/Trigger + Reconciler` 承接。
6. **不做多租户商业化 SaaS 架构**：坚持个人/极小信任圈 `Owner / External + Persona` 交集边界，不做复杂组织权限树与商业计费系统。
7. **初期不做原生 Swift 客户端**：先用响应式 Web + PWA + 飞书富交互卡片打穿真实闭环，且包括 `v0.1` 基础对话在内的一切前端页面严守“先交互原型确认，再写业务代码”。
8. **不做内核内置 WireGuard/VPN 自组网，也不做重型应用商店或私有 Hook 翻译器**：L3 组网交由外部可选的 Tailscale/WireGuard 在基础设施层叠加，严禁把 L3 共享路由塞进内核击穿 L7 权限隔离或污染宿主机路由表；插件层只做兼容开放清单的锁版本薄分发，不建评分商店后端、不翻译各家私有 Hook。

---

## 五、待调研与待拍板清单（Open Decisions）

| ID | 议题 | 状态 / 结论 | 收口方式 |
|---|---|---|---|
| **OD-1** | **原生对等与 Adapter 能力矩阵（`cc` / `codex` `[v0.1]`，`agy` `[v0.2]`、`pi` `[v0.3]`）** | **框架已定，待实测填表**：Adapter 优先级 `SDK/Service > ACP > Headless stream`；单元格限 `原生` / `Adapter 模拟（写明方式）` / `终止并开新会话` / `不支持`，新增订阅条款合规核实 | 见 [runtime-and-permissions.md#七原生对等与-harness-adapter](runtime-and-permissions.md#七原生对等与-harness-adapter) |
| **OD-2** | **Project/Workdir 入口层级与直开原生 `Session` 上下文** | **已结案**：一级入口永远是默认总台（严禁强迫先选目录）；`Project/Workdir` 降为二级视图/抽屉；总台胶囊一键全屏接管原生 `Session`，仅二级手动直开默认零额外记忆注入 | 已写入 [runtime-and-permissions.md](runtime-and-permissions.md) |
| **OD-3** | **多端默认总台 `Chat` 归属与同步流向** | **已结案，做法改过（2026-12-25）**：Owner 各私有端各自记录、一起显示。网页、域名、飞书私聊各有自己的 `Chat`，三处说的话由 `GET /api/v1/timeline` 按时间合成一条线；不指明时接他最后说过话的那条对话，从哪说都一样；槽位按设备算，各端共用。Web 普通对话绝不反推各端（异步 `Approval`/`Trigger` 通知独立按配置推）；外部群死守 `1 : 1`，不进时间线 | 已写入 [runtime-and-permissions.md](runtime-and-permissions.md) |
| **OD-4** | **单 `Session` 目录范围** | **已结案**：不锁死单 `Workdir`，采用 `cwd(可选) + scope_roots ⊆ NodePolicy.allowed_roots` 原生支持跨目录；`git worktree` 仅作用于主仓库 | 已写入 [runtime-and-permissions.md](runtime-and-permissions.md) |
| **OD-5** | **真实日常 Cases 基线与 `L` 层实测标定** | **已填入（2026-12-20）**：从 Owner 的历史对话整理出 27 条真实用例（T 托管、D 日常、P 身份、E 入口），定义在实验室 Wiki 的需求基线方案页，执行顺序见 [execution-plan.md](execution-plan.md)。演练实例上的首次记分为通过 4、部分 3、失败 7、未跑 13 | 用例只输入 Owner 原话，由 `~/.alex-staging/cases/` 的运行器驱动，结果记入记分牌 |
