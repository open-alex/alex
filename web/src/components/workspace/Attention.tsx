import type { ThreadDTO, InboxPage } from "../../api/client";
import { inboxChannel } from "../ade/SourceBadge";
import landscape from "../../assets/workspace-landscape.svg";
import { useState } from "react";
import { Activity, ArrowUpRight, Bell, ChevronDown, Clock3, FileCheck2, ShieldQuestion } from "lucide-react";
import { deskWork, type Destination } from "../../lib/decisionNotices";
import type { GateDTO, MatterDTO, FrontDeskStreamItemDTO as Stream, TurnDTO } from "../../api/client";
import { choiceLabel, decisionSummary, streamStatus, matterStatus, outcomeText } from "../../lib/decisions";
import { formatClock } from "../../lib/format";
import { Disclosure } from "../ade/GateCard";
import { MarkdownText } from "../ade/MarkdownText";

type Group = keyof ReturnType<typeof deskWork>["buckets"];
export function Attention({
  streams,
  conversations = [],
  links = [],
  sources,
  matters,
  gates,
  main,
  open,
}: {
  streams: Stream[];
  conversations?: ThreadDTO[];
  links?: InboxPage["links"];
  sources?: (matter: string) => void;
  matters: MatterDTO[];
  gates: GateDTO[];
  main: string;
  open: (id: string) => void;
}) {
  const today = new Date();
  const hour = today.getHours();
  const { buckets, archived, archivedDecisions, needs } = deskWork(streams, matters, gates, main);
  const [tab, choose] = useState<Group | null>(() => (archived.length > 0 ? "等我处理" : null));
  const [more, show] = useState(false);
  const [groupBy, group] = useState("状态");
  const [channel, pick] = useState("");
  const threads = new Map(conversations.map((t) => [t.id, t]));
  const byThread = new Map(matters.map((m) => [m.thread_id, m]));
  const byMatter = new Map<string, InboxPage["links"]>();
  for (const link of links) {
    const rows = byMatter.get(link.matter) || [];
    rows.push(link);
    byMatter.set(link.matter, rows);
  }
  const incoming = (d: Destination) => byMatter.get(byThread.get(d.thread)?.id || "") || [];
  const channels = (d: Destination) =>
    new Set(
      [
        byThread.get(d.thread)?.source_channel,
        threads.get(d.thread)?.source_channel,
        ...incoming(d).map((x) => x.channel),
      ].filter((v): v is string => !!v && v !== "frontdesk" && v !== "engine"),
    );
  const all = tab ? buckets[tab] : [];
  const options = new Set(all.flatMap((d) => [...channels(d)]));
  const items = all.filter((d) => !channel || channels(d).has(channel));
  const groups = new Map<string, Destination[]>();
  for (const d of items.slice(0, more ? undefined : 4)) {
    const title =
      groupBy === "话题"
        ? threads.get(d.thread)?.topic || "独立对话"
        : groupBy === "状态" && tab === "未结束"
          ? d.label
          : "";
    const rows = groups.get(title) || [];
    rows.push(d);
    groups.set(title, rows);
  }
  const inboxEmpty = archived.length ? "当前活跃会话没有待处理项。" : "当前没有需要你处理的会话。";
  const row = (d: Destination, index: number) => (
    <div key={d.thread + ":" + index}>
      <button className="attention-row" onClick={() => open(d.thread)}>
        <span className="attention-symbol">
          {d.label.includes("执行中") ? (
            <Activity />
          ) : d.label === "待验收" ? (
            <FileCheck2 />
          ) : d.label === "等待外部" ? (
            <Clock3 />
          ) : (
            <ShieldQuestion />
          )}
        </span>
        <span>
          <strong>{d.heading}</strong>
          {d.description && d.description !== d.label && <small>{d.description}</small>}
        </span>
        <span>
          {d.label}
          <ArrowUpRight />
        </span>
      </button>
      {sources && incoming(d).length > 0 && (
        <button className="ws-link mb-2" onClick={() => sources(byThread.get(d.thread)!.id)}>
          {incoming(d)
            .map((x) => inboxChannel(x.channel) + " " + x.count)
            .join(" · ")}{" "}
          · 来源消息
        </button>
      )}
    </div>
  );
  return (
    <section className="attention" aria-label="当前空间动态">
      <div className="desk-greeting">
        <div>
          <h2>{hour < 5 ? "夜深了" : hour < 12 ? "早上好" : hour < 18 ? "下午好" : "晚上好"}</h2>
          <span>{today.toLocaleDateString("zh-CN", { month: "long", day: "numeric", weekday: "long" })}</span>
        </div>
        <img src={landscape} alt="" />
      </div>
      <div className="attention-tabs">
        {(Object.keys(buckets) as Group[]).map((k) => (
          <button
            type="button"
            key={k}
            aria-expanded={tab === k}
            onClick={() => {
              choose(k === tab ? null : k);
              pick("");
              show(false);
            }}
          >
            {k}
            <b>{k === "等我处理" ? needs : buckets[k].length}</b>
            <ChevronDown />
          </button>
        ))}
        <button
          type="button"
          aria-expanded={false}
          title="已归档会话"
          onClick={() => choose(tab === "等我处理" ? null : "等我处理")}
        >
          已归档
          <b>{streams.filter((s) => s.group === "archived" || s.state === "archived").length}</b>
        </button>
      </div>
      {tab && (
        <div className="attention-list">
          {all.length > 0 && (
            <div className="inbox-actions">
              {["状态", "话题"].map((n) => (
                <button
                  type="button"
                  key={n}
                  className="rounded-md border border-line bg-surface px-2.5 py-1 text-xs text-ink-2 transition-colors aria-pressed:border-transparent aria-pressed:bg-accent-tint aria-pressed:font-medium aria-pressed:text-accent-ink hover:bg-hover"
                  aria-pressed={groupBy === n}
                  onClick={() => group(n)}
                >
                  按{n}
                </button>
              ))}
              <select
                aria-label="筛选工作来源"
                value={channel}
                className="ml-auto text-sm bg-surface"
                onChange={(e) => {
                  pick(e.target.value);
                  show(false);
                }}
              >
                <option value="">全部来源</option>
                {[...options].map((c) => (
                  <option key={c} value={c}>
                    {inboxChannel(c)}
                  </option>
                ))}
              </select>
            </div>
          )}
          {items.length ? (
            [...groups].map(([label, rows]) => (
              <div key={label}>
                {label && <h4 className="pt-2 text-xs text-ink-3">{label}</h4>}
                {rows.map(row)}
              </div>
            ))
          ) : channel ? (
            <p>该来源暂时没有匹配记录</p>
          ) : (
            <p>
              {tab === "等我处理"
                ? inboxEmpty
                : tab === "未结束"
                  ? "当前没有未结束的个人事项。"
                  : "当前没有" + tab + "的会话。"}
            </p>
          )}
          {items.length > 4 && (
            <button className="ws-link" onClick={() => show(!more)}>
              {more ? "收起" : "查看全部 " + items.length + (tab === "未结束" ? " 个事项" : " 段会话")}
            </button>
          )}
        </div>
      )}
      {tab === "等我处理" && archived.length > 0 && (
        <Disclosure label={`已归档的 ${archived.length} 段会话 · ${archivedDecisions} 项待决定`}>
          {archived.map(row)}
        </Disclosure>
      )}
    </section>
  );
}

