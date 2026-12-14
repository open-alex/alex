import {SessionMenu, type MenuData} from "../components/workspace/SessionMenu";
import { ClosingDialog } from "../components/workspace/LiveWork";
import {activeStates,closedMessage} from "../lib/workStatus";
import { useMatterPresence } from "../lib/decisionNotices";
import { useWorkspace, runSource } from "../components/workspace/session";
import { RunFiles } from "../components/workspace/Review";
import Dock from "../components/workspace/Dock";
import { Files } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Archive,
  ArchiveRestore,
  ArrowLeft,
  ArrowUp,
  ArrowUpRight,
  Ban,
  Check,
  FolderGit2,
  FolderPlus,
  Lock,
  Maximize2,
  Minimize2,
  MoreHorizontal,
  PanelRight,
  Paperclip,
  Pencil,
  RefreshCw,
  RotateCcw,
  Sparkles,
  Terminal,
  X,
} from "lucide-react";
import {
  api,
  type EventDTO,
  type InputAttachmentDTO,
  type MatterDTO,
  type MoveMatterRequest,
  type NodeDTO,
  type RunDTO,
  type ScheduledTimerDTO,
  type ThreadDTO,
  type ThreadDetailResponse,
  type TurnDTO,
  type UpdateContextPackRequest,
} from "../api/client";
import { AgentControlBar, type AgentSelection } from "../components/ade/AgentControlBar";
import { AgentTurnCard, HandoffDivider } from "../components/ade/AgentTurnCard";
import { Decisions, Acceptance } from "../components/ade/GateCard";
import { historicalMilestones, Milestone } from "../components/workspace/Attention";
import { ThreadProgressTrail } from "../components/ade/ThreadProgressTrail";
import { resolveHarnessCatalog } from "../components/ade/HarnessIcons";
import { MarkdownText } from "../components/ade/MarkdownText";
import { AttachmentTray } from "../components/ade/AttachmentTray";
import { TurnAttachments } from "../components/ade/TurnAttachments";
import { VoiceRecorderBar, VoiceRecorderTrigger } from "../components/ade/VoiceRecorderBar";
import {
  applyMarkdownFormat,
  ExpandedMarkdownModal,
  MarkdownComposerBar,
  MarkdownToolbarToggle,
  RichPasteBanner,
} from "../components/ade/MarkdownComposerBar";
import { convertRichHTMLToMarkdown } from "../lib/htmlToMarkdown";
import {
  summarizeAttachmentBadge,
  type DraftAttachmentItem,
  useComposerAttachments,
} from "../components/ade/useComposerAttachments";
import {
  SessionInspectorDrawer,
  type InspectorTab,
} from "../components/ade/SessionInspectorDrawer";
import {
  SourceGlyph,
  getSourceVisual,
  normalizeSourceChannel,
  sanitizeActorLabel,
  useChannelMetaVersion,
} from "../components/ade/SourceBadge";
import {
  MATTER_STATES,
  MatterStateInline,
  getMatterStateMeta,
  isActiveRunState,
} from "../components/ade/StatusPills";
import { Button } from "../components/beautifui/Button";
import { isImeComposing } from "../lib/keyboard";
import LoadingState from "../components/beautifui/LoadingState";

