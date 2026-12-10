# AGENTS.md — Alex Engineering & Architecture Handbook

本文件是 Alex 仓库的工程宪法与 Agent 协作规范。所有人工与 Coding Agent 的设计、编码、测试与评审均须严格遵守。

---

## 1. 项目定位与核心工程原则

Alex 是一个**自托管个人上下文中枢与多 Harness 调度系统**，以单二进制 Go 程序（`alex`）运行 `hub` / `node` / `cli`。

1. **长期可维护与可治理优先**：简洁代码量是清晰边界的自然结果；宁可拒绝一个破坏边界的快捷补丁，也不引入隐式状态与技术债。
2. **强内核、双协议外设**：Hub 内核绝不硬编码任何具体 IM、监控或 SaaS 平台代码；外部生态统一通过 **Events（HTTP/SSE）** 与 **MCP（Tools）** 接入。
3. **控制面 100% 确定性，模型只做有界推理**：状态迁移、节点调度、权限裁决、熔断降级、超时监督、预算硬闸全部由确定性 Go 代码执行；LLM 仅做理解、拆解提案、诊断与综合。
4. **单路径演进，零过渡桥**：重构直接切换到目标设计并删除旧路径，严禁 `v1`/`v2` 双管道并存或保留兼容垫片。
5. **开源可移植性**：仓库内不得出现任何个人路径、私有主机名、私密基建工具、凭据或内部流程文档；所有路径与连接均由配置与标准协议驱动。

---

## 2. 架构边界、状态机与存储铁律

### 2.1 包结构与单向依赖（由 `depguard` 在 CI 强制执行）

```text
cmd/alex/          # 单二进制入口：hub | node | setup | doctor | inspect | backup
api/               # 单一契约源：openapi.yaml + proto/node.proto（生成 Go + TS）
internal/
├── domain/        # 领域实体、ContextPack、8 显式 FSM、错误类型、纯 Repository 接口（零外部依赖）
├── obs/           # slog JSON、OTel Trace、6 边界 Prometheus 指标、决策审计、脱敏诊断
├── store/         # sqlite/ (GORM 查询代理 + 显式 SQL 迁移 + FTS5) · future postgres/ · fsroot/ · 契约测试
├── reactor/       # 告警去重、事件规则、持久化可取消计时器、Outbox Worker、在场通知、自监控
├── engine/        # Matter/Step/Run 编排、ContextPack 装配、Gate 裁决、K8s-lite 调度、合并队列、预算闸
├── mcp/           # 统一 /mcp 网关、visibility/Space 硬隔离、内置工具(HTML发布/检索/密钥)
├── vault/         # Auth(Token/Cookie)、Node 独立配对凭证、OS Keychain、XChaCha20 加密注入
├── server/        # OpenAPI HTTP、Event Ingress/SSE、/metrics、/p/{id}、embed Web UI
├── node/          # Node 执行引擎、Local Journal(SQLite)、Worktree+Checkpoint、并发与磁盘水位
└── driver/        # HarnessDriver(ACP/SDK/CLI)、Wire Fixtures、OS 沙箱(seatbelt/bwrap)、Toolchains
```

**强依赖约束**：
- `internal/domain` **禁止** import 任何其他 `internal/*` 或数据库/网络/框架第三方包。
- `internal/engine`、`internal/reactor`、`internal/mcp` **只能**依赖 `domain` 暴露的窄接口，**禁止**直接 import `internal/store/sqlite` 等具体实现。
- Hub 侧包（`server`/`engine`/`reactor`）**禁止** import `internal/node` 或 `internal/driver`（编译期杜绝 Hub 绕过 Node 本地 `exec`）。

