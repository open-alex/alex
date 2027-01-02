import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { useCallback } from "react";
import { api, type PageLayout } from "@/api/client";
import { unreached } from "@/api/webAccess";
import { arranged, menuOf, present, relisted, usualOf } from "./pages";
import { toast } from "./Toast";

const KEY = ["layout"];
/** 上次读到的先摆着，不然每次打开都先按默认的画一遍，再跳成他的。 */
const KEPT = "alex-layout";
const kept = (): PageLayout => {
  try {
    return JSON.parse(localStorage.getItem(KEPT) ?? "{}") as PageLayout;
  } catch {
    return {};
  }
};

/** 还在路上的改动盖在读到的上面：那一次读可能早于这一次改。lost 是刚知道没存下来的那次，不算。 */
const withUnsaved = (qc: QueryClient, layout: PageLayout, lost?: PageLayout): PageLayout =>
  Object.assign({}, layout, ...qc.getMutationCache().findAll({ mutationKey: KEY, status: "pending" }).map((m) => m.state.variables).filter((change) => change !== lost));

const keep = (layout: PageLayout) => localStorage.setItem(KEPT, JSON.stringify(layout));

/** 左栏他摆成什么样，哪些收着也算。改了当场就变，一次一次照先后存。连不上就先这样摆着，连上再存；Alex 说没存成，才回到存着的那样，并且告诉他。 */
export function useLayout() {
  const qc = useQueryClient();
  const query = useQuery({
    queryKey: KEY,
    queryFn: async () => {
      const layout = await api.layout();
      keep(layout);
      return withUnsaved(qc, layout);
    },
  });
  const { mutate } = useMutation({
    mutationKey: KEY,
    scope: { id: "layout" },
    mutationFn: api.saveLayout,
    retry: (_, e) => unreached(e),
    retryDelay: 3000,
    onSuccess: keep,
    onError: (e: Error, change: PageLayout) => {
      qc.setQueryData<PageLayout>(KEY, withUnsaved(qc, kept(), change));
      toast(t`刚才摆的没有存下来，先放回原样：${e.message}`, { bad: true });
    },
    onSettled: () => {
      if (qc.isMutating({ mutationKey: KEY }) === 1) void qc.invalidateQueries({ queryKey: KEY });
    },
  });
  const save = useCallback(
    (change: PageLayout) => {
      mutate(change);
      qc.setQueryData<PageLayout>(KEY, (was) => ({ ...(was ?? kept()), ...change }));
    },
    [mutate, qc],
  );
  return { layout: query.data ?? kept(), save };
}

/** 菜单上现在有哪几页，照什么先后。左栏、手机和设置里排的是同一份。 */
export function useMenu() {
  const { layout, save } = useLayout(), messages = !!layout.messages, open = !!layout.menu?.open;
  const whole = arranged(layout.menu, messages);
  return { list: present(whole, messages), usual: usualOf(messages), open, messages, store: (next: string[], opened = open) => save({ menu: menuOf(relisted(next, whole), opened, messages) }) };
}
