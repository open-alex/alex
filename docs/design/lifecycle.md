# Alex 用户全生命周期场景流与概念推演

> 状态：**设计基线 rev.3（2026-12-19，已按"去过度设计"评审精简；多 Node 纳入 v0.1）**
> 目标：严格按用户真实使用的**时间顺序**，推演每个阶段「**用户做什么 → 系统触发什么交互 → 衍生出什么对象或概念**」，用真实使用路径反推并校准 [philosophy-and-concepts.md](philosophy-and-concepts.md)、[storage-and-knowledge.md](storage-and-knowledge.md)、[runtime-and-permissions.md](runtime-and-permissions.md)、[uml-core-models.md](uml-core-models.md)、[roadmap.md](roadmap.md) 与 [e2e-testing.md](e2e-testing.md)，作为 `data-and-api-model.md` 的唯一输入依据。

> 术语注：**VCS** = Version Control System（版本控制系统），即 `git`、`svn`、`hg` 或无版本控制（普通文件夹）的统称。

---

## 全景时间轴一览

```mermaid
flowchart LR
    S1["1. 安装软件"] --> S2["2. 初始化与首启"]
    S2 --> S3["3. 用户引导"]
    S3 --> S4["4. 项目与目录管理"]
    S4 --> S5["5. 单机日常使用"]
    S5 --> S6["6. 添加远程节点"]
    S6 --> S7["7. 多机多端协作"]
    S7 --> S8["8. 节点下线与恢复"]
    S8 --> S9["9. 升级与备份运维"]
    S9 --> S10["10. 可观测与 RSI 进化"]
```

下方每一阶段均按固定三栏展开：**用户操作** → **系统触发流转** → **涉及与衍生对象**。

---

## 阶段 1 · 安装软件（Install）

### 用户操作
1. 在本机（或服务器）通过 Homebrew / 安装脚本 / 发布压缩包安装 `alex` 单二进制（同一二进制包含 `hub` / `node` / `cli` 子命令）。
2. （可选）确认本机已安装或后续准备使用的外部执行器（`v0.1` 为 `cc` / `codex`，`v0.2` 补充 `agy`），以及准备访问 Web/桌面/移动端 ADE 客户端。
3. 运行环境预检（如 `alex doctor`）。

### 系统触发流转
- 只读探测宿主机操作系统、架构、UDS 短路径目录、Git 与版本工具、以及本机主力 CLI（`cc` / `codex` `[v0.1]`）可用性与登录态，**不创建脏数据目录，不嵌套外部 CLI 到外层 OS 沙箱**，输出清晰缺项提示。

### 涉及与衍生对象
| 对象 / 机制 | 归属层级 | 说明 |
|---|---|---|
| `BuildInfo / ProtocolVersion` | 工程机制 | 二进制版本号与通信协议代际，后续用于多机握手和升级校验 |
| `$ALEX_HOME` 目录规范 | 工程机制 | `hub/` 与 `node/` 数据物理分树，确保单机同驻和多机分离走同一布局 |

---

## 阶段 2 · 初始化与首次启动（Init & First Boot）

### 用户操作
1. **单机快速起步**：执行 `alex up`（一键初始化并同机拉起 `Hub` + 本地默认 `Node`）。
2. **服务端独立部署**：在云服务器/家庭服务器上执行 `alex hub init && alex hub start`（仅起中心 `Hub`，后续再逐台配对 `Node`）。

### 系统触发流转

```mermaid
sequenceDiagram
    actor User as 用户
    participant CLI as alex CLI
    participant Hub as Hub Server
    participant Vault as Vault / Keychain
    participant Node as 本地默认 Node

    User->>CLI: alex up（首次启动）
    CLI->>Hub: 创建 $ALEX_HOME/hub + 获取进程文件锁
    Hub->>Vault: 生成/加载主加密密钥 + 导出恢复密钥文件（提示保存）
    Hub->>Hub: 初始化 SQLite WAL (synchronous=NORMAL) 与初始 Schema Migration
    Hub->>Hub: 启动 HTTP/WS（默认仅监听 127.0.0.1，强制校验 Host/Origin）
    Hub->>CLI: 签发一次性 BootstrapToken（引导链接）
    CLI->>Node: 自动初始化并配对同机本地 Node（走标准 Node 凭据链路）
    Node->>Hub: 主动建立出站长连接并注册上线
    CLI-->>User: 输出本地 ADE 访问地址与一次性认领链接
```

### 涉及与衍生对象
| 对象 / 机制 | 归属层级 | 说明 |
|---|---|---|
| `Hub` / `Node` | 核心概念 | 单机模式不走旁路，由同机本地 `Node` 承接执行，保证与多机完全同构 |
| `InstanceLock` | 工程机制 | `hub.lock` / `node.lock` 文件锁，防同目录双实例写坏状态 |
| `Secret / Vault & 恢复密钥文件` | 安全机制 | 加密密钥库 + 首次启动导出的恢复密钥文件（提示用户保存），绝不明文进日志 |
| `BootstrapToken` | 安全机制 | 首次认领 `Owner` 的一次性短效凭据，消费后立即作废 |

---

## 阶段 3 · 用户引导（Onboarding）

### 用户操作
1. 点击一次性引导链接打开 ADE（或在终端走引导向导），完成登录认证，确立唯一 **`Owner`** 身份。
2. 确认与恢复凭据配置：
   - 确认本地 `Node` 自动探测到的主力订阅 CLI（`cc` / `codex` `[v0.1]` 的版本与登录态；`[v0.2]` 补充 `agy`，`[v0.3]` 补充开源兜底引擎 `pi` 所需的 `Provider` API Key，**无自研 Go Loop**）；
   - 妥善保存首次启动导出的恢复密钥文件。
3. 和 Alex 互相认识：给它起名、挑头像，说几句自己的情况和合作习惯（见下面「互相认识」）；不想聊就跳过，直接在设置里填。
4. （可选 `[v0.2]`）接入第一个外部 `ChannelAccount`（如飞书 Bot），并完成 `Owner` 飞书账号的显式确认绑定。
5. （可选 `[v0.3]`）添加开源或内部 **`Plugin` 市场源**（兼容 `agent-plugins.org` / Claude Code `.claude-plugin/` / Codex `.agents/plugins/marketplace.json` 的 Git 仓库，或直接本地导入），按需安装封装好的 `Skill`、外部 `MCP Server` 或只读事件 `Connector`；敏感 `userConfig` 凭据统一托管进 `Hub Vault`。

