import { costSuffix } from "@/lib/usageCost";
import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useLayoutEffect, useMemo, useRef, useState } from "react";
import type { UsageDailyPoint } from "@/api/client";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { formatTokens } from "@/components/models/modelUtils";

interface Props {
  daily: UsageDailyPoint[];
  rangeLabel: string;
}

function harnessColor(h: string): string {
  return HARNESS_DISPLAY[h]?.hex ?? "#6b7280";
}

function shortDay(iso: string): string {
  if (!iso || iso.length < 10) return iso;
  return iso.slice(5);
}

export function UsageChart({ daily, rangeLabel }: Props) {
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);

  const harnesses = useMemo(() => {
    const seen = new Set<string>();
    for (const d of daily) {
      for (const k of Object.keys(d.by_harness ?? {})) {
        if ((d.by_harness[k] ?? 0) > 0) seen.add(k);
      }
    }
    return Array.from(seen).sort();
  }, [daily]);

  const maxTotal = useMemo(() => {
    let m = 0;
    for (const d of daily) {
      const sum = Object.values(d.by_harness ?? {}).reduce((a, b) => a + b, 0) || (d.input_tokens + d.output_tokens);
      if (sum > m) m = sum;
    }
    return m;
  }, [daily]);

  const focused = hoverIdx !== null && hoverIdx >= 0 && hoverIdx < daily.length ? daily[hoverIdx] : null;
  const chart = useRef<HTMLDivElement>(null);
  const labels = Math.min(7, daily.length);
  useLayoutEffect(() => {
    if (chart.current) chart.current.scrollLeft = chart.current.scrollWidth;
    setHoverIdx(null);
  }, [rangeLabel, daily.length, maxTotal > 0]);

  return (
    <Card className="min-w-0">
      <CardHeader
        title={t`每日用量趋势`}
        description={t`按执行器堆叠展示（${rangeLabel}）：总输入与输出 Token，输入已含缓存读取`}
        action={
          focused ? (
            <span className="font-mono text-[11.5px] tabular-nums text-[var(--ink-2)]">
              {shortDay(focused.day)} · {formatTokens(focused.input_tokens + focused.output_tokens)}
              {costSuffix(focused)}
            </span>
          ) : (
            <span className="text-[11.5px] text-[var(--ink-3)]">{t`悬停柱条查看详情`}</span>
          )
        }
      />
      <CardContent>
        {harnesses.length > 0 && (
          <div className="mb-3 flex flex-wrap items-center gap-3 text-[11.5px] text-[var(--ink-2)]">
            {harnesses.map((h) => (
              <span key={h} className="inline-flex items-center gap-1.5">
                <span className="size-2.5 rounded-sm" style={{ background: harnessColor(h) }} />
                <ExecutorLogo executor={h} size="xs" variant="glyph" />
                <span>{HARNESS_DISPLAY[h]?.label ?? h}</span>
              </span>
            ))}
          </div>
        )}

        {daily.length === 0 || maxTotal === 0 ? (
          <div className="flex h-[156px] items-center justify-center rounded-lg border border-dashed border-[var(--border)] text-[12.5px] text-[var(--ink-3)]">
            {t`${rangeLabel}内暂无 Token 用量数据。`}</div>
        ) : (
          <div ref={chart} className="overflow-x-auto">
            <div className="flex flex-col gap-1.5" style={{ minWidth: Math.max(300, daily.length * 10) }}>
              <div className="flex h-[156px] items-end gap-1 border-b border-[var(--hairline)] pb-1">
                {daily.map((pt, rawIdx) => {
                  const byH = pt.by_harness ?? {};
                  const keys = Object.keys(byH).filter((k) => byH[k] > 0).sort();
                  const daySum = keys.reduce((a, k) => a + byH[k], 0) || (pt.input_tokens + pt.output_tokens);
                  const heightPct = maxTotal > 0 ? Math.max(daySum > 0 ? 3 : 0, (daySum / maxTotal) * 100) : 0;
                  const active = hoverIdx === rawIdx;
                  return (
                    <button
                      key={pt.day}
                      type="button"
                      onMouseEnter={() => setHoverIdx(rawIdx)}
                      onMouseLeave={() => setHoverIdx(null)}
                      onFocus={() => setHoverIdx(rawIdx)}
                      onBlur={() => setHoverIdx(null)}
                      aria-label={t`${pt.day}: ${daySum.toLocaleString(locale)} tokens, ${pt.runs} 条记录`}
                      className={`group flex h-full min-w-0 flex-1 flex-col items-center justify-end rounded-t px-px focus:outline-none ${
                        active ? "bg-[var(--fill)]/70" : ""
                      }`}
                    >
                      <div
                        className="flex w-full max-w-[44px] flex-col-reverse overflow-hidden rounded-t-[3px] transition-all"
                        style={{ height: `${heightPct}%` }}
                      >
                        {keys.length > 0 ? (
                          keys.map((k) => {
                            const segPct = daySum > 0 ? (byH[k] / daySum) * 100 : 0;
                            return (
                              <div
                                key={k}
                                style={{ height: `${segPct}%`, background: harnessColor(k) }}
                              />
                            );
                          })
                        ) : (
                          <div className="h-full w-full" style={{ background: "var(--working)" }} />
                        )}
                      </div>
                    </button>
                  );
                })}
              </div>
              <div className="flex justify-between font-mono text-[10.5px] tabular-nums text-[var(--ink-3)]">
                {Array.from({ length: labels }, (_, i) => {
                  const index = Math.round(i * (daily.length - 1) / Math.max(1, labels - 1));
                  return <span key={index}>{shortDay(daily[index].day)}</span>;
                })}
              </div>
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  );
}
