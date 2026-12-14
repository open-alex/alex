import {closedMessage,running} from "../lib/workStatus";
import { followUpTurn, recordView, type ViewedTurn } from "../lib/viewedTurn";
import { ExecutionLine, deskState, executionLabel } from "../components/ade/ExecutionLine";
import { sessionUsage } from "../lib/cacheUsage";
import GoalImport from "./GoalImport";
import { useWorkspace, runSource } from "../components/workspace/session";
import { SessionInfo, Schedule } from "../components/workspace/SessionInfo";
import { SessionMenu } from "../components/workspace/SessionMenu";
import { LiveWork, RelatedTask, StatusStrip } from "../components/workspace/LiveWork";
import { RunFiles } from "../components/workspace/Review";
import { Files, PanelRight, Activity, Layers, MessagesSquare, GitFork } from "lucide-react";
import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  AlertTriangle,
  Archive,
  ArrowUp,
  Check,
  ChevronDown,
  ChevronRight,
  Clock,
  Folder,
  Lock,
  Menu,
  PanelLeft,
  Pencil,
  Plus,
  Sparkles,
  X,
} from "lucide-react";
import {
  api,
  ApiError,
  artifactDownloadUrl,
  type ChannelInstanceDTO,
  type EventDTO,
  type FrontDeskStreamItemDTO,
  type Goal,
  type InboxPage,
  type GateDTO,
  type InputAttachmentDTO,
  type LiveWorkSummaryDTO,
  type MatterDTO,
  type MoveMatterRequest,
  type NodeDTO,
  type ProjectDTO,
  type RepoAccessMode,
  type RepositoryDTO,
  type RunDTO,
  type ScheduledTimerDTO,
  type SpaceDTO,
  type ThreadDetailResponse,
  type TriageTrace,
  type TurnDTO,
  type TurnTriageMeta,
} from "../api/client";
import { AgentTurnCard } from "../components/ade/AgentTurnCard";
import { Decisions, Acceptance } from "../components/ade/GateCard";
import { DispatchControl } from "../components/workspace/DispatchControl";
import { useMatterPresence } from "../lib/decisionNotices";
import { Attention, historicalMilestones, Milestone, SpawnedHandoffGroup } from "../components/workspace/Attention";
import { matterStatus, streamStatus, nextWakeupText } from "../lib/decisions";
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
  formatByteSize,
  summarizeAttachmentBadge,
  type DraftAttachmentItem,
  useComposerAttachments,
} from "../components/ade/useComposerAttachments";
import { NodeIcon } from "../components/ade/NodeIcon";
import { RepoKindIcon } from "../components/ade/RepoKindIcon";
import { SpaceSwitcher } from "../components/ade/SpaceSwitcher";
import { isActiveRunState } from "../components/ade/StatusPills";
import { ThreadProgressTrail } from "../components/ade/ThreadProgressTrail";
import { isImeComposing } from "../lib/keyboard";
import { formatSpaceNodeSummary, getSpaceToneStyle } from "../lib/spaces";
import {
  extractDisjointRepoNodes,
  repoAccessLabel,
  repoVerifyAllows,
  resolveNodeDisplayName,
} from "../lib/topology";
import type { SpaceDetailTab } from "./SpacesManagerView";

const Dock = lazy(() => import("../components/workspace/Dock"));
interface FrontDeskWorkspaceProps {
  matters: MatterDTO[];
  spaceId: string;
  spaces: SpaceDTO[];
  activeSpace?: SpaceDTO;
  /** "frontdesk" or a specific stream thread ID */
  targetId: string;
  mainThreadId: string | null;
  conversations:import("../api/client").ThreadDTO[];
  links:InboxPage["links"];
  sources:(matter:string)=>void;
  streams: FrontDeskStreamItemDTO[];
  activityStreams: FrontDeskStreamItemDTO[];
  nodes: NodeDTO[];
  gates: GateDTO[];
  channels?: ChannelInstanceDTO[];
  refreshToken: number;
  structuralRevision?: number;
  drafts: Record<string, string>;
  onDraftChange: (key: string, value: React.SetStateAction<string>) => void;
  onGoals: () => void;
  onOpenGoal?: (goalId?: string) => void;
  onOpenBoard?: () => void;
  onOpenInbox?: () => void;
  onOpenIntegrations?: () => void;
  onSelectFrontDesk: () => void;
  onSelectStream: (streamId: string) => void;
  onSelectSpace: (spaceId: string) => void;
  onOpenCreateSpace: () => void;
  onOpenManageSpace: (spaceId?: string, tab?: SpaceDetailTab) => void;
  onOpenSettingsTriage: () => void;
  onOpenMobileRail: () => void;
  showSidebarToggle?: boolean;
  onExpandSidebar?: () => void;
  onRefreshStreams: () => Promise<void>;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

function parseTriageMeta(raw?: string): TurnTriageMeta | null {
  if (!raw || !raw.trim()) return null;
  try {
    return JSON.parse(raw) as TurnTriageMeta;
  } catch {
    return null;
  }
}

function formatSenderBadge(
  turn: TurnDTO,
  channelBySource: Map<string, ChannelInstanceDTO>,
  spaceById: Map<string, SpaceDTO>,
  fallbackTone?: string,
): { label: string; pillClass: string } {
  const src = (turn.source_channel || "").trim();
  const rawActor = (turn.source_actor || "").trim();
  const isOpaqueID = /^(ou_|on_|oc_|cli_|user_)[A-Za-z0-9_-]{6,}$/.test(rawActor);
  const actorLabel = rawActor && !isOpaqueID ? rawActor : "我";

  if (turn.origin === "system" && src === "permission_gate") {
    return {
      label: "系统 · 权限审批结果",
      pillClass: "border border-line bg-inset text-ink-2",
    };
  }
  if (!src || src === "web" || src === "frontdesk") {
    return {
      label: `Web · ${actorLabel}`,
      pillClass: "border border-line bg-surface text-ink-3",
    };
  }
  const inst = channelBySource.get(src);
  const platform = src.startsWith("feishu") ? "飞书" : inst?.plugin_id || src.split(":")[0] || "外部";
  let channelTitle = inst?.display_name || src;
  // Strip trailing " · BotName" so user bubble shows the channel/account rather than the Bot identity.
  if (channelTitle.includes("·")) {
    channelTitle = channelTitle.split("·")[0].trim() || channelTitle;
  }
  const cfgSpace = typeof inst?.config?.default_space_id === "string" ? inst.config.default_space_id.trim() : "";
  const matchedSpace = cfgSpace ? spaceById.get(cfgSpace) : undefined;
  const toneStyle = getSpaceToneStyle(matchedSpace?.tone ?? fallbackTone);
  return {
    label: `${platform} · ${channelTitle} · ${actorLabel}`,
    pillClass: toneStyle.pillClass,
  };
}

function formatTurnClock(iso?: string): string {
  if (!iso) return "";
  try {
    return new Date(iso).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  } catch {
    return "";
  }
}

export default function FrontDeskWorkspace({
  matters,
  spaceId,
  spaces,
  activeSpace,
  targetId,
  mainThreadId,
  streams,
  activityStreams,conversations,links,sources,
  nodes,
  gates,
  channels = [],
  refreshToken,
  structuralRevision = 0,
  drafts,
  onDraftChange,
  onGoals,
  onOpenGoal,
  onOpenBoard,
  onOpenInbox,
  onOpenIntegrations,
  onSelectFrontDesk,
  onSelectStream,
  onSelectSpace,
  onOpenCreateSpace,
  onOpenManageSpace,
  onOpenSettingsTriage,
  onOpenMobileRail,
  showSidebarToggle = false,
  onExpandSidebar,
  onRefreshStreams,
  onNotify,
}: FrontDeskWorkspaceProps) {
  const [importSpace, setImportSpace] = useState("");
  const isFrontDesk = targetId === "frontdesk";
  const effectiveThreadId = isFrontDesk ? mainThreadId : targetId;
  const draftKey = isFrontDesk ? `frontdesk:${spaceId || "default"}` : targetId;

  const [loaded, setDetail] = useState<ThreadDetailResponse | null>(null);
  const detail =
    loaded?.thread.space_id === spaceId &&
    (isFrontDesk ? loaded.thread.kind === "main" : loaded.thread.id === targetId)
      ? loaded
      : null;
  const viewed = useRef<ViewedTurn | null>(null);
  useEffect(() => {
    viewed.current = recordView(viewed.current, spaceId, targetId, detail, Date.now());
  }, [detail, spaceId, targetId]);
  const requestId = useRef(0);
  const activeTarget = useRef(draftKey);
  useEffect(() => {
    activeTarget.current = draftKey;
  }, [draftKey]);
  const [info, setInfo] = useState("会话");
  const [timers, setTimers] = useState<ScheduledTimerDTO[]>([]);
  const [loading, setLoading] = useState(false);
  const [blockedDispatch, setBlockedDispatch] = useState<{ key: string; message: string } | null>(null);
  const [sending, setSending] = useState(false);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [mentionOpen, setMentionOpen] = useState(false);
  const [summarizingTitle, setSummarizingTitle] = useState(false);
  const [archiving, setArchiving] = useState(false);
  const [pendingStopRunId, setPendingStopRunId] = useState<string | null>(null);
  const [stoppingRun, setStoppingRun] = useState(false);
  const [movingMatter, setMovingMatter] = useState(false);
  const [recentAcceptedMatterId, setRecentAcceptedMatterId] = useState("");
  const [pendingSend, setPendingSend] = useState<{
    text: string;
    attachments?: InputAttachmentDTO[];
    targetKey: string;
    isFrontDesk: boolean;
    createdAt: string;
  } | null>(null);
  const [dragActive, setDragActive] = useState(false);
  const [recording, setRecording] = useState(false);
  const [mdBarOpen, setMdBarOpen] = useState(false);
  const [mdMode, setMdMode] = useState<"edit" | "preview">("edit");
  const [mdExpanded, setMdExpanded] = useState(false);
  const [richPasteUndo, setRichPasteUndo] = useState<{ previous: string; plain: string; start: number; end: number } | null>(null);
  const [retryingArtKey, setRetryingArtKey] = useState<string | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const dragDepthRef = useRef(0);
  const draftRef = useRef("");
  const attachmentSpaceId = detail?.thread?.space_id || activeSpace?.id || spaceId || "";
  const composerAttachments = useComposerAttachments(draftKey, attachmentSpaceId, onNotify);
  const [routeTargetId, setRouteTargetId] = useState<string | null>(null);
  const [reassignOpenTurnId, setReassignOpenTurnId] = useState<string | null>(null);
  const [lastTrace, setLastTrace] = useState<TriageTrace | null>(null);
  const [spaceProjects, setSpaceProjects] = useState<ProjectDTO[]>([]);
  const [spaceRepos, setSpaceRepos] = useState<RepositoryDTO[]>([]);
  const [liveWork, setLiveWork] = useState<LiveWorkSummaryDTO | null>(null);
  const [spaceGoals, setSpaceGoals] = useState<Goal[]>([]);
  const [liveWorkOpen, setLiveWorkOpen] = useState<boolean>(() => {
    try {
      return window.sessionStorage.getItem("alex.livework.closed") !== "1";
    } catch {
      return true;
    }
  });
  const [liveWorkOverlay, setLiveWorkOverlay] = useState(false);

  useEffect(() => {
    if (!spaceId) return;
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      void api
        .getSpaceLiveWork(spaceId, effectiveThreadId || undefined, controller.signal)
        .then((res) => {
          if (!controller.signal.aborted) setLiveWork(res);
        })
        .catch(() => {
          // non-blocking sidebar summary
        });
      void api
        .goals(spaceId)
        .then((rows) => {
          if (!controller.signal.aborted) setSpaceGoals(rows);
        })
        .catch(() => {
          // non-blocking goal links
        });
    }, 220);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [spaceId, effectiveThreadId, structuralRevision]);

  const toggleLiveWork = useCallback(
    (next?: boolean) => {
      const narrowViewport = window.matchMedia("(max-width: 1119px)").matches;
      if (narrowViewport) {
        setLiveWorkOverlay((prev) => (typeof next === "boolean" ? next : !prev));
        return;
      }
      setLiveWorkOpen((prev) => {
        const val = typeof next === "boolean" ? next : !prev;
        try {
          window.sessionStorage.setItem("alex.livework.closed", val ? "0" : "1");
        } catch {
          // ignore
        }
        return val;
      });
    },
    [],
  );
  const [selectedProjectId, setSelectedProjectId] = useState<string | null>(null);
  const [selectedRepoIds, setSelectedRepoIds] = useState<string[]>([]);
  const [repoAccessMode, setRepoAccessMode] = useState<RepoAccessMode>("read_write");
  const [anchorOpen, setAnchorOpen] = useState(false);
  const [disjointState, setDisjointState] = useState<{
    prompt: string;
    repoNodes: Record<string, string[]>;
    showRaw: boolean;
  } | null>(null);
  const [splittingDisjoint, setSplittingDisjoint] = useState(false);

  const scrollRef = useRef<HTMLDivElement | null>(null);
  const inputRef = useRef<HTMLTextAreaElement | null>(null);
  const anchorContainerRef = useRef<HTMLDivElement | null>(null);

  const streamMap = useMemo(() => {
    const m = new Map<string, FrontDeskStreamItemDTO>();
    for (const s of streams) m.set(s.id, s);
    return m;
  }, [streams]);

  const parentThreadId = useMemo(() => {
    if (isFrontDesk) return "";
    const fromMatter = (detail?.matter?.origin_thread_id || "").trim();
    const fromStream = (effectiveThreadId ? streamMap.get(effectiveThreadId)?.origin_thread_id || "" : "").trim();
    const pid = fromMatter || fromStream;
    return pid && pid !== effectiveThreadId ? pid : "";
  }, [isFrontDesk, detail?.matter?.origin_thread_id, streamMap, effectiveThreadId]);

  const parentStreamInfo = useMemo(() => {
    if (!parentThreadId) return null;
    if (parentThreadId === mainThreadId) {
      return { id: "frontdesk", title: activeSpace ? `${activeSpace.name} · 主对话` : "Alex 总台" };
    }
    const found = streamMap.get(parentThreadId);
    return { id: parentThreadId, title: found?.title || "父会话" };
  }, [parentThreadId, mainThreadId, activeSpace, streamMap]);

  const childStreams = useMemo(() => {
    if (!effectiveThreadId || isFrontDesk) return [];
    return streams.filter((s) => (s.origin_thread_id || "").trim() === effectiveThreadId);
  }, [streams, effectiveThreadId, isFrontDesk]);

  const activeDescendantCount = useMemo(() => {
    if (!effectiveThreadId || isFrontDesk) return 0;
    const byParent = new Map<string, FrontDeskStreamItemDTO[]>();
    for (const s of streams) {
      const pid = (s.origin_thread_id || "").trim();
      if (!pid) continue;
      const list = byParent.get(pid);
      if (list) list.push(s);
      else byParent.set(pid, [s]);
    }
    const seen = new Set<string>([effectiveThreadId]);
    const queue = [effectiveThreadId];
    let count = 0;
    while (queue.length > 0) {
      const cur = queue.shift()!;
      for (const ch of byParent.get(cur) || []) {
        if (seen.has(ch.id)) continue;
        seen.add(ch.id);
        queue.push(ch.id);
        if (ch.group !== "archived") count++;
      }
    }
    return count;
  }, [streams, effectiveThreadId, isFrontDesk]);

