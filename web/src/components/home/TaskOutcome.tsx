import { t } from "@lingui/core/macro";
import { useState } from "react";
import { Link } from "wouter";
import type { MissionDetail } from "@/api/client";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Icon } from "@/components/look/Icon";

// A quote from the first paragraph, never a verdict inferred from the wording.
// Leave logs, paths, fenced blocks and structured data in the expandable reply.
function excerpt(text: string) {
  const first = text.trim().split(/\n\s*\n/, 1)[0]?.trim();
  if (!first || /^[[{`~<>|$]/.test(first) || /(?:^|\s)\w+=\S|[\\/][^\s/]+[\\/]|\b(?:mis|thr|ses|cmd|msg)_\w+|[!-~]{48}/.test(first)) return "";
  const prose = first.replace(/^#{1,6}\s+/, "").replace(/\*\*([^*]+)\*\*/g, "$1").replace(/\s+/g, " ");
  if (prose.includes("|") || prose.includes("](")) return "";
  const chars = Array.from(prose);
  return chars.length > 100 ? chars.slice(0,100).join("") + "…" : prose;
}

export function TaskOutcome({ data }: { data: MissionDetail }) {
  const [expanded, setExpanded] = useState(false);
  const { latest_result: answer, delivery, mission, workspace } = data;
  const last = data.mailbox?.at(-1);
  const criteria = data.revisions?.find(r => r.RevisionNo === mission.CurrentRevisionNo)?.Milestones ?? [];
  const rest = criteria.filter((_, i) => !workspace.checked?.includes(i));
  const left = rest.length;
  const quote = excerpt(answer);
  const first = rest[0];
  const prompt = left === 1 && first ? t`还需核对「${first}」` : left ? t`还有 ${left} 项待核对` : t`验收条件已全部勾选`;
  const check = delivery?.steps
    ? t`独立检查通过 ${delivery.passed} / ${delivery.steps} 项` : t`没有独立检查记录`;
  const message = last?.reply_message_id;
  return (
    <div data-task-outcome className="ax-outcome">
      <div className="ax-outcome-heading"><Icon name="read" className="xs" />{t`本次结果`}</div>
      {quote ? <p className="ax-quote">{quote}</p> : <p>{t`已收到回复，具体内容可展开查看。`}</p>}
      <div className="ax-proof">{check}</div>
      {mission.Status === "active" && !!criteria.length && !delivery?.unfinished && <p className="ax-next">{prompt}</p>}
      <button type="button" className="ax-show-result" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
        {expanded ? t`收起回复` : t`展开回复`}<Icon name={expanded ? "up" : "down"} className="xs" />
      </button>
      {expanded && <div className="ax-raw">
        <div className="md hm-c"><MarkdownMessage content={answer} evidence /></div>
        {last?.thread_id && message && <Link className="hm-to" href={"/c/" + last.thread_id + "?reply=" + encodeURIComponent(message)}>{t`定位原回复`}</Link>}
      </div>}
    </div>
  );
}
