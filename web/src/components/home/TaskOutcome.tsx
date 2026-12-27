import { t } from "@lingui/core/macro";
import { fromMarkdown } from "mdast-util-from-markdown";
import { useMemo, useState } from "react";
import { Link } from "wouter";
import type { MissionDetail } from "@/api/client";
import { MissionReply } from "@/components/MissionReply";
import { Icon } from "@/components/look/Icon";

type Paragraph = Extract<ReturnType<typeof fromMarkdown>["children"][number], {type:"paragraph"}>;

// Only visible words, never a link destination. Reject the whole paragraph
// if stripping a command or path would change what the user reads.
function inlineWords(nodes: Paragraph["children"]): string | null {
  let text = "";
  for (const node of nodes) {
    switch (node.type) {
      case "text":
        text += node.value;
        break;
      case "break":
        text += " ";
        break;
      case "inlineCode":
        if (!/^[\p{L}\p{N}_.$():-]{1,44}$/u.test(node.value)) return null;
        text += node.value;
        break;
      case "link":
      case "strong":
      case "emphasis": {
        const label = inlineWords(node.children);
        if (label === null) return null;
        text += label;
        break;
      }
      default:
        return null;
    }
  }
  return text;
}

// Keep the source answer available and leave verification to the receipts.
function excerpt(text: string, limit = 100) {
  for (const node of fromMarkdown(text.slice(0, 2400)).children) {
    if (node.type !== "paragraph") continue;
    const prose = inlineWords(node.children)?.replace(/\s+/g, " ").trim();
    if (!prose || /^[[{`~<>|$]/.test(prose) || /(?:^|\s)\w+=\S|[\\/][^\s/]+[\\/]|\b(?:mis|thr|ses|cmd|msg)_\w+|[!-~]{48}/.test(prose)) continue;
    if (prose.includes("|") || prose.includes("](") || prose.includes("`")) continue;
    const chars = Array.from(prose);
    return chars.length > limit ? chars.slice(0, limit).join("") + "…" : prose;
  }
  return "";
}

export function TaskOutcome({ data }: { data: MissionDetail }) {
  const [expanded, setExpanded] = useState(false);
  const { latest_result: answer, delivery, mission, workspace } = data;
  const last = data.mailbox?.at(-1);
  const criteria = data.revisions?.find(r => r.RevisionNo === mission.CurrentRevisionNo)?.Milestones ?? [];
  const rest = criteria.filter((_, i) => !workspace.checked?.includes(i));
  const left = rest.length;
  const instruction = last?.instruction ?? "";
  const request = useMemo(() => excerpt(instruction, 40), [instruction]);
  const quote = useMemo(() => {
    const paragraph = excerpt(answer);
    // An executor echoing the prompt has not supplied a conclusion.
    return paragraph === excerpt(instruction) ? "" : paragraph;
  }, [answer, instruction]);
  const first = rest[0];
  const prompt = left === 1 && first ? t`还需核对「${first}」` : left ? t`还有 ${left} 项待核对` : t`验收条件已全部勾选`;
  const check = delivery?.steps
    ? t`独立检查通过 ${delivery.passed} / ${delivery.steps} 项` : t`没有独立检查记录`;
  const message = last?.reply_message_id;
  return (
    <div data-task-outcome className="ax-outcome">
      <div className="ax-outcome-heading"><Icon name="read" className="xs" />{t`本次结果`}</div>
      <p className="ax-quote">{quote || (request ? t`已回复「${request}」` : t`已收到回复，具体内容可展开查看。`)}</p>
      <div className="ax-proof">{check}</div>
      {mission.Status === "active" && !!criteria.length && !delivery?.unfinished && <p className="ax-next">{prompt}</p>}
      <button type="button" className="ax-show-result" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
        {expanded ? t`收起回复` : t`展开回复`}<Icon name={expanded ? "up" : "down"} className="xs" />
      </button>
      {expanded && <div className="ax-raw">
        <div className="md hm-c"><MissionReply item={last} text={answer} expanded /></div>
        {last?.thread_id && message && <Link className="hm-to" href={"/c/" + last.thread_id + "?reply=" + encodeURIComponent(message)}>{t`定位原回复`}</Link>}
      </div>}
    </div>
  );
}
