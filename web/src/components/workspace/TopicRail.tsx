import { type ReactNode, useState, useSyncExternalStore } from "react";
import { ChevronDown, ChevronRight, Pin, ArrowUpRight, ArrowDownWideNarrow } from "lucide-react";
import type { FrontDeskStreamItemDTO as Stream, ThreadDTO, MatterDTO } from "../../api/client";
import { groupByTopic, compactTime, type Order } from "../../lib/topics";
import { activeStates, needsDecision, running as isRunning } from "../../lib/workStatus";
import "./navigation.css";

export function useSessionOrder(space: string) {
  const key = "alex.recent." + space;
  const order: Order = useSyncExternalStore(
    (fn) => {
      window.addEventListener("alex-order", fn);
      return () => window.removeEventListener("alex-order", fn);
    },
    () => {
      try {
        return localStorage.getItem(key) === "created_at" ? ("created_at" as const) : ("updated_at" as const);
      } catch {
        return "updated_at" as const;
      }
    },
    () => "updated_at" as const,
  );
  return [
    order,
    (v: Order) => {
      try {
        localStorage.setItem(key, v);
      } catch {
        return;
      }
      window.dispatchEvent(new Event("alex-order"));
    },
  ] as const;
}
export function TimeLabel({
  thread,
}: {
  thread: Pick<ThreadDTO, "created_at" | "updated_at" | "last_turn_at">;
}) {
  const t = thread.last_turn_at;
  const fmt = (date?: string | null) =>
    date ? new Date(date).toLocaleString("zh-CN", { hour12: false }) : "暂无";
  return (
    <time
      dateTime={t || undefined}
      className="m-time"
      title={`创建时间 ${fmt(thread.created_at)}\n更新时间 ${fmt(thread.updated_at)}\n最近会话 ${fmt(t)}`}
    >
      {t ? compactTime(t) : "暂无"}
    </time>
  );
}
type Tree = { stream: Stream; children: Tree[] };
export function TopicRail({
  space,
  threads,
  matters,
  roots,
  pins,
  render,
  current,
  togglePin,
  allTopics,
}: {
  space: string;
  threads: ThreadDTO[];
  matters: MatterDTO[];
  roots: Tree[];
  pins: string[];
  render: (tree: Tree) => ReactNode;
  current: string;
  togglePin: (s: string) => void;
  allTopics: () => void;
}) {
  const [order, setOrder] = useSessionOrder(space);
  const [folded, fold] = useState<string[]>([]);
  const [more, expand] = useState<string[]>([]);
  const [showAll, all] = useState(false);
  const tree = new Map(roots.map((t) => [t.stream.id, t]));
  const byID = new Map(threads.filter((t) => t.space_id === space).map((t) => [t.id, t]));
  const visible = roots.map(
    ({ stream: s }) =>
      byID.get(s.id) ?? {
        id: s.id,
        title: s.title,
        kind: s.kind,
        space_id: s.space_id,
        source_channel: "",
        state: s.state,
        created_at: "",
        updated_at: s.updated_at,
        last_turn_at: s.last_turn_at,
        topic: "",
      },
  );
  const hidden = new Set(
    matters.filter((m) => m.source_channel?.startsWith("system:")).map((m) => m.thread_id || ""),
  );
  const keep = new Set(
    matters.filter((m) => needsDecision(m) || activeStates(m).length > 0).map((m) => m.thread_id || ""),
  );
  for (const { stream: s } of roots) if (s.group === "needs_you" || activeStates(s).length) keep.add(s.id);
  keep.add(current);
  const { groups, archived } = groupByTopic(visible, space, order, pins, hidden, keep);
  const toggle = (list: string[], name: string) =>
    list.includes(name) ? list.filter((s) => s !== name) : [...list, name];
  const entries = showAll ? groups : groups.filter((g, j) => j < 6 || g.rows.some((t) => t.id === current));
  return (
    <div className="min-h-0 flex-1 overflow-y-auto px-2 pt-2 pb-3 m-recent">
      <div className="m-line">
        <button className="m-all" onClick={allTopics} title="查看全部话题与会话">
          最近会话 <ArrowUpRight size={13} />
        </button>
        <label className="m-order">
          <ArrowDownWideNarrow size={13} />
          <select
            aria-label="会话排序"
            value={order}
            onChange={(e) => {
              const v = e.target.value as Order;
              setOrder(v);
            }}
          >
            <option value="updated_at">更新时间</option>
            <option value="created_at">创建时间</option>
          </select>
        </label>
      </div>
      {entries.map((g) => {
        const open = !folded.includes(g.name),
          isCurrent = g.rows.some((t) => t.id === current);
        const subset = g.rows.filter((t, j) => more.includes(g.name) || j < 3 || t.id === current);
        const running = g.rows.filter((t) => isRunning(tree.get(t.id)!.stream)).length;
        return (
          <section key={g.name} className="m-topic">
            <div className="m-line">
              <button
                aria-expanded={open}
                className="m-topic-head"
                data-current={isCurrent}
                onClick={() => fold(toggle(folded, g.name))}
              >
                {open ? <ChevronDown /> : <ChevronRight />}
                <b>{g.name || "独立对话"}</b>
                <small>{g.rows.length}</small>
                {!!running && !open && <span className="m-running">{running} 执行中</span>}
              </button>
              {g.name && (
                <button
                  className="m-pin"
                  title={g.pinned ? "取消置顶" : "置顶话题"}
                  aria-pressed={g.pinned}
                  onClick={() => togglePin(g.name)}
                >
                  <Pin />
                </button>
              )}
            </div>
            {open && (
              <div className="m-branch">
                {subset.map((t) => render(tree.get(t.id)!))}
                {(subset.length < g.rows.length || more.includes(g.name)) && (
                  <button className="m-more" onClick={() => expand(toggle(more, g.name))}>
                    {more.includes(g.name) ? "收起" : "显示更多 " + (g.rows.length - subset.length)}
                  </button>
                )}
              </div>
            )}
          </section>
        );
      })}
      {groups.length > 6 && (
        <button className="m-more" onClick={() => all(!showAll)}>
          {showAll ? "收起话题" : "全部 " + groups.length + " 个分组"}
        </button>
      )}
      {archived.length > 0 && (
        <details>
          <summary>已归档 · {archived.length}</summary>
          {archived.map((t) => render(tree.get(t.id)!))}
        </details>
      )}
    </div>
  );
}
