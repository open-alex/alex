import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ArrowUpRight, Bot, ChevronDown, CircleStop, GitBranch, Monitor, Workflow } from "lucide-react";
import { lazy, Suspense, useRef, useState, type ReactNode } from "react";
import { Link } from "wouter";
import { harnessDisplayName } from "@/components/models/modelUtils";
import { api, type WorkFlow } from "@/api/client";
import { Dialog } from "@/components/affect/dialog-clean";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { useAlex } from "@/api/meet";
import { AlexFace } from "@/components/AlexFace";
import type { TreeAgent, TreeAgentStatus } from "@/components/affect/agent-tree";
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

const AgentTree = lazy(() => import("@/components/affect/agent-tree").then(m => ({ default: m.AgentTree })));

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

const pendingPart = (state: string) => ["planned", "waiting", "running", "reading", "offered"].includes(state);

// Open live work at the tail. If the work ended without a reply, the
// verified assignment is the one message that still identifies this run.
function branchAnchor(part: WorkFlow["parts"][number]) {
  return part.reply_id || (pendingPart(part.state) ? undefined : part.source_id);
}

function Diagram({ flow, thread, close, inline = false }: {
  flow: WorkFlow; thread: string; close?: () => void; inline?: boolean;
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
    const action = root ? t`回到主对话` : !meet ? t`查看子会话` : reply ? t`查看回复` : t`查看对话`;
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
    if (!inline && root && current && flow.source_id) {
      foot = <Link className="wf-meta" data-flow-source href={url(flow.root, flow.source_id)} onClick={close}>
        {t`查看原问题`} <ArrowUpRight size={13} />
      </Link>;
    } else if (target) {
      foot = <span aria-hidden="true" className="wf-meta">
        {current && <span className="wf-current">{t`当前对话`}</span>}
        {action} <ArrowUpRight size={13} />
      </span>;
    } else if (current && !inline) {
      foot = <span className="wf-meta">{t`当前对话`}</span>;
    }
    return { status: agentStatus(state), statusLabel: statusText(state), frame, foot };
  }

  // A long excerpt can end mid-sentence. Prefer a complete opening sentence
  // when the full request is one click away.
  const source = flow.detail || flow.title || t`主问题`;
  const lead = flow.source_id && source.length > 54 && source.match(/^.{12,48}?[。！？]|^.{22,90}?[.!?](?=\s)/u);
  const assigned = !meet && ["running", "merging", "done", "partial"].includes(flow.state);
  const root: TreeAgent = {
    id: flow.id, name: alex.name, task: inline ? "" : lead ? lead[0] : source,
    avatar: <AlexFace {...alex} tile size={25} />,
    ...card(flow.state, flow.root),
    ...(assigned && { status: "done" as const, statusLabel: t`已分工` }),
    children: parts.map((part, i) => {
      const question = pendingPart(part.state) && part.detail !== part.title ? part.detail : undefined;
      return {
        id: flow.id + "-" + i,
        name: part.title || (meet ? t`设备` : t`分支 ${i + 1}`),
        task: part.why || part.preview || question || "",
        avatar: meet ? <Monitor size={16} /> : <Bot size={17} />,
        ...card(part.state, part.thread_id, meet ? part.reply_id : branchAnchor(part), i),
      };
    }),
  };

  return (
    <div className="wf-map" data-layout="tree">
      <AgentTree root={root} embedded={inline} title={label} foldLabel={t`收起分支`} expandLabel={t`展开分支`}
        result={<Summary flow={flow} thread={thread} close={close} inline={inline} />} />
    </div>
  );
}

function Summary({ flow, thread, close, inline }: { flow: WorkFlow; thread: string; close?: () => void; inline: boolean }) {
  const alex = useAlex();
  const state = ["planned", "waiting", "running", "reading", "asking", "talking"].includes(flow.state)
    ? "waiting" : flow.state;
  const action = flow.reply_id ? t`查看汇总回复` : thread !== flow.root ? t`回到主对话` : "";
  const meet = flow.kind === "meet";
  const content = flow.why || (!inline && flow.preview);
  const live = state === "merging" || state === "writing";
  const tone = state === "done" ? "success" : live ? "info" :
    ["failed", "stuck"].includes(state) ? "danger" : ["partial", "draft"].includes(state) ? "warning" : "neutral";
  const data = { className: "wf-summary", "data-flow-summary": true, "data-state": state };
  const body = <>
    <span className="wf-result-title">
      <AlexFace {...alex} tile size={24} />
      <span className="wf-result-name">{alex.name} · {meet ? t`个人画像` : t`汇总`}</span>
      <Badge size="md" tone={tone} live={live}>{statusText(state)}</Badge>
    </span>
    {content && <span className="wf-conclusion" dir="auto">{content}</span>}
    {action && <span className="wf-result-open">{action} <ArrowUpRight size={14} /></span>}
  </>;
  return action
    ? <Link {...data} href={url(flow.root, flow.reply_id)} onClick={close}>{body}</Link>
    : <div {...data}>{body}</div>;
}

