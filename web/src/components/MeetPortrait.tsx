import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState, type ReactNode } from "react";
import { Link } from "wouter";
import { locale } from "@/i18n";
import { meetApi, type DraftLine, type MeetDevice, type MeetHistory } from "@/api/meet";
import { FACETS } from "@/lib/facets";
import { AlertDialog } from "@/components/affect/dialog-clean";
import "./meet-portrait.css";

/** 画像按方面分组。称呼排在最前，要去掉的旧内容排在最后。 */
export function Facets<L extends DraftLine>({ lines, row }: { lines: L[]; row: (line: L, i: number) => ReactNode }) {
  const at = lines.map((l, i) => [l, i] as const);
  const known = ["name", "alex", ...FACETS.map(([section]) => section)] as string[];
  const groups: [string, (l: L) => boolean][] = [
    [t`称呼`, (l) => l.section === "name" || l.section === "alex"],
    ...FACETS.map(([section, , title]) => [title, (l: L) => l.section === section && !!(l.text || !l.replaces)] as [string, (l: L) => boolean]),
    [t`其他`, (l) => !known.includes(l.section)],
    [t`不再保留`, (l) => !l.text && !!l.replaces],
  ];
  return groups.map(([title, belongs]) => {
    const rows = at.filter(([l]) => belongs(l));
    return rows.length > 0 && (
      <section key={title} aria-label={title} className="meet-facet">
        <h4>{title}</h4>
        {rows.map(([l, i]) => row(l, i))}
      </section>
    );
  });
}

/** 一条的依据：本人的原话，和它是明说的还是归纳的。 */
export function Basis({ line }: { line: DraftLine }) {
  return (
    <ul className="hm-draft">
      <li>{line.stated ? t`你明说过` : line.basis?.length ? t`从你说过的话里归纳的` : t`沿用现在的档案`}{!!line.times && line.times > 1 && " · " + t`在 ${line.times} 段对话里看到`}</li>
      {line.basis?.map((b, i) => <li key={i}>「{b.quote}」 <span className="hm-sub">{[b.date, b.device, b.project].filter(Boolean).join(" · ")}</span></li>)}
    </ul>
  );
}

/** 换掉了哪几行。只是挪了位置的不提。 */
export const swapped = (l: DraftLine) => (l.replaces ?? []).filter((old) => old !== l.text);

export function PortraitHistory({ items }: { items: MeetHistory[] }) {
  if (!items.length) return null;
  return (
    <section aria-label={t`认识记录`} className="border-t border-[var(--hairline)] py-4">
      <h3 className="m-0 text-[15px] font-semibold">{t`认识记录`}</h3>
      <p className="my-1 text-[12px] leading-relaxed text-[var(--ink-3)]">{t`在原对话回看当时的草稿、修改和依据。未采用的草稿不会用于后续对话。`}</p>
      {items.map((m) => (
        <Link className="meet-history-link" key={m.thread_id} href={`/c/${m.thread_id}`}>
          <time dateTime={m.at}>{stamp(m.at)}</time>
          <span>{m.again ? t`重新认识一下` : t`互相认识`}</span>
          <strong>{m.state === "done" ? t`已保存` : t`未采用`}</strong>
        </Link>
      ))}
    </section>
  );
}

/** 看了多少由设备数，不由模型说。 */
export function readingNote(d: MeetDevice) {
  const parts = [{ waiting: t`等着开始`, reading: t`正在看`, done: t`看完了` }[d.state as string] ?? d.why ?? t`没看成`];
  const s = d.seen;
  if (s) {
    parts.push(s.total === 0 ? t`这段时间没有你说过的话` : s.lines < s.total ? t`看了 ${s.lines} 句，共 ${s.total} 句` : t`${s.total} 句，出自 ${s.talks} 段对话`);
    if (s.from) parts.push(t`只看到 ${new Date(s.from * 1000).toLocaleDateString(locale)} 以后的`);
    if (s.others) parts.push(t`${s.others} 句不是你写的，没有算`);
    if (s.unread) parts.push(t`${s.unread} 段没读出来`);
    if (s.unsure) parts.push(t`${s.unsure} 条看不出是不是你写的，没有看`);
  }
  return parts.join(" · ");
}