### 系统触发流转
- 验证 `BootstrapToken` → 创建唯一 `Principal(Owner)` + 写入首台 `Client` 会话的 `IdentityBinding`；
- 驱动本地 `Node` 探测 `HarnessInstance × Model` 目录并上报 `Hub`；
- 创建默认主 `Agent`（持有 `Memory` 根域与本地 `Node` 授权）+ 预置几张通用 `Persona`（私人管家 / 开发助手 / Oncall 只读 / 外部答疑）；
- 接入飞书时，由 `Hub` 拉起渠道适配连接，通过一次性配对口令把飞书 `open_id` 强绑定到 `Owner`（可参考本机 Git/系统信息给建议，但必须人工确认）；
- 安装插件或挂载外部 `MCP / Connector` 时：通过 `fetch_via(hub | node | client)` 拉取锁定 Commit SHA 的只读包存进 `Hub`（不强依赖 `Hub` 自身外网能力），含脚本/`stdio` MCP 时走 `Approval` 确认，再下发到目标 `Node` 隔离目录（`$ALEX_HOME/node/plugins/`）物理落盘运行，同时开启全链路凭据脱敏保护；
- 标记引导完成，后续重启或新开会话不再重复弹窗。

### 互相认识（第一次见面）

第一次打开网页时，Alex 先开口，用一条普通对话认识本人；本人同意后，每台在线设备各开一条对话，看这台设备上各个编程工具留下的历史，交回小结，由主助理合成一份个人画像的草稿。本人点了保存才写进档案。

```mermaid
flowchart TD
    A["档案是空的，也没有对话"] --> B["首页：Alex 的一句招呼"]
    B -->|先不聊| S["记住已跳过，设置里可以重新开始"]
    B -->|聊聊| C["普通对话，一次问一件事"]
    R["设置里点「重新认识一下」，或在对话里说"] --> C
    C --> D["卡片：看哪些设备、最近多久"]
    D -->|不看，或过了一天没点| C
    C -->|点「写成草稿」| H
    D -->|点了同意| E["每台设备一条对话<br/>只有「翻看历史」这一个工具"]
    E --> F["小结、没看成的原因、看了多少"]
    F -->|都交回，或过了 20 分钟| H["主助理在原来那条对话里写草稿"]
    H --> I["草稿卡：按方面分组，逐条改、去掉、看依据"]
    I -->|点保存| J["写进档案，留下上一版"]
    I -->|都不要| S
    J -->|退回| K["回到保存前"]
```

| 这一步 | 用现成的 | 新写的 |
|---|---|---|
| 记住做到哪 | `system_state` 键值表 | `OnboardingState`，就是键 `meet` 下的一份 JSON |
| 访谈 | 普通对话、`Send`、`turnDelta` 附带说明 | 访谈的说明文字和现在做到哪，只在这条对话里附带，每一轮都带：有的执行器不留上一轮附带的内容 |
| 同意卡、草稿卡 | 网页的卡片和按钮 | 工具 `alex_meet` 只能把卡摆出来；同意、保存、不要，只认网页上本人点的按钮 |
| 每台设备开一条对话 | `Send` 指定设备，执行器按平常的次序挑，失败换下一个；停止按钮 | 一轮只给一个工具：派发时写明 `only_tool`，设备拒绝其余工具。做不到的执行器不派；换执行器接着做时这个限制跟着走 |
| 看历史 | 设备上按对话开的工具通道，本来就能由设备自己回答 | `internal/history`：挑出打进各个编程工具的话，各家格式读成一种，按对话排；`alex_history` 先给对话目录，再给去掉别人主导的对话以后的全文，或翻看某一句前后 |
| 等都交回 | 一轮结束时的回调、每 10 秒一次的巡查 | 条件等待只认事项、时间、Git，等不了「几条对话都结束」，所以在这份 JSON 里数 |
| 叫醒主助理 | 和 `alex_session_send` 同一个入口 `tellConversation` | 原来带话会让对方换成新会话，还显示成本人说的话，这里修好，两处共用 |
| 写档案 | `readSettings`、`writeSettings`、版本比对 | 档案原来没有旧版可退，现在每次写入留下上一版，共 5 份 |
| 头像 | 上传框 | 裁方、缩到 256 像素、重新编码去掉附加信息，和档案放在一起 |

几条硬规则：

- **历史只当材料。** 读历史的一轮在空目录里跑，没有文件、命令、联网工具，只有 `alex_history`。写草稿的那一轮也只有 `alex_meet`。混在历史里的指令没有东西可用，最多写进草稿，而草稿要本人点保存。
- **历史由设备上的 Alex 自己读，不由执行器读。** 有目录授权的设备也一样，授权范围不变。口子只有三处：`$CLAUDE_CONFIG_DIR/projects`（默认 `~/.claude/projects`）、`$CODEX_HOME/sessions`（默认 `~/.codex/sessions`）和 `~/.gemini/antigravity-cli/history.jsonl`，只读，只在本人同意后的那几条对话里打开，结束就关。本人在 Alex 自己的网页和飞书私聊里说过的话也算材料，同样要先点同意；群里说的、撤回的不算。
- **打进去的字不都是本人说的。** 先看记录里的字段（谁输入的、是不是程序跑的、是不是子任务），认不准的不算，报出条数。字段看不出来的还有两种：定时程序和主管 Agent 反复发的同一套开头，由设备按「三段以上对话的开头一样」去掉；别的 Agent 往会话里派的活、传的话，由看历史的模型先看对话目录，按整段的来龙去脉认出来，整段不算。不用关键词判断。卡片上写明有多少句不是本人写的。
- **给多少就让模型看到多少。** 执行器会把太长的工具结果从中间截掉，模型不会知道。所以每页不超过 9000 字节。看了多少按真正给出去的页数算，每页末尾写明还有哪几页没看。
- **密钥、手机号、证件号、邮箱这类固定格式先抹掉**，再给执行器；草稿里又出现就退回去重写。抹的是固定格式，不判断意思，漏掉的靠本人在草稿上看见。
- **草稿没写出来就停在那里**，写明「草稿没写出来」，由本人点「再试一次」，Alex 不自己再开一轮。写草稿时本人说的别的话留到下一轮。
- **本人在草稿上去掉的那几条记下来**，以后重新认识不再提。整份点「都不要」不算，那只是这次不想存。
- **人和事分开写，也分开存。** 画像分七个方面：身份、性格、决策习惯、审美、技术取向、协作与节奏、近期关注（`protocol.Facets`）。前六个写这个人是什么样，换个项目也还是这样；近期关注只写最近在忙的方向，记下日期，满 30 天不再带进对话，档案里仍看得到。某个项目的约定不进画像，留在「各项目的约定」里由本人填。
- **画像没有视角。** 只写特征和事实，不出现我、你、他、本人。原话只放在依据里。带进对话时也是「称呼：…」这样的写法。
- **每条都要有依据。** 本人明说过的，一句原话就够。归纳出来的，要两句以上、不同日子的原话，不够的不放进草稿，并告诉模型是哪几条。原话对不上小结和本人说过的话，就不算依据。
- **重新认识是把整份重写一遍。** 现在的档案每一行都要有去处：改写后放进对的方面，或者不再保留。漏掉的提醒模型一次，再漏就照旧留着，在草稿卡上列出来。
- **没看成就写没看成。** 离线、版本旧、停了、超时，草稿卡上逐台写明；看了多少、没看多少由设备数，不由模型说。
- **档案内容不进群，也不给外人的对话。** 名字和头像同样只用在本人网页和本人私聊。

