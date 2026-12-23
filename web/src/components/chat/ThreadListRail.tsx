import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, ChevronDown, ChevronRight, Folder, Plus, Search, X } from "lucide-react";
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { api, type ThreadInfo, type WorktreeDiffResponse } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { Popover } from "@/components/affect/popover-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { Tooltip } from "@/components/affect/tooltip-clean";
import { useWorkStatus } from "@/lib/workStatus";
import { groupThreadsByRecency } from "./chatUtils";
import { threadActivity, threadGroups } from "./threadActivity";
import { ThreadRow, type RowActions } from "./ThreadRow";
import { useThreadPages } from "./useThreadPages";

type ViewMode = "status" | "timeline" | "grouped" | "archived";

// 「已结束」和时间线先放这么多，快拉到底时再接着放。
const FIRST = 20;
const STEP = 50;

export function ThreadListRail({
  activeId,
  activeDiffTotals,
  onSelectThread,
  onNewChat,
  onDetachThread,
  onCloseMobile,
  isPage,
}: {
  activeId?: string;
  activeDiffTotals: { added: number; removed: number } | null;
  onSelectThread?: () => void;
  onNewChat: () => void;
  onDetachThread: (threadId: string) => void;
  onCloseMobile?: () => void;
  /** The list is the page, not a column beside one. */
  isPage?: boolean;
}) {
  const Heading = isPage ? "h1" : "span";
  const qc = useQueryClient();
  const [query, setQuery] = useState("");
  const [node, setNode] = useState("");
  const [view, setView] = useState<ViewMode>(() => {
    const pref = localStorage.getItem("alex.threadView");
    return pref === "timeline" || pref === "grouped" ? pref : "status";
  });
  const [folded, setFolded] = useState<Record<string, boolean>>({});
  const [shown, setShown] = useState(FIRST);
  const [naming, setNaming] = useState("");
  const scroller = useRef<HTMLDivElement | null>(null);
  const tail = useRef<HTMLDivElement | null>(null);

  const archived = view === "archived";
  const words = query.trim().toLowerCase();
  const asked = useSettled(words);
  const list = useThreadPages({ node, archived });
  const found = useThreadPages({ q: asked, node, archived }, asked !== "");
  const source = asked ? found : list;
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data ?? [];
  const progress = useWorkStatus().data;

  // 换了条件就从头看起。
  const filter = [node, view, asked].join("\n");
  const [seen, setSeen] = useState(filter);
  if (seen !== filter) {
    setSeen(filter);
    setShown(FIRST);
  }
  useEffect(() => {
    scroller.current?.scrollTo(0, 0);
  }, [filter]);

  const { rows, activities, total } = useMemo(() => {
    const activities = new Map([...list.rows, ...(words ? found.rows : [])].map((th) => [th.ID, threadActivity(th, progress)]));
    if (!words) return { rows: list.rows, activities, total: list.total };
    // 接口只比对标题。它在等什么、卡在哪，只有页面知道，在已经取到的里面找。
    const says = (th: ThreadInfo) => activities.get(th.ID)!.search.includes(words);
    const hits = asked === words ? found.rows : found.rows.filter(says);
    const known = new Set(hits.map((th) => th.ID));
    const others = list.rows.filter((th) => !known.has(th.ID) && says(th));
    const all = [...hits, ...others].sort((a, b) => Date.parse(b.UpdatedAt) - Date.parse(a.UpdatedAt));
    const counted = asked === words ? found.total : undefined;
    return { rows: all, activities, total: counted === undefined ? all.length : counted + others.filter((th) => !th.Title.toLowerCase().includes(words)).length };
  }, [list.rows, list.total, found.rows, found.total, progress, words, asked]);

  const change = useMutation({
    mutationFn: ({ id, ...what }: { id: string; title?: string; archived?: boolean }) => api.changeThread(id, what),
    onSettled: () => Promise.all(["threads", "thread", "progress"].map((key) => qc.invalidateQueries({ queryKey: [key] }))),
  });
  const pending = change.isPending ? change.variables : undefined;

  const latest = useRef({ onSelectThread, onNewChat, onDetachThread, change: change.mutate });
  latest.current = { onSelectThread, onNewChat, onDetachThread, change: change.mutate };
  const on = useMemo<RowActions>(
    () => ({
      select: () => latest.current.onSelectThread?.(),
      newChat: () => latest.current.onNewChat(),
      detach: (id) => latest.current.onDetachThread(id),
      startRename: setNaming,
      rename: (id, title) => {
        setNaming("");
        if (title) latest.current.change({ id, title });
      },
      archive: (id, away) => latest.current.change({ id, archived: away }),
    }),
    [],
  );

  const totalsOf = (th: ThreadInfo) => {
    if (th.ID === activeId && activeDiffTotals) return activeDiffTotals;
    const files = qc.getQueryData<WorktreeDiffResponse>(["worktree-diff", th.latest_session?.session_id])?.files ?? [];
    return files.reduce((sum, f) => ({ added: sum.added + f.added, removed: sum.removed + f.removed }), { added: 0, removed: 0 });
  };
  const row = (th: ThreadInfo) => {
    const activity = activities.get(th.ID)!;
    const mine = pending?.id === th.ID ? pending : undefined;
    return (
      <ThreadRow
        key={th.ID}
        thread={th}
        activity={mine?.title ? { ...activity, title: mine.title } : activity}
        active={th.ID === activeId}
        leaving={mine?.archived !== undefined}
        naming={th.ID === naming}
        {...totalsOf(th)}
        archived={archived}
        on={on}
      />
    );
  };

  const stateOf = (th: ThreadInfo) => activities.get(th.ID)!.state;
  const early = asked ? found.early : list.early;
  // 按时间排的部分：「已结束」一组，或者时间线。
  const inOrder = rows.filter((th) => !early.has(th.ID) && (archived || view === "grouped" || stateOf(th) === "ended" || (view === "timeline" && stateOf(th) === "interrupted")));
  const endedOpen = !folded.ended || !!words;
  const more = (view !== "status" || endedOpen) && (view !== "grouped" && inOrder.length > shown || source.more);
  const grow = () => {
    const want = Math.min(shown, inOrder.length) + STEP;
    setShown(want);
    if (source.more && (want > inOrder.length || view === "grouped")) void source.next();
  };
  const growing = useRef(grow);
  growing.current = grow;
  // 目录要等全部取到才分得对，不等人往下拉。
  useEffect(() => {
    if (!more || source.busy || source.failed) return;
    if (view === "grouped") return growing.current();
    const io = new IntersectionObserver(([end]) => end?.isIntersecting && growing.current(), { root: scroller.current, rootMargin: "600px 0px" });
    if (tail.current) io.observe(tail.current);
    return () => io.disconnect();
  }, [more, source.busy, source.failed, view, shown, inOrder.length]);

  const days = groupThreadsByRecency(inOrder.slice(0, shown));
  const running = view === "timeline" ? rows.filter((th) => ["doing", "owner", "waiting"].includes(stateOf(th))) : [];

  return (
    <div className="flex h-full min-h-0 flex-col bg-[var(--surface-l2)]" data-thread-rail>
      {/* 40px header pixel-aligned with ChatPage top breadcrumb border */}
      <div className="flex h-[40px] shrink-0 items-center justify-between gap-2 border-b border-[var(--border)] px-3">
        <div className="flex min-w-0 items-center gap-1.5">
          <Heading className="m-0 text-[12.5px] font-semibold text-[var(--ink)]">{t`对话`}</Heading>
          {total !== undefined && <Badge size="sm" data-thread-total>{total}</Badge>}
        </div>
        <div className="flex items-center gap-0.5">
          <Tooltip content={t`新建对话`} side="bottom">
            <IconButton label={t`新建对话`} size="sm" onClick={onNewChat} icon={<Plus className="size-3.5" strokeWidth={1.75} />} />
          </Tooltip>
          {onCloseMobile && (
            <IconButton label={t`关闭对话列表`} size="sm" onClick={onCloseMobile} icon={<X className="size-3.5" strokeWidth={1.75} />} />
          )}
        </div>
      </div>

      <div className="shrink-0 px-2.5 pt-2 pb-1.5">
        <div className="flex h-7 items-center gap-1.5 rounded-[6px] border border-[var(--border)] bg-[var(--card)] px-2 transition-colors focus-within:border-[var(--border-strong)]">
          <Search className="size-3 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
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

      <div className="flex shrink-0 items-center gap-1.5 px-2.5 pb-1.5">
        <Pick
          kind="node"
          grow
          value={node}
          options={[["", t`全部设备`], ...nodes.map((n): [string, string] => [n.ID, n.Name || n.ID])]}
          onPick={setNode}
        />
        <Pick
          kind="view"
          value={view}
          options={[["status", t`按状态`], ["timeline", t`时间线`], ["grouped", t`按目录分组`], ["archived", t`已归档`]]}
          onPick={(next) => {
            setView(next);
            if (next !== "archived") localStorage.setItem("alex.threadView", next);
          }}
        />
      </div>

      {change.isError && (
        <div role="alert" className="mx-2.5 mb-1.5 flex shrink-0 items-start gap-1.5 rounded-[6px] bg-[var(--attention-soft)] px-2 py-1.5 text-[11.5px] text-[var(--attention-fg)]">
          <span className="min-w-0 flex-1">{change.error.message}</span>
          <button type="button" aria-label={t`知道了`} onClick={() => change.reset()} className="rounded p-0.5 hover:bg-[var(--fill)]">
            <X className="size-3" strokeWidth={1.75} />
          </button>
        </div>
      )}

      <div ref={scroller} data-thread-scroll className="min-h-0 flex-1 overflow-y-auto px-2 pb-3">
        {rows.length === 0 ? (
          <div className="px-2 py-6 text-[12px] text-[var(--ink-3)]">
            {source.failed ? null : source.busy && !source.total ? <Spinner size={14} /> : words || node ? t`没有匹配的对话` : archived ? t`没有归档的对话` : t`暂无对话记录`}
          </div>
        ) : view === "status" ? (
          <div className="flex flex-col gap-2">
            {threadGroups.map(([key, label, color]) => {
              const items = key === "ended" ? inOrder : rows.filter((th) => stateOf(th) === key);
              if (!items.length) return null;
              const open = !folded[key] || !!words;
              // 没取到的都是了结了的：没了结的第一页就全带来了。
              const count = key === "ended" ? total === undefined ? undefined : total - rows.filter((th) => stateOf(th) !== "ended").length : items.length;
              return (
                <section key={key} data-thread-state={key} aria-label={label}>
                  <GroupHead open={open} count={count} onClick={() => setFolded((prev) => ({ ...prev, [key]: open }))} className="gap-1.5 py-1.5 text-[12px] text-[var(--ink-2)]">
                    <span style={{ background: color }} className="size-1.5 rounded-full" />
                    {label}
                  </GroupHead>
                  {open && (key === "ended" ? items.slice(0, shown) : items).map(row)}
                </section>
              );
            })}
          </div>
        ) : view === "grouped" ? (
          <div className="flex flex-col gap-2.5">
            {!source.more &&
              byDirectory(rows).map(([dir, items]) => (
                <div key={dir} className="flex flex-col gap-[2px]">
                  <GroupHead open={!folded[dir]} count={items.length} onClick={() => setFolded((prev) => ({ ...prev, [dir]: !prev[dir] }))} className="gap-1 py-1 text-[11px] text-[var(--ink-3)] hover:text-[var(--ink-2)]">
                    {dir && <Folder className="size-3 shrink-0 opacity-75" strokeWidth={1.75} />}
                    <span className="truncate font-mono text-[10.5px]" title={dir}>{dir || t`未绑定目录（总台/问答）`}</span>
                  </GroupHead>
                  {!folded[dir] && items.map(row)}
                </div>
              ))}
          </div>
        ) : (
          <div className="flex flex-col gap-3">
            {[...(running.length ? [{ label: t`进行中`, items: running }] : []), ...days].map((g) => (
              <div key={g.label} className="flex flex-col gap-[2px]">
                <div data-thread-time className="flex items-center justify-between px-1.5 py-1 text-[11px] font-medium text-[var(--ink-3)]">
                  <span>{g.label}</span>
                  {/* 最后一段还没取完，数字不对就先不写。 */}
                  {!(more && g === days.at(-1)) && <span className="tabular-nums">{g.items.length}</span>}
                </div>
                {g.items.map(row)}
              </div>
            ))}
          </div>
        )}
        {source.failed ? (
          <div role="alert" className="flex items-center justify-between gap-2 px-2 py-2 text-[12px] text-[var(--danger-fg)]">
            {rows.length ? t`更早的没读到` : t`对话没读到`}
            <Button size="sm" variant="secondary" disabled={source.busy} onClick={() => void (rows.length && source.more ? source.next() : source.retry())}>{t`重试`}</Button>
          </div>
        ) : (
          more && rows.length > 0 && (
            <div ref={tail} data-thread-more className="flex h-9 items-center justify-center">
              <Spinner size={14} />
            </div>
          )
        )}
      </div>
    </div>
  );
}

