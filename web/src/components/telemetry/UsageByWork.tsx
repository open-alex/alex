import { coverage, price, reportedUSD } from "@/lib/usageCost";
import { t } from "@lingui/core/macro";
import { useState } from "react";
import { Link } from "wouter";
import type { TelemetryUsageReport, UsageWork } from "@/api/client";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { Button } from "@/components/affect/button-clean";
import { formatTokens } from "@/components/models/modelUtils";

export function workName(row: UsageWork): string {
  switch (row.kind) {
    case "mission": return row.label || t`未命名事项`;
    case "thread": return row.label || t`未命名对话`;
    case "internal": return row.key === "classifier" ? t`Alex 判断与归类` : t`Alex 生成标题`;
    default: return t`无法确定归属的记录`;
  }
}

export function UsageByWork({ report }: { report: TelemetryUsageReport }) {
  const [limit, setLimit] = useState(10);
  const rows = report.by_work ?? [];
  return (
    <Card as="section" aria-label={t`花在哪件事`}>
      <CardHeader title={t`花在哪件事`} description={t`同一事项的对话合计，其余按对话列出。费用只统计执行器已上报的部分。`} />
      <CardContent>
        {!rows.length && <p className="text-[13px] text-[var(--ink-3)]">{t`当前区间无明细记录。`}</p>}
        <div className="divide-y divide-[var(--hairline)]">
          {rows.slice(0, limit).map((r) => {
            const href = r.kind === "mission" ? "/missions/" + r.key : r.kind === "thread" ? "/c/" + r.key : "";
            const name = workName(r);
            return (
              <div key={r.kind + r.key} data-usage-work={r.key} className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-3 py-2.5 text-[13px]">
                <div className="min-w-0">
                  {href ? <Link href={href} title={name} className="block truncate font-medium text-[var(--ink)] hover:underline">{name}</Link> : name}
                  <div className="mt-0.5 flex flex-wrap gap-x-2 text-xs text-[var(--ink-3)]">
                    <span>{r.kind === "mission" ? t`事项` : r.kind === "thread" ? t`对话` : t`其他`}</span>
                    <span>{r.unknown_turns ? t`未记录轮数` : t`${r.turns} 轮`}</span>
                    <span>{t`${r.runs} 条记录`}</span>
                  </div>
                </div>
                <div className="text-right font-mono tabular-nums">
                  <div>{formatTokens(r.total_tokens)} Token</div>
                  {reportedUSD(r) !== undefined && <div className="text-xs text-[var(--ink-3)]">{price(r)}</div>}
                  {coverage(r) && <div className="font-sans text-[11px] text-[var(--ink-3)]">{coverage(r)}</div>}
                </div>
              </div>
            );
          })}
        </div>
        {rows.length > limit && <Button size="sm" variant="secondary" onClick={() => setLimit(limit + 20)}>{t`查看更多`}</Button>}
      </CardContent>
    </Card>
  );
}
