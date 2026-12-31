# Alex 文件系统管理、存储容灾与 SAG2 知识库设计

> 状态：**设计基线 rev.3（2026-12-19，已按"去过度设计"评审精简；多 Node 纳入 v0.1）**
> 关联文档：[philosophy-and-concepts.md](philosophy-and-concepts.md) · [lifecycle.md](lifecycle.md) · [runtime-and-permissions.md](runtime-and-permissions.md) · [uml-core-models.md](uml-core-models.md) · [roadmap.md](roadmap.md) · [e2e-testing.md](e2e-testing.md)

---

## 一、存储引擎选型与容灾基线

### 1.1 为什么默认选 SQLite WAL（及边界说明）

对照 Alex 的定位（个人 / 极小信任圈自托管多节点 ADE，3–10 台 `Node`、5–20 个并发 `Session`）：
- **性能余量充足**：业务状态写 < 10 tx/s，20 并发流式会话按 100ms 合帧批写约 100–300 tx/s；SQLite WAL（`alex.db` 与 `sag2.db` 统一使用 **`synchronous=NORMAL`**，代价是宿主机极端突然断电时可能丢失最后约 1 秒已提交事务，个人使用场景可接受）在 SSD 上可稳定承载数千事务/s，多读者完全无锁并发。
- **控制面横向扩展不是 DB 瓶颈**：真正需要横向扩展的是算力数据面 `Node`；Hub 本身持有本地文件树、WS 连接映射、防抖槽位和飞书长连接，单靠换 PostgreSQL 并不能实现 Hub 多活，反而会毁掉 `alex up` 零外部依赖开箱体验。
- **保留未来演进退路**：运行态关系数据仅通过清晰的窄 `Store` 接口与干净标准 SQL 访问（不引入重型 ORM）；若未来需对接外部 RDS PostgreSQL，只需补 `internal/store/postgres` 实现，控制面业务逻辑与本地派生 `cache/sag2.db` 零改动。

### 1.2 SQLite 性能硬红线（防止 `SQLITE_BUSY` 与主库膨胀）

1. **读写连接池严格分离与统一 WAL 参数**：写连接池固定 `MaxOpenConns(1)`（串行写入，彻底消除多线程锁竞争），读连接池 `MaxOpenConns(4..8)`，统一配置 `journal_mode=WAL`、`synchronous=NORMAL`、`busy_timeout=5000`、`foreign_keys=ON`；Hub 仅在事务落库后向 `Node` 返回 ACK。
2. **禁止在事务中执行慢 I/O**：绝不在 SQLite 写事务内调用网络、Git 命令、文件大块复制或外部模型。
3. **热写合帧 + 冷热分离 + 纯 DB 长程防删**：
   - Token 级流式输出在内存 RingBuffer 按 `50–100ms` 批量合帧落盘，绝不逐字符执行 `INSERT`；
   - `Node` 心跳与 `Client Presence` 在场态只驻留内存，不落 SQLite；
   - `alex.db` 内建 **`messages_fts` 热历史索引（支撑 `v0.1` 的 `alex_history_recent` / `alex_history_search`）** 与纯 DB `Mission` 三张表 **`missions` / `mission_revisions` / `tasks`**（不提供删除 API，仅支持归档或取消；前两张表挂载 `BEFORE DELETE ... RAISE(ABORT)` 触发器防程序 bug）；
   - 二进制附件与产物落 `blobs/assets/`；已完结历史 `Session` 细粒度事件转冷归档至 `blobs/transcripts/*.ndjson.zst` 后可定期裁剪热表；
   - SAG2 检索索引独立拆分到 `cache/sag2.db`，绝不与热库 `db/alex.db` 抢写锁。

### 1.3 容灾方案（双序列域 + 恢复密钥文件 + 简化恢复）

