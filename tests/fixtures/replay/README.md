# Recorded Replay Fixtures (R-layer)

Anonymized NDJSON fixtures replayed deterministically through the real
`ClaudeAdapter`, `CodexAdapter`, and `AgyAdapter` parsers (`make e2e-replay`).

## Anonymization rules
- Synthetic IDs only (`ses-replay-*`, `thr-replay-*`, `conv-replay-*`, `turn-replay-*`).
- Generic model placeholders (`claude-model-replay`, `codex-model-replay`, `agy-model-replay`).
- No real tokens, API keys, emails, usernames, hostnames, or internal IP addresses.