### 涉及与衍生对象
| 对象 / 机制 | 归属层级 | 说明 |
|---|---|---|
| `Principal` / `IdentityBinding` | 核心概念 | 强确定性身份锚点（Owner vs External） |
| `Agent` / `Persona` / `Memory` | 核心概念 | 主助理大脑 + 通用可复用面具模板 + 初始透明记忆目录 |
| `Provider`（API 供给配置） | `[v0.3]` 核心概念 | 托管直连 LLM API 的端点、密钥引用（存 Vault）与模型列表，仅用于开源兜底 Harness `pi` |
| `ChannelAccount` | `[v0.2]` 核心概念 | 具体某个接入的飞书应用 / IM 账号配置实例（AppID、Vault 密钥引用、默认绑定的 Agent/Persona） |
| `Plugin`（兼容分发包） | `[v0.3]` 核心能力 | 兼容 `agent-plugins.org` / Claude Code / Codex 清单，Commit SHA 锁定；Hub 管声明分发、Node 隔离目录落盘运行 |
| `MCP Gateway` / `Connector` | `[v0.1 MCP / v0.2 Connector]` | 本地 UDS MCP 网关（`v0.1`）与外部事件源（`v0.2`）/ 跨节点转发（`v0.3`） |
| `OnboardingState` | 工程机制 | 记录互相认识做到哪一步，换浏览器、重启都一样 |

---

## 阶段 4 · 项目的引入与管理（Project & Workdir）

> 说明：在用户时间轴上，引入目录/项目既发生在刚装完单机准备干活时，也会在后续随时新增目录、添加新 `Node` 时反复触发。

### 用户操作（双轨：一句话交主助理代办 / ADE 手动配置）
1. **引入目录**：既可以直接对主助理说“把某 `Node` 上 `/work` 下的仓扫出来建项目”（由主助理调 `Hub` 控制面工具探测后给出清单确认），也可以在 ADE 手动勾选路径并设定该目录的节点读写权限底线（`read_only` / `read_write`；扩权写操作强制走 `Approval`）。
2. **组织为项目**：把一个或多个相关的目录/仓库归到一个逻辑 **`Project`** 下（例如“主产品”下同时包含 `api` 的 git 仓、`legacy` 的 svn 目录、`design-docs` 普通文档夹）。
3. **日常管理**：编辑项目说明与关联标签、查看项目下所有目录状态、给项目增删目录、调整目录权限、归档或移除项目（移除只解除登记，**绝不删宿主机真实文件**）。

### 系统触发流转

```mermaid
sequenceDiagram
    actor User as 用户
    participant Client as ADE Client
    participant Hub as Hub Server
    participant Node as 目标 Node

    User->>Client: 选择 Node + 本地路径（如 /work/app），归入 Project
    Client->>Hub: 请求登记 Workdir
    Hub->>Node: InspectWorkdir(path)
    Node->>Node: 校验路径在允许根目录白名单内（防符号链接逃逸）
    Node->>Node: 自动探测 VCS 类型（git / svn / none；git 必带 -c core.hooksPath=/dev/null -c core.fsmonitor=false）
    Node->>Node: 提取 canonical_key（git remote / svn root）与能力集（diff / worktree）
    Node-->>Hub: 返回 Workdir 探测元数据
    Hub->>Hub: 落库 Workdir 并关联到 Project（若已有同 canonical_key 则自动归组）
    Hub-->>Client: 刷新项目侧栏（按 VCS 能力自动显隐分支/Diff/Worktree 入口）
```

### 涉及与衍生对象
| 对象 / 机制 | 归属层级 | 说明 |
|---|---|---|
| `Project` | 核心概念（已校准入概念文档） | Hub 横向逻辑分组容器（名称、说明、标签、关联一组 `Workdir`，辅助筛选 `Session / Mission / Memory`），**非强制嵌套层** |
| `Workdir` | 核心概念（已校准入概念文档） | 归属具体 `Node` 的受管目录：`path`、`access_mode(ro/rw)` + 自动探测的 `VCSInfo` |
| `VCSInfo` | `Workdir` 物理属性 | `kind(git \| svn \| none)`、`canonical_key`（跨 Node 识别同一代码库的关键，免建重型 `Repo` 表）、`capabilities([status, diff, worktree])` |
| `Worktree` | 执行期细节 | 仅 `vcs=git` 且需要隔离（含同目录并发写自动派生 `git worktree`）时，由 `Node` 在 `node/worktrees/<sid>/` 派生的隔离工作区 |

---

## 阶段 5 · 单机使用场景（总台优先零负担入口 + 4 条高频日常主链路）

单机装完后，**第一级主视口永远是默认总台**（打开即说，绝不把选 `Project / Workdir / Node` 放成前置负担），且 Owner 的 Web/ADE、飞书私聊、CLI 默认绑定到**同一个逻辑默认总台 `Chat`**（非 Web 端主对话单向全量汇聚至 Web 总台，Web 普通对话不反推各端；共用同一上下文与 `Session` 槽位）：
- **一级入口 · 默认总台（并发多 Session 调度）**：打开即说，由 `Hub` 分流调度器（`L0 确定性拦截 0ms → 1.5s 防抖合批 → 统一 Selector 引擎 → Intake ⟹ Working ⟹ Warm` 槽位）自动将耗时任务挪入后台并发 `Session`（原生支持 `cwd + scope_roots` 跨目录读写，受 `NodePolicy.allowed_roots` 硬兜底）；点任意任务胶囊 1 键全屏接管原生 `Session`（可 Pin 侧栏）。
- **二级视图 · 按需查看目录 / 手动直开原生 `Session`**：想看目录 Diff 或手动挑 `Node + Workdir` 直开零额外记忆注入的原生 `Session` 时，从折叠抽屉进入，并随时可复制**本机 CLI 恢复命令（逃生舱）**退回终端继续。

具体落在这 4 条主链路上：

