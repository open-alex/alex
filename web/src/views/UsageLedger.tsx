import { useState } from "react";
import type { UsageSummaryResponse } from "../api/client";
import { executionLabel } from "../components/ade/ExecutionLine";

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

function cacheLabel(r: Row) {
  if (r.usage_known !== true) return "未确认口径";
  if (r.cache_read_tokens == null || r.tokens_in <= 0) return "未上报";
  if (r.cache_read_tokens < 0 || r.cache_read_tokens > r.tokens_in) return "数据异常";
  return ((r.cache_read_tokens * 100) / r.tokens_in).toFixed(1) + "%";
}

export function exportUsageCSV(data: UsageSummaryResponse) {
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
    "费用缺少可比口径次数",
    "可比较费用（美元，仅完整日期）",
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
  const [term, search] = useState("");
  const [limit, more] = useState(10);
  if (!data.recent || data.recent.length === 0) return null;

  const list = data.recent.filter((r) =>
    [r.title, r.model, r.harness, r.node, executionLabel(r.state)]
      .join(" ")
      .toLowerCase()
      .includes(term.toLowerCase().trim()),
  );

  return (
    <details className="ade-card p-4 text-sm">
      <summary className="cursor-pointer font-medium text-ink">
        逐次查看 · 最近 {data.recent.length} 次执行
      </summary>
      <input
        className="my-3 w-full rounded-md border border-line bg-page px-3 py-2 text-[13px]"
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
            <strong className="text-ink">{r.title}</strong>
            {r.thread_id && (
              <button type="button" className="ws-link" onClick={() => open(r.thread_id)}>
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
            输入 {fmt(r.tokens_in)} · 输出 {fmt(r.tokens_out)} · 缓存命中率 {cacheLabel(r)} · 缓存写入{" "}
            {r.cache_write_tokens == null ? "未知" : fmt(r.cache_write_tokens)} · 工具活动 {r.tools} 条
            ·{" "}
            {r.cost_known
              ? (r.cost_source === "estimated" ? "估算 $" : "上报 $") + r.cost_usd.toFixed(4)
              : "未计价"}
          </p>
        </div>
      ))}
      {!list.length && <p className="py-3 text-xs text-ink-3">没有匹配的执行记录</p>}
      {list.length > limit && (
        <button type="button" className="ws-link mt-2" onClick={() => more(limit + 10)}>
          显示更多（还剩 {list.length - limit} 条）
        </button>
      )}
    </details>
  );
}