/** Only the Hub's verified parent-child relation can provide a return target.
 * A conversation copied from another conversation is not itself a parallel job. */
export function branchOf(flows: WorkFlow[] | undefined, thread?: string) {
  if (!thread) return;
  for (const flow of flows ?? []) {
    if (flow.kind !== "parallel" || !flow.source_id || flow.root === thread) continue;
    const part = flow.parts?.find(p => p.thread_id === thread);
    if (part) return { flow, part };
  }
}

export function FlowOrigin({ branch, session, node }: {
  branch: NonNullable<ReturnType<typeof branchOf>>;
  session?: { ID: string; Harness?: string; Model?: string };
  node?: string;
}) {
  const { flow, part } = branch;
  const [expanded, setExpanded] = useState(false);
  const others = flow.parts.filter(p => p.thread_id && p.thread_id !== part.thread_id);
  return <div className="wf-context" data-flow-origin={flow.id}>
    <nav className="wf-origin" aria-label={t`子会话`}>
      <button type="button" className="wf-origin-name" aria-expanded={expanded}
        aria-label={t`子会话详情`} title={t`子会话详情`} onClick={() => setExpanded(!expanded)}>
        <GitBranch size={15} aria-hidden />
        <span className="wf-origin-title" dir="auto">{part.title}</span>
        <span className="wf-details-label">{t`子会话详情`}</span>
        <ChevronDown size={14} aria-hidden />
      </button>
      <span className="wf-origin-state">{statusText(part.state)}</span>
      <Link data-flow-source href={url(flow.root, flow.source_id)}>{t`查看原问题`}</Link>
      {flow.reply_id && <Link data-return-summary href={url(flow.root, flow.reply_id)}>
        {t`回到汇总`} <ArrowUpRight size={13} aria-hidden />
      </Link>}
    </nav>
    {expanded && <div className="wf-session" data-flow-session="">
      <dl>
        <dt>{t`状态`}</dt><dd>{statusText(part.state)}</dd>
        {session?.Harness && <><dt>{t`执行器`}</dt><dd>{harnessDisplayName(session.Harness)}</dd></>}
        {node && <><dt>{t`设备`}</dt><dd>{node}</dd></>}
        {session?.Model && <><dt>{t`模型`}</dt><dd>{session.Model}</dd></>}
        {session && <><dt>{t`会话编号`}</dt><dd><code>{session.ID}</code></dd></>}
      </dl>
      {others.length > 0 && <div className="wf-siblings">
        <span>{t`其他子会话`}</span>
        {others.map(p => <Link key={p.thread_id} href={url(p.thread_id!, branchAnchor(p))}>
          {p.title} <ArrowUpRight size={13} aria-hidden />
        </Link>)}
      </div>}
    </div>}
  </div>;
}

/** Nothing left for the owner to do or wait for: a finished, stopped or replaced job. */
export const flowCalm = (flow: WorkFlow) => ["done", "stopped", "superseded"].includes(flow.state);
/** From this many branches on, the picture is wider than the conversation. A list says the same in less room. */
export const LISTED = 3;