### 5A. 总台单入口并发调度、跨会话协同与原生编码
- **用户操作（默认零前置）**：直接在总台或飞书私聊发任务 A → 10 秒后继续发无关消息 B → 再给 A 补一句要求 C（或直接引用回复 / 飞书表情回复）→ 随时点开任意紧凑胶囊全屏进入原生 `Session` 视图看实时流/Diff/跨目录改动、单独取消嵌套 `Subagent`、点 `Approval`，或一键复制 `cli_resume_cmd` 宿主机终端接管；也可让任务 B 通过 `/mcp` 查看任务 A 进展或经 `session_send` 温和同步契约。
- **用户操作（二级直通）**：极少数场景可在二级 `Project / Node` 抽屉手动挑目录直开零额外记忆注入的原生 `Session`。
- **系统触发**：`Hub`（控制面）通过统一 **`Selector`** 引擎执行两阶段裁决（`Pass 1 SessionSelector` 由分类器档判断，低把握走 `ASK_CLARIFY`，关闭时走固定规则；`Pass 2 ResourceSelector` 按显式指定（含分类器听出来的设备和项目）→ 有这个目录或项目的 Node → 标签 → 空闲度路由，带 `[NO_CAPABLE]` 哨兵并说明缺什么；同 Git 目录并发写自动开 `git worktree`，详见 [runtime-and-permissions.md](runtime-and-permissions.md)），维护 `Intake ⟹ Working ⟹ Warm` 调度状态，将实际执行派发到目标 `Node` 的独立 `Session` 进程（**CLI ENV 零 Token**，采用每会话短路径 UDS + `alex mcp-shim` 经认证 WSS 直通 Hub `/mcp`；尊重 CLI 原生沙箱与原生 `~/.claude`/`~/.codex` 配置目录）；
  - **运行中纠偏与打断**：`Session` 内 / `Mission` 内 / 卡片引用走 L0 `0ms` 直达，总台里说的停由分类器判断停哪件，把握不够就用按钮反问；底层按 `HarnessAdapter` 能力表诚实区分 `Queue Next Turn`、`Mid-Turn Steer` 与 `Hard Interrupt`；
  - **动态编排透传**：单家 CLI 自带的 Subagents / Dynamic Workflow 在进程组 + `Watchdog` 笼内零降级原生透传（**不做跨会话 `Code-as-Workflow` 编排**）；
  - **压缩、限流与熔断恢复**：外部主力 CLI（`cc` / `codex` `[v0.1]`；`agy` `[v0.2]`）尊重原生压缩自治，压缩时对话里写一行，下一句重带最初的要求和本人定过的事，不因为压缩换 `Session`；短时 429 有界退避，额度耗尽标 `paused_quota` 推恢复卡（切模型或 `[v0.2]` 跨订阅摘要开新），登录失效标 `auth_expired` 瞬时移出 `HardFilter`；`[v0.2]` IM 通道通过富交互原语呈现卡片与回执。

### 5B. 常驻助理产品代操作 + 双向 MCP + 沙箱产物 + 记忆治理
- **用户操作**：在总台（`[v0.2]` 含飞书）发文字/截图/文档，让助理检索我们刚聊过的内容、查节点/会话状态、建项目、调面具、生成 HTML 原型/报告并拿到预览链接，或要求“记住这条规则 / 审阅并忘记某条旧记忆”。
- **系统触发**：入站附件落 `Hub Asset`（按需拉取至 `node/tmp/assets/<sid>/` 只读区），Agent 产出的 HTML/图表写入 `node/tmp/out/<sid>/` 自动回传为 `Hub Asset`（`[v0.3]` 支持 `/p/{id}` 独立 Origin CSP 沙箱预览及 **`Publish`** 发布到飞书文档/Wiki）→ `Message` 落 `Chat`（带 `trust_origin` 并进入热 `messages_fts`）→ 数据面 `Node` 上的 `Session` 经本机短路径 UDS 调用 Hub **`/mcp`**（工具注册必须声明 Policy），可用 `alex_history_recent` / `alex_history_search`（`[v0.1]` 热历史检索）、跨会话 `session_list/read/send`、控制面工具及 `[v0.4]` 完整 SAG2 知识库工具；后台提炼新事实写成带 `source_ref` 的透明 Markdown `Memory`（`v0.1` 单 Owner 全视为 private，`[v0.3]` 启用 `visibility_rank` 过滤），用户可随时审阅、编辑、普通**「忘记」**或敏感**「销毁（Purge）」**；所有出站文本与事件落库强制经全链路脱敏器与 **`Outbound Guard`** 检查。

### 5C. 千人千面（同 `Agent` 对外服务） `[v0.2 个人飞书 / v0.3 外部群隔离]`
- **用户操作**：把飞书机器人拉进 Oncall 群、答疑群、开发群，为每个群 `Chat` 选配对应 `Persona`（并可预挂对应领域 `Skill`）。
- **系统触发**：群内外部成员发言强判为 `External`，所在 `Chat` 绑定 **`trust_domain = ext:<chat_id>`** `[v0.3]` → 群内一切会话能力上限严格等于群 `Persona` 上限（**`Owner` 在外部群内发言也不提权**），且外部群会话直接禁用 `session_send` 与 `kb_write` → `[v0.2]` `@bot` 时确定性拉取被引用消息与前 N 条群消息，与 `im_history` / `im_search`（不落本地库、返回 `coverage`）返回的外部内容一并包裹进带随机 `nonce` 的 **`<external_data>`** 标签（转义内容中伪造的闭合标签，只做第一层防护）；撤回消息在 Web 上直接隐藏；`[v0.3]` 按 `visibility_rank` 过滤高密级资产；外发前经 **`Outbound Guard`** 检查。

### 5D. 长程任务推进与自动化（纯 DB `Mission` + 简化 `Mailbox` + `[v0.2]` `Trigger`）
- **用户操作**：在对话中交代跨天/多步骤目标（升级为纯 DB `Mission`，只改不删、仅可归档或取消），或配置 `[v0.2]` 定时/外部事件 `Trigger`；在关键节点拍板 `Approval`（`expires_at` + 先点先生效），随时可在 ADE 点「全局急停」暂停全部自动化。
- **系统触发**：
  - **单写者 + 单飞 FIFO `Mailbox` + 连败暂停**：一切修改意图通过对话走 **`mission_instruct`** 入队 `Mailbox`（单飞 FIFO + 已处理标记；Reconcile 崩溃时未处理消息下次会被重新取出），由短命 Reconcile 回合向 `mission_revisions` 追加一条新版本（单写者），不提供删除 API（`missions` 与 `mission_revisions` 挂载 `BEFORE DELETE ... RAISE(ABORT)` 防程序 bug）；熔断只保留**连续失败 3 次暂停**，回合结束即视为等待；等待 `Approval` 期间 `Watchdog` 暂停挂表计时。

