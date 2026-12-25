# Recorded Replay Fixtures (R-layer)

Anonymized NDJSON fixtures replayed deterministically through the real
`ClaudeAdapter`, `CodexAdapter`, and `AgyAdapter` parsers (`make e2e-replay`).

## Anonymization rules
- Synthetic IDs only (`ses-replay-*`, `thr-replay-*`, `conv-replay-*`, `turn-replay-*`).
- Generic model placeholders (`claude-model-replay`, `codex-model-replay`, `agy-model-replay`).
- No real tokens, API keys, emails, usernames, hostnames, or internal IP addresses.

## 真实报文取样

目录里现有的文件是精简过的样例，没有记命令行版本和取样日期，只用来测解析。

`turn_rate_limit.ndjson` 四份是照官方类型写的，**没见过真实的限额报文**，拿到以后要换掉。

| 执行器 | 字段照哪里写 | 说明 |
| --- | --- | --- |
| Codex | codex-cli 0.179.0，`codex app-server generate-ts` 生成的 `TurnError`、`CodexErrorInfo`、`RateLimitSnapshot` | `resetsAt` 是秒 |
| Claude | `@anthropic-ai/claude-agent-sdk` 0.3.354（命令行 2.1.354）`sdk.d.ts` 的 `SDKAssistantMessageError`、`SDKRateLimitInfo`、`SDKResultMessage` | `resetsAt` 是秒，来自命令行自己的说明文字 |
| Antigravity | 1.2.6 版更新说明提到出错时在 stderr 写一行 `AGY_ERROR: {...}`，含状态、错误码、能否重试 | 字段名没有公布，只认规范状态名（如 `RESOURCE_EXHAUSTED`），认不出就原样显示 |
| Pi | 1.5.2，只有 `errorMessage` 一段文字，状态码在最前面 | 没有恢复时间 |

压缩前文的通知是真实报文，2026-12-25 取的，去掉了正文和编号，两份都叫 `compacted.ndjson`：

| 执行器 | 版本 | 报文里有什么 |
| --- | --- | --- |
| Claude | 2.1.354 | 开始和失败都写在 `status` 里，做成了才有一条 `compact_boundary`，后面跟着一条自动生成的摘要（`isSynthetic`） |
| Codex | codex-cli 0.179.0 | 只有 `item/started`、`item/completed` 里的 `contextCompaction`。类型里还列着的 `thread/compacted` 没有发 |

先答应、后台接着做的步骤也是照类型写的，**没见过真实报文**，用例在 `internal/adapter/claude_tasks_test.go`：

| 执行器 | 字段照哪里写 | 说明 |
| --- | --- | --- |
| Claude | 同上版本 `sdk.d.ts` 的 `task_started`、`task_updated`、`task_notification`，`sdk-tools.d.ts` 的 `backgroundTaskId`、`async_launched`、`remote_launched`、`detachedToolCall` | 这些字段名在 2.1.354 的程序文件里都找得到 |
| Codex | codex-cli 0.179.0 `ThreadItem` 的 `subAgentActivity`、`dynamicToolCall` | 助手做了什么不在报文里 |
| Antigravity | 只按 1.6.3 程序文件里的工具名认出助手（`*_subagent`） | 后台命令认不出来 |

下表六个问题要靠真实报文回答，用 `tests/live/` 取。拿到之前写「没拿到」，不拿样例或替身的输出当答案。

| 问题 | 样本名 | Codex | Claude |
| --- | --- | --- | --- |
| 停止或报错后能否续接 | `resume` | 没拿到 | 没拿到 |
| 工具清单变了能否续接 | `tools` | 没拿到 | 没拿到 |
| 权限询问能否和隔离参数同用，能挂多久 | `approval` | 没拿到 | 没拿到 |
| 插话被拒返回什么 | `steer` | 没拿到 | 不适用，一轮一个进程 |
| 会话打不开时报什么错 | `missing` | 没拿到 | 没拿到 |
| 用量报文长什么样 | `usage` | `last` 是一次请求，`total` 是会话累计。重新打开会话时先按上一轮的编号重报一次，不能再算（0.179.0，2026-12-23） | `usage` 是这一轮，`total_cost_usd` 和 `modelUsage` 是会话累计。停掉的一轮照样有 `result`；被强杀的没有，见 `usage_killed`，它的花费也不在后面的累计里（2.1.354，2026-12-23） |

样本放进 `<命令行>/<样本名>.ndjson`，并把这里改成结论、命令行版本和取样日期。
用量样本只留用量、模型和轮次的开头结尾，正文不收。
