import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api, type TimelineRow } from "@/api/client";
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
    <div data-topic-advice className="companion-choice-row">
      <span className="hm-sub min-w-0 basis-full break-words">{change ? t`已自动归到《${title}》` : t`和《${title}》是同一件事吗？`}</span>
      {!change && <button type="button" className="companion-choice-pill" disabled={busy}
        onClick={() => together.mutate({ act: () => api.fileThread(thread, id), did: () => t`归到《${title}》了` })}>{t`归到一起`}</button>}
      <button type="button" className="companion-choice-pill is-alt" disabled={busy} onClick={() => apart.mutate()}>{change ? t`撤回自动归类` : t`不是一件事`}</button>
      {error && <span role="alert" className="hm-note hm-bad">{error.message}</span>}
    </div>
  );
}
