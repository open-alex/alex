import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ArrowUpRight, CircleCheck, CircleDashed, CircleStop, Clock3, GitMerge, GitPullRequestArrow, LoaderCircle, MessageCircle, TriangleAlert } from "lucide-react";
import { useRef, useState, type CSSProperties, type ReactNode } from "react";
import { Link } from "wouter";
import { api, type WorkFlow } from "@/api/client";
import { Dialog } from "@/components/affect/dialog-clean";
import { formatDayTime } from "@/components/models/modelUtils";
import "./flow-dialog.css";

export function flowActive(flow: WorkFlow) {
  return ["planned", "waiting", "running", "merging", "reading", "writing", "talking", "asking"].includes(flow.state);
}

function FlowState({ state }: { state: string }) {
  const labels: Record<string, string> = {
    planned: t`准备中`, waiting: t`等待中`, running: t`进行中`, merging: t`汇总中`,
    done: t`已完成`, partial: t`部分完成`, failed: t`失败`, stopping: t`正在停止…`, stopped: t`已停止`,
    superseded: t`已由新安排接替`, reading: t`读取中`, writing: t`撰写中`,
    draft: t`草稿待确认`, skipped: t`已跳过`, asking: t`等待确认`, stuck: t`需要处理`,
    talking: t`交谈中`, away: t`离线`, old: t`版本过旧`, late: t`已超时`, offered: t`等待回应`,
  };
  const active = ["running", "merging", "reading", "writing", "talking"].includes(state);
  const Icon = active ? LoaderCircle : state === "done" ? CircleCheck
    : ["failed", "stuck", "partial", "old", "late"].includes(state) ? TriangleAlert
    : state === "stopped" ? CircleStop : ["planned", "waiting", "asking"].includes(state) ? Clock3 : CircleDashed;
  return (
    <span className="wf-state" data-state={state}>
      <Icon size={14} aria-hidden="true" className={active ? "wf-spin" : undefined} />
      {labels[state] ?? t`状态未知`}
    </span>
  );
}

function target(thread: string, reply?: string) {
  return "/c/" + encodeURIComponent(thread) + (reply ? "?reply=" + encodeURIComponent(reply) : "");
}

function Diagram({ flow, thread, close }: { flow: WorkFlow; thread: string; close: () => void }) {
  const parts = flow.parts ?? [];
  const meet = flow.kind === "meet";
  const direct = flow.root === thread;
  const current = <span className="wf-here">{t`当前对话`}</span>;
  const node = (kind: "root" | "part" | "summary", body: ReactNode, id?: string, reply?: string, index?: number) => {
    const part = index === undefined ? undefined : parts[index];
    const attrs = {
      className: "wf-card",
      "data-state": part?.state ?? flow.state,
      "data-flow-root": kind === "root" || undefined,
      "data-flow-summary": kind === "summary" || undefined,
      "data-flow-part": index === undefined ? undefined : index + 1,
      "aria-current": id === thread && kind !== "summary" ? "page" as const : undefined,
    };
    if (!id || (kind !== "part" && id === thread && !reply)) return <div {...attrs}>{body}</div>;
    return (
      <Link {...attrs} href={target(id, reply)} onClick={close}>
        {body}
        <span className="wf-jump">
          {kind === "root" ? t`回到主对话` : kind === "summary" ? (reply ? t`查看汇总回复` : t`回到主对话`) : reply ? t`查看回复` : t`查看对话`}
          <ArrowUpRight size={13} aria-hidden="true" />
        </span>
      </Link>
    );
  };
  return (
    <div className="wf-diagram" data-many={parts.length > 4 || undefined}>
      {node("root", <>
        <span className="wf-label"><MessageCircle size={15} aria-hidden="true" />{meet ? t`主对话` : t`主问题`}{direct && current}</span>
        <strong>{flow.title}</strong>
      </>, flow.root)}
      <ol className="wf-parts" aria-label={meet ? t`参与设备` : t`并行分支`} style={{ "--branches": Math.max(1, parts.length) } as CSSProperties}>
        {parts.map((part, i) => (
          <li key={part.thread_id || i}>
            {node("part", <>
              <span className="wf-label"><span className="wf-number">{i + 1}</span><FlowState state={part.state} /></span>
              <strong>{part.title}</strong>
              {part.thread_id === thread && current}
              {part.why && <span className="wf-why">{part.why}</span>}
            </>, part.thread_id, part.reply_id, i)}
          </li>
        ))}
      </ol>
      {node("summary", <>
        <span className="wf-label"><GitMerge size={15} aria-hidden="true" />{t`汇总`}<FlowState state={flow.state} /></span>
        {flow.why && <span className="wf-why">{flow.why}</span>}
      </>, flow.root, flow.reply_id)}
    </div>
  );
}

const stamp = (flow: WorkFlow) => flow.at && Number.isFinite(Date.parse(flow.at)) ? formatDayTime(flow.at, Date.now()) : "";

export function FlowDialog({ thread, flows, open, onOpenChange }: {
  thread: string;
  flows: WorkFlow[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const qc = useQueryClient();
  const [chosen, setChosen] = useState<string>();
  const flow = flows.find((f) => f.id === chosen) ?? flows[0];
  const focus = useRef<HTMLDivElement>(null);
  const stop = useMutation({
    mutationFn: (job: WorkFlow) => api.interruptFlow(job.root, job.id),
    onSettled: async (_data, _error, job) => {
      const queryKey = ["thread", job.root];
      await qc.cancelQueries({ queryKey });
      await qc.invalidateQueries({ queryKey });
      void qc.invalidateQueries({ queryKey: ["threads"] });
      void qc.invalidateQueries({ queryKey: ["progress"] });
    },
  });
  if (!flow) return null;
  const parts = flow.parts ?? [];
  const total = parts.length;
  const done = parts.filter((part) => part.state === "done").length;
  const canStop = flow.kind === "parallel" && thread === flow.root && flowActive(flow);
  const mine = stop.variables?.id === flow.id;
  const close = () => onOpenChange(false);
  return (
    <Dialog open={open} onOpenChange={onOpenChange} title={t`流程图`} closeLabel={t`关闭`} initialFocus={focus}
      className="wf-dialog" width={total > 3 ? 880 : 740}
      footer={canStop && (
        <button type="button" className="wf-stop" disabled={stop.isPending} onClick={() => stop.mutate(flow)}>
          <CircleStop size={15} aria-hidden="true" />{stop.isPending && mine ? t`正在停止…` : t`停止分工`}
        </button>
      )}>
      <div className="wf-wrap" data-work-flow={flow.id} data-state={flow.state}>
        <div ref={focus} tabIndex={-1} className="wf-toolbar">
          <span className="wf-count" role="status">
            <GitPullRequestArrow size={16} aria-hidden="true" />
            {flow.kind === "meet" ? t`设备读取` : t`并行分工`}
            <span>{t`已完成 ${done}/${total}`}</span>
          </span>
          {flows.length > 1 ? (
            <select aria-label={t`分工记录`} value={flow.id} onChange={(event) => setChosen(event.target.value)}>
              {flows.map((item, i) => <option key={item.id} value={item.id}>{[stamp(item) || "#" + (flows.length - i), item.title].join(" · ")}</option>)}
            </select>
          ) : stamp(flow) && <time dateTime={flow.at}>{stamp(flow)}</time>}
        </div>
        <Diagram flow={flow} thread={thread} close={close} />
        {mine && stop.error && <p role="alert" className="wf-error">{stop.error.message}</p>}
      </div>
    </Dialog>
  );
}
