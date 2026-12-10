import { useEffect, useMemo, useState, type CSSProperties } from "react";
import {
  Check,
  CheckCircle2,
  CircleAlert,
  Inbox as InboxIcon,
  Plus,
  Search,
  X,
} from "lucide-react";
import { api, type GateDTO, type MatterDTO, type NodeDTO, type ThreadDTO } from "../api/client";
import { cleanSummaryLine, formatRelativeTime, formatUSD } from "../lib/format";
import { HarnessIcon, harnessDisplayName } from "../components/ade/HarnessIcons";
import { NewTaskCanvas } from "../components/ade/NewTaskCanvas";
import { SlidingTabs } from "../components/ade/SlidingTabs";
import {
  SourceBadge,
  SourceGlyph,
  displaySourceActor,
  getSourceVisual,
  normalizeSourceChannel,
  useChannelMetaVersion,
} from "../components/ade/SourceBadge";
import { isActiveRunState } from "../components/ade/StatusPills";
import GlideMenu from "../components/beautifui/GlideMenu";
import { ValuePill } from "../components/beautifui/ValuePill";
import ThreadView from "./ThreadView";

interface InboxViewProps {
  threads: ThreadDTO[];
  matters: MatterDTO[];
  gates: GateDTO[];
  nodes: NodeDTO[];
  refreshToken: number;
  selectedMatterId: string | null;
  composingNew: boolean;
  onSelectMatter: (matterId: string) => void;
  onOpenThread: (threadId: string) => void;
  onStartNewTask: () => void;
  onCancelNewTask: () => void;
  onLaunchedMatter: (matter: MatterDTO) => void;
  onRefresh: () => Promise<void>;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

type InboxFilter = "all" | "focus" | "waiting" | "done";

function readInitialInboxFilter(): InboxFilter {
  try {
    const f = new URLSearchParams(window.location.search).get("filter") || window.localStorage.getItem("alex_inbox_filter");
    if (f === "all" || f === "focus" || f === "waiting" || f === "done") return f;
  } catch {
    // ignore
  }
  return "focus";
}

const GATE_TAG: Record<string, string> = {
  design_confirm: "Design Review",
  code_merge: "Merge Approval",
  budget_cap: "Budget Cap",
  high_risk_tool: "Tool Approval",
  outbound_send: "Outbound",
  secret_grant: "Secret",
  human_question: "Question",
  mitigation_approval: "Mitigation",
  external_inquiry: "Inquiry",
};

interface FeedItem {
  key: string;
  matterId?: string;
  threadId?: string;
  section: "decision" | "active" | "ready" | "done";
  title: string;
  subtitle: string;
  sourceChannel?: string;
  sourceActor?: string;
  tag?: string;
  matter?: MatterDTO;
  gate?: GateDTO;
  updatedAt?: string;
}

export default function InboxView({
  threads,
  matters,
  gates,
  nodes,
  refreshToken,
  selectedMatterId,
  composingNew,
  onSelectMatter,
  onOpenThread,
  onStartNewTask,
  onCancelNewTask,
  onLaunchedMatter,
  onRefresh,
  onNotify,
}: InboxViewProps) {
  useChannelMetaVersion();
  const [filter, setFilter] = useState<InboxFilter>(readInitialInboxFilter);
  const [sourceFilter, setSourceFilter] = useState<string>("all");
  const [searchOpen, setSearchOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [expanded, setExpanded] = useState(false);
  const [mobileDetailOpen, setMobileDetailOpen] = useState(false);
  const [selectedGateThreadId, setSelectedGateThreadId] = useState<string | null>(null);
  const [completingId, setCompletingId] = useState<string | null>(null);

  const threadById = useMemo(() => {
    const map = new Map<string, ThreadDTO>();
    for (const t of threads) map.set(t.id, t);
    return map;
  }, [threads]);

  useEffect(() => {
    try {
      window.localStorage.setItem("alex_inbox_filter", filter);
    } catch {
      // ignore
    }
  }, [filter]);

  const matterById = useMemo(() => {
    const map = new Map<string, MatterDTO>();
    for (const m of matters) map.set(m.id, m);
    return map;
  }, [matters]);

  const gatesByMatter = useMemo(() => {
    const map = new Map<string, GateDTO[]>();
    for (const g of gates) {
      if (!g.matter_id) continue;
      const list = map.get(g.matter_id) ?? [];
      list.push(g);
      map.set(g.matter_id, list);
    }
    return map;
  }, [gates]);

  const counts = useMemo(() => {
    const waitingMatters = new Set<string>();
    for (const g of gates) {
      if (g.matter_id) waitingMatters.add(g.matter_id);
    }
    let active = 0;
    let ready = 0;
    let done = 0;
    for (const m of matters) {
      if (m.state === "done" || m.state === "canceled") done++;
      else if (m.state === "verifying") ready++;
      else if (!waitingMatters.has(m.id)) active++;
    }
    return {
      all: gates.length + active + ready + done,
      focus: gates.length + active + ready,
      waiting: gates.length,
      done,
    };
  }, [matters, gates]);

  const sourceCounts = useMemo(() => {
    const map = new Map<string, number>();
    for (const m of matters) {
      const ch = normalizeSourceChannel(m.source_channel);
      map.set(ch, (map.get(ch) ?? 0) + 1);
    }
    const order = ["feishu", "alert", "cron", "webhook", "mcp", "web"];
    return Array.from(map.entries()).sort((a, b) => {
      const ia = order.indexOf(a[0]);
      const ib = order.indexOf(b[0]);
      if (ia !== -1 || ib !== -1) {
        return (ia === -1 ? 99 : ia) - (ib === -1 ? 99 : ib);
      }
      return a[0].localeCompare(b[0]);
    });
  }, [matters]);

  // Build ordered Feedly/Linear triage items grouped by human actionability
  const feedItems = useMemo<FeedItem[]>(() => {
    const q = query.trim().toLowerCase();
    const matchesQuery = (text: string) => !q || text.toLowerCase().includes(q);
    const matchesSource = (m: MatterDTO) =>
      sourceFilter === "all" || normalizeSourceChannel(m.source_channel) === sourceFilter;
    const matterHaystack = (m: MatterDTO) =>
      `${m.title} ${m.source_channel ?? ""} ${m.source_actor ?? ""} ${m.context_pack?.intent ?? ""} ${m.latest_summary ?? ""}`;
    const items: FeedItem[] = [];
    const seenMatterInDecisions = new Set<string>();

    const summaryFor = (m: MatterDTO, fallback: string) =>
      cleanSummaryLine(
        m.latest_summary ||
          m.context_pack?.progress?.completed?.slice(-1)[0] ||
          m.context_pack?.intent ||
          fallback,
      );

    // 1. Needs Your Decision (ALL open gates, including thread-scoped gates without a backing Matter)
    if (filter === "all" || filter === "focus" || filter === "waiting") {
      for (const g of gates) {
        if (g.matter_id) {
          const m = matterById.get(g.matter_id);
          if (!m || !matchesSource(m)) continue;
          const haystack = `${g.title} ${g.summary} ${matterHaystack(m)}`;
          if (!matchesQuery(haystack)) continue;
          seenMatterInDecisions.add(m.id);
          items.push({
            key: `gate:${g.id}`,
            matterId: m.id,
            threadId: m.thread_id || g.thread_id,
            section: "decision",
            title: g.title,
            subtitle: m.title,
            sourceChannel: m.source_channel,
            sourceActor: m.source_actor,
            tag: GATE_TAG[g.kind] ?? g.kind,
            matter: m,
            gate: g,
            updatedAt: g.created_at ?? m.updated_at,
          });
          continue;
        }
        const th = g.thread_id ? threadById.get(g.thread_id) : undefined;
        const ch = th?.source_channel ?? "web";
        if (sourceFilter !== "all" && normalizeSourceChannel(ch) !== sourceFilter) continue;
        const threadLabel =
          th?.kind === "main"
            ? "主对话"
            : th?.title?.trim() || getSourceVisual(ch).label || "对话审批";
        const haystack = `${g.title} ${g.summary} ${threadLabel} ${ch}`;
        if (!matchesQuery(haystack)) continue;
        items.push({
          key: `gate:${g.id}`,
          threadId: g.thread_id,
          section: "decision",
          title: g.title,
          subtitle: g.summary || threadLabel,
          sourceChannel: ch,
          sourceActor: th?.source_actor,
          tag: GATE_TAG[g.kind] ?? g.kind,
          gate: g,
          updatedAt: g.created_at ?? th?.updated_at,
        });
      }
    }

    // 2. Active & In Progress
    if (filter === "all" || filter === "focus") {
      for (const m of matters) {
        if (seenMatterInDecisions.has(m.id) || !matchesSource(m)) continue;
        if (m.state === "done" || m.state === "canceled" || m.state === "verifying") continue;
        if (!matchesQuery(matterHaystack(m))) continue;
        items.push({
          key: `matter:${m.id}`,
          matterId: m.id,
          threadId: m.thread_id,
          section: "active",
          title: m.title,
          subtitle: summaryFor(m, "In progress"),
          sourceChannel: m.source_channel,
          sourceActor: m.source_actor,
          tag: m.state === "waiting_external" ? "等待外部" : m.state === "intake" ? "待开始" : undefined,
          matter: m,
          updatedAt: m.updated_at,
        });
      }
    }

    // 3. Ready to Ship (verifying)
    if (filter === "all" || filter === "focus") {
      for (const m of matters) {
        if (seenMatterInDecisions.has(m.id) || !matchesSource(m)) continue;
        if (m.state !== "verifying") continue;
        if (!matchesQuery(matterHaystack(m))) continue;
        items.push({
          key: `ready:${m.id}`,
          matterId: m.id,
          threadId: m.thread_id,
          section: "ready",
          title: m.title,
          subtitle: summaryFor(m, "Ready to review & ship"),
          sourceChannel: m.source_channel,
          sourceActor: m.source_actor,
          matter: m,
          updatedAt: m.updated_at,
        });
      }
    }

    // 4. Completed / Archived (visible in All & Done so past sessions never vanish on refresh!)
    if (filter === "all" || filter === "done") {
      for (const m of matters) {
        if (!matchesSource(m)) continue;
        if (m.state !== "done" && m.state !== "canceled") continue;
        if (!matchesQuery(matterHaystack(m))) continue;
        items.push({
          key: `done:${m.id}`,
          matterId: m.id,
          threadId: m.thread_id,
          section: "done",
          title: m.title,
          subtitle: summaryFor(m, m.state),
          sourceChannel: m.source_channel,
          sourceActor: m.source_actor,
          matter: m,
          updatedAt: m.updated_at,
        });
      }
    }

    return items;
  }, [filter, sourceFilter, gates, matters, matterById, threadById, query]);

  // Auto-select first visible item on desktop when nothing is selected and not composing new
  const effectiveSelected = useMemo<{ matterId: string | null; threadId: string | null }>(() => {
    if (composingNew) return { matterId: null, threadId: null };
    if (selectedGateThreadId && feedItems.some((it) => !it.matterId && it.threadId === selectedGateThreadId)) {
      return { matterId: null, threadId: selectedGateThreadId };
    }
    if (selectedMatterId && matterById.has(selectedMatterId)) {
      const m = matterById.get(selectedMatterId)!;
      return { matterId: m.id, threadId: m.thread_id ?? null };
    }
    const first = feedItems[0];
    return { matterId: first?.matterId ?? null, threadId: first?.threadId ?? null };
  }, [composingNew, selectedGateThreadId, selectedMatterId, matterById, feedItems]);

  // Open mobile detail pane automatically when composingNew becomes true
  useEffect(() => {
    if (composingNew) setMobileDetailOpen(true);
  }, [composingNew]);

  // Linear-style keyboard navigation (j/k or ArrowDown/ArrowUp) when not typing in a field
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      const isInput =
        target &&
        (target.tagName === "INPUT" ||
          target.tagName === "TEXTAREA" ||
          target.tagName === "SELECT" ||
          target.isContentEditable);
      if (isInput || e.metaKey || e.ctrlKey || e.altKey) return;

      if (feedItems.length === 0) return;
      const isCur = (it: FeedItem) =>
        it.matterId
          ? it.matterId === effectiveSelected.matterId
          : Boolean(it.threadId && it.threadId === effectiveSelected.threadId);
      const selectFeedItem = (it: FeedItem) => {
        if (it.matterId) {
          setSelectedGateThreadId(null);
          onSelectMatter(it.matterId);
        } else if (it.threadId) {
          setSelectedGateThreadId(it.threadId);
        }
      };
      if (e.key === "ArrowDown" || e.key === "j") {
        e.preventDefault();
        const curIdx = feedItems.findIndex(isCur);
        const next = feedItems[(curIdx + 1) % feedItems.length];
        if (next) selectFeedItem(next);
      } else if (e.key === "ArrowUp" || e.key === "k") {
        e.preventDefault();
        const curIdx = feedItems.findIndex(isCur);
        const prev = feedItems[(curIdx - 1 + feedItems.length) % feedItems.length];
        if (prev) selectFeedItem(prev);
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [feedItems, effectiveSelected, onSelectMatter]);

  const handleQuickComplete = async (e: React.MouseEvent, matterId: string) => {
    e.stopPropagation();
    setCompletingId(matterId);
    try {
      await api.moveMatter(matterId, "done", "Completed from Focus");
      onNotify("success", "事项已标记完成");
      await onRefresh();
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "Failed to complete task");
    } finally {
      setCompletingId(null);
    }
  };

  const rawSections: Array<{
    id: FeedItem["section"];
    label: string;
    items: FeedItem[];
  }> = [
    {
      id: "decision",
      label: "待决策",
      items: feedItems.filter((i) => i.section === "decision"),
    },
    {
      id: "active",
      label: "进行中",
      items: feedItems.filter((i) => i.section === "active"),
    },
    {
      id: "ready",
      label: "待确认",
      items: feedItems.filter((i) => i.section === "ready"),
    },
    {
      id: "done",
      label: "已完成",
      items: feedItems.filter((i) => i.section === "done"),
    },
  ];
  const sections = rawSections.filter((s) => s.items.length > 0);

  const handleRowClick = (item: FeedItem) => {
    if (item.matterId) {
      setSelectedGateThreadId(null);
      onSelectMatter(item.matterId);
      setMobileDetailOpen(true);
    } else if (item.threadId) {
      setSelectedGateThreadId(item.threadId);
      setMobileDetailOpen(true);
    }
  };

  return (
    <div className="flex h-full min-h-0 overflow-hidden bg-surface dark:bg-canvas">
      {/* LEFT TRIAGE COLUMN — Exact h-12 single header, borderless flat selection, zero bottom bar */}
      {!expanded && (
        <section
          aria-label="Inbox feed"
          className={`flex h-full min-h-0 w-full shrink-0 flex-col border-r border-line bg-inset/50 dark:bg-page/35 lg:w-[348px] xl:w-[372px] ${
            mobileDetailOpen ? "hidden lg:flex" : "flex"
          }`}
        >
          {/* Single Fixed h-[52px] Header Rail (pixel-aligned with right Detail header) */}
          <div className="flex h-[52px] shrink-0 items-center justify-between gap-2 border-b border-line px-3">
            {searchOpen ? (
              <div className="ade-drawer-in flex flex-1 items-center gap-2">
                <Search className="size-3.5 shrink-0 text-ink-3" />
                <input
                  type="text"
                  autoFocus
                  value={query}
                  onChange={(e) => setQuery(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === "Escape") {
                      setQuery("");
                      setSearchOpen(false);
                    }
                  }}
                  placeholder="Filter inbox…"
                  className="w-full bg-transparent text-[12.5px] text-ink placeholder:text-ink-3 focus:outline-none"
                />
                <button
                  type="button"
                  aria-label="Close search"
                  onClick={() => {
                    setQuery("");
                    setSearchOpen(false);
                  }}
                  className="ade-press inline-flex size-7 shrink-0 items-center justify-center rounded-[7px] text-ink-3 hover:bg-hover hover:text-ink"
                >
                  <X className="size-3.5" />
                </button>
              </div>
            ) : (
              <>
                <SlidingTabs
                  ariaLabel="Inbox filters"
                  variant="pill"
                  value={filter}
                  onChange={setFilter}
                  items={(
                    [
                      { id: "focus", label: "聚焦", count: counts.focus },
                      { id: "waiting", label: "待决策", count: counts.waiting },
                      { id: "all", label: "全部", count: counts.all },
                      { id: "done", label: "已结束", count: counts.done },
                    ] as const
                  ).map((t) => ({
                    id: t.id,
                    label: t.label,
                    badge:
                      t.count > 0 ? (
                        <span
                          className={`font-mono text-[10.5px] tabular-nums ${
                            t.id === "waiting"
                              ? "text-orange"
                              : filter === t.id
                                ? "text-ink-2"
                                : "text-ink-3/80"
                          }`}
                        >
                          {t.count}
                        </span>
                      ) : undefined,
                  }))}
                />

                <button
                  type="button"
                  aria-label="Search inbox"
                  title="Filter inbox"
                  onClick={() => setSearchOpen(true)}
                  className={`ade-press inline-flex size-7 shrink-0 items-center justify-center rounded-[7px] ${
                    query
                      ? "bg-hover text-ink"
                      : "text-ink-3 hover:bg-hover hover:text-ink"
                  }`}
                >
                  <Search className="size-3.5" />
                </button>
              </>
            )}
          </div>

          {/* Compact Source Filter Strip (appears whenever matters span >1 source or filter active) */}
          {(sourceCounts.length > 1 || sourceFilter !== "all") && (
            <div className="flex shrink-0 items-center gap-1 overflow-x-auto border-b border-line px-3 py-1.5">
              <button
                type="button"
                onClick={() => setSourceFilter("all")}
                className={`ade-press inline-flex shrink-0 items-center gap-1 rounded-full px-2 py-0.5 text-[11px] transition-colors ${
                  sourceFilter === "all"
                    ? "bg-hover font-medium text-ink shadow-hairline"
                    : "text-ink-3 hover:bg-hover/60 hover:text-ink-2"
                }`}
              >
                <span>全部</span>
                <span className="font-mono text-[10px] opacity-75">{matters.length}</span>
              </button>
              {sourceCounts.map(([ch, cnt]) => {
                const vis = getSourceVisual(ch);
                const active = sourceFilter === ch;
                return (
                  <button
                    key={ch}
                    type="button"
                    onClick={() => setSourceFilter(active ? "all" : ch)}
                    className={`ade-press inline-flex shrink-0 items-center gap-1 rounded-full px-2 py-0.5 text-[11px] transition-colors ${
                      active
                        ? "bg-hover font-medium text-ink shadow-hairline"
                        : "text-ink-3 hover:bg-hover/60 hover:text-ink-2"
                    }`}
                  >
                    <SourceGlyph channel={ch} className={vis.iconUrl ? "size-3" : "size-2.5"} />
                    <span>{vis.label}</span>
                    <span className="font-mono text-[10px] opacity-75">{cnt}</span>
                  </button>
                );
              })}
            </div>
          )}

          {/* Calm Scannable Feed extending cleanly to bottom edge */}
          <div className="min-h-0 flex-1 overflow-y-auto px-2 py-2.5 pb-6">
            {sections.length === 0 ? (
              <div
                key={`empty-${filter}`}
                className="ade-tab-enter flex flex-col items-center justify-center px-6 py-16 text-center"
              >
                <span className="mb-3 inline-flex size-9 items-center justify-center rounded-card bg-hover text-ink-3">
                  <InboxIcon className="size-4" />
                </span>
                <p className="text-[13px] font-medium text-ink">
                  {filter === "done" ? "No completed tasks yet" : "You’re all caught up"}
                </p>
                <p className="mt-1 text-[12px] text-ink-3">
                  {filter === "done"
                    ? "Finished work will appear here."
                    : "Press C or click New Task to delegate work."}
                </p>
                {filter !== "done" && (
                  <button
                    type="button"
                    onClick={() => {
                      onStartNewTask();
                      setMobileDetailOpen(true);
                    }}
                    className="ade-press mt-3 inline-flex items-center gap-1.5 rounded-[7px] bg-hover px-3 py-1.5 text-[12px] font-medium text-ink hover:bg-hover-2"
                  >
                    <Plus className="size-3.5" />
                    New Task
                  </button>
                )}
              </div>
            ) : (
              <div key={`feed-${filter}`} className="space-y-4">
                {sections.map((sec) => (
                  <div key={sec.id} className="space-y-0.5">
                    <div className="flex items-center justify-between px-2.5 py-1">
                      <span className="text-[10.5px] font-medium uppercase tracking-wider text-ink-3">
                        {sec.label}
                      </span>
                      <span className="font-mono text-[10.5px] tabular-nums text-ink-3/80">
                        {sec.items.length}
                      </span>
                    </div>

                    <GlideMenu
                      rowSelector="[data-inbox-row]"
                      className="flex flex-col gap-0.5"
                      highlightClassName="inset-x-0 rounded-[8px] bg-hover/65"
                    >
                      {sec.items.map((item, rowIdx) => {
                        const selected =
                          !composingNew &&
                          (item.matterId
                            ? effectiveSelected.matterId === item.matterId
                            : Boolean(item.threadId && effectiveSelected.threadId === item.threadId));
                        const openCount = item.matterId ? (gatesByMatter.get(item.matterId)?.length ?? 0) : 1;
                        const rowChannel = item.sourceChannel ?? item.matter?.source_channel;
                        const rowActor = item.sourceActor ?? item.matter?.source_actor;

                        return (
                          <div
                            key={item.key}
                            role="button"
                            tabIndex={0}
                            data-inbox-row
                            style={{ "--row-i": rowIdx } as CSSProperties}
                            onClick={() => handleRowClick(item)}
                            onKeyDown={(e) => {
                              if (e.key === "Enter" || e.key === " ") {
                                e.preventDefault();
                                handleRowClick(item);
                              }
                            }}
                            className={`ade-row-stagger group relative z-10 flex cursor-pointer items-start gap-2.5 rounded-[8px] px-2.5 py-2 transition-[background-color,box-shadow] duration-150 ${
                              selected
                                ? "bg-hover text-ink shadow-[inset_0_1px_0_rgba(255,255,255,0.06),0_0_0_1px_rgba(255,255,255,0.045)]"
                                : ""
                            }`}
                          >
                            {/* Calm status dot / icon */}
                            <span className="mt-1 shrink-0">
                              {item.section === "decision" ? (
                                <CircleAlert className="size-3.5 text-orange" />
                              ) : item.section === "ready" ? (
                                <CheckCircle2 className="size-3.5 text-green" />
                              ) : item.section === "done" ? (
                                <Check className="size-3.5 text-ink-3" />
                              ) : isActiveRunState(item.matter?.latest_run_state ?? "") ? (
                                <span className="ade-live-dot mt-0.5 block size-2 rounded-full bg-accent text-accent" />
                              ) : (
                                <span className="mt-0.5 block size-2 rounded-full bg-accent/65" />
                              )}
                            </span>

                            <div className="min-w-0 flex-1 space-y-1">
                              {/* Approved Layout A: Top eyebrow (Source + Actor + Time) above full-width Title */}
                              <div className="flex items-center justify-between gap-2">
                                <div className="flex min-w-0 items-center gap-1.5">
                                  <SourceBadge channel={rowChannel} />
                                  {displaySourceActor(rowChannel, rowActor) && (
                                    <span className="truncate text-[11px] text-ink-2">
                                      {displaySourceActor(rowChannel, rowActor)}
                                    </span>
                                  )}
                                </div>
                                <span className="shrink-0 text-[11px] tabular-nums text-ink-3">
                                  {formatRelativeTime(item.updatedAt)}
                                </span>
                              </div>

                              <div
                                className={`truncate text-[13px] leading-snug ${
                                  selected ? "font-semibold text-ink" : "font-medium text-ink"
                                }`}
                              >
                                {item.title}
                              </div>

                              <p className="truncate text-[12px] text-ink-3">{item.subtitle}</p>

                              {(item.matter?.latest_harness_id ||
                                item.tag ||
                                (item.section !== "decision" && openCount > 0) ||
                                (item.matter?.spent_usd ?? 0) > 0 ||
                                (item.section === "ready" && item.matterId)) && (
                                <div className="flex items-center justify-between gap-2 pt-0.5">
                                  <div className="flex min-w-0 items-center gap-1.5">
                                    {item.matter?.latest_harness_id && (
                                      <span className="inline-flex items-center gap-1 rounded-[6px] bg-inset px-1.5 py-0.5 text-[10.5px] font-medium text-ink-2 shadow-hairline">
                                        <HarnessIcon
                                          id={item.matter.latest_harness_id}
                                          className="size-3.5"
                                        />
                                        <span className="truncate">
                                          {harnessDisplayName(item.matter.latest_harness_id)}
                                        </span>
                                      </span>
                                    )}
                                    {(item.matter?.spent_usd ?? 0) > 0 && (
                                      <span className="font-mono text-[10.5px] tabular-nums text-ink-3">
                                        {formatUSD(item.matter?.spent_usd)}
                                      </span>
                                    )}
                                    {item.tag && <ValuePill tone="orange">{item.tag}</ValuePill>}
                                    {item.section !== "decision" && openCount > 0 && (
                                      <ValuePill tone="orange">{openCount} gate</ValuePill>
                                    )}
                                  </div>

                                  {item.section === "ready" && item.matterId && (
                                    <button
                                      type="button"
                                      disabled={completingId === item.matterId}
                                      onClick={(e) => void handleQuickComplete(e, item.matterId!)}
                                      className="ade-press inline-flex h-5 items-center gap-1 rounded-full bg-green-tint px-2 text-[10.5px] font-medium text-green opacity-100 transition-all duration-150 hover:brightness-95 lg:scale-95 lg:opacity-0 lg:group-hover:scale-100 lg:group-hover:opacity-100"
                                    >
                                      <Check className="size-2.5" />
                                      {completingId === item.matterId ? "…" : "完成"}
                                    </button>
                                  )}
                                </div>
                              )}
                            </div>
                          </div>
                        );
                      })}
                    </GlideMenu>
                  </div>
                ))}
              </div>
            )}
          </div>
        </section>
      )}

      {/* RIGHT FLUID DETAIL / DELEGATION PANE */}
      <section
        aria-label="Task detail"
        className={`min-w-0 flex-1 ${
          !mobileDetailOpen && !expanded ? "hidden lg:block" : "block"
        }`}
      >
        {composingNew || !effectiveSelected.threadId ? (
          <NewTaskCanvas
            nodes={nodes}
            canClose={Boolean(feedItems.length > 0)}
            onCancel={() => {
              onCancelNewTask();
              setMobileDetailOpen(false);
            }}
            onLaunched={(m) => {
              setSelectedGateThreadId(null);
              onLaunchedMatter(m);
              setMobileDetailOpen(true);
            }}
            onNotify={onNotify}
          />
        ) : (
          <ThreadView
            mode="thread"
            threadId={effectiveSelected.threadId}
            nodes={nodes}
            refreshToken={refreshToken}
            embedded={!expanded}
            expanded={expanded}
            backLabel="返回聚焦列表"
            onToggleExpand={() => setExpanded((v) => !v)}
            onBack={() => {
              setExpanded(false);
              setMobileDetailOpen(false);
            }}
            onOpenThread={onOpenThread}
            onGlobalRefresh={onRefresh}
            onNotify={onNotify}
          />
        )}
      </section>
    </div>
  );
}
