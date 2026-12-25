import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle } from "lucide-react";
import { Link } from "wouter";
import { api } from "@/api/client";
import { Button } from "@/components/affect/button-clean";

/** 今天还能不能花，停着的点一下接着跑。首页的那一条见 home/HomeNotices。 */
export function useBudget() {
  const qc = useQueryClient();
  const b = useQuery({ queryKey: ["budget"], queryFn: api.budget }).data;
  const resume = useMutation({
    mutationFn: api.resumeBudget,
    onSuccess: (now) => qc.setQueryData(["budget"], now),
  });
  return { b, resume };
}

/** 花到每日上限，自动任务都停着，写明原因，点一下接着跑。拿不到用量不停，只在 reminds 的页面提醒。 */
export function BudgetNotice({ reminds }: { reminds?: boolean }) {
  const { b, resume } = useBudget();
  if (!b) return null;
  if (!b.paused) {
    if (!reminds || b.consecutive_usage_unknown < b.max_consecutive_usage_unknown) return null;
    return (
      <p data-usage-missing className="m-0 text-[12.5px] text-[var(--ink-2)]">
        {b.daily_cost_limit_usd > 0
          ? t`最近连续 ${b.consecutive_usage_unknown} 轮没有报告用量，今天的花费少算了，每日上限可能拦不住。自动任务照常运行。`
          : t`最近连续 ${b.consecutive_usage_unknown} 轮没有报告用量，今天的花费少算了。自动任务照常运行。`}
      </p>
    );
  }
  return (
    <div role="alert" data-budget-paused className="flex flex-wrap items-start gap-x-3 gap-y-2 rounded-xl border border-[var(--attention)]/35 bg-[var(--attention-soft)] px-4 py-3 text-[13px]">
      <AlertTriangle className="mt-0.5 size-4 shrink-0 text-[var(--attention-fg)]" strokeWidth={1.75} />
      <div className="min-w-[200px] flex-1">
        <div className="font-semibold text-[var(--attention-fg)]">{t`自动任务停着：${b.pause_reason ?? ""}`}</div>
        <div className="mt-0.5 text-[12px] text-[var(--ink-2)]">
          {t`定时任务和事项的自动推进都在等，你自己发的照常处理。明天自动恢复；现在恢复的话，再花满一个上限会再停。`}
        </div>
        {resume.isError && <div className="mt-1 text-[12px] text-[var(--danger-fg)]">{resume.error.message}</div>}
      </div>
      <div className="flex shrink-0 items-center gap-3">
        <Link href="/telemetry" className="text-[12px] text-[var(--ink-2)] no-underline hover:underline">{t`调整上限`}</Link>
        <Button variant="primary" size="sm" loading={resume.isPending} onClick={() => resume.mutate()}>{t`恢复自动任务`}</Button>
      </div>
    </div>
  );
}
