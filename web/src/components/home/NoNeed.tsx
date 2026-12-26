import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "@/api/client";

/** 额度用完、到点自己接着做的那一轮，不用它接着做了。 */
export function useNoNeed(thread: string, turn: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => api.noNeed(thread, turn),
    onSettled: () => Promise.all(["timeline", "thread", "threads", "progress"].map((key) => qc.invalidateQueries({ queryKey: [key] }))),
  });
}

export function NoNeed({ thread, turn }: { thread: string; turn: string }) {
  const off = useNoNeed(thread, turn);
  return (
    <>
      <button type="button" className="btn sm" disabled={off.isPending || off.isSuccess} onClick={() => off.mutate()}>{t`不用了`}</button>
      {off.isError && <span role="alert" className="hm-sub hm-bad">{off.error.message}</span>}
    </>
  );
}