| 故障场景 | 保护机制 | 目标恢复能力 |
|---|---|---|
| **进程崩溃 / 重启 / 闪断** | ① 双独立序列号域：**`node_event_seq`**（Node 上报流水）与 **`hub_stream_seq`**（Client 订阅流）；<br>② Hub 事务落库后才向 Node ACK，Node 保留有限窗口已 ACK 事件；<br>③ `Node` 持久化有限窗口 `inbound_commands(command_id)` 幂等去重 | 运行中 `Session` 不中断；重连自动补传去重（极端断电丢最后约 1 秒事务可接受） |
| **本地库损坏 / 误升级** | 升级前自动执行 SQLite Online Backup 加密快照；`alex doctor` 执行 `PRAGMA integrity_check` | 一键本地回滚 |
| **宿主机炸盘 / 整机迁移** | ① **`alex.db`**（含 `Mission` 与状态）：`[v0.1]` 定时加密 Online Backup + 首次启动导出的**恢复密钥文件**（提示保存）；`[v0.4]` 增加 **Litestream** 增量 WAL 复制；<br>② **`knowledge/`**（含私有 `git push`）；<br>③ **`vault/` + `blobs/` + `plugins/`**：增量加密同步 | 执行 **`alex hub restore`** 后只做两件事：**全局暂停 `Trigger`、未发出 `Outbox` 标 `needs_review` 等 Owner 确认后再发**；Node 上报 Hub 不认识的会话标 `outcome_unknown`，Client 拉全量快照 |

---

## 二、`$ALEX_HOME` 文件系统管理设计

### 2.1 五条文件系统工程铁律

1. **物理分树替代路径黑名单**：将**身份/角色配置（`identity/`）**、**知识记忆真源（`knowledge/`）**、**技能与插件包（`skills/`、`plugins/`）**与**派生缓存（`cache/`）**物理隔离，根除 Alex 将所有文件混放 `brain/` 导致不得不维护 `isSAG2ExcludedPath()` 黑名单补丁的隐患。
2. **去除多租户冗余嵌套**：砍掉 `hubs/<id>/tenants/<t>/spaces/<s>/` 多层套娃；若极少数场景需同机跑多套独立 Hub，直接指定不同 `$ALEX_HOME` 即可。
3. **内核级防逃逸**：所有 Hub/Node 文件访问必须走 Go **`os.Root`** 沙箱句柄 + `ValidateSegment` 校验，从内核层封堵路径穿越与符号链接逃逸。
4. **原子写与单实例锁**：全部文件写入走 `runtime/tmp` → `fsync` → 原子 `Rename`；启动强制获取 `flock`（`hub.lock` / `node.lock`）；私密目录权限 `0700`、私密文件 `0600`。
5. **二进制资产流式交付**：`blobs/assets/` 写入强制流式限流（单文件硬字节上限 + 边写边算 `sha256`），读取支持 `HTTP Range` 流式输出，绝不把大文件整块读入内存。

### 2.2 完整目录树（`Hub` 与 `Node` 物理分离，同机共部署互不干扰）

