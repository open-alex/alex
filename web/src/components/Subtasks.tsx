import { t } from "@lingui/core/macro";
import { ArrowUpRight, ChevronDown, GitBranch } from "lucide-react";
import { Link } from "wouter";
import { useQuery } from "@tanstack/react-query";
import { api, type MessageInfo, type MissionDetail, type TaskInfo, type TaskSession } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { harnessDisplayName } from "@/components/models/modelUtils";
import { stateName } from "@/lib/workStatus";
import "./subtasks.css";

export type TaskRun = { task: TaskInfo; session: TaskSession };
export function taskRuns(data: MissionDetail | undefined, thread?: string) {
  const runs = new Map<string, TaskRun>();
  for (const task of data?.tasks ?? []) {
    const session = data?.task_sessions?.[task.ID];
    const message = session?.reply_id || session?.source_id;
    if (session && message && session.thread_id === thread && session.session_id && task.MissionID === data?.mission.ID)
      runs.set(message, { task, session });
  }
  return runs;
}

export function runFor(runs: Map<string, TaskRun>, message?: MessageInfo) {
  if (!message || message.Recalled) return;
  const run = runs.get(message.ID);
  if (run && (message.SessionID === run.session.session_id || (!message.SessionID && message.ID === run.session.source_id)))
    return run;
}

// Only translate a verified work receipt when every field can be accounted
// for. Unknown output, extra fields and search matches keep the original text.
export function taskReport({ task, session }: TaskRun, message: MessageInfo) {
  if (message.ID !== session.reply_id || message.SenderType !== "assistant" ||
      message.Truncated || message.Unfinished || !task.ReportSummary) return;
  try {
    const value = JSON.parse(message.Content);
    if (!value || !["passed", "failed"].includes(value.action) ||
        typeof value.summary !== "string" || typeof value.evidence !== "string" ||
        Object.keys(value).length !== 3 || (value.action === "passed" ? "done" : "failed") !== task.Status ||
        (value.summary + "\n" + value.evidence).trim() !== task.ReportSummary) return;
    return { summary: value.summary as string, evidence: value.evidence as string };
  } catch {
    return;
  }
}

function State({ status }: { status: string }) {
  const tone = status === "done" ? "success" : status === "failed" ? "danger" : status === "blocked" ? "warning" : "neutral";
  return <Badge size="md" tone={tone} dot>{stateName(status)}</Badge>;
}

export function SessionDetails({ run: { task, session }, inline = false }: { run: TaskRun; inline?: boolean }) {
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, staleTime: 60_000 });
  const device = nodes.data?.find(n => n.ID === session.node_id)?.Name || session.node_id;
  return <details className="ax-run" data-task-session={task.ID} data-inline={inline || undefined}>
    <summary>
      {inline && <><GitBranch size={14} aria-hidden /><strong dir="auto">{task.Title}</strong><State status={task.Status} /></>}
      <span>{t`子会话详情`}</span><ChevronDown size={14} aria-hidden />
    </summary>
    <dl>
      {session.harness && <><dt>{t`执行器`}</dt><dd>{harnessDisplayName(session.harness)}</dd></>}
      {session.node_id && <><dt>{t`设备`}</dt><dd title={session.node_id}>{device}</dd></>}
      {session.model && <><dt>{t`模型`}</dt><dd>{session.model}</dd></>}
      <dt>{t`会话编号`}</dt><dd><code>{session.session_id}</code></dd>
    </dl>
  </details>;
}

export function Subtasks({ data, onFollow }: { data: MissionDetail; onFollow?: () => void }) {
  return <ul className="ax-subtasks" aria-label={t`子任务`}>
    {data.tasks?.map(task => {
      const session = data.task_sessions?.[task.ID];
      // An old report or transcript file is not a verified conversation.
      const message = session?.reply_id || session?.source_id;
      return <li key={task.ID} data-subtask={task.ID}>
        <div className="ax-subtask-name"><strong dir="auto">{task.Title}</strong><State status={task.Status} /></div>
        {task.ReportSummary && <p dir="auto">{task.ReportSummary}</p>}
        {session?.session_id && session.thread_id && message && task.MissionID === data.mission.ID &&
          <div className="ax-run-links">
            <SessionDetails run={{ task, session }} />
            <Link href={`/c/${encodeURIComponent(session.thread_id)}?reply=${encodeURIComponent(message)}`} onClick={onFollow}>
              {session.reply_id ? t`查看原回复` : t`查看原问题`}<ArrowUpRight size={14} aria-hidden />
            </Link>
          </div>}
      </li>;
    })}
  </ul>;
}
