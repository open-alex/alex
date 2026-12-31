import { t } from "@lingui/core/macro";
import { ArrowUpRight, ChevronDown, Send } from "lucide-react";
import { useState } from "react";
import { Link } from "wouter";
import type { MessageInfo } from "@/api/client";
import { useDeskId } from "@/components/home/Desk";
import { Fold } from "@/components/look/Fold";
import { sanitizeDisplayText } from "./chatUtils";

// Old histories carry only the localized control notice. Never interpret a
// user quoting that notice (or a different kind of control) as an assignment.
export function deskNotice(m: MessageInfo) {
  if (m.SenderType !== "system" || m.SenderID !== "hub-control" || m.Recalled) return;
  if (m.ExternalMsgID && !m.ExternalMsgID.startsWith("desk:")) return;
  const raw = m.Content.replaceAll("\r\n", "\n");
  const zh = raw.startsWith("总台派来的：\n");
  if (!zh && !raw.startsWith("From the front desk:\n")) return;
  const body = raw.slice(raw.indexOf("\n") + 1);
  const marker = (zh ? /\n\n做到：/ : /\n\nDone when: /).exec(body);
  const task = sanitizeDisplayText(body.slice(0, marker?.index));
  const goal = marker && sanitizeDisplayText(body.slice(marker.index + marker[0].length));
  if (!task) return;
  return { id: m.ID, task, goal };
}

export function DeskTask({ notice, title, source, reply, words }: {
  notice: NonNullable<ReturnType<typeof deskNotice>>;
  title: string;
  source?: string;
  reply?: string;
  words: string[];
}) {
  const { task, goal } = notice;
  const matches = (text: string) => words.some(w => text.toLowerCase().includes(w.toLowerCase()));
  // Switching to the criteria must leave them just below the controls,
  // even when the handoff fills several screens.
  const [open, setOpen] = useState<"task" | "goal" | null>(() =>
    matches(task) ? "task" : goal && matches(goal) ? "goal" : null);
  const toggle = (part: "task" | "goal") => setOpen(open === part ? null : part);
  // A reference in the handover may be different from the dispatching conversation.
  const related = task.match(/(?:^|[\s(（「，：])\/c\/(thr_[0-9A-HJKMNP-TV-Z]{26})(?![\w/-])/u)?.[1];
  const origin = source || related;
  // The active desk lives on the timeline. /c/:id redirects there without its query.
  const desk = useDeskId();
  const link = (id: string, label: string, at?: string) => (
    <Link className="flex items-center gap-0.5 hover:underline" href={(desk === id && at ? "/" : "/c/" + id) + (at ? "?reply=" + encodeURIComponent(at) : "")}>
      {label}<ArrowUpRight size={13} aria-hidden />
    </Link>
  );
  return (
    <article data-system-notice="" data-desk-task="" className="hm-assignment">
      <div className="flex flex-wrap items-center gap-x-4">
        <span className="mr-auto flex items-center gap-1.5"><Send size={13} aria-hidden />{t`总台派来的`}</span>
        {origin && link(origin, t`原对话`, reply)}
        {related && related !== origin && link(related, t`相关对话`)}
      </div>
      <h3>{title}</h3>
      <div className="flex flex-wrap gap-x-5">
        <button type="button" aria-expanded={open === "task"} onClick={() => toggle("task")}>{t`交接详情`}<ChevronDown size={14} aria-hidden /></button>
        {goal && <button type="button" aria-expanded={open === "goal"} onClick={() => toggle("goal")}>{t`验收要求`}<ChevronDown size={14} aria-hidden /></button>}
      </div>
      <Fold open={open === "task"} part="task"><p>{task}</p></Fold>
      {goal && <Fold open={open === "goal"} part="goal"><p>{goal}</p></Fold>}
    </article>
  );
}
