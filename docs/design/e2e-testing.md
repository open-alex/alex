# Alex 场景驱动 E2E 自动化测试设计

> 状态：**rev.4（2026-12-20） · 场景归属与验收范围见 [路线图](roadmap.md)**
> 配套文档：[philosophy-and-concepts.md](philosophy-and-concepts.md) · [lifecycle.md](lifecycle.md) · [storage-and-knowledge.md](storage-and-knowledge.md) · [runtime-and-permissions.md](runtime-and-permissions.md) · [uml-core-models.md](uml-core-models.md) · [roadmap.md](roadmap.md)

为避免再次陷入"没有真实 Case 回归、研发流程飘、后期反复推翻"的问题，Alex 将**基于场景的确定性 E2E 测试**作为各版本推进的硬门禁。

---

## 一、核心测试原则

1. **禁止依赖模型主观措辞做断言**：E2E 测试不校验模型回复的礼貌程度或自由发挥措辞，而是断言**系统级不变量**：
   - 数据库状态变化（如 `mission_revisions` 追加写入、`DELETE` 被触发器拒绝、`Outbox` 状态变为 `needs_review`）；
   - 进程与协议边界（如 CLI 进程 `ENV` 无 Token、Hub HTTP `/mcp` 直连被拒、Git 探测带 `-c core.hooksPath=/dev/null -c core.fsmonitor=false`）；
   - 并发与幂等性（如同一 `command_id` 重发后 Node 只拉起 1 个 CLI 进程、同 Git 目录第二个写入会话自动开 `git worktree`）。
2. **多端与多节点真实夹具**：`v0.1` 起默认在测试夹具中启动 **2 个 Node（`host-a`、`devbox`）**，从第一天起覆盖多 Node 配对、选点、补传与中转路径。
3. **版本门禁绑定**：`roadmap.md` 中每个版本的新增能力必须对应至少一条可执行场景脚本，无测试不合入。

---

## 二、`alex-e2e` 测试夹具与环境规格

现行夹具在 `tests/e2e/harness.go`。Go 场景在临时目录启动 Hub 与两个独立 Node 实例，部分崩溃恢复测试另起进程。下表描述目标拓扑，双机浏览器回归在各自的临时环境执行。

| 组件 | 夹具实现与能力 |
|---|---|
| **隔离目录** | 为每个 Case 分配独立临时 `$ALEX_HOME`（独立 `alex.db`、`sag2.db`、恢复密钥文件、UDS 短路径与测试 Git 仓库） |
| **双 Node 默认拓扑** | `v0.1` 起默认启动 `host-a`（`cc`）与 `devbox`（`codex`）两台独立进程 Node，验证多节点配对、路由与 `Asset` 中转 |
| **Mock 飞书服务器（`v0.2`）** | 本地 HTTP/WS Mock Server 模拟飞书消息、引用拉取、`@bot` 推送与撤回事件 |
| **可注入时钟（Clock）** | Hub 与 Node 共用测试态虚拟时钟（`Advance(duration)`），用于验证 `Approval` 过期、`Watchdog` 超时、Cron `Trigger` 与 `coalesce_key` |
| **故障注入器（FaultInjector）** | 支持断开 WSS、在 Hub `COMMIT` 前/后制造进程崩溃、返回 `HTTP 429` 配额错误、篡改 `Host`/`Origin` 请求头 |
| **Hub HTTP 直连探针** | 模拟绕过 Node UDS 直接请求 Hub HTTP `/mcp`，验证返回拒绝（`401`/`403`） |
| **Restore Harness** | 执行快照备份并调用 `alex hub restore`，验证全局 `Trigger` 暂停、未发 `Outbox` 标 `needs_review`、未知会话标 `outcome_unknown` |

---

## 三、三层 Harness 保真度模型（`S / L` 为 `v0.1`，`R` 放 `v0.2`）

| 层级 | 名称 | 驱动方式 | 目标版本与频率 | 定位 |
|---|---|---|---|---|
| **`S`** | **Scripted Fake Adapter** | 确定性脚本化的伪 Adapter（走标准 stdio JSON-RPC/ACP+ext 协议） | **`v0.1` · 每次 PR 必跑** | 秒级验证多 Node 路由、双序列号补传、命令行幂等、DB 触发器、`worktree`、故障注入等全量逻辑 |
| **`L`** | **Live CLI Gate** | 直接在本机调用真实 `cc`、`codex` 二进制跑受控短回合 | **`v0.1` · 发版前 / 手动运行** | 验证真实 CLI 参数挂载、OAuth 不被破坏、真实 UDS shim 通路与 `OD-1` 能力核验（无订阅凭据时可按标志跳过） |
| **`R`** | **Recorded Replay** | 录制脱敏后的真实 CLI 协议流并经真实 Adapter 回放 | **`v0.2` · Adapter 稳定后补充** | 在不消耗在线配额的前提下捕获 CLI 版本输出格式回归 |