// Retries can deliver an older milestone after a newer one. Compare the
// original event timestamp as a string to keep nanosecond precision.
export function historicalMilestones(turns: TurnDTO[]): Set<string> {
  const latest = new Map<string, { id: string; stamp: string }>();
  const historical = new Set<string>();
  for (const turn of turns) {
    if (turn.origin !== "system") continue;
    const [type, matter, thread, , stamp] = turn.source_message_id?.split(":") ?? [];
    if (type !== "milestone" || !matter || !thread || !stamp || !/^\d+$/.test(stamp)) continue;
    const key = matter + ":" + thread;
    const previous = latest.get(key);
    const time = stamp.padStart(20, "0");
    if (previous && time < previous.stamp) {
      historical.add(turn.id);
      continue;
    }
    if (previous) historical.add(previous.id);
    latest.set(key, { id: turn.id, stamp: time });
  }
  return historical;
}

export function Milestone({
  turn,
  historical,
  matters,
  streams = [],
  gates = [],
  open,
}: {
  turn: TurnDTO;
  historical: boolean;
  matters: MatterDTO[];
  streams?: Stream[];
  gates?: GateDTO[];
  open?: (id: string) => void;
}) {
  const [type, mid, tid, then] = turn.source_message_id?.split(":") ?? [];
  if (type !== "milestone" || !mid || !tid)
    return (
      <div className="decision-record">
        <div>
          <Bell />
          会话通知<time>{formatClock(turn.created_at)}</time>
        </div>
        <MarkdownText text={turn.assistant_text} />
      </div>
    );
  const matter = matters.find((m) => m.id === mid);
  const stream = streams.find((s) => s.id === tid && s.matter_id === mid);
  const gate = gates.find((g) => g.state === "open" && g.matter_id === mid);
  const current = gate ? "待决定" : stream ? streamStatus(stream) : matter ? matterStatus(matter) : "";
  const changed = matter && then !== matter.state;
  const resolved = matter?.latest_decision;
  const after =
    resolved?.resolved_at && Date.parse(resolved.resolved_at) >= Date.parse(turn.created_at || "");
  const option = resolved?.options?.find((o) => o.id === resolved.chosen_option);
  const recent =
    resolved && after && then === "waiting_human"
      ? formatClock(resolved.resolved_at) +
        " · 最近决定 · " +
        (resolved.state === "canceled" ? "已撤销" : option ? choiceLabel(resolved, option) : "已处理")
      : "";
  const message = gate
    ? decisionSummary(gate)
    : current === "待验收"
      ? outcomeText(matter)
      : recent || (changed && then === "waiting_human" ? "此前的等待提醒已结束。" : undefined);
  const title = matter?.title || stream?.title;
  if (historical)
    return (
      <article className="decision-record">
        <div>
          <Bell />
          历史通知<time>{formatClock(turn.created_at)}</time>
        </div>
        <MarkdownText text={turn.assistant_text.split("\n", 1)[0]} />
        <Disclosure label="当时的通知">
          <MarkdownText text={turn.assistant_text} />
        </Disclosure>
      </article>
    );
  if (!title)
    return (
      <div className="decision-record">
        <div>
          <Bell />
          历史通知<time>{formatClock(turn.created_at)}</time>
        </div>
        <MarkdownText text={turn.assistant_text} />
      </div>
    );
  return (
    <article className="decision-record" data-status={current}>
      <div>
        <Bell />
        <strong>事项进展</strong>
        <time>{formatClock(turn.created_at)}</time>
        <b>{current}</b>
      </div>
      <h3>{title}</h3>
      {message && <p>{message}</p>}
      {(current === "运行中" || current === "无新进展") && matter?.latest_run_update && (
        <p>
          {resolved?.resolved_at && Date.parse(matter.latest_run_update) < Date.parse(resolved.resolved_at)
            ? "决定后尚未收到新进展 · 上次更新 "
            : "最近执行更新 · "}
          {formatClock(matter.latest_run_update)}
        </p>
      )}
      <footer>
        <Disclosure label="当时的通知">
          <MarkdownText text={turn.assistant_text} />
        </Disclosure>
        {open && (
          <button className="ws-link" onClick={() => open(matter?.thread_id || tid)}>
            {gate ? "查看审批" : current === "待验收" ? "核对交付" : "查看事项"}
            <ArrowUpRight />
          </button>
        )}
      </footer>
    </article>
  );
}
