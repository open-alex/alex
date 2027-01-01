import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, type TimelineRow } from "@/api/client";
import { Small } from "@/components/home/Failed";
import { Button } from "@/components/kit/button";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { takeBack, useRegroup } from "./useRegroup";

/** 只跟在作出判断的那次回答下面。刷新后也能撤回自动归组。 */
export function TopicAdvice({ thread, advice }: { thread: string; advice: NonNullable<TimelineRow["topic_advice"]> }) {
  const qc = useQueryClient();
  const { title, id, change } = advice;
  const together = useRegroup(() => {});
  const apart = useMutation({
    mutationFn: async () => {
      if (change) return takeBack(qc, change);
      await api.dismissTopic(thread, id);
      await qc.invalidateQueries({ queryKey: ["timeline"] });
    },
  });
  const busy = together.isPending || apart.isPending;
  const error = together.error ?? apart.error;
  return (
    <Stack data-topic-advice className="kit w-full gap-1">
      <Flex wrap className="gap-x-2 gap-y-1">
        <Text size="xs" tone="soft" className="break-words">{change ? t`已自动归到《${title}》` : t`和《${title}》是同一件事吗？`}</Text>
        {!change && <Button size="xs" disabled={busy} loading={together.isPending} onClick={() => together.mutate({ act: () => api.fileThread(thread, id), did: () => t`归到《${title}》了` })}>{t`归到一起`}</Button>}
        <Button size="xs" variant="ghost" disabled={busy} loading={apart.isPending} onClick={() => apart.mutate()}>{change ? t`撤回自动归类` : t`不是一件事`}</Button>
      </Flex>
      {error && <Small bad>{error.message}</Small>}
    </Stack>
  );
}