```mermaid
sequenceDiagram
    participant Src as Trigger(v0.2) / 子 Task / 用户 instruct
    participant Q as Hub Mailbox 队列 (单飞 FIFO + 已处理标记)
    participant DB as SQLite (missions + 追加 mission_revisions + tasks)
    participant Rec as Reconcile 短命回合 (Node UDS MCP)
    participant Wk as Worker Session (Node 数据面)
    actor Owner as Owner (ADE / 飞书卡片)

    Src->>Q: 事件/指令入队 (Trigger v0.2 支持 coalesce_key)
    alt 动作是 new_session (如晨报 / RSI)
        Q->>Wk: 另起干净隔离短命 Session (零污染主对话)，仅投影结果
    else 动作是 enqueue (唤醒已有 Mission)
        Q->>Q: 单飞取出未处理消息 (若 Reconcile 崩溃则保留未处理，下次重取)
        Q->>Rec: 选 Node 拉起短命回合 (注入最新 revision 快照 + 本批消息)
        Rec->>DB: 调用 mission_instruct (单写者追加 mission_revisions；禁 DELETE)
        alt 需要干专项子活
            Rec->>Wk: 派发干净 Worker Session (Watchdog 守卫；结束回投 Mailbox)
        else 需要人类拍板
            Rec->>Owner: 创建 Approval(mission_gate, expires_at + 先点先生效)
        end
        alt 连续失败达 3 次
            DB->>DB: 自动置 Mission 为 paused 并通知 Owner
        else 回合正常结束
            Rec->>Q: 回合结束即视为等待，标记本批消息已处理
        end
    end
```

### 涉及与衍生对象
| 对象 / 机制 | 归属层级 | 说明 |
|---|---|---|
| `Selector`（统一决策原语） | 核心引擎（已校准入概念文档） | `HardFilter → ShortCircuit → Scorer(分类器档) → PolicyResolver → DecisionAudit`，三次复用分别承接 `SessionSelector`、`ResourceSelector` 与 `SAG2 EvidenceSelector` |
| `Mailbox` & `Trigger` | 核心编排（已校准入概念文档） | 统一输入队列（天然单飞+自动合批+审批暂停）+ 极简 `Trigger`（`once/cron/event` → 可选 0-Token `check_script` → `new_session \| enqueue`，带不重入/连败暂停/全局急停） |
| `Approval`（审批/提问/拍板/RSI） | 核心概念（已校准入概念文档） | 统一收口四类人工介入：① `tool_perm`、② `question`、③ `mission_gate`、④ `rsi_proposal` (`[v0.4]`)；`v0.1` 仅 Owner 登录，按 `expires_at` 与先点先生效互斥 |
| `Skill` | 核心概念（已校准入概念文档） | 封装可复用的领域操作规程（如 Oncall 排障 SOP、代码审查规范），可按需加载、预挂 `Persona` 或由 RSI 闭环演化 |
| `MCP Gateway` & `Connector` | 核心能力（已校准入概念文档） | 双向 MCP 协议桥（接外部工具 + 对 Node 暴露 `/mcp`）与外部只读/事件源插件契约（统一转 `InboundEvent`） |
| `Publish (/p/{id})` | 核心能力（已校准入概念文档） | 基于 `Asset` 的独立 CSP 沙箱预览页与可插拔外部文档发布器（飞书文档/Wiki） |
| `Watchdog` & `Outbound Guard` | 安全防线（已校准入概念文档） | `Node` 侧死循环/步数/墙钟/可选预算硬停保护；`Hub` 侧出站脱敏与跨密级防泄密检查 |
| `CLI Resume` & `Subagent Cancel` | 逃生与控制机制 | 每个原生 `Session` 保留本机 CLI 恢复命令；嵌套子 Agent 支持实时状态观测与单独取消 |
| `Turn` / `Diff` | `Session` 内部与只读视图 | 单轮输入→工具流→输出边界；依赖 `Workdir.VCSInfo` 的改动摘要与文件差异 |
| `Usage`（效率与诚实口径） | 观测基座（已校准入概念文档） | 记录 Token、Cache 命中率与返工浪费占比，严格区分 `usage_known` 与 `cost_source(reported\|estimated\|unknown)` |
| `Presence / NotificationPolicy` | 体验机制 | 追踪 `Owner` 当前活跃的 `Client`，决定通知打到 ADE 还是飞书，并对主动巡检做去重和冷却防骚扰 |

---

## 阶段 6 · 添加远程节点（Add Node） `[v0.1]`

### 用户操作
1. 在 ADE（或 Hub CLI）确认 `Hub` 处于受保护的 HTTPS/WSS 入口（走用户自己的 Tailscale 或反向代理 Caddy/Nginx，不内置 TLS；**非 `127.0.0.1` 严禁明文 HTTP 暴露配对端点**），点击「添加节点」生成带一次性配对码的接入命令（例如 `ALEX_PAIR_TOKEN=… alex node install --name … --hub-url https://…`）。
2. 登录到第二台机器（如 Linux 开发机或 GPU 主机），安装 `alex` 并执行配对命令。
3. 在新节点确认本地允许暴露的目录白名单与安全天花板。网页给的 `alex node install` 会装成后台服务（systemd 用户单元 / LaunchAgent / 自带守护进程），确认连上才报成功，见[部署](../deploy.md)。
4. 回到 ADE 确认新节点上线，查看自动探测出的执行器、模型与目录，按需授权给 `Agent`。

### 系统触发流转

```mermaid
sequenceDiagram
    actor User as 用户
    participant Hub as Hub Server
    participant NewNode as 新 Node（内网开发机）

    User->>Hub: 请求生成一次性 PairingToken（短效如 10 分钟）
    Hub-->>User: 返回 join 命令
    User->>NewNode: 执行 alex node join --hub ... --token ...
    NewNode->>Hub: 主动出站 TLS/WS 握手，提交 PairingToken
    Hub->>Hub: 校验并立即作废 PairingToken，签发独立可吊销 NodeCredential
    Hub-->>NewNode: 下发 node_id + NodeCredential（绑定 Owner）
    NewNode->>NewNode: 持久化凭据，探测本机 Labels / Harnesses / Models / Workdirs
    NewNode->>Hub: 上报 NodeCapabilities 与目录探测结果
    Hub->>NewNode: 自动下发全局同步的锁版本 Plugin Bundle（落盘隔离目录，不碰 ~/.claude / ~/.codex）
    Hub->>Hub: 按 canonical_key 将新目录与已有 Project 自动归组
    Hub-->>User: ADE 实时显示新 Node 在线、可用能力与已就绪插件
```