---

## 四、场景脚本规范：`tests/scenarios/<ID>.yaml`

YAML 用于登记场景和版本。Go 的 `TestScenariosS` 校验文件名、标识、归属、动作、保真层与超时格式。0.1 在该用例内执行并核对耗时，其余版本由独立 Go 测试执行。断言文本供审阅，实际通过与否来自测试事件。

```yaml
id: G04
title: UDS 与凭据隔离
target_version: v0.1
fidelity: [S, L]
timeout: 40s
steps:
  - action: uds_environment
assertions:
  - 私有套接字、真实 shim ping，CLI 不继承敏感环境变量
  - 同节点并发会话使用不同套接字，回合结束关闭旧连接，续聊重新绑定原路径
```

## 五、核心场景目录（24 项编号场景及 0.4 专项）

下表列验收目标。S 为隔离模拟，R 为协议回放，L 为真实 CLI。每个版本继承前序要求。实际证据边界以 [运行说明](../../tests/scenarios/README.md) 和对应测试代码为准。

### 5.1 `v0.1` 门禁场景（`G01–G12`）

| 编号 | 场景名称 | 关键验证点（Invariants） |
|---|---|---|
| **G01** | 安装引导 + 恢复密钥文件导出 + `doctor` | 首次启动导出恢复密钥文件并提示保存；`alex doctor` 探测本地 CLI、Git 与短路径 UDS 目录就绪 |
| **G02** | 总台多 Node 规则路由与 `alex_history` 热检索 | 验证按目录所在 Node 自动路由至 `host-a`、热检索命中及 CLI ENV 无敏感变量 |
| **G03** | `cc` / `codex` Adapter 生命周期 | 分别验证两家 Adapter 的 `ready -> running -> waiting -> interrupted -> completed` 状态转换与统一 `usage` 采集 |
| **G04** | CLI ENV 零 Token + 每会话 UDS；Hub HTTP `/mcp` 直连被拒 | 进程 `ENV` 不含 Token；UDS 放 `/tmp/alex-<uid>/<8位hash>.sock` 且权限 `0600`；绕过 UDS 直连 Hub HTTP `/mcp` 被拒 |
| **G05** | Mission 只改不删 | 无文件化文档；对 `missions` / `mission_revisions` 执行 `DELETE` 被触发器 `ABORT`；`mission_instruct` 追加新 revision；只能归档或取消 |
| **G06** | Mission 连续失败 3 次暂停 & 等待 `Approval` 期间 `Watchdog` 不计时 | 连续 3 次失败后 `Mission` 状态置 `paused`；`waiting_approval` 期间推进虚拟时钟不触发 `Watchdog` 超时强杀 |
| **G07** | 多 `Node` 配对与吊销 | `PairingToken` 仅可消费一次（二次复用被拒）；在 Hub 吊销某个 `NodeCredential` 后对应 Node 连接立即断开 |
| **G08** | 断线重连对账：`node_event_seq` 补传与命令幂等 | WSS 断连重连后 `node_event_seq` 补传不重不漏（`hub_db` 与 `node_db` 一致）；同一 `command_id` 重发后 `process` 断言 Node 只拉起 1 个 CLI 进程 |
| **G09** | `Node` 规则路由 + 同目录并发写自动开 `git worktree` | 第二个可写会话写同一 Git `Workdir` 时自动创建 `node/worktrees/<sid>/`（不自动合并）；非 Git 目录改为单写者排队 |
| **G10** | 简化恢复：`restore` 后 `Trigger` 暂停、`Outbox` 标记与未知会话 | `alex hub restore` 后全局 `Trigger` 暂停、未发出 `Outbox` 标 `needs_review` 绝不自动发；Node 上报 Hub 未知会话标 `outcome_unknown` |
| **G11** | Git 探测禁用 Hooks + `ENV` 剥离 | Node 探测含恶意 `.git/hooks` 的测试仓库时携带 `-c core.hooksPath=/dev/null -c core.fsmonitor=false`，hook 不被执行；剥离 `SSH_AUTH_SOCK` 等凭据 |
| **G12** | `Host/Origin` 校验 + 简单 `Approval` | 非法 `Host`/`Origin` 访问本地 Hub 端口被 `403` 拒绝；`Approval` 过 `expires_at` 失效，并发点击仅先点者生效 |

