import { useEffect, useMemo, useRef, useState } from "react";
import {
  ArrowUpRight,
  ChevronRight,
  History,
  Inbox as InboxIcon,
  PanelRight,
  PauseCircle,
  Plug,
  Target,
  X,
} from "lucide-react";
import type {
  EventDTO,
  Goal,
  InboxPage,
  LiveWorkItemDTO,
  LiveWorkSummaryDTO,
  MatterDTO,
} from "../../api/client";
import { inboxChannel } from "../ade/SourceBadge";
import { matterStatus } from "../../lib/decisions";
import { closureImpact, activeStates } from "../../lib/workStatus";
import { formatRelativeTime } from "../../lib/format";
import "./livework.css";

export function StatusStrip({
  summary,
  open,
  closed,
}: {
  summary: LiveWorkSummaryDTO | null;
  open: () => void;
  closed: boolean;
}) {
  const topics = summary?.counts.topics ?? 0;
  const working = summary?.counts.working ?? 0;
  const needs = summary?.counts.needs ?? 0;
  return (
    <button
      type="button"
      className={"lw-strip" + (closed ? " lw-show" : "")}
      onClick={open}
    >
      <PanelRight size={15} />
      <span>
        动态 · {topics} 话题 · {working} 执行中 · {needs} 待处理
      </span>
    </button>
  );
}

export function WorkGroups({
  items,
  links,
  onSelectThread,
  onOpenSources,
}: {
  items: LiveWorkItemDTO[];
  links: InboxPage["links"];
  onSelectThread: (threadId: string) => void;
  onOpenSources?: (matterId: string) => void;
}) {
  const [mode, setMode] = useState<"按话题" | "按状态">("按话题");
  const [source, setSource] = useState("");
  const [folded, setFolded] = useState<string[]>([]);

  const linksByMatter = useMemo(() => {
    const map = new Map<string, InboxPage["links"]>();
    for (const l of links) {
      const arr = map.get(l.matter) ?? [];
      arr.push(l);
      map.set(l.matter, arr);
    }
    return map;
  }, [links]);

  const channelOptions = useMemo(() => {
    const set = new Set<string>();
    for (const it of items) {
      const ch = (it.channel || "").trim();
      if (ch && ch !== "frontdesk" && ch !== "engine") set.add(ch);
      for (const l of linksByMatter.get(it.matter_id) ?? []) {
        if (l.channel) set.add(l.channel);
      }
    }
    return [...set];
  }, [items, linksByMatter]);

  const filtered = useMemo(() => {
    if (!source) return items;
    return items.filter((it) => {
      if ((it.channel || "").trim() === source) return true;
      return (linksByMatter.get(it.matter_id) ?? []).some((l) => l.channel === source);
    });
  }, [items, source, linksByMatter]);

  const groups = useMemo(() => {
    const map = new Map<string, LiveWorkItemDTO[]>();
    for (const it of filtered) {
      const key =
        mode === "按话题"
          ? it.topic || "独立对话"
          : it.needs
            ? "等我处理"
            : it.running
              ? "执行中"
              : it.waiting
                ? "等待外部"
                : it.pending_stop
                  ? "正在停止"
                  : "未结束 · 暂无执行";
      const arr = map.get(key) ?? [];
      arr.push(it);
      map.set(key, arr);
    }
    return [...map.entries()];
  }, [filtered, mode]);

  const runningCount = filtered.filter((i) => i.running).length;
  const waitingCount = filtered.filter((i) => i.waiting).length;

  return (
    <div className="lw-groups">
      <div className="lw-between">
        <div className="lw-tags">
          {(["按话题", "按状态"] as const).map((t) => (
            <button
              key={t}
              type="button"
              aria-pressed={mode === t}
              onClick={() => setMode(t)}
            >
              {t}
            </button>
          ))}
        </div>
        {channelOptions.length > 0 && (
          <select
            aria-label="按渠道筛选任务"
            value={source}
            onChange={(e) => setSource(e.target.value)}
          >
            <option value="">全部渠道</option>
            {channelOptions.map((c) => (
              <option key={c} value={c}>
                {inboxChannel(c)}
              </option>
            ))}
          </select>
        )}
      </div>

      <small>
        {source ? "筛选结果 · " : ""}
        {filtered.length} 项任务 · {runningCount} 执行中 · {waitingCount} 等外部
      </small>

      {groups.map(([key, list]) => {
        const isFolded = folded.includes(key);
        return (
          <section key={key}>
            <button
              type="button"
              className="lw-fold"
              aria-expanded={!isFolded}
              onClick={() =>
                setFolded((old) => (old.includes(key) ? old.filter((x) => x !== key) : [...old, key]))
              }
            >
              <ChevronRight size={14} />
              <span>{key}</span>
              <span className="lw-fold-count">{list.length}</span>
            </button>
            {!isFolded &&
              list.map((it) => {
                const mLinks = linksByMatter.get(it.matter_id) ?? [];
                return (
                  <article key={it.matter_id}>
                    <button
                      type="button"
                      className="lw-task"
                      onClick={() => it.thread_id && onSelectThread(it.thread_id)}
                    >
                      <span className="min-w-0 flex-1">
                        <strong>{it.title}</strong>
                        <span
                          className={
                            it.running ? "lw-live" : it.needs ? "lw-warn" : "lw-text"
                          }
                        >
                          {it.status_label}
                          {it.archived_thread ? " · 会话已归档" : ""}
                        </span>
                        <small>
                          {(it.summary || "").slice(0, 72)}
                          {it.updated_at ? ` · ${formatRelativeTime(it.updated_at)}` : ""}
                        </small>
                      </span>
                      <ArrowUpRight size={15} className="shrink-0 text-ink-3" />
                    </button>
                    {onOpenSources && mLinks.length > 0 && (
                      <button
                        type="button"
                        className="lw-source-link"
                        onClick={() => onOpenSources(it.matter_id)}
                      >
                        <InboxIcon size={12} />
                        {[...new Set(mLinks.map((x) => inboxChannel(x.channel)))].join("、")} ·{" "}
                        {mLinks.reduce((acc, x) => acc + x.count, 0)} 条原文
                      </button>
                    )}
                  </article>
                );
              })}
          </section>
        );
      })}
      {!filtered.length && (
        <p className="lw-empty">
          {source ? "该渠道暂时没有未结束任务。" : "当前空间没有未结束任务。"}
        </p>
      )}
    </div>
  );
}

