import { useState } from "react";
import type { UsageSummaryResponse } from "../api/client";
import { executionLabel } from "../components/ade/ExecutionLine";

type Sample = UsageSummaryResponse["audit"][number];
type Row = UsageSummaryResponse["recent"][number];
const fmt = (v: number) => v.toLocaleString("zh-CN");
const stamp = (s: string) =>
  new Date(s).toLocaleString("zh-CN", {
    hour12: false,
    month: "numeric",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
function hit(row: Sample) {
  return row.cache_sample_input > 0 ? (100 * row.cache_read_tokens) / row.cache_sample_input : null;
}
function change(a: number, b?: number) {
  if (b == null) return "缺少上期记录";
  if (b === a) return "与上期持平";
  return (a > b ? "比上期多 " : "比上期少 ") + fmt(Math.abs(a - b));
}
function cache(r: Row) {
  if (r.usage_known !== true) return "未确认口径";
  if (r.cache_read_tokens == null || r.tokens_in <= 0) return "未上报";
  if (r.cache_read_tokens < 0 || r.cache_read_tokens > r.tokens_in) return "数据异常";
  return ((r.cache_read_tokens * 100) / r.tokens_in).toFixed(1) + "%";
}
function download(data: UsageSummaryResponse) {
  if (data.partial) return;
  const columns = [
    "日期",
    "执行次数",
    "输入",
    "输出",
    "缓存命中输入",
    "缓存可比输入",
    "读取覆盖次数",
    "口径未明次数",
    "费用缺少可比口径次数","可比较费用（美元，仅完整日期）",
  ];
  const lines = data.daily.map((d) =>
    [
      d.date,
      d.runs,
      d.tokens_in,
      d.tokens_out,
      d.cache_read_samples ? d.cache_read_tokens : "",
      d.cache_read_samples ? d.cache_sample_input : "",
      d.cache_read_samples,
      d.uncertain_runs,
      d.cost_missing,
      d.cost_missing || !d.runs ? "" : d.cost_usd,
    ].join(","),
  );
  const uri = URL.createObjectURL(
    new Blob(["\ufeff" + [columns.join(","), ...lines].join("\r\n")], {
      type: "text/csv;charset=utf-8",
    }),
  );
  const a = document.createElement("a");
  a.href = uri;
  a.download = "alex-usage-" + data.range + "-" + data.generated_at.slice(0, 10) + ".csv";
  a.click();
  setTimeout(() => URL.revokeObjectURL(uri), 1000);
}
export function UsageLedger({ data, open }: { data: UsageSummaryResponse; open: (id: string) => void }) {
  const [term, search] = useState(""),
    [limit, more] = useState(10);
  const row = (data.audit??[]).find((x) => x.dimension === "total"),
    prev = data.previous;
  if (!row)
    return (
      <p className="ade-card p-4 text-sm">
        所选时段当前空间没有执行记录。订阅额度来自节点，按设备显示。
      </p>
    );
  const rate = hit(row),
    last = prev && hit(prev);
  const cards = [
    ["执行次数", fmt(row.runs), change(row.runs, prev?.runs)],
    [
      "上报输入 / 输出",
      fmt(row.tokens_in) + " / " + fmt(row.tokens_out),
      row.uncertain_runs
        ? "含 " + row.uncertain_runs + " 次口径未明的上报"
        : change(row.tokens_in, prev?.tokens_in) + " 输入",
    ],
    [
      "缓存命中率",
      rate === null ? "未知" : rate.toFixed(1) + "%",
      "读取覆盖 " +
        row.cache_read_samples +
        " / " +
        row.runs +
        " 次" +
        (rate !== null && last != null
          ? " · " + (rate - last >= 0 ? "+" : "") + (rate - last).toFixed(1) + " 个百分点"
          : ""),
    ],
    [
      "可核实口径估算",
      row.cost_missing === row.runs
        ? "未知"
        : "$" + row.estimated_usd.toFixed(4) + (row.cost_missing ? " 起" : ""),
      "不代表订阅实际扣费",
    ],
  ];
  const list = data.recent.filter((r) =>
    [r.title, r.model, r.harness, r.node, executionLabel(r.state)]
      .join(" ")
      .toLowerCase()
      .includes(term.toLowerCase().trim()),
  );
  return (
    <section className="space-y-3 text-sm" aria-label="当前空间用量">
      <header className="flex flex-wrap items-center gap-2">
        <strong>当前空间</strong>
        <span className="text-xs text-ink-2">
          {stamp(data.since)} – {stamp(data.generated_at)} · {data.timezone}
        </span>
        <button className="ws-link ml-auto" disabled={data.partial} title={data.partial?"数据超出范围，请缩短时段":"导出每日汇总，不含消息正文"} onClick={() => download(data)}>
          导出每日统计 CSV
        </button>
      </header>
      {data.partial && (
        <p className="text-orange">
          本期或上期超过 5,000 次，仅展示每期最近的 5,000 次，已关闭同期比较。
        </p>
      )}
      <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 xl:grid-cols-4">
        {cards.map(([title, value, hint]) => (
          <article key={title} className="ade-card min-w-0 space-y-2 p-4">
            <span className="text-xs text-ink-2">{title}</span>
            <strong className="block text-lg leading-tight tabular-nums break-words">{value}</strong>
            <small className="text-ink-2">{hint}</small>
          </article>
        ))}
      </div>
      <small className="block text-ink-2">
        上期为 {stamp(data.prior_start)} 至 {stamp(data.since)}
        ，两期时长相同。缓存按已上报、可比较的输入量加权。
      </small>
      <details className="ade-card p-4">
        <summary className="cursor-pointer font-medium">
          逐次查看 · 最近 {data.recent.length} 次执行
        </summary>
        <input
          className="my-3 w-full rounded-md border border-line bg-page px-3 py-2"
          type="search"
          aria-label="搜索执行记录"
          placeholder="按任务、对话、模型、设备或结果查找"
          value={term}
          onChange={(e) => {
            search(e.target.value);
            more(10);
          }}
        />
        {list.slice(0, limit).map((r) => (
          <div key={r.id} className="border-t border-line py-3">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <strong>{r.title}</strong>
              {r.thread_id && (
                <button className="ws-link" onClick={() => open(r.thread_id)}>
                  打开会话 ↗
                </button>
              )}
            </div>
            <p className="text-xs leading-6 text-ink-2">
              {stamp(r.created_at)} · {executionLabel(r.state)} · {r.harness} / {r.model || "默认模型"} ·{" "}
              {r.node || "未分配"} ·{" "}
              {r.cold_retry
                ? "失效重试"
                : r.resume_requested == null
                  ? "启动方式未知"
                  : r.resume_requested
                    ? "请求续接"
                    : "冷启动"}
            </p>
            <p className="text-xs text-ink-2">
              输入 {fmt(r.tokens_in)} · 输出 {fmt(r.tokens_out)} · 缓存命中率 {cache(r)} · 缓存写入{" "}
              {r.cache_write_tokens == null ? "未知" : fmt(r.cache_write_tokens)} · 工具活动 {r.tools} 条
              · {r.cost_known?"估算 $"+r.cost_usd.toFixed(4):"费用未知"}
            </p>
          </div>
        ))}
        {!list.length && <p>没有匹配的执行记录</p>}
        {list.length > limit && (
          <button className="ws-link" onClick={() => more(limit + 10)}>
            显示更多
          </button>
        )}
      </details>
    </section>
  );
}