```text
$ALEX_HOME/                                      # 默认 ~/.alex
├── hub/                                         # 【Hub 控制面真源 · 换机仅迁移此树】
│   ├── config.toml                              # Hub 非敏感基础配置（端口、超时、降级、备份目标）
│   ├── vault/                                   # 加密密钥库（主密钥接系统 Keychain；首次启动导出恢复密钥文件并提示保存）
│   ├── db/
│   │   ├── alex.db                              # 核心运行态 SQLite WAL (NORMAL；Chat/Session/Mission/Approval/alex_history/Outbox)
│   │   └── backups/                             # 升级前与定时本地加密快照 BackupSnapshot
│   │
│   ├── identity/                                # 身份与角色真源（注：最终落文件还是落 DB 由 data-and-api-model.md 拍板）
│   │   ├── owner.md                             # Owner 核心画像与偏好
│   │   ├── agents/<agent_id>.md                 # Agent 声明与授权池元数据
│   │   └── personas/<persona_id>.md             # 通用可复用 Persona（风格、规则、技能挂载；[v0.3] visibility_rank 天花板）
│   │
│   ├── knowledge/                               # 【知识真源 · Git 托管透明 Markdown（v0.1 基础 / v0.4 完整 SAG2）】
│   │   ├── .git/                                # 序列化自动提交（审计 Diff + 历史追溯）
│   │   ├── .trash/                              # 普通「忘记」24h 撤销缓冲（不进检索索引，超时自动清理）
│   │   ├── agents/<agent_id>/
│   │   │   ├── memories/                        # 声明式记忆：偏好、长期事实、经验决策（带 source_ref + trust_origin）
│   │   │   ├── docs/                            # 结构化知识：项目说明、ADR、复盘、synced/ 外部同步文档
│   │   │   └── archive/                         # 历史对话 / 完结 Mission 沉降归档（检索默认降权）
│   │   └── shared/                              # 跨 Agent 公共知识（如 external_safe 通用答疑库）
│   │
│   # 注：已彻底取消 hub/missions/ 与 mission.md；Mission/MissionRevision/Task 纯 DB 存储，不提供删除 API
│   │
│   ├── skills/                                  # 严格遵循 agentskills.io 规范（双向兼容 Claude/Codex/AGY）
│   │   └── <skill_name>/
│   │       ├── SKILL.md
│   │       ├── scripts/                         # Hub 只存不跑！同步到 Node 隔离目录后执行
│   │       └── references/
│   │
│   ├── plugins/                                 # [v0.3] 兼容式 Plugin 声明与不可变只读包（Hub 零执行）
│   │   ├── registry.json                        # 已装插件清单（锁定 commit_sha、host/target、启用范围）
│   │   └── bundles/<sha256>.tar.zst             # 锁版本只读包（Hub 直拉 / Node 代拉 / Client 上传）
│   │
│   ├── blobs/                                   # 不可变内容寻址二进制资产
│   │   ├── assets/YYYY/MM/<asset_id>            # 附件与产物（sha256；[v0.3] visibility_rank 与 /p/{id} 独立 Origin 沙箱）
│   │   └── transcripts/YYYY/MM/<sid>.ndjson.zst # 历史 Session 冷流水归档（含离线因果回放数据源）
│   │
│   ├── cache/                                   # 【100% 可删重建的派生索引 · 永远排除出备份】
│   │   └── sag2.db                              # 独立 SQLite WAL (NORMAL；v0.1 基础 FTS5，v0.4 完整链接表与精排)
│   ├── runtime/                                 # hub.lock + tmp/（原子写临时区）
│   └── logs/                                    # 全链路脱敏后的结构化轮转日志
│
└── node/                                        # 【Node 数据面 · 无长期核心状态，可随时重建】
    ├── config.toml                              # Hub 地址、节点标识、Labels（[v0.3] 扩展 isolation: L0|L1）
    ├── node_policy.toml                         # 节点侧本地硬天花板（目录白名单、权限上限、槽位、命令/域名白名单）
    ├── creds/node.key                           # 独立可吊销 NodeCredential（0600）
    ├── journal/journal.db                       # ExecutionJournal（有限窗口 node_event_seq + inbound_commands 幂等去重表）
    # 每会话 UDS socket 放短路径 /tmp/alex-<uid>/<8位hash>.sock（macOS sun_path 限 104 字节；CLI ENV 零 Token）
    ├── plugins/<plugin>@<sha>/                  # [v0.3] Hub 下发后的物理落盘隔离目录（跑 scripts / stdio MCP）
    ├── harness-home/<harness>/                  # 按需隔离目录（尊重宿主机 ~/.claude / ~/.codex 原生登录与 OAuth 刷新，绝不锁只读）
    ├── worktrees/<session_id>/                  # git 隔离工作区（同目录并发写或显式隔离时派生）
    ├── tmp/assets/<session_id>/                 # 本次 Session 按需拉取的只读 Asset 临时区（会话结束即删）
    ├── tmp/out/<session_id>/                    # 本次 Session 产物输出区（HTML/图表由 Node 上传回 Hub Asset）
    ├── runtime/node.lock
    └── logs/
```

> 同机共部署与零 ENV 凭据边界（详见 [runtime-and-permissions.md](runtime-and-permissions.md)）：即使 `Node` 与 `Hub` 部署在同一台宿主机，**Node 也不对外置 CLI 套嵌套 OS 沙箱、不把 `~/.claude`/`~/.codex` 锁死只读**；CLI 进程 `ENV` 中**彻底不出现任何 Hub/Session Token**，一律经每会话短路径 UDS（`0600`）走已认证 WSS 转发至 Hub `/mcp`。诚实边界：同 UID 进程也能连上该 socket，同机共部署防不了恶意代码（恶意隔离需 `v0.3` 隔离节点）。

