# Alex 数据模型、存储 Schema 与协议接口规格

> 状态：**v0.1 实现规范（2026-12-19，严格对齐设计基线 rev.3）**
> 配套文档：[uml-core-models.md](uml-core-models.md) · [storage-and-knowledge.md](storage-and-knowledge.md) · [runtime-and-permissions.md](runtime-and-permissions.md) · [benchmark-and-eval.md](benchmark-and-eval.md)

本文档将概念模型落盘为可执行的 **SQLite DDL（Hub 与 Node）** 与 **Go 线协议 / 内部包契约**，供 `internal/domain`、`internal/protocol`、`internal/store`、`internal/hub` 与 `internal/node` 严格实现。

---

## 一、Hub SQLite Schema（`alex.db`，WAL + `synchronous=NORMAL`）

> 写入连接池严格 `MaxOpenConns(1)`；只读连接池 `MaxOpenConns(4)`；启用 `PRAGMA foreign_keys = ON`。

### 1.1 身份、节点、目录与会话

- `agents(id TEXT PRIMARY KEY, name TEXT, system_prompt TEXT, default_persona_id TEXT, default_model TEXT, tools_json TEXT, repos_json TEXT, docs_json TEXT, created_at TEXT)`（旧库里还有一列 `slot_cap`，不再使用）
- `personas(id TEXT PRIMARY KEY, name TEXT, style_prompt TEXT, skills_json TEXT, tool_allow_json TEXT, response_budget_tokens INTEGER, created_at TEXT)`（库里还有一列 `agent_id`，只为退回上一版时能用，新代码不读）
- `profiles(id TEXT PRIMARY KEY, agent_id TEXT, persona_id TEXT, name TEXT, solves TEXT, not_for TEXT, code_details INTEGER, wait_minutes INTEGER, devices_json TEXT, models_json TEXT, app_id TEXT, brand TEXT, owner_open_id TEXT, secret_ref TEXT, enabled INTEGER, revision INTEGER, updated_at TEXT)`。一份 profile 是一个 agent、一个 persona 和一个飞书机器人；agent 与 persona 多对多，两份 profile 可以共用其中一半。`secret_ref` 是 `vault_secrets` 里的名字，不是值。启动时建的那一对是本人自己的 Alex，不在这张表里。本人私聊这些机器人时，用的仍是自己的 Alex 的记忆和权限，只有说话方式和规矩取那个 persona；一条对话不管在哪里接着说，都用 `threads.persona_id` 记着的那个。工具和资料带着勾选时的内容指纹，内容变了就不算勾过。等待分钟先存着，还没有用
- `profile_versions(profile_id TEXT, revision INTEGER, content_json TEXT, agent_id TEXT, persona_id TEXT, sources_with_json TEXT, style_with_json TEXT, at TEXT, PRIMARY KEY(profile_id, revision))`：每次改动追加一版完整内容，连同当时和谁共用；退回也是追加一版，退回后一律是自己的一份，不再和别人共用。机器人和启用状态不进版本
- `feishu_groups(bot TEXT, chat_id TEXT, profile_id TEXT, name TEXT, added_by TEXT, joined_at TEXT, greeted_at TEXT, closed_at TEXT, left_at TEXT, PRIMARY KEY(bot, chat_id))`：哪个机器人在哪个群里。`bot` 空着是主机器人，它开没开看飞书配置里的 `allowed_chat_ids`；别的机器人默认开着，`closed_at` 是本人关掉的时间
- `group_asks(id TEXT PRIMARY KEY, ask_key TEXT UNIQUE, bot TEXT, chat_id TEXT, topic TEXT, message_id TEXT, in_topic INTEGER, quoted_id TEXT, asker TEXT, question TEXT, thread_id TEXT, session_id TEXT, try INTEGER, state TEXT, why TEXT, draft TEXT, found_json TEXT, posted TEXT, mark TEXT, tokens INTEGER, created_at TEXT, started_at TEXT, ended_at TEXT)`：群里的每一问。`why`、`draft`、`found_json` 只给本人看，处理完就清掉
- `egress_checks(id INTEGER PRIMARY KEY, ask_id TEXT, look INTEGER, hash TEXT, sure_json TEXT, found_json TEXT, problem TEXT, took_ms INTEGER, came_to TEXT, at TEXT)`：每次发之前的检查，不记原文，留 30 天
- `nodes(id TEXT PRIMARY KEY, name TEXT UNIQUE, labels_json TEXT, auth_token_hash TEXT, status TEXT, last_seen_at TEXT, last_hub_event_seq INTEGER, created_at TEXT)`
- `node_harnesses(node_id TEXT, harness TEXT, version TEXT, capabilities_json TEXT, status TEXT, PRIMARY KEY(node_id, harness))`
- `device_sessions(node_id TEXT, source TEXT, session_id TEXT, title TEXT, started_at TEXT, updated_at TEXT, repo TEXT, repo_id TEXT, project_id TEXT, project_by TEXT, filed_at TEXT, PRIMARY KEY(node_id, source, session_id))`：本人不经过 Alex、直接在设备的编程工具里聊的会话，只有目录。来源是 `cc`、`codex`、`agy`、`cursor`、`opencode`。正文和目录路径不离开设备，标题先遮住密钥和联系方式，最多 80 字；工具没有给标题时，用第一句话的开头。子任务、程序发起的、已归档的和 Alex 自己开的不登记。`device_session_scans(node_id TEXT, source TEXT, problem TEXT, at TEXT, PRIMARY KEY(node_id, source))` 记每个来源上次扫描的时间和没读全的原因。重新扫描时，读全了的来源里已经没有的会话去掉，没读全的只增不减，留下的归类不变。`repo` 是会话所在仓库的地址，不带凭据；没有远程地址的只有 `repo_id`。`project_by` 是 `suggested` 时只是建议：仓库只属于一个项目的由 Hub 直接建议，其余由助手看标题和仓库用 `alex_device_sessions` 的 `suggest` 给，都要本人在设备页确认；`owner` 是本人定的，之后的建议不再改它，没有项目就是不归，`filed_at` 是他归的时间，24 小时内左栏里一直露着，不进「还有 N 条」，没有手动收起的项目也展开。左栏的对话列表把它们和 Alex 的对话排在一起，都算已完成，没有置顶、归档和归到一件事，点开是 `/nodes/{设备}/sessions/{来源}/{编号}`
- `products(id TEXT PRIMARY KEY, thread_id TEXT, mission_id TEXT, session_id TEXT, message_id TEXT, place TEXT, kind TEXT, title TEXT, note TEXT, commit_id TEXT, url TEXT, path TEXT, node_id TEXT, repository TEXT, files_json TEXT, file_count INTEGER, added INTEGER, removed INTEGER, asset_id TEXT, content_type TEXT, state TEXT, known INTEGER, version TEXT, reason TEXT, checked TEXT, unchecked TEXT, created_at TEXT, changed_at TEXT, UNIQUE(thread_id, place))`：一条对话做出来的东西。`kind` 是 `code`、`page`、`picture`、`media`、`file`、`change`、`finding`。执行器用 `alex_product` 记下，同一条对话里同一个提交、网址、文件或标题只有一行。登记过「等提交进分支」的，那个提交自动在里面。`known=1` 的状态是 Alex 查到的：提交由那台设备的 `hub.commit_facts` 核对，查不到就不记；上线到哪一步照 `publishing/` 里各项目的发布记录走，从那里撤下以后留着最后的状态。其余状态是执行器说的，页面上分得出。文件留一份私有副本在 `assets`，原文件删了还能打开
- `results(id TEXT PRIMARY KEY, title TEXT, summary TEXT, thread_id TEXT, message_id TEXT, mission_id TEXT, closed TEXT, guessed INTEGER, created_at TEXT, changed_at TEXT)`：本人看的一件事项，按一个能验收的结果来划。`products.result_id` 指着它，所以一条对话可以有好几件，一件也可以跨几条对话。`thread_id`、`message_id` 是从哪条对话的哪句话开始的，页面上的原话从那里现取，撤回了就不显示。到哪一步由产物的状态和那条对话在做什么算出来，不存；`closed` 只记本人说的做完（`done`）和不要了（`dropped`）。`guessed=1` 的没有人起过名，它的产物归到别处以后就删掉。`missions` 是另一回事：它管一条对话怎么自己往下走（等条件、验收、排队），等一个提交不会多出一件事项；本人自己新建的那种记在 `mission_id`，做出东西以后归进去，仍用他起的名字。`products.before_asset` 是一张图改之前的样子
- `workdirs(id TEXT PRIMARY KEY, node_id TEXT, abs_path TEXT, git_root TEXT, vcs_type TEXT, label TEXT, created_at TEXT)`
- `device_session_words(node_id TEXT, source TEXT, session_id TEXT, n INTEGER, mine INTEGER, at TEXT, text TEXT, PRIMARY KEY(node_id, source, session_id, n))`：登记的会话里双方说过的话，按先后编号。扫描后、设备重新连上后由 Hub 在后台逐条取，本人点开还没导入的那条时先取它。密钥在设备上先遮住，中间的步骤和图片不导入。上面 `device_sessions` 那条说的「只有目录、正文不离开设备」以这里为准，只有目录路径仍不离开设备；正文导入过的会话，原设备上没有了也留着。`device_sessions` 另有两列：`words_of` 是导入时那条会话的 `updated_at`，两者不同就还要再取；`words_note` 是缺了什么、为什么没导入，有这句的下次扫描后重试。只能看，不能接着聊。
- `chats(id TEXT PRIMARY KEY, channel TEXT, external_chat_id TEXT, agent_id TEXT, persona_id TEXT, active_thread_id TEXT, created_at TEXT, UNIQUE(channel, external_chat_id))`
- `threads(id TEXT PRIMARY KEY, chat_id TEXT, agent_id TEXT, persona_id TEXT, mission_id TEXT, target_node_id TEXT, workdir_id TEXT, title TEXT, status TEXT, slot_state TEXT, queue_rank INTEGER, created_at TEXT, updated_at TEXT, begun_by TEXT, came_from TEXT, topic_id TEXT, topic_by TEXT, pinned_at TEXT, project_id TEXT, project_by TEXT)`。`came_from` 是从哪条对话开出来的，写了不改；`topic_id` 是归在哪件事里，可以改，自成一件时就是自己的编号；`topic_by` 是凭什么归的：`from` 来源或同一个定时任务，`goal` 同一个事项，`owner` 本人，空着是没人归过；`pinned_at` 是本人什么时候置顶的，空着是没有置顶，只管左栏里的位置，不进上下文，也不动 `updated_at`；`project_id`、`project_by` 是归在哪个项目下面、谁归的（`owner` 本人，`alex` 按内容，见 [runtime-and-permissions.md](runtime-and-permissions.md) 1.2），`owner` 而没有项目是本人不让它归进去
- `topic_moves(change TEXT, at TEXT, thread_id TEXT, from_topic TEXT, from_by TEXT, to_topic TEXT, to_by TEXT, sure REAL, among TEXT, undone_at TEXT, PRIMARY KEY(change, thread_id))`：对话每次换话题留一行，一次改动里挪的几条共用一个 `change`，撤回按它整批退。`sure` 和 `among`（把握、当时的候选）留给以后的自动归类
- `sessions(id TEXT PRIMARY KEY, thread_id TEXT, node_id TEXT, harness TEXT, model TEXT, effort TEXT, permission_mode TEXT, cwd TEXT, worktree_path TEXT, scope_roots_json TEXT, status TEXT, cli_session_ref TEXT, cli_resume_cmd TEXT, prefix_hash TEXT, tools_hash TEXT, ledger_json TEXT, created_at TEXT, updated_at TEXT)`