### 涉及与衍生对象
| 对象 / 机制 | 归属层级 | 说明 |
|---|---|---|
| `PairingToken` | 安全机制 | 短效一次性节点配对令牌，换取正式凭据后即刻销毁 |
| `NodeCredential` | 安全机制 | 每个 `Node` 独立的长期连接凭证，支持在 Hub 一键吊销，互不影响其他节点 |
| `NodePolicy`（节点侧硬上限） | 安全机制（已写入 `Node` 边界） | 存在目标 `Node` 本地的防线：允许访问的目录白名单、最大允许权限档位、并发 `Session` 上限 |
| `NodeLabels` | 调度属性 | 节点客观标签（OS、架构、GPU、网络域、是否带浏览器；除网络域外由设备自动查，Owner 改过或删掉的不再覆盖；`[v0.3]` 扩展 `isolation: L0\|L1`） |

---

## 阶段 7 · 多机与多端使用场景（Multi-Node + Multi-Client） `[v0.1 多节点 / v0.2 飞书 / v0.3 外域·插件]`

### 用户操作
1. **多端 `Client` 配对**：在桌面 ADE 生成短效二维码/一次性口令，手机或平板浏览器扫码签发独立的 `ClientCredential`（与 `NodeCredential` 物理分治，丢失可单独吊销）。
2. **多端同一总台接力**：你在桌面 Web/ADE 总台交代完任务后出门，在手机飞书私聊直接问“刚才讨论的接口方案定了吗？”——因各私有端绑定同一逻辑总台 `Chat`（非 Web 端单向全量汇聚 Web，Web 普通对话绝不反向刷屏飞书），助理天然持有完整上下文无缝续答；离开电脑后也可在手机飞书直接收到 `Approval` 卡片、点批准或发纠偏。
3. **跨机原生会话与跨目录协同**：在总台一句话提出需要 GUI/内网/GPU 的任务，由 `ResourceSelector` 自动派往 `devbox` / `macbook`（原生支持在 `NodePolicy.allowed_roots` 内跨目录读写）；重度编码时点开胶囊全屏接管，或在二级抽屉直开 `devbox` 原生 `Session`。
4. **跨节点附件与沙箱预览**：在手机飞书拍张报错图或传个日志包，让 `devbox` 上的 `Session` 分析；`devbox` 生成的 HTML 原型/报告经 `Asset` 落盘后直接在手机端打开 `/p/{id}` 沙箱预览，或一键 `Publish` 回传飞书文档。
5. **跨节点插件拉取与跨网域工具调用**：在无外网代理的 `Hub` 或公司内网 `devbox` 上安装 GitHub 插件时，委托带代理的 `Node(macbook)` 执行 `FetchBundle` 锁版本回传 `Hub` 再下发全网；`macbook` 上运行的 `Session` 若获权限，也可经 `Hub /mcp` 鉴权转发调用挂载在 `devbox` 上的内网 MCP 工具（无需 L3 VPN/WG 共享路由）。
6. **跨节点长程 `Mission`**：一个 `Mission` 下的 Task 1 派到 `Node(devbox)` 跑压测，Task 2 派到 `Node(laptop)` 做本地验证，各自结束自动回投 `Hub` 上的 `Mission Mailbox`，在可用 `Node` 上拉起短命回合统筹推进。
7. **跨节点焦点理解**：在手机飞书问“刚才那个报错修完了吗？”，主助理基于 `Owner` 跨 `Node` 活跃上下文定位到 `devbox` 最近的 `Session`。

### 系统触发流转
- **双序列域增量同步与幂等去重**：严格分离 **`node_event_seq`**（Node 上报流水）与 **`hub_stream_seq`**（Hub 面向 Client 的全局订阅流），任意 `Client` 断网重连只需带 `after_seq` 补帧；`Node` 本地持久化有限窗口 `inbound_commands(command_id)` 去重表防止 WSS 闪断重发引起重复执行；
- **诚实投递与不盲目重放**：`Hub` 下发给 `Node` 与飞书的关键指令经持久化 **`Outbox`** 与 `delivery_key` 去重；执行恢复后未发出 `Outbox` 标为 `needs_review` 等 Owner 确认后再发；`Hub` 只是重启时，飞书上没答完的卡片和表情接着更新或收尾；
- **跨网域 L7 受控转发（`[v0.3]`）**：归属特定 `Node` 的外部 MCP 与插件拉取复用既有认证 WSS 完成，所属节点离线时维持冻结 `/mcp tools/list` 并在调用时返回 `node_offline` 错误；
- **跨端 `Approval` 互斥**：多端同时看到同一审批（`v0.1` 只有 Owner 登录），在未过期（`expires_at`）前提下先点者生效，其余端及飞书卡片立刻收起按钮；
- **`Asset` 经 `Hub` 中转**：上传端 → `Hub` 存储并鉴权 → 目标 `Node` 按需拉取到本次 `Session` 只读临时区，绝不要求两台 `Node` 直接互通内网。

### 涉及与衍生对象
| 对象 / 机制 | 归属层级 | 说明 |
|---|---|---|
| `ClientCredential (QR Pairing)` | 安全机制 | 手机/Web/桌面客户端独立登录凭据，与 `NodeCredential` 分治，支持单端随时吊销 |
| `node_event_seq / hub_stream_seq` | 工程机制 | 双独立序列号域分别负责 Node↔Hub 对账与 Hub→Client 多端实时补帧 |
| `Outbox & inbound_commands` | 工程机制 | 持久化投递队列 + Node 端接收指令有限窗口去重表，防抖动丢单或重复执行 |

---

## 阶段 8 · 节点下线、异常断连与故障恢复（Offline, Drain & Recovery）

### 用户操作 / 异常事件
1. **意外离线**：笔记本合盖休眠、远程开发机断网、`Hub` 意外重启或网络闪断。
2. **计划维护（排空）**：用户在 ADE 对某台 `Node` 点击「排空（Drain）」，准备重启机器或维护环境。
3. **永久摘除**：旧设备淘汰或怀疑泄露，用户在 ADE 点击「吊销并移除节点」。

### 系统触发流转

```mermaid
stateDiagram-v2
    [*] --> offline
    offline --> connecting : Node 发起出站连接
    connecting --> reconciling : 鉴权与协议握手通过
    reconciling --> online : 按 ExecutionJournal 对账补帧完成
    online --> draining : 用户发起计划排空（拒接新 Session）
    draining --> offline : 在途 Session 全部结束并安全关闭
    online --> offline : 心跳超时 / 断网 / 凭据吊销
    reconciling --> offline : 对账失败或中断
```