### 2.3 备份与重建边界矩阵

| 目录 | 归属 | 进入 `BackupSnapshot` | 删除/丢失后行为 |
|---|---|:---:|---|
| `hub/db/alex.db`、`hub/vault/`、`hub/config.toml` | 核心真源（含纯 DB `Mission`） | **是** | 经快照或 `v0.4` Litestream 恢复，执行 `alex hub restore` 后全局暂停 `Trigger`、未发 `Outbox` 标为 `needs_review` 等 Owner 确认后重发 |
| `hub/identity/`、`hub/knowledge/` | 逻辑与文本真源 | **是** | 必须从快照或远端 Git 恢复 |
| `hub/skills/`、`hub/plugins/`、`hub/blobs/` | 技能/插件包/资产 | **是** | 必须从快照或远端增量备份恢复 |
| `hub/cache/sag2.db` | 纯派生索引 | **否** | Hub 启动时和 `hub/knowledge/` 对账，索引丢失或文件被手改就原子重建，一致则不动。运行中手改的文件到下次启动才生效，也可以调用 `alex kb rebuild` |
| `hub/runtime/`、`hub/logs/` | 临时运行态 | **否** | 自动重建 |
| `node/` 全部目录 | 数据面节点 | **否** | 重装 Node + 重新配对；已中断 `Session` 历史记录已存 `Hub` |

---

## 三、热对话历史检索与 SAG2 知识库分层架构

### 3.1 分期策略：`v0.1` 热 FTS5 与 `v0.4` SAG2 完整管道

为避免 `v0.1` 过早陷入知识图谱与重写器调优，记忆/检索拆成两个物理隔离的层次：
- **`alex_history` 热检索 `[v0.1]`**：直接依托 `alex.db` 内的 `messages_fts`，提供 `alex_history_recent` 与 `alex_history_search` 检索 ADE 对话与已消化流水；
- **SAG2 知识库 `[v0.1 基础 / v0.4 完整管道]`**：`v0.1` 单 Owner 下文档全部视为 `private`，仅支持 `hub/knowledge/` 透明文档的纯本地 CJK BM25/FTS5 检索；**`visibility_rank`（`0/1/2`）密级过滤与外部群禁写 `kb_write` 在 `v0.3` 启用**；**Query Rewrite、`[[wikilink]]` 2 跳扩展、`EvidenceSelector`、自动沉降与遗忘衰减全部归入 `v0.4`**，零 L0 Prefix Cache 污染规则自 `v0.1` 起生效。

### 3.2 文档元数据规范（YAML Frontmatter）

每篇进入 `hub/knowledge/` 的 Markdown 文档携带精简统一的 Frontmatter：

```yaml
---
id: mem_01j9x...                     # 稳定文档 ID（改标题/调密级不变）
title: 生产数据库备份恢复约定
kind: memory                         # memory | doc | archive
visibility: internal                 # [v0.3] 展示态：external_safe | internal | private
visibility_rank: 1                   # [v0.3] 整型比较键：0=external_safe | 1=internal | 2=private（v0.1 单 Owner 全视为 private）
trust_origin: owner                  # 来源标签：owner | external
status: active                       # active | superseded | archived
superseded_by: ""                    # 被新文档取代时指向新文档 id
source_ref: "session:s_8a2f#t_4"     # 溯源锚点（Session/Mission/URL/人工录入）
aliases: [备份恢复, backup, litestream]
tags: [ops, sqlite, dr]
links:                               # 可选显式文档关联（供 v0.4 Hop 2 确定性跳转）
  - target: doc_01j9w...
    rel: references
updated_at: 2026-12-18T12:00:00Z
---
```

> 路径与密级原则：`v0.1` 单 Owner 不做密级过滤；`[v0.3]` 启用 **`visibility_rank`（`0/1/2`）** 后在 SQLite 索引层与 `ReadDoc` 层做双重物理过滤（未知值 Fail-Closed 回落至 `2`），不按密级拆顶层文件夹以免破坏正文 `[[wikilink]]`。

### 3.3 切分、分词与确定性链接表

