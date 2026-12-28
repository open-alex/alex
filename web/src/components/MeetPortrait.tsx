import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useLayoutEffect, useRef, useState } from "react";
import { Link } from "wouter";
import { locale } from "@/i18n";
import { meetApi, type DraftLine, type MeetHistory } from "@/api/meet";
import { AlertDialog } from "@/components/affect/dialog-clean";
import "./meet-portrait.css";

// Older writers only supply evidence. Group related sentences into paragraphs,
// keeping existing preferences and each project boundary intact.
export function portrait(lines: DraftLine[], previous = "") {
  const inSection = (section: DraftLine["section"]) => lines.filter((l) => l.section === section && l.text.trim());
  const sentence = (value: string) => /[。！？.!?…]$/.test(value.trim()) ? value.trim() : value.trim() + t`。`;
  const name = inSection("name").at(-1)?.text;
  const assistant = inSection("alex").at(-1)?.text;
  const keeping = previous.split("\n").filter((line) => line.trim() && !lines.some((l) => l.replaces === line));
  const between = locale.startsWith("zh") ? "" : " ";
  const work = inSection("doing").map((l) => sentence(l.text)).join(between);
  const together = [...keeping, ...inSection("working").map((l) => l.text)].map(sentence).join(between);
  const project = inSection("project").map((l) => sentence(t`在「${l.project ?? ""}」项目中，${l.text}`)).join(between);
  return [
    [name && t`请叫我${name}。`, assistant && t`我会叫你${assistant}。`, work].filter(Boolean).join(between),
    together,
    project,
  ].filter(Boolean).join("\n\n");
}

export function PortraitEditor({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const ref = useRef<HTMLTextAreaElement>(null);
  useLayoutEffect(() => {
    const area = ref.current;
    if (!area) return;
    const fit = () => {
      area.style.height = "auto";
      area.style.height = area.scrollHeight + 2 + "px";
    };
    fit();
    window.addEventListener("resize", fit);
    return () => window.removeEventListener("resize", fit);
  }, [value]);
  return <textarea className="meet-article" aria-label={t`编辑整篇画像`} ref={ref} value={value} maxLength={2000} rows={3} onChange={(e) => onChange(e.target.value)} />;
}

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
  const original = record?.story || portrait(record?.draft ?? []);
  const edited = record?.edited || (record?.lines ? portrait(record.lines) : "");
  return (
    <section data-meet-review={item.state} aria-label={t`画像回顾`} className="companion-panel-card hm-card hm-met">
      <div className="meet-review-top">
        <strong>{saved ? t`个人画像 · 已保存` : t`个人画像 · 未采用`}</strong>
        <time className="hm-sub" dateTime={item.at}>{stamp(item.at)}</time>
        <button type="button" aria-expanded={open} className="btn sm ghost" onClick={() => show(!open)}>{open ? t`收起记录` : t`回看这次记录`}</button>
      </div>
      {!saved && <p className="hm-sub">{t`这次没有改动个人档案。仅本人可回看，不会带入后续对话。`}</p>}
      {open && (result.isPending ? <p className="hm-sub">{t`正在读取…`}</p> : result.error ? <p className="hm-sub hm-bad" role="alert">{result.error.message}</p> : record && <>
        {edited || original ? <>
          <h4>{saved ? t`当时保存的内容` : t`当时的草稿`}</h4>
          <div className="meet-article">{edited || original}</div>
          {original && edited && original !== edited && <details>
            <summary className="hm-sub">{t`比较原稿`}</summary>
            <div className="meet-article">{original}</div>
          </details>}
        </> : <p className="hm-sub">{t`这次没有形成画像正文。`}</p>}
        {!!record.draft?.length && <details>
          <summary>{t`变更与原话依据`}</summary>
          {record.draft.map((line, i) => (
            <div className="meet-evidence" key={i}>
              {line.replaces && <div className="hm-sub">{t`此前写的是「${line.replaces}」`}</div>}
              <div>{line.project && <strong>{line.project} · </strong>}{line.text || t`建议去掉`}</div>
              {line.basis?.map((b, index) => <p className="hm-sub" key={index}>「{b.quote}」 {[b.date, b.device, b.project].filter(Boolean).join(" · ")}</p>)}
            </div>
          ))}
        </details>}
        {!!item.devices.length && <details>
          <summary>{t`历史来源`}</summary>
          {item.devices.map((d) => (
            <div className="meet-evidence" key={d.id}>
              {d.name} · {d.why || (d.state === "done" ? t`看完了` : t`未读完`)}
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
