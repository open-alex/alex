import type { TelemetryUsageReport, UsageBreakdownRow } from "@/api/client";
import { costCells } from "@/lib/usageCost";
import { workName } from "./model";

function cell(v: string | number): string {
  // A conversation title can start with a spreadsheet formula.
  const s = typeof v === "string" && /^\s*[=+@-]/.test(v) ? "'" + v : String(v);
  return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
}

export function exportUsage(report: TelemetryUsageReport) {
  type Counted = Pick<UsageBreakdownRow, "runs" | "input_tokens" | "cached_tokens" | "output_tokens" | "cost_usd" | "cost_reports">;
  const line = (part: string, key: string, label: string, r: Counted) => [part, key, label, r.runs, r.input_tokens, r.cached_tokens, r.output_tokens, ...costCells(r)].map(cell).join(",");
  const lines = [
    "section,key,label,runs,input_tokens,cached_tokens,output_tokens,cost_usd,cost_reports",
    ...report.daily.map((d) => line("daily", d.day, d.day, d)),
    ...(["by_harness", "by_model", "by_node"] as const).flatMap((part) => report[part].map((r) => line(part, r.key, r.label, r))),
    ...(report.by_work ?? []).map((r) => line("by_work", r.key, workName(r), r)),
  ];
  const url = URL.createObjectURL(new Blob(["\uFEFF" + lines.join("\n")], { type: "text/csv;charset=utf-8;" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = `alex-usage-${report.range}.csv`;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}
