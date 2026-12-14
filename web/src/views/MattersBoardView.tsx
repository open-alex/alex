import {
  activeStates,
  closedMessage,
  executionSummary,
  idleReason,
  matchesMatter,
  matchesWorkFilter,
  needsDecision,
  systemMatter,
  unfinished,
} from "../lib/workStatus";
import { useEffect, useMemo, useRef, useState, type DragEvent } from "react";
import {
  ArrowUpRight,
  CheckCheck,
  CircleAlert,
  Columns3,
  Inbox as InboxIcon,
  List,
  MessageSquareText,
  PanelLeft,
  Plus,
  Search,
  Target,
  X,
} from "lucide-react";
import {
  api,
  type FrontDeskStreamItemDTO,
  type GateDTO,
  type Goal,
  type MatterDTO,
  type MoveMatterRequest,
  type NodeDTO,
  type ProjectDTO,
  type ThreadDTO,
} from "../api/client";
import { cleanSummaryLine, formatRelativeTime } from "../lib/format";
import { HarnessIcon, harnessDisplayName } from "../components/ade/HarnessIcons";
import { SlidingTabs } from "../components/ade/SlidingTabs";
import {
  SourceGlyph,
  getSourceVisual,
  normalizeSourceChannel,
  useChannelMetaVersion,
} from "../components/ade/SourceBadge";
import {
  MATTER_STATES,
  MatterStateInline,
  getMatterStateMeta,
  type MatterStateValue,
} from "../components/ade/StatusPills";
import { ClosingDialog } from "../components/workspace/LiveWork";
import { Button } from "../components/beautifui/Button";
import ThreadView from "./ThreadView";

type BoardMode = "board" | "list";

