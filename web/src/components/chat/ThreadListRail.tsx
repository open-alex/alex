import { t } from "@lingui/core/macro";
import { useWorkStatus } from "@/lib/workStatus";
import { threadActivity, threadGroups, type Activity } from "./threadActivity";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Folder,
  MoreHorizontal,
  Plus,
  Search,
  Terminal,
  X,
} from "lucide-react";
import { useMemo, useRef, useState } from "react";
import { Link } from "wouter";
import { api, type ThreadInfo, type WorktreeDiffResponse } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { Popover } from "@/components/affect/popover-clean";
import { Tooltip } from "@/components/affect/tooltip-clean";
import { ExecutorLogo } from "@/components/brand/ProductLogo";
import {
  formatRelativeShort,
  groupThreadsByRecency,
  stripTitleMarkdown,
} from "./chatUtils";

type RailViewMode = "status" | "timeline" | "grouped";

function threadNodeLabel(th: ThreadInfo): string {
  return (
    th.latest_session?.node_name ||
    th.latest_session?.node_id ||
    ""
  ).trim();
}

function threadGroupKey(th: ThreadInfo): string {
  const wt = (th.latest_session?.worktree_path ?? "").trim();
  if (wt) return wt;
  const cwd = (th.latest_session?.cwd ?? "").trim();
  if (cwd && cwd !== ".") return cwd;
  return t`未绑定目录（总台/问答）`;
}