### 5.2 `v0.2` 扩展场景（`G21`、`G23–G28`）

| 编号 | 场景名称 | 关键验证点（Invariants） |
|---|---|---|
| **G21** | `agy` Adapter 生命周期 | 验证 `agy` Adapter 的启停、中断与 Usage 采集 |
| **G23** | `@bot` 拉取引用 + 前 N 条与 `<external_data>` 包裹 | `@bot` 触发拉取被引用消息与前 N 条群聊，整体包裹进随机 `nonce` 的 `<external_data>`，消息中伪造的闭合标签被转义 |
| **G24** | `im_history` 返回 `coverage` | 实时拉取群历史不落本地库，结果带 `trust_origin: external` 与正确的 `coverage` 字段 |
| **G25** | 撤回消息在 Web 隐藏 | 收到飞书消息撤回事件后，Web ADE 时间线隐藏对应消息正文 |
| **G26** | `Trigger` + `coalesce_key` 合并 | 高频触发同一 `coalesce_key` 在队列中合并，不引起重复唤醒风暴 |
| **G27** | `paused_quota` 跨订阅开新会话并带摘要 | 某家 CLI 报 429 配额耗尽后暂停旧会话，携带摘要开启另一家可用订阅新会话 |
| **G28** | `cli_resume_cmd` 进入 `detached_external` | 用户在宿主机终端执行逃生恢复命令后，状态切为 `detached_external`，Hub 停止继续写入 |

### 5.3 `v0.3` Pi、隔离与生态场景（`G22`、`G31`、`G32`、`G34`、`G35`）

| 编号 | 场景名称 | 关键验证点（Invariants） |
|---|---|---|
| **G22** | `pi` 开源兜底 Harness | 通过 `Provider` 配置拉起 `pi` 完成标准对话与工具调用 |
| **G31** | 外部群禁用 `session_send` / `kb_write` | 归属 `ext:<chat_id>` 外部群的会话调用 `session_send` 或 `kb_write` 直接被 Hub 网关拒绝 |
| **G32** | 外部群能力上限 = 群 `Persona` | 即使 `Owner` 本人在外部群发言，会话可用工具与能力上限仍锁定在群 `Persona`，不提权 |
| **G34** | 插件落盘 + 登录身份 | 导入的插件只写进设备的隔离目录；只有本人能登记可登录的身份，没登记过的一律拒绝 |
| **G35** | `isolation: L1` 拒派与 `visibility_rank` 过滤 | 要求 `isolation == L1` 的任务在无 `L1` 节点在线时直接 Fail-Closed 拒派；低密级会话检索不到高 `visibility_rank` 文档 |

---

### 5.4 `v0.4` 专项验收

| 证据 | 验收内容 |
|---|---|
| `V04_SAG2`、`V04_SAG2Pipeline` | 经网关核对密级与链接可见性，覆盖检索、降级与治理 |
| `V04_Budget`、`V04_VoiceAnswer` | 花到每日上限后自动任务暂停和人工恢复，拿不到用量不停，语音消息当场说听不了，不起执行器 |
| `V04_RSI`、`V04_RSIWithdrawn` | 巡检只列结果，不发起审批。旧版本留下的提案自动作废 |
| `V04_LitestreamConfig`、`V04_PortableBackup` | 复制配置排除派生索引，便携包另验个人数据。真实 WAL 复制恢复用 `make litestream-check` |
| `V04_Schema`、`V04_WireREST` | schema 1 样例升级到 6 后重开并保留会话入口和节点，核对关键方法名、版本及状态端点 |
| `local/flows.json`、`mbp/flows.json` | 核对浏览器工作流、缺失、失败、重试与跳过。实际客户端和 72 小时连续运行另验 |

浏览器用例默认从空库开始。`tests/ux/seed.js` 另造一个用了两个月的库，有 300 条对话和 4 台设备，一台离线，内容全是编的，不许换成真实备份。`playwright.config.js` 的“有量”项目在这个库里再跑一遍日常主路径，新增用例时在那里加名字，并在 `required.js` 登记条数。

## 六、CI 运行命令与发布门禁

```makefile
# v0.1 起每次 PR 必跑：S 层全部当前版本场景 + 单元测试（含"工具必须声明 Policy"守卫）
make e2e

# v0.1 起发版前跑：针对本地 cc / codex 跑 L 层真实短回合验证
make e2e-live

# v0.2 起补充：针对已录制协议流跑 R 层回放验证
make e2e-replay
```

### 日常改动与完整验收