interface MattersBoardViewProps {
  sources?: (id: string) => void;
  threads?: ThreadDTO[];
  streams?: FrontDeskStreamItemDTO[];
  drafts: Record<string, string>;
  onDraftChange: (key: string, value: React.SetStateAction<string>) => void;
  matters: MatterDTO[];
  gates: GateDTO[];
  nodes: NodeDTO[];
  activeSpaceId?: string;
  refreshToken: number;
  activeMatterId: string | null;
  showSidebarToggle?: boolean;
  onExpandSidebar?: () => void;
  onSelectMatter: (matterId: string | null) => void;
  onOpenThread: (threadId: string) => void;
  onStartNewTask: () => void;
  onRefresh: () => Promise<void>;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

const LANE_DOT_CLASS: Record<MatterStateValue, string> = {
  intake: "bg-ink-3",
  active: "bg-accent",
  waiting_human: "bg-orange",
  waiting_external: "bg-orange/75",
  verifying: "bg-green",
  done: "bg-ink-3/70",
  canceled: "bg-ink-3/45",
};

const SEEN_STORAGE_KEY = "alex_matters_seen_v1";

function readSeenMap(): Record<string, string> {
  if (typeof window === "undefined") return {};
  try {
    const raw = window.localStorage.getItem(SEEN_STORAGE_KEY);
    return raw ? (JSON.parse(raw) as Record<string, string>) : {};
  } catch {
    return {};
  }
}

function writeSeenMap(next: Record<string, string>) {
  if (typeof window === "undefined") return;
  try {
    const entries = Object.entries(next).slice(-400);
    window.localStorage.setItem(SEEN_STORAGE_KEY, JSON.stringify(Object.fromEntries(entries)));
  } catch {
    // ignore storage quota errors
  }
}

function readInitialMode(): BoardMode {
  if (typeof window === "undefined") return "list";
  try {
    const v =
      new URLSearchParams(window.location.search).get("view") ||
      window.localStorage.getItem("alex_matters_view");
    if (v === "list" || v === "board") return v;
  } catch {
    // ignore
  }
  return "list";
}

export default function MattersBoardView({
  threads = [],
  streams = [],
  sources,
  drafts,
  onDraftChange,
  matters,
  gates,
  nodes,
  activeSpaceId = "",
  refreshToken,
  activeMatterId,
  showSidebarToggle = false,
  onExpandSidebar,
  onSelectMatter,
  onOpenThread,
  onStartNewTask,
  onRefresh,
  onNotify,
}: MattersBoardViewProps) {
  useChannelMetaVersion();

  const [switchTarget, setTarget] = useState<{ parent: string | null; id: string }>();
  const switched = switchTarget && switchTarget.parent === activeMatterId ? switchTarget.id : "";
  const setSwitched = (id: string) => setTarget(id ? { parent: activeMatterId, id } : undefined);
  const positions = useRef(new Map<string, [number, number]>());
  const keepScroll = (key: string) => ({
    ref: (el: HTMLDivElement | null) => {
      const pos = positions.current.get(key);
      if (el && pos) el.scrollTo(...pos);
    },
    onScroll: (e: React.UIEvent<HTMLDivElement>) =>
      positions.current.set(key, [e.currentTarget.scrollLeft, e.currentTarget.scrollTop]),
  });

  const byID = useMemo(
    () => new Map(threads.filter((t) => !activeSpaceId || t.space_id === activeSpaceId).map((t) => [t.id, t])),
    [threads, activeSpaceId],
  );
  const streamByID = useMemo(() => new Map(streams.map((s) => [s.id, s])), [streams]);

  const [mode, setMode] = useState<BoardMode>(readInitialMode);
  const [query, setQuery] = useState("");
  const [stateFilter, setStateFilter] = useState("all");
  const [sourceFilter, setSourceFilter] = useState("all");
  const [goalFilter, setGoalFilter] = useState("");
  const [projectFilter, setProjectFilter] = useState("");
  const [showSystemJobs, setShowSystemJobs] = useState(false);
  const [spaceScope, setSpaceScope] = useState<"current" | "all">("current");
  const [draggingId, setDraggingId] = useState<string | null>(null);
  const [overLane, setOverLane] = useState<MatterStateValue | null>(null);
  const [optimisticStates, setOptimisticStates] = useState<Record<string, MatterStateValue>>({});
  const [closingTarget, setClosingTarget] = useState<{
    matter: MatterDTO;
    nextState: MoveMatterRequest["state"];
  } | null>(null);
  const [closingBusy, setClosingBusy] = useState(false);
  const [seenMap, setSeenMap] = useState<Record<string, string>>(readSeenMap);

  const [goals, setGoals] = useState<Goal[]>([]);
  const [projects, setProjects] = useState<ProjectDTO[]>([]);

  useEffect(() => {
    if (!activeSpaceId) {
      setGoals([]);
      setProjects([]);
      return;
    }
    let live = true;
    void Promise.allSettled([api.goals(activeSpaceId), api.listProjects(activeSpaceId, true)]).then(
      ([gRes, pRes]) => {
        if (!live) return;
        setGoals(gRes.status === "fulfilled" ? gRes.value.filter((g) => g.status !== "vision") : []);
        setProjects(
          pRes.status === "fulfilled"
            ? pRes.value.filter((p) => !p.space_id || p.space_id === activeSpaceId)
            : [],
        );
      },
    );
    return () => {
      live = false;
    };
  }, [activeSpaceId]);

  useEffect(() => {
    if (typeof window === "undefined") return;
    try {
      window.localStorage.setItem("alex_matters_view", mode);
    } catch {
      // ignore
    }
  }, [mode]);

  const markSeen = (m: MatterDTO) => {
    const stamp = m.updated_at || new Date().toISOString();
    setSeenMap((prev) => {
      if (prev[m.id] === stamp) return prev;
      const next = { ...prev, [m.id]: stamp };
      writeSeenMap(next);
      return next;
    });
  };

  const isUnseen = (m: MatterDTO): boolean => {
    if (!unfinished(m)) return false;
    const seenAt = seenMap[m.id];
    if (!seenAt) return false; // only mark updated matters that were previously visited, or unseen open items
    return Boolean(m.updated_at && m.updated_at > seenAt);
  };

  const effectiveMatters = useMemo(
    () =>
      matters.map((m) => {
        const override = optimisticStates[m.id];
        return override ? { ...m, state: override } : m;
      }),
    [matters, optimisticStates],
  );

  const openGateCountByMatter = useMemo(() => {
    const map = new Map<string, number>();
    for (const g of gates) {
      if (!g.matter_id || g.state !== "open") continue;
      map.set(g.matter_id, (map.get(g.matter_id) ?? 0) + 1);
    }
    return map;
  }, [gates]);

  const goalsByMatter = useMemo(() => {
    const map = new Map<string, Goal[]>();
    for (const g of goals) {
      for (const m of effectiveMatters) {
        const match =
          (g.matter && g.matter === m.id) ||
          (g.thread && m.thread_id && g.thread === m.thread_id) ||
          (g.related_threads && m.thread_id && g.related_threads.includes(m.thread_id));
        if (match) {
          const arr = map.get(m.id) ?? [];
          if (!arr.some((x) => x.id === g.id)) arr.push(g);
          map.set(m.id, arr);
        }
      }
    }
    return map;
  }, [goals, effectiveMatters]);

  const projectIdForMatter = (m: MatterDTO): string => {
    if (m.project_id) return m.project_id;
    const st = m.thread_id ? streamByID.get(m.thread_id) : undefined;
    return st?.project_id || "";
  };

  const projectTitleById = useMemo(
    () => new Map(projects.map((p) => [p.id, p.title || p.slug])),
    [projects],
  );

  const spaceScopedMatters = useMemo(() => {
    if (spaceScope === "all" || !activeSpaceId) return effectiveMatters;
    return effectiveMatters.filter((m) => !m.space_id || m.space_id === activeSpaceId);
  }, [effectiveMatters, spaceScope, activeSpaceId]);

  const hiddenSystemCount = useMemo(
    () => spaceScopedMatters.filter((m) => systemMatter(m)).length,
    [spaceScopedMatters],
  );

  const visibleScopeMatters = useMemo(
    () => (showSystemJobs ? spaceScopedMatters : spaceScopedMatters.filter((m) => !systemMatter(m))),
    [spaceScopedMatters, showSystemJobs],
  );

  const sourceCounts = useMemo(() => {
    const map = new Map<string, number>();
    for (const m of visibleScopeMatters) {
      const ch = normalizeSourceChannel(m.source_channel);
      map.set(ch, (map.get(ch) ?? 0) + 1);
    }
    return Array.from(map.entries()).sort((a, b) => a[0].localeCompare(b[0]));
  }, [visibleScopeMatters]);

  const filteredMatters = useMemo(() => {
    const q = query.trim().toLowerCase();
    return visibleScopeMatters.filter((m) => {
      if (!matchesWorkFilter(m, stateFilter, openGateCountByMatter.get(m.id))) return false;
      if (sourceFilter !== "all" && normalizeSourceChannel(m.source_channel) !== sourceFilter) {
        return false;
      }
      if (goalFilter) {
        const linked = goalsByMatter.get(m.id) ?? [];
        if (!linked.some((g) => g.id === goalFilter)) return false;
      }
      if (projectFilter) {
        if (projectIdForMatter(m) !== projectFilter) return false;
      }
      if (!q) return true;
      const goalNames = (goalsByMatter.get(m.id) ?? []).map((g) => g.name).join(" ");
      return (
        matchesMatter(m, q) ||
        Boolean(byID.get(m.thread_id || "")?.title.toLowerCase().includes(q)) ||
        goalNames.toLowerCase().includes(q)
      );
    });
  }, [
    visibleScopeMatters,
    query,
    sourceFilter,
    stateFilter,
    goalFilter,
    projectFilter,
    openGateCountByMatter,
    byID,
    goalsByMatter,
    streamByID,
  ]);

  const summaryCounts = useMemo(() => {
    let working = 0;
    let open = 0;
    let needs = 0;
    let unseen = 0;
    for (const m of visibleScopeMatters) {
      if (unfinished(m)) open++;
      if (activeStates(m).includes("running")) working++;
      if (needsDecision(m, openGateCountByMatter.get(m.id) ?? 0)) needs++;
      if (isUnseen(m)) unseen++;
    }
    return { working, open, needs, unseen };
  }, [visibleScopeMatters, openGateCountByMatter, seenMap]);

  const activeMatter = useMemo(
    () => (activeMatterId ? effectiveMatters.find((m) => m.id === activeMatterId) ?? null : null),
    [activeMatterId, effectiveMatters],
  );

  const commitMove = async (matterId: string, nextState: MoveMatterRequest["state"]) => {
    const target = matters.find((m) => m.id === matterId);
    if (!target || target.state === nextState) return;

    const wasTerminal = target.state === "done" || target.state === "canceled";
    const isClosing = nextState === "done" || nextState === "canceled";
    if (!isClosing && !wasTerminal) setOptimisticStates((cur) => ({ ...cur, [matterId]: nextState }));
    setClosingBusy(true);
    try {
      const moved = await api.moveMatter(matterId, nextState, "Moved via Web Matters view");
      const label = getMatterStateMeta(nextState).label;
      if (isClosing) {
        onNotify("info", closedMessage(moved));
      } else if (wasTerminal && !isClosing) {
        onNotify("success", `已重新打开「${target.title}」→ ${label}`);
      } else {
        onNotify("success", `已移至「${label}」`);
      }
      await onRefresh();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "状态流转失败");
    } finally {
      setClosingBusy(false);
      setClosingTarget(null);
      setOptimisticStates((cur) => {
        const next = { ...cur };
        delete next[matterId];
        return next;
      });
    }
  };

