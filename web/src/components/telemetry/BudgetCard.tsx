import { coverage, price } from "@/lib/usageCost";
import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Play, Wallet } from "lucide-react";
import { useState } from "react";
import { api } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { TextField } from "@/components/affect/text-field-clean";

export function BudgetCard() {
  const qc = useQueryClient();
  const budgetQ = useQuery({ queryKey: ["budget"], queryFn: api.budget, refetchInterval: 15000 });
  const [editing, setEditing] = useState(false);
  const [limitInput, setLimitInput] = useState("");
  const [missInput, setMissInput] = useState("");
  const [err, setErr] = useState<string | null>(null);

  const validLimit = limitInput.trim() !== "" && Number.isFinite(Number(limitInput)) && Number(limitInput) >= 0;
  const validCount = Number.isSafeInteger(Number(missInput)) && Number(missInput) >= 1;

  const saveMut = useMutation({
    mutationFn: () =>
      api.updateBudget({
        daily_cost_limit_usd: Number(limitInput),
        max_consecutive_usage_unknown: Number(missInput),
      }),
    onSuccess: () => {
      setEditing(false);
      setErr(null);
      void qc.invalidateQueries({ queryKey: ["budget"] });
    },
    onError: (e: Error) => setErr(e.message),
  });

  const resumeMut = useMutation({
    mutationFn: api.resumeBudget,
    onSuccess: () => {
      setErr(null);
      void qc.invalidateQueries({ queryKey: ["budget"] });
    },
    onError: (e: Error) => setErr(e.message),
  });

  const b = budgetQ.data;
  const spendPct = b && b.daily_cost_limit_usd > 0
    ? Math.min(100, Math.round((b.daily_spend_usd / b.daily_cost_limit_usd) * 100))
    : 0;

  return (
    <Card>
      <CardHeader
        title={t`每日预算`}
        description={t`预算只累计已上报的费用。Codex 和 Antigravity 不报价格时，费用不会计入上限。达到上限会暂停自动任务，缺少用量时只提醒。`}
        action={
          <div className="flex items-center gap-2">
            {b && (
              <Badge size="sm" tone={b.paused ? "danger" : "success"} dot>
                {b.paused ? t`已自动暂停` : t`护栏正常`}
              </Badge>
            )}
            {b && !editing && (
              <Button
                variant="secondary"
                size="sm"
                onClick={() => {
                  setLimitInput(String(b.daily_cost_limit_usd ?? 0));
                  setMissInput(String(b.max_consecutive_usage_unknown ?? 3));
                  setEditing(true);
                }}
              >{t`调整上限`}</Button>
            )}
          </div>
        }
      />
      <CardContent>
        {budgetQ.isError && !b ? (
          <div role="alert">{t`预算加载失败。`}<Button size="sm" onClick={() => void budgetQ.refetch()}>{t`重试`}</Button></div>
        ) : !b ? (
          <div className="text-[12.5px] text-[var(--ink-3)]">{t`正在加载预算配置…`}</div>
        ) : editing ? (
          <div className="flex flex-col gap-3">
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="flex flex-col gap-1">
                <label className="text-[12px] font-medium text-[var(--ink-2)]">{t`每日费用上限 (USD，0=不限)`}</label>
                <TextField
                  type="number"
                  value={limitInput}
                  error={!validLimit && t`请输入非负金额，明确填 0 表示不限额`}
                  onChange={(e) => setLimitInput(e.target.value)}
                  aria-label={t`每日费用上限`}
                />
              </div>
              <div className="flex flex-col gap-1">
                <label className="text-[12px] font-medium text-[var(--ink-2)]">{t`连续几轮拿不到用量时提醒`}</label>
                <TextField
                  type="number"
                  value={missInput}
                  error={!validCount && t`请输入正整数`}
                  onChange={(e) => setMissInput(e.target.value)}
                  aria-label={t`连续几轮拿不到用量时提醒`}
                />
              </div>
            </div>
            {err && <div className="text-[12px] text-[var(--danger-fg)]">{err}</div>}
            <div className="flex justify-end gap-2">
              <Button variant="secondary" size="sm" onClick={() => setEditing(false)}>{t`取消`}</Button>
              <Button variant="primary" size="sm" loading={saveMut.isPending} disabled={!validLimit || !validCount || saveMut.isPending} onClick={() => saveMut.mutate()}>{t`保存上限`}</Button>
            </div>
          </div>
        ) : (
          <div className="flex flex-col gap-3">
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <div data-budget-spent="" className="flex flex-col gap-1.5">
                <div className="flex items-center justify-between text-[12.5px]">
                  <span className="inline-flex items-center gap-1.5 text-[var(--ink-2)]">
                    <Wallet className="size-3.5 text-[var(--ink-3)]" strokeWidth={1.75} />
                    <span>{t`今日花费`}</span>
                  </span>
                  <span className="font-mono font-medium tabular-nums text-[var(--ink)]">
                    {price(b)}
                    {b.daily_cost_limit_usd > 0 ? ` / $${b.daily_cost_limit_usd.toFixed(2)}` : t`（无上限）`}
                  </span>
                </div>
                {coverage(b) && <div className="text-xs text-[var(--ink-3)]">{coverage(b)}</div>}
                <div className="h-2 w-full overflow-hidden rounded-full bg-[var(--sunken)]">
                  <div
                    className="h-full rounded-full transition-all"
                    style={{
                      width: `${b.daily_cost_limit_usd > 0 ? spendPct : 0}%`,
                      background: b.paused ? "var(--danger)" : spendPct >= 80 ? "var(--attention)" : "var(--working)",
                    }}
                  />
                </div>
              </div>

              <div className="flex flex-col gap-1.5">
                <div className="flex items-center justify-between text-[12.5px]">
                  <span className="text-[var(--ink-2)]">{t`连续拿不到用量`}</span>
                  <span className="font-mono font-medium tabular-nums text-[var(--ink)]">
                    {b.consecutive_usage_unknown}/{b.max_consecutive_usage_unknown}
                  </span>
                </div>
                <div className="flex items-center gap-1.5">
                  {Array.from({ length: Math.min(8, Math.max(1, b.max_consecutive_usage_unknown)) }).map((_, i) => {
                    const hit = i < b.consecutive_usage_unknown;
                    return (
                      <span
                        key={i}
                        className="h-2 flex-1 rounded-full"
                        style={{
                          background: hit ? "var(--attention)" : "var(--sunken)",
                        }}
                      />
                    );
                  })}
                </div>
              </div>
            </div>

            {b.paused && (
              <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-3 py-2 text-[12px]">
                <span className="text-[var(--danger-fg)]">{b.pause_reason || t`已触发预算护栏自动暂停`}</span>
                <Button
                  variant="primary"
                  size="sm"
                  icon={<Play className="size-3" strokeWidth={1.75} />}
                  loading={resumeMut.isPending}
                  onClick={() => resumeMut.mutate()}
                >{t`恢复自动派发`}</Button>
              </div>
            )}
            {err && <div className="text-[12px] text-[var(--danger-fg)]">{err}</div>}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
