import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { BarChart3, Download } from "lucide-react";
import { useState } from "react";
import { api, type TelemetryUsageReport } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { Breakdown } from "@/components/telemetry/Breakdown";
import { BudgetCard } from "@/components/telemetry/BudgetCard";
import { OpsCards } from "@/components/telemetry/OpsCards";
import { UsageChart } from "@/components/telemetry/UsageChart";
import { UsageHeatmap } from "@/components/telemetry/UsageHeatmap";
import { UsageKpis } from "@/components/telemetry/UsageKpis";

type UsageRange = "24h" | "7d" | "30d" | "90d";

const RANGE_OPTIONS: { value: UsageRange; label: string }[] = [
  { value: "24h", label: "24h" },
  { value: "7d", label: t`7 天` },
  { value: "30d", label: t`30 天` },
  { value: "90d", label: t`90 天` },
];

function rangeText(r: UsageRange): string {
  switch (r) {
    case "24h":
      return t`24 小时`;
    case "7d":
      return t`近 7 天`;
    case "30d":
      return t`近 30 天`;
    case "90d":
      return t`近 90 天`;
  }
}

function csvCell(v: string | number): string {
  const s = String(v);
  if (/[",\n]/.test(s)) return `"${s.replace(/"/g, '""')}"`;
  return s;
}

function exportUsageCSV(report: TelemetryUsageReport) {
  const lines: string[] = [
    ["section", "key", "label", "runs", "input_tokens", "cached_tokens", "output_tokens", "cost_usd"].join(","),
  ];
  for (const d of report.daily) {
    lines.push(
      ["daily", d.day, d.day, d.runs, d.input_tokens, d.cached_tokens, d.output_tokens, d.cost_usd.toFixed(6)]
        .map(csvCell)
        .join(","),
    );
  }
  for (const r of report.by_harness) {
    lines.push(
      ["by_harness", r.key, r.label, r.runs, r.input_tokens, r.cached_tokens, r.output_tokens, r.cost_usd.toFixed(6)]
        .map(csvCell)
        .join(","),
    );
  }
  for (const r of report.by_model) {
    lines.push(
      ["by_model", r.key, r.label, r.runs, r.input_tokens, r.cached_tokens, r.output_tokens, r.cost_usd.toFixed(6)]
        .map(csvCell)
        .join(","),
    );
  }
  for (const r of report.by_node) {
    lines.push(
      ["by_node", r.key, r.label, r.runs, r.input_tokens, r.cached_tokens, r.output_tokens, r.cost_usd.toFixed(6)]
        .map(csvCell)
        .join(","),
    );
  }
  const blob = new Blob(["\uFEFF" + lines.join("\n")], { type: "text/csv;charset=utf-8;" });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = `alex-usage-${report.range}.csv`;
  document.body.appendChild(a);
  a.click();
  document.body.removeChild(a);
  URL.revokeObjectURL(url);
}

export function TelemetryPage() {
  const [range, setRange] = useState<UsageRange>("7d");

  const reportQ = useQuery({
    queryKey: ["telemetryUsage", range],
    queryFn: () => api.telemetryUsage(range),
    refetchInterval: 15000,
  });
  const heatmapQ = useQuery({
    queryKey: ["telemetryUsage", "90d"],
    queryFn: () => api.telemetryUsage("90d"),
    refetchInterval: 60000,
  });

  const report = reportQ.data;
  const label = rangeText(range);

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-[var(--hairline)] px-5 max-md:px-4">
        <div className="flex min-w-0 items-center gap-2">
          <BarChart3 className="size-4 shrink-0 text-[var(--ink-2)]" strokeWidth={1.75} />
          <h1 className="m-0 truncate text-[13.5px] font-semibold">{t`可观测与用量`}</h1>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <div className="hidden sm:block">
            <SegmentedControl
              size="sm"
              variant="tray"
              value={range}
              onChange={(v) => setRange(v as UsageRange)}
              options={RANGE_OPTIONS}
            />
          </div>
          <Button
            variant="secondary"
            size="sm"
            disabled={!report}
            icon={<Download className="size-3.5" strokeWidth={1.75} />}
            onClick={() => report && exportUsageCSV(report)}
          >
            <span className="hidden sm:inline">{t`导出 CSV`}</span>
            <span className="sm:hidden">CSV</span>
          </Button>
        </div>
      </header>

      <div className="flex-1 overflow-y-auto px-6 py-5 max-md:px-4">
        <div className="mx-auto flex max-w-[1120px] flex-col gap-4">
          <div className="sm:hidden">
            <SegmentedControl
              size="sm"
              variant="tray"
              fullWidth
              value={range}
              onChange={(v) => setRange(v as UsageRange)}
              options={RANGE_OPTIONS}
            />
          </div>

          {reportQ.isError && !report ? (
            <div role="alert" className="flex items-center gap-3 py-8 text-[13px] text-[var(--danger-fg)]">{t`用量报表加载失败。`}<Button size="sm" variant="secondary" onClick={() => void reportQ.refetch()}>{t`重试`}</Button>
            </div>
          ) : reportQ.isLoading || !report ? (
            <div className="flex items-center gap-2 py-8 text-[var(--ink-3)]">
              <Spinner size={14} />{" "}{t`正在加载用量报表…`}</div>
          ) : (
            <>
              <UsageKpis totals={report.totals} rangeLabel={label} />

              <BudgetCard />

              <div className="grid grid-cols-1 gap-4 xl:grid-cols-[minmax(0,1fr)_360px]">
                <UsageChart daily={report.daily} rangeLabel={label} />
                <UsageHeatmap daily={heatmapQ.data?.daily ?? report.daily} />
              </div>

              <Breakdown report={report} />

              <OpsCards />
            </>
          )}
        </div>
      </div>
    </div>
  );
}