### 1.2 消息、FTS5 全文索引、Mission 与 Vault

- `messages(id TEXT PRIMARY KEY, chat_id TEXT, thread_id TEXT, session_id TEXT, sender_type TEXT, sender_id TEXT, direction TEXT, content TEXT, truncated INTEGER, transcript_ref TEXT, token_estimate INTEGER, created_at TEXT)`。`sender_type=user` 的 `content` 是原话全文，不截断；`truncated=1` 的只有回答，以及旧版本存下的长话
- `messages_fts`: `CREATE VIRTUAL TABLE messages_fts USING fts5(message_id UNINDEXED, thread_id UNINDEXED, content);` + `AFTER INSERT` / `AFTER DELETE` 触发器保持同步。
- `missions(id TEXT PRIMARY KEY, agent_id TEXT, title TEXT, status TEXT, current_revision_no INTEGER, current_revision_id TEXT, ledger_json TEXT, created_at TEXT, updated_at TEXT)`
  - 触发器：`BEFORE DELETE ON missions BEGIN SELECT RAISE(ABORT, 'mission delete forbidden'); END;`
- `mission_revisions(id TEXT PRIMARY KEY, mission_id TEXT, revision_no INTEGER, goal TEXT, constraints_json TEXT, milestones_json TEXT, author_id TEXT, reason TEXT, created_at TEXT, UNIQUE(mission_id, revision_no))`
  - 触发器：`BEFORE DELETE` 与 `BEFORE UPDATE` 均 `RAISE(ABORT, ...)`，保证修订史只追加不可篡改。