  const handleDropToLane = async (matterId: string, nextState: MoveMatterRequest["state"]) => {
    setDraggingId(null);
    setOverLane(null);
    const target = matters.find((m) => m.id === matterId);
    if (!target || target.state === nextState) return;

    const isClosing = nextState === "done" || nextState === "canceled";
    if (isClosing) {
      setClosingTarget({ matter: target, nextState });
      return;
    }
    await commitMove(matterId, nextState);
  };

  const activeThread = activeMatter?.thread_id && (switched || activeMatter.thread_id);
  const switchThread = (id: string) => {
    const match = effectiveMatters.find((m) => m.thread_id === id && m.space_id === activeSpaceId);
    if (match) {
      setSwitched("");
      onSelectMatter(match.id);
    } else setSwitched(id);
  };

  const openMatterCard = (m: MatterDTO) => {
    markSeen(m);
    onSelectMatter(m.id);
  };

  function renderMetaRow(m: MatterDTO) {
    const t = m.thread_id ? byID.get(m.thread_id) : undefined;
    const gateCnt = openGateCountByMatter.get(m.id) ?? 0;
    const activeRun = executionSummary(activeStates(m));
    const isRunning = activeStates(m).includes("running");
    const isNeed = needsDecision(m, gateCnt);
    const linkedGoals = goalsByMatter.get(m.id) ?? [];
    const projId = projectIdForMatter(m);
    const projTitle = projId ? projectTitleById.get(projId) : "";

    return (
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-[11.5px]">
        <span
          className={
            isRunning
              ? "font-medium text-accent"
              : isNeed
                ? "font-medium text-orange"
                : "text-ink-3"
          }
        >
          {activeRun || getMatterStateMeta(m.state).label}
          {t?.state === "archived" && unfinished(m) ? " · 会话已归档" : ""}
        </span>
        {gateCnt > 0 && (
          <span className="inline-flex items-center gap-1 rounded-[5px] bg-orange-tint px-1.5 py-0.5 text-[11px] font-medium text-orange">
            <CircleAlert className="size-3" />
            {gateCnt} 项待决定
          </span>
        )}
        {t && t.space_id === m.space_id ? (
          <button
            type="button"
            className="inline-flex max-w-full min-w-0 items-center gap-1 text-accent hover:underline"
            title={`直达原会话：${t.title || "未命名会话"}`}
            onClick={(e) => {
              e.stopPropagation();
              markSeen(m);
              onOpenThread(t.id);
            }}
          >
            <MessageSquareText className="size-3 shrink-0" />
            <span className="truncate">会话 · {t.title || "未命名会话"}</span>
            <ArrowUpRight className="size-3 shrink-0" />
          </button>
        ) : (
          <span className="text-ink-3">{m.thread_id ? "会话不可用" : "未关联会话"}</span>
        )}
        {sources && (
          <button
            type="button"
            className="inline-flex items-center gap-1 text-ink-3 hover:text-ink hover:underline"
            onClick={(e) => {
              e.stopPropagation();
              sources(m.id);
            }}
          >
            <InboxIcon className="size-3 shrink-0" />
            <span>来源消息</span>
          </button>
        )}
        {linkedGoals.map((g) => (
          <span
            key={g.id}
            className="inline-flex max-w-[180px] items-center gap-1 rounded-full bg-accent-tint/70 px-2 py-0.5 text-[11px] text-accent-ink"
          >
            <Target className="size-2.5 shrink-0" />
            <span className="truncate">{g.name}</span>
          </span>
        ))}
        {projTitle && (
          <span className="rounded-full border border-line bg-inset px-2 py-0.5 text-[10.5px] text-ink-2">
            {projTitle}
          </span>
        )}
      </div>
    );
  }

