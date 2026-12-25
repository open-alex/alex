import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { Link, useLocation } from "wouter";
import { api, type RouteRecord } from "@/api/client";
import { Checkbox } from "@/components/affect/checkbox-clean";
import { Popover } from "@/components/affect/popover-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { routedBy } from "@/lib/routes";
import { useThreadList } from "./useThreadPages";

/** 一句话放错了地方：能挪去哪几条，后面说的哪几句一起走。 */
export function useMove(route: RouteRecord, threadId: string, onMoved: (to: string) => void) {
  const qc = useQueryClient();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const after = useQuery({ queryKey: ["saidAfter", route.id], queryFn: () => api.saidAfter(route.id), enabled: open, staleTime: 0 }).data ?? [];
  const [along, setAlong] = useState<string[]>([]);
  const list = useThreadList(open ? query : "", {}, open);
  const move = useMutation({
    mutationFn: (to: string) => api.moveRoute(route.id, to, along),
    onSuccess: (res) => {
      setOpen(false);
      for (const key of ["timeline", "threads", "thread"]) void qc.invalidateQueries({ queryKey: [key] });
      onMoved(res.thread_id);
    },
  });
  return {
    open, after, along, list, move, query, setQuery,
    others: list.rows.filter((th) => th.ID !== threadId).slice(0, list.words ? undefined : 8),
    take: (id: string) => setAlong((was) => (was.includes(id) ? was.filter((one) => one !== id) : [...was, id])),
    start: () => (setQuery(""), setOpen(true)),
    close: () => setOpen(false),
  };
}

/** 首页或飞书说的话由 Alex 放进了这条对话。放错了，从这里挪走。 */
export function MoveMessage({ route, threadId }: { route: RouteRecord; threadId: string }) {
  const [, navigate] = useLocation();
  const { open, after, along, list, move, query, setQuery, others, take, start, close } = useMove(route, threadId, (to) => navigate(`/c/${to}`));
  if (route.moved_to)
    return <Link href={`/c/${route.moved_to}`} className="text-[11.5px] text-[var(--ink-3)] hover:text-[var(--ink)]">{t`已改到另一条对话`}</Link>;

  // 分类器放的一直看得见；按规则放的，指到这句话时才出现。反问时你点过的，就是你定的。
  const by = route.picked ? "owner" : route.by;
  const guessed = by !== "rule" && by !== "owner";
  const item = "w-full shrink-0 truncate rounded-md px-2 py-1.5 text-left text-[12.5px] hover:bg-[var(--fill)] disabled:opacity-60";
  return (
    <div className={`relative flex items-center gap-1.5 text-[11.5px] text-[var(--ink-3)] ${guessed || route.picked || open ? "" : "opacity-0 transition-opacity group-hover:opacity-100 focus-within:opacity-100 pointer-coarse:opacity-100"}`}>
      {guessed && <span title={routedBy(by)}>{t`Alex 放在这里`}</span>}
      {route.picked && <span>{routedBy(by)}</span>}
      <button type="button" aria-haspopup="dialog" aria-expanded={open} onClick={start} className="rounded px-1 py-0.5 underline-offset-2 hover:text-[var(--ink)] hover:underline pointer-coarse:py-2">{t`改到别的对话`}</button>
      <Popover open={open} onClose={close} side="bottom" align="end" title={t`这句话该去哪儿`} description={t`会在那边重新说一遍，因它在这里开始的事会停下。`} width={300}>
        {after.length > 0 && (
          <fieldset className="m-0 mb-1.5 flex min-w-0 flex-col gap-1 border-0 border-b border-solid border-[var(--hairline)] p-0 pb-2">
            <legend className="p-0 pb-1 text-[12px] text-[var(--ink-2)]">{t`后面说的，要一起挪走就勾上`}</legend>
            {after.map((s) => (
              <Checkbox key={s.id} checked={along.includes(s.id)} disabled={move.isPending} label={s.text}
                onChange={() => take(s.id)} />
            ))}
          </fieldset>
        )}
        <TextField size="sm" clearable placeholder={t`按标题或说过的话找`} value={query} onChange={(e) => setQuery(e.target.value)} labels={{ clear: t`清除搜索` }} className="mb-1.5" />
        {list.words && list.failed && <p role="alert" className="m-0 pb-1.5 text-[12px] text-[var(--ink-3)]">{t`说过的话现在搜不了，只按标题找了`}</p>}
        <div className="flex max-h-[300px] flex-col overflow-y-auto">
          <button type="button" className={item} disabled={move.isPending} onClick={() => move.mutate("")}>{t`新开一条`}</button>
          {others.map((th) => (
            <button key={th.ID} type="button" className={item} disabled={move.isPending} onClick={() => move.mutate(th.ID)}>{list.activities.get(th.ID)?.title}</button>
          ))}
          {list.words && list.more && <button type="button" className={`${item} text-[var(--ink-3)]`} disabled={list.busy} onClick={() => void list.next()}>{t`再找更早的`}</button>}
          {list.words && !others.length && list.current && !list.failed && <span className="px-2 py-1.5 text-[12px] text-[var(--ink-3)]">{t`没有匹配的对话`}</span>}
          {(!list.current && !list.failed || move.isPending) && <Spinner size={14} />}
        </div>
        {move.isError && <p role="alert" className="m-0 pt-2 text-[12px] text-[var(--danger-fg)]">{move.error.message}</p>}
      </Popover>
    </div>
  );
}
