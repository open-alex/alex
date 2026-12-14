import { streamStatus, matterStatus } from "../../lib/decisions";
import { systemMatter } from "../../lib/workStatus";
import { inboxChannel } from "../ade/SourceBadge";
import { useEffect, useMemo, useRef, useState } from "react";
import { api, type FrontDeskStreamItemDTO, type MatterDTO } from "../../api/client";
import { isImeComposing } from "../../lib/keyboard";

interface CmdKSwitcherProps {
  onDoc: (path: string) => void;
  space: string;
  open: boolean;
  streams: FrontDeskStreamItemDTO[];
  matters?: MatterDTO[];
  onClose: () => void;
  onSelectFrontDesk: () => void;
  onSelectStream: (streamId: string) => void;
  onOpenGoal?: (goalId: string) => void;
  onOpenMatter?: (matterId: string) => void;
  onOpenInbox?: () => void;
  onSelectSection: (
    section:
      | "goals"
      | "graph"
      | "integrations"
      | "topics"
      | "events"
      | "timers"
      | "activity"
      | "spaces"
      | "board"
      | "nodes"
      | "brain"
      | "usage"
      | "settings",
  ) => void;
}

interface CmdKEntry {
  key: string;
  title: string;
  subtitle: string;
  onPick: () => void;
}

