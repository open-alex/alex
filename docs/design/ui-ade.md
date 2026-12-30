# Alex Web ADE 交互与视觉设计规范（继承 Alex 2 与早期工作台的交互经验）

> 状态：**设计评审稿（UI 前置门禁阶段；确认原型前不写正式 `web/` 业务代码）**
> 交互原型见 [对话、事项与进度](prototypes/progress-context.html)。
> 配套后端规范：[data-and-api-model.md](data-and-api-model.md) · [benchmark-and-eval.md](benchmark-and-eval.md) · [runtime-and-permissions.md](runtime-and-permissions.md)

本文档基于本地已有的 **`Alex`**与 **`Steve`**两套实战代码库与设计评审产物提炼，明确**继承什么、主动砍掉什么、为什么这样收敛**，避免重演过往概念膨胀与返工。

---

## 一、对 Steve 与 Alex 的批判性取舍

| 维度 | 继承自 **Alex v2（「石墨 + 点彩」）** | 继承自 **Steve** | **主动砍掉（避免历史包袱）** |
|---|---|---|---|
| **视觉与色彩系统** | 零彩度石墨中性灰底（浅 `#f2f2f2/#fbfbfb/#ffffff`；深 `#131313/#181818/#1b1b1b`）+ `light-dark()` 单处声明双主题；**全站图标严格扁平化、纯单色线性 SVG（`1.75px` 描边，`lucide-react`），禁止渐变方块、立体高光与 Unicode 符号**；品牌徽标采用 Alex 实际 `EntityTile.tsx` 的静默单色细边 `BrandTile`；状态仅用 1 行高柔底 `Badge`、`7px` 状态点、执行器色点（Claude `#d97757` / Codex `#6d5efc`）与蓝色点阵图表达；主行动与计数胶囊黑白反相 | 极简冷淡的卡片层级与细发丝分割线；桌面侧栏衬托 `inset 8px / radius 14px` 的主内容面板 | 砍掉 Steve 中过度泛滥的插件主题覆盖层与冗长 CSS 变量映射，也**禁止沿用 Alex 早期注释里残留的渐变实体方块（以 `EntityTile.tsx` 实际扁平单色代码为准）** |
| **导航与信息架构** | 审批优先（`等我处理`）；`总台` 中间是一条按时间排的线，各入口说的话和回答都在上面（见 [runtime-and-permissions.md](runtime-and-permissions.md) 1.2）；`⌘K` 全局命令/检索面板；默认收起的右侧 `Inspector` 工程抽屉 | 桌面侧栏 **`⌘B` 折叠为图标轨**；手机端隐藏侧栏切换**底部 5 标签栏**；`Hero` 紧凑实时状态头；对话内嵌审批/决策卡 | **严禁照搬 Steve 25 个路由**（18 侧栏 + 7 附加）与 **Alex 9 个重叠一级分区**（同时存在 `runs`/`tasks`/`conversation`/`topics` 造成认知撕裂）；Alex `v0.1` 严格收敛为 **5 个一级分区** |
| **以人为中心的信息层级** | 工具过程进行中按说明分组摊开，做完收成一行「已工作 6 分钟」，异常与结论置顶；长输出截断并指向 `transcript_ref` | 会话主视口保持干净的 Markdown 阅读流，ID / `cli_resume_cmd` / 底层事件全部收进次级抽屉 | 禁止在主聊天区平铺原始 JSONRPC 事件、ULID 或无界工具流水 |
| **工程质量门禁** | 三层令牌规范与 `check-design` 静态守卫理念（组件禁止硬编码色值/字面量） | `verify-steve` 验收口径：**深/浅双主题 × 1440/1066/390 三宽度**截图核对 | `v0.2` 前不引入 `mermaid`/`katex`/Office 解析等重依赖，按需延迟加载 |

---

### 外观设置与公开配色示例

「设置 → 外观」分别保存浅色和深色方案。选择「跟随系统」时，浏览器根据系统外观切换这两套设置。换预设会更新当前模式的配色、字体、对比度和半透明侧栏。切换模式不改另一套设置。浏览器中已保存的自定义值优先于预设，旧主题仍能导入。

Codex app 的主题共 29 个，按它提供的模式计 16 个浅色、28 个深色，Alex 全部提供，另留 Alex 原有的一浅一深。名单按本机安装的 Codex app 26.1218 核对。OpenAI 的文档只给出其中几个的取值，没有列全。

