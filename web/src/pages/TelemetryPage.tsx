import "@/styles/graphite.css";
import "@/pages/preferences.css";
import { costCells } from "@/lib/usageCost";
import { t } from "@lingui/core/macro";
import { useQuery } from "@tanstack/react-query";
import { Download } from "lucide-react";
import { useState } from "react";
import { Link, useSearch } from "wouter";
import { useOwnerPage } from "@/api/webAccess";
import { dailyPage } from "@/components/shell/pages";
import { DailyFeedback } from "@/components/telemetry/DailyFeedback";
import { api, type TelemetryUsageReport } from "@/api/client";
import { PageHead } from "@/components/shell/PageHead";
import { Button } from "@/components/affect/button-clean";
import { Select } from "@/components/affect/select-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { Breakdown } from "@/components/telemetry/Breakdown";
import { BudgetCard } from "@/components/telemetry/BudgetCard";
import { OpsCards } from "@/components/telemetry/OpsCards";
import { QuotaCard } from "@/components/telemetry/QuotaCard";
import { UsageByWork, workName } from "@/components/telemetry/UsageByWork";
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
  // A conversation title can start with a spreadsheet formula.
  const s = typeof v === "string" && /^\s*[=+@-]/.test(v) ? "'" + v : String(v);
  if (/[",\n]/.test(s)) return `"${s.replace(/"/g, '""')}"`;
  return s;
}

function exportUsageCSV(report: TelemetryUsageReport) {
  const lines: string[] = [
    ["section", "key", "label", "runs", "input_tokens", "cached_tokens", "output_tokens", "cost_usd", "cost_reports"].join(","),
  ];
  for (const d of report.daily) {
    lines.push(
      ["daily", d.day, d.day, d.runs, d.input_tokens, d.cached_tokens, d.output_tokens, ...costCells(d)]
        .map(csvCell)
        .join(","),
    );
  }
  for (const r of report.by_harness) {
    lines.push(
      ["by_harness", r.key, r.label, r.runs, r.input_tokens, r.cached_tokens, r.output_tokens, ...costCells(r)]
        .map(csvCell)
        .join(","),
    );
  }
  for (const r of report.by_model) {
    lines.push(
      ["by_model", r.key, r.label, r.runs, r.input_tokens, r.cached_tokens, r.output_tokens, ...costCells(r)]
        .map(csvCell)
        .join(","),
    );
  }
  for (const r of report.by_node) {
    lines.push(
      ["by_node", r.key, r.label, r.runs, r.input_tokens, r.cached_tokens, r.output_tokens, ...costCells(r)]
        .map(csvCell)
        .join(","),
    );
  }
  for (const r of report.by_work ?? []) {
    lines.push(
      ["by_work", r.key, workName(r), r.runs, r.input_tokens, r.cached_tokens, r.output_tokens, ...costCells(r)]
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
  const owner = useOwnerPage();
  const daily = new URLSearchParams(useSearch()).get("section") === "daily";
  if (daily && owner) return <DailyFeedback />;
  return <UsagePage owner={owner} />;
}

function UsagePage({ owner }: { owner: boolean }) {
  const [origin, setOrigin] = useState("");
  const [range, setRange] = useState<UsageRange>("7d");

  const reportQ = useQuery({
    queryKey: ["telemetryUsage", range, origin],
    queryFn: () => api.telemetryUsage(range, origin),
    refetchInterval: 15000,
  });
  const heatmapQ = useQuery({
    queryKey: ["telemetryUsage", "90d", origin],
    queryFn: () => api.telemetryUsage("90d", origin),
    refetchInterval: 60000,
  });

  const report = reportQ.data;
  const label = rangeText(range);

  return (
    <div className="graphite-page preferences-page usage-page flex min-h-0 min-w-0 flex-1 flex-col">
      <PageHead path="/telemetry" name={t`可观测与用量`}>
        <div className="hidden sm:block">
          <SegmentedControl
            size="sm"
            variant="underline"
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
      </PageHead>

      <div className="page-body">
        <div className="preferences-body mx-auto flex max-w-[1120px] flex-col gap-4">
          <div className="sm:hidden">
            <SegmentedControl
              size="sm"
              variant="underline"
              fullWidth
              value={range}
              onChange={(v) => setRange(v as UsageRange)}
              options={RANGE_OPTIONS}
            />
          </div>

          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex min-w-0 flex-wrap items-center gap-2 text-[13px] text-[var(--ink-2)]">
              <label htmlFor="usage-origin">{t`谁发起的`}</label>
              <Select
                id="usage-origin"
                aria-label={t`谁发起的`}
                value={origin}
                onChange={setOrigin}
                size="sm"
                className="usage-origin"
                options={[
                  { value: "", label: t`全部` },
                  { value: "owner", label: t`你` },
                  { value: "alex", label: t`Alex 自己` },
                  { value: "schedule", label: t`定时任务` },
                  { value: "other", label: t`别人` },
                  { value: "unknown", label: t`早期记录，发起人未知` },
                ]}
              />
            </div>
            {owner && <Link href={dailyPage.path} className="inline-flex min-h-10 items-center gap-2 text-[13px] font-medium text-[var(--ink)] hover:underline">{dailyPage.name}<span aria-hidden="true">↗</span></Link>}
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

              <UsageByWork key={range + origin} report={report} />

              <QuotaCard />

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