/** 停下来不打字了才算数，免得每个字都去问一遍。 */
function useSettled(words: string): string {
  const [settled, setSettled] = useState(words);
  useEffect(() => {
    const timer = window.setTimeout(() => setSettled(words), words ? 160 : 0);
    return () => window.clearTimeout(timer);
  }, [words]);
  return words && settled;
}

/** 没绑目录的放最后。 */
function byDirectory(threads: ThreadInfo[]): [string, ThreadInfo[]][] {
  const dirs = new Map<string, ThreadInfo[]>();
  for (const th of threads) {
    const cwd = th.latest_session?.worktree_path?.trim() || th.latest_session?.cwd?.trim() || "";
    const dir = cwd === "." ? "" : cwd;
    dirs.set(dir, [...(dirs.get(dir) ?? []), th]);
  }
  return [...dirs].sort(([a], [b]) => Number(!a) - Number(!b) || a.localeCompare(b));
}

function GroupHead({ open, count, onClick, className, children }: { open: boolean; count?: number; onClick: () => void; className: string; children: ReactNode }) {
  const Arrow = open ? ChevronDown : ChevronRight;
  return (
    <button type="button" aria-expanded={open} onClick={onClick} className={`flex w-full min-w-0 items-center rounded px-1.5 text-left font-medium hover:bg-[var(--fill)] ${className}`}>
      <Arrow className="size-3 shrink-0" strokeWidth={1.75} />
      {children}
      <span className="ml-auto shrink-0 tabular-nums text-[var(--ink-3)]">{count}</span>
    </button>
  );
}