1. **Heading-Aware 切分（UTF-8 Rune 安全）**：
   - 先按 Markdown `## ` / `### ` 标题切段，再按 **`300–600 runes`** 在段落/句末标点处安全切块；
   - 严禁按字节窗口截断摘要，所有片段裁剪严格按 UTF-8 rune 边界执行，杜绝多字节中文截断导致的编码错误。
2. **纯 Go 零依赖分词（CJK + 标识符增强）**：
   - 中文/日韩字符：产出 **overlapping bigrams + unigrams**（查询时优先使用长度 ≥ 2 的词元提升精度，无多字词元时回退单字召回）；
   - 英文/代码标识符：对含 `_`、`-`、`.` 的标识符同时产出**完整词 + 拆分词**（例如 `node_policy` → `node_policy node policy`，`alex-v3` → `alex-v3 alex v3`），修复搜局部词找不到代码标识的召回盲区。
3. **极简确定性链接表（`sag2_links`）**：
   - 仅解析 **100% 确定性链接**（正文 `[[slug|id]]`、frontmatter `links`、`source_ref`），落入 `cache/sag2.db` 的一张极简 `sag2_links(agent_id, src_doc_id, rel, dst_doc_id, visibility)` 表；
   - **明确不做**：不恢复 Alex 的 6 小时自动 `git fetch` 仓库画像流水线、BareMirror 扫描或 LLM 推断软依赖图谱大盘。

### 3.4 检索管道（`v0.1` 纯 FTS5；`v0.4` 激活完整多跳 + `EvidenceSelector`）

```text
查询输入 (query, agent_id, include_archive=false, limit=8)
  │
  ▼ [HardFilter — v0.1 单 Owner 不做密级过滤；[v0.3] 追加 AND visibility_rank <= :max_visibility_rank]
  WHERE agent_id IN (?, 'shared')
    AND status = 'active'
  │
  ▼ [Hop 1 — 0ms 纯本地 CJK BM25 Top-K (v0.1 起可用)]
  ├── [v0.4] 若 Hop 1 命中稀疏且改写熔断器闭合 → 快模型扩展 2–4 个同义/实体检索词
  └── [v0.4] 调用统一 Selector 引擎的分类器档（EvidenceSelector）：前 8 条候选放进一次提问，选出答得上的；只用本机上的分类器，限时 2 秒，没开、超时或出错时按本地字面规则打分
  │
  ▼ [Hop 2 — 硬上限 <= 2 跳 (v0.4)]
  ├── 优先沿 sag2_links 扩展 Top-3 种子文档的显式关联文档（[v0.3] 受 visibility_rank 约束）
  ├── 剩余槽位用反引号标识符/标题关键词补查 BM25
  └── 二跳新增候选的分数由种子文档折算，不再问分类器
  │
  ▼ [合并排序与输出]
  EvidenceScore 主导 + BM25 决胜 + 新鲜度微调（archive/ 默认权重折扣 0.7）
  返回：带 path/heading/snippet/source_ref/trust_origin/hop 的命中列表 + related_paths + 降级级别 telemetry
```

**4 级确定性降级（`v0.4` 完整管道启用后任意上游不可用仍平稳工作）**：

| 降级级别 | 生效条件 | 实际执行链路 |
|---|---|---|
| **Level 0（全能）** | Jev 正常 + 改写模型正常 | CJK BM25 + 按需查询改写 + Jev 并行证据精排 + 2 跳扩展 |
| **Level 1** | 仅 Jev 正常 | CJK BM25 + Jev 并行证据精排 + 2 跳扩展 |
| **Level 2** | Jev 熔断/未配，改写模型正常 | CJK BM25 + 按需查询改写 + 2 跳扩展 |
| **Level 3（离线兜底）** | 全部外部模型离线或未配置 | **0ms 纯本地 CJK BM25 + `sag2_links` 确定性关联路径**（零网络/零模型依赖） |

### 3.5 对外 MCP 工具契约（挂在 Node UDS → Hub `/mcp`）

