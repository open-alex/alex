import { useEffect, useReducer, useSyncExternalStore } from "react";
import { api } from "@/api/client";

/** 同一个请求会同时出现在总台右栏和对话里。Infinity 是正在办，否则是办好的时刻。 */
const answered = new Map<string, number>();
const heard = new Set<() => void>();
const mark = (id: string, at?: number) => {
  if (at === undefined) answered.delete(id);
  else answered.set(id, at);
  for (const tell of heard) tell();
};
const listen = (tell: () => void) => {
  heard.add(tell);
  return () => void heard.delete(tell);
};

export const answerApproval = async (id: string, approved: boolean) => {
  mark(id, Infinity);
  try {
    const { saved } = await api.resolveApproval(id, approved);
    mark(id, Date.now());
    return saved;
  } catch (e) {
    mark(id);
    throw e;
  }
};

/** 在哪一处按过都算，直到清单重读过。重读以后还在等的，按钮就还给它。 */
export const useAnswered = (id: string | undefined, readAt: number) =>
  useSyncExternalStore(listen, () => (answered.get(id ?? "") ?? -Infinity) >= readAt);

export const isOver = (expiresAt?: string) => !!expiresAt && Date.parse(expiresAt) <= Date.now();

/** 到点只把批准按钮关掉。作废由 Hub 来做，这里不替他答。 */
export function useOver(expiresAt?: string) {
  const [, look] = useReducer((n: number) => n + 1, 0);
  useEffect(() => {
    const left = Date.parse(expiresAt ?? "") - Date.now();
    if (!(left > 0) || left > 2 ** 31 - 1) return;
    const id = window.setTimeout(look, left + 20);
    return () => window.clearTimeout(id);
  }, [expiresAt]);
  return { over: isOver(expiresAt), look };
}