export interface ThreadViewProps {
  menu?:MenuData;
  prompt: string;
  onDraftChange: (key: string, value: React.SetStateAction<string>) => void;
  mode: "main" | "thread";
  threadId?: string | null;
  spaceId?: string;
  nodes: NodeDTO[];
  refreshToken: number;
  embedded?: boolean;
  expanded?: boolean;
  backLabel?: string;
  onToggleExpand?: () => void;
  onBack?: () => void;
  onOpenThread?: (threadId: string) => void;
  onPromotedMatter?: (matter: MatterDTO, thread: ThreadDTO) => void;
  onGlobalRefresh: () => Promise<void>;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

type TimelineItem =
  | {
      kind: "turn";
      key: string;
      sortAt: string;
      turn: TurnDTO;
      failedRuns: RunDTO[];
      primaryRun?: RunDTO;
      handoffReason?: string;
      events: EventDTO[];
      resumed: boolean;
    }
  | {
      kind: "step_run";
      key: string;
      sortAt: string;
      run: RunDTO;
      events: EventDTO[];
    };

function isFailedRunState(state: string): boolean {
  return (
    state === "failed_transient" ||
    state === "failed_quota" ||
    state === "failed_fatal" ||
    state === "canceled"
  );
}

function isTerminalMatterState(state?: string): boolean {
  return state === "done" || state === "canceled";
}

function CollapsibleUserBubble({
  channel,
  actor,
  seq,
  text,
  attachments,
  spaceId,
  onPreview,
  retryingArtifactId,
  onRetryTranscribe,
  align = "right",
}: {
  channel: string;
  actor?: string;
  seq?: number;
  text: string;
  attachments?: InputAttachmentDTO[];
  spaceId?: string;
  onPreview?: (att: InputAttachmentDTO) => void;
  retryingArtifactId?: string | null;
  onRetryTranscribe?: (artifactId: string) => void;
  align?: "right" | "full";
}) {
  const [expanded, setExpanded] = useState(false);
  const vis = getSourceVisual(channel);
  const cleanActor = sanitizeActorLabel(actor);
  const norm = normalizeSourceChannel(channel);
  const label = norm === "web" ? "Web" : cleanActor ? `${vis.label} · ${cleanActor}` : vis.label;
  const isLong = text.split("\n").length > 5 || text.length > 320;

  if (align === "full") {
    return (
      <section className="ade-card space-y-1.5 px-4 py-3">
        <div className="flex items-center justify-between gap-2 text-[11px] text-ink-3">
          <span className="font-medium text-ink-2">事项目标</span>
          {isLong && (
            <button
              type="button"
              onClick={() => setExpanded((v) => !v)}
              className="transition-colors hover:text-ink"
            >
              {expanded ? "收起" : "展开全文"}
            </button>
          )}
        </div>
        <div className={!expanded && isLong ? "line-clamp-4" : ""}>
          <MarkdownText text={text} />
        </div>
      </section>
    );
  }

  return (
    <div className="flex justify-end">
      <div className="max-w-[86%] space-y-1.5 rounded-[13px] border border-line bg-inset/85 px-3.5 py-2.5 dark:bg-white/[0.05]">
        <div className="flex items-center justify-between gap-3 text-[11px] text-ink-3">
          <span className="inline-flex min-w-0 items-center gap-1.5">
            {norm !== "web" && (
              <SourceGlyph channel={channel} className={vis.iconUrl ? "size-3 shrink-0" : "size-2.5 shrink-0"} />
            )}
            <span className="truncate font-medium text-ink-2">{label}</span>
            {typeof seq === "number" && <span className="font-mono text-[10.5px]">#{seq}</span>}
          </span>
          {isLong && (
            <button
              type="button"
              onClick={() => setExpanded((v) => !v)}
              className="shrink-0 transition-colors hover:text-ink"
            >
              {expanded ? "收起" : "展开"}
            </button>
          )}
        </div>
        {attachments && attachments.length > 0 && (
          <TurnAttachments
            onPreview={onPreview}
            attachments={attachments}
            spaceId={spaceId}
            retryingArtifactId={retryingArtifactId}
            onRetryTranscribe={onRetryTranscribe}
          />
        )}
        {text.trim() && (
          <div className={`text-[13px] leading-relaxed text-ink ${!expanded && isLong ? "line-clamp-5" : ""}`}>
            <MarkdownText text={text} />
          </div>
        )}
      </div>
    </div>
  );
}

export default function ThreadView({
  menu,
  prompt,
  onDraftChange,
  mode,
  threadId,
  spaceId = "",
  nodes,
  refreshToken,
  embedded = false,
  expanded = false,
  backLabel = "返回",
  onToggleExpand,
  onBack,
  onOpenThread,
  onPromotedMatter,
  onGlobalRefresh,
  onNotify,
}: ThreadViewProps) {
  useChannelMetaVersion();

  const [detail, setDetail] = useState<ThreadDetailResponse | null>(null);
  const [timers, setTimers] = useState<ScheduledTimerDTO[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const [inspectorOpen, setInspectorOpen] = useState(false);
  const [inspectorTab, setInspectorTab] = useState<InspectorTab>("session");
  const [selectedRunId, setSelectedRunId] = useState("");
  const [transcript, setTranscript] = useState("");
  const [refreshing, setRefreshing] = useState(false);

  const setPrompt = useCallback(
    (value: React.SetStateAction<string>) => onDraftChange(threadId || "main:" + spaceId, value),
    [threadId, spaceId, onDraftChange],
  );
  const [agent, setAgent] = useState<AgentSelection>({ harnessId: "", model: "", effort: "" });
  const [showRepoEditor, setShowRepoEditor] = useState(false);
  const [repoDir, setRepoDir] = useState("");
  const [baseRef, setBaseRef] = useState("main");
  const [readOnly, setReadOnly] = useState(false);
  const [busyAction, setBusyAction] = useState(false);

  const [actionsMenuOpen, setActionsMenuOpen] = useState(false);
  const actionsMenuRef = useRef<HTMLDivElement | null>(null);
  const scrollEndRef = useRef<HTMLDivElement | null>(null);
  const prevTurnCountRef = useRef(0);

  // Promote-to-Matter modal state
  const [promoteOpen, setPromoteOpen] = useState(false);
  const [promoteTitle, setPromoteTitle] = useState("");
  const [promoteFork, setPromoteFork] = useState(true);
  const [promoting, setPromoting] = useState(false);
  const [pendingClose, setPendingClose] = useState<{
    nextState: MoveMatterRequest["state"];
    reason: string;
  } | null>(null);
  const [pendingStopRunId, setPendingStopRunId] = useState<string | null>(null);
  const [closingBusy, setClosingBusy] = useState(false);

  const catalog = useMemo(() => resolveHarnessCatalog(nodes), [nodes]);
  const effectiveAgent = useMemo<AgentSelection>(
    () => ({ ...agent, harnessId: agent.harnessId || catalog[0]?.id || "mock" }),
    [agent, catalog],
  );

  const targetKey = mode === "main" ? `main:${spaceId}` : `thread:${threadId ?? ""}`;
  const effectiveSpaceId = detail?.thread?.space_id || spaceId || "";
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const promptInputRef = useRef<HTMLTextAreaElement | null>(null);
  const dragDepthRef = useRef(0);
  const [dragActive, setDragActive] = useState(false);
  const [recording, setRecording] = useState(false);
  const [mdBarOpen, setMdBarOpen] = useState(false);
  const [mdMode, setMdMode] = useState<"edit" | "preview">("edit");
  const [mdExpanded, setMdExpanded] = useState(false);
  const [richPasteUndo, setRichPasteUndo] = useState<{
    previous: string;
    plain: string;
    start: number;
    end: number;
  } | null>(null);
  const [retryingArtKey, setRetryingArtKey] = useState<string | null>(null);
  const composerAttachments = useComposerAttachments(targetKey, effectiveSpaceId, onNotify);

  const appendTranscriptToPrompt = useCallback(
    (text: string) => {
      const clean = text.trim();
      if (!clean) return;
      setPrompt((prev) => (prev.trim() ? `${prev.trimEnd()}\n${clean}` : clean));
    },
    [setPrompt],
  );

  const handleVoiceRecorded = useCallback(
    (file: File, durationMs: number) => {
      setRecording(false);
      composerAttachments.addFiles([file], {
        origin: "web_mic",
        durationMs,
        transcribe: true,
        onUploaded: (att) => {
          const tr = att.transcript;
          if (tr?.status === "ready" && tr.text) {
            appendTranscriptToPrompt(tr.text);
          } else if (tr?.status === "unavailable") {
            onNotify("info", "未配置语音识别服务，已保留原音频附件，可在「设置 → 语音与多媒体」开启");
          } else if (tr?.status === "failed") {
            onNotify("error", tr.error || "语音转写失败，已保留原音频并支持重试");
          }
        },
      });
    },
    [appendTranscriptToPrompt, composerAttachments, onNotify],
  );

  const handleRetryDraftTranscribe = useCallback(
    async (item: DraftAttachmentItem) => {
      if (!item.attachment) return;
      composerAttachments.replaceAttachmentMeta(item.localId, { status: "transcribing" });
      try {
        const meta = await api.transcribeArtifact(
          item.attachment.artifact_id,
          effectiveSpaceId,
          item.durationMs,
        );
        composerAttachments.replaceAttachmentMeta(item.localId, {
          status: "ready",
          attachment: { ...item.attachment, transcript: meta },
        });
        if (meta.status === "ready" && meta.text) {
          appendTranscriptToPrompt(meta.text);
          onNotify("success", "语音转写完成，已填入输入框");
        } else {
          onNotify("error", meta.error || "语音转写未成功");
        }
      } catch (err) {
        composerAttachments.replaceAttachmentMeta(item.localId, { status: "ready" });
        onNotify("error", err instanceof Error ? err.message : "重试转写失败");
      }
    },
    [appendTranscriptToPrompt, composerAttachments, effectiveSpaceId, onNotify],
  );

  const handleRetryTurnTranscribe = useCallback(
    async (turnId: string, artifactId: string) => {
      const key = `${turnId}:${artifactId}`;
      setRetryingArtKey(key);
      try {
        const updated = await api.retryTurnAttachmentTranscribe(turnId, artifactId);
        setDetail((prev) =>
          prev
            ? { ...prev, turns: prev.turns.map((t) => (t.id === updated.id ? updated : t)) }
            : prev,
        );
        const att = updated.attachments?.find((a) => a.artifact_id === artifactId);
        if (att?.transcript?.status === "ready") {
          onNotify("success", "语音转写已更新");
        } else {
          onNotify("error", att?.transcript?.error || "语音转写仍未成功");
        }
      } catch (err) {
        onNotify("error", err instanceof Error ? err.message : "重试转写失败");
      } finally {
        setRetryingArtKey(null);
      }
    },
    [onNotify],
  );

  useEffect(() => {
    setShowRepoEditor(false);
    setRepoDir("");
    setBaseRef("main");
    setSelectedRunId("");
    setTranscript("");
    setActionsMenuOpen(false);
    setPromoteOpen(false);
    prevTurnCountRef.current = 0;
  }, [targetKey]);

  useEffect(() => {
    if (!actionsMenuOpen) return;
    const onPointerDown = (e: PointerEvent) => {
      if (actionsMenuRef.current && !actionsMenuRef.current.contains(e.target as Node)) {
        setActionsMenuOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setActionsMenuOpen(false);
    };
    window.addEventListener("pointerdown", onPointerDown);
    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("pointerdown", onPointerDown);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [actionsMenuOpen]);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "i") {
        e.preventDefault();
        setInspectorOpen((v) => !v);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);

  const detailSequence = useRef(0);
  const loadDetail = useCallback(async () => {
    const sequence = ++detailSequence.current;
    if (mode === "thread" && !threadId) {
      setDetail(null);
      setLoading(false);
      return;
    }
    try {
      const res = mode === "main" ? await api.getMainThread(spaceId) : await api.getThreadDetail(threadId!);
      if (sequence !== detailSequence.current) return;
      setDetail(res);
      setError(null);
      api
        .listScheduledTimers(res.thread.id)
        .then((list) => setTimers(Array.isArray(list) ? list : []))
        .catch(() => {});
      setSelectedRunId((cur) => {
        if (cur && res.runs.some((r) => r.id === cur)) return cur;
        return res.runs.length > 0 ? res.runs[res.runs.length - 1].id : "";
      });
      const latestWt = [...res.runs].reverse().find((r) => r.repo_dir);
      if (latestWt?.repo_dir) {
        setRepoDir((cur) => cur || latestWt.repo_dir || "");
        if (latestWt.base_ref) setBaseRef((cur) => cur || latestWt.base_ref || "main");
      }
    } catch (err) {
      if (sequence === detailSequence.current) setError(err instanceof Error ? err.message : "加载对话失败");
    } finally {
      if (sequence === detailSequence.current) setLoading(false);
    }
  }, [mode, spaceId, threadId]);

  useEffect(() => {
    setLoading(true);
    void loadDetail();
  }, [loadDetail]);

  useEffect(() => {
    if (refreshToken > 0) void loadDetail();
  }, [refreshToken, loadDetail]);

  const thread = detail?.thread;
  const matter = detail?.matter;
  const turns = useMemo(() => detail?.turns ?? [], [detail?.turns]);
  const runs = useMemo(() => detail?.runs ?? [], [detail?.runs]);
  const bindings = useMemo(() => detail?.bindings ?? [], [detail?.bindings]);
  const inboxItems = useMemo(() => detail?.inbox ?? [], [detail?.inbox]);
  const historical = useMemo(() => historicalMilestones(turns), [turns]);
  const spawnedMatters = useMemo(() => detail?.spawned_matters ?? [], [detail?.spawned_matters]);
  const allEvents = useMemo(() => detail?.events ?? [], [detail?.events]);
  const openGates = useMemo(
    () => (detail?.gates ?? []).filter((g) => g.state === "open"),
    [detail?.gates],
  );

  const { spawnedByTurn, unpinnedSpawned } = useMemo(() => {
    const turnIDs = new Set(turns.map((t) => t.id));
    const byTurn = new Map<string, MatterDTO[]>();
    const rest: MatterDTO[] = [];
    for (const sm of spawnedMatters) {
      if (sm.origin_turn_id && turnIDs.has(sm.origin_turn_id)) {
        const list = byTurn.get(sm.origin_turn_id) ?? [];
        list.push(sm);
        byTurn.set(sm.origin_turn_id, list);
      } else {
        rest.push(sm);
      }
    }
    return { spawnedByTurn: byTurn, unpinnedSpawned: rest };
  }, [spawnedMatters, turns]);

  // Scroll gently to bottom only when a new turn appends
  useEffect(() => {
    if (turns.length > prevTurnCountRef.current && prevTurnCountRef.current > 0) {
      scrollEndRef.current?.scrollIntoView({ behavior: "smooth", block: "end" });
    }
    prevTurnCountRef.current = turns.length;
  }, [turns.length]);

  useMatterPresence(matter?.id);

  const handleCancelTimer = useCallback(
    async (timerId: string) => {
      try {
        await api.cancelScheduledTimer(timerId);
        setTimers((cur) => cur.filter((t) => t.id !== timerId));
        onNotify("info", "已取消定时唤醒");
        await onGlobalRefresh();
      } catch (err) {
        onNotify("error", err instanceof Error ? err.message : "取消定时唤醒失败");
      }
    },
    [onGlobalRefresh, onNotify],
  );

  const handleResumePlan = useCallback(async () => {
    if (!matter?.id) return;
    try {
      const res = await api.resumeMatterPlan(matter.id);
      await Promise.all([loadDetail(), onGlobalRefresh()]);
      const dispatched = res.dispatched_runs?.length ?? 0;
      onNotify(
        "success",
        dispatched > 0
          ? `已恢复推进计划，重新派发 ${dispatched} 个步骤`
          : "已重置中断步骤并等待依赖满足后调度",
      );
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "恢复推进计划失败");
    }
  }, [loadDetail, matter?.id, onGlobalRefresh, onNotify]);

  const loadTranscript = useCallback(async (runId: string) => {
    if (!runId) {
      setTranscript("");
      return;
    }
    try {
      const raw = await api.getRunTranscript(runId);
      setTranscript(typeof raw === "string" ? raw : "");
    } catch {
      // keep previous transcript on transient error
    }
  }, []);

  const timeline = useMemo<TimelineItem[]>(() => {
    const eventsByRun = new Map<string, EventDTO[]>();
    for (const ev of allEvents) {
      if (!ev.run_id) continue;
      const list = eventsByRun.get(ev.run_id) ?? [];
      list.push(ev);
      eventsByRun.set(ev.run_id, list);
    }
    const runsByTurn = new Map<string, RunDTO[]>();
    const standaloneRuns: RunDTO[] = [];
    for (const r of runs) {
      if (r.turn_id) {
        const list = runsByTurn.get(r.turn_id) ?? [];
        list.push(r);
        runsByTurn.set(r.turn_id, list);
      } else {
        standaloneRuns.push(r);
      }
    }

    const seenSessionByTuple = new Map<string, string>();
    const items: TimelineItem[] = [];

    for (const turn of turns) {
      const tRuns = (runsByTurn.get(turn.id) ?? []).slice().sort((a, b) =>
        (a.created_at ?? "").localeCompare(b.created_at ?? ""),
      );
      const primaryRun =
        (turn.active_run_id ? tRuns.find((r) => r.id === turn.active_run_id) : undefined) ??
        tRuns[tRuns.length - 1];
      const failedRuns = tRuns.filter((r) => r.id !== primaryRun?.id && isFailedRunState(r.state));
      const primaryEvents = primaryRun ? (eventsByRun.get(primaryRun.id) ?? []) : [];
      const handoffReason = primaryEvents.find((e) => e.kind === "decision.handoff.dispatched")?.summary;

      let resumed = false;
      if (primaryRun?.parked_session_id) {
        const tuple = `${primaryRun.node_id}|${primaryRun.harness_instance_id}|${primaryRun.repo_dir ?? ""}`;
        const prev = seenSessionByTuple.get(tuple);
        if (prev && prev === primaryRun.parked_session_id) {
          resumed = true;
        }
        seenSessionByTuple.set(tuple, primaryRun.parked_session_id);
      }

      items.push({
        kind: "turn",
        key: `turn:${turn.id}`,
        sortAt: turn.created_at,
        turn,
        failedRuns,
        primaryRun,
        handoffReason,
        events: primaryEvents,
        resumed,
      });
    }

    for (const run of standaloneRuns) {
      items.push({
        kind: "step_run",
        key: `run:${run.id}`,
        sortAt: run.created_at ?? "",
        run,
        events: eventsByRun.get(run.id) ?? [],
      });
    }

    items.sort((a, b) => a.sortAt.localeCompare(b.sortAt));
    return items;
  }, [turns, runs, allEvents]);

  const hasActiveRun = useMemo(() => runs.some((r) => isActiveRunState(r.state)), [runs]);
  const isMatterClosed = isTerminalMatterState(matter?.state);
  const isThreadArchived = thread?.state === "archived";
  const readOnlyBanner = isMatterClosed
    ? `该事项已${matter?.state === "canceled" ? "取消" : "完成"}，点击右上角「重新打开」或在看板拖拽回「推进阶段」后再继续对话。`
    : isThreadArchived
      ? "该会话已归档，在右上角菜单取消归档后可继续对话。"
      : null;

  const waiting =
    runs.some((r) => r.state === "awaiting_approval") ||
    openGates.some((g) => g.kind === "high_risk_tool" || g.kind === "secret_grant");
  const desk = useWorkspace(
    detail,
    () => setInspectorOpen(false),
    (text) => {
      setPrompt((old) => [old, text].filter(Boolean).join("\n\n"));
      requestAnimationFrame(() => promptInputRef.current?.focus());
    },
    waiting || !!readOnlyBanner || thread?.state === "archived",
  );
  const showDock = !!detail && !inspectorOpen && desk.state.open;
  const handleCopyResume = useCallback(
    (cmd: string) => {
      void navigator.clipboard?.writeText(cmd).catch(() => {});
      onNotify("info", "已复制终端接管命令");
    },
    [onNotify],
  );

  const openInspectorAt = useCallback((tab: InspectorTab) => {
    setInspectorTab(tab);
    setInspectorOpen(true);
  }, []);

  const handleSendTurn = async (interrupt = false) => {
    const text = prompt.trim();
    const readyAtts = composerAttachments.readyAttachments;
    if (composerAttachments.hasPending) {
      onNotify("info", "附件仍在上传中，请稍候…");
      return;
    }
    if (waiting || !thread || busyAction || (!text && readyAtts.length === 0) || readOnlyBanner) return;
    setBusyAction(true);
    try {
      const res = await api.sendThreadTurn(thread.id, {
        prompt: text || undefined,
        attachments: readyAtts.length > 0 ? readyAtts : undefined,
        harness_instance_id: agent.harnessId || undefined,
        model: agent.model || undefined,
        reasoning_effort: agent.effort || undefined,
        repo_dir: repoDir.trim() || undefined,
        base_ref: repoDir.trim() ? baseRef.trim() || "main" : undefined,
        readonly: readOnly,
        origin: "web",
        source_channel: "web",
        interrupt: interrupt || undefined,
      });
      setPrompt("");
      composerAttachments.clearDraft(targetKey, true);
      setRichPasteUndo(null);
      setMdExpanded(false);
      setMdMode("edit");
      if (res.queued) {
        onNotify(
          "info",
          interrupt
            ? "已发送中断信号，本轮结束后将立即执行这条消息"
            : `消息已入队（共 ${res.queued_count ?? 1} 条），本轮完成后自动合并处理`,
        );
      } else if (res.run?.id) {
        setSelectedRunId(res.run.id);
      }
      await Promise.all([loadDetail(), onGlobalRefresh()]);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "发送失败");
    } finally {
      setBusyAction(false);
    }
  };

  const handleCancelInbox = async (itemId = "") => {
    if (!thread) return;
    try {
      await api.cancelThreadInbox(thread.id, itemId);
      onNotify("info", itemId ? "已移除排队消息" : "已清空排队消息");
      await Promise.all([loadDetail(), onGlobalRefresh()]);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "取消排队消息失败");
    }
  };

  const openPromoteModal = () => {
    if (!thread) return;
    const seed =
      thread.title.trim() ||
      turns[turns.length - 1]?.user_text.split("\n")[0].trim().slice(0, 60) ||
      "";
    setPromoteTitle(thread.kind === "main" ? turns[turns.length - 1]?.user_text.split("\n")[0].trim().slice(0, 60) || "" : seed);
    // Main threads and channel-bound dedicated bot threads default to fork so continuous IM/main chat is not hijacked.
    setPromoteFork(thread.kind === "main" || bindings.length > 0);
    setPromoteOpen(true);
  };

  const handleConfirmPromote = async () => {
    const clean = promoteTitle.trim();
    if (!thread || !clean || promoting) return;
    setPromoting(true);
    try {
      const lastTurn = turns[turns.length - 1];
      const res = await api.promoteThreadToMatter(thread.id, {
        title: clean,
        intent: clean,
        origin_turn_id: lastTurn?.id,
        fork: thread.kind === "main" ? true : promoteFork,
      });
      setPromoteOpen(false);
      onNotify("success", `已创建事项「${res.matter.title}」`);
      await onGlobalRefresh();
      if (onPromotedMatter) {
        onPromotedMatter(res.matter, res.thread);
      } else {
        await loadDetail();
      }
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "转为事项失败");
    } finally {
      setPromoting(false);
    }
  };