所有 `Node` 上的 `Session` 经每会话短路径 UDS 转发至 Hub `/mcp` 按需调用以下工具（工具注册必须声明 Policy；`[v0.3]` 启用 **`visibility_rank`** 密级过滤与外部群禁写）：
- `alex_history_recent(limit?)` / `alex_history_search(query, limit?)` `[v0.1]`：检索 `alex.db` 中的热对话历史（仅覆盖 ADE 对话与已消化流水，绝不冒充外部 IM 全量群史）；
- `alex_kb_search(query, limit?, max_visibility_rank?)` 按标题、正文和搜索词查。`query` 写东西的名字、别名和症状，可以一次写几个。返回带 `trust_origin` 的片段与出处。Hub 根据本人会话和可见范围决定是否包含已完结事项。
- `alex_kb_read(doc_id)` 通过 `os.Root` 读取原文，再次核对可见范围和归档来源。
- `kb_links(doc_id, depth=1..2)` `[v0.4]`：查询确定性 1–2 跳关联文档（`[v0.3]` 受 `visibility_rank` 约束）；
- `kb_write(kind, title, body, source_ref, ...)` `[v0.1 / v0.3 禁写]`：**`[v0.3]` 外部群会话直接禁止调用**；先过全链路脱敏 + 0ms 去重检查，写入标明 `trust_origin`（`[v0.3]` 含 `visibility_rank`），原子落盘并增量更新 `sag2.db`；
- `kb_forget(doc_id, mode="forget" | "purge")` `[v0.1]`：支持普通忘记（24h 撤销）与历史清理（需 `Owner` 显式审批）。

---

## 四、知识库反腐败与隐私治理（防半年变垃圾场）

1. **写入前 0ms 去重门禁**：Agent 通过 `kb_write` 创建新 `memory` 前，自动对现有 `active` 文档跑一次纯本地 BM25 Top-3；命中高重合旧记忆时优先**就地修订**或写入新文档并把旧文档标记 `status: superseded` + `superseded_by`，阻止同一事实出现七八个冲突版本。标题相同、内容不同的本人记忆以最新的一条为准（2026-12-25），忘记它以后上一条重新算数，忘记的回执里写明是哪一条。带着已有编号写入时，编号留给新内容，旧正文另存一份并标记 `superseded`，指向原编号的 `[[链接]]` 不受影响。
2. **已完结事项归档**。在知识库的「维护记录」开启「归档新完成事项」后，定期检查或「立即检查」每次最多处理 100 个已完结目标版本。仅纳入开启后完成的事项，已经记过的版本不会重复归档。关闭后保留已有条目，普通忘记或彻底清理后保留版本登记，避免再次生成。同一台机器恢复旧数据库时还会检查独立的本地审计记录。全新设备没有原机器上的审计记录。
   - 办完的事先按下一条转写，再入库。取材只到验收时那条可核验的回复为止，入库前再核对一次回复是否还在。没有可核验的回复，或者没有以后用得上的内容，就不建条目。模型不可用时留在「等着写」，不用原文顶替。知识页可打开原事项和原回复。归档不自动加入后续会话。
   - 本人知识库和已核验本人会话中的 `alex_kb_search` 可查到标为「已完结」的条目，当前资料排在归档之前。搜索和原文读取都重新核对来源。已撤回的来源、未核验身份、群聊和已换绑的原账号无法读取这些结果。群聊资料选择也排除归档。
3. **转写后才入库（2027-01-01 本人要求，取代「只存原话、不存生成文字」）**。知识的读者只会搜到那一条，手上没有对话。照抄标题、催办指令和回复，或者从原话里切一句出来，单独看都不知道在说什么，也搜不到。事项归档和从对话提取共用一个书写入口 `writeKnowledge`：
   - 取材是整条消息加上下文（项目、对话名、助手上一次的答复、已有条目），不按句子切开。结果是 0 到 3 条，没有就不写。
   - 标题写清是哪样东西、什么结论，不得照抄本人的原话。正文第一次提到的东西都写全名，不留指向对话的代称和编号，不留办事经过。
   - 每稿再由模型只看成稿读一遍，列出说不清指什么的地方，退回重写，最多三稿。
   - 每条附 3 到 10 个搜索词：名字、别名、英文名、旧叫法、当时的症状。搜索词进全文索引，查的人不必猜原句。`alex_kb_write` 也收 `keywords`。
   - 原话和原回复不搬进知识库，条目只存来源位置。原话撤回后，由它写成的条目一起失效。提取出的条目能展开看依据的那一段。
   - 书写用给对话起名的那个模型，因为同样的内容它本来就看得到。次数计入「每日调用上限」，失败后隔 15 分钟再试。
   - 旧的切句和照抄归档升级后自动重写。本人采用、纠正、忽略过的保持原样，照抄的那一版留作旧版本。
