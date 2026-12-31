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

/** One commit is named; several become a count, and the result page lists each. */
function commits(view?: MilestoneView) {
  const facts = view?.verified ?? [];
  if (facts.length < 2) return facts.map(verified);
  const total = facts.length, live = facts.filter((fact) => fact.live).length;
  return [live ? t`已核对 ${total} 个提交，${live} 个已上线` : t`已核对 ${total} 个提交`];
}

/** What still needs a look comes first; proven commits lead only when nothing is missing. */
export function reviewNotes(note: ReviewNote) {
  const report = note.standards ? [summary(note.standards)] : [], proof = commits(note.standards);
  return [
    ...(note.unchecked_note ? [t`还没验证：${note.unchecked_note}`] : []),
    ...(note.standards?.missing?.length ? [...report, ...proof] : [...proof, ...report]),
  ];
}

export function ReviewLines({ note }: { note: ReviewNote }) {
  const report = note.standards && summary(note.standards);
  return <>
    {report && <small className="block truncate text-xs" title={report}>{report}</small>}
    {commits(note.standards).map((line) => <small key={line} className="block truncate text-xs" title={note.standards?.verified?.map(verified).join("\n")}>{line}</small>)}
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