  const channelBySource = useMemo(() => {
    const m = new Map<string, ChannelInstanceDTO>();
    for (const c of channels) {
      if (c.source_channel) m.set(c.source_channel, c);
    }
    return m;
  }, [channels]);

  const spaceById = useMemo(() => {
    const m = new Map<string, SpaceDTO>();
    for (const sp of spaces) m.set(sp.id, sp);
    return m;
  }, [spaces]);

  const nodeMap = useMemo(() => {
    const m = new Map<string, NodeDTO>();
    for (const n of nodes) m.set(n.id, n);
    return m;
  }, [nodes]);

  const projectMap = useMemo(() => {
    const m = new Map<string, ProjectDTO>();
    for (const p of spaceProjects) m.set(p.id, p);
    return m;
  }, [spaceProjects]);

  const repoMap = useMemo(() => {
    const m = new Map<string, RepositoryDTO>();
    for (const r of spaceRepos) m.set(r.id, r);
    return m;
  }, [spaceRepos]);

  const selectedProject = selectedProjectId ? projectMap.get(selectedProjectId) ?? null : null;

  const aliasByRepoId = useMemo(() => {
    const m = new Map<string, string>();
    if (selectedProject) {
      for (const link of selectedProject.repositories ?? []) {
        if (link.alias) m.set(link.repository_id, link.alias);
      }
    }
    return m;
  }, [selectedProject]);

  const orderedSpaceRepos = useMemo(() => {
    if (!selectedProject) return spaceRepos;
    const linkedOrder = new Map<string, number>();
    (selectedProject.repositories ?? []).forEach((link, idx) => {
      linkedOrder.set(link.repository_id, link.is_primary ? -1 : idx);
    });
    return [...spaceRepos].sort((a, b) => {
      const la = linkedOrder.has(a.id) ? linkedOrder.get(a.id)! : 10_000;
      const lb = linkedOrder.has(b.id) ? linkedOrder.get(b.id)! : 10_000;
      if (la !== lb) return la - lb;
      return (a.name || a.slug).localeCompare(b.name || b.slug);
    });
  }, [spaceRepos, selectedProject]);

  const hasTopologyAnchors = spaceProjects.length > 0 || spaceRepos.length > 0;

  const activeStreams = useMemo(
    () => streams.filter((s) => s.space_id === spaceId && s.group !== "archived"),
    [streams, spaceId],
  );

  const currentStream = !isFrontDesk ? streamMap.get(targetId) ?? null : null;
  const draft = drafts[draftKey] ?? "";
  draftRef.current = draft;
  const mention = mentionOpen ? draft.match(/(?:^|\s)@([^@\s]*)$/u) : null;
  const mentionQuery = mention?.[1].toLowerCase() ?? "";
  const mentionTargets = mention
    ? activeStreams.filter((s) => s.title.toLowerCase().includes(mentionQuery)).slice(0, 8)
    : [];

  const appendTranscriptToDraft = useCallback(
    (targetDraftKey: string, text: string) => {
      const clean = text.trim();
      if (!clean) return;
      const cur = draftRef.current;
      onDraftChange(targetDraftKey, cur.trim() ? `${cur.trimEnd()}\n${clean}` : clean);
      inputRef.current?.focus();
    },
    [onDraftChange],
  );

  const handleVoiceRecorded = useCallback(
    (file: File, durationMs: number) => {
      setRecording(false);
      const targetDraftKey = draftKey;
      composerAttachments.addFiles([file], {
        origin: "web_mic",
        durationMs,
        transcribe: true,
        onUploaded: (att) => {
          const tr = att.transcript;
          if (tr?.status === "ready" && tr.text) {
            appendTranscriptToDraft(targetDraftKey, tr.text);
          } else if (tr?.status === "unavailable") {
            onNotify("info", "未配置语音识别服务，已保留原音频附件，可在「设置 → 语音与多媒体」开启");
          } else if (tr?.status === "failed") {
            onNotify("error", tr.error || "语音转写失败，已保留原音频并支持重试");
          }
        },
      });
    },
    [appendTranscriptToDraft, composerAttachments, draftKey, onNotify],
  );

  const handleRetryDraftTranscribe = useCallback(
    async (item: DraftAttachmentItem) => {
      if (!item.attachment) return;
      composerAttachments.replaceAttachmentMeta(item.localId, { status: "transcribing" });
      try {
        const meta = await api.transcribeArtifact(
          item.attachment.artifact_id,
          attachmentSpaceId,
          item.durationMs,
        );
        composerAttachments.replaceAttachmentMeta(item.localId, {
          status: "ready",
          attachment: { ...item.attachment, transcript: meta },
        });
        if (meta.status === "ready" && meta.text) {
          appendTranscriptToDraft(draftKey, meta.text);
          onNotify("success", "语音转写完成，已填入输入框");
        } else {
          onNotify("error", meta.error || "语音转写未成功");
        }
      } catch (err) {
        composerAttachments.replaceAttachmentMeta(item.localId, { status: "ready" });
        onNotify("error", err instanceof Error ? err.message : "重试转写失败");
      }
    },
    [appendTranscriptToDraft, attachmentSpaceId, composerAttachments, draftKey, onNotify],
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

  const loadDetail = useCallback(async () => {
    if (activeTarget.current !== draftKey || (!effectiveThreadId && !isFrontDesk)) return;
    const seq = ++requestId.current;
    setLoading(true);
    try {
      const next = isFrontDesk
        ? await api.getMainThread(spaceId || undefined)
        : await api.getThreadDetail(effectiveThreadId!);
      if (seq !== requestId.current) return;
      if (next.thread.space_id !== spaceId) {
        onNotify("error", "此会话属于其他空间，请切换空间后打开");
        return;
      }
      setDetail(next);
      if (next.thread?.id) {
        api
          .listScheduledTimers(next.thread.id)
          .then((list) => {
            if (seq === requestId.current) setTimers(Array.isArray(list) ? list : []);
          })
          .catch(() => {});
      } else {
        setTimers([]);
      }
      // Extract latest triage trace from Front-Desk turns for the collapsed inspector drawer.
      if (isFrontDesk && next.turns?.length) {
        for (let i = next.turns.length - 1; i >= 0; i--) {
          const meta = parseTriageMeta(next.turns[i].triage_meta);
          if (meta?.trace) {
            setLastTrace(meta.trace);
            break;
          }
        }
      }
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "加载对话失败");
    } finally {
      if (seq === requestId.current) setLoading(false);
    }
  }, [effectiveThreadId, isFrontDesk, spaceId, onNotify]);

  useEffect(() => {
    setDrawerOpen(false);
    setInfo("会话");
    setTimers([]);
    setRouteTargetId(null);
    setMentionOpen(false);
    setReassignOpenTurnId(null);
    setLastTrace(null);
  }, [targetId, spaceId]);
  useEffect(() => {
    void loadDetail();
    return () => {
      requestId.current++;
    };
  }, [refreshToken, loadDetail]);

  useEffect(() => {
    setSelectedProjectId(null);
    setSelectedRepoIds([]);
    setRepoAccessMode("read_write");
    setAnchorOpen(false);
    setDisjointState(null);
    setRichPasteUndo(null);
    setMdExpanded(false);
    setMdMode("edit");
  }, [spaceId, effectiveThreadId, isFrontDesk]);

  useEffect(() => {
    if (!spaceId) {
      setSpaceProjects([]);
      setSpaceRepos([]);
      return;
    }
    let cancelled = false;
    void Promise.all([
      api.listProjects(spaceId, false).catch(() => null),
      api.listRepositories(spaceId).catch(() => null),
    ]).then(([projs, repos]) => {
      if (cancelled) return;
      if (projs) {
        setSpaceProjects(projs);
        const validProjectIds = new Set(projs.map((p) => p.id));
        setSelectedProjectId((prev) => (prev && validProjectIds.has(prev) ? prev : null));
      }
      if (repos) {
        setSpaceRepos(repos);
        const validRepoIds = new Set(repos.map((r) => r.id));
        setSelectedRepoIds((prev) => prev.filter((id) => validRepoIds.has(id)));
      }
    });
    return () => {
      cancelled = true;
    };
  }, [spaceId, refreshToken]);

  useEffect(() => {
    if (!anchorOpen) return;
    const onPointerDown = (e: PointerEvent) => {
      if (
        anchorContainerRef.current &&
        !anchorContainerRef.current.contains(e.target as Node)
      ) {
        setAnchorOpen(false);
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === "Escape") setAnchorOpen(false);
    };
    document.addEventListener("pointerdown", onPointerDown);
    document.addEventListener("keydown", onKeyDown);
    return () => {
      document.removeEventListener("pointerdown", onPointerDown);
      document.removeEventListener("keydown", onKeyDown);
    };
  }, [anchorOpen]);

  const attentionRef = useRef<HTMLDivElement>(null);
  const decisionRef = useRef<HTMLDivElement>(null);
  const followLatest = useRef(true);
  const [unseen, setUnseen] = useState(false);
  const [awayFromTop, setAwayFromTop] = useState(false);
  const historical = useMemo(() => historicalMilestones(detail?.turns ?? []), [detail?.turns]);
  const { spawnedByTurn, handledMatterIds } = useMemo(() => {
    const turnIds = new Set((detail?.turns ?? []).map((t) => t.id));
    const byTurn = new Map<string, MatterDTO[]>();
    const handled = new Set<string>();
    for (const m of detail?.spawned_matters ?? []) {
      const originTurn = m.origin_turn_id || "";
      if (originTurn && turnIds.has(originTurn)) {
        const list = byTurn.get(originTurn) ?? [];
        list.push(m);
        byTurn.set(originTurn, list);
        handled.add(m.id);
      }
    }
    return { spawnedByTurn: byTurn, handledMatterIds: handled };
  }, [detail?.turns, detail?.spawned_matters]);
  const lastTurnId = detail?.turns.at(-1)?.id;
  useEffect(() => {
    followLatest.current = true;
    setAwayFromTop(false);
    setUnseen(false);
  }, [draftKey]);
  useEffect(() => {
    if (!lastTurnId) return;
    if (!followLatest.current) {
      setUnseen(true);
      return;
    }
    const frame = requestAnimationFrame(() => {
      const el = scrollRef.current;
      if (el) el.scrollTop = el.scrollHeight;
    });
    return () => cancelAnimationFrame(frame);
  }, [lastTurnId]);
  const refreshDecision = async () => {
    await Promise.all([loadDetail(), onRefreshStreams()]);
  };

  const runsByTurn = useMemo(() => {
    const m = new Map<string, RunDTO[]>();
    for (const r of detail?.runs ?? []) {
      const tid = r.turn_id || "";
      if (!tid) continue;
      const list = m.get(tid) ?? [];
      list.push(r);
      m.set(tid, list);
    }
    return m;
  }, [detail?.runs]);

  const eventsByRun = useMemo(() => {
    const m = new Map<string, EventDTO[]>();
    for (const ev of detail?.events ?? []) {
      if (!ev.run_id) continue;
      const list = m.get(ev.run_id) ?? [];
      list.push(ev);
      m.set(ev.run_id, list);
    }
    return m;
  }, [detail?.events]);

  const openGatesForStream = (detail?.gates ?? []).filter((g) => g.state === "open");
  const hasApproval = openGatesForStream.length > 0;
  useMatterPresence(detail?.matter?.id);
  const activeRun = useMemo(() => {
    const runs = detail?.runs ?? [];
    for (let i = runs.length - 1; i >= 0; i--) {
      if (isActiveRunState(runs[i].state)) return runs[i];
    }
    return null;
  }, [detail?.runs]);

  const waiting =
    !detail ||
    openGatesForStream.some((g) => g.kind === "high_risk_tool" || g.kind === "secret_grant") ||
    activeRun?.state === "awaiting_approval" ||
    !!detail?.runs?.some((r) => r.state === "awaiting_approval");
  const desk = useWorkspace(
    detail,
    () => setDrawerOpen(false),
    (text) => {
      setRouteTargetId(null);
      onDraftChange(draftKey, [draft, text].filter(Boolean).join("\n\n"));
      requestAnimationFrame(() => inputRef.current?.focus());
    },
    waiting ||
      detail?.thread.state === "archived" ||
      ["done", "canceled"].includes(detail?.matter?.state || ""),
  );
  const showDock = !!detail && desk.state.open && !drawerOpen;
  const latest = desk.runs[0];
  const openInfo = (label: string) => {
    setInfo(label);
    setDrawerOpen(true);
  };
  const resolveRepoLabel = useCallback(
    (repoId: string) => {
      const alias = aliasByRepoId.get(repoId);
      if (alias) return alias;
      const repo = repoMap.get(repoId);
      return repo?.name || repo?.slug || repoId;
    },
    [aliasByRepoId, repoMap],
  );

  const toggleProjectAnchor = (proj: ProjectDTO) => {
    setDisjointState(null);
    if (selectedProjectId === proj.id) {
      setSelectedProjectId(null);
      return;
    }
    setSelectedProjectId(proj.id);
    const linked = (proj.repositories ?? []).map((r) => r.repository_id);
    if (linked.length > 0) {
      setSelectedRepoIds(linked);
    }
  };

  const toggleRepoAnchor = (repoId: string) => {
    setDisjointState(null);
    setSelectedRepoIds((prev) =>
      prev.includes(repoId) ? prev.filter((id) => id !== repoId) : [...prev, repoId],
    );
  };