4. **「忘记（Forget）」与「彻底销毁（Purge）」诚实双语义**：
   - **普通忘记（Forget）**：立即从 `sag2.db` 清除该文档全部 chunk 与 link，将文件移入 `knowledge/.trash/` 并做 Git 提交，保证 24 小时内可一键撤销、超期自动清理（Hub 启动时和每小时各清一次）。旧版本跟着一起忘记、撤销和销毁；
   - **敏感彻底销毁（Purge）**：前置由全链路脱敏器在写入 `kb_write` 时拦截密钥/Token 不让落盘；若仍发生高敏内容误录，`Purge` 除删除文件与索引外，同步清理该路径在本地 `knowledge/.git` 中的历史对象（`git filter` / 孤立 gc 清理）并给出可审计检查报告——但若相关历史曾 `git push` 到外部远端或已进入备份快照，系统会**诚实提示用户轮换密钥并在远端手动重写，不做空洞的绝对零残留承诺**。
5. **外部知识库接入原则**：外部文档库（如飞书文档、项目 Wiki、团队文档仓）不直接让 Hub 挂载远端裸目录，统一经 **`Connector`** 按 `revision` 增量同步至 `knowledge/agents/<id>/docs/synced/`（保持 Hub 单一真源、跨 `Node` 可检索、遵循 `visibility` 统一治理）。

---

## 五、已采用的默认约定与后续 Schema 决策边界

1. **知识库组织方式**：采用 `knowledge/agents/<agent_id>/{memories,docs,archive}` + Frontmatter `trust_origin`（`[v0.3]` 启用 `visibility_rank` `0/1/2` 过滤），兼顾多 Agent 隔离与 `[[wikilink]]` 路径稳定。
2. **外部目录接入**：默认走 `Connector` 增量同步进 `docs/synced/`（标明 `trust_origin: external`），不破坏 C/S 单一真源边界。
3. **正文版本化**：默认保留 `knowledge/.git` 自动序列化提交；`identity/owner.md` 与 `vault/` 物理独立于 `knowledge/.git` 之外。
4. **`Mission` vs `Memory/Agent/Persona` 的存储拍板分工**：
   - **`Mission`** 已锁定为 **纯 SQLite 存储**（`missions` + 追加 `mission_revisions` + `tasks`；不提供删除 API，仅归档或取消；前两张表挂载 `BEFORE DELETE ... RAISE(ABORT)` 触发器防程序 bug，不再有 `mission.md` 文件）；
   - **`Memory`、`Agent`、`Persona`** 最终采用“文件真源 + 索引”还是“纯 SQLite 表 + 按需导出 Markdown”，保留到 **`data-and-api-model.md`** 结合读写锁与并发一致性一次拍板。


## 话题记录与每日反馈

从本人对话的更多菜单打开「决定与经验」，选一条本人原话。原因和适用前提可以留空。记录只保留来源编号和本人补充的内容。对话拆分后按当前话题取用，原话撤回、改送或来源已失效时不再引用。不再沿用的记录可回查和恢复。移除记录保留原消息。

- 个人档案共用开启时，同一话题的本人对话最多参考 8 条有效记录，合计不超过 1200 字。按原消息和补充内容核对上下文。原生执行器历史可能还保留旧资料，换话题或记录失效后不再沿用受影响的原生会话。普通对话的近期消息摘要沿用既有设置。
- 启用本机话题分类器后，新保存的决定可触发前提核对。只比较这个话题里有明确前提的在用决定。分类器须同时确认新消息陈述了事实、选出受影响的一项，才在记录旁提示。两条原话供本人核对，提示不会自动停用旧记录。「知道了」只收起提示。
- 每日反馈在设置、用量页和快捷搜索中打开，默认关闭。开启后按需统计，按 Hub 本机日期计算。执行耗时包含等待，不能当作个人工时。重复话题、未完成请求、未结事项和当日仍待核对的前提变化均可回看原记录。只保存开关，不另存报告或记录查看次数，不向群聊、通知或知识搜索分发。