官方公开过取值的 7 套按 OpenAI [外观设置插图](https://learn.chatgpt.com/docs/reference/settings#appearance) 和 [2026 年 3 月 12 日 Codex 更新说明](https://learn.chatgpt.com/docs/changelog#codex-2026-03-12-app) 的[主题对照图](https://learn.chatgpt.com/images/codex/app/themes-side-by-side.webp) 整理。两处的 Dracula 字体不同，Alex 采用设置插图里的 Inter。表中数值是公开示例，不能据此推定每台设备的出厂默认值。

| 来源 | 模式 | 预设 | 强调色 | 背景色 | 前景色 | 对比度 | 界面字体 | 代码字体 | 半透明侧栏 |
| --- | --- | --- | --- | --- | --- | ---: | --- | --- | --- |
| 设置 | 浅色 | Codex | `#0285FF` | `#FFFFFF` | `#0D0D0D` | 45 | 系统 | 默认等宽 | 开 |
| 设置 | 深色 | Codex | `#339CFF` | `#181818` | `#FFFFFF` | 60 | 系统 | 默认等宽 | 开 |
| 设置 | 浅色 | Catppuccin | `#8839EF` | `#EFF1F5` | `#4C4F69` | 45 | 系统 | 默认等宽 | 开 |
| 设置 | 深色 | Dracula | `#FF79C6` | `#282A36` | `#F8F8F2` | 60 | Inter | 默认等宽 | 关 |
| 更新说明 | 浅色 | Absolutely | `#CC7D5E` | `#F9F9F7` | `#2D2D2B` | 28 | Styrene A | 默认等宽 | 关 |
| 更新说明 | 深色 | Everforest | `#A7C080` | `#2D353B` | `#D3C6AA` | 15 | Avenir | Menlo | 关 |
| 更新说明 | 深色 | Matrix | `#1EFF5A` | `#0C170E` | `#B8FFCA` | 27 | ui-monospace | ui-monospace | 关 |

其余 37 套在 `web/src/lib/skin-presets.ts`。对比度浅色 45、深色 60，Vercel 为 40 和 50。色值依据分三类：

| 依据 | 主题 |
| --- | --- |
| 上游公开色板，三色都能对上 | Ayu（前景是上游半透明色叠在背景上的结果）、Catppuccin 深、Everforest 浅、GitHub（深色按 Primer Primitives 7.x）、Gruvbox、Material、Monokai、Night Owl、Nord、One、Oscurange（上游叫 Oscura Midnight）、Rosé Pine（Dawn 和 Moon）、Solarized、Tokyo Night、VS Code Plus、Xcode（对照 Xcode 自带的 Default 主题） |
| 只有部分颜色能对上公开出处，其余按本机安装的 Codex app 里的取值 | Linear（浅色的强调色和前景）、Lobster（强调色、前景）、Raycast（强调色）、Vercel（Geist 的灰阶和蓝色，浅色强调色差一级） |
| 没找到公开出处，三色都按本机安装的 Codex app 里的取值 | Absolutely 深、Notion、OG、Proof、Sentry、Temple |

Solarized 浅色有一处有意的不同。官方正文色 base00 `#657B83` 在 base3 上只有 4.13∶1，Alex 改用同一色板的 base01 `#586E75`，为 4.99∶1。

官方公开示例和本机安装的 Codex app 对不上时，Alex 用官方示例。涉及三色的有两处：Codex 浅色在应用里是强调色 `#339CFF`、前景 `#1A1C1F`，Matrix 在应用里的背景是 `#040805`。Absolutely 浅色、Dracula、Everforest 深色和 Matrix 的对比度、字体或侧栏也取自示例，应用没有给这些主题单独设同样的值。

预设只决定强调色、背景、前景、对比度、字体和侧栏。代码高亮与成功、警告、出错的颜色由 Alex 按背景调整，不随主题各配一套。

字体由本机提供，缺少时浏览器使用后备字体。`ui-monospace` 使用系统等宽字体。半透明效果遵守系统的「降低透明度」设置。为了让选中项和本人消息在着色背景上仍可读，Alex 会调整这些位置的文字颜色，必要时减淡局部底色，并保留用户填写和导出的原色。

**复制和导入**。在浅色或深色方案中点「复制主题」，在另一个浏览器的同模式「导入」中粘贴并点「应用主题」。剪贴板权限不可用时可以手动复制。Alex 使用自己的 `alex-theme` v1 JSON，外层含 `format`、`version`、`mode` 和 `skin`。其中 `skin` 含 `accent`、`background`、`foreground`、`contrast`、`uiFont`、`codeFont` 和 `translucent`。导入不改变字号、手形光标或另一模式的设置。上述公开说明没有给出 Codex 剪贴板数据格式，未验证跨应用导入。

在同一浏览器打开多个 Alex 标签页时，同一来源的标签页会跟随外观、正文和代码字号变化。无需刷新对话，未发送的草稿仍留在原会话。

窄屏对话的输入框收起时，会按实际送达条件显示“立即送达”“下轮送达”“审批后送达”或“可直接改口”。原生占位和读屏名称保留完整说明。自定义皮肤的前景和背景接近对比度极限时，当前导航项加一条竖线或内轮廓，让用户能分辨所处页面。

菜单、对话列表、设置分类和手机底栏里，正看着的那一项用前景色调出来的中性底，强调色只落在图标上。前景和背景的对比没有余量再铺一层底时（例如 Solarized 深色），退回带强调色的底和文字。「等你」的卡片同样不铺底色，靠圆点、标记和计数区分。

事项页上做完的事写一句结论，取自最后一次回答的第一段，和总台任务卡是同一套取法。旁边写这处改动上线没有，依据只有一种：登记过等某个提交进入发布分支的等待。条件已满足写「已上线」，还在等写「排队上线」。改过文件、所在项目平时走发布分支、却没有这样的等待，或者上线以后又改过，写「没有上线记录」，不推断为没有上线。其余的不写。旁观者读不到结论和上线状态。

还在等提交的事项，按等待条件里的提交去「发布」里对：对得上写排第几、正在检查、没过的原因、扣住了或已上线，并能点到总台的「发布」；对不上就不写排队状态。发布分支写发布里没有它的记录，别的分支写在等哪个分支、由本人或别的任务合入。Alex 只检查提交进没进分支，不替人合入。

用户选择的权限与执行器回报分开处理。设备或 Antigravity 没有回报本轮完全放开的实际状态时，显示“未确认”。之后收到明确回报再更新，不改动原选择。

### 在对话之间移动

按 [Codex 快捷键说明](https://learn.chatgpt.com/docs/reference/commands) 提供以下入口。表中的 ⌘ 在 Windows 和 Linux 上换成 Ctrl，⌥ 换成 Alt。浏览器可能优先处理部分组合键，可从命令菜单进入。

| 按键 | 作用 | Alex 中的范围 |
| --- | --- | --- |
| ⌘⇧P 或 ⌘K | 打开命令菜单 | 保留原来的搜索入口 |
| ⌘⌥A | 下一个等你处理的对话 | 按最新的「等我处理」清单轮转，合并同一对话的多个待办，跳过没有会话的事项。只切换页面，审批、发送和停止仍由用户操作 |
| 空输入框按 ↑ | 放回上一句供编辑 | 只恢复本人在本页主对话手动发送、已送达且仍可见的文字。重载、重新登录、撤回或进入子会话后无法恢复。输入法组字、有草稿、引用或附件时保留原操作 |

在主对话展开「分工与汇总」，点分支可查看独立的子会话、执行设备、工具调用和结果。从子会话可以切换到同一轮的其他分支，或返回主对话的原问题和汇总。历史记录按实际执行会话定位，缺少记录的字段不推断。

## 二、5 分区信息架构（1:1 映射 `v0.1` 真实后端能力）

左侧边栏（支持 `⌘B` 折叠为图标轨）固定为：**搜索（`⌘K`）→ 5 个主导航 → 语义实时快捷区（`等我处理` / `进行中` / `最近对话`）→ 底部账户与主题切换**。移动端（`≤ 767px`）收起侧栏，改为底部 5 Tab 栏。

| 路由 | 名称 | 核心职责 | 对应真实 API |
|---|---|---|---|
| `/` | **总台** | 一条线：各入口说的话、回答、没做完的和 Alex 自己来说的，按时间排，往上翻接着加载；离开满 1 小时又有事发生，画一行「你离开的 …」；输入框在底部，上面一行 `等你 N · 正在做 N`，点开就在原地批准和查看；顶上只在没有设备、额度将尽、设备或渠道出问题时写一行 | `GET /api/v1/timeline`、`POST /api/v1/timeline/seen`、`GET /api/v1/progress`、`POST /api/v1/intake/send` |
| `/c/:threadId?` | **对话** | Steve 紧凑 `Hero` 状态头 + 干净的 Markdown 阅读流 + 收成一行的工作过程（`已工作 6 分钟`，被拦下、失败和等批准写在这一行）+ 桌面左侧提问刻度 + `≤4000 tok` 截断报告卡 + 内嵌审批卡 + 输入框（运行中也能接着说，还没交出去的话排在末尾，写「等它做完就发」或「没有送到」，可以重发和删除 / 支持硬打断）+ 默认收起的右侧 **`Inspector` 工程抽屉**（`SessionID`、`cli_resume_cmd` 复制、`PrefixHash`/`ToolsHash`、UDS Socket、`worktree_path`、`journal.db` ack 游标） | `GET /api/v1/threads/{id}`、`POST /api/v1/chat/send`、`POST /api/v1/followups/{id}/resend`、`DELETE /api/v1/followups/{id}`、`POST /api/v1/threads/{id}/interrupt`、`POST /api/v1/approvals/{id}/resolve` |
| `/missions/:id?` | **事项（Mission）** | 只追加不可删除的长程目标管理：**无删除按钮**；展示 `rev.1 → rev.N` 修订时间线、受限 `WorkingStateLedger`（`≤500 tok`）、关联 Task 列表，以及「追加修订（Revise）」表单 | `POST /api/v1/missions`、`GET /api/v1/missions/{id}`、`POST /api/v1/missions/{id}/revise`（待补 `GET /api/v1/missions` 列表接口） |
| `/nodes` | **节点** | 双节点/多节点连接拓扑、`host-a`/`devbox` 在线状态、标签（`role`/`os`/`gpu`）、支持 Harness（`cc`/`codex`/`fake`）、并发槽位占用、`journal.db` 同步游标与配对指引（`alex node pair/up`） | `GET /api/v1/nodes`、`POST /api/v1/nodes/pair` |
| `/telemetry` | **可观测** | Token 分项构成（Input / Cache Read / Cache Write / Output）、`Prefix Cache` 复用率、Totals-Over-Totals 全局效率比（`W/τ`、`W/A`）与 `suite_v1` 基准通过 badge | `GET /api/v1/telemetry`（Eval 基线来自 `evals/results/baseline_v0.1.json`） |
| `⌘K` | **全局检索** | 按原文包含匹配历史消息，点结果停在那句话上（`/c/{thread}?reply={message}`，前后各约 50 条，末尾可返回最新对话）；页面跳转与操作（主题切换 / 折叠侧栏）排在消息前面。手机从「更多 → 搜索」进入 | `GET /api/v1/search?q=...` |

> **刻意推迟到 `v0.2+` 的能力**（不在 `v0.1` 正式 UI 中画空壳菜单）：飞书渠道管理、知识库浏览、日程/邮件、插件市场、右侧 Git 文件树与逐行 Diff 审查器（待节点授权文件读取 API 落地后再接入）。

---

## 三、正式编码前的 3 项最小 Hub API 增补

原型确认后启动 `web/` 实现时，仅需在 `internal/hub/server.go` 增补以下 3 个小接口，无需改动核心领域模型：

1. **`GET /api/v1/missions`**：返回 Mission 列表与当前 `current_revision_no`、`ledger` 摘要（支撑 `/missions` 列表页与总台「活跃 Mission」卡片）。
2. **扩充 `GET /api/v1/threads/{id}` 响应**：附带该 Thread 的最新 `session` 元数据（`id`、`harness`、`model`、`cli_resume_cmd`、`worktree_path`、`prefix_hash`、`tools_hash`、`ledger`、`status`）以及关联的 `approvals`，供右侧 `Inspector` 抽屉展示。
3. **`GET /api/v1/events`（SSE）**：推送会话状态变更、流式文本增量、新审批与节点上下线事件，替代高频轮询。

---

## 四、正式前端技术栈与构建部署（待原型确认后执行）

- **栈选型**（与 `Alex` 一致，复用你最熟悉的工程体系）：`React 19` + `TypeScript` + `Vite 6` + `Tailwind CSS v4` + `Radix UI` + `wouter` + `@tanstack/react-query`。
- **单二进制交付**：`web/dist` 通过 Go `embed.FS` 打进 `./bin/alex`，由 `alex hub serve` 在同一端口（默认 `127.0.0.1:9740`）托管静态资源与 `/api/v1/*`，零额外部署依赖。
- **验收标准**：迁移 `Alex` 的 `tokens.css` 三层约束与 `check-design` 检查脚本，完成后按 `verify-steve` 口径在 **浅色 / 深色 × 1440 / 1066 / 390** 共 6 种视口下截图核验。