### 2.2 存储与事务边界
- **冷热分离**：关系型库只存热状态与索引；Run 原始事件流落 Append-Only 文件/Blob，知识与 Skill 落 `brain/`（Markdown + Git）。
- **Transactional Outbox**：状态变更必须与对应 `Event` 及 `Outbox` 记录在**同一个数据库事务**中原子提交；外部副作用（发 Node WSS、调 MCP、推通知）由 `EffectWorker` 在事务提交后幂等执行，绝不在事务内做网络 I/O。
- **多租户/多用户底层预留**：所有核心表与 Repository 方法签名必须显式传递 `AuthScope{TenantID, UserID}`（单人模式固定默认单租户与 owner），核心记录强制保留 `tenant_id`、`owner_user_id` / `actor_user_id`。
- **ORM 只代理 SQL，严禁代理表结构**：数据访问层使用 `gorm.io/gorm` 代理标准 CRUD 查询（消除手写重复 DML 样板），**严禁调用 `AutoMigrate` 或通过 ORM 管理 DDL**；所有表结构与索引变更必须由显式版本化 `.sql` 迁移文件（`migrations/*.sql`）管理。GORM 更新一律显式传 `map[string]any` 或 `Select(...)` 防零值静默跳过，禁止隐藏 `Preload` 导致 N+1 查询；FTS5 / `VACUUM INTO` 等方言特性用极薄局部查询隔离在 `internal/store` 内。
- **升级路径唯一**：Hub 存储以纯 Go SQLite WAL + FTS5 起步，未来横向扩展仅面向 PostgreSQL（替换 GORM PostgreSQL Dialector + 对应 `.sql` 迁移）实现同一 `domain.Store` 接口并通过共享契约测试套验证。
- **文件系统单根隔离与安全读写**：
  - 全系统统一单根目录 `$ALEX_HOME`（默认 `~/.alex`，`0700`），按实例与 Hub 作用域物理分树：`hubs/<hub_id>/{config.toml,db,brain,blobs/{transcripts,artifacts,published},vault,runtime,logs}`（支持同机多 Hub）、`nodes/<node_id>/{node.toml,hubs/<hub_ref>/{creds,journal,workspaces/<tenant>/<user>/...,principals/<tenant>/<user>/...},runtime,logs}`（支持单 Node 注册到多个 Hub 且跨 Hub 强隔离）、`cache/toolchains/<scope>/<toolchain>/`；`blobs/` 按 `YYYY/MM` 分桶；`runtime/`、`logs/`、`nodes/` 与 `cache/` 不进 Hub 核心备份。
  - 所有目录内文件访问**必须使用 Go 标准库 `os.Root`（`os.OpenRoot`）**防 `../` 与符号链接逃逸，禁止业务层裸拼路径直接操作文件系统；持久化文件写入一律采用同分区临时文件 + `fsync` + `os.Rename` 原子替换；每个 `<hub_id>` / `<node_id>` 启动强制获取 `runtime/*.lock` 文件锁防双实例冲突。

### 2.3 八个显式状态机与硬不变量
所有状态改写**必须**经 `domain.Transition(...)` 迁移矩阵执行，禁止 SQL 或业务代码绕过矩阵直接改写状态字段：
1. `Matter`：`intake → active ⇄ waiting_human / waiting_external → verifying → done | canceled`（自动流转走严格 `domain.TransitionMatter`；人工看板拖拽与显式重开走 `domain.MoveMatter`，移入 `done | canceled` 时原子取消活跃 `Run`、非终态 `Step`、未决 `Gate` 与合并租约；普通多轮对话归属独立 `Thread(main | topic | matter)` + `Turn` + 4 元组 `ThreadSession`，与 `Step` DAG 物理互斥：`Run` 满足 `turn_id` / `step_id` XOR 约束）。
2. `Step`：`pending → ready → running ⇄ blocked → succeeded | failed | skipped | canceled`
3. `Run`：`queued → dispatching → running ⇄ awaiting_approval / cancelling → succeeded | failed_quota | failed_transient | failed_fatal | canceled | outcome_unknown`
4. `Gate`：`open → resolving (乐观锁/幂等键) → resolved | expired | canceled`
5. `Node`：`offline → handshaking → reconciling → online ⇄ draining → offline`
6. `Harness` 熔断器（默认键 `(node_id, harness_instance_id)`，可选显式 `quota_pool`）：`healthy → rate_limited | quota_exhausted → half_open → healthy`
7. `Outbox / Timer`：`scheduled → leased → fired | canceled | dead_letter`
8. `Worktree Lease`：`creating → active → preserved_dirty | releasing → cleaned`

**五条跨机硬不变量**：
- `Node != online`（尤其 `reconciling` / `draining`）时严禁调度新 `Run`；
- 同一 `Step` 同一时刻最多 1 个活跃 `Run`；
- `outcome_unknown` 只能经 Node 本地 Execution Journal 对账迁出，严禁传输层盲目重试有副作用指令；
- `Run == awaiting_approval` 时严禁外部或父 Agent 注入消息或代答审批；
- 无人值守自动修复、冲突协调、额度交接必须受显式硬上限与三层预算闸约束，触顶必停并开 `Gate`。

