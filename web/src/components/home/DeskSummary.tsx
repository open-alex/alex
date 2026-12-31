import { t } from "@lingui/core/macro";
import type { DeskMatter } from "@/api/client";
import { reviewNotes } from "@/components/MilestoneEvidence";
import { deskDetail } from "@/lib/desk";
import { clockTime, waitTime } from "@/lib/workStatus";

/** The same rule applies to a recorded result, a reply and a classified note. */
export function DeskSummary({ item }: { item: DeskMatter }) {
  const outcome = ["replied", "delivered", "unverified"].includes(item.state);
  const detail = deskDetail(item)?.trim();
  const conclusion = outcome && (item.summary?.trim() || detail);
  const primary = conclusion || item.title;
  const secondary = conclusion ? item.title : outcome ? item.source : detail;
  const notes = reviewNotes(item);
  if (item.state === "unverified") notes.unshift(t`未核实上线`);
  return <>
    <span className="desk-primary" title={primary}>{primary}</span>
    <small className="desk-meta" title={[secondary, waitTime(item.since), ...notes].filter(Boolean).join(" · ")}>
      {secondary && <span>{secondary}</span>}
      <time dateTime={item.since}>{secondary && " · "}{clockTime(item.since)}</time>
      {notes.map((note, i) => <span className="desk-review" key={i}> · {note}</span>)}
    </small>
  </>;
}

export function EmptyWork() {
  return <p className="companion-quiet-note ax-task-none" data-doing-card>{t`没有要你定的，也没有在做的`}</p>;
}