export function LiveWork({
  summary,
  links,
  overlay,
  onClose,
  onSelectThread,
  onOpenGoal,
  onOpenBoard,
  onOpenInbox,
  onOpenSources,
}: {
  summary: LiveWorkSummaryDTO | null;
  links: InboxPage["links"];
  overlay: boolean;
  onClose: () => void;
  onSelectThread: (threadId: string) => void;
  onOpenGoal: (goalId?: string) => void;
  onOpenBoard: () => void;
  onOpenInbox: () => void;
  onOpenSources?: (matterId: string) => void;
}) {
  const g = summary?.current_goal;
  const dec = summary?.recent_decision;
  const counts = summary?.counts ?? { topics: 0, open: 0, working: 0, needs: 0, waiting: 0 };
  const inbox = summary?.inbox ?? { unread: 0, pending: 0 };

  return (
    <aside className={"lw-work" + (overlay ? " lw-overlay" : "")} aria-label="工作动态">
      <div className="lw-between">
        <h2>工作动态</h2>
        <button type="button" className="lw-close" onClick={onClose} title="收起工作动态" aria-label="收起工作动态">
          <X size={16} />
        </button>
      </div>

      {g ? (
        <button type="button" className="lw-feature" onClick={() => onOpenGoal(g.id)}>
          <span className="lw-between">
            <span className="lw-row">
              <Target size={15} />
              当前目标
            </span>
            <span className="lw-row">
              {g.total_criteria > 0 && (
                <span className="lw-verified">
                  已验证 {g.verified_count}/{g.total_criteria}
                </span>
              )}
              <ChevronRight size={15} />
            </span>
          </span>
          <strong>{g.name}</strong>
          <span>
            {g.status === "done"
              ? "已完成"
              : g.status === "paused"
                ? "已暂停"
                : `第 ${g.phase} 阶段`}
            {g.next ? ` · ${g.next}` : ""}
          </span>
          <small>
            {g.blocker
              ? `卡点 · ${g.blocker}`
              : g.evidence
                ? `证据 · ${g.evidence}`
                : g.standard
                  ? `待核实 · ${g.standard.split("\n")[0]}`
                  : "点击查看目标与验收标准"}
          </small>
        </button>
      ) : (
        <button type="button" className="lw-feature lw-feature-empty" onClick={() => onOpenGoal()}>
          <span className="lw-between">
            <span className="lw-row">
              <Target size={15} />
              当前目标
            </span>
            <ChevronRight size={15} />
          </span>
          <small>尚未设定当前空间目标，点击前往目标页创建或导入。</small>
        </button>
      )}

      <div className="lw-between lw-section-hd">
        <h3>
          {counts.topics} 个话题 · {counts.open} 项未结束
        </h3>
        <button type="button" className="lw-link" onClick={onOpenBoard}>
          查看任务 <ArrowUpRight size={14} />
        </button>
      </div>

      <WorkGroups
        items={summary?.items ?? []}
        links={links}
        onSelectThread={onSelectThread}
        onOpenSources={onOpenSources}
      />

      <button type="button" className="lw-inbox-btn" title="外部与异常收件箱" onClick={onOpenInbox}>
        <InboxIcon size={15} />
        <span>收件箱</span>
        {Math.max(inbox.pending, inbox.unread) > 0 ? (
          <span className="lw-warn">待处理 {Math.max(inbox.pending, inbox.unread)}</span>
        ) : (
          <span className="lw-muted">已清空</span>
        )}
        <ChevronRight size={15} className="ml-auto" />
      </button>

      {dec && (
        <>
          <div className="lw-between lw-section-hd">
            <h3>最近决定</h3>
            <History size={14} className="text-ink-3" />
          </div>
          <button
            type="button"
            className="lw-decision"
            onClick={() => {
              if (dec.goal_id) onOpenGoal(dec.goal_id);
              else if (dec.thread_id) onSelectThread(dec.thread_id);
              else onOpenBoard();
            }}
          >
            <span>{dec.title}</span>
            {dec.detail && <small>{dec.detail}</small>}
          </button>
        </>
      )}
    </aside>
  );
}