  const closeButton = (m: MatterDTO) => {
    if (!unfinished(m)) return null;
    const isRunning = activeStates(m).includes("running");
    const isCancelling = activeStates(m).includes("cancelling");
    if (isCancelling) return null;
    return (
      <button
        type="button"
        className="shrink-0 rounded-[7px] border border-line bg-surface px-2.5 py-1 text-[11.5px] text-ink-2 transition-colors hover:border-line-strong hover:bg-hover hover:text-ink"
        onClick={(e) => {
          e.stopPropagation();
          setClosingTarget({ matter: m, nextState: "canceled" });
        }}
      >
        {isRunning ? "停止并关闭" : "取消事项"}
      </button>
    );
  };

  if (activeThread) {
    return (
      <ThreadView
        key={activeThread}
        prompt={drafts[activeThread] || ""}
        onDraftChange={onDraftChange}
        mode="thread"
        threadId={activeThread}
        menu={{ threads, streams, matters, drafts, space: activeSpaceId, select: switchThread }}
        nodes={nodes}
        refreshToken={refreshToken}
        backLabel="返回事项看板"
        onBack={() => {
          setSwitched("");
          onSelectMatter(null);
        }}
        onOpenThread={onOpenThread}
        onGlobalRefresh={onRefresh}
        onNotify={onNotify}
      />
    );
  }

  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden bg-surface dark:bg-canvas">
      {closingTarget && (
        <ClosingDialog
          matter={closingTarget.matter}
          actionLabel={getMatterStateMeta(closingTarget.nextState).label}
          busy={closingBusy}
          onCancel={() => {
            if (!closingBusy) setClosingTarget(null);
          }}
          onConfirm={() => void commitMove(closingTarget.matter.id, closingTarget.nextState)}
        />
      )}

