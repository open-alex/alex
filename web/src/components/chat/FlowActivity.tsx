/* Adapted for Alex from affectUI Pro, Agent Activity Log.
 * https://www.affectui.com/components/agent-activity-log
 * Licensed for use within this product. Do not redistribute as a component. */
import { useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from "react";

type ActivityEntry = {
  id: string;
  state: string;
  thread?: string;
  merges?: string[];
  color: string;
  row: ReactNode;
};

const BEND = 21;
const STEM = 8;

type Placed = {
  e: ActivityEntry;
  i: number;
  lane: number;
  /** The entry it follows on the rail: the one before in its thread – or, for a thread's first, the main entry it forks from */
  from?: number;
  /** Threads whose last entry joins back into this one */
  joins: number[];
};

/**
 * Lanes for the rail: the main run on the first, every sub-agent's thread on the first lane that's free from its fork to
 * its merge. A thread forks off the main entry right before its first entry and joins the main entry that merges it
 */
function layout(entries: ActivityEntry[]): Placed[] {
  const placed: Placed[] = entries.map((e, i) => ({ e, i, lane: 0, joins: [] }));
  const threads = new Map<string, number[]>();
  entries.forEach((e, i) => {
    if (!e.thread) return;
    const list = threads.get(e.thread);
    if (list) list.push(i);
    else threads.set(e.thread, [i]);
  });
  const mainBefore = (i: number) => {
    for (let k = i - 1; k >= 0; k--) if (!entries[k].thread) return k;
    return undefined;
  };
  // The main entry that merges a thread – one after its last entry
  const mergedBy = (id: string, last: number) => {
    for (let k = last + 1; k < entries.length; k++) if (!entries[k].thread && entries[k].merges?.includes(id)) return k;
    return undefined;
  };
  // Main entries follow the main entry before them
  let prev: number | undefined;
  entries.forEach((e, i) => {
    if (e.thread) return;
    placed[i].from = prev;
    prev = i;
  });
  // Threads in the order they start: each takes the first lane free over its whole span
  const busy: { lane: number; from: number; to: number }[] = [];
  [...threads].forEach(([id, rows]) => {
    const first = rows[0];
    const last = rows[rows.length - 1];
    const fork = mainBefore(first);
    const join = mergedBy(id, last);
    const from = fork ?? first;
    const to = join ?? Infinity;
    let lane = 1;
    while (busy.some((b) => b.lane === lane && b.from < to && from < b.to)) lane++;
    busy.push({ lane, from, to });
    rows.forEach((r, k) => {
      placed[r].lane = lane;
      placed[r].from = k === 0 ? fork : rows[k - 1];
    });
    if (join !== undefined) placed[join].joins.push(last);
  });
  return placed;
}

/** Narrow cards put the lanes closer together, so the words keep their room */
const LANE_NARROW = 10;
const NARROW = 400;

/** From one dot to the next: straight down a lane, out into a new lane under a fork, or back in above a join */
function wire(x0: number, y0: number, x1: number, y1: number, join: boolean) {
  if (x0 === x1) return `M${x0} ${y0}V${y1}`;
  // A short straight stem under a fork's dot and above a join's, so the bend leaves and lands cleanly
  if (join) {
    const e = Math.max(y0, y1 - STEM);
    const b = Math.max(y0, e - BEND);
    return `M${x0} ${y0}V${b}C${x0} ${b + BEND * 0.5} ${x1} ${e - BEND * 0.55} ${x1} ${e}V${y1}`;
  }
  const t = Math.min(y1, y0 + STEM);
  const b = Math.min(y1, t + BEND);
  return `M${x0} ${y0}V${t}C${x0} ${t + BEND * 0.55} ${x1} ${b - BEND * 0.5} ${x1} ${b}V${y1}`;
}

const WAVE = [0, 120, 240, 120, 240, 360, 240, 360, 480];
/** An agent's own 3×3 pattern, mirrored left to right, from its id – never fewer than five squares */
const pattern = (id: string) => {
  let h = 0;
  for (const c of id) h = (h * 31 + c.charCodeAt(0)) >>> 0;
  for (let k = 0; k < 64; k++) {
    const bits = (h >> (k % 26)) & 63;
    const cells = [0, 1, 2].flatMap((r) => {
      const a = (bits >> (r * 2)) & 1;
      const b = (bits >> (r * 2 + 1)) & 1;
      return [a, b, a];
    });
    if (cells.filter(Boolean).length >= 5) return cells;
    h = (h * 1103515245 + 12345) >>> 0;
  }
  return [1, 0, 1, 0, 1, 0, 1, 0, 1];
};

/** An agent's mark: a small pixel pattern of its own, in its color – it twinkles while the agent writes. `full` is a person */
export function AgentMark({ id, color, busy, full }: { id: string; color?: string; busy?: boolean; full?: boolean }) {
  const cells = full ? [1, 1, 1, 1, 1, 1, 1, 1, 1] : pattern(id);
  return (
    <span className="ui-aal__mark" data-busy={busy || undefined} data-full={full || undefined} style={color ? ({ "--ui-aal-agent": color } as CSSProperties) : undefined} aria-hidden="true">
      {cells.map((on, i) => (
        <i key={i} data-on={on ? "" : undefined} style={{ animationDelay: `${WAVE[i]}ms` }} />
      ))}
    </span>
  );
}

// Measure the live rows, including wrapped summaries, after layout. Separating
// their connectors from the links keeps the entire row a single hit target.
export function FlowActivity({ entries, label }: { entries: ActivityEntry[]; label: string }) {
  const list = useRef<HTMLDivElement>(null);
  const [ys, setYs] = useState<number[]>([]);
  const [lane, setLane] = useState(14);
  const placed = layout(entries);
  const xOf = (n: number) => 8 + n * lane;
  const width = xOf(Math.max(...placed.map((p) => p.lane))) + 9;
  useLayoutEffect(() => {
    const el = list.current;
    if (!el) return;
    const rows = Array.from(el.querySelectorAll<HTMLElement>("[data-activity-row]"));
    const measure = () => {
      const next = rows.map((r) => r.offsetTop + (r.querySelector<HTMLElement>(".wf-point")?.offsetTop ?? 0) + 10);
      setYs((old) => old.length === next.length && old.every((v, i) => v === next[i]) ? old : next);
      // Keep space for the text, including on installations with many devices.
      const step = el.clientWidth < NARROW ? LANE_NARROW : 15;
      setLane(Math.min(step, Math.floor(el.clientWidth * 0.16) / Math.max(1, rows.length - 2)));
    };
    measure();
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    rows.forEach((r) => ro.observe(r));
    return () => ro.disconnect();
  }, [entries.length]);
  const line = (a: Placed, b: Placed, join: boolean) => {
    if (ys[a.i] === undefined || ys[b.i] === undefined) return null;
    const branch = join ? a : b;
    const pending = join ? !["done", "failed", "stopped", "old", "away", "late"].includes(a.e.state) : b.e.state === "waiting";
    const active = !join && ["running", "reading"].includes(b.e.state);
    const d = wire(xOf(a.lane), ys[a.i], xOf(b.lane), ys[b.i], join);
    return <g key={a.e.id + ">" + b.e.id} color={branch.e.color}>
      <path className="wf-wire" d={d} data-pending={pending || undefined} />
      {active && <path className="wf-pulse" d={d} pathLength="1" />}
    </g>;
  };
  const row = (e: ActivityEntry) => <div data-activity-row="" className="wf-event" key={e.id} style={{ "--wf-hue": e.color } as CSSProperties}>{e.row}</div>;
  return (
    <div ref={list} className="wf-diagram" style={{ "--wf-lanes": width + "px" } as CSSProperties}>
      <svg className="wf-rail" width={width} height="100%" aria-hidden="true">
        {placed.map((p) => p.from !== undefined && p.e.thread && line(placed[p.from], p, false))}
        {placed.flatMap((p) => p.joins.map((j) => line(placed[j], p, true)))}
        {placed.map((p) => ys[p.i] !== undefined &&
          <g key={p.e.id} transform={`translate(${xOf(p.lane)} ${ys[p.i]})`} color={p.e.color}>
            {["running", "reading", "merging", "writing"].includes(p.e.state) && <circle className="wf-beacon" r="6" />}
            <circle className="wf-ring" r="5.4" />
            {p.e.state !== "waiting" && <circle fill="currentColor" r="2.6" />}
          </g>)}
      </svg>
      {row(entries[0])}
      <div role="list" aria-label={label} className="wf-branches">
        {entries.slice(1, -1).map((e) => <div role="listitem" key={e.id}>{row(e)}</div>)}
      </div>
      {row(entries[entries.length - 1])}
    </div>
  );
}