---

## 3. Go 1.27+ 语言与代码风格规范

融合 *Clean Code*、*The Go Programming Language*、*Effective Go* 与 *Google/Uber Go Style Guide*，目标版本 **Go 1.27+**（`go.mod` 声明 `go 1.27`）。

### 3.1 充分利用 Go 1.27+ 现代标准库
- **UUID**：统一使用标准库 `uuid`（优先 `uuid.NewV7()` 生成按时间有序的 `[16]byte` 主键，提升 SQLite/PG B-Tree 局部性），禁止引入 `google/uuid`。
- **JSON**：优先使用 `encoding/json/v2` 与流式 `encoding/json/jsontext`，启用严格解析选项，减少整包缓冲分配。
- **日志**：统一使用标准库 `log/slog`（JSON Handler），禁止引入 `zap` / `logrus` / `zerolog`。
- **集合与迭代**：使用标准库 `slices`、`maps`、`iter` 与 `range-over-func` / 整数 `for range n`，禁止手写冗余循环样板。
- **泛型方法（Go 1.27）**：仅在消除真实跨类型重复逻辑（如强类型缓存/解码辅助）时使用，避免为了炫技把简单接口泛型化；注意接口方法不能带独立类型参数。
- **并发测试与泄漏检测**：计时器、重试退避、心跳与并发状态机测试优先使用标准库 `testing/synctest`（虚拟时钟，毫秒级确定性），结合 `runtime/pprof` 的 `goroutineleak` 剖析杜绝 goroutine 泄漏。

### 3.2 清晰代码与接口设计（Clean Code + Go Idioms）
- **命名即文档**：包名短小、全小写单数名词，禁止创建 `util`、`common`、`helper`、`misc` 等垃圾桶包；变量名与作用域成正比（短作用域可用 `ctx`/`tx`/`id`，导出符号与结构体字段必须语义自明）；杜绝魔法数字，所有超时、重试次数、水位线定义为带注释的命名常量或配置项。
- **短函数与低缩进**：函数只做一件事，核心逻辑控制在 ~50 行内；优先使用**卫语句（Guard Clauses）与早返回**保持正常路径左对齐（Happy Path Left-Aligned），嵌套层级不超过 3 层。
- **窄接口、消费方定义**：遵循 *Accept interfaces, return structs*；接口由**调用方**按需定义，单个接口尽量不超过 3–5 个方法；优先组合小接口，绝不为只有一个实现且无测试隔离需求的类型预先定义接口。
- **值语义与零值可用**：优先设计“零值即安全可用”的结构体；清晰区分值接收者与指针接收者（同一类型保持一致，含 `sync.Mutex` 或需修改状态时必须用指针接收者）。
- **注释写“为什么”而非“做什么”**：导出类型/函数写规范 GoDoc；代码内只解释非显而易见的约束、并发不变量或外部协议怪癖，不写重复代码字面意思的废话注释。

### 3.3 错误处理纪律
- **永不静默吞错**：禁止 `_ = fn()`（确需忽略如 `defer f.Close()` 读句柄时必须显式说明或记录警告）。
- **显式错误分类与上下文包装**：跨边界返回用 `fmt.Errorf("scheduler.pick_node(matter=%s): %w", id, err)` 逐层补充动作上下文；业务可分支判断的错误在 `domain` 定义类型化错误或哨兵错误，调用方只用 `errors.Is` / `errors.As` 判别，**禁止字符串匹配错误文本**。
- **错误只处理一次**：要么记录日志并降级处理，要么包装后向上返回，禁止“既打 Error 日志又原样 return”造成日志风暴。
- **严禁业务用 `panic`**：`panic` 仅限启动期不可恢复的静态配置/编译期不变量错误，且服务器入口必须有顶层 `recover` 防止单个请求拖垮进程。

