import { useMemo, useState } from "react";
import { MessageSquarePlus, MessagesSquare, Search, X } from "lucide-react";
import { api, type MatterDTO, type NodeDTO, type ThreadDTO } from "../api/client";
import { formatRelativeTime } from "../lib/format";
import { SlidingTabs } from "../components/ade/SlidingTabs";
import {
  SourceGlyph,
  getSourceVisual,
  normalizeSourceChannel,
  useChannelMetaVersion,
} from "../components/ade/SourceBadge";
import { Button } from "../components/beautifui/Button";
import ThreadView from "./ThreadView";

interface TopicsViewProps {
  threads: ThreadDTO[];
  nodes: NodeDTO[];
  refreshToken: number;
  selectedThreadId: string | null;
  onSelectThread: (threadId: string) => void;
  onPromotedMatter: (matter: MatterDTO, thread: ThreadDTO) => void;
  onRefresh: () => Promise<void>;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

type TopicFilter = "open" | "archived";

export default function TopicsView({
  threads,
  nodes,
  refreshToken,
  selectedThreadId,
  onSelectThread,
  onPromotedMatter,
  onRefresh,
  onNotify,
}: TopicsViewProps) {
  useChannelMetaVersion();

  const [filter, setFilter] = useState<TopicFilter>("open");
  const [searchOpen, setSearchOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [expanded, setExpanded] = useState(false);
  const [mobileDetailOpen, setMobileDetailOpen] = useState(false);
  const [creating, setCreating] = useState(false);

  const topicThreads = useMemo(
    () => threads.filter((t) => t.kind === "topic"),
    [threads],
  );

  const counts = useMemo(
    () => ({
      open: topicThreads.filter((t) => t.state === "open").length,
      archived: topicThreads.filter((t) => t.state === "archived").length,
    }),
    [topicThreads],
  );

  const visibleThreads = useMemo(() => {
    const q = query.trim().toLowerCase();
    return topicThreads.filter((t) => {
      if (t.state !== filter) return false;
      if (!q) return true;
      const vis = getSourceVisual(t.source_channel);
      const hay = `${t.title} ${vis.label} ${t.source_channel} ${t.last_turn_preview ?? ""}`.toLowerCase();
      return hay.includes(q);
    });
  }, [topicThreads, filter, query]);

  const channelThreads = useMemo(
    () => visibleThreads.filter((t) => normalizeSourceChannel(t.source_channel) !== "web"),
    [visibleThreads],
  );
  const webThreads = useMemo(
    () => visibleThreads.filter((t) => normalizeSourceChannel(t.source_channel) === "web"),
    [visibleThreads],
  );

  const effectiveSelectedId = useMemo(() => {
    if (selectedThreadId && topicThreads.some((t) => t.id === selectedThreadId)) {
      return selectedThreadId;
    }
    return visibleThreads[0]?.id ?? null;
  }, [selectedThreadId, topicThreads, visibleThreads]);

  const handleCreateTopic = async () => {
    if (creating) return;
    setCreating(true);
    try {
      const created = await api.createThread({ source_channel: "web" });
      setFilter("open");
      await onRefresh();
      onSelectThread(created.id);
      setMobileDetailOpen(true);
    } catch (err) {
      onNotify("error", err instanceof Error ? err.message : "创建话题失败");
    } finally {
      setCreating(false);
    }
  };

  const renderGroup = (label: string, items: ThreadDTO[]) => {
    if (items.length === 0) return null;
    return (
      <div className="space-y-0.5">
        <div className="flex items-center justify-between px-2.5 pt-2.5 pb-1 text-[10.5px] font-semibold tracking-wider text-ink-3">
          <span>{label}</span>
          <span className="font-mono">{items.length}</span>
        </div>
        {items.map((t) => {
          const vis = getSourceVisual(t.source_channel);
          const isChannel = normalizeSourceChannel(t.source_channel) !== "web";
          const title = t.title.trim() || (isChannel ? vis.label : "未命名话题");
          const active = t.id === effectiveSelectedId;
          return (
            <button
              key={t.id}
              type="button"
              onClick={() => {
                onSelectThread(t.id);
                setMobileDetailOpen(true);
              }}
              className={`flex w-full flex-col gap-1 rounded-[8px] border px-2.5 py-2 text-left transition-colors ${
                active
                  ? "border-line bg-surface shadow-2xs"
                  : "border-transparent hover:bg-hover/70"
              }`}
            >
              <div className="flex items-center justify-between gap-2 text-[11px] text-ink-3">
                <span className="inline-flex min-w-0 items-center gap-1.5">
                  <SourceGlyph channel={t.source_channel} className="size-3 shrink-0" />
                  <span className="truncate">{vis.label}</span>
                  {t.has_active_run && (
                    <span className="size-1.5 shrink-0 animate-pulse rounded-full bg-accent" />
                  )}
                </span>
                <span className="shrink-0 font-mono text-[10.5px] tabular-nums">
                  {formatRelativeTime(t.last_turn_at || t.updated_at)}
                </span>
              </div>
              <div className="truncate text-[12.5px] font-semibold text-ink">{title}</div>
              {t.last_turn_preview && (
                <div className="truncate text-[11.5px] text-ink-3">{t.last_turn_preview}</div>
              )}
            </button>
          );
        })}
      </div>
    );
  };

  return (
    <div className="flex h-full min-h-0 overflow-hidden bg-surface dark:bg-canvas">
      {!expanded && (
        <section
          aria-label="话题与渠道会话"
          className={`flex h-full min-h-0 w-full shrink-0 flex-col border-r border-line bg-inset/50 dark:bg-page/35 lg:w-[324px] xl:w-[348px] ${
            mobileDetailOpen ? "hidden lg:flex" : "flex"
          }`}
        >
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
                  placeholder="搜索渠道或话题…"
                  className="w-full bg-transparent text-[12.5px] text-ink placeholder:text-ink-3 focus:outline-none"
                />
                <button
                  type="button"
                  aria-label="关闭搜索"
                  onClick={() => {
                    setQuery("");
                    setSearchOpen(false);
                  }}
                  className="inline-flex size-7 items-center justify-center rounded-[7px] text-ink-3 hover:bg-hover hover:text-ink"
                >
                  <X className="size-3.5" />
                </button>
              </div>
            ) : (
              <>
                <SlidingTabs
                  ariaLabel="话题状态筛选"
                  variant="pill"
                  value={filter}
                  onChange={setFilter}
                  items={[
                    {
                      id: "open",
                      label: "进行中",
                      badge: counts.open > 0 ? <span className="font-mono text-[10.5px]">{counts.open}</span> : undefined,
                    },
                    {
                      id: "archived",
                      label: "已归档",
                      badge:
                        counts.archived > 0 ? (
                          <span className="font-mono text-[10.5px]">{counts.archived}</span>
                        ) : undefined,
                    },
                  ]}
                />
                <div className="flex items-center gap-0.5">
                  <button
                    type="button"
                    aria-label="搜索话题"
                    onClick={() => setSearchOpen(true)}
                    className="ade-press inline-flex size-7 items-center justify-center rounded-[7px] text-ink-3 hover:bg-hover hover:text-ink"
                  >
                    <Search className="size-3.5" />
                  </button>
                  <button
                    type="button"
                    aria-label="新建独立话题"
                    title="新建独立话题"
                    disabled={creating}
                    onClick={() => void handleCreateTopic()}
                    className="ade-press inline-flex size-7 items-center justify-center rounded-[7px] text-ink-2 hover:bg-hover hover:text-ink disabled:opacity-50"
                  >
                    <MessageSquarePlus className="size-3.5" />
                  </button>
                </div>
              </>
            )}
          </div>

          <div className="min-h-0 flex-1 overflow-y-auto px-2 pb-3">
            {visibleThreads.length === 0 ? (
              <div className="flex flex-col items-center justify-center gap-2.5 px-4 py-12 text-center">
                <MessagesSquare className="size-5 text-ink-3/70" />
                <p className="text-[12.5px] leading-relaxed text-ink-3">
                  {filter === "archived"
                    ? "暂无已归档话题。"
                    : "暂无独立话题或渠道私聊。各飞书 Bot 收到私聊后会按「一号一会话」自动出现在这里。"}
                </p>
                {filter === "open" && (
                  <Button variant="secondary" size="xs" disabled={creating} onClick={() => void handleCreateTopic()}>
                    <MessageSquarePlus className="size-3.5" />
                    新建话题
                  </Button>
                )}
              </div>
            ) : (
              <>
                {renderGroup("渠道常驻会话（一号一会话）", channelThreads)}
                {renderGroup("独立话题", webThreads)}
              </>
            )}
          </div>
        </section>
      )}

      <div className={`min-w-0 flex-1 ${mobileDetailOpen ? "flex" : "hidden lg:flex"} flex-col`}>
        {effectiveSelectedId ? (
          <ThreadView
            mode="thread"
            threadId={effectiveSelectedId}
            nodes={nodes}
            refreshToken={refreshToken}
            embedded
            expanded={expanded}
            backLabel="返回话题列表"
            onToggleExpand={() => setExpanded((v) => !v)}
            onBack={() => setMobileDetailOpen(false)}
            onOpenThread={(tid) => onSelectThread(tid)}
            onPromotedMatter={onPromotedMatter}
            onGlobalRefresh={onRefresh}
            onNotify={onNotify}
          />
        ) : (
          <div className="flex h-full flex-col items-center justify-center gap-3 p-6 text-center text-ink-3">
            <MessagesSquare className="size-6 opacity-60" />
            <p className="text-[13px]">选择左侧对话，或新建一条独立话题。</p>
            <Button variant="secondary" size="sm" disabled={creating} onClick={() => void handleCreateTopic()}>
              <MessageSquarePlus className="size-3.5" />
              新建话题
            </Button>
          </div>
        )}
      </div>
    </div>
  );
}