function Pick<V extends string>({ kind, grow, value, options, onPick }: { kind: string; grow?: boolean; value: V; options: [V, string][]; onPick: (value: V) => void }) {
  const [open, setOpen] = useState(false);
  const trigger = useRef<HTMLButtonElement | null>(null);
  return (
    <>
      <button
        ref={trigger}
        type="button"
        onClick={() => setOpen((v) => !v)}
        {...{ [`data-rail-${kind}-filter`]: "" }}
        aria-haspopup="menu"
        aria-expanded={open}
        className={`flex h-[26px] items-center justify-between gap-1 rounded-[6px] border border-[var(--border)] bg-[var(--fill)] px-2 text-[11.5px] text-[var(--ink-2)] transition-colors hover:border-[var(--border-strong)] hover:bg-[var(--fill-strong)] hover:text-[var(--ink)] ${grow ? "min-w-0 flex-1" : "shrink-0"}`}
      >
        <span className="truncate">{options.find(([v]) => v === value)?.[1] ?? value}</span>
        <ChevronDown className="size-3 shrink-0 opacity-65" strokeWidth={1.75} />
      </button>
      <Popover open={open} onClose={() => setOpen(false)} anchor={trigger} side="bottom" align={grow ? "start" : "end"} width={grow ? 180 : 156}>
        <div className="flex max-h-[320px] flex-col gap-0.5 overflow-y-auto p-1.5 text-[12px]" {...{ [`data-rail-${kind}-menu`]: "" }}>
          {options.map(([v, label]) => (
            <button
              key={v}
              type="button"
              onClick={() => {
                onPick(v);
                setOpen(false);
              }}
              className={`flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left ${v === value ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]" : "text-[var(--ink-2)] hover:bg-[var(--fill)]"}`}
            >
              <span className="truncate">{label}</span>
              {v === value && <Check className="size-3.5 shrink-0" strokeWidth={1.75} />}
            </button>
          ))}
        </div>
      </Popover>
    </>
  );
}