const stamp = (at: string) => new Date(at).toLocaleString(locale, { year: "numeric", month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });

/** Read the text only on explicit expansion. No draft is added to chat messages. */
export function PortraitReview({ item }: { item: MeetHistory }) {
  const [open, show] = useState(false);
  const [ask, confirm] = useState(false);
  const qc = useQueryClient();
  const id = item.thread_id;
  const key = ["meet", "review", id];
  const result = useQuery({ queryKey: key, queryFn: () => meetApi.review(id), retry: false, gcTime: 0, enabled: open });
  const remove = useMutation({
    mutationFn: () => meetApi.decide({ action: "clear_review", thread_id: id }),
    onSuccess: () => {
      qc.setQueryData<MeetHistory[]>(["meet", "history"], (old) => old?.filter((one) => one.thread_id !== id));
      qc.removeQueries({ queryKey: key });
      void qc.invalidateQueries({ queryKey: ["meet"] });
    },
  });
  const record = result.data;
  const saved = item.state === "done";
  const shown = record?.lines?.length ? record.lines : record?.draft ?? [];
  const proposed = (l: DraftLine) => record?.draft?.find((d) => d.section === l.section && d.text === l.text);
  const dropped = record?.draft?.filter((d) => d.text && !shown.some((l) => l.text === d.text)) ?? [];
  return (
    <section data-meet-review={item.state} aria-label={t`画像回顾`} className="companion-panel-card hm-card hm-met">
      <div className="meet-review-top">
        <strong>{saved ? t`个人画像 · 已保存` : t`个人画像 · 未采用`}</strong>
        <time className="hm-sub" dateTime={item.at}>{stamp(item.at)}</time>
        <button type="button" aria-expanded={open} className="btn sm ghost" onClick={() => show(!open)}>{open ? t`收起记录` : t`回看这次记录`}</button>
      </div>
      {!saved && <p className="hm-sub">{t`这次没有改动个人档案。仅本人可回看，不会带入后续对话。`}</p>}
      {open && (result.isPending ? <p className="hm-sub">{t`正在读取…`}</p> : result.error ? <p className="hm-sub hm-bad" role="alert">{result.error.message}</p> : record && <>
        {shown.length ? <Facets lines={shown} row={(l, i) => (
          <details className="meet-evidence" key={i}>
            <summary>{l.text || t`去掉「${(l.replaces ?? []).join("」「")}」`}</summary>
            <Basis line={{ ...l, ...proposed(l) }} />
          </details>
        )} /> : <p className="hm-sub">{t`这次没有形成画像。`}</p>}
        {!!dropped.length && <details>
          <summary>{t`改过或去掉的 ${dropped.length} 条`}</summary>
          {dropped.map((l, i) => <p className="hm-sub" key={i}>{l.text}</p>)}
        </details>}
        {!!item.devices.length && <details>
          <summary>{t`历史来源`}</summary>
          {item.devices.map((d) => (
            <div className="meet-evidence" key={d.id}>
              {d.name} · {readingNote(d)}
              {d.thread_id && <Link className="hm-to" href={`/c/${d.thread_id}`}>{t`打开当时的对话`}</Link>}
            </div>
          ))}
        </details>}
        <div className="hm-acts">
          <Link className="btn sm ghost" href="/settings">{t`当前档案`}</Link>
          <button className="btn sm ghost" type="button" onClick={() => confirm(true)}>{t`清除这次记录`}</button>
        </div>
        <AlertDialog open={ask} onOpenChange={confirm} danger title={t`清除这次认识记录？`}
          description={t`移除这次回看的草稿、修改和依据。个人档案、已保存版本和原对话不变。清除后不能恢复。`}
          confirmLabel={t`确认清除`} cancelLabel={t`取消`} onConfirm={() => remove.mutateAsync()}>
          {remove.error && <p role="alert">{remove.error.message}</p>}
        </AlertDialog>
      </>)}
    </section>
  );
}
