import { useState } from "react";
import { ArrowDownLeft, ArrowUpRight, ChevronDown } from "lucide-react";
import type { RunDTO } from "../../api/client";
import { tokenStats, rateLabel, usageMethod, count } from "../../lib/cacheUsage";
import "./tokenUsage.css";

export function TokenUsage({
  runs,
  selected,
  single = false,
}: {
  runs: RunDTO[];
  selected?: RunDTO;
  single?: boolean;
}) {
  const [which, choose] = useState("");
  const picked = runs.find((r) => r.id === which);
  const singleRun = single || runs.length === 1 ? runs.at(-1) : picked;
  const records = singleRun ? [singleRun] : runs;
  const s = tokenStats(records);
  const size = records.length;
  const show = (n: number, known: number) => (known ? count(n) : "未上报");
  const rate = rateLabel(s);

  if (!runs.length) {
    return (
      <section className="token-box" aria-label="Token 用量">
        <strong>Token 用量</strong>
        <p>暂无运行记录</p>
      </section>
    );
  }

  return (
    <section className="token-box" aria-label="Token 用量">
      <div className="token-header">
        <strong>Token 用量</strong>
        {single ? (
          <small>本次运行</small>
        ) : runs.length === 1 ? (
          <small>会话合计 · 1 次运行</small>
        ) : (
          <select aria-label="用量统计范围" value={picked?.id || ""} onChange={(e) => choose(e.target.value)}>
            <option value="">会话合计 · {runs.length} 次</option>
            {runs
              .map((r, j) => (
                <option key={r.id} value={r.id}>
                  {j === runs.length - 1 ? "最近运行" : `第 ${j + 1} 次运行`} ·{" "}
                  {r.model || r.harness_instance_id}
                </option>
              ))
              .reverse()}
          </select>
        )}
      </div>

      <div className="token-io">
        <div>
          <span>
            <ArrowDownLeft />
            输入
          </span>
          <b>{show(s.tokens_in, s.inputs)}</b>
        </div>
        <div>
          <span>
            <ArrowUpRight />
            输出
          </span>
          <b>{show(s.tokens_out, s.outputs)}</b>
        </div>
      </div>

      <div className="token-headline">
        <strong>缓存命中率</strong>
        <b>{rate}</b>
      </div>
      {s.rate != null && (
        <div
          className="token-bar"
          role="meter"
          aria-label="缓存命中率"
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={Number((s.rate * 100).toFixed(1))}
        >
          <div style={{ width: `${s.rate * 100}%` }} />
        </div>
      )}

      <dl>
        <div>
          <dt>缓存读取</dt>
          <dd>{show(s.cache_read_tokens, s.cache_read_samples)}</dd>
        </div>
        <div>
          <dt>未命中输入</dt>
          <dd>{s.rate == null ? "—" : count(Math.max(0, s.cache_sample_input - s.cache_read_tokens))}</dd>
        </div>
        <div>
          <dt>缓存写入</dt>
          <dd>{show(s.cache_write_tokens, s.cache_write_samples)}</dd>
        </div>
      </dl>

      <p>
        {s.rate == null
          ? s.uncertain_runs
            ? "计量口径未确认，无法计算命中率。"
            : s.invalid
              ? "缓存读数异常，无法计算命中率。"
              : "没有可用的缓存读取记录。"
          : `${count(s.cache_read_tokens)} / ${count(s.cache_sample_input)} 输入 Token 命中${s.cache_read_samples < size ? "（仅可比样本）" : ""}`}
      </p>
      {(s.cache_read_samples < size || s.cache_write_samples < size) && (
        <p>
          读取覆盖 {s.cache_read_samples}/{size} 次 · 写入覆盖 {s.cache_write_samples}/{size} 次
        </p>
      )}
      {s.uncertain_runs > 0 && <p>{s.uncertain_runs} 次口径未明，已排除在缓存统计之外。</p>}
      {s.invalid > 0 && <p>已排除异常的缓存读数。</p>}
      {singleRun && <p>{usageMethod(singleRun)}</p>}

      {!single && !picked && runs.length > 1 && (
        <button type="button" className="token-recent" onClick={() => choose(runs.at(-1)!.id)}>
          最近运行 <span>命中率 {rateLabel(tokenStats(runs.slice(-1)))}</span>
          <ArrowUpRight />
        </button>
      )}

      <details>
        <summary>
          <ChevronDown />
          统计口径与覆盖
        </summary>
        <p>
          命中率按口径已确认运行的缓存读取量之和除以对应输入量之和。读取和写入已包含在输入中，未命中部分包含写入。续接会话不代表命中缓存。
        </p>
        <p>
          读取覆盖 {s.cache_read_samples}/{size} 次 · 写入覆盖 {s.cache_write_samples}/{size} 次
        </p>
        {singleRun?.reported_input != null && (
          <p>
            驱动原报输入 / 输出：{count(singleRun.reported_input)} /{" "}
            {singleRun.reported_output == null ? "—" : count(singleRun.reported_output)}
            <br />
            原报读取 / 写入：{singleRun.reported_read == null ? "—" : count(singleRun.reported_read)} /{" "}
            {singleRun.reported_write == null ? "—" : count(singleRun.reported_write)}
          </p>
        )}
        {selected && selected.id !== singleRun?.id && runs.length > 1 && (
          <button type="button" onClick={() => choose(selected.id)}>
            查看日志所选运行
          </button>
        )}
      </details>
    </section>
  );
}
