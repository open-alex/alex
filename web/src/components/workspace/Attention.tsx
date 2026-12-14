import type { ThreadDTO, InboxPage } from "../../api/client";
import { inboxChannel } from "../ade/SourceBadge";
import landscape from "../../assets/workspace-landscape.svg";
import { useState } from "react";
import { Activity, ArrowUpRight, Bell, ChevronDown, Clock3, FileCheck2, GitBranch, ShieldQuestion } from "lucide-react";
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

function cleanMilestoneSnippet(raw: string): string {
  const trimmed = (raw || "").trim();
  if (!trimmed) return "";
  const stripped = trimmed
    .replace(/^派生事项\s+\*\*[^*]+\*\*\s+已进入「[^」]+」[：:]?\s*/u, "")
    .replace(/^#+\s*/gm, "")
    .trim();
  return stripped || trimmed;
}

function matterConclusion(matter?: MatterDTO, fallbackTurnText?: string): string {
  const fromMatter = outcomeText(matter);
  if (fromMatter) return fromMatter;
  return cleanMilestoneSnippet(fallbackTurnText || "");
}

function handoffTone(status: string): string {
  if (status === "待决定" || status === "待验收" || status === "无新进展") return "warn";
  if (status === "运行中" || status === "派发中" || status === "排队中" || status === "进行中") return "accent";
  if (status === "已完成") return "green";
  return "neutral";
}

// Renders one unified evolving handoff card (or one aggregated card for >=2 parallel
// derived matters spawned from the same turn) directly under the originating turn.
export function SpawnedHandoffGroup({
  matters,
  streams = [],
  gates = [],
  open,
}: {
  matters: MatterDTO[];
  streams?: Stream[];
  gates?: GateDTO[];
  open?: (id: string) => void;
}) {
  if (!matters.length) return null;

  const statusOf = (m: MatterDTO) => {
    const stream = streams.find((s) => s.id === m.thread_id && s.matter_id === m.id);
    const gate = gates.find((g) => g.state === "open" && g.matter_id === m.id);
    return {
      gate,
      stream,
      current: gate ? "待决定" : stream ? streamStatus(stream) : matterStatus(m),
    };
  };

  if (matters.length === 1) {
    const m = matters[0];
    const { gate, current } = statusOf(m);
    const tone = handoffTone(current);
    const conclusion = gate ? decisionSummary(gate) : matterConclusion(m);
    const nodeLabel = [m.latest_node_id, m.latest_harness_id].filter(Boolean).join(" · ");
    const sourceLabel = m.source_channel && m.source_channel !== "web" ? inboxChannel(m.source_channel) : "";
    const statusLabel = current === "已完成" && m.latest_run_readonly ? "已完成 · 自动归档" : current;
    return (
      <article className="decision-record handoff-card" data-status={current} data-tone={tone}>
        <div>
          <GitBranch />
          <span className="handoff-status-pill" data-tone={tone}>{statusLabel}</span>
          {nodeLabel && <span className="decision-meta-chip">{nodeLabel}</span>}
          {m.latest_run_readonly && <span className="decision-meta-chip">只读</span>}
          {sourceLabel && <span className="decision-meta-chip">来源：{sourceLabel}</span>}
          <time>{formatClock(m.latest_run_update || m.updated_at || m.created_at)}</time>
        </div>
        <h3>{m.title}</h3>
        {conclusion ? (
          <div className="handoff-verdict">
            <MarkdownText text={conclusion} />
          </div>
        ) : (
          (current === "运行中" || current === "派发中" || current === "排队中" || current === "进行中") && (
            <p className="handoff-hint">
              已转交{m.latest_node_id ? ` ${m.latest_node_id}` : "后台节点"}执行，完成后会自动回传结论。
            </p>
          )
        )}
        <footer>
          {open && m.thread_id && (
            <button className="ws-link" onClick={() => open(m.thread_id!)}>
              {gate ? "查看审批" : current === "待验收" ? "核对交付" : "查看子会话"}
              <ArrowUpRight />
            </button>
          )}
        </footer>
      </article>
    );
  }

  // Parallel fan-out aggregation (e.g., 3 concurrent repo searches collapse into 1 clean card).
  const rows = matters.map((m) => ({ m, ...statusOf(m) }));
  const doneCount = rows.filter((r) => r.current === "已完成").length;
  const needsCount = rows.filter((r) => r.current === "待决定" || r.current === "待验收").length;
  const runningCount = rows.filter((r) =>
    ["运行中", "派发中", "排队中", "进行中"].includes(r.current),
  ).length;
  const allReadOnly = matters.every((m) => m.latest_run_readonly);
  const groupStatus =
    needsCount > 0
      ? `${needsCount} 项待处理`
      : runningCount > 0
        ? `并行执行中 · ${doneCount}/${matters.length}`
        : `已完成 · ${doneCount}/${matters.length}${allReadOnly ? " 自动归档" : ""}`;
  const groupTone = needsCount > 0 ? "warn" : runningCount > 0 ? "accent" : "green";
  const latestStamp = matters
    .map((m) => m.latest_run_update || m.updated_at || m.created_at || "")
    .filter(Boolean)
    .sort()
    .at(-1);
  return (
    <article className="decision-record handoff-card" data-status={needsCount > 0 ? "待决定" : groupStatus} data-tone={groupTone}>
      <div>
        <GitBranch />
        <span className="handoff-status-pill" data-tone={groupTone}>{groupStatus}</span>
        <span className="decision-meta-chip">{matters.length} 路并行任务</span>
        {allReadOnly && <span className="decision-meta-chip">只读汇总</span>}
        {latestStamp && <time>{formatClock(latestStamp)}</time>}
      </div>
      <h3>并行派发汇总（{matters.length} 项）</h3>
      <div className="handoff-subtask-list">
        {rows.map(({ m, gate, current }) => {
          const snippet = gate ? decisionSummary(gate) : matterConclusion(m);
          const firstLine = snippet.split("\n", 1)[0]?.slice(0, 110) || "";
          const nodeTag = m.latest_node_id ? ` · ${m.latest_node_id}` : "";
          return (
            <div key={m.id} className="handoff-subtask-row">
              <div className="handoff-subtask-main">
                <span className="handoff-status-pill" data-tone={handoffTone(current)}>{current}</span>
                <strong>{m.title}</strong>
                {nodeTag && <span className="handoff-subtask-node">{nodeTag}</span>}
                {firstLine && <span className="handoff-subtask-summary">{firstLine}</span>}
              </div>
              {open && m.thread_id && (
                <button className="ws-link" onClick={() => open(m.thread_id!)}>
                  {gate ? "审批" : current === "待验收" ? "验收" : "查看"}
                  <ArrowUpRight />
                </button>
              )}
            </div>
          );
        })}
      </div>
    </article>
  );
}

export function Milestone({
  turn,
  historical,
  matters,
  streams = [],
  gates = [],
  handledMatterIds,
  open,
}: {
  turn: TurnDTO;
  historical: boolean;
  matters: MatterDTO[];
  streams?: Stream[];
  gates?: GateDTO[];
  handledMatterIds?: Set<string>;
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

  // 1 Matter = 1 Card: if this matter is already rendered inline on its originating turn,
  // suppress duplicate cards — leaving only a compact 1-line bottom cue when it actively needs attention.
  if (handledMatterIds?.has(mid)) {
    if (!historical && (current === "待决定" || current === "待验收")) {
      const cueTitle = matter?.title || stream?.title || "派生事项";
      return (
        <div className="milestone-cue" data-status={current}>
          <Bell />
          <span>
            <strong>{cueTitle}</strong> 已进入「{current}」
          </span>
          {open && (
            <button className="ws-link" onClick={() => open(matter?.thread_id || tid)}>
              {gate ? "查看审批" : "核对交付"}
              <ArrowUpRight />
            </button>
          )}
        </div>
      );
    }
    return null;
  }

  // Superseded historical milestone (not anchored inline): render only its original concise record
  // without leaking newer round summaries or stale verification CTAs.
  if (historical) {
    const firstRecord = cleanMilestoneSnippet(turn.assistant_text);
    if (!firstRecord) return null;
    return (
      <div className="decision-record milestone-historical">
        <div>
          <Bell />
          <span>历史记录</span>
          <time>{formatClock(turn.created_at)}</time>
        </div>
        <p>{firstRecord}</p>
      </div>
    );
  }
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
  // Always retain the structured conclusion even after a matter reaches "已完成".
  const message = gate
    ? decisionSummary(gate)
    : matterConclusion(matter, turn.assistant_text) ||
      recent ||
      (changed && then === "waiting_human" ? "此前的等待提醒已结束。" : undefined);
  const title = matter?.title || stream?.title;
  if (!title)
    return (
      <div className="decision-record">
        <div>
          <Bell />
          事项回执<time>{formatClock(turn.created_at)}</time>
        </div>
        <MarkdownText text={cleanMilestoneSnippet(turn.assistant_text)} />
      </div>
    );
  const tone = handoffTone(current);
  const nodeLabel = [matter?.latest_node_id, matter?.latest_harness_id].filter(Boolean).join(" · ");
  const sourceLabel =
    matter?.source_channel && matter.source_channel !== "web" ? inboxChannel(matter.source_channel) : "";
  return (
    <article className="decision-record handoff-card" data-status={current} data-tone={tone}>
      <div>
        <Bell />
        <span className="handoff-status-pill" data-tone={tone}>
          {current === "已完成" && matter?.latest_run_readonly ? "已完成 · 自动归档" : current || "进展"}
        </span>
        {sourceLabel && <span className="decision-meta-chip">来源：{sourceLabel}</span>}
        {nodeLabel && <span className="decision-meta-chip">{nodeLabel}</span>}
        <time>{formatClock(turn.created_at)}</time>
      </div>
      <h3>{title}</h3>
      {message && (
        <div className="handoff-verdict">
          <MarkdownText text={message} />
        </div>
      )}
      {(current === "运行中" || current === "无新进展") && matter?.latest_run_update && (
        <p className="handoff-hint">
          {resolved?.resolved_at && Date.parse(matter.latest_run_update) < Date.parse(resolved.resolved_at)
            ? "决定后尚未收到新进展 · 上次更新 "
            : "最近执行更新 · "}
          {formatClock(matter.latest_run_update)}
        </p>
      )}
      <footer>
        <Disclosure label="完整通知原文">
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
