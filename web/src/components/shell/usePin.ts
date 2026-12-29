import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient, type InfiniteData } from "@tanstack/react-query";
import { api, type ThreadPage } from "@/api/client";
import { toast } from "./Toast";

/** 置顶，或者放回原来的地方。当场就挪，没存成再挪回去，并且告诉他。存成以后 Alex 会说一声，各处的清单跟着重读。 */
export function usePin() {
  const qc = useQueryClient();
  const mark = (id: string, pinned_at?: string) =>
    qc.setQueriesData<InfiniteData<ThreadPage>>({ queryKey: ["threads", "pages"] }, (was) => was && {
      ...was, pages: was.pages.map((page) => ({ ...page, threads: page.threads?.map((th) => (th.ID === id ? { ...th, pinned_at } : th)) ?? null })),
    });
  return useMutation({
    scope: { id: "pin" },
    mutationFn: ({ id, on }: { id: string; on: boolean }) => api.pinThread(id, on),
    onMutate: async ({ id, on }) => {
      // 正读着的那份是改之前的，晚到了会把它又摆回去。
      await qc.cancelQueries({ queryKey: ["threads", "pages"] });
      mark(id, on ? new Date().toISOString() : undefined);
    },
    onError: (e, { on }) => {
      toast(on ? t`没有置顶成：${e.message}` : t`没有取消成：${e.message}`, { bad: true });
      void qc.invalidateQueries({ queryKey: ["threads"] });
    },
  }).mutate;
}