先用定向检查定位本次改动。发布前仍要在同一提交上跑完整回归，回读浏览器、Go、lint、评测和 Linux 证据。

| 入口 | 选择范围 | 证据 |
| --- | --- | --- |
| `make ci-check` | 只改 CI 编排时先检查工作流、分片、漏测和失败识别。执行 Node 门禁自检及 `tests/checks` 竞态用例，已安装 actionlint 时附加静态核对。涉及具体业务场景时再定向运行相关用例 | 直接输出结果，无需全量编译、浏览器或第二台设备，不生成发布回执 |
| `make regression-watch` | 首次检查当前改动，此后合并每批保存的路径，按改动定向复验。纯 CI 编排只运行 `make ci-check`，混合业务改动还会验证关联场景。需要每次全量时显式使用 `FULL=1` | 各批独立保留，不替代发布回归 |
| `make regression-fast` | 以 `git diff HEAD` 和未跟踪文件为准，工作树干净时看最近一次提交。运行改过的页面用例、关联模块的页面用例、同名 Go 测试文件。找不到对应测试文件的 Go 包执行 vet。仅 CI 编排变动时走专项检查。其余没有匹配页面时运行 CI 的核心路径 | `.alex-test/fast-*/plan.json`、`go.log`（有 Go 检查时）、`browser.log` 和 `selected/report/index.html` |
| `make regression-fast UX_SPECS='queue-status mission-review'` | 只选列出的页面文件，仍运行其全部适用入口。名称可带 `.spec.js` | 同上，`selected/flows.json` 明记本次范围 |
| `make regression-failed FROM=.alex-test/regression-…` | 在本机按两台 Mac 失败用例 ID 的并集复验，核对项目入口和文件。Go 复验所属顶层测试，核对原失败子场景。也接受上次本机定向结果目录，原回执保留 | 新的 `.alex-test/fast-*/plan.json` 记录来源、入选文件、入口、用例 ID 和构建方式 |
| `make regression-failed-mbp FROM=.alex-test/regression-…` | 只在原 MBP 复验这台机器的失败用例，使用原 Playwright ID、文件和项目入口。接受原双机整轮目录，可指定 `REUSE_FROM` | 新的 `.alex-test/fast-mbp-*/`，回读 `plan.json`、`mbp.log`、`mbp/flows.json` 和 `timings.json` |
| `make regression-failed-linux FROM=.alex-test/regression-…` | 在本机已有的 Linux 容器服务里复验原 Linux 失败的 Go 顶层用例，核对原有全部子项。也可直接指定原 `linux/` 或 `make linux` 的结果目录 | 独立的 `.alex-test/fast-linux-*/`，只用于定位 Linux Go 问题，不能作为完整 Linux 或发布回执 |
| `make regression-failed FROM=.alex-test/regression-… RETRY_FILES=1` | 扩大到失败用例所在的完整文件，包括全部适用入口。旧格式 ID 或缺少整份文件时自动使用此范围 | 同样保留原 ID 核对，定向结果不能用于发布 |
| `make regression-webkit` | 补充执行 WebKit 的域名会话、任务结果、实体子任务回看、分工失败或停止、主题、设置、窄屏提示和长文检查。加 `REUSE_FROM=.alex-test/fast-…` 可指定本工作树同提交保留程序，摘要或提交不符会停止 | 独立的 `.alex-test/webkit-*/report/index.html` 和 `flows.json`。检查全部项目和编号，仅证明 WebKit 引擎及模拟视口 |
| `make regression-ui`、`make regression-feishu` | 全部页面、飞书协议替身，分别用于排障 | 回归目录中的 `local/` 或 `feishu.log` |
| `make regression`、`make regression-mbp` | 完整离线回归。本机负载超过核数的一半，或发布检查正在跑时不会开始，加 `ALEX_REGRESSION_BUSY_OK=1` 照跑。后者在安装依赖后将同一程序和测试快照传到第二台同平台 Mac，两机并行运行全部浏览器用例，任一失败都会使回归失败 | `.alex-test/regression-*/`，双机对照 `build.log` 与 `mbp.log` 中的提交与二进制摘要 |
| `make ci-result` | 读取 GitHub 对当前推送提交的结果 | 输出首轮与总耗时、失败任务、首轮链接和复验建议。只读，不会触发重跑 |

定向复验并行运行 Go 和页面检查，任一方失败都保留另一方的结果。查看 `timings.json` 可核对各自耗时、退出码和总耗时。Playwright 读取一次性失败清单，报告器和复验命令分别核对 ID。漏测、额外用例、重复、入口错配、跳过及失败后重试通过都不能算通过。原记录缺失且无法确认范围时停止复验，并指出缺项。