- `tasks(id TEXT PRIMARY KEY, mission_id TEXT, parent_task_id TEXT, thread_id TEXT, title TEXT, acceptance_criteria TEXT, status TEXT, owner_node_id TEXT, report_summary TEXT, transcript_ref TEXT, created_at TEXT, updated_at TEXT)`
- `approvals(id TEXT PRIMARY KEY, session_id TEXT, thread_id TEXT, node_id TEXT, kind TEXT, payload_json TEXT, status TEXT, resolver TEXT, expires_at TEXT, created_at TEXT, resolved_at TEXT)`
- `triggers(id TEXT PRIMARY KEY, agent_id TEXT, mission_id TEXT, kind TEXT, schedule_expr TEXT, coalesce_key TEXT, enabled INTEGER, paused_by_restore INTEGER, next_run_at TEXT, last_run_at TEXT, project_id TEXT, report TEXT, state_json TEXT)`。`schedule_expr` 的钟点按 Hub 本机时区理解，两个时间存 UTC。全部暂停存在 `system_state` 的 `triggers-paused`，不改各行的 `enabled`；恢复时把已过的点挪到下一次，单次的记成没跑成
  - `project_id`：在哪个项目里跑，空为不指定。`report`：做完后发到哪，`feishu` 是飞书私聊，`web` 或空是只在网页看
  - `state_json`：两次运行之间要记住的事（`domain.TriggerState`）。`fault` 是到点没跑成的那一次，`waits` 是到点了还在等什么，`skipped` 是因为上一轮没做完连着跳过了几次，`held` 是从什么时候起被合并键相同的另一个任务占着，`retry` 是碰到限流的哪一次要再试、是否已经作罢，`left` 是正在写下、还没登记成一次运行的对话、会话和消息的编号；`counted`、`anew`、`told` 用当时最近一次运行开头那条消息的 `rowid` 记一个时刻，系统时钟改了也不受影响
  - 到点的那次和它开的那一轮在同一个事务里落库，`next_run_at` 对不上就不落，所以同一个到点时间只会真正跑一遍。从没有这一列的版本升级时，`counted` 记到当时最后一次运行，以前的失败不算进连败
  - 哪一轮属于哪个任务，只看那一轮 `instructions.item` 里的 `firing`（`store.Firing`：任务、开头那条消息、合并键、是不是手动试跑），它和到点那次一起落库，换执行器接手时照抄；`messages.sender_id` 不作数。升级时按旧规则补一次，记在 `system_state` 的 `task_runs_marked`。`/api/v1/chat/send` 和 `/api/v1/intake/send` 的 `channel` 只收空、`web` 和 `cli`