### 3.4 并发与资源生命周期
- **每个 goroutine 必须有明确的所有者与退出条件**：谁启动谁负责等待其退出；禁止在库函数或请求 handler 里 `go fn()` 放任野生 goroutine。
- **`context.Context` 规范**：永远作为第一个参数 `ctx context.Context` 透传，**绝不存入结构体字段**；所有阻塞操作（channel、I/O、锁外等待、HTTP/WSS 调用）必须监听 `ctx.Done()`。
- **结构化并发**：多任务并行编排统一用 `golang.org/x/sync/errgroup`；所有 `defer` 释放资源放在成功获取后紧邻一行。
- **锁纪律**：`sync.Mutex` 只保护内存内极短临界区，**严禁持锁做数据库、网络、文件或外部进程 I/O**；清晰注释每个 mutex 保护的字段集合。

---

## 4. 开源优先、薄封装与高性能设计

### 4.1 依赖选型原则（标准库 → 成熟开源 → 薄封装 → 仅核心自研）
- **能用 Go 1.27 标准库解决的，不引第三方库**（如 `net/http` 路由、`slog`、`uuid`、`encoding/json/v2`、`embed`、`testing/synctest`）。
- **成熟协议与基础设施严禁自研**，优先采用社区事实标准：

| 领域 | 推荐开源选型 | 说明 |
|---|---|---|
| SQLite 驱动 & ORM 代理 | `modernc.org/sqlite` + `gorm.io/gorm`（`github.com/glebarez/sqlite` 纯 Go 适配） | ORM 仅代理查询，禁用 `AutoMigrate`，DDL 全走显式 `.sql` 迁移 |
| 未来 PostgreSQL 驱动 | `gorm.io/driver/postgres` + `github.com/jackc/pgx/v5` | 复用同一 GORM Repository 逻辑 + PG 显式 `.sql` 迁移 |
| Hub↔Node 协议 | `google.golang.org/protobuf` + `github.com/coder/websocket` | 强类型帧 + 标准出站 WSS |
| OpenAPI 契约 | `oapi-codegen`（或 `huma`）+ TypeScript 生成器 | 单一契约源，零手写 DTO |
| MCP 协议 | 官方 `github.com/modelcontextprotocol/go-sdk` | 统一 `/mcp` 服务端与客户端 |
| 并发 & 加密 & 限流 | `golang.org/x/sync`、`golang.org/x/crypto`、`golang.org/x/time/rate` | 官方扩展包 |
| 可观测性 | `github.com/prometheus/client_golang` + `go.opentelemetry.io/otel` | 标准指标与 Trace |
| CLI & 配置 | `github.com/spf13/cobra` + `github.com/pelletier/go-toml/v2` | 轻量、无侵入 |
| 系统密钥库 | 平台原生 Keychain/SecretService 成熟封装（如 `zalando/go-keyring` 或轻量 helper） | 隔离明文凭据 |

- **引入新第三方库前必须过三问**：① 标准库是否已覆盖？② 上游维护是否健康且传递依赖干净？③ 引入它省下的复杂度是否显著大于长期升级维护成本？
- **薄封装（Thin Facade）准则**：允许在 `internal/` 下对高频开源库做轻量二次封装，以统一注入超时、熔断、`obs` 埋点、错误映射并降低业务调用门槛；但封装必须保持极薄与透明，禁止造出难以理解的“二道黑盒框架”。

### 4.2 高性能 Go 工程规范
- **数据流优先，避免整包读入内存**：大文件、Transcript、SSE、Webhook 与 JSON 载荷使用 `io.Reader`/`io.Writer`、`bufio` 与 `jsontext` 流式处理，并强制设置请求体与读取上限（`http.MaxBytesReader` / `io.LimitReader`）。
- **减少热路径内存分配**：已知长度的 slice / map 必须预分配容量（`make([]T, 0, n)`）；高频字符串拼接用 `strings.Builder`；高频字节缓冲按需复用 `sync.Pool`（归还前重置且设大小上限，防大对象常驻）。
- **数据库与 I/O 效率**：杜绝循环内 N+1 查询，批量读写作单次 SQL 批处理；SQLite 启用 WAL、`busy_timeout`、`synchronous=NORMAL`、单一序列化写路径 + 只读连接池；长列表统一使用基于 `(created_at, id)` 的游标分页。
- **以实测驱动优化**：禁止无 profiling 依据的晦涩微优化；调度器、JSON/Protobuf 编解码、FTS 检索与 SSE 广播等热路径必须编写 `BenchmarkXxx` 并使用 `go test -bench . -benchmem` 与 `pprof` 验证改进。

---

## 5. 可观测性与安全强制规范

