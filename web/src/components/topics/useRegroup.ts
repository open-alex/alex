import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api, type Regrouped, type Topic } from "@/api/client";
import { toast } from "@/components/shell/Toast";

/** 每条对话最近一次是怎么改的。编号只在改的时候给，所以刷新以后就撤不回去了。 */
const last = new Map<string, { change: string; did: string }>();
export const lastOf = (...ids: (string | undefined)[]) => ids.map((id) => last.get(id ?? "")).find(Boolean);

const read = (qc: QueryClient) => Promise.all(["threads", "timeline", "thread"].map((key) => qc.invalidateQueries({ queryKey: [key] })));

export async function takeBack(qc: QueryClient, change: string) {
  try {
    await api.undoRegroup(change);
  } catch (e) {
    return toast((e as Error).message, { bad: true });
  }
  for (const [id, was] of last) if (was.change === change) last.delete(id);
  toast(t`撤回了，和原来一样`);
  await read(qc);
}

/** 归到哪件、拿出来、合成一件。改完说一声，旁边就能撤回；从它开出来的也跟着走了，要写明几条。 */
export function useRegroup(done: (topic?: Topic) => void) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ act }: { act: () => Promise<Regrouped>; did: (res: Regrouped) => string }) => act(),
    onSuccess: (res, { did }) => {
      const words = did(res);
      for (const id of [...res.moved, res.topic?.id]) if (id) last.set(id, { change: res.change, did: words });
      toast(words, { act: { name: t`撤回`, run: () => void takeBack(qc, res.change) } });
      done(res.topic);
      void read(qc);
    },
  });
}