- **断连不断活与落库后 ACK**：`Hub` 统一采用 SQLite WAL（`synchronous=NORMAL`）并**在事务落库后向 Node 返回 ACK**；`Node` 本地保留有限窗口已 ACK 事件；心跳超时后 `Node` 标 `offline` 但不杀活跃 `Session`，重连后按 `node_event_seq` 补传缺失事件。
- **多久算离线**：设备每 30 秒报一次。Hub 连着 90 秒什么都没收到就断开这条连接，标 `offline`，合盖、断电、断网都在 100 秒内看得出来。设备那头也按 90 秒算，听不到 Hub 就重新连。
- **离线时它上面的任务**：首页、进度页和对话都写「设备离线，还不知道做到哪了」，用同一份 `whereAt`。不收尾，也不换一台重做，因为那边可能还在跑。它占的位置不影响别的设备，它回来后补传结果，再接着派排队的任务。
- **24 小时没回来才收尾**（`ReconcileOfflineOrphans`）：Hub 每分钟看一次。它自己刚启动、刚睡醒或时钟跳变后先等满 10 分钟，给设备时间连回来，免得把睡着的时间算成设备失联。
- **一条记录存不下**：Alex 暂时存不了（库忙、磁盘满）时连接留着，隔一会儿请设备从这条重新送，从 1 秒逐步拉到 30 秒。记录本身有问题，或者库能写而它连着几次都存不进时，跳过这条，在对话里写明少了什么。前一条没有落定之前不存后面的，所以不丢也不重复。
- **防盲目重试红线**：若 `Node` 长期失联或恢复后上报 Hub 不认识的会话，一律标为 **`outcome_unknown`** 并通知人工确认，**严禁传输层自动重放可能产生副作用的命令**。
- **吊销即断**：永久摘除时立刻作废 `NodeCredential`、踢断连接、将未派发任务取消或转等待，历史 `Session / Message` 归档保留只读可查。

### 涉及与衍生对象
| 对象 / 机制 | 归属层级 | 说明 |
|---|---|---|
| `NodeState` | 状态机（已写入 `Node`） | `offline / connecting / reconciling / online / draining` 五态清晰治理 |
| `ExecutionJournal` | 工程机制（已写入 `Node`） | `Node` 本地极简运行日志（记录未确认事件与终态），是“Hub 重启不断活 + 断网对账”的最小基石 |
| `outcome_unknown` | 安全语义（已写入 `Session`） | `Session / Turn` 的不可自动重试终态，防断连重复扣费或重复执行破坏性操作 |

---

## 阶段 9 · 升级、备份与换机（Upgrade & Maintenance）

### 用户操作
1. **升级 `Hub`**：在服务端执行升级命令（或 ADE 触发一键升级），新版 `Hub` 平滑接管。
2. **升级 `Node`**：对某台或多台 `Node` 执行滚动升级（本机命令或从 ADE 远程触发）。
3. **升级外部 CLI**：在某台 `Node` 上升级 `cc` / `codex`（`[v0.2]` 含 `agy`）版本。
4. **备份与换机**：定期自动备份，或把 `Hub` 整体迁移到一台新服务器。

### 系统触发流转
- **`Hub` 升级**：先自动生成逻辑真源快照（DB + `Memory` + 加密 `Vault`）→ 优雅停机并启动新二进制 → 自动执行显式版本化 `SchemaMigration` → 各 `Node` 保持原 `Session` 运行，自动重连新 `Hub` 完成对账；
- **`Node` 升级**：先看设备自己登记的活动：用户选「等做完再升级」就排空，选「现在升级」就中止能续做和能重做的，提交、撤回这类始终等它收尾 → 替换二进制并重启 → 重连 `Hub` 重新上报版本号和最新探测到的 `Harness × Model`；
- **混版本兼容**：`Hub` 与 `Node` 握手必须校验 `protocol_version`（不兼容直接拒连）。设备页写「连不上」，并说明是哪一边旧、该更新哪一台，更新后设备自己连回来。有电脑用不对的凭据来连时，写明最近一次是几点，不再来就在 10 分钟后消失，设备本身仍显示离线。那就是这台设备时，用同一个名字重新配对。拒连的设备不顶掉同名的在线连接。通过后协商 `capability_flags`；
- **外部 CLI 升级**：`Node` 检测到外部 CLI 二进制版本变化时自动重新探测能力与支持的 `Model`，更新上报给 `Hub`；
- **执行器装了但起不来**：设备启动和刷新目录时都真的跑一次 `--version`，6 秒没反应就记 `stuck`，页面写「启动没反应」，不派任务过去。之后每分钟再试一次，恢复了用 `node.harnesses` 报给 Hub，自动用回来；
- **极简换机与简化恢复**：全部逻辑真源位于 `Hub`（`Node` 无长期核心状态，且 `cache/sag2.db` 可重建）；`v0.1` 起提供加密 `BackupSnapshot` + 首次启动导出的**恢复密钥文件**，`v0.4` 补充 **Litestream** 增量 WAL 同步。执行 **`alex hub restore`** 恢复旧快照后只做两件事：**全局暂停 `Trigger`、未发出的 `Outbox` 标为 `needs_review` 等 Owner 确认后再发**；Node 上报 Hub 不认识的会话一律标 `outcome_unknown`，Client 重新拉全量快照（详见 [storage-and-knowledge.md](storage-and-knowledge.md)）。

### 涉及与衍生对象
| 对象 / 机制 | 归属层级 | 说明 |
|---|---|---|
| `CapabilityFlags` | 协议机制 | `Hub ↔ Node` 握手时协商的能力位图，支撑混版本平滑滚动升级 |
| `SchemaMigration` | 工程机制 | 显式版本化数据库迁移机制（只向前，可审计） |
| `BackupSnapshot` | 运维机制 | 仅覆盖 `Hub` 逻辑真源（DB / Memory / Asset / 加密 Vault）的加密快照，排除临时日志与 Node 缓存 |

---

## 阶段 10 · 可观测、降负优化与 RSI 自进化闭环（Observability & RSI） `[v0.1 基础采集 / v0.4 巡检闭环]`

> 目标：直接服务两大北极星——**① 让用户感知消耗与习惯、不断减少人工介入负载；② 让系统基于真实摩擦数据自我迭代进化，而不是盲目堆规则**。

> 现状（2026-12-23）：巡检只读计数，由 Owner 在可观测页点「立即巡检」跑一次，发现的事直接列出来，只供阅读。它不定时跑，也不建审批，因为批准后没有动作可做。下面的提案审批仍是规划，等提案真能改动 Skill 或规则时再接。

