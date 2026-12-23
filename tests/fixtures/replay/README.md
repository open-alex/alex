# Recorded Replay Fixtures (R-layer)

Anonymized NDJSON fixtures replayed deterministically through the real
`ClaudeAdapter`, `CodexAdapter`, and `AgyAdapter` parsers (`make e2e-replay`).

## Anonymization rules
- Synthetic IDs only (`ses-replay-*`, `thr-replay-*`, `conv-replay-*`, `turn-replay-*`).
- Generic model placeholders (`claude-model-replay`, `codex-model-replay`, `agy-model-replay`).
- No real tokens, API keys, emails, usernames, hostnames, or internal IP addresses.

## 真实报文取样

目录里现有的文件是精简过的样例，没有记命令行版本和取样日期，只用来测解析。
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
