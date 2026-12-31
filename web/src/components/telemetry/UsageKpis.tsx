import { coverage, price, reportedUSD } from "@/lib/usageCost";
import { t } from "@lingui/core/macro";
import type { CacheSample, UsageTotals } from "@/api/client";
import { Card, CardContent } from "@/components/affect/card-clean";
import { formatTokens } from "@/components/models/modelUtils";

interface Props {
  totals: UsageTotals;
  rangeLabel: string;
}

function sampleText(sample: CacheSample) {
  if (!sample?.input) return t`暂无记录`;
  return t`${(sample.read / sample.input * 100).toFixed(1)}% · ${sample.records} 条`;
}

export function UsageKpis({ totals, rangeLabel }: Props) {
  const totalTokens = totals.input_tokens + totals.output_tokens;
  const cached = totals.cached_input_tokens;
  const reusePct = (totals.prefix_reuse_rate * 100).toFixed(1);

  return (
    <div className="usage-metrics grid grid-cols-2 lg:grid-cols-4">
      <Card>
        <CardContent>
          <div className="text-[11.5px] font-medium text-[var(--ink-3)]">{t`总计 Token`}</div>
          <div className="mt-1.5 font-mono text-[20px] sm:text-[22px] font-semibold leading-tight tabular-nums text-[var(--ink)]">
            {formatTokens(totalTokens)}
          </div>
          <div className="mt-1 text-[11px] leading-snug tabular-nums text-[var(--ink-3)]">{t`输入 ${formatTokens(totals.input_tokens)} · 输出 ${formatTokens(totals.output_tokens)}`}
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardContent>
          <div className="text-[11.5px] font-medium text-[var(--ink-3)]">{t`输入缓存命中率`}</div>
          <div className="mt-1.5 font-mono text-[20px] sm:text-[22px] font-semibold leading-tight tabular-nums text-[var(--ink)]">
            {totals.input_tokens ? (totals.cache_hit_rate * 100).toFixed(1) + "%" : "—"}
          </div>
          <div className="mt-1 text-[11px] tabular-nums text-[var(--ink-3)]">{t`缓存读 ${formatTokens(cached)} · 写 ${formatTokens(totals.cache_write_tokens)}`}
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardContent>
          <div className="text-[11.5px] font-medium text-[var(--ink-3)]">{t`用量记录`}</div>
          <div className="mt-1.5 font-mono text-[20px] sm:text-[22px] font-semibold leading-tight tabular-nums text-[var(--ink)]">
            {totals.runs}
          </div>
          <div className="mt-1 text-[11px] tabular-nums text-[var(--ink-3)]">{t`已记录结果的会话 ${totals.sessions}`}
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardContent>
          <div className="text-[11.5px] font-medium text-[var(--ink-3)]">{t`预估费用`}</div>
          <div className="mt-1.5 font-mono text-[20px] sm:text-[22px] font-semibold leading-tight tabular-nums text-[var(--ink)]">
            {price(totals)}
          </div>
          <div className="mt-1 text-[11px] leading-snug text-[var(--ink-3)]">
            {reportedUSD(totals) === undefined ? t`当前区间未上报费用` : coverage(totals) || t`${rangeLabel}累计已上报账单`}
          </div>
        </CardContent>
      </Card>
      <div className="col-span-full rounded-xl border border-[var(--hairline)] bg-[var(--surface-l2)] px-4 py-3 text-[12px]">
        <div className="flex flex-wrap gap-x-6 gap-y-1 font-medium tabular-nums">
          <span>{t`做完 ${totals.succeeded_runs}`}</span>
          <span>{t`失败 ${totals.failed_runs}`}</span>
          <span>{t`中断 ${totals.interrupted_runs}`}</span>
          <span>{t`额度暂停 ${totals.quota_runs}`}</span>
          <span>{t`结果不明 ${totals.unknown_runs}`}</span>
        </div>
        <div className="mt-1 flex flex-wrap gap-x-6 gap-y-1 tabular-nums text-[var(--ink-3)]">
          <span>{t`会话首条　${sampleText(totals.first)}`}</span>
          <span>{t`后续记录　${sampleText(totals.subsequent)}`}</span>
          <span>{t`发生缓存读取的记录　${totals.runs ? reusePct + "%" : "—"}`}</span>
        </div>
        <p className="mt-1 text-[var(--ink-3)]">{t`每个会话只统计最后一次状态。命中率按缓存读取量除以总输入量计算。首条按会话首次上报区分，单轮可能上报多次。`}</p>
      </div>
    </div>
  );
}
