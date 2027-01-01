import { t } from "@lingui/core/macro";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useState } from "react";
import { request, type Citation } from "@/api/personal";
import { Button } from "@/components/affect/button-clean";

const small = "text-[12px] leading-relaxed text-[var(--ink-3)] [overflow-wrap:anywhere]";
const line = "flex flex-wrap items-center gap-2";
const field = "max-w-full rounded-lg border border-[var(--hairline)] bg-[var(--surface)] px-2 py-1.5 text-[13px]";
const date = (ms: number) => new Date(ms).toLocaleString();

export function PersonalKnowledge() {
  const [open, setOpen] = useState(false);
  const [text, setText] = useState("");
  const [query, setQuery] = useState("");
  const notes = useQuery({
    queryKey: ["personal-feishu-library", query],
    queryFn: () => request({ Action: "library", Query: query }),
    enabled: open, gcTime: 0, retry: false, refetchInterval: open ? 15000 : false,
  });
  const remove = useMutation({
    mutationFn: (n: Citation) => request({ Action: "remove-note", ID: n.Source, Key: n.Key, NoteID: n.NoteID }),
    onSettled: () => void notes.refetch(),
  });
  return <details className="mb-3 rounded-xl border border-[var(--hairline)] p-3" onToggle={e => setOpen(e.currentTarget.open)}>
    <summary className="cursor-pointer text-sm font-medium">{t`飞书私有知识`}</summary>
    {open && <div className="mt-2 grid gap-2">
      <p className={small}>{t`仅本人和获授权的网页 Agent 可读。来源撤回、修改或过期后，同步到的变更会让关联知识失效。`}</p>
      <form className={line} onSubmit={e => { e.preventDefault(); setQuery(text.trim()); }}>
        <input className={field} aria-label={t`搜索飞书私有知识`} placeholder={t`搜索飞书私有知识`} value={text} onChange={e => setText(e.target.value)} />
        <Button size="sm" type="submit">{t`搜索`}</Button>
      </form>
      {(notes.error || remove.error) && <p role="alert" className={small}>{(notes.error || remove.error)?.message}</p>}
      {!notes.error && notes.data?.Notes?.length === 0 && <p className={small}>{t`没有匹配的已审核知识。可在设置的「个人飞书」核对原文后收录。`}</p>}
      {!notes.error && notes.data?.Notes?.map(n => <article key={n.NoteID} className="grid min-w-0 gap-1.5 border-t border-[var(--hairline)] py-2 [overflow-wrap:anywhere]">
        <p className="whitespace-pre-wrap text-sm">{n.Content}</p>
        <div className={small}>{n.Name} · {date(n.At)} · {n.Chat || n.Kind} · {n.Sender} · {n.Object} {n.Revision}</div>
        <details className={small}><summary className="cursor-pointer">{t`核对原文片段`}</summary><p className="whitespace-pre-wrap">{n.Excerpt}</p></details>
        <div><Button size="sm" variant="secondary" disabled={remove.isPending} onClick={() => remove.mutate(n)}>{t`取消收录，保留原文`}</Button></div>
      </article>)}
    </div>}
  </details>;
}
