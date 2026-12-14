import type { RunDTO, UsageTotalsDTO } from "../api/client";

type Sample = Pick<
  UsageTotalsDTO,
  "uncertain_runs" | "cache_sample_input" | "cache_read_tokens" | "cache_write_tokens" | "cache_read_samples" | "cache_write_samples"
>;

export const count = (n: number) => n.toLocaleString("zh-CN");

export interface TokenStatsResult {
  tokens_in: number;
  tokens_out: number;
  inputs: number;
  outputs: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  cache_sample_input: number;
  cache_read_samples: number;
  cache_write_samples: number;
  uncertain_runs: number;
  invalid: number;
  rate: number | null;
}

export function tokenStats(runs: RunDTO[]): TokenStatsResult {
  const s: TokenStatsResult = {
    tokens_in: 0,
    tokens_out: 0,
    inputs: 0,
    outputs: 0,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
    cache_sample_input: 0,
    cache_read_samples: 0,
    cache_write_samples: 0,
    uncertain_runs: 0,
    invalid: 0,
    rate: null,
  };
  for (const r of runs) {
    const n = r.tokens_in ?? 0;
    const o = r.tokens_out ?? 0;
    if (r.tokens_in != null) {
      s.tokens_in += n;
      s.inputs++;
    }
    if (r.tokens_out != null) {
      s.tokens_out += o;
      s.outputs++;
    }
    if (!knownUsage(r)) {
      s.uncertain_runs++;
      continue;
    }
    if (r.cache_read_tokens != null) {
      if (n > 0 && r.cache_read_tokens >= 0 && r.cache_read_tokens <= n) {
        s.cache_sample_input += n;
        s.cache_read_tokens += r.cache_read_tokens;
        s.cache_read_samples++;
      } else {
        s.invalid++;
      }
    }
    if (r.cache_write_tokens != null && n > 0 && r.cache_write_tokens >= 0 && r.cache_write_tokens <= n) {
      s.cache_write_tokens += r.cache_write_tokens;
      s.cache_write_samples++;
    }
  }
  if (s.cache_sample_input > 0) {
    s.rate = Math.max(0, Math.min(1, s.cache_read_tokens / s.cache_sample_input));
  }
  return s;
}

export function rateLabel(s: Pick<TokenStatsResult, "rate">): string {
  return s.rate == null ? "—" : `${(s.rate * 100).toFixed(1)}%`;
}

export function usageMethod(run: RunDTO): string {
  const resume = run.cold_retry
    ? "失效后冷重试"
    : run.resume_requested == null
      ? "启动方式未记录"
      : run.resume_requested
        ? "已请求原生续接"
        : "冷启动";
  const basis =
    run.usage_basis === "codex-cumulative-delta" ||
    run.usage_basis === "codex-0.174.0-delta" ||
    run.usage_basis === "agy-cumulative-delta"
      ? "同线程累计差分"
      : run.usage_basis === "claude-per-turn"
        ? "单轮分桶"
        : run.usage_basis === "codex-reset" || run.usage_basis === "agy-reset"
          ? "计数回退（未计入缓存统计）"
          : run.usage_basis === "codex-unbased" || run.usage_basis === "agy-unbased"
            ? "无可比基线"
            : knownUsage(run)
              ? "已确认口径"
              : "口径未明";
  return `${resume} · ${basis}`;
}

export function compactRunTokenSummary(run: RunDTO): string | null {
  if (!knownUsage(run)) return null;
  const inTok = run.tokens_in ?? 0;
  const outTok = run.tokens_out ?? 0;
  if (inTok <= 0 && outTok <= 0) return null;
  const fmtCompact = (v: number) =>
    v >= 1_000_000 ? `${(v / 1_000_000).toFixed(1)}M` : v >= 1_000 ? `${(v / 1_000).toFixed(1)}K` : String(v);
  const parts = [`输入 ${fmtCompact(inTok)}`, `输出 ${fmtCompact(outTok)}`];
  if (inTok > 0 && run.cache_read_tokens != null && run.cache_read_tokens >= 0 && run.cache_read_tokens <= inTok) {
    parts.push(`缓存命中 ${((run.cache_read_tokens * 100) / inTok).toFixed(1)}%`);
  }
  return parts.join(" · ");
}

export function cacheSummary(s: Sample, runs: number) {
  const input = s.cache_sample_input;
  const read = s.cache_read_tokens;
  const rate =
    input > 0
      ? `读取 ${count(read)} / ${count(input)}（${((100 * read) / input).toFixed(1)}%） · 未命中 ${count(Math.max(0, input - read))}`
      : "读取未知";
  const write = s.cache_write_samples ? count(s.cache_write_tokens) : "未知";
  const uncertain = s.uncertain_runs ? ` · 口径未明 ${s.uncertain_runs} 次（未计入总量与命中率）` : "";
  return `缓存${rate} · 写入 ${write} · 读/写覆盖 ${s.cache_read_samples ?? 0}/${runs}、${s.cache_write_samples ?? 0}/${runs} 次${uncertain}`;
}

export function sessionUsage(runs: RunDTO[]) {
  let input = 0,
    output = 0;
  const s: Sample = {
    uncertain_runs: 0,
    cache_sample_input: 0,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
    cache_read_samples: 0,
    cache_write_samples: 0,
  };
  for (const r of runs) {
    if (!knownUsage(r)) {
      s.uncertain_runs++;
      continue;
    }
    const n = r.tokens_in ?? 0;
    input += n;
    output += r.tokens_out ?? 0;
    if (n > 0 && r.cache_read_tokens != null && r.cache_read_tokens >= 0 && r.cache_read_tokens <= n) {
      s.cache_sample_input += n;
      s.cache_read_tokens += r.cache_read_tokens;
      s.cache_read_samples++;
    }
    if (n > 0 && r.cache_write_tokens != null && r.cache_write_tokens >= 0 && r.cache_write_tokens <= n) {
      s.cache_write_tokens += r.cache_write_tokens;
      s.cache_write_samples++;
    }
  }
  return `输入 ${count(input)} · 输出 ${count(output)} · ${cacheSummary(s, runs.length)}`;
}

export function knownUsage(run: RunDTO) {
  return run.usage_known === true;
}

export function runUsage(run: RunDTO) {
  const resume = run.cold_retry
    ? "失效后冷重试"
    : run.resume_requested == null
      ? "原生续接未知"
      : run.resume_requested
        ? "已请求原生续接"
        : "冷启动";
  const basis =
    run.usage_basis === "codex-cumulative-delta" ||
    run.usage_basis === "codex-0.174.0-delta" ||
    run.usage_basis === "agy-cumulative-delta"
      ? "同线程累计差分"
      : run.usage_basis === "codex-reset" || run.usage_basis === "agy-reset"
        ? "计数回退"
        : run.usage_basis === "codex-unbased" || run.usage_basis === "agy-unbased"
          ? "无可比基线"
          : knownUsage(run)
            ? "本次调用"
            : "口径未明";
  const raw =
    run.reported_input == null
      ? ""
      : ` · 原报输入/输出 ${run.reported_input}/${run.reported_output ?? "—"} · 原报读取/写入 ${run.reported_read ?? "—"}/${run.reported_write ?? "—"}`;
  return [resume, basis, sessionUsage([run])].join(" · ") + raw;
}
