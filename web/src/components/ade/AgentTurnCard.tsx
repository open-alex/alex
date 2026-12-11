import { useMemo, useState } from "react";
import {
  AlertTriangle,
  ArrowUpRight,
  Check,
  ChevronDown,
  FileCode2,
  FileText,
  GitBranch,
  History,
  RefreshCw,
  Square,
  Terminal,
  Wrench,
} from "lucide-react";
import type { EventDTO, NodeDTO, RunDTO } from "../../api/client";
import { formatDuration, formatTokens, formatUSD } from "../../lib/format";
import { EFFORT_LABELS, HarnessIcon, harnessDisplayName } from "./HarnessIcons";
import { MarkdownText } from "./MarkdownText";
import { isActiveRunState } from "./StatusPills";

export interface CollapsedToolItem {
  id: string;
  label: string;
  kind: "read" | "edit" | "cmd" | "other";
  status: "running" | "done" | "failed";
}

export interface ParsedRunSummary {
  tools: CollapsedToolItem[];
  toolSummary: string;
  liveToolLabel: string;
  messages: string[];
  publishedLinks: string[];
  handoffReason?: string;
  observedModel?: string;
  observedEffort?: string;
}

function classifyToolKind(summary: string): CollapsedToolItem["kind"] {
  const s = summary.toLowerCase();
  if (s.includes("read_file") || s.includes("view_file") || s.includes("grep") || s.includes("list_dir")) {
    return "read";
  }
  if (s.includes("write_file") || s.includes("edit_file") || s.includes("file_change") || s.includes("replace")) {
    return "edit";
  }
  if (s.includes("command") || s.includes("bash") || s.includes("shell")) {
    return "cmd";
  }
  return "other";
}

function cleanToolLabel(summary: string): string {
  return summary
    .replace(/\s*\[(active|in_progress|done|completed|failed)\]\s*/gi, "")
    .replace(/^command_execution:\s*/i, "")
    .replace(/^\/bin\/(?:z|ba)?sh\s+-lc\s+/, "")
    .trim();
}

