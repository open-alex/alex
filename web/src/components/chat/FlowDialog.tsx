import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ArrowUpRight, Check, ChevronRight, CircleStop, GitFork, GitMerge, MessageCircle, TriangleAlert } from "lucide-react";
import { useRef, useState, type ReactNode } from "react";
import { Link } from "wouter";
import { api, type WorkFlow } from "@/api/client";
import { Dialog } from "@/components/affect/dialog-clean";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { AgentMark, FlowActivity } from "./FlowActivity";
import { locale } from "@/i18n";
import "./flow-dialog.css";

export function flowActive(flow: WorkFlow) {
  return ["planned", "waiting", "running", "merging", "stopping", "reading", "writing"].includes(flow.state);
}

function statusText(state: string) {
  const labels: Record<string, string> = {
    planned: t`准备中`, waiting: t`等待中`, running: t`进行中`, merging: t`汇总中`,
    done: t`已完成`, partial: t`部分完成`, failed: t`失败`, stopping: t`正在停止…`, stopped: t`已停止`,
    superseded: t`已由新安排接替`, reading: t`读取中`, writing: t`撰写中`,
    draft: t`草稿待确认`, skipped: t`未采用`, asking: t`等待确认`, stuck: t`需要处理`,
    talking: t`交谈中`, away: t`离线`, old: t`版本过旧`, late: t`已超时`, offered: t`等待回应`,
  };
  return labels[state] ?? t`状态未知`;
}

const stamp = (flow: WorkFlow) => flow.at && Number.isFinite(Date.parse(flow.at))
  ? new Date(flow.at).toLocaleString(locale, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" }) : "";

const tones = ["var(--wf-violet)", "var(--wf-teal)", "var(--wf-amber)", "var(--wf-rose)"];

function Diagram({ flow, thread, close }: { flow: WorkFlow; thread: string; close: () => void }) {
  const meet = flow.kind === "meet";
  const parts = flow.parts ?? [];
  const resultState = ["planned", "waiting", "running", "reading", "asking", "talking"].includes(flow.state)
    ? "waiting" : flow.state;

  function node(kind: "root" | "part" | "summary", state: string, id: string | undefined, reply: string | undefined,
    title: string, content: string | undefined, mark: ReactNode, index?: number) {
    const current = id === thread && kind !== "summary";
    const jump = id && (id !== thread || reply);
    const data = {
      className: "wf-row",
      "data-state": state,
      "data-flow-root": kind === "root" || undefined,
      "data-flow-summary": kind === "summary" || undefined,
      "data-flow-part": index === undefined ? undefined : index + 1,
      "aria-current": current ? "page" as const : undefined,
    };
    const name = kind === "summary" && reply ? t`查看汇总回复` : kind !== "part" ? t`回到主对话` : reply ? t`查看回复` : t`查看对话`;
    const trouble = ["failed", "stuck", "away", "late", "old"].includes(state);
    const label = statusText(state);
    const body = <>
      <span className="wf-line">
        <span className="wf-point" aria-hidden="true">{mark}</span>
        <span className="wf-name">{title}</span>
        {kind === "root" ? (
          stamp(flow) && <time dateTime={flow.at}>{stamp(flow)}</time>
        ) : state === "done" ? (
          <span className="wf-check" role="img" aria-label={label}><Check size={13} strokeWidth={2.4} /></span>
        ) : (
          <span className="wf-condition">{trouble && <TriangleAlert size={13} />}{label}</span>
        )}
        {current && kind === "part" && <span className="wf-here">{t`当前对话`}</span>}
      </span>
      {content && <span className="wf-answer" dir="auto">{content}</span>}
      {jump && <span className="wf-arrow" aria-hidden="true">{kind === "summary" ? <ArrowUpRight size={17} /> : <ChevronRight size={16} />}</span>}
    </>;
    return jump && id
      ? <Link {...data} href={"/c/" + encodeURIComponent(id) + (reply ? "?reply=" + encodeURIComponent(reply) : "")} title={name} onClick={close}>{body}<span className="sr-only">{name}</span></Link>
      : <div {...data}>{body}</div>;
  }
  const children = parts.map((part, i) => {
    const id = part.thread_id || "step-" + i;
    const color = tones[i % tones.length];
    const text = part.why || part.preview || (part.detail !== part.title ? part.detail : "");
    return { id, thread: id, state: part.state, color,
      row: node("part", part.state, part.thread_id, part.reply_id, part.title, text,
        <AgentMark id={id} color={color} busy={["running", "reading"].includes(part.state)} />, i) };
  });
  const entries = [
    { id: "original", state: "done", color: "var(--wf-accent)",
      row: node("root", flow.state, flow.root, undefined, meet ? t`主对话` : t`主问题`, flow.detail || flow.title, <MessageCircle size={16} />) },
    ...children,
    { id: "summary", state: resultState, color: resultState === "done" ? "var(--wf-teal)" : "var(--wf-accent)",
      merges: children.map((child) => child.id),
      row: node("summary", resultState, flow.root, flow.reply_id, t`汇总`, flow.why || flow.preview, <GitMerge size={16} />) },
  ];
  return <FlowActivity entries={entries} label={meet ? t`参与设备` : t`并行分支`} />;
}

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
  const canStop = flow.kind === "parallel" && thread === flow.root && flow.state !== "stopping" && flowActive(flow);
  const mine = stop.variables?.id === flow.id;
  const close = () => onOpenChange(false);
  const tone = flow.state === "done" ? "success" : flowActive(flow) ? "info" : ["failed", "partial", "stuck"].includes(flow.state) ? "warning" : "neutral";
  const title = <span className="wf-title">
    <GitFork size={17} strokeWidth={1.9} aria-hidden="true" />
    {t`流程图`}
    <span className="wf-title-kind" aria-hidden="true">{flow.kind === "meet" ? t`设备读取` : t`并行分工`}</span>
    <span className="wf-title-badge" aria-hidden="true">
      <Badge size="sm" dot live={flowActive(flow)} tone={tone}>{statusText(flow.state)} · {done}/{total}</Badge>
    </span>
  </span>;
  return (
    <Dialog open={open} onOpenChange={onOpenChange} title={title} closeLabel={t`关闭`} initialFocus={focus}
      className="wf-dialog" width={588}
      footer={canStop && <Button variant="secondary" size="sm" icon={<CircleStop size={15} />} disabled={stop.isPending} onClick={() => stop.mutate(flow)}>
          {stop.isPending && mine ? t`正在停止…` : t`停止分工`}
        </Button>}>
      <div ref={focus} tabIndex={-1} className="wf-wrap" data-work-flow={flow.id} data-state={flow.state}>
        <span className="sr-only" role="status">{statusText(flow.state)} · {t`已完成 ${done}/${total}`}</span>
        {flows.length > 1 && (
          <select aria-label={t`分工记录`} value={flow.id} onChange={(event) => setChosen(event.target.value)}>
            {flows.map((item, i) => <option key={item.id} value={item.id}>{[stamp(item) || "#" + (flows.length - i), item.title].join(" · ")}</option>)}
          </select>
        )}
        <Diagram key={flow.id} flow={flow} thread={thread} close={close} />
        {mine && stop.error && <p role="alert" className="wf-error">{stop.error.message}</p>}
      </div>
    </Dialog>
  );
}
