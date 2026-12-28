import { estimate } from "@/lib/usageCost";
import { t } from "@lingui/core/macro";
import { useRef, useState } from "react";
import { useLocation } from "wouter";
import type { SessionUsageSummary } from "@/api/client";
import { Item, Line, Menu, Note } from "@/components/look/Menu";
import { formatTokens } from "@/components/models/modelUtils";

/** 这条对话用了多少：上下文占了几成，累计多少 token、多少钱。 */
export function ContextUsageRing({ usage }: { usage?: SessionUsageSummary | null }) {
  const [, navigate] = useLocation();
  const button = useRef<HTMLButtonElement>(null);
  const [open, setOpen] = useState(false);
  if (!usage) return null;
  const pct = Math.round(Math.min(1, Math.max(0, usage.context_ratio)) * 100), kept = Math.round(usage.cache_hit_rate * 100);
  const filled = t`已用 ${formatTokens(usage.latest_input_tokens)}，上限 ${formatTokens(usage.context_window)}（${pct}%）`;
  const cost = estimate(usage);
  return (
    <>
      {/* Not every executor says how full its context is. */}
      {!!usage.context_window && (
        <span data-context-ring>
          <button ref={button} type="button" className="btn xs ghost" data-s={pct >= 90 ? "bad" : pct >= 70 ? "wait" : undefined} aria-haspopup="dialog" aria-expanded={open}
            aria-label={t`上下文：${filled}`} title={t`上下文：${filled}`} onClick={() => setOpen(!open)}>
            <svg className="hm-ring" viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="8" r="6" /><circle cx="8" cy="8" r="6" pathLength={100} strokeDasharray={`${pct} 100`} /></svg>
            <span className="num">{pct}%</span>
          </button>
          <Menu open={open} onClose={() => setOpen(false)} anchor={button} title={t`上下文`} role="dialog">
            <div data-context-popover>
              <Note>{filled}</Note>
              <dl className="hm-facts">
                <dt>{t`累计 Token`}</dt><dd className="num">{formatTokens(usage.total_tokens)}</dd>
                <dt>{t`缓存命中率`}</dt><dd className="num">{kept}%</dd>
                {cost && <><dt>{t`估算消耗`}</dt><dd className="num">{cost}</dd></>}
              </dl>
              <Line />
              <Item icon="spec" name={t`查看可观测`} onPick={() => navigate("/telemetry")} />
            </div>
          </Menu>
        </span>
      )}
      {usage.turns > 0 && (
        <button type="button" className="btn xs ghost hm-toks" title={t`查看可观测`} onClick={() => navigate("/telemetry")}>
          <span className="num ell">{[`${formatTokens(usage.total_tokens)} tok`, t`缓存 ${kept}%`, cost].filter(Boolean).join(" · ")}</span>
        </button>
      )}
    </>
  );
}