export function summarizeRunEvents(run: RunDTO, events: EventDTO[]): ParsedRunSummary {
  const tools: CollapsedToolItem[] = [];
  const messages: string[] = [];
  const published = new Set<string>();
  let handoffReason: string | undefined;
  let observedModel: string | undefined;
  let observedEffort: string | undefined;

  const extractModelFromSummary = (text?: string) => {
    if (!text) return;
    if (!observedModel) {
      const m = text.match(/\(model=([^,)\s]+)/i);
      if (m && m[1] && m[1].trim()) {
        observedModel = m[1].trim();
      }
    }
    if (!observedEffort) {
      const e = text.match(/effort=([^,)\s]+)/i);
      if (e && e[1] && e[1].trim()) {
        observedEffort = e[1].trim();
      }
    }
  };

  const extractPublished = (text?: string) => {
    if (!text) return;
    const matches = text.match(/\/p\/[0-9a-f-]{8,}/gi);
    if (matches) {
      for (const m of matches) published.add(m);
    }
  };

  for (const ev of events) {
    extractPublished(ev.summary);
    extractModelFromSummary(ev.summary);
    if (ev.kind === "decision.handoff.dispatched") {
      handoffReason = ev.summary;
      continue;
    }
    if (ev.kind === "run.tool_call") {
      const raw = ev.summary || "tool";
      const isStart = /\[(active|in_progress)\]/i.test(raw);
      const isFailed = /\[failed\]/i.test(raw);
      const isDone = /\[(done|completed)\]/i.test(raw);
      const label = cleanToolLabel(raw) || raw;
      const kind = classifyToolKind(raw);

      // Pair active/in_progress + done/completed/failed into a single clean row
      if (isDone || isFailed) {
        let paired = false;
        for (let i = tools.length - 1; i >= 0; i--) {
          if (tools[i].status === "running" && tools[i].label === label) {
            tools[i] = { ...tools[i], status: isFailed ? "failed" : "done" };
            paired = true;
            break;
          }
        }
        if (!paired) {
          tools.push({ id: ev.id, label, kind, status: isFailed ? "failed" : "done" });
        }
      } else {
        tools.push({
          id: ev.id,
          label,
          kind,
          status: isStart ? "running" : "done",
        });
      }
      continue;
    }
    if (ev.kind === "run.message" && ev.summary?.trim()) {
      const msg = ev.summary.trim();
      const prev = messages[messages.length - 1];
      if (!prev) {
        messages.push(msg);
      } else if (msg === prev || prev.startsWith(msg)) {
        // ignore duplicate or shorter prefix
      } else if (msg.startsWith(prev)) {
        // coalesce progressive streaming snapshots into the latest complete text
        messages[messages.length - 1] = msg;
      } else {
        messages.push(msg);
      }
    }
  }

  extractPublished(run.summary);

  // If no explicit run.message was captured, fall back to run.summary (ignoring raw tool_call noise)
  if (messages.length === 0 && run.summary?.trim()) {
    const s = run.summary.trim();
    const looksLikeRawTool = /^(read_file|write_file|edit_file|run_command|update_steps|command_execution)\s*\[/i.test(s);
    if (!looksLikeRawTool && !run.error_message) {
      messages.push(s);
    }
  }

  const isRunLive = isActiveRunState(run.state);
  if (!isRunLive) {
    const fallbackStatus: CollapsedToolItem["status"] =
      run.state === "succeeded" ? "done" : "failed";
    for (let i = 0; i < tools.length; i++) {
      if (tools[i].status === "running") {
        tools[i] = { ...tools[i], status: fallbackStatus };
      }
    }
  }

  let reads = 0;
  let edits = 0;
  let cmds = 0;
  for (const t of tools) {
    if (t.kind === "read") reads++;
    else if (t.kind === "edit") edits++;
    else if (t.kind === "cmd") cmds++;
  }
  const parts: string[] = [];
  if (reads > 0) parts.push(`Read ${reads}`);
  if (edits > 0) parts.push(`Edited ${edits}`);
  if (cmds > 0) parts.push(`Ran ${cmds} cmd${cmds > 1 ? "s" : ""}`);
  if (parts.length === 0 && tools.length > 0) {
    parts.push(`${tools.length} tool step${tools.length > 1 ? "s" : ""}`);
  }
  const toolSummary = parts.join(" · ");

  const runningTool = [...tools].reverse().find((t) => t.status === "running");
  const lastTool = tools[tools.length - 1];
  const liveToolLabel = runningTool
    ? `${runningTool.label}…`
    : lastTool
      ? `${lastTool.label}`
      : "Thinking…";

  return {
    tools,
    toolSummary,
    liveToolLabel,
    messages,
    publishedLinks: Array.from(published),
    handoffReason,
    observedModel,
    observedEffort,
  };
}

/** Calm 1-line collapsible divider for superseded failed runs or automatic circuit-breaker handoffs. */
export function HandoffDivider({
  failedRuns,
  handoffReason,
  onCopyResume,
}: {
  failedRuns: RunDTO[];
  handoffReason?: string;
  onCopyResume: (cmd: string) => void;
}) {
  const [open, setOpen] = useState(false);
  if (failedRuns.length === 0 && !handoffReason) return null;

  const headline = handoffReason
    ? handoffReason
    : failedRuns.length === 1
      ? `${harnessDisplayName(failedRuns[0].harness_instance_id)} (${failedRuns[0].error_code || failedRuns[0].state}) — earlier attempt collapsed`
      : `${failedRuns.length} earlier attempts collapsed`;

  return (
    <div className="space-y-1.5">
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        className="flex w-full items-center justify-between gap-2 rounded-[10px] border border-dashed border-line bg-inset/35 px-3 py-1.5 text-left text-[12px] text-ink-3 transition-colors hover:border-line-strong hover:text-ink-2"
      >
        <span className="flex min-w-0 items-center gap-2">
          <RefreshCw className="size-3 shrink-0 text-accent" />
          <span className="truncate">{headline}</span>
        </span>
        <ChevronDown
          className={`size-3.5 shrink-0 transition-transform duration-200 ${open ? "rotate-180" : ""}`}
        />
      </button>

      {open && (
        <div className="ade-drawer-in space-y-2 rounded-[10px] border border-line bg-inset/45 p-3 text-[12px]">
          {failedRuns.map((fr) => (
            <div key={fr.id} className="space-y-1 border-b border-line/60 pb-2 last:border-b-0 last:pb-0">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="inline-flex items-center gap-1.5 font-medium text-ink">
                  <HarnessIcon id={fr.harness_instance_id} className="size-4" />
                  {harnessDisplayName(fr.harness_instance_id)}
                  {fr.model && <span className="font-mono text-[11px] text-ink-3">· {fr.model}</span>}
                  <span className="font-mono text-[11px] text-orange">
                    {fr.error_code || fr.state}
                  </span>
                </span>
                {fr.resume_command && (
                  <button
                    type="button"
                    onClick={() => onCopyResume(fr.resume_command!)}
                    className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 font-mono text-[11px] text-ink-3 hover:bg-hover hover:text-ink"
                  >
                    <Terminal className="size-3" />
                    Copy resume
                  </button>
                )}
              </div>
              {(fr.error_message || fr.summary) && (
                <p className="whitespace-pre-wrap break-words font-mono text-[11.5px] leading-relaxed text-ink-3">
                  {fr.error_message || fr.summary}
                </p>
              )}
            </div>
          ))}
        </div>
      )}
    </div>
  );
}

