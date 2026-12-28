import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ArrowUpRight, Bot, CircleStop, Columns2, GitMerge, Monitor, Network, Workflow } from "lucide-react";
import { lazy, Suspense, useRef, useState, type ReactNode } from "react";
import { Link } from "wouter";
import { api, type WorkFlow } from "@/api/client";
import { Dialog } from "@/components/affect/dialog-clean";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { useAlex } from "@/api/meet";
import { AlexFace } from "@/components/AlexFace";
import type { TreeAgent, TreeAgentStatus } from "@/components/affect/agent-tree";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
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

type Layout = "tree" | "fleet";

const AgentTree = lazy(() => import("@/components/affect/agent-tree").then(m => ({ default: m.AgentTree })));
const AgentFleet = lazy(() => import("@/components/affect/agent-fleet").then(m => ({ default: m.AgentFleet })));

function agentStatus(state: string): TreeAgentStatus {
  switch (state) {
    case "done": return "done";
    case "running": case "reading": case "writing": case "merging": case "stopping": return "running";
    case "failed": case "stuck": case "old": case "late": case "away": return "failed";
    case "stopped": case "superseded": case "skipped": return "stopped";
    case "waiting": case "planned": return "queued";
    default: return "waiting";
  }
}

const url = (id: string, message?: string) =>
  "/c/" + encodeURIComponent(id) + (message ? "?reply=" + encodeURIComponent(message) : "");

function Diagram({ flow, thread, layout, close }: {
  flow: WorkFlow; thread: string; layout: Layout; close: () => void;
}) {
  const alex = useAlex();
  const meet = flow.kind === "meet";
  const label = meet ? t`参与设备` : t`并行分支`;
  const parts = flow.parts ?? [];

  // Use stable branch positions until dispatch assigns each conversation its id.
  function card(state: string, id?: string, reply?: string, index?: number) {
    const root = index === undefined;
    const current = id === thread;
    const target = id && (!current || reply) ? url(id, reply) : undefined;
    const action = root ? t`回到主对话` : reply ? t`查看回复` : t`查看对话`;
    const data = {
      className: "wf-face",
      "data-state": state,
      "data-flow-root": root || undefined,
      "data-flow-part": index === undefined ? undefined : index + 1,
      "aria-current": current ? "page" as const : undefined,
    };
    const frame = (face: ReactNode) => target
      ? <Link {...data} href={target} title={action} onClick={close}>{face}<span className="sr-only">{action}</span></Link>
      : <div {...data}>{face}</div>;
    let foot: ReactNode = null;
    if (root && current && flow.source_id) {
      foot = <Link className="wf-meta" data-flow-source href={url(flow.root, flow.source_id)} onClick={close}>
        {t`查看原问题`} <ArrowUpRight size={13} />
      </Link>;
    } else if (target) {
      foot = <span aria-hidden="true" className="wf-meta">
        {current && <span className="wf-current">{t`当前对话`}</span>}
        {action} <ArrowUpRight size={13} />
      </span>;
    } else if (current) {
      foot = <span className="wf-meta">{t`当前对话`}</span>;
    }
    return { status: agentStatus(state), statusLabel: statusText(state), frame, foot };
  }

  // A long excerpt can end mid-sentence. Prefer a complete opening sentence
  // when the full request is one click away.
  const source = flow.detail || flow.title || t`主问题`;
  const lead = flow.source_id && source.length > 54 && source.match(/^.{12,48}?[。！？]|^.{22,90}?[.!?](?=\s)/u);
  const root: TreeAgent = {
    id: flow.id, name: alex.name, task: lead ? lead[0] : source,
    avatar: <AlexFace {...alex} tile size={25} />,
    ...card(flow.state, flow.root),
    children: parts.map((part, i) => {
      const pending = ["planned", "waiting", "running", "reading", "offered"].includes(part.state);
      const question = pending && part.detail !== part.title ? part.detail : undefined;
      return {
        id: flow.id + "-" + i,
        name: part.title || (meet ? t`设备` : t`分支 ${i + 1}`),
        task: part.why || part.preview || question || "",
        avatar: meet ? <Monitor size={16} /> : <Bot size={17} />,
        ...card(part.state, part.thread_id, part.reply_id, i),
      };
    }),
  };

  return (
    <div className="wf-map" data-layout={layout}>
      {layout === "tree"
        ? <AgentTree root={root} title={label} foldLabel={t`收起分支`} expandLabel={t`展开分支`} />
        : <AgentFleet agents={[root]} open={root.id} title={label} />}
    </div>
  );
}

function Summary({ flow, thread, close }: { flow: WorkFlow; thread: string; close: () => void }) {
  const state = ["planned", "waiting", "running", "reading", "asking", "talking"].includes(flow.state)
    ? "waiting" : flow.state;
  const content = flow.why || flow.preview;
  const action = flow.reply_id ? t`查看汇总回复` : thread !== flow.root ? t`回到主对话` : "";
  const data = { className: "wf-summary", "data-flow-summary": true, "data-state": state };
  const body = <>
    <span className="wf-result-title">
      <GitMerge size={16} aria-hidden="true" />
      {flow.kind === "meet" ? t`个人画像` : t`汇总`}
      {(state !== "done" || !content) && <span className="wf-status">{statusText(state)}</span>}
      {action && <span className="wf-result-open">{action} <ArrowUpRight size={14} /></span>}
    </span>
    {content && <span className="wf-conclusion" dir="auto">{content}</span>}
  </>;
  return action
    ? <Link {...data} href={url(flow.root, flow.reply_id)} onClick={close}>{body}</Link>
    : <div {...data}>{body}</div>;
}

export function FlowDialog({ thread, flows, open, onOpenChange }: {
  thread: string;
  flows: WorkFlow[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const qc = useQueryClient();
  const [layout, setLayout] = useState<Layout>("tree");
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
    <Workflow size={17} strokeWidth={1.9} aria-hidden="true" />
    {t`流程图`}
    <span className="wf-count" aria-hidden="true">
      <Badge size="md" tone={tone} live={flowActive(flow)}>{done}/{total}</Badge>
    </span>
  </span>;
  const controls = <SegmentedControl<Layout> size="md" variant="tray" value={layout} onChange={setLayout}
    aria-label={t`流程图布局`} options={[
      { value: "tree", label: t`树状`, icon: <Network size={15} /> },
      { value: "fleet", label: t`并排`, icon: <Columns2 size={15} /> },
    ]} />;
  const width = layout === "fleet" || total < 3 ? 696 : total === 3 ? 900 : 1140;
  return (
    <Dialog open={open} onOpenChange={onOpenChange} title={title} closeLabel={t`关闭`} initialFocus={focus}
      className="wf-dialog" width={width} headerActions={controls}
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
        <Suspense fallback={<div className="wf-map" aria-busy="true" />}>
          <Diagram key={flow.id} flow={flow} thread={thread} layout={layout} close={close} />
        </Suspense>
        <Summary flow={flow} thread={thread} close={close} />
        {mine && stop.error && <p role="alert" className="wf-error">{stop.error.message}</p>}
      </div>
    </Dialog>
  );
}