  const handleMoveMatter = async (nextState: MoveMatterRequest["state"], reason: string, confirmed = false) => {
    if (!matter || matter.state === nextState) return;
    const closing = nextState === "done" || nextState === "canceled";
    const reopening = isTerminalMatterState(matter.state) && !closing;
    if (!confirmed && closing) {
      setPendingClose({ nextState, reason });
      return;
    }
    setClosingBusy(true);
    try {
      const moved = await api.moveMatter(matter.id, nextState, reason);
      const label = getMatterStateMeta(nextState).label;
      if (closing) {
        onNotify("info", closedMessage(moved));
      } else if (reopening) {
        onNotify("success", `已重新打开事项并移至「${label}」`);
      } else {
        onNotify("success", `状态已更新为「${label}」`);
      }
      setPendingClose(null);
      await Promise.all([loadDetail(), onGlobalRefresh()]);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "状态更新失败");
    } finally {
      setClosingBusy(false);
    }
  };

  const handleRenameThread = async () => {
    if (!thread || thread.kind !== "topic") return;
    const next = window.prompt("重命名话题", thread.title);
    if (next === null) return;
    try {
      await api.updateThread(thread.id, { title: next.trim() });
      onNotify("success", "话题标题已更新");
      await Promise.all([loadDetail(), onGlobalRefresh()]);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "重命名失败");
    }
  };

  const handleToggleArchive = async () => {
    if (!thread || thread.kind !== "topic") return;
    const nextState = thread.state === "archived" ? "open" : "archived";
    try {
      await api.updateThread(thread.id, { state: nextState });
      onNotify("info", nextState === "archived" ? "话题已归档" : "已取消归档");
      await Promise.all([loadDetail(), onGlobalRefresh()]);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "更新归档状态失败");
    }
  };

  const handleUpdateContextPack = async (patch: UpdateContextPackRequest) => {
    if (!matter) return;
    try {
      await api.updateContextPack(matter.id, patch);
      onNotify("success", "事项共享记忆已更新");
      await loadDetail();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "更新共享记忆失败");
      throw err;
    }
  };

  const handlePrepareMerge = async (targetBranch: string, upstreamIntent: string, push: boolean) => {
    if (!matter) return;
    try {
      const res = await api.mergeMatter(matter.id, {
        target_branch: targetBranch,
        upstream_intent: upstreamIntent || undefined,
        push,
      });
      onNotify("info", `合并状态：${res.status}`);
      if (res.status === "gate_open") setInspectorOpen(false);
      await Promise.all([loadDetail(), onGlobalRefresh()]);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "发起合并失败");
    }
  };

  const handleRequestDesignConfirm = async (title: string, summary: string) => {
    if (!matter) return;
    try {
      await api.requestDesignConfirm(matter.id, title, summary);
      onNotify("success", "已发起方案确认审批");
      setInspectorOpen(false);
      await Promise.all([loadDetail(), onGlobalRefresh()]);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "发起审批失败");
    }
  };

  const handleCancelRun = async (runId: string) => {
    setPendingStopRunId(runId);
  };

  const confirmCancelRun = async () => {
    if (!pendingStopRunId || closingBusy) return;
    setClosingBusy(true);
    try {
      const stopped = await api.cancelRun(pendingStopRunId);
      setPendingStopRunId(null);
      onNotify("info", stopped.state === "canceled" ? "本次执行已取消" : "已请求停止，等待节点回执");
      await loadDetail();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "中断失败");
    } finally {
      setClosingBusy(false);
    }
  };

  const handleRollback = async (runId: string, ref: string) => {
    if (!window.confirm(`确定回滚 worktree 到检查点 ${ref}？`)) return;
    try {
      await api.rollbackRun(runId, ref);
      onNotify("success", `已回滚至 ${ref}`);
      await loadDetail();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "回滚失败");
    }
  };

  if (loading && !detail) {
    return (
      <div className="flex h-full min-h-64 items-center justify-center">
        <LoadingState variant="Orbit" label="正在加载对话…" />
      </div>
    );
  }

  if (error || !thread) {
    return (
      <div className="flex h-full items-center justify-center p-6">
        <div className="ade-card max-w-md space-y-3 p-6">
          <p className="text-[14px] font-semibold text-red">{error || "未找到该对话"}</p>
          {onBack && (
            <Button variant="secondary" size="sm" onClick={onBack}>
              <ArrowLeft className="size-3.5" />
              {backLabel}
            </Button>
          )}
        </div>
      </div>
    );
  }

  const sourceChannel = matter?.source_channel ?? thread.source_channel;
  const sourceVis = getSourceVisual(sourceChannel);
  const readableActor = sanitizeActorLabel(matter?.source_actor ?? thread.source_actor);
  const sourceSubtitle = readableActor ? `${sourceVis.label} · ${readableActor}` : sourceVis.label;
  const heading =
    thread.kind === "main"
      ? "主对话"
      : matter
        ? matter.title
        : thread.title.trim() ||
          (normalizeSourceChannel(thread.source_channel) !== "web" ? sourceVis.label : "未命名会话");

  const goalText = (matter?.context_pack?.intent ?? "").trim();
  const backgroundSnapshot = (matter?.context_pack?.background ?? "").trim();
  const showGoalCard =
    Boolean(matter && goalText) && (turns.length === 0 || turns[0].user_text.trim() !== goalText);
  const canComplete = Boolean(
    matter &&
    !isMatterClosed &&
    matter.state !== "waiting_human" &&
    matter.state !== "verifying" &&
    !hasActiveRun &&
    openGates.length === 0,
  );
  const uniqueBoundChannels = Array.from(new Set(bindings.map((b) => b.channel)));

  const triggerRefresh = () => {
    setRefreshing(true);
    void loadDetail().finally(() => {
      window.setTimeout(() => setRefreshing(false), 360);
    });
  };

  const handleDragEnter = (e: React.DragEvent) => {
    if (!e.dataTransfer?.types.includes("Files") || readOnlyBanner) return;
    e.preventDefault();
    dragDepthRef.current += 1;
    setDragActive(true);
  };
  const handleDragOver = (e: React.DragEvent) => {
    if (!e.dataTransfer?.types.includes("Files") || readOnlyBanner) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = "copy";
  };
  const handleDragLeave = (e: React.DragEvent) => {
    if (!e.dataTransfer?.types.includes("Files")) return;
    e.preventDefault();
    dragDepthRef.current = Math.max(0, dragDepthRef.current - 1);
    if (dragDepthRef.current === 0) setDragActive(false);
  };
  const handleDrop = (e: React.DragEvent) => {
    if (!e.dataTransfer?.files?.length || readOnlyBanner) return;
    e.preventDefault();
    dragDepthRef.current = 0;
    setDragActive(false);
    composerAttachments.addFiles(e.dataTransfer.files);
  };
  const handleComposerPaste = (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    const files = e.clipboardData?.files;
    if (files && files.length > 0) {
      composerAttachments.addFiles(files);
      if (!e.clipboardData.getData("text/plain")) {
        e.preventDefault();
      }
      return;
    }
    const html = e.clipboardData?.getData("text/html") ?? "";
    const plain = e.clipboardData?.getData("text/plain") ?? "";
    const md = convertRichHTMLToMarkdown(html, plain);
    if (md) {
      e.preventDefault();
      const el = e.currentTarget;
      const start = el.selectionStart ?? prompt.length;
      const end = el.selectionEnd ?? prompt.length;
      setRichPasteUndo({ previous: prompt, plain, start, end });
      setPrompt(prompt.slice(0, start) + md + prompt.slice(end));
    }
  };
  const handleToggleMdBar = () => {
    setMdBarOpen((open) => {
      if (open) setMdMode("edit");
      return !open;
    });
  };
  const canSendTurn =
    !waiting &&
    !busyAction &&
    !composerAttachments.hasPending &&
    (Boolean(prompt.trim()) || composerAttachments.readyAttachments.length > 0);

  return (
    <div
      className="@container relative flex h-full flex-col bg-surface dark:bg-canvas"
      onDragEnter={handleDragEnter}
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      onDrop={handleDrop}
    >
      {dragActive && (
        <div className="pointer-events-none absolute inset-3 z-40 flex items-center justify-center rounded-[14px] border-2 border-dashed border-accent bg-surface/85 text-[14px] font-medium text-accent backdrop-blur-[2px]">
          松开即可添加到当前消息
        </div>
      )}
      {/* 52px Two-Tier Header Rail */}
      <header className="flex h-[52px] shrink-0 items-center justify-between gap-3 border-b border-line px-4 sm:px-5">
        <div className="flex min-w-0 flex-1 items-center gap-2">
          {onBack && (
            <button
              type="button"
              onClick={onBack}
              aria-label={backLabel}
              title={backLabel}
              className={`ade-press inline-flex size-7 shrink-0 items-center justify-center rounded-[7px] text-ink-2 hover:bg-hover hover:text-ink ${
                embedded ? "lg:hidden" : ""
              }`}
            >
              <ArrowLeft className="size-4" />
            </button>
          )}
          <div className="flex min-w-0 flex-1 flex-col justify-center gap-0.5">
            <h1 title={heading} className="truncate text-[13.5px] font-semibold leading-tight text-ink">
              {heading}
            </h1>
            <div className="flex min-w-0 items-center gap-1.5 text-[11px] leading-tight text-ink-3">
              {thread.kind === "main" ? (
                <>
                  {uniqueBoundChannels.map((ch) => (
                    <span key={ch} className="inline-flex shrink-0 items-center gap-1 text-ink-2">
                      <SourceGlyph channel={ch} className="size-3" />
                      <span>{getSourceVisual(ch).label}</span>
                    </span>
                  ))}
                  {uniqueBoundChannels.length > 0 && <span className="opacity-45">·</span>}
                  <span className="truncate">Space 默认主 Agent · 原生会话续接 · 无超时切题</span>
                </>
              ) : matter ? (
                <>
                  <SourceGlyph
                    channel={sourceChannel}
                    className={sourceVis.iconUrl ? "size-3 shrink-0" : "size-2.5 shrink-0"}
                  />
                  <span title={sourceSubtitle} className="truncate">
                    {sourceSubtitle}
                  </span>
                  <span aria-hidden="true" className="shrink-0 opacity-45">
                    ·
                  </span>
                  <MatterStateInline state={matter.state} hasActiveRun={runs.some(r => r.state==="running")} />
                  {matter.origin_thread_id && onOpenThread && (
                    <>
                      <span aria-hidden="true" className="hidden shrink-0 opacity-45 @[480px]:inline">
                        ·
                      </span>
                      <button
                        type="button"
                        onClick={() => onOpenThread(matter.origin_thread_id!)}
                        className="hidden shrink-0 items-center gap-0.5 text-ink-2 transition-colors hover:text-accent @[480px]:inline-flex"
                      >
                        <span>来源对话</span>
                        <ArrowUpRight className="size-2.5" />
                      </button>
                    </>
                  )}
                </>
              ) : (
                <>
                  <SourceGlyph
                    channel={sourceChannel}
                    className={sourceVis.iconUrl ? "size-3 shrink-0" : "size-2.5 shrink-0"}
                  />
                  <span className="truncate">
                    {bindings.length > 0
                      ? `${sourceVis.label} · 渠道常驻对话（一号一会话）`
                      : `${sourceVis.label} · 独立话题`}
                  </span>
                  {isThreadArchived && (
                    <>
                      <span className="opacity-45">·</span>
                      <span className="shrink-0 text-orange">已归档</span>
                    </>
                  )}
                </>
              )}
            </div>
          </div>
        </div>

        <div className="flex shrink-0 items-center gap-1">
          {!matter && (
            <button
              type="button"
              onClick={openPromoteModal}
              className="ade-press hidden h-7 items-center gap-1 rounded-[7px] bg-accent-tint px-2.5 text-[11.5px] font-medium text-accent transition-[filter] hover:brightness-95 @[460px]:inline-flex"
            >
              <FolderPlus className="size-3.5" />
              <span>转为事项</span>
            </button>
          )}
          {matter && isMatterClosed && (
            <button
              type="button"
              onClick={() => void handleMoveMatter("active", "Reopened from Web")}
              className="ade-press inline-flex h-7 items-center gap-1 rounded-[7px] bg-accent-tint px-2.5 text-[11.5px] font-medium text-accent transition-[filter] hover:brightness-95"
            >
              <RotateCcw className="size-3" />
              <span>重新打开</span>
            </button>
          )}
          {(openGates.length > 0 || matter?.state === "verifying") && (
            <Button size="xs" onClick={() => scrollEndRef.current?.scrollIntoView({ block: "end" })}>
              {openGates.length ? "查看审批" : "核对交付"}
            </Button>
          )}
          {canComplete && (
            <button
              type="button"
              onClick={() => void handleMoveMatter("done", "Completed from Web")}
              className="ade-press hidden h-7 items-center gap-1 rounded-[7px] bg-green-tint px-2.5 text-[11.5px] font-medium text-green transition-[filter] hover:brightness-95 @[500px]:inline-flex"
            >
              <Check className="size-3" />
              <span>完成</span>
            </button>
          )}

          <div ref={actionsMenuRef} className="relative">
            <button
              type="button"
              aria-label="更多操作"
              aria-haspopup="menu"
              aria-expanded={actionsMenuOpen}
              title="更多操作"
              onClick={() => setActionsMenuOpen((v) => !v)}
              className={`ade-press inline-flex size-7 items-center justify-center rounded-[7px] transition-colors ${
                actionsMenuOpen
                  ? "bg-hover text-ink shadow-hairline"
                  : "text-ink-3 hover:bg-hover hover:text-ink"
              }`}
            >
              <MoreHorizontal className="size-4" />
            </button>

            {actionsMenuOpen && (
              <div
                role="menu"
                className="ade-drawer-in absolute right-0 top-8.5 z-30 flex w-44 flex-col gap-0.5 rounded-[9px] border border-line bg-surface p-1 shadow-overlay"
              >
                {!matter && (
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      setActionsMenuOpen(false);
                      openPromoteModal();
                    }}
                    className="flex items-center gap-2 rounded-[6px] px-2.5 py-1.5 text-left text-[12px] font-medium text-accent hover:bg-accent-tint @[460px]:hidden"
                  >
                    <FolderPlus className="size-3.5" />
                    转为事项
                  </button>
                )}
                {thread.kind === "topic" && (
                  <>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        setActionsMenuOpen(false);
                        void handleRenameThread();
                      }}
                      className="flex items-center gap-2 rounded-[6px] px-2.5 py-1.5 text-left text-[12px] text-ink hover:bg-hover"
                    >
                      <Pencil className="size-3.5 text-ink-3" />
                      重命名
                    </button>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        setActionsMenuOpen(false);
                        void handleToggleArchive();
                      }}
                      className="flex items-center gap-2 rounded-[6px] px-2.5 py-1.5 text-left text-[12px] text-ink hover:bg-hover"
                    >
                      {isThreadArchived ? (
                        <ArchiveRestore className="size-3.5 text-ink-3" />
                      ) : (
                        <Archive className="size-3.5 text-ink-3" />
                      )}
                      {isThreadArchived ? "取消归档" : "归档话题"}
                    </button>
                  </>
                )}
                {matter && (
                  <>
                    <div className="px-2.5 pt-1 pb-0.5 text-[10.5px] font-medium text-ink-3">
                      移动到状态
                    </div>
                    {MATTER_STATES.map((st) => {
                      const meta = getMatterStateMeta(st);
                      const active = matter.state === st;
                      return (
                        <button
                          key={st}
                          type="button"
                          role="menuitem"
                          onClick={() => {
                            setActionsMenuOpen(false);
                            void handleMoveMatter(st, "Moved from Web thread menu");
                          }}
                          className={`flex items-center justify-between gap-2 rounded-[6px] px-2.5 py-1 text-left text-[12px] hover:bg-hover ${
                            active ? "bg-inset font-medium text-ink" : "text-ink-2"
                          }`}
                        >
                          <span>{meta.label}</span>
                          {active && <Check className="size-3 text-accent" />}
                        </button>
                      );
                    })}
                    <div className="my-0.5 h-px bg-line" />
                  </>
                )}
                <button
                  type="button"
                  role="menuitem"
                  onClick={() => {
                    setActionsMenuOpen(false);
                    triggerRefresh();
                  }}
                  className="flex items-center gap-2 rounded-[6px] px-2.5 py-1.5 text-left text-[12px] text-ink hover:bg-hover"
                >
                  <RefreshCw className={`size-3.5 text-ink-3 ${refreshing ? "animate-spin" : ""}`} />
                  刷新会话
                </button>
                {matter && !isMatterClosed && (
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      setActionsMenuOpen(false);
                      void handleMoveMatter("canceled", "Canceled from Web");
                    }}
                    className="flex items-center gap-2 rounded-[6px] px-2.5 py-1.5 text-left text-[12px] text-red hover:bg-red-tint"
                  >
                    <Ban className="size-3.5" />
                    取消事项
                  </button>
                )}
              </div>
            )}
          </div>

          <button
            type="button"
            title="本会话文件"
            aria-label="本会话文件"
            className="ws-icon"
            onClick={() => (showDock ? desk.hide() : desk.reveal())}
          >
            <Files size={16} />
          </button>
          <button
            type="button"
            aria-label="切换详情抽屉"
            aria-pressed={inspectorOpen}
            title="详情与运行态 (⌘I)"
            onClick={() => setInspectorOpen((v) => !v)}
            className={`ade-press inline-flex h-7 items-center justify-center gap-1.5 rounded-[7px] px-2 text-[12px] font-medium transition-colors ${
              inspectorOpen ? "bg-hover text-ink shadow-hairline" : "text-ink-3 hover:bg-hover hover:text-ink"
            }`}
          >
            <PanelRight className="size-3.5" />
            <span className="hidden @[500px]:inline">详情</span>
          </button>

          {onToggleExpand && (
            <button
              type="button"
              aria-label={expanded ? "显示侧栏列表" : "专注模式"}
              title={expanded ? "显示侧栏列表" : "专注模式"}
              onClick={onToggleExpand}
              className="ade-press hidden size-7 items-center justify-center rounded-[7px] text-ink-3 hover:bg-hover hover:text-ink lg:inline-flex"
            >
              {expanded ? <Minimize2 className="size-3.5" /> : <Maximize2 className="size-3.5" />}
            </button>
          )}
        </div>
      </header>

      <div className="session-stage flex min-h-0 flex-1 overflow-hidden">
        {menu && <SessionMenu {...menu} current={thread.id} docked={showDock||inspectorOpen}/>}
      {/* Main Split: Reading Flow + Collapsible Inspector Drawer (Default CLOSED) */}
      <div className="relative flex min-h-0 flex-1 overflow-hidden">
        <div
          inert={showDock && (desk.narrow || desk.state.wide)}
          className="ws-chat flex min-w-0 flex-1 flex-col overflow-hidden"
        >
          <div className="min-h-0 flex-1 overflow-y-auto px-5 py-6 sm:px-8">
            <div key={thread.id} className="ade-view-enter mx-auto w-full max-w-[780px] space-y-6">
              {showGoalCard && (
                <CollapsibleUserBubble
                  channel={sourceChannel}
                  actor={matter?.source_actor}
                  text={goalText}
                  align="full"
                />
              )}

              {desk.runs[0] && <RunFiles desk={desk} run={desk.runs[0]} />}
              {backgroundSnapshot && (
                <details className="rounded-[10px] border border-line bg-inset/45 px-3.5 py-2 text-[12px] text-ink-2">
                  <summary className="cursor-pointer select-none font-medium text-ink-3 transition-colors hover:text-ink">
                    已继承来源对话上下文快照（首轮冷启动自动注入，点击展开）
                  </summary>
                  <pre className="mt-2 max-h-60 overflow-y-auto whitespace-pre-wrap break-words border-t border-line/70 pt-2 font-sans text-[12px] leading-relaxed text-ink-2">
                    {backgroundSnapshot}
                  </pre>
                </details>
              )}

              <ThreadProgressTrail
                steps={detail.steps ?? []}
                runs={runs}
                timers={timers}
                agentLabel={thread.origin_mask_id || undefined}
                onCancelTimer={handleCancelTimer}
                onResumePlan={
                  matter && matter.state !== "done" && matter.state !== "canceled"
                    ? handleResumePlan
                    : undefined
                }
              />

              {timeline.length === 0 ? (
                <div className="flex flex-col items-center justify-center gap-2.5 rounded-card border border-dashed border-line px-6 py-12 text-center">
                  {thread.kind === "main" ? (
                    <>
                      <span className="inline-flex size-9 items-center justify-center rounded-[10px] bg-inset text-accent shadow-hairline">
                        <Sparkles className="size-4" />
                      </span>
                      <p className="text-[13.5px] font-medium text-ink">开始与主 Agent 对话</p>
                      <p className="max-w-md text-[12.5px] leading-relaxed text-ink-3">
                        日常问答直接在这里连续交流，不会自动创建事项或污染看板；需要长期跟进时点击右上角「转为事项」即可派生独立线程。
                      </p>
                    </>
                  ) : (
                    <>
                      <Terminal className="size-4 text-ink-3" />
                      <p className="text-[13px] text-ink-3">暂无消息记录，在下方输入指令即可开始。</p>
                    </>
                  )}
                </div>
              ) : (
                <div className="space-y-6">
                  {timeline.map((item, idx) => {
                    const isLatest = idx === timeline.length - 1;
                    if (item.kind === "step_run") {
                      return (
                        <AgentTurnCard
                          key={item.key}
                          run={item.run}
                          events={item.events}
                          nodes={nodes}
                          isLatest={isLatest}

                          onCopyResume={handleCopyResume}
                          onStopRun={(id) => void handleCancelRun(id)}
                          onOpenInspector={(tab) =>
                            tab === "files"
                              ? desk.open({ kind: "changes", source: runSource(item.run) })
                              : openInspectorAt(tab)
                          }
                        />
                      );
                    }
                    if (item.turn.origin === "system" && !item.turn.user_text.trim()) {
                      return (
                        <Milestone
                          key={item.key}
                          turn={item.turn}
                          historical={historical.has(item.turn.id)}
                          matters={spawnedMatters}
                          open={onOpenThread}
                        />
                      );
                    }
                    return (
                      <div key={item.key} className="space-y-3.5">
                        <CollapsibleUserBubble
                          channel={item.turn.source_channel}
                          actor={item.turn.source_actor}
                          seq={item.turn.seq}
                          text={item.turn.user_text}
                          attachments={item.turn.attachments}
                          onPreview={(a) =>
                            desk.open({
                              kind: "attachment",
                              doc: { name: a.name, id: a.artifact_id, size: a.size_bytes },
                            })
                          }
                          spaceId={effectiveSpaceId}
                          retryingArtifactId={
                            retryingArtKey?.startsWith(`${item.turn.id}:`)
                              ? retryingArtKey.slice(item.turn.id.length + 1)
                              : null
                          }
                          onRetryTranscribe={(artifactId) =>
                            void handleRetryTurnTranscribe(item.turn.id, artifactId)
                          }
                        />
                        {item.failedRuns.length > 0 && (
                          <HandoffDivider
                            failedRuns={item.failedRuns}
                            handoffReason={item.handoffReason}
                            onCopyResume={handleCopyResume}
                          />
                        )}
                        {item.primaryRun ? (
                          <AgentTurnCard
                            run={item.primaryRun}
                            events={item.events}
                            nodes={nodes}
                            isLatest={isLatest}

                            fallbackText={item.turn.assistant_text}
                            resumed={item.resumed}
                            onCopyResume={handleCopyResume}
                            onStopRun={(id) => void handleCancelRun(id)}
                            onOpenInspector={(tab) =>
                              tab === "files" && item.primaryRun
                                ? desk.open({ kind: "changes", source: runSource(item.primaryRun) })
                                : openInspectorAt(tab)
                            }
                          />
                        ) : item.turn.assistant_text ? (
                          <MarkdownText text={item.turn.assistant_text} />
                        ) : null}
                        {(spawnedByTurn.get(item.turn.id) ?? []).length > 0 && (
                          <div className="flex flex-col gap-1.5 pt-0.5">
                            {(spawnedByTurn.get(item.turn.id) ?? []).map((sm) => (
                              <button
                                key={sm.id}
                                type="button"
                                onClick={() => sm.thread_id && onOpenThread?.(sm.thread_id)}
                                className="ade-press flex w-full max-w-lg items-center justify-between gap-3 rounded-[10px] border border-line bg-inset/65 px-3 py-2 text-left text-[12px] transition-colors hover:border-line-strong hover:bg-hover/70"
                              >
                                <span className="flex min-w-0 items-center gap-2">
                                  <MatterStateInline
                                    state={sm.state}
                                    hasActiveRun={activeStates(sm).includes("running")}
                                    className="text-[11px]"
                                  />
                                  <span className="truncate font-medium text-ink">{sm.title}</span>
                                </span>
                                <span className="inline-flex shrink-0 items-center gap-0.5 text-[11px] font-medium text-accent">
                                  <span>打开事项</span>
                                  <ArrowUpRight className="size-3" />
                                </span>
                              </button>
                            ))}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              )}

              {unpinnedSpawned.length > 0 && (
                <div className="space-y-1.5">
                  <div className="text-[11px] font-medium text-ink-3">从当前对话派生的事项</div>
                  <div className="flex flex-col gap-1.5">
                    {unpinnedSpawned.map((sm) => (
                      <button
                        key={sm.id}
                        type="button"
                        onClick={() => sm.thread_id && onOpenThread?.(sm.thread_id)}
                        className="ade-press flex w-full max-w-lg items-center justify-between gap-3 rounded-[10px] border border-line bg-inset/65 px-3 py-2 text-left text-[12px] transition-colors hover:border-line-strong hover:bg-hover/70"
                      >
                        <span className="flex min-w-0 items-center gap-2">
                          <MatterStateInline
                            state={sm.state}
                            hasActiveRun={activeStates(sm).includes("running")}
                            className="text-[11px]"
                          />
                          <span className="truncate font-medium text-ink">{sm.title}</span>
                        </span>
                        <span className="inline-flex shrink-0 items-center gap-0.5 text-[11px] font-medium text-accent">
                          <span>打开事项</span>
                          <ArrowUpRight className="size-3" />
                        </span>
                      </button>
                    ))}
                  </div>
                </div>
              )}

              <Decisions
                gates={detail?.gates ?? []}
                runs={runs}
                matter={matter}
                refresh={async () => {
                  await Promise.all([loadDetail(), onGlobalRefresh()]);
                }}
                onNotice={onNotify}
              />
              {matter?.state === "verifying" && !hasActiveRun && openGates.length === 0 && (
                <Acceptance
                  key={matter.id}
                  matter={matter}
                  runs={runs}
                  move={(state,reason) => handleMoveMatter(state,reason,true)}
                  files={desk.reveal}
                />
              )}
              <div ref={scrollEndRef} />
            </div>
          </div>

          {waiting && (
            <div className="approval-hold">
              <Lock size={14} />
              审批期间可以保留草稿，暂时无法发送。
            </div>
          )}
          {/* Bottom Composer or Closed Notice */}
          <div className="shrink-0 px-5 pt-2 pb-4 sm:px-8">
            <div className="mx-auto w-full max-w-[780px]">
              {readOnlyBanner ? (
                <div className="flex items-center justify-between gap-3 rounded-[11px] border border-line bg-inset/70 px-4 py-2.5 text-[12.5px] text-ink-2">
                  <span>{readOnlyBanner}</span>
                  {matter && isMatterClosed && (
                    <Button
                      variant="secondary"
                      size="xs"
                      onClick={() => void handleMoveMatter("active", "Reopened from Web")}
                    >
                      重新打开
                    </Button>
                  )}
                  {!matter && isThreadArchived && (
                    <Button variant="secondary" size="xs" onClick={() => void handleToggleArchive()}>
                      取消归档
                    </Button>
                  )}
                </div>
              ) : (
                <div className="space-y-2">
                  {inboxItems.length > 0 && (
                    <div className="rounded-[10px] border border-line bg-inset/65 px-3 py-2 text-[12px]">
                      <div className="mb-1.5 flex items-center justify-between gap-2">
                        <span className="font-medium text-ink-2">
                          排队待处理（{inboxItems.length} 条，本轮结束后自动合并发送）
                        </span>
                        <button
                          type="button"
                          onClick={() => void handleCancelInbox()}
                          className="text-[11px] text-ink-3 hover:text-red"
                        >
                          清空队列
                        </button>
                      </div>
                      <div className="space-y-1">
                        {inboxItems.map((it, idx) => (
                          <div
                            key={it.id}
                            className="flex items-center justify-between gap-2 rounded-[6px] bg-surface/70 px-2 py-1 text-[11.5px] text-ink-2"
                          >
                            <span className="min-w-0 truncate">
                              <span className="mr-1.5 font-mono text-ink-3">{idx + 1}.</span>
                              {it.prompt || "（仅附件）"}
                              {it.attachments && it.attachments.length > 0 && (
                                <span className="ml-1.5 text-ink-3">
                                  · {summarizeAttachmentBadge(it.attachments)}
                                </span>
                              )}
                            </span>
                            <button
                              type="button"
                              title="移除该排队消息"
                              onClick={() => void handleCancelInbox(it.id)}
                              className="shrink-0 text-ink-3 hover:text-red"
                            >
                              <X className="size-3" />
                            </button>
                          </div>
                        ))}
                      </div>
                    </div>
                  )}
                  <div className="ade-composer">
                    {showRepoEditor && (
                      <div className="ade-drawer-in grid grid-cols-1 gap-2 border-b border-line bg-inset/40 px-3 py-2 sm:grid-cols-[1fr_120px_auto]">
                        <input
                          type="text"
                          value={repoDir}
                          onChange={(e) => setRepoDir(e.target.value)}
                          placeholder="仓库 / 工作目录路径（可选）"
                          className="ade-input h-7 py-1 font-mono text-[11.5px]"
                        />
                        <input
                          type="text"
                          value={baseRef}
                          onChange={(e) => setBaseRef(e.target.value)}
                          placeholder="main"
                          className="ade-input h-7 py-1 font-mono text-[11.5px]"
                        />
                        <button
                          type="button"
                          onClick={() => setShowRepoEditor(false)}
                          className="inline-flex size-7 items-center justify-center rounded-control text-ink-3 hover:bg-hover hover:text-ink"
                        >
                          <X className="size-3.5" />
                        </button>
                      </div>
                    )}

                    <div className="px-3.5 pt-2.5 pb-1.5">
                      {richPasteUndo && (
                        <RichPasteBanner
                          onUndo={() => {
                            const u = richPasteUndo;
                            setPrompt(u.previous.slice(0, u.start) + u.plain + u.previous.slice(u.end));
                            setRichPasteUndo(null);
                          }}
                          onDismiss={() => setRichPasteUndo(null)}
                        />
                      )}
                      {mdBarOpen && !recording && (
                        <MarkdownComposerBar
                          mode={mdMode}
                          onModeChange={setMdMode}
                          onFormat={(action) =>
                            applyMarkdownFormat(promptInputRef.current, prompt, action, setPrompt)
                          }
                          onExpand={() => setMdExpanded(true)}
                        />
                      )}
                      <AttachmentTray
                        items={composerAttachments.items}
                        onRemove={composerAttachments.removeItem}
                        onRetry={(id) => composerAttachments.retryItem(id)}
                        onRetryTranscribe={(item) => void handleRetryDraftTranscribe(item)}
                      />
                      <input
                        ref={fileInputRef}
                        type="file"
                        multiple
                        className="hidden"
                        onChange={(e) => {
                          if (e.target.files?.length) {
                            composerAttachments.addFiles(e.target.files);
                          }
                          e.target.value = "";
                        }}
                      />
                      {recording ? (
                        <VoiceRecorderBar
                          onCancel={() => setRecording(false)}
                          onComplete={handleVoiceRecorded}
                          onError={(msg) => onNotify("error", msg)}
                        />
                      ) : mdBarOpen && mdMode === "preview" ? (
                        <div className="max-h-40 min-h-[48px] overflow-y-auto px-0.5 py-0.5 text-[13px]">
                          {prompt.trim() ? (
                            <MarkdownText text={prompt} />
                          ) : (
                            <span className="text-[12.5px] text-ink-3">暂无可预览内容</span>
                          )}
                        </div>
                      ) : (
                        <textarea
                          ref={promptInputRef}
                          rows={2}
                          value={prompt}
                          disabled={busyAction}
                          onChange={(e) => {
                            setPrompt(e.target.value);
                            if (richPasteUndo) setRichPasteUndo(null);
                          }}
                          onPaste={handleComposerPaste}
                          onKeyDown={(e) => {
                            if ((e.metaKey || e.ctrlKey) && e.key === "Enter" && !isImeComposing(e)) {
                              e.preventDefault();
                              void handleSendTurn();
                            }
                          }}
                          placeholder="输入消息，支持粘贴或拖拽图片与文件… (⌘↵)"
                          className="w-full resize-none bg-transparent text-[13px] leading-relaxed text-ink placeholder:text-ink-3 focus:outline-none"
                        />
                      )}
                    </div>

                    <div className="flex flex-wrap items-center justify-between gap-2 border-t border-line/70 px-2.5 py-1.5">
                      <div className="flex flex-wrap items-center gap-1">
                        <button
                          type="button"
                          disabled={busyAction || recording}
                          onClick={() => fileInputRef.current?.click()}
                          title="添加图片或文件"
                          aria-label="添加图片或文件"
                          className="ade-press inline-flex size-7 items-center justify-center rounded-full text-ink-3 hover:bg-hover hover:text-ink disabled:opacity-40"
                        >
                          <Paperclip className="size-3.5" />
                        </button>
                        <VoiceRecorderTrigger
                          size="sm"
                          disabled={busyAction || recording}
                          onStart={() => setRecording(true)}
                        />
                        <MarkdownToolbarToggle
                          size="sm"
                          open={mdBarOpen}
                          disabled={busyAction || recording}
                          onToggle={handleToggleMdBar}
                        />
                        <AgentControlBar
                          nodes={nodes}
                          value={effectiveAgent}
                          onChange={setAgent}
                          menuDirection="up"
                          disabled={busyAction}
                        />
                        <span className="mx-0.5 hidden h-4 w-px bg-line sm:inline-block" />
                        <button
                          type="button"
                          onClick={() => setShowRepoEditor((v) => !v)}
                          className={`ade-press inline-flex h-7 items-center gap-1 rounded-full px-2 text-[11.5px] font-medium ${
                            repoDir.trim() || showRepoEditor
                              ? "bg-accent-tint text-accent"
                              : "text-ink-3 hover:bg-hover hover:text-ink"
                          }`}
                        >
                          <FolderGit2 className="size-3.5" />
                          <span className="max-w-24 truncate">
                            {repoDir.trim() ? repoDir.trim().split("/").pop() || "Repo" : "Repo"}
                          </span>
                        </button>
                        <button
                          type="button"
                          onClick={() => setReadOnly((v) => !v)}
                          className={`ade-press inline-flex h-7 items-center gap-1 rounded-full px-2 text-[11.5px] font-medium ${
                            readOnly
                              ? "bg-orange-tint text-orange"
                              : "text-ink-3 hover:bg-hover hover:text-ink"
                          }`}
                        >
                          <Lock className="size-3" />
                          <span>只读</span>
                        </button>
                      </div>

                      <div className="ml-auto flex items-center gap-1.5">
                        {hasActiveRun && (
                          <Button
                            variant="secondary"
                            size="xs"
                            disabled={!canSendTurn}
                            onClick={() => void handleSendTurn(true)}
                            title="取消当前正在执行的轮次，并立即执行这条新消息"
                          >
                            打断执行
                          </Button>
                        )}
                        <Button
                          variant="primary"
                          size="xs"
                          className="group"
                          disabled={!canSendTurn}
                          onClick={() => void handleSendTurn(false)}
                        >
                          <ArrowUp className="size-3.5 transition-transform duration-200 ease-[cubic-bezier(0.23,1,0.32,1)] group-hover:-translate-y-0.5" />
                          {hasActiveRun ? "加入队列" : "发送"}
                        </Button>
                      </div>
                    </div>
                  </div>
                </div>
              )}
            </div>
          </div>
        </div>

        {showDock && <Dock desk={desk} key={desk.id} />}
        <SessionInspectorDrawer
          open={inspectorOpen}
          tab={inspectorTab}
          onTabChange={setInspectorTab}
          onClose={() => setInspectorOpen(false)}
          thread={thread}
          matter={matter}
          bindings={bindings}
          runs={runs}
          events={allEvents}
          selectedRunId={selectedRunId}
          onSelectRun={setSelectedRunId}
          transcript={transcript}
          onReloadTranscript={(id) => void loadTranscript(id)}
          onRollback={handleRollback}
          onPrepareMerge={handlePrepareMerge}
          onRequestDesignConfirm={handleRequestDesignConfirm}
          onCompleteMatter={(summary) => handleMoveMatter("done", summary || "Completed from Web")}
          onUpdatePack={handleUpdateContextPack}
          onCopyResume={handleCopyResume}
        />
      </div>

      </div>
      {/* Promote Thread to Matter Modal */}
      {promoteOpen && (
        <div
          className="fixed inset-0 z-50 flex items-center justify-center bg-black/45 p-4 backdrop-blur-[2px]"
          onClick={() => !promoting && setPromoteOpen(false)}
        >
          <div
            className="ade-card w-full max-w-md space-y-3.5 bg-surface p-5 shadow-overlay"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between gap-2">
              <h2 className="text-[14.5px] font-semibold text-ink">转为可追踪事项</h2>
              <button
                type="button"
                aria-label="关闭"
                onClick={() => setPromoteOpen(false)}
                className="inline-flex size-7 items-center justify-center rounded-[7px] text-ink-3 hover:bg-hover hover:text-ink"
              >
                <X className="size-4" />
              </button>
            </div>
            <p className="text-[12.5px] leading-relaxed text-ink-3">
              {thread.kind === "main"
                ? "主对话会派生一条新的独立事项线程，主对话本身的连续上下文不受影响。"
                : "事项会进入「事项看板」和「聚焦」列表，支持拖拽流转状态、Step 编排与交付验收。"}
            </p>
            <input
              type="text"
              autoFocus
              value={promoteTitle}
              onChange={(e) => setPromoteTitle(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && promoteTitle.trim() && !isImeComposing(e)) {
                  e.preventDefault();
                  void handleConfirmPromote();
                }
              }}
              placeholder="输入事项标题，例如：排查 Redis 内存告警"
              className="ade-input w-full text-[13px]"
            />
            {thread.kind === "topic" && (
              <label className="flex cursor-pointer items-start gap-2 text-[12px] text-ink-2">
                <input
                  type="checkbox"
                  checked={promoteFork}
                  onChange={(e) => setPromoteFork(e.target.checked)}
                  className="mt-0.5 rounded border-line"
                />
                <span>
                  保留当前对话主线，派生独立事项线程
                  {bindings.length > 0 ? "（推荐：避免占用该渠道 Bot 的常驻私聊）" : ""}
                </span>
              </label>
            )}
            <div className="flex items-center justify-end gap-2 pt-1">
              <Button variant="secondary" size="sm" disabled={promoting} onClick={() => setPromoteOpen(false)}>
                取消
              </Button>
              <Button
                variant="primary"
                size="sm"
                disabled={promoting || !promoteTitle.trim()}
                onClick={() => void handleConfirmPromote()}
              >
                {promoting ? "创建中…" : "创建事项"}
              </Button>
            </div>
          </div>
        </div>
      )}

      <ExpandedMarkdownModal
        open={mdExpanded}
        value={prompt}
        mode={mdMode}
        placeholder="支持 Markdown、代码块与表格…"
        attachmentCount={composerAttachments.items.length}
        canSend={canSendTurn}
        onModeChange={setMdMode}
        onChange={setPrompt}
        onClose={() => setMdExpanded(false)}
        onSend={() => void handleSendTurn(false)}
      />

      {pendingClose && matter && (
        <ClosingDialog
          matter={matter}
          actionLabel={getMatterStateMeta(pendingClose.nextState).label}
          busy={closingBusy}
          onCancel={() => {
            if (!closingBusy) setPendingClose(null);
          }}
          onConfirm={() => void handleMoveMatter(pendingClose.nextState, pendingClose.reason, true)}
        />
      )}

      {pendingStopRunId && (
        <dialog
          className="lw-modal"
          ref={(el) => {
            if (el && !el.open) el.showModal();
          }}
          onCancel={(e) => {
            if (closingBusy) e.preventDefault();
            else setPendingStopRunId(null);
          }}
        >
          <h2>确认停止这次执行？</h2>
          <p>将撤销本次执行的未决审批，保留事项和其他执行。如果队列中还有待发消息，停止后排队消息可能继续执行。</p>
          <div className="lw-row lw-modal-actions">
            <button
              type="button"
              className="lw-sub"
              disabled={closingBusy}
              onClick={() => setPendingStopRunId(null)}
            >
              继续执行
            </button>
            <button
              type="button"
              className="lw-cta"
              disabled={closingBusy}
              onClick={() => void confirmCancelRun()}
            >
              {closingBusy ? "正在停止…" : "确认只停止运行"}
            </button>
          </div>
        </dialog>
      )}
    </div>
  );
}