export function CmdKSwitcher({
  onDoc,
  space,
  open,
  streams,
  matters = [],
  onClose,
  onSelectFrontDesk,
  onSelectStream,
  onOpenGoal,
  onOpenMatter,
  onOpenInbox,
  onSelectSection,
}: CmdKSwitcherProps) {
  const [query, setQuery] = useState("");
  const [activeIdx, setActiveIdx] = useState(0);
  const inputRef = useRef<HTMLInputElement | null>(null);

  useEffect(() => {
    if (open) {
      setQuery("");
      setActiveIdx(0);
      window.setTimeout(() => inputRef.current?.focus(), 15);
    }
  }, [open]);

  const [matches, setMatches] = useState<{ key: string; rows: CmdKEntry[] }>();
  useEffect(() => {
    if (!open || !query.trim() || !space) return;
    const controller = new AbortController();
    const signal = controller.signal;
    const timer = setTimeout(async () => {
      const q = query.trim();
      const ql = q.toLowerCase();
      const [threads, goalsRes, inboxRes, events, docs, timers] = await Promise.allSettled([
        api.threadCatalog(space, q, "", "", signal),
        api.goals(space),
        api.inbox(space, { filter: "" }, signal),
        api.searchEvents(q, space),
        api.listBrainDocs(q, space),
        api.listScheduledTimers(),
      ]);
      if (signal.aborted) return;
      const rows: CmdKEntry[] = [];
      if (goalsRes.status === "fulfilled") {
        for (const g of goalsRes.value
          .filter((x) =>
            [x.name, x.standard, x.next, x.blocker, x.owner, x.decision]
              .filter(Boolean)
              .join(" ")
              .toLowerCase()
              .includes(ql),
          )
          .slice(0, 6)) {
          rows.push({
            key: "g-" + g.id,
            title: g.name,
            subtitle: `目标 · 第 ${g.phase} 阶段${g.status === "done" ? " · 已完成" : g.blocker ? " · 受阻" : ""}`,
            onPick: () => (onOpenGoal ? onOpenGoal(g.id) : onSelectSection("goals")),
          });
        }
      }
      if (inboxRes.status === "fulfilled") {
        for (const msg of (inboxRes.value.messages || [])
          .filter((m) =>
            [m.subject, m.preview, m.sender, inboxChannel(m.channel)]
              .filter(Boolean)
              .join(" ")
              .toLowerCase()
              .includes(ql),
          )
          .slice(0, 5)) {
          rows.push({
            key: "i-" + msg.id,
            title: msg.subject || "收件箱消息",
            subtitle: `收件箱 · ${inboxChannel(msg.channel)} · ${msg.sender || "外部来源"}`,
            onPick: () => (msg.thread ? onSelectStream(msg.thread) : onOpenInbox?.()),
          });
        }
      }
      if (threads.status === "fulfilled")
        for (const t of threads.value.slice(0, 8))
          rows.push({
            key: "t-" + t.id,
            title: t.title || "总台",
            subtitle: (t.topic || "会话") + " · 标题或正文",
            onPick: () => onSelectStream(t.id),
          });
      if (events.status === "fulfilled")
        for (const e of events.value.filter((e) => e.space_id === space).slice(0, 4))
          rows.push({
            key: "e-" + e.id,
            title: e.summary || e.kind,
            subtitle: "事件 · " + e.kind,
            onPick: () => (e.thread_id ? onSelectStream(e.thread_id) : onSelectSection("events")),
          });
      if (docs.status === "fulfilled")
        for (const d of docs.value.filter((d) => d.space_id === space).slice(0, 5))
          rows.push({
            key: "d-" + d.path,
            title: d.title,
            subtitle: "知识 · " + d.path,
            onPick: () => onDoc(d.path),
          });
      if (timers.status === "fulfilled")
        for (const t of timers.value
          .filter(
            (t) =>
              streams.some((s) => s.id === t.thread_id) && t.prompt.toLowerCase().includes(ql),
          )
          .slice(0, 4))
          rows.push({
            key: "r-" + t.id,
            title: t.prompt,
            subtitle: "定时任务 · " + new Date(t.fire_at).toLocaleString(),
            onPick: () => onSelectStream(t.thread_id),
          });
      setMatches({ key: space + "|" + query, rows });
    }, 260);
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [open, query, space, streams, onDoc, onOpenGoal, onOpenInbox, onSelectSection, onSelectStream]);

  const entries = useMemo<CmdKEntry[]>(() => {
    const q = query.trim().toLowerCase();
    const spaceMatters = matters.filter((m) => (!space || !m.space_id || m.space_id === space) && !systemMatter(m));
    const matterEntries: CmdKEntry[] = q
      ? spaceMatters
          .filter((m) =>
            [m.title, m.latest_summary, m.context_pack?.intent]
              .filter(Boolean)
              .join(" ")
              .toLowerCase()
              .includes(q),
          )
          .slice(0, 8)
          .map((m) => ({
            key: "m-" + m.id,
            title: m.title,
            subtitle: `事项 · ${matterStatus(m)}`,
            onPick: () =>
              onOpenMatter
                ? onOpenMatter(m.id)
                : m.thread_id
                  ? onSelectStream(m.thread_id)
                  : onSelectSection("board"),
          }))
      : [];

    const list: CmdKEntry[] = [
      {
        key: "frontdesk",
        title: "✦ 总台",
        subtitle: "永不阻塞 · 自动分诊与全局回执",
        onPick: onSelectFrontDesk,
      },
      ...(onOpenInbox
        ? [
            {
              key: "nav-inbox",
              title: "渠道收件箱",
              subtitle: "查看未读、待归类外部消息与任务来源",
              onPick: onOpenInbox,
            },
          ]
        : []),
      ...streams.map((s) => ({
        key: s.id,
        title: s.title,
        subtitle: [streamStatus(s), s.status_line].filter(Boolean).join(" · "),
        onPick: () => onSelectStream(s.id),
      })),
      {
        key: "nav-topics",
        title: "话题",
        subtitle: "浏览多段会话与共享结论",
        onPick: () => onSelectSection("topics"),
      },
      {
        key: "nav-goals",
        title: "目标",
        subtitle: "愿景、阶段、指标和复盘",
        onPick: () => onSelectSection("goals"),
      },
      {
        key: "nav-knowledge",
        title: "记忆 · 知识图谱",
        subtitle: "话题、会话与任务关系",
        onPick: () => onSelectSection("graph"),
      },
      {
        key: "nav-integrations",
        title: "能力接入",
        subtitle: "技能、模型、MCP 和 A2A",
        onPick: () => onSelectSection("integrations"),
      },
      {
        key: "nav-events",
        title: "事件流",
        subtitle: "搜索来源、类型和事件",
        onPick: () => onSelectSection("events"),
      },
      {
        key: "nav-timers",
        title: "定时任务",
        subtitle: "安排单次或周期唤醒",
        onPick: () => onSelectSection("timers"),
      },
      {
        key: "nav-activity",
        title: "运行与诊断",
        subtitle: "执行详情与因果时间线",
        onPick: () => onSelectSection("activity"),
      },
      {
        key: "nav-spaces",
        title: "Spaces · 空间管理",
        subtitle: "切换、关注/静音/隐藏空间与配置节点绑定策略",
        onPick: () => onSelectSection("spaces"),
      },
      {
        key: "nav-board",
        title: "任务 · 事项列表与看板",
        subtitle: "按状态俯瞰全部话题与事项",
        onPick: () => onSelectSection("board"),
      },
      {
        key: "nav-nodes",
        title: "Hub 与节点",
        subtitle: "查看 Hub 基础信息、执行主机与 Harness 运行态",
        onPick: () => onSelectSection("nodes"),
      },
      {
        key: "nav-brain",
        title: "知识库与密钥",
        subtitle: "Brain Markdown 知识库、图谱与加密密钥",
        onPick: () => onSelectSection("brain"),
      },
      {
        key: "nav-usage",
        title: "统计 · 用量与订阅额度",
        subtitle: "缓存命中率、订阅配额窗口与 Token 费用趋势",
        onPick: () => onSelectSection("usage"),
      },
      {
        key: "nav-settings",
        title: "Settings · 设置",
        subtitle: "总台分诊、Agents、渠道与 Token",
        onPick: () => onSelectSection("settings"),
      },
    ];
    if (!q) return list;
    const local = list.filter(
      (it) => it.title.toLowerCase().includes(q) || it.subtitle.toLowerCase().includes(q),
    );
    const remote = matches?.key === space + "|" + query ? matches.rows : [];
    const merged = [...matterEntries, ...local];
    for (const r of remote) {
      if (merged.some((l) => l.key === r.key || "t-" + l.key === r.key)) continue;
      merged.push(r);
    }
    return merged;
  }, [matches, space, query, streams, matters, onSelectFrontDesk, onSelectStream, onOpenMatter, onOpenInbox, onSelectSection]);

  useEffect(() => {
    setActiveIdx(0);
  }, [query]);

  if (!open) return null;

  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center bg-black/45 px-4 pt-[14vh]"
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="w-full max-w-[480px] overflow-hidden rounded-[13px] border border-line-strong bg-surface shadow-overlay">
        <input
          ref={inputRef}
          type="text"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={(e) => {
            if (isImeComposing(e)) return;
            if (e.key === "Escape") {
              e.preventDefault();
              onClose();
            } else if (e.key === "ArrowDown") {
              e.preventDefault();
              setActiveIdx((i) => (entries.length ? (i + 1) % entries.length : 0));
            } else if (e.key === "ArrowUp") {
              e.preventDefault();
              setActiveIdx((i) => (entries.length ? (i - 1 + entries.length) % entries.length : 0));
            } else if (e.key === "Enter" && entries[activeIdx]) {
              e.preventDefault();
              entries[activeIdx].onPick();
              onClose();
            }
          }}
          placeholder="搜索目标、事项、会话、收件箱、知识或事件…"
          className="w-full border-b border-line bg-transparent px-4 py-3 text-[14px] text-ink outline-none placeholder:text-ink-3"
        />
        <div className="max-h-[340px] overflow-y-auto p-1.5">
          {entries.length === 0 ? (
            <div className="py-6 text-center text-[12.5px] text-ink-3">无匹配结果</div>
          ) : (
            entries.map((it, idx) => (
              <button
                key={it.key}
                type="button"
                onMouseEnter={() => setActiveIdx(idx)}
                onClick={() => {
                  it.onPick();
                  onClose();
                }}
                className={`flex w-full items-center justify-between gap-3 rounded-[8px] px-3 py-2 text-left text-[13px] transition-colors ${
                  idx === activeIdx ? "bg-hover text-ink" : "text-ink-2 hover:bg-hover/60"
                }`}
              >
                <span className="truncate font-medium text-ink">{it.title}</span>
                <span className="max-w-[210px] truncate text-[11.5px] text-ink-3">{it.subtitle}</span>
              </button>
            ))
          )}
        </div>
      </div>
    </div>
  );
}