- `outbox(id TEXT PRIMARY KEY, channel TEXT, chat_id TEXT, thread_id TEXT, idempotency_key TEXT UNIQUE, payload_json TEXT, status TEXT, retry_count INTEGER, created_at TEXT, updated_at TEXT)`
  - 每条飞书来信占一行，键为 `feishu-reply-` 加消息编号。`payload_json.shown` 记已经给本人看到什么：`turn`（由哪一轮来答）、`card`、`message`、`reaction`（卡片、卡片所在消息和表情的编号）、`state`（最后要显示的状态）。服务重启后照它收尾。这句并进后一句时 `status` 为 `canceled`，不再单独回复
  - 本人私聊发来不带说明的附件时，只合并同一机器人、本人绑定、发件人、私聊和话题内紧接的消息。单件最多等 10 秒，多件最多等 30 秒，文字到达就开始处理。以第一件的发送时间计，满 1 分钟不再合并。每批最多 6 件。`kept.sent_at` 和 `kept.first_part` 保留原发送时间，`with` 记录并到哪句，`parts` 记录每个附件的来源。
  - 读取失败或在等文字时撤回已并入的附件，整批不派给助手。失败消息的 `missing_files` 只保存发送和失败时间。同一来源紧接着的一句未另指对话的文字，在 1 分钟内可获知上一批未送达。没有指定原对话的多件新批次或这样的追问，会另开对话，不带旧附件、旧执行器会话和跨对话近况。单独发送一张图片或一个文件时，分类器仅看到本条的附件数量，不把助手补给执行器的提示当作本人原话。分类器判断出接着哪条对话时按判断归入，否则另开对话。明确引用和新开命令仍按原规则处理。