export function UsedCapabilities({
  events,
  onOpenIntegrations,
}: {
  events: EventDTO[];
  onOpenIntegrations?: () => void;
}) {
  const receipts = useMemo(() => {
    const seen = new Map<string, { name: string; count: number; latestAt: string }>();
    for (const ev of events) {
      if (ev.kind !== "run.tool_call" && ev.kind !== "mcp.tool_called") continue;
      const raw = (ev.summary || "").trim();
      if (!raw || raw === "工具调用") continue;
      const toolName = raw.split(/[\s:[\]()]/)[0] || raw.slice(0, 32);
      const prev = seen.get(toolName);
      seen.set(toolName, {
        name: toolName,
        count: (prev?.count ?? 0) + 1,
        latestAt: ev.occurred_at || prev?.latestAt || "",
      });
    }
    return [...seen.values()].slice(0, 12);
  }, [events]);

  return (
    <details className="lw-used-caps">
      <summary>
        <Plug size={13} />
        <span>本会话使用的能力 · {receipts.length ? `${receipts.length} 项调用回执` : "暂无回执"}</span>
      </summary>
      {receipts.length > 0 ? (
        <div className="lw-used-list">
          {receipts.map((r) => (
            <button
              key={r.name}
              type="button"
              onClick={() => onOpenIntegrations?.()}
              className="lw-used-item"
            >
              <span className="truncate font-mono text-[11.5px] text-ink">{r.name}</span>
              <small>
                {r.count} 次{r.latestAt ? ` · ${formatRelativeTime(r.latestAt)}` : ""}
              </small>
              {onOpenIntegrations && <ArrowUpRight size={13} className="shrink-0 text-ink-3" />}
            </button>
          ))}
        </div>
      ) : (
        <small className="block pt-1 text-[11.5px] text-ink-3">
          没有记录到独立能力回执，不能据此认定本次未使用任何工具。
        </small>
      )}
    </details>
  );
}

