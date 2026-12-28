import { t } from "@lingui/core/macro";
import { useMutation, useQuery } from "@tanstack/react-query";
import { ArrowUpRight, Bookmark, Plus } from "lucide-react";
import { useState } from "react";
import { Link } from "wouter";
import "./topic-notes.css";
import { reqJSON, webHeaders } from "@/api/client";
import { Button } from "@/components/affect/button-clean";
import { Dialog } from "@/components/affect/dialog-clean";

type RecordKind = "decision" | "lesson";
type Source = { message: string; thread: string; text: string };
type Note = Source & { kind: RecordKind; revision: string; active: boolean; reason?: string; premise?: string; changedBy?: string };
type Notes = { topic: string; shared: boolean; compare: boolean; sources: Source[]; notes: Note[] };
type Edit = Source & Partial<Note> & { topic: string };

const field = "w-full rounded-lg border border-[var(--hairline)] bg-[var(--surface)] px-3 py-2 text-sm text-[var(--ink)]";
const quiet = "text-[13px] leading-5 text-[var(--ink-2)]";
const types = () => ({ decision: t`决定`, lesson: t`经验` });

export function TopicNotes({ thread, title, close }: { thread: string; title: string; close: () => void }) {
  const [editing, edit] = useState<Edit>();
  const [choosing, choose] = useState(false);
  const [search, find] = useState("");
  const [q, run] = useState("");
  const [remove, confirm] = useState("");
  const url = "/api/v1/threads/" + encodeURIComponent(thread) + "/topic-notes";
  const list = useQuery({
    queryKey: ["topic-notes", thread, q], gcTime: 0,
    queryFn: ({ signal }) => reqJSON<Notes>(url + (q ? "?q=" + encodeURIComponent(q) : ""), { headers: webHeaders, cache: "no-store", signal }),
  });
  const data = list.isError ? undefined : list.data;
  const back = () => { edit(undefined); choose(false); find(""); run(""); confirm(""); };
  const change = useMutation({
    mutationFn: (body: object) => reqJSON(url, { method: "POST", headers: webHeaders, body: JSON.stringify(body) }),
    onSuccess: async () => { back(); await list.refetch(); },
    onError: () => list.refetch(),
  });
  const problem = list.error ?? change.error;
  const busy = change.isPending;
  const exiting = () => { if (!busy) close(); };
  const cancel = () => { change.reset(); back(); };
  const stale = !!editing && (!data || editing.topic !== data.topic || !(editing.revision
    ? data.notes.some(n => n.revision === editing.revision)
    : data.sources.some(n => n.message === editing.message)));
  return (
    <Dialog open className="ax-note-dialog" onOpenChange={v => { if (!v) exiting(); }} closeLabel={t`关闭`} title={t`决定与经验`} width="550px"
      description={data?.notes.length === 1 && data.notes[0].text === title ? undefined : title} footer={editing || choosing ? <>
        <Button size="sm" variant="secondary" disabled={busy} onClick={cancel}>{t`取消`}</Button>
        {editing && <Button size="sm" loading={busy} disabled={stale} onClick={() => change.mutate({
          action: "save", topic: editing.topic, message: editing.message, revision: editing.revision,
          kind: editing.kind, reason: editing.reason, premise: editing.premise,
        })}>{t`保存记录`}</Button>}
      </> : <Button size="sm" disabled={!data || busy} icon={<Plus size={15} />} onClick={() => { change.reset(); confirm(""); choose(true); }}>{t`从原话添加`}</Button>}>
      <div className="grid min-w-0 gap-4 text-sm text-[var(--ink)] [overflow-wrap:anywhere]">
        {problem && <div role="alert" className="text-[var(--danger-fg)]">{problem.message} <button type="button" className="underline" onClick={() => { cancel(); void list.refetch(); }}>{t`刷新`}</button></div>}
        {list.isPending && <span role="status">{t`加载中…`}</span>}
        {data && <p className={quiet}>{data.shared
          ? t`只有同一话题的本人对话会参考生效中的记录，最多 8 条。原话撤回后不再沿用。`
          : t`个人档案共用已关闭。可以在这里查阅记录，不会自动带入对话。`}</p>}
        {data?.compare && editing?.kind === "decision" && !editing.revision && data.notes.some(n => n.kind === "decision" && n.premise && n.active) &&
          <span className={quiet}>{t`已启用本机话题分类器，保存时会核对先前的前提。只提示，不自动修改。`}</span>}
        {editing ? stale ? <div role="alert">{t`原话或记录已变，请取消后重新选择。`}</div> : <>
          <div className="flex gap-1 rounded-lg bg-[var(--fill)] p-1">
            {(["decision", "lesson"] as const).map(kind => <button key={kind} type="button" className="min-h-9 flex-1 rounded-md aria-pressed:bg-[var(--surface)] aria-pressed:shadow-sm" aria-pressed={editing.kind === kind} onClick={() => edit({ ...editing, kind })}>{types()[kind]}</button>)}
          </div>
          <blockquote className="m-0 whitespace-pre-wrap border-l-2 border-[var(--working-fg)] pl-3 leading-6">{editing.text}</blockquote>
          <label className="grid gap-1.5">{t`原因（可选）`}<textarea className={field} rows={2} maxLength={200} value={editing.reason ?? ""} onChange={e => edit({ ...editing, reason: e.target.value })} /></label>
          <label className="grid gap-1.5">{t`适用前提（可选）`}<input className={field} maxLength={200} value={editing.premise ?? ""} onChange={e => edit({ ...editing, premise: e.target.value })} /></label>
        </> : choosing ? <>
          <form className="flex items-center gap-2" onSubmit={e => { e.preventDefault(); run(search.trim()); }}>
            <input type="search" className={field} aria-label={t`搜索本人原话`} placeholder={t`搜索本人原话`} maxLength={100} value={search} onChange={e => find(e.target.value)} />
            <Button type="submit" variant="secondary" size="sm">{t`搜索`}</Button>
          </form>
          {data && (data.sources.length ? <div className="divide-y divide-[var(--hairline)]">
            {data.sources.map(m => <button type="button" key={m.message} className="block w-full rounded-md px-2 py-3 text-left leading-6 hover:bg-[var(--fill)]" onClick={() => edit({ ...m, kind: "decision", topic: data.topic })}>{m.text}</button>)}
          </div> : <p className={quiet}>{t`没有可添加的本人原话。`}</p>)}
        </> : data && (data.notes.length ? <div className="divide-y divide-[var(--hairline)]">
          {data.notes.map(n => {
            const newer = n.changedBy && data.notes.find(other => other.message === n.changedBy && other.active);
            const apply = (action: string) => change.mutate({ action, topic: data.topic, message: n.message, revision: n.revision });
            return <article key={n.message} data-topic-note className="grid gap-2 py-4 first:pt-0 last:pb-0">
              <div className="flex items-center gap-2 text-xs">
                <span className="font-medium text-[var(--working-fg)]">{types()[n.kind]}</span>
                {!n.active && <span className={quiet}>{t`已停用`}</span>}
                <Link className="ml-auto inline-flex items-center gap-1 text-[var(--working-fg)]" onClick={exiting} href={"/c/" + n.thread + "?reply=" + encodeURIComponent(n.message)}>{t`查看原话`}<ArrowUpRight size={13} /></Link>
              </div>
              <div className="whitespace-pre-wrap font-medium leading-6">{n.text}</div>
              {n.reason && <div className={quiet}>{t`原因`}　{n.reason}</div>}
              {n.premise && <div className={quiet}>{t`适用前提`}　{n.premise}</div>}
              {newer && <aside className="grid gap-1 rounded-xl bg-[var(--fill)] p-3 text-[13px]" data-premise-change>
                <strong className="text-[var(--attention-fg)]">{t`前提可能变了`}</strong>
                <div className="leading-5">{newer.text}</div>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <Link className="text-[var(--working-fg)]" href={"/c/" + newer.thread + "?reply=" + encodeURIComponent(newer.message)} onClick={exiting}>{t`查看新原话`}</Link>
                  <Button size="sm" variant="secondary" disabled={busy} onClick={() => apply("acknowledge")}>{t`知道了`}</Button>
                </div>
              </aside>}
              <div className="flex flex-wrap items-center gap-1">
                {remove === n.revision ? <>
                  <span className={quiet}>{t`只移除记录，保留原话。`}</span>
                  <Button size="sm" variant="ghost" onClick={() => confirm("")}>{t`取消`}</Button>
                  <Button size="sm" variant="destructive" disabled={busy} onClick={() => apply("forget")}>{t`确认移除`}</Button>
                </> : <>
                  <Button size="sm" variant="secondary" disabled={busy} onClick={() => edit({ ...n, topic: data.topic })}>{t`编辑`}</Button>
                  <Button size="sm" variant="ghost" disabled={busy} onClick={() => apply(n.active ? "retire" : "restore")}>{n.active ? t`不再沿用` : t`恢复沿用`}</Button>
                  <Button size="sm" variant="ghost" disabled={busy} onClick={() => confirm(n.revision)}>{t`移除`}</Button>
                </>}
              </div>
            </article>;
          })}
        </div> : <div className="grid justify-items-center gap-2 py-6 text-center">
          <Bookmark className="text-[var(--ink-3)]" size={22} />
          <strong>{t`还没有记录`}</strong>
          <span className={quiet}>{t`选一句你说过的话，记住当时为什么这样定。`}</span>
        </div>)}
      </div>
    </Dialog>
  );
}