### 5.1 全边界可观测（`internal/obs`）
- 日志只用 `slog` JSON，业务日志必须通过 `obs.Logger(ctx)` 自动携带 `trace_id / space / matter_id / step_id / run_id / node_id / harness_id / gate_id`。
- Hub↔Node Protobuf 帧头强制透传 W3C `traceparent`。
- 六大边界（FSM、Reactor/Outbox、Scheduler/Node、Harness/Cost、MCP/Security、Store/HTTP）必须通过边界中间件采集 Prometheus 指标，禁止散落手工埋点。
- 四类关键决策（调度器 Filter/Score 淘汰理由、规则/告警折叠/计时器取消原因、在场抑制原因、熔断交接详情）必须落盘结构化决策事件，保证 `alex inspect` 可离线还原因果时间线。

### 5.2 安全红线
- **凭据隔离**：Access Token 与会话 Cookie 在库中仅存不可逆哈希；Vault 密钥仅在目标 Node 通过 env/stdin 一次性注入，**严禁出现在日志、Prompt、Transcript、Error 文本或诊断包中**。
- **物理权限边界**：对外接待（如 `visibility = external_safe`）必须在 MCP 网关层与查询层物理过滤私密数据与高危工具，绝不依赖提示词约束防泄密。
- **公网暴露基线**：非回环暴露强制鉴权；Web 会话 Cookie 必须 `HttpOnly; Secure; SameSite=Lax`；登录限流 + 写接口 CSRF 防护；`/metrics` 仅限回环监听或独立管理鉴权。
- **Node 隔离**：Node 按 `<hub_ref>` 持有独立可吊销凭证且做全局槽位准入仲裁防多 Hub 超卖；执行强制 OS 沙箱（Seatbelt / bwrap），物理屏蔽 `$ALEX_HOME/hubs/**`、所有 `creds/` 与 `journal/`、其他 `<hub_ref>` 目录及宿主机敏感目录，写权限仅限当前 Run 的 Worktree 与对应 Toolchain 缓存；只读调研/排障模式永不放宽权限。

---

## 6. 测试与 CI 治理门禁

### 6.1 测试要求
- 单元测试默认采用 **表驱动测试（Table-Driven Tests）** + `t.Parallel()`（不共享可变全局状态时）。
- **必测四件套**：
  1. 8 个状态机的合法/非法迁移矩阵全覆盖测试；
  2. `internal/store` 的共享 Repository 契约测试套；
  3. 基于 `testing/synctest` 的计时器取消、Outbox 租约超时、断连对账与熔断冷却确定性测试（**禁止在测试里写脆弱的 `time.Sleep`**）；
  4. `internal/driver` 基于真实 CLI 录制生成的 **Wire Golden Fixtures** 回放测试。
- 所有并发与关键路径测试必须通过 `go test -race ./...`。

### 6.2 交付前本地检查与 CI 门禁
每次提交/PR 必须通过以下检查（由 CI 强制门禁）：
1. `gofmt -s` + `go vet ./...` + `go fix` 现代化检查无警告；
2. `golangci-lint run`（强制启用 `depguard` 依赖方向、`exhaustive` 枚举穷尽、`errorlint`、`errcheck`、`gocritic`、`staticcheck`、`bodyclose`、`noctx`、`revive`）；
3. `go test -race -count=1 ./...` 全绿；
4. 契约与代码生成物（`openapi`、`proto`）重新生成后 `git diff --exit-code` 为空（零漂移）；
5. 边界单测验证关键路径 `trace_id` 穿透与核心指标正确递增。

### 6.3 提交与变更规范
- 使用 **Conventional Commits**：`type(scope): imperative summary`（`feat|fix|perf|refactor|docs|test|build|ci|chore`），破坏性契约变更标注 `!`。
- 一个 PR 只解决一个清晰目标；删除代码时同步清理其专属测试与死代码，不留注释掉的旧实现。

### 6.4 前端 UI 变更前置门禁（先交互设计与原型，再编码）
- 所有新建页面、信息架构调整或核心工作台改版，**必须先完成交互设计与可预览原型（如独立交互式 HTML 原型）并经确认**，严禁直接写 React 业务代码。
- 原型必须使用贴近真实的业务数据（多步运行、工具调用折叠、Markdown 渲染、长内容与多视口宽度），确保主视口以人类可读的对话/决策/交付物为核心，原始事件日志与终端命令等调试信息默认折叠收纳。
