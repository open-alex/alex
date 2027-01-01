import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@/api/client";
import { Button, Go } from "@/components/kit/button";
import { Flex, Text } from "@/components/kit/layout";
import { Notice } from "@/components/kit/page";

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
      <Text block tone="soft" size="xs" data-usage-missing>
        {b.daily_cost_limit_usd > 0
          ? t`最近连续 ${b.consecutive_usage_unknown} 轮没有报告用量，今天的花费少算了，每日上限可能拦不住。自动任务照常运行。`
          : t`最近连续 ${b.consecutive_usage_unknown} 轮没有报告用量，今天的花费少算了。自动任务照常运行。`}
      </Text>
    );
  }
  return (
    <Notice data-budget-paused tone="bad" title={t`自动任务停着：${b.pause_reason ?? ""}`}
      act={<Flex wrap className="justify-end gap-1"><Go to="/telemetry">{t`调整上限`}</Go><Button variant="primary" loading={resume.isPending} onClick={() => resume.mutate()}>{t`恢复自动任务`}</Button></Flex>}>
      {t`定时任务和事项的自动推进都在等，你自己发的照常处理。明天自动恢复；现在恢复的话，再花满一个上限会再停。`}
      {resume.isError && <Text block size="xs" tone="bad">{resume.error.message}</Text>}
    </Notice>
  );
}