- `routes`：每句话被送到了哪里、为什么，供回执、反问和挪动使用。`quoted` 是被引用的那条消息的编号，内容每次从 `messages` 现取
- `usage_events(id TEXT PRIMARY KEY, session_id TEXT, thread_id TEXT, mission_id TEXT, node_id TEXT, harness TEXT, model TEXT, input_tokens INTEGER, cached_input_tokens INTEGER, cache_write_tokens INTEGER, output_tokens INTEGER, cost_usd REAL, prefix_reused INTEGER, context_tokens INTEGER, context_window INTEGER, created_at TEXT, was_input INTEGER, was_cached INTEGER, was_output INTEGER, was_cost REAL, restarted INTEGER)`。前面几列是执行器报来的原数。Claude 的费用和 Antigravity 的全部数字是整段对话的累计，触发器在写入时把同一会话里不大于这次的最近一次累计记进 `was_*`，读的时候相减，找不到就整笔算。`restarted=1` 表示这次报得比上一次小。先后按写入顺序，不看时钟。预算的今日花费也从这里按本机零点求和
- `vault_secrets(name TEXT PRIMARY KEY, scope TEXT, ciphertext BLOB, nonce BLOB, updated_at TEXT)` — 使用启动/导出的 256-bit 主密钥执行 **AES-256-GCM** 加解密；`alex hub init` 将恢复密钥（Base64/Hex 文本文件 `0600`）导出到用户指定安全位置。
- `system_state(key TEXT PRIMARY KEY, value TEXT)` — 存储 `hub_instance_id`、`schema_version`、`restore_flag`、`node_seq` 等。

---

## 二、Node 本地幂等日志（`journal.db`）

- `inbound_commands(command_id TEXT PRIMARY KEY, session_id TEXT, kind TEXT, status TEXT, result_json TEXT, received_at TEXT)` — 收到重复 `command_id` 时直接返回既有状态，绝不重复拉起 CLI 进程。
- `outbound_events(node_event_seq INTEGER PRIMARY KEY AUTOINCREMENT, session_id TEXT, event_type TEXT, payload_json TEXT, hub_acked INTEGER DEFAULT 0, created_at TEXT)` — 断线重连后按 `last_hub_acked_seq` 严格保序补传。
- `active_worktrees(worktree_path TEXT PRIMARY KEY, repo_root TEXT, branch_name TEXT, session_id TEXT, created_at TEXT)` — 崩溃恢复与清理依据。
- `turn_changes(session_id TEXT PRIMARY KEY, root TEXT, before_commit TEXT, after_commit TEXT, running TEXT)` — 直接改仓库的那一轮前后两份快照，用来回答改了哪些文件。

