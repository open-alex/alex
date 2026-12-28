import { coverage, price } from "@/lib/usageCost";
import { t } from "@lingui/core/macro";
import { useState } from "react";
import type { TelemetryUsageReport, UsageBreakdownRow } from "@/api/client";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { formatTokens } from "@/components/models/modelUtils";

interface Props {
  report: TelemetryUsageReport;
}

type Dimension = "harness" | "model" | "node";

function barColor(row: UsageBreakdownRow, dim: Dimension): string {
  const key = dim === "harness" ? row.key : row.harness ?? "";
  return HARNESS_DISPLAY[key]?.hex ?? "var(--working)";
}

export function Breakdown({ report }: Props) {
  const [dim, setDim] = useState<Dimension>("harness");

  const rows = dim === "harness" ? report.by_harness : dim === "model" ? report.by_model : report.by_node;
  const maxTokens = rows.reduce((m, r) => (r.total_tokens > m ? r.total_tokens : m), 0);

  return (
    <Card>
      <CardHeader
        title={t`用量分布明细`}
        description={t`按执行器、模型或设备查看总用量及输入缓存命中率`}
        action={
          <SegmentedControl
            size="sm"
            kind="tabs"
            variant="tray"
            value={dim}
            onChange={(v) => setDim(v as Dimension)}
            options={[
              { value: "harness", label: t`按执行器` },
              { value: "model", label: t`按模型` },
              { value: "node", label: t`按设备` },
            ]}
          />
        }
      />
      <CardContent>
        {rows.length === 0 ? (
          <div className="py-4 text-center text-[12.5px] text-[var(--ink-3)]">{t`当前区间无明细记录。`}</div>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-[12.5px]">
              <thead>
                <tr className="border-b border-[var(--hairline)] text-left text-[11.5px] font-medium text-[var(--ink-3)]">
                  <th className="whitespace-nowrap pb-2 pr-3">
                    {dim === "harness" ? t`执行器` : dim === "model" ? t`模型` : t`设备`}
                  </th>
                  <th className="w-[34%] whitespace-nowrap pb-2 pr-3">{t`占比`}</th>
                  <th className="whitespace-nowrap pb-2 pr-3 text-right">{t`记录`}</th>
                  <th className="hidden whitespace-nowrap pb-2 pr-3 text-right sm:table-cell">{t`缓存读 / 命中率`}</th>
                  <th className="whitespace-nowrap pb-2 pr-3 text-right">Token</th>
                  <th className="whitespace-nowrap pb-2 text-right">{t`费用`}</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-[var(--hairline)]">
                {rows.map((r) => {
                  const pct = maxTokens > 0 ? Math.round((r.total_tokens / maxTokens) * 100) : 0;
                  const share = report.totals.input_tokens + report.totals.output_tokens > 0
                    ? Math.round((r.total_tokens / (report.totals.input_tokens + report.totals.output_tokens)) * 100)
                    : 0;
                  const logoKey = dim === "harness" ? r.key : r.harness;
                  const displayLabel = dim === "harness" ? (HARNESS_DISPLAY[r.key]?.label ?? r.label) : r.label;
                  return (
                    <tr key={`${dim}-${r.key}`}>
                      <td className="py-2.5 pr-3">
                        <span className="inline-flex min-w-0 items-center gap-2">
                          {logoKey && <ExecutorLogo executor={logoKey} size="xs" variant="glyph" />}
                          <span className={`truncate font-medium ${dim === "model" ? "font-mono text-[12px]" : ""}`}>
                            {displayLabel}
                          </span>
                        </span>
                      </td>
                      <td className="py-2.5 pr-3">
                        <div className="flex items-center gap-2">
                          <div className="h-2 flex-1 overflow-hidden rounded-full bg-[var(--sunken)]">
                            <div
                              className="h-full rounded-full transition-all"
                              style={{ width: `${pct}%`, background: barColor(r, dim) }}
                            />
                          </div>
                          <span className="w-8 shrink-0 text-right font-mono text-[11px] tabular-nums text-[var(--ink-3)]">
                            {share}%
                          </span>
                        </div>
                      </td>
                      <td className="whitespace-nowrap py-2.5 pr-3 text-right font-mono text-[12px] tabular-nums text-[var(--ink-2)]">
                        {r.runs}
                      </td>
                      <td className="hidden whitespace-nowrap py-2.5 pr-3 text-right font-mono text-[12px] tabular-nums text-[var(--ink-3)] sm:table-cell">
                        {formatTokens(r.cached_tokens)} · {r.input_tokens ? (100 * r.cached_tokens / r.input_tokens).toFixed(1) + "%" : "—"}
                      </td>
                      <td className="whitespace-nowrap py-2.5 pr-3 text-right font-mono text-[12px] tabular-nums text-[var(--ink)]">
                        {formatTokens(r.total_tokens)}
                      </td>
                      <td className="whitespace-nowrap py-2.5 text-right font-mono text-[12px] tabular-nums text-[var(--ink)]">
                        {price(r)}
                        {coverage(r) && <div className="font-sans text-[11px] leading-snug text-[var(--ink-3)]">{coverage(r)}</div>}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
        {report.by_harness.map((r) => !!r.restarts && (
          <p key={r.key} className="mt-2 text-[11.5px] text-[var(--ink-3)]">{t`${HARNESS_DISPLAY[r.key]?.label ?? r.label} 报的累计用量变小过 ${r.restarts} 次，已从能对上的那次接着算。经常出现时，这里的数可能不准。`}</p>
        ))}
      </CardContent>
    </Card>
  );
}
