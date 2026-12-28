import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useMemo, useState } from "react";
import type { UsageDailyPoint } from "@/api/client";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { formatTokens } from "@/components/models/modelUtils";

interface Props {
  daily: UsageDailyPoint[];
}

const TOTAL_DAYS = 72;

function toISODate(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${y}-${m}-${day}`;
}

function levelColor(level: number): string {
  switch (level) {
    case 1:
      return "rgba(59, 130, 246, 0.25)";
    case 2:
      return "rgba(59, 130, 246, 0.48)";
    case 3:
      return "rgba(59, 130, 246, 0.74)";
    case 4:
      return "#2563eb";
    default:
      return "var(--sunken)";
  }
}

export function UsageHeatmap({ daily }: Props) {
  const [hoverDay, setHoverDay] = useState<{ day: string; tokens: number; runs: number; cost: number; cached: number } | null>(null);

  const cells = useMemo(() => {
    const byDay = new Map<string, UsageDailyPoint>();
    for (const pt of daily) {
      byDay.set(pt.day.slice(0, 10), pt);
    }
    const today = new Date();
    const list: { day: string; tokens: number; runs: number; cost: number; cached: number }[] = [];
    for (let i = TOTAL_DAYS - 1; i >= 0; i--) {
      const dt = new Date(today);
      dt.setDate(today.getDate() - i);
      const key = toISODate(dt);
      const found = byDay.get(key);
      const tokens = found ? found.input_tokens + found.output_tokens : 0;
      list.push({
        day: key,
        tokens,
        runs: found?.runs ?? 0,
        cost: found?.cost_usd ?? 0,
        cached: found?.cached_tokens ?? 0,
      });
    }
    const maxVal = list.reduce((m, c) => (c.tokens > m ? c.tokens : m), 0);
    return list.map((c) => {
      let level = 0;
      if (c.tokens > 0 && maxVal > 0) {
        const ratio = c.tokens / maxVal;
        if (ratio > 0.75) level = 4;
        else if (ratio > 0.45) level = 3;
        else if (ratio > 0.2) level = 2;
        else level = 1;
      } else if (c.runs > 0) {
        level = 1;
      }
      return { ...c, level };
    });
  }, [daily]);

  const activeDays = useMemo(() => cells.filter((c) => c.runs > 0 || c.tokens > 0).length, [cells]);

  // Organize 72 days into 12 columns × 6 rows for a crisp blue dot-matrix grid
  const cols = useMemo(() => {
    const out: (typeof cells)[] = [];
    for (let i = 0; i < cells.length; i += 6) {
      out.push(cells.slice(i, i + 6));
    }
    return out;
  }, [cells]);

  return (
    <Card className="min-w-0">
      <CardHeader
        title={t`72 天活跃热力图`}
        action={
          <div className="flex items-center gap-1 text-[10.5px] text-[var(--ink-3)]" aria-hidden="true">
            <span>{t`少`}</span>
            {[0, 1, 2, 3, 4].map((lv) => (
              <span
                key={lv}
                className="size-2.5 rounded-[3px] border border-[var(--border)]/60"
                style={{ background: levelColor(lv) }}
              />
            ))}
            <span>{t`多`}</span>
          </div>
        }
      />
      <CardContent>
        <div className="grid grid-cols-12 gap-1.5" role="img" aria-label={t`近 72 天用量热力矩阵`}>
          {cols.map((col, ci) => (
            <div key={ci} className="@container flex flex-col gap-1.5">
              {col.map((cell, row) => (
                <button
                  key={cell.day}
                  type="button"
                  onMouseEnter={() => setHoverDay(cell)}
                  onMouseLeave={() => setHoverDay(null)}
                  onFocus={() => setHoverDay(cell)}
                  onBlur={() => setHoverDay(null)}
                  title={t`${cell.day}: ${cell.tokens.toLocaleString(locale)} tokens, ${cell.runs} 条记录`}
                  aria-label={t`${cell.day}: ${cell.tokens.toLocaleString(locale)} tokens, ${cell.runs} 条记录`}
                  className="aspect-square w-full rounded-[4px] border border-[var(--border)]/50 transition-transform hover:scale-110 focus:outline-none focus:ring-1 focus:ring-[var(--working)]"
                  style={{
                    background: levelColor(cell.level),
                    // Keep the readout in view on focus. Each remaining square
                    // is as high as its column is wide, plus the row gap.
                    scrollMarginBlockEnd: `calc(${col.length - row - 1} * (100cqi + 0.375rem) + 2lh + 0.5rem)`,
                  }}
                />
              ))}
            </div>
          ))}
        </div>
        {/* Reserve a second line on narrow cards. Longer readings can wrap
            below the grid without moving the day under the pointer. */}
        <p className="mt-2 min-h-[2lh] text-[var(--ui-crdc-muted)]" aria-live="polite">
          {hoverDay
            ? t`${hoverDay.day} · ${formatTokens(hoverDay.tokens)} Token（缓存 ${formatTokens(hoverDay.cached)}）· ${hoverDay.runs} 条记录${hoverDay.cost > 0 ? ` · $${hoverDay.cost.toFixed(4)}` : ""}`
            : activeDays > 0
              ? t`近 ${TOTAL_DAYS} 天内有 ${activeDays} 天活跃`
              : t`近 ${TOTAL_DAYS} 天暂无活动记录`}
        </p>
      </CardContent>
    </Card>
  );
}