有 Linux 回执时，先分别核对两个系统的 Go 结果，再把失败用例合并到本机复验计划。两端都失败的同一顶层用例只在本机跑一次，仍逐一核对失败的子场景。原 Linux 的失败保存在 `plan.json` 的 `linux_pending` 中。本机通过但 Linux 待复验时，脚本退出码为 3，`make` 会报告非零。后续本机定向复验继续保留这一状态，Linux 结果请从同提交的独立验证中读取。原 Linux 为 `not_run` 时单独提示未运行。

#### 在原 MBP 复验

原 `build.log` 和 `mbp.log` 的版本、提交与程序摘要须一致，以 `mbp/flows.json` 的完整失败清单为准。默认先核对本工作树保留的原程序，不匹配时从当前工作树构建。显式指定的 `REUSE_FROM` 必须通过同一干净提交和程序摘要校验。复验仍通过 `ALEX_MBP_HOST` 指定的现有连接执行，校验目标主机名与原记录一致且不同于本机，主机改名后需重新做双机验收。

计划分别记录原程序和复验程序的身份。只有远端进程正常结束、本轮执行标记和程序摘要匹配、`scope=selected` 且原失败 ID 和入口逐项一次通过，才报告 MBP 定向通过。工作树未提交的改动会标记 `-dirty`。原回执保持不变，发布仍取同一候选的完整双机验收。

#### 单独复验 Linux 失败的 Go 用例

`make regression-failed-linux` 从原始 `result.json`、`gates.json` 和 `go-events.jsonl` 核对 Linux 的失败范围。只向 Go 传递校验过的包名和顶层名。子用例名按原文逐项核对，包括上次通过的同级场景。若父项或子项消失、重复、跳过，或者测试包、容器没有正常退出，复验就会失败。不会从本机的定向计划反查路径，也不会修改早先的待验标记。

复验使用当前工作树的独立快照，包含未忽略的新文件，排除 Git 元数据和回归证据。容器禁用网络，使用普通用户、只读源码和本机已缓存的 Go 依赖，复用 Linux 编译缓存，开启竞态检测并禁用测试结果缓存。命令只检查已有服务与对应 Go 版本的本地镜像，不启停服务、不拉取镜像。缺少依赖时请核对缓存。

在新目录里查看 `plan.json` 的原提交、当前提交、快照摘要和用例清单。未提交的改动标为 `-dirty`。`go.log` 保留原始输出，`go-events.jsonl` 记录终态，`container.log` 保存容器诊断。脚本通过时返回 0，复验失败返回 1，输入回执无法使用返回 2，执行条件未满足或原发布程序、离线评测仍待核对时返回 3。`make` 只保证非零表示未通过。复验目录创建后可在 `timings.json` 查看脚本、容器及各 Go 包的退出码。

完整回归在终端显示各端的失败位置和进度。各项检查的原始输出仍在同名日志中。用 `UX_FAILED` 定位执行失败，用 `UX_MISSING` 定位未执行或清单不符，用 `INFRA` 定位浏览器环境故障。

### GitHub 的选测和失败重跑

`check` 执行格式、Go 静态检查和浏览器门禁自检。`program` 同时构建前端和 Linux 程序、跑离线评测与启动探针，记录可执行文件摘要和 Playwright 各入口的实际用例编号。它与已有的 Hub 竞态编译、其余 Go 包检查可以并行。

浏览器固定覆盖 `tests/ux/fast.py` 的 `CI` 集合。和 PR 基准或 `main` 相比，所有直接改过的页面测试文件都会入选，再按产品源码补充关联用例。无法取得变更基准时，保留全部页面检查。已删除或改名的文件须先核清，不能静默丢弃。定制的项目检查命令只能在支持隔离执行的 Mac 上运行。Linux 要核实拒绝执行、仓库未提交，再改用内置 Go 检查验证失败、修复和提交。

`browser` 按文件分组，一至五组。相同文件的各个入口在同一组。`browser-costs.json` 只包含测试文件名和整数权重，初值是 3.0.2264 两机同构建通过的文件内累计时间，取两机平均后每五秒算一个单位并向上取整。新文件未有数据时给五个单位。每约 180 个单位增加一组，较重的文件先放入当前最轻的组。权重只影响分组，不影响执行集合。Linux 主机的实际耗时需另测。