export function RelatedTask({
  matter,
  goals = [],
  events = [],
  links = [],
  onOpenBoard,
  onOpenGoal,
  onOpenSources,
  onOpenIntegrations,
}: {
  matter: MatterDTO;
  goals?: Goal[];
  events?: EventDTO[];
  links?: InboxPage["links"];
  onOpenBoard: () => void;
  onOpenGoal?: (goalId: string) => void;
  onOpenSources?: (matterId: string) => void;
  onOpenIntegrations?: () => void;
}) {
  const linkedGoals = useMemo(
    () => goals.filter((g) => g.matter === matter.id || g.thread === matter.thread_id),
    [goals, matter.id, matter.thread_id],
  );
  const mLinks = useMemo(
    () => links.filter((l) => l.matter === matter.id),
    [links, matter.id],
  );

  return (
    <div className="lw-related">
      <div className="lw-between">
        <strong className="truncate">
          {matter.title} · {matterStatus(matter)}
        </strong>
        <button type="button" className="lw-link shrink-0" onClick={onOpenBoard}>
          返回任务
        </button>
      </div>
      {(matter.latest_summary || matter.context_pack?.intent) && (
        <p>{matter.latest_summary || matter.context_pack?.intent}</p>
      )}
      {linkedGoals.length > 0 && (
        <div className="lw-row">
          <span className="text-[12px] text-ink-2">关联目标：</span>
          {linkedGoals.map((g) => (
            <button
              key={g.id}
              type="button"
              className="lw-link"
              onClick={() => onOpenGoal?.(g.id)}
            >
              {g.name}
            </button>
          ))}
        </div>
      )}
      {onOpenSources && mLinks.length > 0 && (
        <button type="button" className="lw-source-link" onClick={() => onOpenSources(matter.id)}>
          <InboxIcon size={12} />
          {[...new Set(mLinks.map((x) => inboxChannel(x.channel)))].join("、")} ·{" "}
          {mLinks.reduce((acc, x) => acc + x.count, 0)} 条原文
        </button>
      )}
      <UsedCapabilities events={events} onOpenIntegrations={onOpenIntegrations} />
    </div>
  );
}

export function ClosingDialog({
  matter,
  actionLabel,
  busy = false,
  onConfirm,
  onCancel,
}: {
  matter: MatterDTO;
  actionLabel: string;
  busy?: boolean;
  onConfirm: () => void;
  onCancel: () => void;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const dlg = ref.current;
    if (dlg && !dlg.open) dlg.showModal();
  }, []);
  const inflight = activeStates(matter).length > 0;
  return (
    <dialog
      ref={ref}
      className="lw-modal"
      onCancel={(e) => {
        if (busy) e.preventDefault();
        else onCancel();
      }}
    >
      <h2>
        <PauseCircle size={17} className="inline shrink-0 text-orange" /> 确认移至「{actionLabel}」？
      </h2>
      <p>
        「{matter.title}」{closureImpact(matter)}
      </p>
      <div className="lw-row lw-modal-actions">
        <button type="button" className="lw-sub" disabled={busy} onClick={onCancel}>
          返回，不做更改
        </button>
        <button type="button" className="lw-cta" disabled={busy} onClick={onConfirm}>
          {busy ? "提交中…" : inflight ? "确认并请求停止" : `确认移至${actionLabel}`}
        </button>
      </div>
    </dialog>
  );
}