      {/* Aligned 52px Top Bar */}
      <header className="flex min-h-[52px] shrink-0 flex-wrap items-center justify-between gap-2 border-b border-line px-3 py-2 sm:px-5">
        <div className="flex min-w-0 items-center gap-2.5">
          {showSidebarToggle && onExpandSidebar && (
            <button
              type="button"
              title="展开侧栏 (⌘B)"
              aria-label="展开侧栏"
              onClick={onExpandSidebar}
              className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] text-ink-3 transition-colors hover:bg-hover hover:text-ink"
            >
              <PanelLeft className="size-4" />
            </button>
          )}
          <h1 className="shrink-0 text-[14px] font-semibold text-ink">任务</h1>
          <span className="hidden truncate text-[12px] text-ink-3 lg:inline">
            {summaryCounts.working} 执行中 · {summaryCounts.open} 未结束 · {summaryCounts.needs} 等我处理
          </span>
        </div>

        <div className="flex min-w-0 flex-wrap items-center gap-2">
          {hiddenSystemCount > 0 && (
            <button
              type="button"
              onClick={() => {
                setShowSystemJobs((v) => !v);
                setSourceFilter("all");
              }}
              className={`inline-flex h-7 items-center gap-1.5 rounded-[7px] border px-2.5 text-[11.5px] font-medium transition-colors ${
                showSystemJobs
                  ? "border-accent/50 bg-accent-tint text-accent"
                  : "border-line bg-surface text-ink-3 hover:border-line-strong hover:text-ink"
              }`}
              title="切换是否显示周期仓库画像等系统后台事项"
            >
              <span>含系统作业 ({hiddenSystemCount})</span>
            </button>
          )}
          {activeSpaceId && (
            <SlidingTabs
              ariaLabel="空间范围"
              variant="segmented"
              value={spaceScope}
              onChange={(v) => setSpaceScope(v as "current" | "all")}
              items={[
                { id: "current", label: "当前空间" },
                { id: "all", label: "全部" },
              ]}
            />
          )}
          <div className="relative hidden sm:block">
            <Search className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-ink-3" />
            <input
              type="text"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="搜索任务、会话或目标…"
              className="ade-input h-7 w-44 py-0 pr-6 pl-7.5 text-[12px]"
            />
            {query && (
              <button
                type="button"
                aria-label="清空搜索"
                onClick={() => setQuery("")}
                className="absolute top-1/2 right-1.5 -translate-y-1/2 text-ink-3 hover:text-ink"
              >
                <X className="size-3" />
              </button>
            )}
          </div>

          <SlidingTabs
            ariaLabel="事项视图切换"
            variant="segmented"
            value={mode}
            onChange={(v) => setMode(v as BoardMode)}
            items={[
              {
                id: "list",
                label: "列表",
                icon: <List className="size-3" />,
              },
              {
                id: "board",
                label: "看板",
                icon: <Columns3 className="size-3" />,
              },
            ]}
          />

          <Button variant="primary" size="xs" onClick={onStartNewTask}>
            <Plus className="size-3.5" />
            <span className="hidden sm:inline">新建事项</span>
          </Button>
        </div>
      </header>

      <div className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-2 text-xs text-ink-2">
        <input
          className="ade-input h-8 w-full text-xs sm:hidden"
          type="search"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          aria-label="搜索任务或会话"
          placeholder="搜索任务、会话或目标…"
        />
        <select
          aria-label="筛选事项状态"
          className="rounded-md border border-line bg-surface px-2 py-1"
          value={stateFilter}
          onChange={(e) => setStateFilter(e.target.value)}
        >
          <option value="all">全部状态</option>
          <option value="unfinished">未结束</option>
          <option value="running">执行中</option>
          <option value="live">有执行记录在途</option>
          <option value="needs">等我处理</option>
          <option value="stopped">未结束但没有执行</option>
          {MATTER_STATES.map((state) => (
            <option key={state} value={state}>
              {getMatterStateMeta(state).label}
            </option>
          ))}
        </select>

        {goals.length > 0 && (
          <select
            aria-label="按目标筛选"
            className="max-w-[180px] rounded-md border border-line bg-surface px-2 py-1"
            value={goalFilter}
            onChange={(e) => setGoalFilter(e.target.value)}
          >
            <option value="">全部目标</option>
            {goals.map((g) => (
              <option key={g.id} value={g.id}>
                {g.name}
              </option>
            ))}
          </select>
        )}

        {projects.length > 0 && (
          <select
            aria-label="按项目筛选"
            className="max-w-[160px] rounded-md border border-line bg-surface px-2 py-1"
            value={projectFilter}
            onChange={(e) => setProjectFilter(e.target.value)}
          >
            <option value="">全部项目</option>
            {projects.map((p) => (
              <option key={p.id} value={p.id}>
                {p.title || p.slug}
              </option>
            ))}
          </select>
        )}

        <span aria-live="polite">{filteredMatters.length} 项</span>
        {(query || sourceFilter !== "all" || stateFilter !== "all" || goalFilter || projectFilter) && (
          <button
            type="button"
            className="text-accent hover:underline"
            onClick={() => {
              setQuery("");
              setSourceFilter("all");
              setStateFilter("all");
              setGoalFilter("");
              setProjectFilter("");
            }}
          >
            清除筛选
          </button>
        )}
        {summaryCounts.unseen > 0 && (
          <button
            type="button"
            className="ml-auto inline-flex items-center gap-1 text-accent hover:underline"
            onClick={() => {
              const next = { ...seenMap };
              for (const m of visibleScopeMatters) {
                if (m.updated_at) next[m.id] = m.updated_at;
              }
              setSeenMap(next);
              writeSeenMap(next);
            }}
          >
            <CheckCheck className="size-3.5" />
            全部标为已看 ({summaryCounts.unseen})
          </button>
        )}
      </div>

      {/* Optional Source Filter Strip */}
      {(sourceCounts.length > 1 || sourceFilter !== "all") && (
        <div className="flex shrink-0 items-center gap-1 overflow-x-auto border-b border-line px-4 py-1.5 sm:px-5">
          <button
            type="button"
            onClick={() => setSourceFilter("all")}
            className={`inline-flex h-6 shrink-0 items-center rounded-full px-2.5 text-[11.5px] font-medium transition-colors ${
              sourceFilter === "all"
                ? "bg-hover text-ink shadow-hairline"
                : "text-ink-3 hover:bg-hover/60 hover:text-ink"
            }`}
          >
            全部 ({visibleScopeMatters.length})
          </button>
          {sourceCounts.map(([ch, count]) => {
            const vis = getSourceVisual(ch);
            const active = sourceFilter === ch;
            return (
              <button
                key={ch}
                type="button"
                onClick={() => setSourceFilter(active ? "all" : ch)}
                className={`inline-flex h-6 shrink-0 items-center gap-1.5 rounded-full px-2.5 text-[11.5px] font-medium transition-colors ${
                  active
                    ? "bg-hover text-ink shadow-hairline"
                    : "text-ink-3 hover:bg-hover/60 hover:text-ink"
                }`}
              >
                <SourceGlyph channel={ch} className="size-3" />
                <span>{vis.label}</span>
                <span className="font-mono text-[10.5px] opacity-75">{count}</span>
              </button>
            );
          })}
        </div>
      )}

      {mode === "board" ? (
        <div
          {...keepScroll("board")}
          className="min-h-0 flex-1 overflow-x-auto overflow-y-hidden bg-inset/45 p-4 dark:bg-page/35"
        >
          <div className="flex h-full min-w-max gap-3">
            {MATTER_STATES.filter(
              (l) => stateFilter === "all" || l === stateFilter || filteredMatters.some((m) => m.state === l),
            ).map((lane) => {
              const meta = getMatterStateMeta(lane);
              const cards = filteredMatters.filter((m) => m.state === lane);
              const isOver = overLane === lane;
              const isMutedLane = lane === "done" || lane === "canceled";

              const onDragOver = (e: DragEvent<HTMLDivElement>) => {
                e.preventDefault();
                e.dataTransfer.dropEffect = "move";
                if (overLane !== lane) setOverLane(lane);
              };
              const onDragLeave = (e: DragEvent<HTMLDivElement>) => {
                if (!e.currentTarget.contains(e.relatedTarget as Node | null)) {
                  setOverLane((cur) => (cur === lane ? null : cur));
                }
              };
              const onDrop = (e: DragEvent<HTMLDivElement>) => {
                e.preventDefault();
                const id = e.dataTransfer.getData("text/plain") || draggingId;
                if (id) void handleDropToLane(id, lane);
              };

              return (
                <section
                  key={lane}
                  aria-label={meta.label}
                  onDragOver={onDragOver}
                  onDragLeave={onDragLeave}
                  onDrop={onDrop}
                  className={`flex h-full w-[264px] shrink-0 flex-col rounded-[11px] border transition-colors ${
                    isOver
                      ? "border-accent bg-accent-tint/45"
                      : isMutedLane
                        ? "border-line/80 bg-page/55 dark:bg-white/[0.02]"
                        : "border-line bg-page/80 dark:bg-white/[0.03]"
                  }`}
                >
                  <div className="flex h-10 shrink-0 items-center justify-between px-3">
                    <span className="inline-flex items-center gap-2 text-[12.5px] font-semibold text-ink">
                      <span className={`size-2 rounded-full ${LANE_DOT_CLASS[lane]}`} />
                      {meta.label}
                    </span>
                    <span className="rounded-full bg-inset px-1.5 py-0.5 font-mono text-[10.5px] tabular-nums text-ink-3 shadow-hairline">
                      {cards.length}
                    </span>
                  </div>

                  <div {...keepScroll(lane)} className="min-h-0 flex-1 space-y-2 overflow-y-auto px-2 pb-2.5">
                    {cards.length === 0 ? (
                      <div
                        className={`rounded-[9px] border border-dashed px-3 py-6 text-center text-[11.5px] ${
                          isOver ? "border-accent text-accent" : "border-line/70 text-ink-3/75"
                        }`}
                      >
                        {isOver ? `松开移至「${meta.label}」` : "暂无事项"}
                      </div>
                    ) : (
                      cards.map((m) => {
                        const vis = getSourceVisual(m.source_channel);
                        const summary = cleanSummaryLine(m.latest_summary || m.context_pack?.intent || "");
                        const isDragging = draggingId === m.id;
                        const unseen = isUnseen(m);
                        return (
                          <article
                            key={m.id}
                            draggable
                            onDragStart={(e) => {
                              setDraggingId(m.id);
                              e.dataTransfer.setData("text/plain", m.id);
                              e.dataTransfer.effectAllowed = "move";
                            }}
                            onDragEnd={() => {
                              setDraggingId(null);
                              setOverLane(null);
                            }}
                            onClick={() => openMatterCard(m)}
                            className={`cursor-pointer space-y-2 rounded-[9px] border border-line bg-surface p-3 shadow-xs transition-[transform,opacity,border-color] hover:border-line-strong active:cursor-grabbing ${
                              isDragging ? "opacity-45" : ""
                            }`}
                          >
                            <div className="flex items-start gap-1.5 text-[12.5px] font-semibold leading-snug text-ink">
                              {unseen && (
                                <span
                                  className="mt-1.5 size-1.5 shrink-0 rounded-full bg-accent"
                                  title="有未看更新"
                                />
                              )}
                              <div className="min-w-0 flex-1">
                                <button type="button" className="line-clamp-2 text-left hover:underline">
                                  {m.title}
                                </button>
                                {idleReason(m) && (
                                  <span className="mt-0.5 block text-[11.5px] font-normal text-ink-3">
                                    {idleReason(m)}
                                  </span>
                                )}
                              </div>
                            </div>
                            {renderMetaRow(m)}
                            {summary && summary !== m.title && (
                              <p className="line-clamp-2 text-[11.5px] leading-relaxed text-ink-3">
                                {summary}
                              </p>
                            )}
                            <div className="flex items-center justify-between gap-2 pt-0.5 text-[11px] text-ink-3">
                              <span className="inline-flex min-w-0 items-center gap-1.5">
                                <SourceGlyph channel={m.source_channel} className="size-3 shrink-0" />
                                <span className="truncate">{vis.label}</span>
                              </span>
                              <span className="inline-flex shrink-0 items-center gap-1.5">
                                {closeButton(m)}
                                {m.latest_harness_id && (
                                  <span title={harnessDisplayName(m.latest_harness_id)}>
                                    <HarnessIcon id={m.latest_harness_id} className="size-3.5" />
                                  </span>
                                )}
                                <span className="font-mono text-[10.5px] tabular-nums">
                                  {formatRelativeTime(m.updated_at)}
                                </span>
                              </span>
                            </div>
                          </article>
                        );
                      })
                    )}
                  </div>
                </section>
              );
            })}
          </div>
        </div>
      ) : (
        <div {...keepScroll("list")} className="min-h-0 flex-1 overflow-y-auto px-4 py-4 sm:px-6">
          {filteredMatters.length === 0 ? (
            <div className="mx-auto mt-12 max-w-sm rounded-card border border-dashed border-line px-6 py-10 text-center">
              <p className="text-[13px] text-ink-3">暂无匹配的事项。</p>
            </div>
          ) : (
            <div className="mx-auto max-w-5xl space-y-5">
              {MATTER_STATES.filter(
                (l) =>
                  stateFilter === "all" || l === stateFilter || filteredMatters.some((m) => m.state === l),
              ).map((lane) => {
                const rows = filteredMatters.filter((m) => m.state === lane);
                if (rows.length === 0) return null;
                const meta = getMatterStateMeta(lane);
                return (
                  <section key={lane} className="space-y-1">
                    <div className="flex items-center gap-2 px-2 py-1 text-[11.5px] font-semibold text-ink-3">
                      <span className={`size-1.5 rounded-full ${LANE_DOT_CLASS[lane]}`} />
                      <span>{meta.label}</span>
                      <span className="font-mono text-[10.5px]">{rows.length}</span>
                    </div>
                    <div className="divide-y divide-line overflow-hidden rounded-[10px] border border-line bg-surface">
                      {rows.map((m) => {
                        const vis = getSourceVisual(m.source_channel);
                        const summary = cleanSummaryLine(m.latest_summary || m.context_pack?.intent || "");
                        const unseen = isUnseen(m);
                        return (
                          <article
                            key={m.id}
                            onClick={() => openMatterCard(m)}
                            className="flex w-full cursor-pointer flex-col gap-2 px-4 py-3 text-left transition-colors hover:bg-hover/65 sm:flex-row sm:items-center sm:justify-between"
                          >
                            <div className="min-w-0 flex-1 space-y-1">
                              <div className="flex items-center gap-2">
                                {unseen && (
                                  <span
                                    className="size-1.5 shrink-0 rounded-full bg-accent"
                                    title="有未看更新"
                                  />
                                )}
                                <SourceGlyph channel={m.source_channel} className="size-3.5 shrink-0" />
                                <button
                                  type="button"
                                  className="truncate text-left text-[13.5px] font-medium text-ink hover:underline"
                                >
                                  {m.title}
                                </button>
                              </div>
                              {summary && summary !== m.title && (
                                <p className="line-clamp-1 text-[12px] text-ink-3">{summary}</p>
                              )}
                              {idleReason(m) && (
                                <p className="text-[11.5px] text-ink-2">{idleReason(m)}</p>
                              )}
                              {renderMetaRow(m)}
                            </div>

                            <div className="flex shrink-0 flex-wrap items-center gap-2.5 text-[11.5px] text-ink-3">
                              {closeButton(m)}
                              <span className="hidden sm:inline">{vis.label}</span>
                              {m.latest_harness_id && (
                                <HarnessIcon id={m.latest_harness_id} className="size-3.5" />
                              )}
                              <MatterStateInline state={m.state} />
                              <span className="w-12 text-right font-mono text-[11px] tabular-nums">
                                {formatRelativeTime(m.updated_at)}
                              </span>
                            </div>
                          </article>
                        );
                      })}
                    </div>
                  </section>
                );
              })}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