每组运行前核对提交号、清单摘要、程序摘要和程序内版本。成功和失败都保留独立的 `browser-proof-*` 回执一天，失败的尝试再单独保留 `browser-retry-*`。只传计划、耗时和用例结果，不传截图、视频、浏览器轨迹或临时数据库。只重跑失败作业时沿用同一轮已有的程序和成功回执。下载失败回执后，可以把 `FROM` 指向其中包含 `plan.json` 的目录做本机复验。

`gates` 核对每一组用例编号、所属文件、项目入口、唯一性、一次通过和进程退出码。缺失、额外、跳过、错组、首败重试通过和混入旧记录都不能过关。Go 检查同样按分片收齐。即使前置作业失败，汇总仍检查可用回执和所有依赖的状态。日常选测不替代同提交的正式发布验收。

### 额度等待与巡检

- `limits.spec.js` 两种宽度的前后任务和 `uncommitted.spec.js` 的排队修改，由替身报告 20 秒后恢复额度。调度器使用真实时钟。恢复前检查等待原因、下一次检查时刻、未提交的副本，恢复后核对续办次数、结果、提交数和无审批。
- `patrol.spec.js` 从本人域名的「运行」进入，核对最近一次失败的消息编号。两个标签页同时确认时只能保存同一个事项和初版验收条件。重启后核对事项与原对话归属，没有下发任务、审批或新消息。收起提醒不应影响进行中的工作。
- 失败次数与涉及的对话数分开计算。记录来源为设备报告，跳过停止、限流、余额或额度耗尽，过滤已撤回、归档、外域和不再属于本人的私聊。旧库仅识别带来源证明的旧格式。日志序号按设备和会话核对，不能只凭错误内容相同就丢弃多次真实失败。
- 保存时保留当时的次数和对话数。后续窗口只统计仍可查看的记录。任务状态、归档、接入变化都会影响统计，不能凭数字下降推断某个修复已生效。部署后的验证须从真实生效时间开始。

`make ci-result` 只读 `main-next` 上已有的运行。若失败作业没有执行任何步骤，会先查 GitHub 对应作业的注解。明确遇到账单限制时保留失败结论和同轮实际失败，提示账号所有者核对付款状态与支出上限，停止建议重跑。缺少与当前提交对应的浏览器程序或某一份成功分组的回执时，先定位能补齐它的上游作业，能定位时输出单项重跑建议。历史记录过了一天只提示可能过期，不据此认定丢失。状态变化及持续等待时每五分钟报告最近一次查询的状态。只读等待上限为 75 分钟，覆盖 20 分钟构建、45 分钟检查、5 分钟汇总的最长作业链及排队余量。到期仍无结果时输出未确认，工作流自身的时限保持不变。

### 怎样决定要跑哪些检查

先列出改动可能破坏的行为，再选最小的验证范围。只有 CI 脚本变动时，先用正常和故障输入检查选择器、分片和汇总。涉及页面夹具时，再运行该夹具的相关场景。共享模块影响不明时应扩大验证范围，说明还有哪些影响无法排除。主线和发布所需的完整检查保持不变。CI 专项入口仅供本地开发，不会改变 GitHub 上的触发条件。

比较两轮效率时，用相同事件、平台、测试 ID 和断言范围，注明缓存冷热及并发差异。分开列出排队、等待整轮结果的时间、各作业占用机器的累计时间和失败复验的额外时间。优先处理拖住整轮结束的任务。减少构建次数的收益要扣除上传、下载和等待前置作业的成本。验收时同时注入失败、漏项、重复和异常跳过，确认汇总仍能拒绝。