  const preference = desk.state.dispatch ?? {};
  const boundNodes = selectedProject?.node_binding ?? activeSpace?.node_binding;
  const availableNodes = nodes.filter(
    (node) =>
      node.state === "online" &&
      !node.revoked &&
      (!boundNodes || boundNodes.mode === "all" || boundNodes.effective_node_ids.includes(node.id)) &&
      selectedRepoIds.every((id) =>
        repoMap
          .get(id)
          ?.bindings.some((b) => b.node_id === node.id && repoVerifyAllows(b.verify_status, repoAccessMode)),
      ),
  );
  const handleSend = async (interrupt = false) => {
    if (waiting) {
      onNotify("info", "请先处理当前审批");
      return;
    }
    if (preference.preferred_node_id && !availableNodes.some((n) => n.id === preference.preferred_node_id)) {
      onNotify("info", "优先节点当前不可用，请重新选择或恢复自动调度。");
      return;
    }
    const text = draft.trim();
    const readyAtts = composerAttachments.readyAttachments;
    if (composerAttachments.hasPending) {
      onNotify("info", "附件仍在上传中，请稍候…");
      return;
    }
    if ((!text && readyAtts.length === 0) || sending) return;
    if (isFrontDesk && !routeTargetId && /(?:目标|OKR|KPI)/i.test(text) && /导入|录进来|录入|录到|录进去/.test(text)) {
      setImportSpace(spaceId);
      return;
    }
    setBlockedDispatch(null);
    setSending(true);
    const sentKey = draftKey;
    const prevDraftItems = composerAttachments.items.filter((it) => it.status === "ready");
    const chosenTarget = isFrontDesk ? routeTargetId : null;
    const projectPayload = selectedProjectId ?? undefined;
    const repoIdsPayload = selectedRepoIds.length > 0 ? selectedRepoIds : undefined;
    const accessPayload = selectedRepoIds.length > 0 ? repoAccessMode : undefined;
    const readonlyPayload =
      selectedRepoIds.length > 0 && repoAccessMode === "read_only" ? true : undefined;
    onDraftChange(sentKey, "");
    composerAttachments.clearDraft(sentKey, false);
    setRouteTargetId(null);
    setMentionOpen(false);
    setAnchorOpen(false);
    setDisjointState(null);
    setRichPasteUndo(null);
    setMdExpanded(false);
    setMdMode("edit");
    // Immediately mount user's message onto the chat wall at 0ms before triage/dispatch runs.
    setPendingSend({
      text,
      attachments: readyAtts.length > 0 ? readyAtts : undefined,
      targetKey: sentKey,
      isFrontDesk,
      createdAt: new Date().toISOString(),
    });
    window.setTimeout(() => {
      if (scrollRef.current) {
        scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
      }
    }, 10);
    let accepted = false;
    try {
      if (isFrontDesk) {
        const context = viewed.current;
        const res = await api.sendFrontDesk({
          ...preference,
          space_id: spaceId || undefined,
          prompt: text || undefined,
          attachments: readyAtts.length > 0 ? readyAtts : undefined,
          target_thread_id: chosenTarget ?? undefined,
          viewed_turn_id: chosenTarget || readyAtts.length ? undefined : followUpTurn(context, spaceId, Date.now()),
          project_id: projectPayload,
          repo_ids: repoIdsPayload,
          repo_access_mode: accessPayload,
          readonly: readonlyPayload,
        });
        if (viewed.current === context) viewed.current = null;
        if (res.trace) setLastTrace(res.trace);
        if (res.queued) {
          onNotify("info", `目标会话暂时无法接收，消息已排队（共 ${res.queued_count ?? 1} 条）`);
        }
      } else if (effectiveThreadId) {
        const res = await api.sendThreadTurn(effectiveThreadId, {
          ...preference,
          prompt: text || undefined,
          attachments: readyAtts.length > 0 ? readyAtts : undefined,
          project_id: projectPayload,
          repo_ids: repoIdsPayload,
          repo_access_mode: accessPayload,
          readonly: readonlyPayload,
          interrupt,
        });
        if (res.queued) {
          onNotify("info", `已加入本会话排队（共 ${res.queued_count ?? 1} 条）`);
        }
      }
      accepted = true;
      for (const it of prevDraftItems) {
        if (it.previewUrl) URL.revokeObjectURL(it.previewUrl);
      }
      await Promise.all([loadDetail(), onRefreshStreams()]);
      setPendingSend(null);
      window.setTimeout(() => {
        if (scrollRef.current) {
          scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
        }
      }, 30);
    } catch (err) {
      setPendingSend(null);
      if (accepted) {
        onNotify("info", "消息已接收，但刷新失败。请刷新会话核对进度，无需重复发送。");
        return;
      }
      onDraftChange(sentKey, (current) => [text, current].filter(Boolean).join("\n\n"));
      composerAttachments.restoreItems(sentKey, prevDraftItems);
      if (activeTarget.current === sentKey) setRouteTargetId(chosenTarget);
      if (err instanceof ApiError && err.code === "budget_exceeded") {
        setBlockedDispatch({ key: sentKey, message: err.message });
        return;
      }
      const disjoint = extractDisjointRepoNodes(err);
      if (disjoint) {
        setDisjointState({ prompt: text, repoNodes: disjoint, showRaw: false });
      } else {
        onNotify("error", err instanceof Error ? err.message : "发送失败");
      }
    } finally {
      setSending(false);
    }
  };

  const handleSplitDisjoint = async () => {
    if (!disjointState || splittingDisjoint) return;
    const entries = Object.entries(disjointState.repoNodes);
    if (entries.length < 2) {
      setDisjointState(null);
      return;
    }
    setSplittingDisjoint(true);
    try {
      const firstLine = disjointState.prompt.split(/\r?\n/, 1)[0].trim();
      const title = firstLine.length > 48 ? `${firstLine.slice(0, 48)}…` : firstLine || "跨主机分步任务";
      const matter = await api.createMatter({
        space_id: spaceId || undefined,
        project_id: selectedProjectId ?? undefined,
        title,
        intent: disjointState.prompt,
      });
      const stepNames: string[] = [];
      const steps = entries.map(([repoId], idx) => {
        const label = resolveRepoLabel(repoId);
        const safeSlug = label
          .toLowerCase()
          .replace(/[^a-z0-9-]+/g, "-")
          .replace(/^-+|-+$/g, "") || `repo-${idx + 1}`;
        const stepName = `step-${idx + 1}-${safeSlug}`;
        stepNames.push(stepName);
        const handoffHints: string[] = [];
        if (idx > 0) {
          handoffHints.push(
            `如上一步（${resolveRepoLabel(entries[idx - 1][0])}）通过 Hub 产物交接了上下文，请先调用 alex_artifact_get 读取。`,
          );
        }
        if (idx < entries.length - 1) {
          handoffHints.push(
            `完成后请把下一步（${resolveRepoLabel(entries[idx + 1][0])}）所需的接口契约、补丁或摘要通过 alex_artifact_put 上传交接。`,
          );
        }
        return {
          name: stepName,
          repo_ids: [repoId],
          repo_access_mode: repoAccessMode,
          readonly: repoAccessMode === "read_only" ? true : undefined,
          depends_on: idx > 0 ? [stepNames[idx - 1]] : undefined,
          prompt: [
            `【跨主机分步任务 ${idx + 1}/${entries.length} · 仓库：${label}】`,
            disjointState.prompt,
            ...handoffHints,
          ].join("\n\n"),
        };
      });
      await api.planSteps(matter.id, { steps });
      onDraftChange(draftKey, "");
      setDisjointState(null);
      await onRefreshStreams();
      if (matter.thread_id) {
        onSelectStream(matter.thread_id);
      } else {
        await loadDetail();
      }
      onNotify("success", `已拆分为 ${steps.length} 步跨主机执行`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "拆分执行失败");
    } finally {
      setSplittingDisjoint(false);
    }
  };