function ThreadRow({
  thread,
  activity,
  active,
  diffTotals,
  onSelect,
  onNewChat,
  onDetach,
}: {
  thread: ThreadInfo;
  activity: Activity;
  active: boolean;
  diffTotals: { added: number; removed: number } | null;
  onSelect?: () => void;
  onNewChat: () => void;
  onDetach: (threadId: string) => void;
}) {
  const [menuOpen, setMenuOpen] = useState(false);
  const [copied, setCopied] = useState(false);
  const moreRef = useRef<HTMLButtonElement | null>(null);

  const isRun = thread.Status === "running" && !activity.held;
  const isAsk = thread.Status === "waiting_approval";
  const isUnknown = thread.Status === "outcome_unknown";
  const rel = formatRelativeShort(thread.UpdatedAt || thread.CreatedAt);
  const harness = thread.latest_session?.harness;
  const nodeName = threadNodeLabel(thread) || t`默认设备`;
  const title = activity.title;
  const canDetach = Boolean(
    thread.latest_session?.session_id &&
    thread.latest_session?.status !== "detached_external" &&
    thread.Status !== "detached_external",
  );

  const handleCopyId = () => {
    void navigator.clipboard?.writeText(thread.ID).then(() => {
      setCopied(true);
      window.setTimeout(() => {
        setCopied(false);
        setMenuOpen(false);
      }, 650);
    });
  };

  return (
    <div
      className={`group relative flex items-center rounded-[8px] transition-colors ${
        active ? "bg-[var(--fill-strong)]" : "hover:bg-[var(--fill)]"
      }`}
    >
      <Link
        href={`/c/${thread.ID}`}
        onClick={onSelect}
        className="flex min-w-0 flex-1 flex-col gap-[3px] px-2 py-[7px] text-[var(--ink)] no-underline"
      >
        <div className="flex min-w-0 items-center gap-[7px]">
          <span className="relative flex size-[15px] shrink-0 items-center justify-center">
            <ExecutorLogo executor={harness} size="sm" variant="glyph" />
            {isRun ? (
              <span
                aria-label={t`运行中`}
                className={`absolute -right-[2px] -bottom-[2px] size-[6px] animate-pulse rounded-full bg-[var(--working)] ring-[1.5px] ${
                  active
                    ? "ring-[var(--fill-strong)]"
                    : "ring-[var(--surface-l2)]"
                }`}
              />
            ) : isAsk ? (
              <span
                aria-label={t`待审批`}
                className={`absolute -right-[2px] -bottom-[2px] size-[6px] rounded-full bg-[var(--attention)] ring-[1.5px] ${
                  active
                    ? "ring-[var(--fill-strong)]"
                    : "ring-[var(--surface-l2)]"
                }`}
              />
            ) : isUnknown ? (
              <span
                aria-label={t`已中断`}
                className={`absolute -right-[2px] -bottom-[2px] size-[6px] rounded-full bg-[var(--ink-3)] ring-[1.5px] ${
                  active
                    ? "ring-[var(--fill-strong)]"
                    : "ring-[var(--surface-l2)]"
                }`}
              />
            ) : null}
          </span>

          <span
            className={`min-w-0 flex-1 truncate text-[12.5px] leading-[1.35] ${
              active
                ? "font-medium text-[var(--ink)]"
                : "font-[450] text-[var(--ink)]/90"
            }`}
            title={title}
          >
            {title}
          </span>
        </div>

        <div className="flex items-center justify-between gap-1.5 pl-[22px] text-[10.5px] tabular-nums text-[var(--ink-3)]">
          <span
            className="min-w-0 truncate"
            title={activity.note + " · " + nodeName}
          >
            {activity.note}
            {nodeName !== t`默认设备` ? " · " + nodeName : ""}
          </span>
          <span className="flex shrink-0 items-center gap-1.5">
            {diffTotals && (diffTotals.added > 0 || diffTotals.removed > 0) && (
              <span className="flex shrink-0 items-center gap-1 font-mono text-[10.5px]">
                <span className="text-[var(--success-fg)]">
                  +{diffTotals.added}
                </span>
                <span className="text-[var(--danger-fg)]">
                  -{diffTotals.removed}
                </span>
              </span>
            )}
            {rel && <span>{rel}</span>}
          </span>
        </div>
      </Link>

      <button
        ref={moreRef}
        type="button"
        aria-label={t`对话操作`}
        onClick={(e) => {
          e.preventDefault();
          e.stopPropagation();
          setMenuOpen((v) => !v);
        }}
        className={`absolute top-1.5 right-1 inline-flex size-6 shrink-0 items-center justify-center rounded-[6px] text-[var(--ink-3)] transition-opacity hover:bg-[var(--fill-strong)] hover:text-[var(--ink)] ${
          menuOpen
            ? "bg-[var(--fill-strong)] opacity-100"
            : "hidden bg-[var(--surface-l2)]/90 group-hover:inline-flex"
        }`}
      >
        <MoreHorizontal className="size-3.5" strokeWidth={1.75} />
      </button>

      <Popover
        open={menuOpen}
        onClose={() => setMenuOpen(false)}
        anchor={moreRef}
        side="bottom"
        align="end"
        width={176}
      >
        <div
          className="flex flex-col gap-0.5 p-1.5 text-[12.5px]"
          data-thread-menu
        >
          <button
            type="button"
            onClick={() => {
              setMenuOpen(false);
              onNewChat();
            }}
            className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[var(--ink)] hover:bg-[var(--fill)]"
          >
            <Plus className="size-3.5 text-[var(--ink-3)]" strokeWidth={1.75} />
            <span>{t`新建会话`}</span>
          </button>
          <button
            type="button"
            onClick={handleCopyId}
            className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[var(--ink)] hover:bg-[var(--fill)]"
          >
            {copied ? (
              <Check
                className="size-3.5 text-[var(--success-fg)]"
                strokeWidth={1.75}
              />
            ) : (
              <Copy
                className="size-3.5 text-[var(--ink-3)]"
                strokeWidth={1.75}
              />
            )}
            <span>{copied ? t`已复制 ID` : t`复制会话 ID`}</span>
          </button>
          {canDetach && (
            <button
              type="button"
              onClick={() => {
                setMenuOpen(false);
                onDetach(thread.ID);
              }}
              className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-[var(--ink)] hover:bg-[var(--fill)]"
            >
              <Terminal
                className="size-3.5 text-[var(--ink-3)]"
                strokeWidth={1.75}
              />
              <span>{t`终端接管`}</span>
            </button>
          )}
        </div>
      </Popover>
    </div>
  );
}