这些取舍参考了 [StarSling 的测试选择](https://starsling.dev/ci-playbooks/techniques/select-affected-tests)、[分片均衡](https://starsling.dev/ci-playbooks/techniques/balance-test-shards)、[并发测量](https://starsling.dev/ci-playbooks/techniques/tune-test-workers) 和 [GitHub Actions 效率报告指南](https://github.com/github/awesome-copilot/blob/main/skills/github-actions-efficiency/references/reporting.md)。

### 调度与复现

- 页面失败先复验失败 ID 和原入口。当需要覆盖同文件其他用例时加 `RETRY_FILES=1`。Go 子测试失败时从顶层测试复验，保留初始化和清理，并逐一核对失败子测试的完整路径。若上轮计划包含浏览器检查却缺少浏览器回执，不能只跑 Go 就算复验成功。用例改名、缺失或仅跳过时不能报通过。遇到编译错误、进程中断或缺失清单，先核对原日志。静态检查、Linux、飞书独立协议、评测及双机验收仍各自核对。
- 定向检查同时做四件事：CI 专项检查、Go、页面，改了 Go 时还有静态检查（本机没装 golangci-lint 就跳过，由 GitHub 查）。静态检查没过不复验，改好后从头再跑。`internal/hub` 只编译一次测试程序，用例按 `hub-costs.json` 分给 4 个进程，和完整回归用同一套分法；其他包在旁边一个接一个跑。复验时没过的用例合在一个进程里一个接一个跑。不给用例加 `t.Parallel`，因为语言等设置是整个进程共用的。本机的程序编好就开始页面测试，其他平台的程序在旁边编，编不成照样算没过，见 `platforms.log`。这时不能只复验没过的页面：复验用的是已编好的本机程序，补不上其他平台，改好后要从头再跑。整轮用低优先级运行，正式站和上面的任务也在这台机器上。
- 定向检查的页面用例在 10 核以上的电脑上同时跑 8 个，同一文件里的也并行；开跑前 1 分钟负载超过 12 就只跑 4 个。首次跑不录像、不留轨迹，只留失败截图；复验时才录。想首次就录，设 `ALEX_UX_RECORD=1`。三项分别是 `fast.py` 里的 `PAGE_WORKERS`（连同 `BUSY_LOAD`）、`WITHIN_A_FILE` 和 `RECORD_FIRST_RUN`，可以单独改回。GitHub 上仍同时跑 2 个、照常录像，完整回归、分片和 WebKit 也不变。
- 某个文件的条数少于 `required.js` 里登记的，定向检查在第一条用例开始时就停下，不等全部跑完。`flows.json` 写 `not_started`，`missing` 列出文件，不能拿来复验。有意减少用例时，同一次提交里改登记的条数。完整回归和按编号复验仍在最后核对。
- 上一批没过的用例，下一批不管是谁的改动都该再查一遍。`ALEX_CHECK_ALSO` 写上它们，空格分隔，每项是 `x.spec.js` 或 `./internal/node:TestName`，加在按改动选出的之外。只有带 `--since` 的快速上线读它；写的东西已经不在时打印一行，不算失败。
- 结束时分别写出选中几个、有结果的几个。Go 用例没有结果算没过。失败时打印单独重跑的命令，`GO_BATCH_FAILED` 一行列出同一进程里的全部用例，用来排查互相影响。
- 有几条检查看的是全部源码，不属于某个文件：改了 `web/src` 或 `internal` 就跑整个 `internal/archtest`（分层、事件名、体量），改了样式就加跑 `style-cost`，改了发布脚本就在临时站点上试几次发布。它们加在原来的选择之上。`web/scripts` 的检查是网页构建的第一步，不过就构建不出来。
- 本机定向检查在同一工作树保留最近一次成功构建的前端静态文件。先对新快照的全部 Web 源文件、锁文件、构建脚本、运行时和构建参数计算摘要。命中时校验完整产物后复制到独立快照，仍以当前提交和源代码构建 Go 程序。缓存损坏或输入变化时重新安装依赖并构建，`ALEX_REBUILD_WEB=1` 可强制重建。完整回归、GitHub 和发版不会读取这份缓存。
- 完整回归和定向检查启动时，清理本工作树 `.alex-test/` 中超过 48 小时未更新的标准运行目录里的截图、录像、压缩包、报告资源、工作快照和构建程序。保留日志、JSON 和 JSONL，跳过仍在运行的任务、当前复验或复用的来源、符号链接及自定义输出目录。要长期留存图片或程序，请在到期前另存。过期构建不可复用时重新构建。
- 同一工作树可复用保留的构建。完整或定向运行时，`ALEX_KEEP_TEST_BUILD=1` 可将本地构建保存在当次证据目录。后续 `make regression-fast` 或 `make regression-failed` 可加 `REUSE_FROM=.alex-test/fast-…`，复验也会默认核对原证据目录。条件包括工作树干净、提交与构建记录一致、程序摘要和 Go 内嵌的版本与模块匹配。条件不符时从当前代码重建。定向结果均写入独立目录，不能把前一轮通过的部分和新结果拼成一次正式验收。
- 正式和定向浏览器检查在隔离进程中先检查 Chromium 能否连续刷新两帧、点击按钮并截图。第一次失败后换一个新进程复核，仍失败时输出 `INFRA`、标明本轮不完整并返回非零。业务用例没有自动重试。
- GitHub 的 `check`、`rest` 和 `hub-build` 并行开始。四个 Hub 分片从同一轮获取 `go test -race -c` 生成的测试程序，每台执行前核对提交、Go 版本和 SHA-256。每个分片单独从源码枚举用例。Go 失败时立即写出已有事件并输出 `GO_FAILED`，有断言位置时附文件名与行号，继续收集其他结果。
- GitHub 每个分片有一份供汇总使用的 `events-*` 记录，手动重跑时仅更新对应分片。失败轮次还保留单独的 `failed-*` 记录。汇总只接受六份 Hub 记录和一份其余包记录，缺失时失败，不用旧记录补齐。各作业状态与完整用例清单都必须通过。检查用的程序和原始记录保留一天，过期后若缺少依赖，需要重新生成整轮证据。

- 同一合并请求只保留最新一轮 GitHub 检查。`main-next` 每个推送各自保留，发布和快进 `main` 时按实际提交查证。
- 双机浏览器回归按用例编号核对完整集合，允许顺序不同。相同数量但编号不同、缺少编号、重复或重试通过都会使回归失败。检查结果在每台机器的 `flows.json`，失败时先按文件和行号找对应的录像及轨迹。

- 离线回归、定向检查和 `make test` 会清除 `tests/ux/offline-vars.txt` 中列出的真实考试、实例与手动分片参数。显式 `make e2e-live` 只在真实执行器阶段开启 `ALEX_LIVE_CLI`。真实模型考试仍按各自的说明单独运行。
- 需要手动分片时，直接给 Playwright 传 `UX_SHARD=1/2` 和 `UX_SHARD=2/2`，收齐两份 blob 后再用 `playwright merge-reports` 合并并交给同一个报告器核对。完整回归要求每台参与的机器都有非空的 `scope=full` 回执，每例只运行一次且通过。定向回执和单独的分片不能代替它。
- 页面使用锁定的 Playwright 版本和固定的 `--shuffle=alex-v1`。`uncommitted`、`reconnect`、`owner-rows`、`timeline-place` 将同文件内独立用例交给多个 worker。每条仍独占临时目录、Hub 和设备。视频与过程帧证据照旧。故障先查 `flows.json` 中的入口、文件、行号和耗时，再看同目录 HTML 报告、截图与 trace。用上表的文件选择复查，保留原失败记录。
- 完整浏览器回归的 `hosted` 和 `uncommitted` 用例共享一次 Go 测试框架的预编译。每台机器在本轮空白临时目录中以 `GOPROXY=off` 和 `go test -c` 生成缓存，每个用例复制到自己的临时目录中使用。保留执行时的 `go test -count=1`。缓存不含真实项目、访问凭据或测试结果，不从本机用户缓存取文件。
- Go 先列出当前源代码中的顶层测试，再以编译后的名单分配 Hub 工作。先分 GitHub 机器，再在机器内按负载分进程，外层分片与机器 CPU 数无关。历史只影响顺序，新增测试照常执行。Go 任一进程退出异常、清单有漏项、同一顶层测试多次结束、非预期跳过或门禁缺失都会失败。按 `go.log` 的测试名定位 `go-events.jsonl`，复查可用 `go test -race -count=1 ./internal/hub -run '^TestName$'`。
- 单机跑完整 Hub 时，按并发数的四倍分批，历史用时用于均衡各批的工作量。例如并发为 5 时，最多分成 20 批，每次最多跑 5 批。完成一批即可接下一批，每批独立保留 30 分钟超时。某批失败后其余批次继续，汇总时逐项核对缺失、重复与失败。GitHub 先按六台机器分摊，每台 4 核只同时跑 3 个进程，各机再按并发数的五倍分小批，空闲进程可继续领取下一批，不提高同时运行的进程上限。
- `hub-costs.json` 仅保存慢测试的相对权重。要更新时使用一轮或多轮完整、Hub 通过的本机 `go-events.jsonl`，运行 `python3 tests/ux/go-names.py costs 路径... > /tmp/alex-hub-weights.json`，核对只有测试名称和相对权重，再替换仓库中的权重文件。不要提交原始日志。测试名过期不会改变运行范围。


### 双机并发与超时验证

`make regression-mbp` 保持两台机器独立跑完整浏览器清单。Linux 容器仍在运行时，主机在线核数至少 18 且物理内存至少 32 GiB 时采用 5 个浏览器 worker。高核数机器可用 `ALEX_UX_LOW_LOAD=1 make regression-mbp` 降为 4 个。核数不足或不能确认时沿用 25% 的保守配额。每轮的 `local.log` 首行记录实际选择。单机和第二台 Mac 的并发规则不变。

断网验证使用真实回环 Hub 和 HTTPS 代理。浏览器通过 Playwright 时钟验证静默、退避和请求超时的前后边界，保留代理收到请求、失败次数、恢复后的成功响应和页面状态断言。设备接力另有真实等待的域名用例，检查只等待一次并仅派发一次。
