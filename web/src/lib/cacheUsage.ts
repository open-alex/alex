import type { RunDTO, UsageTotalsDTO } from "../api/client";

type Sample = Pick<UsageTotalsDTO, "uncertain_runs" | "cache_sample_input" | "cache_read_tokens" | "cache_write_tokens" | "cache_read_samples" | "cache_write_samples">;

const count = (n: number) => n.toLocaleString("zh-CN");

export function cacheSummary(s: Sample, runs: number) {
  const input = s.cache_sample_input;
  const read = s.cache_read_tokens;
  const rate = input > 0
    ? `读取 ${count(read)} / ${count(input)}（${(100 * read / input).toFixed(1)}%） · 未命中 ${count(input - read)}`
    : "读取未知";
  const write = s.cache_write_samples ? count(s.cache_write_tokens) : "未知";
  const uncertain = s.uncertain_runs ? " · 口径未明 "+s.uncertain_runs+" 次（原报计入总量，未计入命中率）" : "";
  return `缓存${rate} · 写入 ${write} · 读/写覆盖 ${s.cache_read_samples ?? 0}/${runs}、${s.cache_write_samples ?? 0}/${runs} 次${uncertain}`;
}

export function sessionUsage(runs: RunDTO[]) {
  let input = 0, output = 0;
  const s: Sample = {uncertain_runs:0,cache_sample_input: 0, cache_read_tokens: 0, cache_write_tokens: 0, cache_read_samples: 0, cache_write_samples: 0};
  for (const r of runs) {
    const n = r.tokens_in ?? 0;
    input += n;
    output += r.tokens_out ?? 0;
    if (!knownUsage(r)) { s.uncertain_runs++; continue; }
    if (n > 0 && r.cache_read_tokens != null) {
      s.cache_sample_input += n;
      s.cache_read_tokens += r.cache_read_tokens;
      s.cache_read_samples++;
    }
    if (n > 0 && r.cache_write_tokens != null) {
      s.cache_write_tokens += r.cache_write_tokens;
      s.cache_write_samples++;
    }
  }
  return `输入 ${count(input)} · 输出 ${count(output)} · ${cacheSummary(s, runs.length)}`;
}

export function knownUsage(run: RunDTO) {
  return ["prompt", "codex-0.174.0-initial", "codex-0.174.0-delta"].includes(run.usage_basis ?? "");
}

export function runUsage(run: RunDTO) {
  const resume = run.cold_retry ? "失效后冷重试" : run.resume_requested == null ? "原生续接未知" : run.resume_requested ? "已请求原生续接" : "冷启动";
  const basis = run.usage_basis === "codex-0.174.0-delta" ? "同线程累计差分" :
    run.usage_basis === "codex-reset" ? "计数回退" :
    run.usage_basis === "codex-unbased" ? "无可比基线" :
    knownUsage(run) ? "本次调用" : "口径未明";
  const raw = run.reported_input == null ? "" :
    " · 原报输入/输出 " + run.reported_input + "/" + (run.reported_output ?? "—") +
    " · 原报读取/写入 " + (run.reported_read ?? "—") + "/" + (run.reported_write ?? "—");
  return [resume, basis, sessionUsage([run])].join(" · ") + raw;
}
