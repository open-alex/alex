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

function prose(node: Paragraph) {
  const line = inlineWords(node.children)?.replace(/\s+/g, " ").trim();
  if (!line || /^[[{`~<>|$]/.test(line) || /(?:^|\s)\w+=\S|[\\/][^\s/]+[\\/]|\b(?:mis|thr|ses|cmd|msg)_\w+|[!-~]{48}/.test(line)) return "";
  if (line.includes("|") || line.includes("](") || line.includes("`")) return "";
  return line;
}

function shorten(text: string, limit: number) {
  const chars = Array.from(text);
  return chars.length > limit ? chars.slice(0, limit).join("") + "…" : text;
}

// Quote a paragraph and its immediately following points, or a standalone
// list. Don't join unrelated sections or turn these words into check results.
function excerpt(text: string) {
  let lead = "";
  const points: string[] = [];
  for (const node of fromMarkdown(text.slice(0, 2400)).children) {
    if (node.type === "list") {
      let space = 140 - Array.from(lead).length;
      for (const item of node.children) {
        const first = item.children[0];
        if (first?.type !== "paragraph") continue;
        const line = prose(first);
        if (!line) continue;
        if (points.length === 3 || space < 16) break;
        points.push(shorten(line, Math.min(space, 70)));
        space -= Array.from(line).length;
      }
      if (points.length) break;
    }
    if (lead) break;
    if (node.type === "paragraph") lead = shorten(prose(node), 100);
  }
  return { lead, points };
}

export function TaskOutcome({ data, onFollow }: { data: MissionDetail; onFollow?: () => void }) {
  const [expanded, setExpanded] = useState(false);
  const { latest_result: answer, delivery, mission, workspace } = data;
  const last = data.mailbox?.at(-1);
  const criteria = data.revisions?.find(r => r.RevisionNo === mission.CurrentRevisionNo)?.Milestones ?? [];
  const rest = criteria.filter((_, i) => !workspace.checked?.includes(i));
  const left = rest.length;
  const instruction = last?.instruction ?? "";
  const promptText = useMemo(() => excerpt(instruction), [instruction]);
  const request = shorten(promptText.lead || promptText.points[0] || "", 40);
  const result = last?.advance?.phase === "review" && last.advance.state === "ready" && last.result === answer
    ? last.advance.summary || answer : answer;
  const quote = useMemo(() => excerpt(result), [result]);
  // An executor echoing the prompt has not supplied a conclusion.
  const lead = quote.lead !== promptText.lead ? quote.lead : "";
  const points = quote.points.filter(line => !promptText.points.includes(line));
  const first = rest[0];
  const prompt = left === 1 && first ? t`还需核对「${first}」` : left ? t`还有 ${left} 项待核对` : t`验收条件已全部勾选`;
  const check = delivery?.steps
    ? t`独立检查通过 ${delivery.passed} / ${delivery.steps} 项` : t`没有独立检查记录`;
  const message = last?.reply_message_id;
  return (
    <div data-task-outcome className="ax-outcome">
      <div className="ax-outcome-heading">
        <Icon name="read" className="xs" />{t`本次结果`}
        {last?.thread_id && message && (
          <Link className="hm-to ax-source" onClick={onFollow}
            href={`/c/${encodeURIComponent(last.thread_id)}?reply=${encodeURIComponent(message)}`}>
            {t`查看原回复`}<Icon name="arrowR" className="xs" />
          </Link>
        )}
      </div>
      {!expanded && <>
        {(lead || !points.length) && <p className="ax-quote">{lead || (request ? t`已回复「${request}」` : t`已收到回复，具体内容可展开查看。`)}</p>}
        {!!points.length && <ul className="ax-points">{points.map((line, i) => <li key={i}>{line}</li>)}</ul>}
      </>}
      <div className="ax-proof">{check}</div>
      {mission.Status === "active" && !!criteria.length && !delivery?.unfinished && <p className="ax-next">{prompt}</p>}
      <button type="button" className="ax-show-result" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
        {expanded ? t`收起回复` : t`展开回复`}<Icon name={expanded ? "up" : "down"} className="xs" />
      </button>
      {expanded && <div className="ax-raw">
        <div className="md hm-c"><MissionReply item={last} text={answer} expanded /></div>
      </div>}
    </div>
  );
}