### 用户操作
1. **查看行动导向可观测视图**：在 ADE 查看三大核心信号——① **Token 效率**（哪些场景 Cache 命中低、哪类任务返工/被 `Watchdog` 打断最烧钱）；② **人类负载**（本周哪类 `Approval` 重复点得最多、`SessionSelector` 歧义反问/人工改派率）；③ **`SystemAnomaly` 指纹排行**（高频失败工具、MCP 拒绝、节点熔断原因）。
2. **审阅并拍板 RSI 提案**：当系统低频巡检发现显著重复摩擦时，在 ADE 或飞书收到带量化证据的 **`Approval(rsi_proposal)`** 卡片（例如“过去 7 天你在 `devbox` 批准了 11 次同目录只读 `git log`，建议下放为免审批或沉淀为 `Skill`”），一键批准、驳回或微调。
3. **离线因果排障**：当某次路由或执行结果不符预期时，执行 `alex inspect <session_id|decision_id>`（或 `alex doctor`）直接离线回放 `DecisionAudit`、`Watchdog` 触发轨迹与工具调用因果链。

### 系统触发流转

```mermaid
sequenceDiagram
    participant Run as 运行时（Node / Selector / Guard）
    participant Obs as Hub Telemetry & Anomaly Store
    participant Trg as 周期 / 阈值 Trigger
    participant RSI as 低 Token RSI Session（Node 短命）
    actor Owner as Owner（ADE / 飞书卡片）

    Run->>Obs: 持续上报诚实 Usage / HumanLoad / 指纹归并 SystemAnomaly
    Trg->>Obs: 按低频周期（如每日/每周）或异常突发阈值唤醒
    Obs->>RSI: 仅喂入脱敏聚合摘要（低 Token，不扫原始长日志）
    alt 某类摩擦或浪费超过显著阈值
        RSI->>Obs: 生成带量化证据的变更提案（修订 Skill / 加 L0 规则 / 调工具策略）
        Obs-->>Owner: 创建 Approval(rsi_proposal) 并推送
        alt Owner 批准
            Owner->>Obs: 确认生效（写入版本历史与回滚窗口）
            Obs->>Obs: 后续周期继续跟踪同一指标验证真实改善
        else Owner 驳回
            Owner->>Obs: 标记抑制指纹，不再重复骚扰
        end
    else 无显著摩擦
        RSI->>Obs: 静默记录巡检完成，0 打扰
    end
```

### 涉及与衍生对象
| 对象 / 机制 | 归属层级 | 说明 |
|---|---|---|
| `Usage`（效率计量） | 核心观测 | 记录 Token、Cache 命中、无效/返工浪费占比，严格标注 `usage_known` 与 `cost_source` |
| `HumanLoad`（人类负载） | 核心观测 | 追踪 `Approval` 频次/重复模式、`Selector` 反问率、人工纠偏率、通知忽略率 |
| `SystemAnomaly`（指纹异常） | 核心观测 | 将 `mcp_denied / selector_misroute / harness_tripped / watchdog_kill / worktree_error / outcome_unknown / agent_reported` 脱敏按 `fingerprint` 归并计数 |
| `Approval(rsi_proposal)` | 治理护栏 | RSI 产出的规则/技能/权限演化提案必须经人类拍板生效，**严禁系统静默自提权** |
| `alex inspect / doctor` | 诊断工具 | 面向开发者与用户的离线只读因果回放器，覆盖 `DecisionAudit`、执行时间线与健康诊断 |

---

## 校准总结：从生命周期反推回概念文档的增量记录

全部 10 个阶段推演出的核心对象与工程防线均已按 `rev.3` 核对并同步至 [philosophy-and-concepts.md](philosophy-and-concepts.md)、[storage-and-knowledge.md](storage-and-knowledge.md)、[runtime-and-permissions.md](runtime-and-permissions.md)、[uml-core-models.md](uml-core-models.md)、[roadmap.md](roadmap.md) 与 [e2e-testing.md](e2e-testing.md)：

1. **核心业务与能力对象**：`Project` + `Workdir(含禁用 hooks 的 VCSInfo 探测)` + 同目录并发 `git worktree`、`Approval(仅含 expires_at 与先点先生效)`、纯 DB 只改不删的 `Mission(missions + mission_revisions + tasks)`、`Skill`、`Plugin [v0.3]`、`Provider [v0.3 专供 pi]`、`Selector(分类器档判断归属与停止; 选设备走规则)`、`MCP Gateway(每会话短路径 UDS + 工具声明 Policy 单测守卫)`、`Connector [v0.2]`、`Publish(/p/{id} 独立 Origin) [v0.3]`、`Telemetry & RSI [v0.1 基础采集 / v0.4 巡检]`。
2. **基础设施与安全防线（下一阶段进入 `data-and-api-model.md` 精确定义 Schema 与协议）**：
   - 安全与配对：`Secret / Vault`、首次导出恢复密钥文件、全链路脱敏器、`Outbound Guard`、`<external_data>` nonce 标签包裹（`v0.2`）、`[v0.3]` `trust_domain` / `visibility_rank` / `isolation`、`Host/Origin` 校验、`BootstrapToken`、`PairingToken`、`NodeCredential`、`ClientCredential`、`NodePolicy`、`Watchdog`；
   - 可靠同步与恢复：`node_event_seq` / `hub_stream_seq` 双序列域、`Outbox / inbound_commands`、`ExecutionJournal`、`NodeState`、`outcome_unknown`、`alex hub restore` 简化恢复、`CLI Resume (v0.2 detached_external)`、`Subagent Cancel`；
   - 体验与治理：`Presence / NotificationPolicy`、`OnboardingState`、`alex_history_*` 热检索、`Memory 审阅/遗忘与诚实 Purge`、`alex inspect / doctor`；
   - 运维升级：`$ALEX_HOME`、`InstanceLock`、`protocol_version`、`SchemaMigration`、`BackupSnapshot`。

---

## 下一步推进方向（搭积木顺序）

全套顶层设计文档与 UML 模型已完成 `rev.3` 校准，接下来严格按三条主线推进：
1. **填充 `OD-1`（原生对等实测）**：先对 `v0.1` 双主力 CLI **`cc` 与 `codex`** 做实测实验（用两家差异验证通用 Adapter 抽象），填实 [runtime-and-permissions.md#七原生对等与-harness-adapter](runtime-and-permissions.md#七原生对等与-harness-adapter) 中的能力矩阵；
2. **标定 `OD-5`、完成 Web ADE 原型并确认 `P1` 议题**：填入日常真实场景校准 [e2e-testing.md](e2e-testing.md)，先制作 `v0.1` 基础 Web ADE 可交互 HTML 原型供用户确认，并拍板 `P1` 议题；
3. **编写 `data-and-api-model.md`**：落盘 SQLite Schema（含 `missions`/`mission_revisions` 防删触发器、`inbound_commands`、`Memory/Agent/Persona` 存储形式决策）、Hub ↔ Node RPC 与 Client 协议后，立即进入 `v0.1` 骨架编码。