interface AgentTurnCardProps {
  run: RunDTO;
  events: EventDTO[];
  nodes?: NodeDTO[];
  isLatest: boolean;
  changedFiles?: string[];
  fallbackText?: string;
  resumed?: boolean;
  onCopyResume: (cmd: string) => void;
  onStopRun: (runId: string) => void;
  onOpenInspector: (tab: "session" | "files" | "memory" | "logs") => void;
}

export function AgentTurnCard({
  run,
  events,
  nodes = [],
  isLatest,
  changedFiles = [],
  fallbackText,
  resumed = false,
  onStopRun,
  onOpenInspector,
}: AgentTurnCardProps) {
  const [toolsOpen, setToolsOpen] = useState(false);

  const isLive = isActiveRunState(run.state);
  const parsed = useMemo(() => summarizeRunEvents(run, events), [run, events]);
  const duration = formatDuration(run.started_at || run.created_at, run.finished_at || run.updated_at, isLive);
  const harnessDesc = useMemo(() => {
    const node = nodes.find((n) => n.id === run.node_id);
    return node?.harness_descriptors?.find((d) => d.id === run.harness_instance_id);
  }, [nodes, run.node_id, run.harness_instance_id]);
  const resolvedModel =
    (run.model || "").trim() ||
    parsed.observedModel ||
    (harnessDesc?.default_model || "").trim() ||
    "默认模型";
  const resolvedEffort =
    (run.reasoning_effort || "").trim() ||
    parsed.observedEffort ||
    (harnessDesc?.default_effort || "").trim();
  const effortLabel = resolvedEffort
    ? `思考:${EFFORT_LABELS[resolvedEffort] ?? resolvedEffort}`
    : "";
  const modelLabel = [resolvedModel, effortLabel].filter(Boolean).join(" · ");

  const modeLabel = run.readonly
    ? "Read-only"
    : run.worktree_path || run.repo_dir
      ? "Worktree"
      : "";

  const isCanceled = run.state === "canceled";
  const isFailed =
    run.state === "failed_fatal" ||
    run.state === "failed_transient" ||
    run.state === "failed_quota";
  const isOutcomeUnknown = run.state === "outcome_unknown";

  return (
    <article className="space-y-2.5">
      {/* 1. High-signal 1-line Agent Key Info Header */}
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2 text-[12px]">
          <HarnessIcon id={run.harness_instance_id} className="size-6 rounded-[7px]" />
          <span className="font-semibold text-ink">
            {harnessDisplayName(run.harness_instance_id)}
          </span>
          {modelLabel && (
            <span className="rounded-[6px] bg-inset px-1.5 py-0.5 font-mono text-[11px] text-ink-2 shadow-hairline">
              {modelLabel}
            </span>
          )}
          <span className="font-mono text-[11px] text-ink-3">@{run.node_id}</span>
          {modeLabel && (
            <span className="rounded-[6px] bg-hover/70 px-1.5 py-0.5 text-[11px] text-ink-3">
              {modeLabel}
            </span>
          )}
          {resumed && (
            <span
              className="rounded-[6px] bg-green-tint px-1.5 py-0.5 text-[10.5px] font-medium text-green"
              title="复用了该节点 + Harness + 工作目录对应的原生会话"
            >
              已续接
            </span>
          )}
          {isCanceled && (
            <span className="rounded-[6px] bg-orange-tint px-1.5 py-0.5 text-[10.5px] font-medium text-orange">
              已取消
            </span>
          )}
          {isFailed && (
            <span className="rounded-[6px] bg-red-tint px-1.5 py-0.5 text-[10.5px] font-medium text-red">
              {run.state === "failed_quota" ? "额度受限" : "执行失败"}
            </span>
          )}
          {isOutcomeUnknown && (
            <span className="rounded-[6px] bg-orange-tint px-1.5 py-0.5 text-[10.5px] font-medium text-orange">
              待节点对账
            </span>
          )}
        </div>

        <div className="flex items-center gap-2 text-[11.5px] text-ink-3">
          {duration && (
            <span className="font-mono tabular-nums">
              {isLive ? `running · ${duration}` : duration}
            </span>
          )}
          {((run.cost_usd ?? 0) > 0 || (run.tokens_in ?? 0) > 0) && (
            <>
              <span className="opacity-40">·</span>
              <span
                className="font-mono tabular-nums"
                title={`${formatTokens(run.tokens_in)} in / ${formatTokens(run.tokens_out)} out`}
              >
                {formatUSD(run.cost_usd)}
              </span>
            </>
          )}
          {isLive && (
            <button
              type="button"
              onClick={() => onStopRun(run.id)}
              className="ade-press inline-flex h-6 items-center gap-1 rounded-[6px] bg-red-tint px-2 text-[11px] font-medium text-red hover:brightness-95"
            >
              <Square className="size-2.5 fill-current" />
              Stop
            </button>
          )}
        </div>
      </div>

      {/* 2. Turn Body indented cleanly under Agent avatar */}
      <div className="space-y-3 pl-8">
        {/* Collapsible Tool Activity Bar (1 quiet line by default; pairs active/done!) */}
        {(parsed.tools.length > 0 || isLive) && (
          <div className="overflow-hidden rounded-[10px] border border-line bg-surface dark:bg-inset/45">
            <button
              type="button"
              onClick={() => setToolsOpen((v) => !v)}
              className="flex w-full items-center justify-between gap-2 px-3 py-2 text-left text-[12px] transition-colors hover:bg-hover/40"
            >
              <span className="flex min-w-0 items-center gap-2">
                {isLive ? (
                  <>
                    <span className="ade-live-dot size-2 shrink-0 rounded-full bg-accent text-accent" />
                    <span className="truncate font-medium text-ink">{parsed.liveToolLabel}</span>
                  </>
                ) : isCanceled || isFailed || isOutcomeUnknown ? (
                  <>
                    <AlertTriangle
                      className={`size-3.5 shrink-0 ${isFailed ? "text-red" : "text-orange"}`}
                    />
                    <span className="truncate text-ink-2">
                      {isCanceled ? "已中断 · " : isOutcomeUnknown ? "待对账 · " : "异常中断 · "}
                      {parsed.toolSummary || `${parsed.tools.length} steps`}
                    </span>
                  </>
                ) : (
                  <>
                    <Check className="size-3.5 shrink-0 text-green" />
                    <span className="truncate text-ink-2">
                      {parsed.toolSummary || `${parsed.tools.length} steps completed`}
                    </span>
                  </>
                )}
              </span>
              {parsed.tools.length > 0 && (
                <span className="inline-flex shrink-0 items-center gap-1 text-[11px] text-ink-3">
                  <span>{parsed.tools.length} steps</span>
                  <ChevronDown
                    className={`size-3 transition-transform duration-200 ${toolsOpen ? "rotate-180" : ""}`}
                  />
                </span>
              )}
            </button>

            {toolsOpen && parsed.tools.length > 0 && (
              <div className="ade-drawer-in max-h-64 space-y-1.5 overflow-y-auto border-t border-line bg-inset/40 px-3 py-2">
                {parsed.tools.map((tl) => (
                  <div key={tl.id} className="flex items-center justify-between gap-2 text-[11.5px]">
                    <span className="flex min-w-0 items-center gap-2">
                      {tl.kind === "read" ? (
                        <FileText className="size-3 shrink-0 text-ink-3" />
                      ) : tl.kind === "edit" ? (
                        <FileCode2 className="size-3 shrink-0 text-accent" />
                      ) : tl.kind === "cmd" ? (
                        <Terminal className="size-3 shrink-0 text-ink-3" />
                      ) : (
                        <Wrench className="size-3 shrink-0 text-ink-3" />
                      )}
                      <span
                        className={`truncate font-mono ${
                          tl.status === "running" ? "font-medium text-ink" : "text-ink-2"
                        }`}
                      >
                        {tl.label}
                      </span>
                    </span>
                    <span
                      className={`shrink-0 font-mono text-[10.5px] ${
                        tl.status === "failed"
                          ? "text-red"
                          : tl.status === "running"
                            ? "text-accent"
                            : "text-ink-3"
                      }`}
                    >
                      {tl.status === "running" ? "live…" : tl.status === "failed" ? "failed" : "✓"}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </div>
        )}

        {/* Rendered Human-Readable Markdown Response */}
        {parsed.messages.length > 0 ? (
          <div className="space-y-2.5">
            {parsed.messages.map((msg, idx) => (
              <MarkdownText key={idx} text={msg} />
            ))}
          </div>
        ) : fallbackText && fallbackText.trim() !== "" ? (
          <MarkdownText text={fallbackText} />
        ) : null}

        {/* Inline Published HTML Artifact Card(s) */}
        {parsed.publishedLinks.map((path) => (
          <div
            key={path}
            className="ade-card flex flex-wrap items-center justify-between gap-3 px-3.5 py-2.5"
          >
            <div className="min-w-0 space-y-0.5">
              <div className="text-[11px] font-medium text-accent">Published HTML Artifact</div>
              <div className="truncate font-mono text-[12px] text-ink">{path}</div>
            </div>
            <a
              href={path}
              target="_blank"
              rel="noreferrer"
              className="ade-press inline-flex h-7 items-center gap-1 rounded-[7px] bg-inset px-2.5 text-[12px] font-medium text-ink shadow-hairline hover:bg-hover"
            >
              Preview
              <ArrowUpRight className="size-3.5" />
            </a>
          </div>
        ))}

        {/* Failure Error Callout (only shown on non-superseded failed runs) */}
        {run.error_message && (
          <div className="flex items-start gap-2 rounded-[10px] bg-red-tint px-3 py-2.5 text-[12.5px] text-red">
            <AlertTriangle className="mt-0.5 size-4 shrink-0" />
            <div className="min-w-0 flex-1">
              <span className="font-mono font-semibold">{run.error_code || run.state}</span>
              {": "}
              <span className="break-words">{run.error_message}</span>
            </div>
          </div>
        )}

        {/* Inline Changed Files & Checkpoint Shortcuts on the Latest Turn */}
        {isLatest && (changedFiles.length > 0 || run.last_checkpoint_ref) && (
          <div className="flex flex-wrap items-center justify-between gap-2 pt-0.5">
            <div className="flex flex-wrap items-center gap-1.5">
              {changedFiles.slice(0, 6).map((f) => (
                <button
                  key={f}
                  type="button"
                  onClick={() => onOpenInspector("files")}
                  className="inline-flex items-center gap-1 rounded-[7px] bg-inset px-2 py-0.5 font-mono text-[11px] text-ink-2 shadow-hairline transition-colors hover:bg-hover hover:text-ink"
                >
                  <GitBranch className="size-3 text-accent" />
                  <span>{f}</span>
                </button>
              ))}
              {changedFiles.length > 6 && (
                <button
                  type="button"
                  onClick={() => onOpenInspector("files")}
                  className="text-[11px] text-ink-3 hover:text-ink"
                >
                  +{changedFiles.length - 6} more
                </button>
              )}
            </div>

            {run.last_checkpoint_ref && (
              <button
                type="button"
                onClick={() => onOpenInspector("session")}
                className="inline-flex items-center gap-1 text-[11.5px] text-ink-3 transition-colors hover:text-ink"
              >
                <History className="size-3" />
                Checkpoints &amp; Rollback
              </button>
            )}
          </div>
        )}
      </div>
    </article>
  );
}