---

## 三、核心协议边界（`internal/protocol`）

1. **Hub <-> Node WSS 控制面协议（JSON-RPC 帧）**：
   - `node.register` / `node.heartbeat`（携带 `labels`、`harnesses`、`last_node_event_seq`）
   - `hub.dispatch_command`（`command_id`、`session_id`、`harness`、`model`、`cwd`、`scope_roots`、`worktree_mode`、`prefix_block`、`ledger_block`、`user_prompt`、`approval_mode`）
   - `node.harnesses`（执行器起不来或恢复时，设备主动报最新状态，格式同刷新目录的回复）
   - `hub.device_session_words`（`{source, id, from}`，回这条会话里从第几句起双方说过的话，一次约 1 MB，`more` 表示后面还有）
   - `hub.device_sessions`（不带参数，回本人在这台设备的编程工具里聊过哪些会话，只有来源、编号、标题、时间和仓库地址，设备最多看 50 秒。设备页的「扫描并登记」和助手的 `alex_device_sessions` 用它）
   - `hub.turn_changes`（只带 `session_id`，回这个对话改了哪些文件和差异，有上限）
   - `hub.steer_turn` / `hub.interrupt_turn` / `hub.resolve_approval`。`hub.steer_turn` 等执行器说收下才回成功，同一 `command_id` 只加一次；`hub.dispatch_command` 回 `-32003` 表示设备正忙或正在退出，Hub 把话留着再派
   - `node.event`（附带单调 `node_event_seq`：`session.started`、`assistant.delta`、`assistant.message`、`approval.requested`、`usage.reported`、`session.completed`、`session.error`）
   - `hub.ack_events`（批量确认 `up_to_seq`）
2. **Node <-> CLI `alex mcp-shim`（Stdio MCP <-> UDS）**：
   - CLI 启动时通过短路径 UDS（`/tmp/alex-<uid>/<8hex>.sock`）连接 Node 托管的 `uds_mcp`。
   - Node 转发至 Hub `MCPGateway` 执行 `Agent`/`Persona` 工具白名单及 `scope_roots` 校验；**CLI 子进程 `ENV` 严禁注入任何 `ALEX_*` 鉴权 Token 或 Vault Secret**。
   - **Byte-Identical Prefix Freeze 契约**：同一 Session 生命周期内，静态系统指令与 MCP `tools/list` 必须保持按名称排序且字节稳定（仅将动态 Ledger/队列状态作为 `<alex_delta>` 附在当前轮次末尾），最大限度保障 Prompt Cache 复用率。
3. **Working-State Ledger 与有界任务报告规范**：
   - **Ledger 预算**：每个 Thread/Mission 维护紧凑 JSON `WorkingStateLedger`（目标、约束、完成标准、已完成里程碑、阻塞/待审批项、下一动作、关键文件引用），序列化注入大小强制裁剪至 **`<= 500` tokens**（约 `<= 1800` 字节）。约束和完成标准取自当前版本，合起来最多 10 条，每条最多 200 字，勾过的写明已完成。它们只用目标、阻塞和下一动作留下的空位：放不下时先去掉历史里程碑和文件引用，再缩短每一条，再减条数，写明没写全或还有几条；目标不因为它们变短。`alex_mission_status` 给目标、约束和完成标准的全文。
   - **Task Report 预算**：子任务原始日志落盘至引用路径（`transcript_ref`），入库与注入主对话的 `report_summary` 严格截断至 **`<= 4000` tokens**（超出时保留头 `~800` tokens + 尾 `~800` tokens + `transcript_ref`）。只管模型和子任务的产出，本人的原话不在此列。
   - **Waiting Approval 槽位释放**：当运行中 `Session` 进入 `waiting_approval` 时，立即让出所在设备的位置，让其他排队的任务先行推进；审批结果回传后重新排队恢复执行。
   - **位置按设备算**：每台设备默认同时做 4 件，存在 `system_state` 的 `device_turns`，设备页可以改（1 到 20）。规则见 [runtime-and-permissions.md](runtime-and-permissions.md)。
