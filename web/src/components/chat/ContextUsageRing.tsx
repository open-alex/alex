import { t } from "@lingui/core/macro";
import { ArrowUpRight } from "lucide-react";
import { useRef, useState } from "react";
import type { SessionUsageSummary } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Popover } from "@/components/affect/popover-clean";
import { formatTokens } from "@/components/models/modelUtils";

interface Props {
  usage?: SessionUsageSummary | null;
  onNavigateTelemetry?: () => void;
  onOpenChange?: (open: boolean) => void;
}

export function ContextUsageRing({ usage, onNavigateTelemetry, onOpenChange }: Props) {
  const [open, setOpen] = useState(false);
  const triggerRef = useRef<HTMLButtonElement | null>(null);

  const setPopOpen = (next: boolean) => {
    setOpen(next);
    onOpenChange?.(next);
  };

  const ratio = Math.min(1, Math.max(0, usage?.context_ratio ?? 0));
  const pct = Math.round(ratio * 100);
  const isDanger = pct >= 90;
  const isWarn = pct >= 70 && pct < 90;

  const r = 6.5;
  const circumference = 2 * Math.PI * r;
  const dashOffset = circumference * (1 - ratio);

  const strokeColor = isDanger
    ? "var(--danger)"
    : isWarn
      ? "var(--attention)"
      : "var(--ink-3)";

  const textClass = isDanger
    ? "text-[var(--danger-fg)]"
    : isWarn
      ? "text-[var(--attention-fg)]"
      : "text-[var(--ink-3)]";

  const cachePct = Math.round((usage?.cache_hit_rate ?? 0) * 100);
  const costUsd = usage?.cost_usd ?? 0;
  const costText = costUsd > 0 ? t`估 $${costUsd.toFixed(2)}` : t`订阅（无额外计费）`;
  const latestIn = usage?.latest_input_tokens ?? 0;
  const windowMax = usage?.context_window ?? 200_000;
  const totalTok = usage?.total_tokens ?? 0;
  const compactThresholdPct = 80;

  return (
    <div className="relative shrink-0" data-context-ring>
      <button
        ref={triggerRef}
        type="button"
        onClick={() => setPopOpen(!open)}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-label={t`上下文窗口占用 ${pct}%`}
        title={t`上下文窗口占用 ${pct}%（点击查看详情）`}
        className={`inline-flex h-7 items-center gap-1 rounded-[7px] px-1.5 text-[11px] tabular-nums transition-colors hover:bg-[var(--fill)] ${textClass}`}
      >
        <svg
          width="18"
          height="18"
          viewBox="0 0 18 18"
          aria-hidden="true"
          className="block shrink-0 -rotate-90"
        >
          <circle
            cx="9"
            cy="9"
            r={r}
            fill="none"
            stroke="var(--border-strong)"
            strokeWidth="2"
          />
          {pct > 0 && (
            <circle
              cx="9"
              cy="9"
              r={r}
              fill="none"
              stroke={strokeColor}
              strokeWidth="2"
              strokeLinecap="round"
              strokeDasharray={circumference.toFixed(2)}
              strokeDashoffset={dashOffset.toFixed(2)}
            />
          )}
        </svg>
        <span className="font-mono text-[11px]">{pct}%</span>
      </button>

      <Popover
        open={open}
        onClose={() => setPopOpen(false)}
        anchor={triggerRef}
        side="top"
        align="end"
        width={260}
      >
        <div className="flex flex-col gap-2.5 p-3 text-[12px]" data-context-popover>
          <div className="border-b border-[var(--hairline)] pb-2">
            <div className="text-[12.5px] font-semibold text-[var(--ink)]">{t`上下文窗口占用`}</div>
            <div className="mt-0.5 font-mono text-[11px] tabular-nums text-[var(--ink-3)]">{t`当前上下文：${formatTokens(latestIn)} / ${formatTokens(windowMax)} (${pct}%)`}</div>
          </div>

          <div className="h-1.5 w-full overflow-hidden rounded-full bg-[var(--fill-strong)]">
            <div
              className="h-full rounded-full transition-all"
              style={{
                width: `${pct}%`,
                background: isDanger
                  ? "var(--danger)"
                  : isWarn
                    ? "var(--attention)"
                    : "var(--ink-2)",
              }}
            />
          </div>

          <div className="flex flex-col gap-1.5 text-[11.5px]">
            <div className="flex items-center justify-between gap-2">
              <span className="text-[var(--ink-3)]">{t`累计 Token`}</span>
              <span className="font-mono tabular-nums text-[var(--ink)]">
                {formatTokens(totalTok)}
              </span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-[var(--ink-3)]">{t`缓存命中率`}</span>
              <span className="font-mono tabular-nums text-[var(--ink)]">{cachePct}%</span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-[var(--ink-3)]">{t`估算消耗`}</span>
              <span className="font-mono tabular-nums text-[var(--ink)]">{costText}</span>
            </div>
          </div>

          <div
            className={`rounded-md px-2.5 py-1.5 text-[11px] leading-snug ${
              pct >= compactThresholdPct
                ? "bg-[var(--attention-soft)] text-[var(--attention-fg)]"
                : "bg-[var(--sunken)] text-[var(--ink-3)]"
            }`}
          >
            {pct >= 90
              ? t`已高于自动压缩阈值（80%），建议尽快精简上下文或开启新会话。`
              : pct >= compactThresholdPct
                ? t`即将触发自动压缩阈值（80%），长工具输出可能会被折叠。`
                : t`距离自动压缩阈值（${compactThresholdPct}%）仍有充足余量。`}
          </div>

          {onNavigateTelemetry && (
            <Button
              variant="secondary"
              size="sm"
              className="w-full justify-center"
              icon={<ArrowUpRight className="size-3.5" strokeWidth={1.75} />}
              onClick={() => {
                setPopOpen(false);
                onNavigateTelemetry();
              }}
            >{t`查看可观测`}</Button>
          )}
        </div>
      </Popover>
    </div>
  );
}