export function ThreadListRail({
  threads,
  activeId,
  activeDiffTotals,
  onSelectThread,
  onNewChat,
  onDetachThread,
  onCloseMobile,
}: {
  threads: ThreadInfo[];
  activeId?: string;
  activeDiffTotals: { added: number; removed: number } | null;
  onSelectThread?: () => void;
  onNewChat: () => void;
  onDetachThread: (threadId: string) => void;
  onCloseMobile?: () => void;
}) {
  const qc = useQueryClient();
  const [query, setQuery] = useState("");
  const [nodeFilter, setNodeFilter] = useState("all");
  const [viewMode, setViewMode] = useState<RailViewMode>(() => {
    const pref = localStorage.getItem("alex.threadView");
    return pref === "timeline" || pref === "grouped" ? pref : "status";
  });
  const progress = useWorkStatus().data;
  const activities = useMemo(
    () => new Map(threads.map((th) => [th.ID, threadActivity(th, progress)])),
    [threads, progress],
  );
  const [folded, setFolded] = useState<Record<string, boolean>>({});
  const [nodeMenuOpen, setNodeMenuOpen] = useState(false);
  const [viewMenuOpen, setViewMenuOpen] = useState(false);
  const [collapsedDirs, setCollapsedDirs] = useState<Record<string, boolean>>(
    {},
  );
  const nodeBtnRef = useRef<HTMLButtonElement | null>(null);
  const viewBtnRef = useRef<HTMLButtonElement | null>(null);

  const nodeOptions = useMemo(() => {
    const seen = new Set<string>();
    for (const th of threads) {
      const label = threadNodeLabel(th);
      if (label) seen.add(label);
    }
    return Array.from(seen).sort((a, b) => a.localeCompare(b));
  }, [threads]);

  // 标题会换成概括的说法，本人记得的往往是自己说过的原话。和全局搜索用同一份结果。
  const words = query.trim();
  const said = useQuery({
    queryKey: ["search", words],
    queryFn: ({ signal }) => api.search(words, signal),
    enabled: words.length >= 2,
  });

  const filtered = useMemo(() => {
    const q = words.toLowerCase();
    // 检索时有一个词对上就算。这里不按像不像排序，所以每个词都要有。
    const found = new Set(
      said.data
        ?.filter((hit) => q.split(/\s+/).every((word) => hit.Content.toLowerCase().includes(word)))
        .map((hit) => hit.ThreadID),
    );
    return threads.filter((th) => {
      if (nodeFilter !== "all" && threadNodeLabel(th) !== nodeFilter)
        return false;
      if (!q) return true;
      const title = stripTitleMarkdown(th.Title || th.ID).toLowerCase();
      const node = threadNodeLabel(th).toLowerCase();
      const harness = (th.latest_session?.harness || "").toLowerCase();
      return (
        title.includes(q) ||
        found.has(th.ID) ||
        activities.get(th.ID)?.search.includes(q) ||
        node.includes(q) ||
        harness.includes(q) ||
        th.ID.toLowerCase().includes(q)
      );
    });
  }, [threads, words, said.data, nodeFilter, activities]);

  const timelineGroups = useMemo(
    () => groupThreadsByRecency(filtered),
    [filtered],
  );

  const dirGroups = useMemo(() => {
    const map = new Map<string, ThreadInfo[]>();
    for (const th of filtered) {
      const key = threadGroupKey(th);
      const list = map.get(key) ?? [];
      list.push(th);
      map.set(key, list);
    }
    const entries = Array.from(map.entries());
    entries.sort(([a], [b]) => {
      const aUnbound = a.startsWith(t`未绑定目录`);
      const bUnbound = b.startsWith(t`未绑定目录`);
      if (aUnbound !== bUnbound) return aUnbound ? 1 : -1;
      return a.localeCompare(b);
    });
    return entries.map(([label, items]) => ({ label, items }));
  }, [filtered]);

  const getDiffTotals = (
    th: ThreadInfo,
  ): { added: number; removed: number } | null => {
    if (th.ID === activeId && activeDiffTotals) return activeDiffTotals;
    const sessId = th.latest_session?.session_id;
    if (!sessId) return null;
    const cached = qc.getQueryData<WorktreeDiffResponse>([
      "worktree-diff",
      sessId,
    ]);
    const files = cached?.files;
    if (!files || files.length === 0) return null;
    return files.reduce(
      (acc, f) => ({
        added: acc.added + f.added,
        removed: acc.removed + f.removed,
      }),
      { added: 0, removed: 0 },
    );
  };

  return (
    <div className="flex h-full min-h-0 flex-col bg-[var(--surface-l2)]">
      {/* 40px header pixel-aligned with ChatPage top breadcrumb border */}
      <div className="flex h-[40px] shrink-0 items-center justify-between gap-2 border-b border-[var(--border)] px-3">
        <div className="flex min-w-0 items-center gap-1.5">
          <span className="text-[12.5px] font-semibold text-[var(--ink)]">{t`对话`}</span>
          <Badge size="sm">{filtered.length}</Badge>
        </div>
        <div className="flex items-center gap-0.5">
          <Tooltip content={t`新建对话`} side="bottom">
            <IconButton
              label={t`新建对话`}
              size="sm"
              onClick={onNewChat}
              icon={<Plus className="size-3.5" strokeWidth={1.75} />}
            />
          </Tooltip>
          {onCloseMobile && (
            <IconButton
              label={t`关闭对话列表`}
              size="sm"
              onClick={onCloseMobile}
              icon={<X className="size-3.5" strokeWidth={1.75} />}
            />
          )}
        </div>
      </div>

      {/* Compact search */}
      <div className="shrink-0 px-2.5 pt-2 pb-1.5">
        <div className="flex h-7 items-center gap-1.5 rounded-[6px] border border-[var(--border)] bg-[var(--card)] px-2 transition-colors focus-within:border-[var(--border-strong)]">
          <Search
            className="size-3 shrink-0 text-[var(--ink-3)]"
            strokeWidth={1.75}
          />
          <input
            type="text"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={t`搜索对话…`}
            aria-label={t`搜索对话`}
            className="min-w-0 flex-1 bg-transparent text-[12px] text-[var(--ink)] placeholder:text-[var(--ink-3)] outline-none"
          />
          {query && (
            <button
              type="button"
              aria-label={t`清除搜索`}
              onClick={() => setQuery("")}
              className="rounded p-0.5 text-[var(--ink-3)] hover:bg-[var(--fill)] hover:text-[var(--ink)]"
            >
              <X className="size-3" strokeWidth={1.75} />
            </button>
          )}
        </div>
      </div>

      {/* Compact filter row: Node filter + Timeline / Directory group switcher */}
      <div className="flex shrink-0 items-center gap-1.5 px-2.5 pb-1.5">
        <button
          ref={nodeBtnRef}
          type="button"
          onClick={() => setNodeMenuOpen((v) => !v)}
          data-rail-node-filter
          aria-haspopup="menu"
          aria-expanded={nodeMenuOpen}
          className="flex h-[26px] min-w-0 flex-1 items-center justify-between gap-1 rounded-[6px] border border-[var(--border)] bg-[var(--fill)] px-2 text-[11.5px] text-[var(--ink-2)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--fill-strong)] hover:text-[var(--ink)]"
        >
          <span className="truncate">
            {nodeFilter === "all" ? t`全部设备` : nodeFilter}
          </span>
          <ChevronDown
            className="size-3 shrink-0 opacity-65"
            strokeWidth={1.75}
          />
        </button>

        <Popover
          open={nodeMenuOpen}
          onClose={() => setNodeMenuOpen(false)}
          anchor={nodeBtnRef}
          side="bottom"
          align="start"
          width={180}
        >
          <div
            className="flex flex-col gap-0.5 p-1.5 text-[12px]"
            data-rail-node-menu
          >
            <button
              type="button"
              onClick={() => {
                setNodeFilter("all");
                setNodeMenuOpen(false);
              }}
              className={`flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left ${
                nodeFilter === "all"
                  ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                  : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
              }`}
            >
              <span>{t`全部设备`}</span>
              {nodeFilter === "all" && (
                <Check className="size-3.5 shrink-0" strokeWidth={1.75} />
              )}
            </button>
            {nodeOptions.map((n) => (
              <button
                key={n}
                type="button"
                onClick={() => {
                  setNodeFilter(n);
                  setNodeMenuOpen(false);
                }}
                className={`flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left ${
                  nodeFilter === n
                    ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                    : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
                }`}
              >
                <span className="truncate">{n}</span>
                {nodeFilter === n && (
                  <Check className="size-3.5 shrink-0" strokeWidth={1.75} />
                )}
              </button>
            ))}
          </div>
        </Popover>

        <button
          ref={viewBtnRef}
          type="button"
          onClick={() => setViewMenuOpen((v) => !v)}
          data-rail-view-filter
          aria-haspopup="menu"
          aria-expanded={viewMenuOpen}
          className="flex h-[26px] shrink-0 items-center gap-1 rounded-[6px] border border-[var(--border)] bg-[var(--fill)] px-2 text-[11.5px] text-[var(--ink-2)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--fill-strong)] hover:text-[var(--ink)]"
        >
          <span className="whitespace-nowrap">
            {viewMode === "status"
              ? t`按状态`
              : viewMode === "timeline"
                ? t`时间线`
                : t`按目录分组`}
          </span>
          <ChevronDown
            className="size-3 shrink-0 opacity-65"
            strokeWidth={1.75}
          />
        </button>

        <Popover
          open={viewMenuOpen}
          onClose={() => setViewMenuOpen(false)}
          anchor={viewBtnRef}
          side="bottom"
          align="end"
          width={156}
        >
          <div
            className="flex flex-col gap-0.5 p-1.5 text-[12px]"
            data-rail-view-menu
          >
            {[
              { id: "status" as const, label: t`按状态` },
              { id: "timeline" as const, label: t`时间线` },
              { id: "grouped" as const, label: t`按目录分组` },
            ].map((opt) => (
              <button
                key={opt.id}
                type="button"
                onClick={() => {
                  setViewMode(opt.id);
                  localStorage.setItem("alex.threadView", opt.id);
                  setViewMenuOpen(false);
                }}
                className={`flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left ${
                  viewMode === opt.id
                    ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                    : "text-[var(--ink-2)] hover:bg-[var(--fill)]"
                }`}
              >
                <span>{opt.label}</span>
                {viewMode === opt.id && (
                  <Check className="size-3.5 shrink-0" strokeWidth={1.75} />
                )}
              </button>
            ))}
          </div>
        </Popover>
      </div>

      <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-3">
        {said.isError && (
          <div role="alert" className="px-2 py-2 text-[12px] text-[var(--ink-3)]">{t`消息搜索失败，请稍后重试`}</div>
        )}
        {filtered.length === 0 ? (
          <div className="px-2 py-6 text-[12px] text-[var(--ink-3)]">
            {said.isFetching
              ? t`搜索中…`
              : words || nodeFilter !== "all"
                ? t`没有匹配的对话`
                : t`暂无对话记录`}
          </div>
        ) : viewMode === "status" ? (
          <div className="flex flex-col gap-2">
            {threadGroups.map(([key, label, color]) => {
              const items = filtered.filter(
                (th) => activities.get(th.ID)?.state === key,
              );
              if (!items.length) return null;
              const compact = key === "ended" && items.length > 4;
              const collapsed = !query.trim() && (folded[key] ?? compact);
              const visible = collapsed
                ? items.filter(
                    (th, i) =>
                      th.ID === activeId ||
                      (compact && folded[key] === undefined && i < 4),
                  )
                : items;
              return (
                <section key={key} data-thread-state={key} aria-label={label}>
                  <button
                    type="button"
                    aria-expanded={!collapsed}
                    className="flex w-full items-center gap-1.5 rounded px-1.5 py-1.5 text-[12px] font-medium text-[var(--ink-2)] hover:bg-[var(--fill)]"
                    onClick={() =>
                      setFolded((prev) => ({ ...prev, [key]: !collapsed }))
                    }
                  >
                    {collapsed ? (
                      <ChevronRight size={13} />
                    ) : (
                      <ChevronDown size={13} />
                    )}
                    <span
                      style={{ background: color }}
                      className="size-1.5 rounded-full"
                    />
                    {label}
                    <span className="ml-auto tabular-nums text-[var(--ink-3)]">
                      {items.length}
                    </span>
                  </button>
                  {visible.map((th) => (
                    <ThreadRow
                      key={th.ID}
                      thread={th}
                      activity={activities.get(th.ID)!}
                      active={th.ID === activeId}
                      diffTotals={getDiffTotals(th)}
                      onSelect={onSelectThread}
                      onNewChat={onNewChat}
                      onDetach={onDetachThread}
                    />
                  ))}
                  {collapsed && compact && items.length > visible.length && (
                    <button
                      className="w-full py-2 text-[12px] text-[var(--working-fg)]"
                      onClick={() =>
                        setFolded((prev) => ({ ...prev, [key]: false }))
                      }
                    >{t`展开其余 ${items.length - visible.length} 条`}</button>
                  )}
                </section>
              );
            })}
          </div>
        ) : viewMode === "timeline" ? (
          <div className="flex flex-col gap-3">
            {timelineGroups.map((g) => (
              <div key={g.label} className="flex flex-col gap-[2px]">
                <div className="flex items-center justify-between px-1.5 py-1 text-[11px] font-medium text-[var(--ink-3)]">
                  <span>{g.label}</span>
                  <span className="tabular-nums">{g.items.length}</span>
                </div>
                {g.items.map((th) => (
                  <ThreadRow
                    key={th.ID}
                    thread={th}
                    activity={activities.get(th.ID)!}
                    active={th.ID === activeId}
                    diffTotals={getDiffTotals(th)}
                    onSelect={onSelectThread}
                    onNewChat={onNewChat}
                    onDetach={onDetachThread}
                  />
                ))}
              </div>
            ))}
          </div>
        ) : (
          <div className="flex flex-col gap-2.5">
            {dirGroups.map((g) => {
              const collapsed = !!collapsedDirs[g.label];
              return (
                <div key={g.label} className="flex flex-col gap-[2px]">
                  <button
                    type="button"
                    onClick={() =>
                      setCollapsedDirs((prev) => ({
                        ...prev,
                        [g.label]: !prev[g.label],
                      }))
                    }
                    className="flex w-full items-center justify-between gap-1.5 rounded-[5px] px-1.5 py-1 text-left text-[11px] font-medium text-[var(--ink-3)] hover:bg-[var(--fill)] hover:text-[var(--ink-2)]"
                  >
                    <span className="flex min-w-0 flex-1 items-center gap-1">
                      {collapsed ? (
                        <ChevronRight
                          className="size-3 shrink-0"
                          strokeWidth={1.75}
                        />
                      ) : (
                        <ChevronDown
                          className="size-3 shrink-0"
                          strokeWidth={1.75}
                        />
                      )}
                      {!g.label.startsWith(t`未绑定目录`) && (
                        <Folder
                          className="size-3 shrink-0 opacity-75"
                          strokeWidth={1.75}
                        />
                      )}
                      <span
                        className="truncate font-mono text-[10.5px]"
                        title={g.label}
                      >
                        {g.label}
                      </span>
                    </span>
                    <span className="shrink-0 tabular-nums">
                      {g.items.length}
                    </span>
                  </button>
                  {!collapsed &&
                    g.items.map((th) => (
                      <ThreadRow
                        key={th.ID}
                        thread={th}
                        activity={activities.get(th.ID)!}
                        active={th.ID === activeId}
                        diffTotals={getDiffTotals(th)}
                        onSelect={onSelectThread}
                        onNewChat={onNewChat}
                        onDetach={onDetachThread}
                      />
                    ))}
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}