/** One line per branch, each leading to its own conversation. The picture of the same job is one click away. */
function Branches({ flow, onGraph }: { flow: WorkFlow; onGraph?: () => void }) {
  const parts = flow.parts ?? [];
  return <div className="wf-listed" data-flow-list>
    <ul className="wf-list" aria-label={t`并行分支`}>
      {parts.map((part, i) => {
        const target = part.thread_id ? url(part.thread_id, branchAnchor(part)) : undefined;
        const question = pendingPart(part.state) && part.detail !== part.title ? part.detail : undefined;
        const line = part.why || part.preview || question || "";
        const data = {
          className: "wf-row", "data-flow-part": i + 1, "data-state": part.state, "data-tone": agentStatus(part.state),
        };
        const face = <>
          <span className="wf-mark" aria-hidden="true" />
          <span className="wf-row-text">
            <span className="wf-row-title" dir="auto">{part.title || t`分支 ${i + 1}`}</span>
            {line && <span className="wf-row-line" dir="auto">{line}</span>}
          </span>
          <span className="wf-row-state">{statusText(part.state)}</span>
          {target && <ArrowUpRight size={14} aria-hidden="true" />}
        </>;
        return <li key={flow.id + "-" + i}>{target
          ? <Link {...data} href={target} title={t`查看子会话`}>{face}<span className="sr-only">{t`查看子会话`}</span></Link>
          : <div {...data}>{face}</div>}</li>;
      })}
    </ul>
    {onGraph && <button type="button" className="wf-graph" onClick={onGraph}><GitBranch size={14} aria-hidden="true" />{t`查看流程图`}</button>}
  </div>;
}

/** Show the latest work in place. A job with nothing left to do folds into one line, and so do older turns, until
 * opened. Three branches or more are listed, the picture is in the detail. The rich answer stays in its normal row. */
export function InlineFlow({ flow, open, onOpen, onGraph }: { flow: WorkFlow; open: boolean; onOpen: (open: boolean) => void; onGraph?: () => void }) {
  const parts = flow.parts ?? [];
  const count = parts.filter(p => p.state === "done").length;
  return <section className="companion-vrow wf-dialog wf-inline" data-inline-flow={flow.id}
    data-state={flow.state} data-line={"flow-" + flow.id}>
    <button type="button" className="wf-switch" aria-expanded={open} onClick={() => onOpen(!open)}>
      <Workflow size={15} aria-hidden />
      <span>{t`分工与汇总`}</span>
      <span className="wf-inline-state">{count}/{parts.length} · {statusText(flow.state)}</span>
      <ChevronDown size={14} aria-hidden />
    </button>
    {open && (parts.length >= LISTED ? <Branches flow={flow} onGraph={onGraph} /> : <Suspense fallback={<div className="wf-map" aria-busy="true" />}>
      <Diagram flow={flow} thread={flow.root} inline />
    </Suspense>)}
  </section>;
}

export function FlowDialog({ thread, flows, open, onOpenChange, anchor, pick }: {
  anchor?: string;
  thread: string;
  flows: WorkFlow[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** The job whose picture was asked for from its own line in the conversation. */
  pick?: string;
}) {
  const qc = useQueryClient();
  const [own, setChosen] = useState<string>();
  const chosen = own ?? pick;
  const anchored = anchor ? flows.find(f => f.root === thread
    ? f.source_id === anchor || f.reply_id === anchor
    : f.parts?.some(p => p.thread_id === thread && (p.source_id === anchor || p.reply_id === anchor))) : undefined;
  const selected = flows.find(f => f.id === chosen);
  const flow = selected ?? anchored ?? flows[0];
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
  const canStop = (!anchor || !!selected || !!anchored) && flow.kind === "parallel" && thread === flow.root && flow.state !== "stopping" && flowActive(flow);
  const mine = stop.variables?.id === flow.id;
  const change = (next: boolean) => {
    if (!next) setChosen(undefined);
    onOpenChange(next);
  };
  const close = () => change(false);
  const tone = flow.state === "done" ? "success" : flowActive(flow) ? "info" : ["failed", "partial", "stuck"].includes(flow.state) ? "warning" : "neutral";
  const title = <span className="wf-title">
    <Workflow size={17} strokeWidth={1.9} aria-hidden="true" />
    {t`流程图`}
    <span className="wf-count" aria-hidden="true">
      <Badge size="md" tone={tone} live={flowActive(flow)}>{done}/{total}</Badge>
    </span>
  </span>;
  const width = total < 3 ? 660 : total === 3 ? 900 : 1140;
  return (
    <Dialog open={open} onOpenChange={change} title={title} closeLabel={t`关闭`} initialFocus={focus}
      className="wf-dialog" width={width}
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
          <Diagram key={flow.id} flow={flow} thread={thread} close={close} />
        </Suspense>
        {mine && stop.error && <p role="alert" className="wf-error">{stop.error.message}</p>}
      </div>
    </Dialog>
  );
}