  const handleResolveDisambig = async (disambigId: string, chosenThreadId: string) => {
    try {
      await api.resolveFrontDeskDisambiguation(disambigId, chosenThreadId);
      await Promise.all([loadDetail(), onRefreshStreams()]);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "处理失败");
    }
  };

  const handleReassign = async (turnId: string, nextThreadId: string) => {
    try {
      await api.reassignFrontDeskTurn(turnId, nextThreadId);
      setReassignOpenTurnId(null);
      await Promise.all([loadDetail(), onRefreshStreams()]);
      onNotify("success", "已改归属");
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "改归属失败");
    }
  };

  const handlePromoteOneShot = async (turnId: string) => {
    try {
      const created = await api.promoteOneShotTurn(turnId);
      await Promise.all([loadDetail(), onRefreshStreams()]);
      onNotify("success", `已转为独立会话「${created.title}」`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "升级会话失败");
    }
  };

  const handleCancelTimer = async (timerId: string) => {
    try {
      await api.cancelScheduledTimer(timerId);
      setTimers((cur) => cur.filter((t) => t.id !== timerId));
      await onRefreshStreams();
      onNotify("info", "已取消定时唤醒");
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "取消定时唤醒失败");
    }
  };

  const handleResumePlan = async () => {
    const matterId = detail?.matter?.id;
    if (!matterId) return;
    try {
      const res = await api.resumeMatterPlan(matterId);
      await Promise.all([loadDetail(), onRefreshStreams()]);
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
  };

  const handleMoveMatter = async (nextState: MoveMatterRequest["state"], reason: string) => {
    const matterId = detail?.matter?.id;
    if (!matterId || movingMatter) return;
    setMovingMatter(true);
    try {
      const moved = await api.moveMatter(matterId, nextState, reason);
      await Promise.all([loadDetail(), onRefreshStreams()]);
      if (nextState === "done") {
        if (detail?.matter?.state === "verifying") {
          setRecentAcceptedMatterId(matterId);
        }
        onNotify("info", closedMessage(moved));
      } else if (nextState === "canceled") {
        setRecentAcceptedMatterId("");
        onNotify("info", closedMessage(moved));
      } else if (nextState === "active") {
        setRecentAcceptedMatterId("");
        onNotify("info", "事项已重新打开，可补充指令。尚未启动新执行");
        inputRef.current?.focus();
      }
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "更新事项状态失败");
    } finally {
      setMovingMatter(false);
    }
  };

  const handleArchiveCurrent = async (cascadeChildren = activeDescendantCount > 0) => {
    if (!effectiveThreadId || isFrontDesk || archiving) return;
    setArchiving(true);
    try {
      const res = await api.sedimentThread(effectiveThreadId, true, cascadeChildren);
      await onRefreshStreams();
      onSelectFrontDesk();
      const cascadeHint =
        (res.cascaded_archived_count ?? 0) > 0
          ? `，并同步归档 ${res.cascaded_archived_count} 个子会话`
          : "";
      const sugHint =
        res.suggestions_created.length > 0
          ? `，提取 ${res.suggestions_created.length} 条 L0 建议`
          : "";
      onNotify("success", `已沉降归档至 ${res.archive_path}${cascadeHint}${sugHint}`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "沉降归档失败");
    } finally {
      setArchiving(false);
    }
  };

  const stopExecution = (id: string) => {
    setPendingStopRunId(id);
  };

  const confirmStopExecution = async () => {
    if (!pendingStopRunId || stoppingRun) return;
    setStoppingRun(true);
    try {
      const result = await api.cancelRun(pendingStopRunId);
      setPendingStopRunId(null);
      await Promise.all([loadDetail(), onRefreshStreams()]);
      onNotify("info", result.state === "canceled" ? "本次执行已取消" : "已请求停止，等待节点回执");
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "停止失败");
    } finally {
      setStoppingRun(false);
    }
  };

  const handleInterruptQueued = async () => {
    if (effectiveThreadId && activeRun) await stopExecution(activeRun.id);
  };

  const handleClearQueuedInbox = async (itemId?: string) => {
    if (!effectiveThreadId) return;
    try {
      const res = await api.cancelThreadInbox(effectiveThreadId, itemId);
      await Promise.all([loadDetail(), onRefreshStreams()]);
      onNotify("info", `已取消 ${res.canceled} 条排队消息`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "取消排队失败");
    }
  };

  const stripInlineMarkdown = (raw: string): string =>
    raw
      .replace(/\[([^\]]+)\]\([^)]+\)/g, "$1")
      .replace(/[`*_~#>]+/g, "")
      .replace(/\s+/g, " ")
      .trim();

  const resolveStreamBadge = (
    st: FrontDeskStreamItemDTO,
  ): { label: string; dotCls: string; pillCls: string; hasClock?: boolean } => {
    if (st.dispatch_missing && !st.active_run_state) {
      return { label: "未启动", dotCls: "bg-orange", pillCls: "bg-orange-tint text-orange" };
    }
    const status = streamStatus(st);
    if (status === "无新进展" || status === "待核对" || status === "待决定" || status === "未派发") {
      return { label: status, dotCls: "bg-orange", pillCls: "bg-orange-tint text-orange" };
    }
    if (status !== "待验收" && !st.active_run_state && (st.group === "needs_you" || (st.open_gate_count ?? 0) > 0 || st.matter_state === "waiting_human")) {
      return {
        label: (st.open_gate_count ?? 0) > 0 ? "待拍板" : "需关注",
        dotCls: "bg-orange",
        pillCls: "bg-orange-tint text-orange",
      };
    }
    if (st.group === "working" || Boolean(st.active_run_state)) {
      return {
        label: status,
        dotCls: running(st) ? "ade-live-dot bg-accent text-accent" : "bg-accent",
        pillCls: "bg-accent-tint text-accent",
      };
    }
    if (status === "待验收") {
      return { label: status, dotCls: "bg-accent", pillCls: "bg-accent-tint text-accent" };
    }
    if (status === "已完成") {
      return { label: status, dotCls: "bg-green", pillCls: "bg-green-tint text-green" };
    }
    if (status === "已取消" || status === "已归档") {
      return { label: status, dotCls: "bg-ink-3", pillCls: "bg-inset text-ink-3" };
    }
    if (status === "已定时" || status === "等待外部") {
      return { label: status, dotCls: "bg-orange", pillCls: "bg-orange-tint text-orange", hasClock: true };
    }
    return {
      label: status,
      dotCls: "bg-green",
      pillCls: "bg-green-tint text-green",
    };
  };

  const renderInlineRows = (ids: string[]) => {
    const items = ids
      .map((id) => streamMap.get(id))
      .filter((x): x is FrontDeskStreamItemDTO => Boolean(x));
    if (items.length === 0) return null;
    return (
      <div className="overflow-hidden rounded-[11px] border border-line bg-surface shadow-hairline">
        {items.map((st) => {
          const badge = resolveStreamBadge(st);
          const summary = [
            st.active_run_state && executionLabel(st.active_run_state),
            nextWakeupText(st) || (!st.active_run_state && stripInlineMarkdown(st.status_line || "")),
          ].filter(Boolean).join(" · ");
          return (
            <button
              key={st.id}
              type="button"
              onClick={() => onSelectStream(st.id)}
              className="flex w-full items-start justify-between gap-3 border-b border-line px-3.5 py-2.5 text-left transition-colors last:border-b-0 hover:bg-hover"
            >
              <span className="min-w-0 flex-1 space-y-1">
                <span className="flex min-w-0 items-center gap-2">
                  <span
                    className={`inline-flex shrink-0 items-center gap-1 rounded-full px-2 py-0.5 text-[11px] font-medium ${badge.pillCls}`}
                  >
                    {badge.hasClock ? (
                      <Clock className="size-2.5" />
                    ) : (
                      <span className={`size-1.5 rounded-full ${badge.dotCls}`} />
                    )}
                    <span>{badge.label}</span>
                  </span>
                  <span className="truncate text-[13px] font-medium text-ink">{st.title}</span>
                </span>
                {summary && (
                  <span className="block truncate pl-0.5 text-[12px] text-ink-3">{summary}</span>
                )}
              </span>
              <span className="mt-0.5 shrink-0 text-[12px] text-ink-3">进入 →</span>
            </button>
          );
        })}
      </div>
    );
  };

  const isSessionResumedRun = useCallback(
    (run: RunDTO): boolean => {
      if (run.resume_requested != null) return run.resume_requested;
      return false;
    },
    [],
  );

  const renderTurn = (turn: TurnDTO, idx: number, total: number) => {
    const meta = parseTriageMeta(turn.triage_meta);
    const turnRuns = runsByTurn.get(turn.id) ?? [];
    const latestRun = turnRuns[turnRuns.length - 1];
    const isLatest = idx === total - 1;
    const missing =
      meta?.lane === "spawn_streams"
        ? (meta.spawned_thread_ids?.filter((id) => streamMap.get(id)?.dispatch_missing) ?? [])
        : [];
    const allMissing = missing.length > 0 && missing.length === meta?.spawned_thread_ids?.length;

    // System milestone receipt (origin === "system" with empty UserText)
    if (turn.origin === "system" && !turn.user_text?.trim()) {
      return (
        <Milestone
          key={turn.id}
          turn={turn}
          historical={historical.has(turn.id)}
          matters={detail?.spawned_matters ?? []}
          streams={streams}
          gates={gates}
          handledMatterIds={handledMatterIds}
          open={onSelectStream}
        />
      );
    }

    const sender = formatSenderBadge(turn, channelBySource, spaceById, activeSpace?.tone);
    const clock = formatTurnClock(turn.created_at);
    const senderPillCls = sender.pillClass;

    const hasUserContent = Boolean(turn.user_text?.trim()) || Boolean(turn.attachments?.length);
    return (
      <div key={turn.id} className="flex flex-col gap-3.5">
        {hasUserContent && (
          <div className="flex max-w-[82%] flex-col items-end gap-1 self-end">
            <div className="flex items-center gap-1.5 text-[11px] text-ink-3">
              <span
                className={`inline-flex items-center rounded-full px-2 py-0.5 font-medium whitespace-nowrap ${senderPillCls}`}
              >
                {sender.label}
              </span>
              {clock && <span className="tabular-nums">{clock}</span>}
            </div>
            <div className="w-full space-y-2 overflow-hidden rounded-[16px] rounded-br-[4px] bg-inset px-3.5 py-2.5 text-[14px] leading-relaxed text-ink break-words">
              {turn.quoted && (turn.quoted.text || turn.quoted.unavailable_reason) && (
                <div className="turn-quote-chip">
                  <span className="turn-quote-meta">
                    引用{turn.quoted.sender ? ` · ${turn.quoted.sender}` : ""}
                    {turn.quoted.timestamp ? ` · ${turn.quoted.timestamp}` : ""}
                  </span>
                  <span className="turn-quote-body">
                    {turn.quoted.text || turn.quoted.unavailable_reason}
                  </span>
                </div>
              )}
              {turn.attachments && turn.attachments.length > 0 && (
                <TurnAttachments
                  attachments={turn.attachments}
                  onPreview={(a) =>
                    desk.open({
                      kind: "attachment",
                      doc: { name: a.name, id: a.artifact_id, size: a.size_bytes },
                    })
                  }
                  spaceId={attachmentSpaceId}
                  retryingArtifactId={
                    retryingArtKey?.startsWith(`${turn.id}:`)
                      ? retryingArtKey.slice(turn.id.length + 1)
                      : null
                  }
                  onRetryTranscribe={(artifactId) => void handleRetryTurnTranscribe(turn.id, artifactId)}
                />
              )}
              {(meta?.explicit_target_title || turn.user_text?.trim()) && (
                <div className="min-w-0">
                  {meta?.explicit_target_title && (
                    <span className="mr-1.5 inline-block rounded-[5px] bg-accent-tint px-1.5 py-0.5 text-[11.5px] font-medium text-accent">
                      @{meta.explicit_target_title}
                    </span>
                  )}
                  {turn.user_text?.trim() && <MarkdownText text={turn.user_text} />}
                </div>
              )}
            </div>
          </div>
        )}

        {isFrontDesk && turn.execution && (
          <ExecutionLine hint={turn.execution}
            title={streamMap.get(turn.execution.thread_id)?.title}
            body={!turn.execution.step_id && Boolean(turn.assistant_text?.trim())}
            open={() => onSelectStream(turn.execution!.thread_id)} />
        )}
        {/* Front-Desk Triaged Turn Rendering */}
        {isFrontDesk && meta ? (
          <div className="flex flex-col gap-2.5">
            {(meta.lane === "route_stream" || meta.lane === "direct_route") && meta.routed_thread_id ? (
              <>
                <div className="overflow-hidden rounded-[10px] border border-line bg-surface">
                  <div className="flex flex-wrap items-center justify-between gap-2 px-3.5 py-2.5 text-[13px]">
                    <span className="flex min-w-0 items-center gap-2">
                      <span className="size-1.5 shrink-0 rounded-full bg-accent" />
                      <span className="text-[12.5px] text-ink-3">{turn.execution ? "关联会话" : "已归入"}</span>
                      <button
                        type="button"
                        onClick={() => onSelectStream(meta.routed_thread_id!)}
                        className="truncate font-medium text-ink hover:underline"
                      >
                        {streamMap.get(meta.routed_thread_id)?.title ??
                          meta.explicit_target_title ??
                          "目标会话"}
                      </button>
                    </span>
                    <span className="flex items-center gap-3 text-[12px] text-ink-3">
                      {!meta.goal_refs?.length && (
                        <button
                          type="button"
                          onClick={() => setReassignOpenTurnId((cur) => (cur === turn.id ? null : turn.id))}
                          className="underline decoration-line-strong underline-offset-4 hover:text-ink"
                        >
                          改归属
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() => onSelectStream(meta.routed_thread_id!)}
                        className="hover:text-ink"
                      >
                        进入 →
                      </button>
                    </span>
                  </div>
                </div>
                {(meta.routed_turn_id || meta.routed_inbox_id) && turn.assistant_text && (
                  <MarkdownText text={turn.assistant_text} />
                )}
                {reassignOpenTurnId === turn.id && (
                  <div className="flex flex-wrap gap-2">
                    {activeStreams
                      .filter((s) => s.id !== meta.routed_thread_id)
                      .slice(0, 3)
                      .map((s) => (
                        <button
                          key={s.id}
                          type="button"
                          onClick={() => void handleReassign(turn.id, s.id)}
                          className="h-8 rounded-[8px] border border-line-strong bg-surface px-3 text-[12px] font-medium text-ink hover:bg-hover"
                        >
                          改发给「{s.title}」
                        </button>
                      ))}
                    <button
                      type="button"
                      onClick={() => void handleReassign(turn.id, "__new__")}
                      className="h-8 rounded-[8px] border border-line-strong bg-surface px-3 text-[12px] font-medium text-ink hover:bg-hover"
                    >
                      + 新开会话
                    </button>
                  </div>
                )}
              </>
            ) : meta.lane === "disambiguate" && meta.disambiguation_id ? (
              <div className="space-y-2.5">
                <div className="text-[14px] text-ink">{turn.assistant_text}</div>
                {meta.resolved_thread_id ? (
                  <div className="flex items-center gap-3 text-[12px] text-ink-3">
                    <span>
                      已发给「
                      {meta.resolved_thread_title ||
                        streamMap.get(meta.resolved_thread_id)?.title ||
                        "目标会话"}
                      」
                    </span>
                    <button
                      type="button"
                      onClick={() => onSelectStream(meta.resolved_thread_id!)}
                      className="underline decoration-line-strong underline-offset-4 hover:text-ink"
                    >
                      进入 →
                    </button>
                  </div>
                ) : (
                  <div className="flex flex-wrap gap-2">
                    {(meta.disambiguation_options ?? []).map((opt, optIdx) => (
                      <button
                        key={opt.thread_id}
                        type="button"
                        onClick={() =>
                          void handleResolveDisambig(meta.disambiguation_id!, opt.thread_id)
                        }
                        className={`h-8 rounded-[8px] border px-3.5 text-[12.5px] font-medium transition-colors ${
                          optIdx === 0
                            ? "border-ink bg-ink text-canvas hover:opacity-90"
                            : "border-line-strong bg-surface text-ink hover:bg-hover"
                        }`}
                      >
                        {opt.label}
                      </button>
                    ))}
                  </div>
                )}
              </div>
            ) : meta.lane === "one_shot_lookup" && latestRun ? (
              <div className="space-y-2">
                <AgentTurnCard
                  run={latestRun}
                  events={eventsByRun.get(latestRun.id) ?? []}
                  nodes={nodes}
                  isLatest={isLatest}
                  fallbackText={turn.assistant_text}
                  onCopyResume={(cmd) => {
                    void navigator.clipboard?.writeText(cmd);
                    onNotify("info", "已复制恢复命令");
                  }}
                  onStopRun={(rid) => {
                    void stopExecution(rid);
                  }}
                  onOpenInspector={(tab) =>
                    tab === "files"
                      ? desk.open({ kind: "changes", source: runSource(latestRun) })
                      : openInfo("执行")
                  }
                />
                {!isActiveRunState(latestRun.state) && (
                  <div className="pl-8 text-[12px] text-ink-3">
                    {meta.one_shot_promoted_thread_id ? (
                      <button
                        type="button"
                        onClick={() => onSelectStream(meta.one_shot_promoted_thread_id!)}
                        className="underline decoration-line-strong underline-offset-4 hover:text-ink"
                      >
                        已转为独立会话 →
                      </button>
                    ) : (
                      <button
                        type="button"
                        onClick={() => void handlePromoteOneShot(turn.id)}
                        className="underline decoration-line-strong underline-offset-4 hover:text-ink"
                      >
                        想深挖？转为独立会话
                      </button>
                    )}
                  </div>
                )}
              </div>
            ) : (
              <>
                {missing.length > 0 ? (
                  <div className="rounded-[10px] border border-orange/30 bg-orange-tint px-3.5 py-3 text-[13px] text-ink">
                    {allMissing ? "这条消息没有启动执行，也没有排队。" : "部分会话没有执行或排队记录，请逐项核对。"}
                    {allMissing && turn.user_text?.trim() && !turn.attachments?.length && (
                      <button type="button" disabled={!!draft.trim() || sending} className="ws-link"
                        onClick={() => {
                          setRouteTargetId(null);
                          onDraftChange(draftKey, turn.user_text);
                          inputRef.current?.focus();
                        }}>将原文放回草稿</button>
                    )}
                  </div>
                ) : turn.assistant_text?.trim() && <MarkdownText text={turn.assistant_text} />}
                {meta.spawned_thread_ids && meta.spawned_thread_ids.length > 0 && renderInlineRows(meta.spawned_thread_ids)}
              </>
            )}
          </div>
        ) : latestRun ? (
          <AgentTurnCard
            run={latestRun}
            events={eventsByRun.get(latestRun.id) ?? []}
            nodes={nodes}
            isLatest={isLatest}
            fallbackText={turn.assistant_text}
            resumed={isSessionResumedRun(latestRun)}
            onCopyResume={(cmd) => {
              void navigator.clipboard?.writeText(cmd);
              onNotify("info", "已复制恢复命令");
            }}
            onStopRun={(rid) => {
              void stopExecution(rid);
            }}
            onOpenInspector={(tab) =>
              tab === "files"
                ? desk.open({ kind: "changes", source: runSource(latestRun) })
                : openInfo("执行")
            }
          />
        ) : turn.assistant_text?.trim() ? (
          <MarkdownText text={turn.assistant_text} />
        ) : null}
        {turnRuns.length > 1 && <small className="text-ink-3">本轮合计（含 {turnRuns.length} 次尝试） · {sessionUsage(turnRuns)}</small>}
        {latestRun?.last_checkpoint_ref &&
          latestRun.worktree_path &&
          (latestRun.id === latest?.id ? (
            <RunFiles desk={desk} run={latestRun} />
          ) : (
            <button
              className="ws-link"
              onClick={() => desk.open({ kind: "changes", source: runSource(latestRun) })}
            >
              查看本轮变更
            </button>
          ))}
        {(spawnedByTurn.get(turn.id)?.length ?? 0) > 0 && (
          <SpawnedHandoffGroup
            matters={spawnedByTurn.get(turn.id) ?? []}
            streams={streams}
            gates={gates}
            open={onSelectStream}
          />
        )}
      </div>
    );
  };

  const routeTarget = isFrontDesk && routeTargetId ? (streamMap.get(routeTargetId) ?? null) : null;
  const queuedInbox = detail?.inbox ?? [];
  const activeSpaceTone = getSpaceToneStyle(activeSpace?.tone);
  const handleSummarizeTitle = useCallback(async () => {
    if (!effectiveThreadId || isFrontDesk || summarizingTitle) return;
    setSummarizingTitle(true);
    try {
      const updated = await api.summarizeThreadTitle(effectiveThreadId);
      setDetail((cur) => (cur ? { ...cur, thread: updated } : cur));
      await onRefreshStreams();
      onNotify("success", `已更新标题：${updated.title}`);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "重拟标题失败");
    } finally {
      setSummarizingTitle(false);
    }
  }, [effectiveThreadId, isFrontDesk, onNotify, onRefreshStreams, summarizingTitle]);

  const headerTitle = isFrontDesk
    ? activeSpace
      ? `${activeSpace.name} · 主对话`
      : "总台"
    : currentStream?.title || detail?.thread.title || "会话";
  const headerStatus = isFrontDesk && detail
    ? deskState(activeRun?.state,activeStreams.filter(st => st.id !== effectiveThreadId && running(st)).length)
    : activeRun ? executionLabel(activeRun.state) : currentStream ? streamStatus(currentStream) : "";
  const headerProjectTitle = !isFrontDesk
    ? currentStream?.project_title ||
      (currentStream?.project_id ? projectMap.get(currentStream.project_id)?.title : undefined) ||
      ""
    : "";
  const headerRepoNames = !isFrontDesk
    ? currentStream?.repo_names && currentStream.repo_names.length > 0
      ? currentStream.repo_names
      : (currentStream?.repo_ids ?? [])
          .map((id) => repoMap.get(id)?.name || repoMap.get(id)?.slug || "")
          .filter(Boolean)
    : [];

  const handleDragEnter = (e: React.DragEvent) => {
    if (!e.dataTransfer?.types.includes("Files")) return;
    e.preventDefault();
    dragDepthRef.current += 1;
    setDragActive(true);
  };
  const handleDragOver = (e: React.DragEvent) => {
    if (!e.dataTransfer?.types.includes("Files")) return;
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
    if (!e.dataTransfer?.files?.length) return;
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
      const start = el.selectionStart ?? draft.length;
      const end = el.selectionEnd ?? draft.length;
      setRichPasteUndo({ previous: draft, plain, start, end });
      onDraftChange(draftKey, draft.slice(0, start) + md + draft.slice(end));
    }
  };
  const handleToggleMdBar = () => {
    setMdBarOpen((open) => {
      if (open) setMdMode("edit");
      return !open;
    });
  };
  const canSend =
    !waiting &&
    !sending &&
    !composerAttachments.hasPending &&
    (Boolean(draft.trim()) || composerAttachments.readyAttachments.length > 0);

  const threadAttachments = useMemo(() => {
    const out: Array<{ turnSeq: number; att: InputAttachmentDTO }> = [];
    for (const t of detail?.turns ?? []) {
      for (const att of t.attachments ?? []) {
        out.push({ turnSeq: t.seq, att });
      }
    }
    return out;
  }, [detail?.turns]);

  return (
    <div
      className="relative flex h-full min-h-0 flex-col bg-page"
      onDragEnter={handleDragEnter}
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      onDrop={handleDrop}
    >
      {importSpace && importSpace === spaceId && isFrontDesk && (
        <GoalImport key={spaceId} space={spaceId} initial={draft} attachments={composerAttachments.readyAttachments}
          dispatch={preference} close={()=>setImportSpace("")}
          saved={()=>{setImportSpace("");onDraftChange(draftKey,"");composerAttachments.clearDraft(draftKey,false);onGoals()}}/>
      )}
      {dragActive && (
        <div className="pointer-events-none absolute inset-3 z-40 flex items-center justify-center rounded-[16px] border-2 border-dashed border-accent bg-surface/85 text-[14px] font-medium text-accent backdrop-blur-[2px]">
          松开即可添加到当前消息
        </div>
      )}
      {/* Calm Single-Line Header (52px) */}
      <header className="ws-top flex h-[52px] shrink-0 items-center justify-between gap-2 border-b border-line px-3.5 sm:px-5">
        <div className="flex min-w-0 items-center gap-2">
          <button
            type="button"
            aria-label="打开会话栏"
            onClick={onOpenMobileRail}
            className="inline-flex size-7 shrink-0 items-center justify-center rounded-[7px] text-ink-3 hover:bg-hover hover:text-ink md:hidden"
          >
            <Menu className="size-4" />
          </button>
          {showSidebarToggle && onExpandSidebar && (
            <button
              type="button"
              title="展开侧栏 (⌘B)"
              aria-label="展开侧栏"
              onClick={onExpandSidebar}
              className="hidden size-7 shrink-0 items-center justify-center rounded-[7px] text-ink-3 transition-colors hover:bg-hover hover:text-ink md:inline-flex"
            >
              <PanelLeft className="size-4" />
            </button>
          )}
          <div className={isFrontDesk ? "md:hidden" : "hidden"}>
            <SpaceSwitcher
              spaces={spaces}
              activeSpace={activeSpace}
              totalNodes={nodes.length}
              variant="pill"
              onSelectSpace={onSelectSpace}
              onOpenCreate={onOpenCreateSpace}
              onOpenManage={() => onOpenManageSpace(activeSpace?.id)}
            />
          </div>
          {detail?.thread.topic && (
            <button className="ws-topic hidden md:inline-flex" onClick={() => openInfo("关联")}>
              {detail.thread.topic}
              <ChevronRight size={14} />
            </button>
          )}
          <h1
            className={`truncate whitespace-nowrap text-[14px] font-semibold text-ink ${
              isFrontDesk ? "hidden md:block" : ""
            }`}
          >
            {headerTitle}
          </h1>
          {isFrontDesk && activeSpace && (
            <span
              className={`hidden shrink-0 items-center rounded-full px-2 py-0.5 text-[11px] font-medium sm:inline-flex ${activeSpaceTone.pillClass}`}
            >
              {activeSpace.subscription.state === "muted"
                ? "已静音"
                : activeSpace.is_default
                  ? "默认"
                  : "独立隔离"}
            </span>
          )}
          {!isFrontDesk && (headerProjectTitle || headerRepoNames.length > 0) && (
            <span className="hidden shrink-0 items-center gap-1.5 sm:inline-flex">
              {headerProjectTitle && (
                <span className="inline-flex items-center gap-1 rounded-[6px] border border-line bg-surface px-2 py-0.5 text-[11px] font-medium text-ink-2">
                  <Folder className="size-3 text-ink-3" />
                  <span className="max-w-[100px] truncate">{headerProjectTitle}</span>
                </span>
              )}
              {headerRepoNames.slice(0, 2).map((rn) => (
                <span
                  key={rn}
                  className="inline-flex items-center gap-1 rounded-[6px] border border-line bg-inset px-2 py-0.5 font-mono text-[11px] text-ink-2"
                >
                  <RepoKindIcon vcsType="git" size={11} className="text-ink-3" />
                  <span className="max-w-[110px] truncate">{rn}</span>
                </span>
              ))}
            </span>
          )}
          {headerStatus && (
            <span className="min-w-0 truncate text-[12px] font-medium text-ink-2" title={headerStatus}>
              {headerStatus === "空闲" ? "" : headerStatus}
            </span>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1">
          {!isFrontDesk &&
            detail?.matter &&
            (detail.matter.state === "done" || detail.matter.state === "canceled") && (
              <button
                type="button"
                disabled={movingMatter}
                onClick={() => void handleMoveMatter("active", "Reopened from workspace")}
                title="重新打开此事项并移回活跃列表"
                className="inline-flex h-7 items-center gap-1 whitespace-nowrap rounded-[7px] border border-line-strong bg-surface px-2.5 text-[12px] font-medium text-ink transition-colors hover:bg-hover disabled:opacity-50"
              >
                <span>{movingMatter ? "处理中…" : "重新打开"}</span>
              </button>
            )}
          {!isFrontDesk && effectiveThreadId && currentStream?.group !== "archived" && (
            <button
              type="button"
              disabled={archiving}
              onClick={() => void handleArchiveCurrent(activeDescendantCount > 0)}
              title={
                activeDescendantCount > 0
                  ? `沉降归档当前会话并同步关闭归档其下 ${activeDescendantCount} 个未归档子会话`
                  : "沉降归档当前会话并移出侧边栏活跃列表"
              }
              className="inline-flex h-7 items-center gap-1 whitespace-nowrap rounded-[7px] px-2 text-[12px] text-ink-3 transition-colors hover:bg-hover hover:text-ink disabled:opacity-50"
            >
              <Archive className="size-3.5" />
              <span className="hidden sm:inline">
                {archiving
                  ? "归档中…"
                  : activeDescendantCount > 0
                    ? `归档整串 (${activeDescendantCount + 1})`
                    : "归档"}
              </span>
            </button>
          )}
          {!isFrontDesk && effectiveThreadId && (
            <button
              type="button"
              disabled={summarizingTitle}
              onClick={() => void handleSummarizeTitle()}
              title="使用模型重新总结当前会话标题"
              className="inline-flex h-7 items-center gap-1 whitespace-nowrap rounded-[7px] px-2 text-[12px] text-ink-3 transition-colors hover:bg-hover hover:text-ink disabled:opacity-50"
            >
              <Sparkles className={`size-3.5 ${summarizingTitle ? "animate-pulse text-accent" : ""}`} />
              <span className="hidden sm:inline">{summarizingTitle ? "总结中…" : "重拟标题"}</span>
            </button>
          )}
          {!isFrontDesk && (
            <button
              type="button"
              onClick={onSelectFrontDesk}
              className="h-7 whitespace-nowrap rounded-[7px] px-2.5 text-[12px] text-ink-3 transition-colors hover:bg-hover hover:text-ink"
            >
              总台
            </button>
          )}
          {isFrontDesk && liveWork && (
            <span className="inline-flex shrink-0 items-center gap-1.5 text-[11px] text-ink-2 sm:hidden">
              <span className="rounded bg-accent-tint px-1.5 py-0.5 font-medium text-accent-ink">
                {liveWork.counts.working} 运行
              </span>
              <span className="rounded bg-inset px-1.5 py-0.5 font-medium text-ink-2">
                {liveWork.counts.needs} 待处理
              </span>
            </span>
          )}
          {isFrontDesk && activeSpace && (
            <button
              type="button"
              onClick={() => onOpenManageSpace(activeSpace.id, "overview")}
              className="h-7 whitespace-nowrap rounded-[7px] px-2 text-[12px] text-ink-3 transition-colors hover:bg-hover hover:text-ink sm:px-2.5"
            >
              <span className="sm:hidden">空间</span>
              <span className="hidden sm:inline">空间与仓库</span>
            </button>
          )}
          {isFrontDesk && (
            <button
              type="button"
              aria-label="切换工作动态栏"
              title="工作动态"
              aria-pressed={liveWorkOpen || liveWorkOverlay}
              onClick={() => toggleLiveWork()}
              className={`h-7 whitespace-nowrap rounded-[7px] px-2 text-[12px] transition-colors sm:px-2.5 ${
                liveWorkOpen || liveWorkOverlay
                  ? "bg-accent-tint font-medium text-accent-ink"
                  : "text-ink-3 hover:bg-hover hover:text-ink"
              }`}
            >
              <span className="hidden sm:inline">工作动态</span>
              <PanelRight size={15} className="inline sm:hidden" />
            </button>
          )}
          <button
            type="button"
            aria-label="本会话文件"
            title="本会话文件"
            className="ws-icon"
            disabled={!detail}
            aria-pressed={showDock}
            onClick={() => (showDock ? desk.hide() : desk.reveal())}
          >
            <Files size={17} />
          </button>
          <button
            type="button"
            aria-label="会话详情"
            onClick={() => setDrawerOpen((v) => !v)}
            className={`h-7 whitespace-nowrap rounded-[7px] px-2 text-[12px] transition-colors sm:px-2.5 ${
              drawerOpen
                ? "bg-accent-tint font-medium text-accent"
                : "text-ink-3 hover:bg-hover hover:text-ink"
            }`}
          >
            <PanelRight size={17} />
          </button>
        </div>
      </header>

      {/* Parent / Child Conversation Lineage Strip */}
      {!isFrontDesk && (parentStreamInfo || childStreams.length > 0) && (
        <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-line bg-inset/45 px-3.5 py-1.5 text-[11.5px] sm:px-5">
          {parentStreamInfo && (
            <button
              type="button"
              onClick={() =>
                parentStreamInfo.id === "frontdesk"
                  ? onSelectFrontDesk()
                  : onSelectStream(parentStreamInfo.id)
              }
              className="inline-flex max-w-[260px] items-center gap-1 rounded-full border border-line bg-surface px-2.5 py-0.5 text-ink-2 transition-colors hover:border-line-strong hover:text-ink"
              title={`返回父会话：${parentStreamInfo.title}`}
            >
              <span className="shrink-0 whitespace-nowrap text-ink-3">↑ 源自</span>
              <span className="truncate font-medium">{parentStreamInfo.title}</span>
            </button>
          )}
          {childStreams.length > 0 && (
            <button className="ws-link" onClick={() => openInfo("关联")}>
              <GitFork />
              {childStreams.length} 个子会话
            </button>
          )}
        </div>
      )}

      <div className="ws-stage relative flex min-h-0 flex-1 overflow-hidden">
        {!isFrontDesk && detail && (
          <SessionMenu
            current={detail.thread.id}
            docked={!desk.narrow}
            space={spaceId}
            threads={conversations}
            matters={matters}
            streams={streams}
            drafts={drafts}
            select={onSelectStream}
          />
        )}
        <div
          inert={(showDock && (desk.state.wide || desk.narrow)) || (drawerOpen && desk.narrow)}
          className="ws-chat flex min-w-0 flex-1 flex-col overflow-hidden"
        >
          {isFrontDesk && (
            <StatusStrip
              summary={liveWork}
              closed={!liveWorkOpen}
              open={() => toggleLiveWork(true)}
            />
          )}
          {detail?.thread.origin_mask_id &&
            (detail.thread.origin_mask_visibility === "private" ? (
              <div className="mx-auto mt-2 flex w-[min(740px,calc(100%-24px))] items-center gap-2 rounded-[10px] border border-line bg-inset/75 px-3 py-1.5 text-[12px] text-ink-2">
                <Lock className="size-3.5 shrink-0 text-ink-3" />
                <span>
                  渠道身份：{detail.thread.origin_mask_name || detail.thread.origin_mask_id}（私有上下文）· 仅你本人渠道对话，按授权访问工作空间上下文。
                </span>
              </div>
            ) : detail.thread.origin_mask_visibility === "space" ? (
              <div className="mx-auto mt-2 flex w-[min(740px,calc(100%-24px))] items-center gap-2 rounded-[10px] border border-line bg-inset/75 px-3 py-1.5 text-[12px] text-ink-2">
                <Lock className="size-3.5 shrink-0 text-accent" />
                <span>
                  空间协作渠道：{detail.thread.origin_mask_name || detail.thread.origin_mask_id}（空间可见）· 仅访问当前工作空间授权上下文，不读取私人目录。
                </span>
              </div>
            ) : (
              <div className="mx-auto mt-2 flex w-[min(740px,calc(100%-24px))] items-center gap-2 rounded-[10px] border border-orange/35 bg-orange-tint/45 px-3 py-1.5 text-[12px] text-ink-2">
                <Lock className="size-3.5 shrink-0 text-orange" />
                <span>
                  外部面具会话（{detail.thread.origin_mask_name || detail.thread.origin_mask_id}）· 仅在对外安全边界内运行，不访问私有上下文。
                </span>
              </div>
            ))}
          {detail && (
            <div className="ws-strap">
              <button onClick={() => openInfo("会话")}>
                <MessagesSquare />
                {isFrontDesk
                  ? "总台"
                  : detail.matter
                    ? "事项会话"
                    : detail.thread.topic
                      ? "话题会话"
                      : "独立会话"}
              </button>
              <button onClick={() => openInfo("执行")}>
                <Activity />
                {(activeRun ?? detail.runs?.at(-1))?.model ||
                  (activeRun ?? detail.runs?.at(-1))?.harness_instance_id ||
                  "执行"}
              </button>
              <button onClick={() => openInfo("上下文")}>
                <Layers />
                上下文
              </button>
              <button onClick={() => openInfo("关联")}>
                <GitFork />
                关联
              </button>
            </div>
          )}
          <div className="focus-actions">
            {isFrontDesk && awayFromTop && (
              <button onClick={() => attentionRef.current?.scrollIntoView({ block: "start" })}>
                ↑ 查看空间动态
              </button>
            )}
            {(hasApproval || detail?.matter?.state === "verifying") && (
              <button onClick={() => decisionRef.current?.scrollIntoView({ block: "center" })}>
                <AlertTriangle />
                {hasApproval ? "待决定 · " + openGatesForStream.length : "核对交付"}
              </button>
            )}
            {unseen && (
              <button
                onClick={() => {
                  const el = scrollRef.current;
                  if (el) el.scrollTop = el.scrollHeight;
                  setUnseen(false);
                  followLatest.current = true;
                }}
              >
                查看最新消息 ↓
              </button>
            )}
          </div>
          <div
            ref={scrollRef}
            onScroll={(e) => {
              const el = e.currentTarget;
              setAwayFromTop(el.scrollTop > 120);
              followLatest.current = el.scrollHeight - el.clientHeight - el.scrollTop < 72;
              if (followLatest.current) setUnseen(false);
            }}
            className="min-h-0 flex-1 overflow-y-auto px-5 py-7"
          >
            <div className="mx-auto flex w-full max-w-[810px] flex-col gap-5">
              {detail && isFrontDesk && (
                <div ref={attentionRef}>
                  <Attention key={spaceId} conversations={conversations} links={links} sources={sources}
                    main={detail.thread.id}
                    streams={activityStreams}
                    gates={gates}
                    matters={matters.filter((m) => m.space_id === spaceId)}
                    open={onSelectStream}
                  />
                  <div className="conversation-divider">常驻主对话</div>
                </div>
              )}
              {detail && !isFrontDesk && (
                <>
                  {detail.matter && (
                    <RelatedTask
                      matter={detail.matter}
                      goals={spaceGoals}
                      events={detail.events ?? []}
                      links={links}
                      onOpenBoard={() => onOpenBoard?.()}
                      onOpenGoal={(gid) => (onOpenGoal ? onOpenGoal(gid) : onGoals())}
                      onOpenSources={sources}
                      onOpenIntegrations={onOpenIntegrations}
                    />
                  )}
                  <div className="ws-shortcuts">
                  <div className="flex items-center justify-between gap-2">
                    <button className="ws-link" onClick={() => openInfo("关联")}>
                      <GitFork />
                      {detail.thread.topic || "归入话题"}
                    </button>
                    <button className="ws-link" onClick={() => openInfo("关联")}>
                      <MessagesSquare />
                      切换会话
                    </button>
                  </div>
                  <div className="flex flex-wrap gap-2">
                    {detail.thread.state === "open" && (
                      <Schedule threadId={detail.thread.id} refresh={loadDetail} />
                    )}
                    {detail.runs.length > 0 && (
                      <button className="ws-link" onClick={() => openInfo("执行")}>
                        <Activity />
                        查看执行过程
                      </button>
                    )}
                  </div>
                  <button className="ws-context" onClick={() => openInfo("上下文")}>
                    <Layers />
                    本会话 · {detail.turns.length} 轮对话 · {desk.docs.length} 份附件
                    {detail.matter?.context_pack ? " · 已关联事项上下文" : ""}
                    <ChevronRight />
                  </button>
                </div>
                </>
              )}
              {isFrontDesk && activeSpace?.subscription.state === "muted" && (
                <div className="flex flex-wrap items-center justify-between gap-2 rounded-[10px] border border-line bg-surface px-3.5 py-2 text-[12.5px] text-ink-2">
                  <span>
                    该空间当前处于 <strong className="text-ink">静音</strong> 状态，非紧急外发通知已抑制。
                  </span>
                  <button
                    type="button"
                    onClick={() => {
                      void api
                        .updateSpaceSubscription(activeSpace.id, { state: "active" })
                        .then(async () => {
                          await onRefreshStreams();
                          onNotify("success", `已恢复「${activeSpace.name}」正常通知`);
                        })
                        .catch((err) =>
                          onNotify("error", err instanceof Error ? err.message : "操作失败"),
                        );
                    }}
                    className="rounded-[6px] border border-line px-2.5 py-0.5 text-[11.5px] font-medium text-ink hover:bg-hover"
                  >
                    恢复通知
                  </button>
                </div>
              )}
              {detail && (
                <ThreadProgressTrail
                  steps={detail.steps ?? []}
                  runs={detail.runs ?? []}
                  timers={timers}
                  agentLabel={detail.thread?.origin_mask_id || undefined}
                  onCancelTimer={handleCancelTimer}
                  onResumePlan={
                    detail.matter &&
                    detail.matter.state !== "done" &&
                    detail.matter.state !== "canceled"
                      ? handleResumePlan
                      : undefined
                  }
                />
              )}

              {loading && !detail ? (
                <div className="py-12 text-center text-[13px] text-ink-3">加载中…</div>
              ) : (detail?.turns?.length ?? 0) === 0 && !(pendingSend && pendingSend.targetKey === draftKey) ? (
                (() => {
                  const stepRuns = (detail?.runs ?? []).filter((r) => Boolean(r.step_id) && !r.turn_id);
                  if (stepRuns.length > 0) {
                    const stepNameById = new Map<string, string>();
                    for (const st of detail?.steps ?? []) {
                      stepNameById.set(st.id, st.name || st.id);
                    }
                    return (
                      <div className="space-y-4">
                        {detail?.matter?.context_pack?.intent && (
                          <div className="ade-card space-y-1.5 p-4 text-[13px] text-ink-2">
                            <div className="flex items-center justify-between gap-2">
                              <span className="text-[11.5px] font-medium text-ink-3">事项目标</span>
                              <span className="rounded-full bg-inset px-2 py-0.5 font-mono text-[11px] text-ink-3">
                                {matterStatus(detail.matter)}
                              </span>
                            </div>
                            <MarkdownText text={detail.matter.context_pack.intent} />
                          </div>
                        )}
                        {stepRuns.map((run, idx) => (
                          <div key={run.id} className="space-y-1.5">
                            <div className="flex items-center gap-2 px-1 text-[11.5px] text-ink-3">
                              <span className="inline-flex size-4 items-center justify-center rounded-full bg-inset font-mono text-[10px] font-semibold text-ink-2">
                                {idx + 1}
                              </span>
                              <span className="font-mono font-medium text-ink-2">
                                {stepNameById.get(run.step_id ?? "") ?? "step"}
                              </span>
                              {run.node_id && <span className="font-mono">@{run.node_id}</span>}
                            </div>
                            <AgentTurnCard
                              run={run}
                              events={eventsByRun.get(run.id) ?? []}
                              nodes={nodes}
                              isLatest={idx === stepRuns.length - 1}
                              resumed={isSessionResumedRun(run)}
                              onCopyResume={(cmd) => {
                                void navigator.clipboard?.writeText(cmd);
                                onNotify("info", "已复制恢复命令");
                              }}
                              onStopRun={(rid) => {
                                void stopExecution(rid);
                              }}
                              onOpenInspector={(tab) =>
                                tab === "files"
                                  ? desk.open({ kind: "changes", source: runSource(run) })
                                  : openInfo("执行")
                              }
                            />
                          </div>
                        ))}
                      </div>
                    );
                  }
                  return !isFrontDesk && detail?.matter?.context_pack?.intent ? (
                    <div className="ade-card mx-auto my-6 w-full max-w-[600px] space-y-3.5 p-5">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <span className="text-[14.5px] font-semibold text-ink">{headerTitle}</span>
                        <span className="rounded-full bg-inset px-2.5 py-0.5 font-mono text-[11px] text-ink-3">
                          {matterStatus(detail.matter)}
                        </span>
                      </div>
                      <div className="space-y-1 text-[13px] leading-relaxed text-ink-2">
                        <div className="text-[11.5px] font-medium text-ink-3">事项任务目标</div>
                        <MarkdownText text={detail.matter.context_pack.intent} />
                      </div>
                      {detail.matter.context_pack.background && (
                        <details className="rounded-[8px] border border-line bg-inset/60 px-3 py-2 text-[12px] text-ink-3">
                          <summary className="cursor-pointer select-none font-medium text-ink-2">
                            查看来源对话上下文快照
                          </summary>
                          <pre className="mt-2 max-h-48 overflow-y-auto whitespace-pre-wrap font-mono text-[11.5px] text-ink-2">
                            {detail.matter.context_pack.background}
                          </pre>
                        </details>
                      )}
                      <div className="flex flex-wrap items-center justify-between gap-2 pt-1">
                        <span className="text-[12px] text-ink-3">
                          {hasApproval ? "请先处理下方的审批。" : "该事项尚未开始首轮执行，可在下方补充指令。"}
                        </span>
                        <button
                          type="button"
                          disabled={sending || waiting || hasApproval}
                          onClick={() => {
                            const intentPrompt = detail.matter?.context_pack?.intent?.trim();
                            if (!intentPrompt || !effectiveThreadId) return;
                            setSending(true);
                            void api
                              .sendThreadTurn(effectiveThreadId, {
                                ...preference,
                                prompt: intentPrompt,
                              })
                              .then(async () => {
                                await Promise.all([loadDetail(), onRefreshStreams()]);
                              })
                              .catch((err) => {
                                onNotify("error", err instanceof Error ? err.message : "派工启动失败");
                              })
                              .finally(() => setSending(false));
                          }}
                          className="h-8 rounded-[8px] bg-ink px-3.5 text-[12.5px] font-medium text-canvas hover:opacity-90 disabled:opacity-50"
                        >
                          {sending ? "启动中…" : "立即开始执行"}
                        </button>
                      </div>
                    </div>
                  ) : (
                    <div className="mx-auto my-8 max-w-[460px] space-y-3 rounded-[14px] border border-dashed border-line-strong bg-surface/60 px-6 py-10 text-center">
                      {isFrontDesk && activeSpace && (
                        <div className="flex justify-center">
                          <span className={`size-2.5 rounded-full ${activeSpaceTone.dotClass}`} />
                        </div>
                      )}
                      <div className="text-[15px] font-semibold text-ink">
                        {isFrontDesk
                          ? activeSpace
                            ? `${activeSpace.name} · 主对话`
                            : "随时在总台说任何事"
                          : headerTitle}
                      </div>
                      <p className="text-[13px] leading-relaxed text-ink-3">
                        {isFrontDesk
                          ? `独立隔离上下文（${activeSpace ? formatSpaceNodeSummary(activeSpace, nodes.length) : "默认节点策略"}）· 轻问答原地直答 · 重活自动拆并发泳道 · 输入 @ 可直达会话`
                          : "当前锁定在这个会话里，所有补充都在独立上下文中连续推进。"}
                      </p>
                      {isFrontDesk && activeSpace && (
                        <div className="flex flex-wrap justify-center gap-2 pt-1">
                          <button
                            type="button"
                            onClick={() => onOpenManageSpace(activeSpace.id, "repos")}
                            className="h-8 rounded-full border border-line bg-surface px-3.5 text-[12px] font-medium text-ink-2 transition-colors hover:border-line-strong hover:text-ink"
                          >
                            项目与仓库
                          </button>
                          <button
                            type="button"
                            onClick={() => onOpenManageSpace(activeSpace.id, "overview")}
                            className="h-8 rounded-full border border-line bg-surface px-3.5 text-[12px] font-medium text-ink-2 transition-colors hover:border-line-strong hover:text-ink"
                          >
                            配置节点策略
                          </button>
                          <button
                            type="button"
                            onClick={onOpenCreateSpace}
                            className="h-8 rounded-full border border-line bg-surface px-3.5 text-[12px] font-medium text-ink-2 transition-colors hover:border-line-strong hover:text-ink"
                          >
                            新建隔离空间
                          </button>
                        </div>
                      )}
                    </div>
                  );
                })()
              ) : (
                <>
                  {(detail?.turns ?? []).map((t, i, arr) => renderTurn(t, i, arr.length))}
                  {(() => {
                    const stepRuns = (detail?.runs ?? []).filter((r) => Boolean(r.step_id) && !r.turn_id);
                    if (stepRuns.length === 0) return null;
                    const stepNameById = new Map<string, string>();
                    for (const st of detail?.steps ?? []) {
                      stepNameById.set(st.id, st.name || st.id);
                    }
                    return (
                      <div className="space-y-4 border-t border-line/70 pt-4">
                        <div className="flex items-center justify-between px-1 text-[11.5px] font-medium text-ink-3">
                          <span>推进计划执行记录</span>
                          <span className="font-mono">{stepRuns.length} 次</span>
                        </div>
                        {stepRuns.map((run, idx) => (
                          <div key={run.id} className="space-y-1.5">
                            <div className="flex items-center gap-2 px-1 text-[11.5px] text-ink-3">
                              <span className="inline-flex size-4 items-center justify-center rounded-full bg-inset font-mono text-[10px] font-semibold text-ink-2">
                                {idx + 1}
                              </span>
                              <span className="font-mono font-medium text-ink-2">
                                {stepNameById.get(run.step_id ?? "") ?? "step"}
                              </span>
                              {run.node_id && <span className="font-mono">@{run.node_id}</span>}
                            </div>
                            <AgentTurnCard
                              run={run}
                              events={eventsByRun.get(run.id) ?? []}
                              nodes={nodes}
                              isLatest={idx === stepRuns.length - 1}
                              resumed={isSessionResumedRun(run)}
                              onCopyResume={(cmd) => {
                                void navigator.clipboard?.writeText(cmd);
                                onNotify("info", "已复制恢复命令");
                              }}
                              onStopRun={(rid) => {
                                void stopExecution(rid);
                              }}
                              onOpenInspector={(tab) =>
                                tab === "files"
                                  ? desk.open({ kind: "changes", source: runSource(run) })
                                  : openInfo("执行")
                              }
                            />
                          </div>
                        ))}
                      </div>
                    );
                  })()}
                </>
              )}

              {latest && !latest.turn_id && <RunFiles desk={desk} run={latest} />}
              {desk.docs.length > 0 && (
                <div className="ws-assets">
                  {desk.docs.map((doc) => (
                    <button key={doc.id} onClick={() => desk.open({ kind: "attachment", doc })}>
                      <Files />
                      {doc.name}
                    </button>
                  ))}
                </div>
              )}
              {/* Optimistic 0ms User Bubble + Live Triage/Dispatch Status */}
              {pendingSend && pendingSend.targetKey === draftKey && (
                <div className="ade-view-enter space-y-3">
                  <div className="flex flex-col items-end gap-1">
                    <div className="flex items-center gap-1.5 text-[11px] text-ink-3">
                      <span className="inline-flex items-center rounded-full border border-line bg-surface px-2 py-0.5 text-[10.5px] text-ink-3">
                        Web · 我
                      </span>
                      <span className="tabular-nums">{formatTurnClock(pendingSend.createdAt)}</span>
                    </div>
                    <div className="max-w-[84%] space-y-2 rounded-[18px] bg-inset px-4 py-2.5 text-[14.5px] leading-[1.6] text-ink break-words">
                      {pendingSend.attachments && pendingSend.attachments.length > 0 && (
                        <TurnAttachments attachments={pendingSend.attachments} spaceId={attachmentSpaceId} />
                      )}
                      {pendingSend.text && <MarkdownText text={pendingSend.text} />}
                    </div>
                  </div>
                  <div className="flex items-center gap-2 pl-1 text-[12.5px] text-ink-3">
                    <span className="ade-live-dot size-1.5 rounded-full bg-accent text-accent" />
                    <span>
                      {pendingSend.isFrontDesk ? "正在发送到总台…" : "正在发送到会话…"}
                    </span>
                  </div>
                </div>
              )}

              {detail?.matter &&
                detail.matter.state === "done" &&
                recentAcceptedMatterId === detail.matter.id && (
                  <div className="acceptance-undo-bar" role="status">
                    <span>已一键验收并归档。撤销仅将事项恢复为「进行中」（已取消的审批或已释放队列不会自动恢复）：</span>
                    <button
                      type="button"
                      disabled={movingMatter}
                      onClick={() => void handleMoveMatter("active", "撤销一键验收")}
                    >
                      撤销验收
                    </button>
                    <button
                      type="button"
                      className="acceptance-undo-close"
                      onClick={() => setRecentAcceptedMatterId("")}
                    >
                      知道了
                    </button>
                  </div>
                )}

              {detail && (detail.gates.length > 0 || detail.matter?.state === "verifying") && (
                <div key={detail.thread.id} ref={decisionRef} className="decision-stack">
                  <Decisions
                    gates={detail.gates}
                    runs={detail.runs}
                    matter={detail.matter}
                    refresh={refreshDecision}
                    onNotice={onNotify}
                  />
                  {detail.matter?.state === "verifying" && !activeRun && !hasApproval && (
                    <Acceptance
                      matter={detail.matter}
                      runs={detail.runs}
                      move={handleMoveMatter}
                      files={desk.reveal}
                    />
                  )}
                </div>
              )}
            </div>
          </div>

          {/* Clean Single-Focus Composer */}
          <div className="shrink-0 px-5 pt-2 pb-4">
            <div className="relative mx-auto w-full max-w-[810px]">
              {/* @ Topic Direct Route Popover (Layer 0, 0ms) */}
              {isFrontDesk && mention && mentionTargets.length > 0 && (
                <div className="absolute bottom-[calc(100%+8px)] left-0 z-30 flex w-full max-w-[340px] flex-col gap-0.5 rounded-[11px] border border-line-strong bg-surface p-1.5 shadow-overlay">
                  <div className="px-2.5 py-1 text-[11px] text-ink-3">选择会话继续讨论</div>
                  {mentionTargets.map((st) => (
                    <button
                      key={st.id}
                      type="button"
                      onClick={() => {
                        onDraftChange(draftKey, draft.slice(0, draft.lastIndexOf("@")));
                        setRouteTargetId(st.id);
                        setMentionOpen(false);
                        window.setTimeout(() => inputRef.current?.focus(), 10);
                      }}
                      className="flex w-full items-center justify-between gap-2 rounded-[7px] px-2.5 py-1.5 text-left text-[12.5px] text-ink hover:bg-hover"
                    >
                      <span className="truncate">{st.title}</span>
                      <span className="shrink-0 text-[11px] text-ink-3">
                        {streamStatus(st)}
                      </span>
                    </button>
                  ))}
                </div>
              )}

              {blockedDispatch?.key === draftKey && (
                <div
                  role="alert"
                  className="mb-2 flex items-start gap-2 rounded-[10px] border border-orange/30 bg-orange-tint p-3 text-[13px] text-ink"
                >
                  <AlertTriangle className="size-4 shrink-0 text-orange" />
                  <span className="flex-1">{blockedDispatch.message} 草稿已保留，不会自动重试。</span>
                  <button aria-label="关闭预算提示" onClick={() => setBlockedDispatch(null)}>
                    <X size={15} />
                  </button>
                </div>
              )}
              {/* Quiet Inline 409 disjoint_repo_nodes Split Sheet */}
              {disjointState &&
                (() => {
                  const entries = Object.entries(disjointState.repoNodes);
                  const firstRepoId = entries[0]?.[0];
                  const firstLabel = firstRepoId ? resolveRepoLabel(firstRepoId) : "";
                  return (
                    <div className="mb-2.5 rounded-[16px] border border-line-strong bg-surface p-4 shadow-card">
                      <div className="flex items-start justify-between gap-3">
                        <div className="flex min-w-0 items-start gap-2.5">
                          <AlertTriangle className="mt-0.5 size-4 shrink-0 text-[var(--orange)]" />
                          <div className="min-w-0">
                            <div className="text-[13.5px] font-semibold text-ink">
                              所选仓库没有共同可用的主机
                            </div>
                            <p className="mt-0.5 text-[12px] leading-relaxed text-ink-3">
                              各仓库仅在不同主机上通过了{repoAccessLabel(repoAccessMode)}
                              校验，无法在单次执行中同时挂载。
                            </p>
                          </div>
                        </div>
                        <button
                          type="button"
                          aria-label="关闭提示"
                          onClick={() => setDisjointState(null)}
                          className="inline-flex size-6 shrink-0 items-center justify-center rounded-full text-ink-3 transition-colors hover:bg-hover hover:text-ink"
                        >
                          <X className="size-3.5" />
                        </button>
                      </div>

                      <div className="mt-3 divide-y divide-line-soft rounded-[12px] bg-inset px-3">
                        {entries.map(([repoId, hostIds]) => (
                          <div
                            key={repoId}
                            className="flex flex-wrap items-center justify-between gap-2 py-2"
                          >
                            <span className="inline-flex items-center gap-1.5 text-[12.5px] font-medium text-ink">
                              <RepoKindIcon
                                vcsType={repoMap.get(repoId)?.vcs_type}
                                size={14}
                                className="text-ink-3"
                              />
                              <span>{resolveRepoLabel(repoId)}</span>
                            </span>
                            <div className="flex flex-wrap items-center gap-1.5">
                              {hostIds.length === 0 ? (
                                <span className="text-[11.5px] text-ink-3">暂无可用主机</span>
                              ) : (
                                hostIds.map((nid) => {
                                  const host = nodeMap.get(nid);
                                  return (
                                    <span
                                      key={nid}
                                      className="inline-flex items-center gap-1.5 rounded-full border border-line bg-surface px-2.5 py-0.5 text-[11.5px] text-ink-2"
                                    >
                                      <NodeIcon
                                        node={host}
                                        nodeId={nid}
                                        size={12}
                                        status={host?.state === "online" ? "online" : "offline"}
                                        ringClassName="ring-surface"
                                      />
                                      <span>{resolveNodeDisplayName(nid, nodeMap)}</span>
                                    </span>
                                  );
                                })
                              )}
                            </div>
                          </div>
                        ))}
                      </div>

                      <div className="mt-3 flex flex-wrap items-center gap-2">
                        {entries.length >= 2 && (
                          <button
                            type="button"
                            disabled={splittingDisjoint}
                            onClick={() => void handleSplitDisjoint()}
                            className="h-8 rounded-full bg-ink px-3.5 text-[12px] font-medium text-canvas transition-opacity hover:opacity-90 disabled:opacity-50"
                          >
                            {splittingDisjoint ? "正在拆分…" : `拆分为 ${entries.length} 步执行`}
                          </button>
                        )}
                        {firstRepoId && (
                          <button
                            type="button"
                            onClick={() => {
                              setSelectedRepoIds([firstRepoId]);
                              setDisjointState(null);
                            }}
                            className="h-8 rounded-full border border-line-strong bg-surface px-3 text-[12px] font-medium text-ink transition-colors hover:bg-hover"
                          >
                            仅保留 {firstLabel}
                          </button>
                        )}
                        <button
                          type="button"
                          onClick={() => onOpenManageSpace(activeSpace?.id ?? spaceId, "repos")}
                          className="h-8 rounded-full px-2.5 text-[12px] text-ink-2 transition-colors hover:bg-hover hover:text-ink"
                        >
                          去绑定主机
                        </button>
                        <button
                          type="button"
                          onClick={() =>
                            setDisjointState((prev) => (prev ? { ...prev, showRaw: !prev.showRaw } : null))
                          }
                          className="ml-auto inline-flex items-center gap-1 text-[11.5px] text-ink-3 transition-colors hover:text-ink-2"
                        >
                          {disjointState.showRaw ? (
                            <ChevronDown className="size-3" />
                          ) : (
                            <ChevronRight className="size-3" />
                          )}
                          <span>详情</span>
                        </button>
                      </div>

                      {disjointState.showRaw && (
                        <pre className="mt-2.5 max-h-40 overflow-auto rounded-[10px] bg-inset p-2.5 font-mono text-[11px] leading-relaxed text-ink-2">
                          {JSON.stringify(
                            { code: "disjoint_repo_nodes", repo_nodes: disjointState.repoNodes },
                            null,
                            2,
                          )}
                        </pre>
                      )}
                    </div>
                  );
                })()}

              {waiting && detail && (
                <div className="approval-hold">
                  <Lock size={14} />
                  审批期间可以保留草稿，暂时无法发送。
                  <button onClick={() => decisionRef.current?.scrollIntoView({ block: "center" })}>
                    查看审批
                  </button>
                </div>
              )}
              {/* Serial Queue Strip (shown for both Front-Desk main thread and working streams) */}
              {queuedInbox.length > 0 && (
                <div className="mb-2 space-y-1.5 rounded-[10px] border border-line bg-inset px-3 py-2 text-[12px] text-ink-2">
                  <div className="flex items-center justify-between gap-2">
                    <span>
                      {activeRun?.state === "outcome_unknown"
                        ? `上一轮等待节点对账，已排队 ${queuedInbox.length} 条消息`
                        : `已排队 ${queuedInbox.length} 条补充（本轮结束后自动合并）`}
                    </span>
                    <div className="flex items-center gap-2.5 shrink-0">
                      {activeRun && !waiting && activeRun.state !== "outcome_unknown" && (
                        <button
                          type="button"
                          onClick={() => void handleInterruptQueued()}
                          className="font-medium text-accent hover:underline"
                        >
                          立刻打断切入
                        </button>
                      )}
                      <button
                        type="button"
                        onClick={() => void handleClearQueuedInbox()}
                        className="text-[11.5px] text-ink-3 hover:text-ink hover:underline"
                      >
                        清空
                      </button>
                    </div>
                  </div>
                  <div className="max-h-24 space-y-1 overflow-y-auto">
                    {queuedInbox.map((it, idx) => (
                      <div
                        key={it.id}
                        className="flex items-center justify-between gap-2 rounded-[6px] bg-surface/80 px-2 py-1 text-[11.5px] text-ink-2"
                      >
                        <span className="min-w-0 truncate">
                          <span className="mr-1.5 font-mono text-ink-3">{idx + 1}.</span>
                          {it.source_channel && it.source_channel !== "web" && (
                            <span className="mr-1.5 rounded bg-inset px-1 py-0.5 font-mono text-[10px] text-ink-3">
                              {it.source_channel}
                            </span>
                          )}
                          {it.prompt || "（仅附件）"}
                          {it.attachments && it.attachments.length > 0 && (
                            <span className="ml-1.5 text-ink-3">
                              · {summarizeAttachmentBadge(it.attachments)}
                            </span>
                          )}
                        </span>
                        <button
                          type="button"
                          onClick={() => void handleClearQueuedInbox(it.id)}
                          className="shrink-0 text-[11px] text-ink-3 hover:text-ink"
                          aria-label="取消该条排队消息"
                        >
                          移除
                        </button>
                      </div>
                    ))}
                  </div>
                </div>
              )}

              <div
                ref={anchorContainerRef}
                className="relative rounded-[16px] border border-line-strong bg-surface px-3.5 py-2.5 transition-colors focus-within:border-ink-3"
              >
                {/* Floating Project / Repository Anchor Popover */}
                {anchorOpen && hasTopologyAnchors && (
                  <div className="absolute bottom-[calc(100%+8px)] left-0 z-30 w-full max-w-[390px] rounded-[16px] border border-line-strong bg-surface p-3 shadow-overlay">
                    <div className="flex items-center justify-between gap-2 pb-2">
                      <span className="text-[12px] font-semibold text-ink">关联项目与仓库</span>
                      <button
                        type="button"
                        onClick={() => {
                          setAnchorOpen(false);
                          onOpenManageSpace(activeSpace?.id ?? spaceId, "repos");
                        }}
                        className="text-[11.5px] text-ink-3 transition-colors hover:text-ink"
                      >
                        管理
                      </button>
                    </div>

                    {spaceProjects.length > 0 && (
                      <div className="mb-2.5">
                        <div className="mb-1.5 text-[11px] text-ink-3">项目</div>
                        <div className="flex flex-wrap gap-1.5">
                          {spaceProjects.map((proj) => {
                            const active = selectedProjectId === proj.id;
                            return (
                              <button
                                key={proj.id}
                                type="button"
                                onClick={() => toggleProjectAnchor(proj)}
                                className={`inline-flex items-center gap-1.5 rounded-full border px-2.5 py-1 text-[12px] transition-colors ${
                                  active
                                    ? "border-ink bg-ink font-medium text-canvas"
                                    : "border-line bg-canvas text-ink-2 hover:border-line-strong hover:text-ink"
                                }`}
                              >
                                <Folder className="size-3 shrink-0" />
                                <span className="max-w-[160px] truncate">{proj.title}</span>
                                <span
                                  className={`text-[10.5px] ${
                                    active ? "text-canvas/70" : "text-ink-3"
                                  }`}
                                >
                                  {proj.repositories?.length ?? 0}
                                </span>
                              </button>
                            );
                          })}
                        </div>
                      </div>
                    )}

                    {orderedSpaceRepos.length > 0 && (
                      <div>
                        <div className="mb-1 text-[11px] text-ink-3">代码仓库</div>
                        <p className="mb-2 text-[11px] text-ink-3">
                          新建 Git 工作树时优先采用 origin 的默认分支。本地未推送的提交和未提交的改动可能不在其中。
                        </p>
                        <div className="max-h-52 space-y-0.5 overflow-y-auto pr-0.5">
                          {orderedSpaceRepos.map((repo) => {
                            const checked = selectedRepoIds.includes(repo.id);
                            const alias = aliasByRepoId.get(repo.id);
                            const usableBindings = (repo.bindings ?? []).filter((b) =>
                              repoVerifyAllows(b.verify_status, repoAccessMode),
                            );
                            return (
                              <button
                                key={repo.id}
                                type="button"
                                onClick={() => toggleRepoAnchor(repo.id)}
                                className={`flex w-full items-center justify-between gap-2.5 rounded-[10px] px-2.5 py-2 text-left transition-colors ${
                                  checked ? "bg-inset text-ink" : "text-ink-2 hover:bg-hover"
                                }`}
                              >
                                <div className="flex min-w-0 items-center gap-2">
                                  <span
                                    className={`inline-flex size-4 shrink-0 items-center justify-center rounded-[5px] border transition-colors ${
                                      checked
                                        ? "border-ink bg-ink text-canvas"
                                        : "border-line-strong bg-surface"
                                    }`}
                                  >
                                    {checked && <Check className="size-2.5 stroke-[2.5]" />}
                                  </span>
                                  <RepoKindIcon vcsType={repo.vcs_type} size={15} className="text-ink-2" />
                                  <div className="min-w-0">
                                    <div className="truncate text-[12.5px] font-medium text-ink">
                                      {alias || repo.name || repo.slug}
                                    </div>
                                    <div className="truncate text-[11px] text-ink-3">
                                      {repo.vcs_type === "directory"
                                        ? "普通目录 · 原目录写互斥"
                                        : alias && alias !== repo.name
                                          ? `${repo.name}${repo.default_branch ? ` · ${repo.default_branch}` : ""}`
                                          : repo.default_branch || "git"}
                                    </div>
                                  </div>
                                </div>
                                <div className="flex shrink-0 items-center gap-1.5">
                                  {usableBindings.length > 0 ? (
                                    usableBindings.slice(0, 3).map((b) => {
                                      const host = nodeMap.get(b.node_id);
                                      return (
                                        <span
                                          key={b.node_id}
                                          title={resolveNodeDisplayName(b.node_id, nodeMap)}
                                          className="inline-flex size-6 items-center justify-center rounded-full border border-line bg-surface text-ink-2"
                                        >
                                          <NodeIcon
                                            node={host}
                                            nodeId={b.node_id}
                                            size={12}
                                            status={host?.state === "online" ? "online" : "offline"}
                                            ringClassName="ring-surface"
                                          />
                                        </span>
                                      );
                                    })
                                  ) : (
                                    <span className="text-[11px] text-ink-3">
                                      未通{repoAccessLabel(repoAccessMode)}
                                    </span>
                                  )}
                                  {usableBindings.length > 3 && (
                                    <span className="text-[11px] text-ink-3">
                                      +{usableBindings.length - 3}
                                    </span>
                                  )}
                                </div>
                              </button>
                            );
                          })}
                        </div>
                      </div>
                    )}

                    <div className="mt-2.5 flex items-center justify-between gap-2 border-t border-line-soft pt-2.5">
                      <div className="inline-flex items-center rounded-full bg-inset p-0.5 text-[11.5px]">
                        {(["read_write", "read_only"] as const).map((mode) => {
                          const active = repoAccessMode === mode;
                          return (
                            <button
                              key={mode}
                              type="button"
                              onClick={() => {
                                setRepoAccessMode(mode);
                                setDisjointState(null);
                              }}
                              className={`rounded-full px-2.5 py-0.5 transition-colors ${
                                active
                                  ? "bg-surface font-medium text-ink shadow-hairline"
                                  : "text-ink-3 hover:text-ink-2"
                              }`}
                            >
                              {repoAccessLabel(mode)}
                            </button>
                          );
                        })}
                      </div>
                      {(selectedProjectId || selectedRepoIds.length > 0) && (
                        <button
                          type="button"
                          onClick={() => {
                            setSelectedProjectId(null);
                            setSelectedRepoIds([]);
                            setDisjointState(null);
                          }}
                          className="text-[11.5px] text-ink-3 transition-colors hover:text-ink"
                        >
                          清空
                        </button>
                      )}
                    </div>
                  </div>
                )}

                {routeTarget && (
                  <div className="mb-2 flex items-center">
                    <span className="inline-flex items-center gap-1.5 rounded-[6px] bg-accent-tint px-2 py-0.5 text-[12px] font-medium text-accent">
                      给：{routeTarget.title}
                      <button
                        type="button"
                        onClick={() => setRouteTargetId(null)}
                        className="font-bold hover:opacity-75"
                      >
                        ×
                      </button>
                    </span>
                  </div>
                )}

                {richPasteUndo && (
                  <RichPasteBanner
                    onUndo={() => {
                      const u = richPasteUndo;
                      onDraftChange(
                        draftKey,
                        u.previous.slice(0, u.start) + u.plain + u.previous.slice(u.end),
                      );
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
                      applyMarkdownFormat(inputRef.current, draft, action, (next) =>
                        onDraftChange(draftKey, next),
                      )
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
                ) : (
                  <div className="compose-controls">
                    <button
                      type="button"
                      disabled={sending}
                      onClick={() => fileInputRef.current?.click()}
                      title="添加图片或文件"
                      aria-label="添加图片或文件"
                      className="inline-flex size-8 shrink-0 items-center justify-center rounded-full text-ink-3 transition-colors hover:bg-hover hover:text-ink disabled:opacity-35"
                    >
                      <Plus className="size-4" />
                    </button>
                    {mdBarOpen && mdMode === "preview" ? (
                      <div className="compose-preview max-h-40 min-h-[32px] flex-1 overflow-y-auto px-1 py-0.5 text-[14px]">
                        {draft.trim() ? (
                          <MarkdownText text={draft} />
                        ) : (
                          <span className="text-[13px] text-ink-3">暂无可预览内容</span>
                        )}
                      </div>
                    ) : (
                      <textarea
                        ref={inputRef}
                        rows={1}
                        value={draft}
                        onPaste={handleComposerPaste}
                        onChange={(e) => {
                          const val = e.target.value;
                          onDraftChange(draftKey, val);
                          if (richPasteUndo) setRichPasteUndo(null);
                          if (isFrontDesk) {
                            setMentionOpen(/(?:^|\s)@[^@\s]*$/u.test(val));
                          }
                        }}
                        onKeyDown={(e) => {
                          if (isImeComposing(e)) return;
                          if (e.key === "Enter" && !e.shiftKey) {
                            e.preventDefault();
                            void handleSend(false);
                          } else if (e.key === "Escape" && mentionOpen) {
                            setMentionOpen(false);
                          }
                        }}
                        placeholder={
                          isFrontDesk
                            ? "说任何事，支持粘贴/拖拽图片与文件，或 @ 会话…"
                            : activeRun
                              ? "补充指令或附件（仅排本会话队列）…"
                              : "继续这个会话，支持粘贴/拖拽图片与文件…"
                        }
                        className="max-h-32 min-h-[24px] flex-1 resize-none border-none bg-transparent text-[14px] leading-relaxed text-ink outline-none placeholder:text-ink-3"
                      />
                    )}
                    <DispatchControl
                      key={draftKey}
                      nodes={availableNodes}
                      value={preference}
                      disabled={waiting || sending}
                      change={(dispatch) => desk.patch({ dispatch })}
                    />
                    <MarkdownToolbarToggle open={mdBarOpen} disabled={sending} onToggle={handleToggleMdBar} />
                    <VoiceRecorderTrigger disabled={sending} onStart={() => setRecording(true)} />
                    <button
                      type="button"
                      disabled={!canSend}
                      onClick={() => void handleSend(false)}
                      aria-label="发送"
                      className="inline-flex size-8 shrink-0 items-center justify-center rounded-full bg-ink text-canvas transition-opacity hover:opacity-88 disabled:opacity-35"
                    >
                      <ArrowUp className="size-4" />
                    </button>
                  </div>
                )}

                {hasTopologyAnchors && (
                  <div className="mt-2 flex flex-wrap items-center gap-1.5 border-t border-line-soft pt-2">
                    {selectedProject && (
                      <span className="inline-flex items-center gap-1 rounded-full bg-inset px-2.5 py-0.5 text-[11.5px] font-medium text-ink">
                        <Folder className="size-3 text-ink-3" />
                        <span className="max-w-[140px] truncate">{selectedProject.title}</span>
                        <button
                          type="button"
                          aria-label={`移除项目 ${selectedProject.title}`}
                          onClick={() => {
                            setSelectedProjectId(null);
                            setDisjointState(null);
                          }}
                          className="ml-0.5 text-ink-3 hover:text-ink"
                        >
                          <X className="size-3" />
                        </button>
                      </span>
                    )}
                    {selectedRepoIds.map((rid) => {
                      const label = resolveRepoLabel(rid);
                      return (
                        <span
                          key={rid}
                          className="inline-flex items-center gap-1 rounded-full border border-line bg-canvas px-2.5 py-0.5 text-[11.5px] text-ink-2"
                        >
                          <RepoKindIcon vcsType={repoMap.get(rid)?.vcs_type} size={12.5} className="text-ink-3" />
                          <span className="max-w-[140px] truncate">{label}</span>
                          <button
                            type="button"
                            aria-label={`移除仓库 ${label}`}
                            onClick={() => toggleRepoAnchor(rid)}
                            className="ml-0.5 text-ink-3 hover:text-ink"
                          >
                            <X className="size-3" />
                          </button>
                        </span>
                      );
                    })}
                    {selectedRepoIds.length > 0 && (
                      <button
                        type="button"
                        onClick={() => {
                          setRepoAccessMode((m) =>
                            m === "read_write" ? "read_only" : "read_write",
                          );
                          setDisjointState(null);
                        }}
                        title="点击切换读写 / 只读权限"
                        className="inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11px] text-ink-3 transition-colors hover:bg-hover hover:text-ink"
                      >
                        {repoAccessMode === "read_only" ? (
                          <Lock className="size-3" />
                        ) : (
                          <Pencil className="size-3" />
                        )}
                        <span>{repoAccessLabel(repoAccessMode)}</span>
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={() => setAnchorOpen((v) => !v)}
                      className={`inline-flex items-center gap-1 rounded-full px-2 py-0.5 text-[11.5px] transition-colors ${
                        anchorOpen
                          ? "bg-inset font-medium text-ink"
                          : "text-ink-3 hover:bg-hover hover:text-ink"
                      }`}
                    >
                      <Plus className="size-3" />
                      <span>{selectedRepoIds.length > 0 || selectedProject ? "调整" : "关联目录/仓库"}</span>
                    </button>
                  </div>
                )}
              </div>

              <div className="mt-1.5 flex items-center justify-between px-1 text-[11.5px] text-ink-3">
                <span>
                  {isFrontDesk ? "支持 @ 会话直达 · ⌘K 秒切" : "当前锁定在本会话 · 切换自动保留草稿"}
                </span>
                {!isFrontDesk && activeRun && canSend && (
                  <button
                    type="button"
                    onClick={() => void handleSend(true)}
                    className="text-accent hover:underline"
                  >
                    发送并立刻打断
                  </button>
                )}
              </div>
            </div>
          </div>
        </div>

        {showDock && (
          <Suspense fallback={<span>打开文件…</span>}>
            <Dock key={desk.id} desk={desk} />
          </Suspense>
        )}
        {drawerOpen && (
          <aside className="ws-details shrink-0 space-y-4 overflow-y-auto border-l border-line bg-page p-4 text-[13px] text-ink-2">
            <div className="flex justify-between gap-2">
              <strong className="truncate">{headerTitle}</strong>
              <button aria-label="关闭详情" onClick={() => setDrawerOpen(false)}>
                <X size={16} />
              </button>
            </div>
            <div className="ws-strap">
              {["会话", "执行", "上下文", "关联"].map((s) => (
                <button key={s} aria-pressed={info === s} onClick={() => setInfo(s)}>
                  {s}
                </button>
              ))}
            </div>
            {detail && (
              <SessionInfo
                matters={matters}
                cite={
                  desk.locked
                    ? undefined
                    : (text) => {
                        setDrawerOpen(false);
                        desk.cite(text, false);
                      }
                }
                info={info}
                detail={detail}
                nodes={nodes}
                timers={timers}
                onSelect={onSelectStream}
                onFiles={desk.reveal}
                onRefresh={async () => {
                  await loadDetail();
                  await onRefreshStreams();
                }}
              />
            )}
            {info === "会话" && (
              <>
                {isFrontDesk ? (
                  <>
                    <div className="space-y-1.5">
                      <div className="text-[11px] font-semibold text-ink-3">最近一次分诊</div>
                      {lastTrace ? (
                        <div className="space-y-1.5 rounded-[9px] border border-line bg-surface p-3">
                          <div className="font-mono text-[11.5px] font-medium text-ink">
                            {lastTrace.decision}
                          </div>
                          <div className="text-[11px] text-ink-3">
                            {lastTrace.layer} · {lastTrace.backend} · {lastTrace.latency_ms}ms
                          </div>
                          {(lastTrace.probs ?? []).map((p) => (
                            <div key={p.label} className="flex items-center gap-2 font-mono text-[11px]">
                              <span className="w-28 truncate">{p.label}</span>
                              <div className="h-1 flex-1 overflow-hidden rounded-full bg-line-strong">
                                <div
                                  className="h-full bg-accent"
                                  style={{ width: `${Math.round(p.prob * 100)}%` }}
                                />
                              </div>
                              <span>{Math.round(p.prob * 100)}%</span>
                            </div>
                          ))}
                          {lastTrace.fallback_reason && (
                            <div className="pt-1 text-[11px] text-orange">
                              降级原因：{lastTrace.fallback_reason}
                            </div>
                          )}
                        </div>
                      ) : (
                        <div className="text-[12px] text-ink-3">发出第一条消息后可在此查看分诊概率。</div>
                      )}
                    </div>
                    <button
                      type="button"
                      onClick={onOpenSettingsTriage}
                      className="h-8 w-full rounded-[8px] border border-line-strong bg-surface text-[12px] font-medium text-ink hover:bg-hover"
                    >
                      配置 Jev / 本地小模型
                    </button>
                  </>
                ) : (
                  <>
                    <div className="space-y-1.5">
                      <div className="text-[11px] font-semibold text-ink-3">会话运行态</div>
                      <div className="space-y-1 rounded-[9px] border border-line bg-surface p-3 font-mono text-[11px]">
                        <div>id: {detail?.thread.id.slice(0, 12)}…</div>
                        <div>
                          harness: {currentStream?.active_harness || "auto"} @{" "}
                          {currentStream?.active_node_id || "auto"}
                        </div>
                        <div>worktree: {currentStream?.worktree_path || "无（纯对话/只读）"}</div>
                        <div>timers: {currentStream?.timer_count ?? 0}</div>
                      </div>
                    </div>
                    <div className="space-y-2">
                      <div className="text-[11px] font-semibold text-ink-3">会话操作</div>
                      <button
                        type="button"
                        disabled={archiving}
                        onClick={() => void handleArchiveCurrent(activeDescendantCount > 0)}
                        className="h-8 w-full rounded-[8px] border border-line-strong bg-surface text-[12px] font-medium text-ink hover:bg-hover disabled:opacity-50"
                      >
                        {archiving
                          ? "归档中…"
                          : activeDescendantCount > 0
                            ? `沉降归档整串 (${activeDescendantCount + 1}) → Brain`
                            : "沉降归档 → Brain"}
                      </button>
                    </div>
                  </>
                )}
                {threadAttachments.length > 0 && (
                  <details className="space-y-1.5 border-t border-line pt-3">
                    <summary className="cursor-pointer select-none text-[11px] font-semibold text-ink-3 hover:text-ink">
                      本会话附件（{threadAttachments.length}）
                    </summary>
                    <div className="space-y-1.5 pt-1">
                      {threadAttachments.map(({ turnSeq, att }, idx) => (
                        <a
                          key={`${att.artifact_id}-${idx}`}
                          href={artifactDownloadUrl(att.artifact_id, attachmentSpaceId)}
                          download={att.name}
                          className="block rounded-[8px] border border-line bg-surface px-2.5 py-1.5 transition-colors hover:bg-hover"
                        >
                          <div className="truncate text-[11.5px] font-medium text-ink">{att.name}</div>
                          <div className="mt-0.5 truncate font-mono text-[10px] text-ink-3">
                            #{turnSeq} · {att.kind} · {formatByteSize(att.size_bytes)} ·{" "}
                            {att.artifact_id.slice(0, 8)}
                          </div>
                        </a>
                      ))}
                    </div>
                  </details>
                )}
              </>
            )}
          </aside>
        )}
        {isFrontDesk && !drawerOpen && !showDock && (liveWorkOpen || liveWorkOverlay) && (
          <LiveWork
            summary={liveWork}
            links={links}
            overlay={liveWorkOverlay}
            onClose={() => {
              setLiveWorkOverlay(false);
              if (!window.matchMedia("(max-width: 1119px)").matches) {
                setLiveWorkOpen(false);
                try {
                  window.sessionStorage.setItem("alex.livework.closed", "1");
                } catch {
                  // ignore
                }
              }
            }}
            onSelectThread={(tid) => {
              setLiveWorkOverlay(false);
              onSelectStream(tid);
            }}
            onOpenGoal={(gid) => {
              setLiveWorkOverlay(false);
              if (onOpenGoal) onOpenGoal(gid);
              else onGoals();
            }}
            onOpenBoard={() => {
              setLiveWorkOverlay(false);
              onOpenBoard?.();
            }}
            onOpenInbox={() => {
              setLiveWorkOverlay(false);
              onOpenInbox?.();
            }}
            onOpenSources={(mid) => {
              setLiveWorkOverlay(false);
              sources(mid);
            }}
          />
        )}
      </div>
      <ExpandedMarkdownModal
        open={mdExpanded}
        value={draft}
        mode={mdMode}
        placeholder="支持 Markdown、代码块与表格…"
        attachmentCount={composerAttachments.items.length}
        canSend={canSend}
        onModeChange={setMdMode}
        onChange={(next) => onDraftChange(draftKey, next)}
        onClose={() => setMdExpanded(false)}
        onSend={() => void handleSend(false)}
      />
      {pendingStopRunId && (
        <dialog
          className="lw-modal"
          ref={(el) => {
            if (el && !el.open) el.showModal();
          }}
          onCancel={(e) => {
            if (stoppingRun) e.preventDefault();
            else setPendingStopRunId(null);
          }}
        >
          <h2>确认停止这次执行？</h2>
          <p>
            将撤销本次执行的未决审批，保留事项和其他执行。如果队列中还有待发消息，停止后排队消息可能继续执行。
          </p>
          <div className="lw-row lw-modal-actions">
            <button
              type="button"
              className="lw-sub"
              disabled={stoppingRun}
              onClick={() => setPendingStopRunId(null)}
            >
              继续执行
            </button>
            <button
              type="button"
              className="lw-cta"
              disabled={stoppingRun}
              onClick={() => void confirmStopExecution()}
            >
              {stoppingRun ? "正在停止…" : "确认只停止运行"}
            </button>
          </div>
        </dialog>
      )}
    </div>
  );
}
