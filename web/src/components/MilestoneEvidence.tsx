import { t } from "@lingui/core/macro";
import type { MilestoneView, ReviewNote } from "@/api/client";

function summary(view: MilestoneView) {
  const { count, total } = view;
  const missing = view.missing?.join(t`；`);
  return t`执行器自述 · ${count}/${total} 条有证据` + (missing ? t`，缺：${missing}` : "");
}

function verified(fact: NonNullable<MilestoneView["verified"]>[number]) {
  const commit = fact.commit.slice(0, 12), branch = fact.branch || t`目标分支`;
  return fact.live ? [t`已核对 · ${commit} 已上线`, fact.version].filter(Boolean).join(" ") : t`已核对 · ${commit} 已进入 ${branch}`;
}

export function reviewNotes(note: ReviewNote) {
  const lines: string[] = [];
  if (note.unchecked_note) lines.push(t`还没验证：${note.unchecked_note}`);
  if (note.standards) lines.push(summary(note.standards));
  return lines.concat(note.standards?.verified?.map(verified) ?? []);
}

export function ReviewLines({ note }: { note: ReviewNote }) {
  const report = note.standards && summary(note.standards);
  return <>
    {report && <small className="block truncate text-xs" title={report}>{report}</small>}
    {note.standards?.verified?.map((fact, i) => <small key={i} className="block truncate text-xs" title={fact.commit}>{verified(fact)}</small>)}
    {note.unchecked_note && <small className="block truncate text-xs" title={note.unchecked_note}>{t`还没验证：${note.unchecked_note}`}</small>}
  </>;
}

export function ReportLine({ item }: { item?: NonNullable<MilestoneView["items"]>[number] }) {
  if (!item) return null;
  return <span className={item.evidence ? "block text-[var(--ink-2)]" : "block text-[var(--attention-fg)]"}>
    {item.evidence || item.reason || t`未提供证据`}
  </span>;
}

export function MilestoneEvidence({ view, checklist }: { view?: MilestoneView; checklist?: boolean }) {
  if (!view) return null;
  return (
    <section data-milestone-evidence className="min-w-0 space-y-2 text-[13px] leading-5 [overflow-wrap:anywhere]">
      <strong>{summary(view)}</strong>
      {!checklist && view.items?.map((item) => (
        <div key={item.number}>
          <div>{item.number}. {item.text}</div>
          <ReportLine item={item} />
        </div>
      ))}
      {view.verified?.map((fact, i) => <div key={i} className="font-medium" title={fact.commit}>{verified(fact)}</div>)}
    </section>
  );
}
