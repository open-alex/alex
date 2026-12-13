import {activeStates, closedMessage, confirmClosure, executionSummary, idleReason, matchesMatter, matchesWorkFilter, systemMatter} from "../lib/workStatus";
import { useRef, useEffect, useMemo, useState, type DragEvent } from "react";
import { CircleAlert, Columns3, List, PanelLeft, Plus, Search, X } from "lucide-react";
import {
  api,
  type ThreadDTO, type FrontDeskStreamItemDTO,
  type GateDTO,
  type MatterDTO,
  type MoveMatterRequest,
  type NodeDTO,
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
import { Button } from "../components/beautifui/Button";
import ThreadView from "./ThreadView";

type BoardMode = "board" | "list";

interface MattersBoardViewProps {
  sources?:(id:string)=>void;
  threads?:ThreadDTO[];
  streams?:FrontDeskStreamItemDTO[];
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

function readInitialMode(): BoardMode {
  try {
    const v =
      new URLSearchParams(window.location.search).get("view") ||
      window.localStorage.getItem("alex_matters_view");
    if (v === "list" || v === "board") return v;
    if (window.matchMedia("(max-width: 639px)").matches) return "list";
  } catch {
    // ignore
  }
  return "board";
}

export default function MattersBoardView({
  threads=[],streams=[],sources,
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

  const [switchTarget,setTarget] = useState<{parent:string|null;id:string}>();
  const switched = switchTarget && switchTarget.parent===activeMatterId?switchTarget.id:"";
  const setSwitched=(id:string)=>setTarget(id?{parent:activeMatterId,id}:undefined);
  const positions=useRef(new Map<string, [number,number]>());
  const keepScroll=(key:string)=>({
    ref:(el:HTMLDivElement|null)=>{ const pos=positions.current.get(key);if(el&&pos)el.scrollTo(...pos); },
    onScroll:(e:React.UIEvent<HTMLDivElement>)=>positions.current.set(key,[e.currentTarget.scrollLeft,e.currentTarget.scrollTop] as [number,number])
  });
  const byID=useMemo(()=>new Map(threads.filter(t=>!activeSpaceId||t.space_id===activeSpaceId).map(t=>[t.id,t])),[threads,activeSpaceId]);
  const [mode, setMode] = useState<BoardMode>(readInitialMode);
  const [query, setQuery] = useState("");
  const [stateFilter, setStateFilter] = useState("all");
  const [sourceFilter, setSourceFilter] = useState("all");
  const [showSystemJobs, setShowSystemJobs] = useState(false);
  const [spaceScope, setSpaceScope] = useState<"current" | "all">("current");
  const [draggingId, setDraggingId] = useState<string | null>(null);
  const [overLane, setOverLane] = useState<MatterStateValue | null>(null);
  const [optimisticStates, setOptimisticStates] = useState<Record<string, MatterStateValue>>({});

  useEffect(() => {
    try {
      window.localStorage.setItem("alex_matters_view", mode);
    } catch {
      // ignore
    }
  }, [mode]);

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
      return !q || matchesMatter(m,q) || byID.get(m.thread_id||"")?.title.toLowerCase().includes(q);
    });
  }, [visibleScopeMatters, query, sourceFilter,stateFilter,openGateCountByMatter,byID]);

  const activeMatter = useMemo(
    () => (activeMatterId ? effectiveMatters.find((m) => m.id === activeMatterId) ?? null : null),
    [activeMatterId, effectiveMatters],
  );

  const handleDropToLane = async (matterId: string, nextState: MoveMatterRequest["state"]) => {
    setDraggingId(null);
    setOverLane(null);
    const target = matters.find((m) => m.id === matterId);
    if (!target || target.state === nextState) return;

    const wasTerminal = target.state === "done" || target.state === "canceled";
    const isClosing = nextState === "done" || nextState === "canceled";
    const openGateCount = openGateCountByMatter.get(target.id) ?? 0;

    if (!confirmClosure(target,nextState,openGateCount)) return;
    if (!isClosing && !wasTerminal) setOptimisticStates((cur) => ({ ...cur, [matterId]: nextState }));
    try {
      const moved = await api.moveMatter(matterId, nextState, "Moved via Web Kanban board");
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
      onNotify("error", err instanceof Error ? err.message : "拖拽移动失败");
    } finally {
      setOptimisticStates((cur) => {
        const next = { ...cur };
        delete next[matterId];
        return next;
      });
    }
  };

  const activeThread=activeMatter?.thread_id && (switched || activeMatter.thread_id);
  const switchThread=(id:string)=>{
    const match=effectiveMatters.find(m=>m.thread_id===id && m.space_id===activeSpaceId);
    if(match){setSwitched("");onSelectMatter(match.id)}else setSwitched(id);
  };
  function sessionLink(m:MatterDTO){
    const t=m.thread_id?byID.get(m.thread_id):undefined;
    if(!t||t.space_id!==m.space_id)return <span className="text-xs text-ink-3">{m.thread_id?"会话资料不可用":"未关联会话"}</span>;
    return <div className="flex min-w-0 flex-wrap gap-1 text-xs text-accent">
      <button type="button" className="flex min-w-0 max-w-full gap-1 hover:underline" title={t.title} onClick={e=>{e.stopPropagation();onSelectMatter(m.id)}}>
      <span className="shrink-0">会话 ·</span><span className="truncate">{t.title || "未命名会话"}</span>
      {t.state==="archived"&&<span className="shrink-0 text-ink-3">已归档</span>}
      </button>
      {sources&&<button type="button" className="text-ink-3 hover:underline" onClick={e=>{e.stopPropagation();sources(m.id)}}>来源消息</button>}
    </div>
  }
  if (activeThread) {
    return (
      <ThreadView
        key={activeThread}
        prompt={drafts[activeThread] || ""}
        onDraftChange={onDraftChange}
        mode="thread"
        threadId={activeThread}
        menu={{threads,streams,matters,drafts,space:activeSpaceId,select:switchThread}}
        nodes={nodes}
        refreshToken={refreshToken}
        backLabel="返回事项看板"
        onBack={() => {setSwitched("");onSelectMatter(null)}}
        onOpenThread={onOpenThread}
        onGlobalRefresh={onRefresh}
        onNotify={onNotify}
      />
    );
  }

  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden bg-surface dark:bg-canvas">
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
          <h1 className="shrink-0 text-[14px] font-semibold text-ink">事项看板</h1>
          <span className="hidden truncate text-[12px] text-ink-3 lg:inline">
            支持跨全部 7 个状态拖拽流转与重开
          </span>
        </div>

        <div className="flex min-w-0 flex-wrap items-center gap-2">
          {hiddenSystemCount > 0 && (
            <button
              type="button"
              onClick={() => {setShowSystemJobs((v) => !v);setSourceFilter("all")}}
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
            <Search className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-ink-3" />
            <input
              type="text"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              placeholder="搜索任务或会话…"
              className="ade-input h-7 w-44 py-0 pr-6 pl-7.5 text-[12px]"
            />
            {query && (
              <button
                type="button"
                aria-label="清空搜索"
                onClick={() => setQuery("")}
                className="absolute right-1.5 top-1/2 -translate-y-1/2 text-ink-3 hover:text-ink"
              >
                <X className="size-3" />
              </button>
            )}
          </div>

          <SlidingTabs
            ariaLabel="事项视图切换"
            variant="segmented"
            value={mode}
            onChange={setMode}
            items={[
              {
                id: "board",
                label: "看板",
                icon: <Columns3 className="size-3" />,
              },
              {
                id: "list",
                label: "列表",
                icon: <List className="size-3" />,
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
        <input className="ade-input h-8 w-full text-xs sm:hidden" type="search" value={query} onChange={e=>setQuery(e.target.value)} aria-label="搜索任务或会话" placeholder="搜索任务或会话…"/>
        <select aria-label="筛选事项状态" className="rounded-md border border-line bg-surface px-2 py-1" value={stateFilter} onChange={e=>setStateFilter(e.target.value)}>
          <option value="all">全部状态</option>
          <option value="unfinished">未结束</option>
          <option value="running">执行中</option>
          <option value="live">有执行记录在途</option>
          <option value="needs">等我处理</option>
          <option value="stopped">未结束但没有执行</option>
          {MATTER_STATES.map(state=><option key={state} value={state}>{getMatterStateMeta(state).label}</option>)}
        </select>
        <span aria-live="polite">{filteredMatters.length} 项</span>
        {(query || sourceFilter!=="all" || stateFilter!=="all") && <button onClick={()=>{setQuery("");setSourceFilter("all");setStateFilter("all")}}>清除筛选</button>}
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
        <div {...keepScroll("board")} className="min-h-0 flex-1 overflow-x-auto overflow-y-hidden bg-inset/45 p-4 dark:bg-page/35">
          <div className="flex h-full min-w-max gap-3">
            {MATTER_STATES.filter(l=>stateFilter==="all"||l===stateFilter||filteredMatters.some(m=>m.state===l)).map((lane) => {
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
                  className={`flex h-full w-[252px] shrink-0 flex-col rounded-[11px] border transition-colors ${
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
                        const gateCnt = openGateCountByMatter.get(m.id) ?? 0;
                        const activeRun = executionSummary(activeStates(m));
                        const summary = cleanSummaryLine(
                          m.latest_summary || m.context_pack?.intent || "",
                        );
                        const isDragging = draggingId === m.id;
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
                            onClick={() => onSelectMatter(m.id)}
                            className={`cursor-pointer space-y-2 rounded-[9px] border border-line bg-surface p-3 shadow-xs transition-[transform,opacity,border-color] hover:border-line-strong active:cursor-grabbing ${
                              isDragging ? "opacity-45" : ""
                            }`}
                          >
                            <div className="line-clamp-2 text-[12.5px] font-semibold leading-snug text-ink">
                              <button type="button" className="text-left hover:underline">{m.title}</button>
                              {idleReason(m) && <span className="block text-[12px] text-ink-2">{idleReason(m)}</span>}
                            </div>
                            {sessionLink(m)}
                            {summary && summary !== m.title && (
                              <p className="line-clamp-2 text-[11.5px] leading-relaxed text-ink-3">
                                {summary}
                              </p>
                            )}
                            {(gateCnt > 0 || activeRun) && (
                              <div className="flex flex-wrap items-center gap-1.5 text-[11px]">
                                {gateCnt > 0 && (
                                  <span className="inline-flex items-center gap-1 rounded-[5px] bg-orange-tint px-1.5 py-0.5 font-medium text-orange">
                                    <CircleAlert className="size-3" />
                                    {gateCnt} 个待决策
                                  </span>
                                )}
                                {activeRun && (
                                  <span className="inline-flex items-center gap-1 rounded-[5px] bg-accent-tint px-1.5 py-0.5 font-medium text-accent">
                                    {activeStates(m).includes("running") && <span className="size-1.5 animate-pulse rounded-full bg-current" />}
                                    {activeRun}
                                  </span>
                                )}
                              </div>
                            )}
                            <div className="flex items-center justify-between gap-2 pt-0.5 text-[11px] text-ink-3">
                              <span className="inline-flex min-w-0 items-center gap-1.5">
                                <SourceGlyph channel={m.source_channel} className="size-3 shrink-0" />
                                <span className="truncate">{vis.label}</span>
                              </span>
                              <span className="inline-flex shrink-0 items-center gap-1.5">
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
              {MATTER_STATES.filter(l=>stateFilter==="all"||l===stateFilter||filteredMatters.some(m=>m.state===l)).map((lane) => {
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
                        const activeRun = executionSummary(activeStates(m));
                        return (
                          <article
                            key={m.id}
                            onClick={() => onSelectMatter(m.id)}
                            className="flex w-full cursor-pointer flex-wrap items-center justify-between gap-3 px-3.5 py-2.5 text-left transition-colors hover:bg-hover/65"
                          >
                            <div className="flex min-w-0 flex-1 items-center gap-2.5">
                              <SourceGlyph channel={m.source_channel} className="size-3.5 shrink-0" />
                              <span className="truncate text-[13px] font-medium text-ink">
                                <button type="button" className="text-left hover:underline">{m.title}</button>
                              {idleReason(m) && <span className="block text-[12px] text-ink-2">{idleReason(m)}</span>}
                              </span>
                            </div>
                            {sessionLink(m)}
                            <div className="flex shrink-0 items-center gap-3 text-[11.5px] text-ink-3">
                              <span className="hidden sm:inline">{vis.label}</span>
                              {m.latest_harness_id && (
                                <HarnessIcon id={m.latest_harness_id} className="size-3.5" />
                              )}
                              <MatterStateInline state={m.state} />{activeRun && <span>{activeRun}</span>}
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
