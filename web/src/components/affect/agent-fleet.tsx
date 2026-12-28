/* affectUI Pro · https://www.affectui.com/components/agent-fleet
 * Adapted for Alex. The host supplies localized status, links and actual
 * dispatch metadata. This component is part of the licensed app. */
"use client";

import { useEffect, useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";

export type FleetAgentStatus = "queued" | "running" | "waiting" | "done" | "failed" | "stopped";

export type FleetAgent = {
  id: string;
  name: string;
  task: string;
  status: FleetAgentStatus;
  statusLabel: string;
  avatar?: ReactNode;
  frame: (face: ReactNode) => ReactNode;
  foot: ReactNode;
  children?: FleetAgent[];
};

export type AgentFleetProps = {
  agents: FleetAgent[];
  open: string;
  title: string;
};

// Whole letters only – "🔍 Researcher" gives "R", not half an emoji; "Research & Design" gives "RD"
const initials = (name: string) =>
  name
    .split(/\s+/)
    .map((w) => Array.from(w.replace(/^[^\p{L}\p{N}]+/u, ""))[0])
    .filter(Boolean)
    .slice(0, 2)
    .join("")
    .toUpperCase();
const reduced = () => typeof window !== "undefined" && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
const muted = (s: FleetAgentStatus) => s === "queued" || s === "stopped";

/** Position of an element inside the fleet, from offsets – so the cards' own motion doesn't throw the connectors off */
const place = (el: HTMLElement, box: HTMLElement) => {
  let x = 0;
  let y = 0;
  let node: HTMLElement | null = el;
  while (node && node !== box) {
    x += node.offsetLeft;
    y += node.offsetTop;
    node = node.offsetParent as HTMLElement | null;
  }
  return { x, y, w: el.offsetWidth, h: el.offsetHeight };
};

/* Status glyphs: Hugeicons Free (MIT, © Hugeicons, hugeicons.com); the loader is a plain arc */
const StatusIcon = ({ status }: { status: FleetAgentStatus }) => {
  if (status === "running")
    return (
      <svg className="ui-agf__spin" width="12" height="12" viewBox="0 0 24 24" fill="none" aria-hidden="true">
        <circle cx="12" cy="12" r="8.5" stroke="currentColor" strokeOpacity="0.25" strokeWidth="2.5" />
        <path d="M12 3.5A8.5 8.5 0 0 1 20.5 12" stroke="currentColor" strokeLinecap="round" strokeWidth="2.5" />
      </svg>
    );
  if (status === "done")
    return (
      <svg width="12" height="12" viewBox="0 0 24 24" fill="none" aria-hidden="true">
        <path d="M5 14L8.5 17.5L19 6.5" stroke="currentColor" strokeLinecap="round" strokeLinejoin="round" strokeWidth="2.4" />
      </svg>
    );
  if (status === "failed")
    return (
      <svg width="12" height="12" viewBox="0 0 24 24" fill="none" aria-hidden="true">
        <path
          d="M13.9248 21H10.0752C5.44476 21 3.12955 21 2.27636 19.4939C1.42317 17.9879 2.60736 15.9914 4.97574 11.9985L6.90057 8.75333C9.17559 4.91778 10.3131 3 12 3C13.6869 3 14.8244 4.91777 17.0994 8.75332L19.0243 11.9985C21.3926 15.9914 22.5768 17.9879 21.7236 19.4939C20.8704 21 18.5552 21 13.9248 21Z"
          stroke="currentColor"
          strokeLinecap="round"
          strokeLinejoin="round"
          strokeWidth="2"
        />
        <path d="M12 9V13" stroke="currentColor" strokeLinecap="round" strokeLinejoin="round" strokeWidth="2.2" />
        <path d="M12 16.8V17" stroke="currentColor" strokeLinecap="round" strokeLinejoin="round" strokeWidth="2.6" />
      </svg>
    );
  if (status === "waiting")
    return (
      <svg width="12" height="12" viewBox="0 0 24 24" fill="none" aria-hidden="true">
        <path d="M22 12C22 17.5228 17.5228 22 12 22C6.47715 22 2 17.5228 2 12C2 6.47715 6.47715 2 12 2C17.5228 2 22 6.47715 22 12Z" stroke="currentColor" strokeWidth="2" />
        <path d="M12 7.5V12L14.5 14.5" stroke="currentColor" strokeLinecap="round" strokeLinejoin="round" strokeWidth="2" />
      </svg>
    );
  if (status === "stopped")
    return (
      <svg width="12" height="12" viewBox="0 0 24 24" fill="none" aria-hidden="true">
        <rect x="6" y="6" width="12" height="12" rx="2.5" stroke="currentColor" strokeWidth="2.2" />
      </svg>
    );
  return (
    <svg width="12" height="12" viewBox="0 0 24 24" fill="none" aria-hidden="true">
      <circle cx="12" cy="12" r="3.5" fill="currentColor" />
    </svg>
  );
};

const MOVE = 420;
const STAGGER = 50;
const EASE = "cubic-bezier(0.32, 0.72, 0.24, 1)";
/** The beat stops after this many cards – a big tree doesn't trickle in for seconds */
const BEATS = 8;
/** Where a connector meets a card: the middle of the avatar on its white card, inside the gray tray */
const ROW = 26;
/** A card rises a moment after its connector has started to draw */
const AFTER_LINK = 90;

type Link = { id: string; d: string; muted: boolean };
type Dot = { id: string; at: [number, number]; muted: boolean };
type Geo = { links: Link[]; dots: Dot[]; w: number; h: number };

// Alex opens one parent with all its branches. A new parent starts a new
// animation; live status changes keep the existing cards and connectors.
export function AgentFleet({ agents, open, title }: AgentFleetProps) {
  const root = agents.find((agent) => agent.id === open);
  if (!root?.children?.length) return null;
  return <FleetTree key={root.id} root={root} title={title} />;
}

function depth(agent: FleetAgent): number {
  return agent.children?.length ? 1 + Math.max(...agent.children.map(depth)) : 0;
}

function entryDelays(root: FleetAgent) {
  const delays = new Map<string, number>();
  const visit = (agent: FleetAgent) => {
    for (const child of agent.children ?? []) {
      delays.set(child.id, Math.min(delays.size, BEATS) * STAGGER);
      visit(child);
    }
  };
  visit(root);
  return delays;
}

function card(agent: FleetAgent) {
  return agent.frame(
    <div className="ui-agf__card">
      <span className="ui-agf__top">
        <span className="ui-agf__avatar" data-logo={agent.avatar ? "" : undefined}>
          {agent.avatar ?? initials(agent.name)}
        </span>
        <span className="ui-agf__who">
          <span className="ui-agf__name" dir="auto" title={agent.name}>
            {agent.name}
          </span>
        </span>
        <span className="ui-agf__status" data-status={agent.status}>
          <StatusIcon status={agent.status} />
          {agent.statusLabel}
        </span>
      </span>
      {agent.task && <span className="ui-agf__task" title={agent.task}>
        <span className="ui-agf__task-text" dir="auto">
          {agent.task}
        </span>
      </span>}
    </div>,
  );
}

function FleetTree({ root, title }: { root: FleetAgent; title: string }) {
  const uid = useId();
  const deepest = depth(root);
  // Only the initial branches stagger. New branches draw immediately.
  const [delays] = useState(() => entryDelays(root));
  const enterOf = (id: string) => delays.get(id) ?? 0;

  const rootRef = useRef<HTMLDivElement>(null);
  const bodyRef = useRef<HTMLDivElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const branchRef = useRef<HTMLDivElement>(null);
  const nodes = useRef(new Map<string, HTMLElement>());
  const keep = (id: string) => (el: HTMLElement | null) => {
    if (el) nodes.current.set(id, el);
    else nodes.current.delete(id);
  };
  const [wide, setWide] = useState(true);
  /* ---------- The tree's place beside the column, and the connectors – all measured from the cards ---------- */

  const [geo, setGeo] = useState<Geo>({
    links: [],
    dots: [],
    w: 0,
    h: 0,
  });
  const drawn = useRef("");
  const measure = () => {
    const body = bodyRef.current;
    const list = listRef.current;
    if (!body || !list) return;

    // Wide: the tree stands centered on its agent, as far as the column reaches
    const branch = branchRef.current;
    const from = nodes.current.get(root.id);
    if (wide && branch && from) {
      const want = from.offsetTop + from.offsetHeight / 2 - branch.offsetHeight / 2;
      const top = `${Math.round(Math.max(0, Math.min(want, list.offsetHeight - branch.offsetHeight)))}px`;
      if (branch.style.marginTop !== top) {
        // A tree that grows while it's open glides to its new place; a new tree just stands there
        const glide = branch.style.marginTop !== "" && !reduced();
        branch.style.transition = glide ? `margin-top ${MOVE}ms ${EASE}` : "none";
        branch.style.marginTop = top;
        if (glide) follow(MOVE + 40);
      }
    }

    const links: Link[] = [];
    const dots: Dot[] = [];
    const R = 8;
    const visit = (a: FleetAgent, pe: HTMLElement, side: boolean) => {
      const kids = a.children ?? [];
      if (!kids.length) return;
      const p = place(pe, body);
      let live = false;
      for (const k of kids) {
        const ce = nodes.current.get(k.id);
        if (!ce) continue;
        const q = place(ce, body);
        if (!muted(k.status)) live = true;
        let d: string;
        if (side) {
          // To the right: out of the card's middle, along to halfway, then up or down into the sub-agent's first row
          const x1 = p.x + p.w;
          const y1 = p.y + p.h / 2;
          const x2 = q.x;
          const y2 = q.y + ROW;
          const xm = Math.round(x1 + (x2 - x1) / 2);
          const dy = y2 - y1;
          const r = Math.max(0, Math.min(R, Math.abs(dy) / 2, (x2 - x1) / 4));
          const s = Math.sign(dy);
          d = Math.abs(dy) < 1 ? `M${x1} ${y1}H${x2}` : `M${x1} ${y1}H${xm - r}Q${xm} ${y1} ${xm} ${y1 + s * r}V${y2 - s * r}Q${xm} ${y2} ${xm + r} ${y2}H${x2}`;
        } else {
          // Hanging below: down along the parent's left edge, then into the child's side
          const x1 = p.x + ROW;
          const y1 = p.y + p.h;
          const x2 = q.x;
          const y2 = q.y + ROW;
          const r = Math.max(0, Math.min(R, (x2 - x1) / 2, (y2 - y1) / 2));
          d = x2 - x1 < 2 ? `M${x1} ${y1}V${q.y}` : `M${x1} ${y1}V${y2 - r}Q${x1} ${y2} ${x1 + r} ${y2}H${x2}`;
        }
        links.push({ id: k.id, d, muted: muted(k.status) });
        visit(k, ce, false);
      }
      dots.push({
        id: a.id,
        at: side ? [p.x + p.w, p.y + p.h / 2] : [p.x + ROW, p.y + p.h],
        muted: !live,
      });
    };
    if (from) visit(root, from, wide);
    const next: Geo = {
      links,
      dots,
      w: body.offsetWidth,
      h: body.offsetHeight,
    };
    // Measured every frame while things move – but only a real change renders again
    const key = JSON.stringify(next);
    if (key !== drawn.current) {
      drawn.current = key;
      setGeo(next);
    }
  };
  const latest = useRef(measure);
  latest.current = measure;

  // While the tree glides or the narrow branch opens, everything is measured every frame
  const until = useRef(0);
  const raf = useRef(0);
  const follow = (ms: number) => {
    if (reduced()) return;
    until.current = Math.max(until.current, performance.now() + ms);
    if (raf.current) return;
    const loop = () => {
      latest.current();
      raf.current = performance.now() < until.current ? requestAnimationFrame(loop) : 0;
    };
    raf.current = requestAnimationFrame(loop);
  };
  useEffect(
    () => () => {
      cancelAnimationFrame(raf.current);
      raf.current = 0;
    },
    [],
  );

  useLayoutEffect(() => {
    measure();
  });
  // A new tree in the narrow layout opens its height – follow it
  useLayoutEffect(() => {
    if (!wide) follow(480);
  }, [wide]); // eslint-disable-line react-hooks/exhaustive-deps
  // One observer for size changes: it picks the layout and measures again
  useLayoutEffect(() => {
    const container = rootRef.current;
    const body = bodyRef.current;
    if (!container || !body) return;
    const fit = () => {
      const cs = getComputedStyle(container);
      const v = (name: string, fallback: number) => parseFloat(cs.getPropertyValue(name)) || fallback;
      // Side by side while the column, the gap and the deepest tree all fit – the fleet is never wider than that
      setWide(container.offsetWidth >= v("--ui-agf-main-w", 288) + v("--ui-agf-gap", 56) + v("--ui-agf-card-w", 240) + v("--ui-agf-indent", 32) * (deepest - 1));
      latest.current();
    };
    // Once before the first paint – a phone never sees the wide layout flash by
    fit();
    const ro = new ResizeObserver(fit);
    ro.observe(container);
    ro.observe(body);
    return () => ro.disconnect();
  }, [deepest]);

  const hang = (agent: FleetAgent): ReactNode => (
    <div className="ui-agf__hang" key={agent.id} role="treeitem" aria-expanded={agent.children?.length ? true : undefined} aria-label={`${agent.name}: ${agent.statusLabel}`}>
      <div
        className="ui-agf__sub"
        data-status={agent.status}
        style={{ animationDelay: `${enterOf(agent.id) + AFTER_LINK}ms` }}
        ref={keep(agent.id)}
      >
        {card(agent)}
        <div className="ui-agf__meta">{agent.foot}</div>
      </div>
      {!!agent.children?.length && (
        <div className="ui-agf__below" role="group">
          {agent.children.map(hang)}
        </div>
      )}
    </div>
  );

  const tree = (
    <div
      ref={branchRef}
      id={`${uid}-tree`}
      className="ui-agf__branch"
      role="tree"
      aria-label={title}
      onAnimationEnd={(event) => {
        if (event.target === event.currentTarget) event.currentTarget.dataset.settled = "";
      }}
    >
      <div className="ui-agf__branch-in">{root.children?.map(hang)}</div>
    </div>
  );

  return (
    <div ref={rootRef} className="ui-agf" data-wide={wide ? "" : undefined} style={{ ["--ui-agf-depth" as string]: deepest }}>
      <style href="ui-agent-fleet" precedence="default">
        {css}
      </style>
      <div ref={bodyRef} className="ui-agf__body">
        <svg className="ui-agf__links" width={geo.w} height={geo.h} aria-hidden="true">
          {geo.links.map((link) => (
            <path
              key={link.id}
              d={link.d}
              pathLength={1}
              className="ui-agf__link"
              data-muted={link.muted ? "" : undefined}
              style={{ animationDelay: `${enterOf(link.id)}ms` }}
            />
          ))}
        </svg>
        <div ref={listRef} className="ui-agf__list" data-picked="">
          <div className="ui-agf__main" data-status={root.status} data-open="" ref={keep(root.id)}>
            {card(root)}
            <div className="ui-agf__foot">{root.foot}</div>
          </div>
          {!wide && tree}
        </div>
        {wide && <div className="ui-agf__side">{tree}</div>}
        <svg className="ui-agf__links ui-agf__dots" width={geo.w} height={geo.h} aria-hidden="true">
          {geo.dots.map((dot) => (
            <circle
              key={dot.id}
              cx={dot.at[0]}
              cy={dot.at[1]}
              r={3.25}
              className="ui-agf__dot"
              data-muted={dot.muted ? "" : undefined}
            />
          ))}
        </svg>
      </div>
    </div>
  );
}

const css = /* css */ `
/* Colors and motion as variables – override them on .ui-agf */
.ui-agf {
  --ui-agf-tray: var(--aui-subtle, #f0f0f0);
  --ui-agf-card: var(--aui-surface, #ffffff);
  --ui-agf-ink: var(--aui-ink, #171717);
  --ui-agf-text: var(--aui-muted, #6b6b6b);
  --ui-agf-muted: var(--aui-muted, #8a8a8a);
  --ui-agf-line: var(--aui-border, #ececec);
  --ui-agf-chip: var(--aui-subtle, #f5f5f5);
  /* The connectors: the soft blue of Agent Tree */
  --ui-agf-link: #83c7fe;
  --ui-agf-link-muted: #d6d6d6;
  --ui-agf-dot: #ffffff;
  --ui-agf-brand-bg: #eaf1ff;
  --ui-agf-brand-fg: #2456d6;
  --ui-agf-ok-bg: #e6f6ed;
  --ui-agf-ok-fg: var(--aui-success, #1e8a4f);
  --ui-agf-warn-bg: #fff1e0;
  --ui-agf-warn-fg: var(--aui-warning, #b25e00);
  --ui-agf-danger-bg: #fdecea;
  --ui-agf-danger-fg: var(--aui-danger, #c4320a);
  --ui-agf-focus: var(--aui-focus, rgba(0, 96, 226, 0.7));
  --ui-agf-edge: var(--aui-shadow-card, 0 0 0 1px var(--ui-agf-line), 0 1px 2px rgba(0, 0, 0, 0.04));
  --ui-agf-lift: 0 0 0 1px var(--aui-border-strong, #e0e0e0), 0 4px 12px -4px rgba(0, 0, 0, 0.1);
  --ui-agf-main-w: 300px;
  --ui-agf-card-w: 252px;
  --ui-agf-gap: 56px;
  --ui-agf-indent: 32px;
  --ui-agf-ease: ${EASE};
  position: relative;
  box-sizing: border-box;
  width: 100%;
  font-family: var(--aui-font, "Inter", ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif);
  font-size: 14px;
  line-height: 20px;
  letter-spacing: -0.006em;
  color: var(--ui-agf-text);
  text-align: left;
  -webkit-font-smoothing: antialiased;
}
.ui-agf *, .ui-agf *::before, .ui-agf *::after { box-sizing: border-box; }
/* Match the column, gap and deepest branch. */
.ui-agf[data-wide] { max-width: calc(var(--ui-agf-main-w) + var(--ui-agf-gap) + var(--ui-agf-card-w) + var(--ui-agf-indent) * (var(--ui-agf-depth, 1) - 1)); }
:where(.ui-agf) button { margin: 0; padding: 0; border: 0; background: none; font: inherit; color: inherit; text-align: inherit; letter-spacing: inherit; cursor: pointer; -webkit-tap-highlight-color: transparent; }
.ui-agf p { margin: 0; }
.ui-agf button:focus-visible { outline: 2px solid var(--ui-agf-focus); outline-offset: 2px; }
.ui-agf svg { display: block; flex: none; }

/* ----- The body: the column of main agents, and the open tree beside it ----- */
.ui-agf__body { position: relative; display: grid; grid-template-columns: var(--ui-agf-main-w) minmax(0, 1fr); column-gap: var(--ui-agf-gap); align-items: start; }
.ui-agf:not([data-wide]) .ui-agf__body { grid-template-columns: minmax(0, 1fr); }
.ui-agf__links { position: absolute; top: 0; left: 0; z-index: 0; overflow: visible; pointer-events: none; }
.ui-agf__dots { z-index: 3; }
.ui-agf__list { position: relative; z-index: 1; display: grid; gap: 8px; min-width: 0; }
.ui-agf__side { position: relative; z-index: 1; min-width: 0; }

/* Every agent: the gray tray with a white card on it, like every component of the library */
.ui-agf__main, .ui-agf__sub { position: relative; display: grid; min-width: 0; padding: 4px; border-radius: var(--aui-radius-lg, 16px); background: var(--ui-agf-tray); }
.ui-agf__card { display: grid; gap: 6px; min-width: 0; padding: 9px 10px 10px; border-radius: calc(var(--aui-radius-lg, 16px) - 4px); background: var(--aui-surface, var(--ui-agf-card)); box-shadow: var(--ui-agf-edge); transition: box-shadow 200ms ease; }

/* One main agent: opens its tree */
.ui-agf__main { width: 100%; transition: opacity 320ms var(--ui-agf-ease); }
.ui-agf__main:hover .ui-agf__card { box-shadow: var(--ui-agf-lift); }
.ui-agf__main:focus-visible { outline: 2px solid var(--ui-agf-focus); outline-offset: 2px; }
.ui-agf__foot { display: flex; align-items: center; gap: 8px; min-width: 0; min-height: 30px; padding: 0 6px 0 8px; }
/* The open tree: wide, beside the column; narrow, under its card */
.ui-agf__branch-in { display: grid; gap: 10px; justify-items: start; }
.ui-agf__hang { display: grid; align-content: start; gap: 10px; }
.ui-agf__below { display: grid; gap: 10px; padding-left: var(--ui-agf-indent); }
.ui-agf__sub { width: var(--ui-agf-card-w); }
.ui-agf:not([data-wide]) .ui-agf__branch { display: grid; grid-template-rows: 1fr; padding-left: var(--ui-agf-indent); animation: ui-agf-open 360ms var(--ui-agf-ease) both; }
/* A little room around the trays, so their edges aren't clipped while the branch opens */
.ui-agf:not([data-wide]) .ui-agf__branch-in { min-height: 0; overflow: hidden; margin: -2px -4px; padding: 2px 4px; justify-items: stretch; }
.ui-agf:not([data-wide]) .ui-agf__branch[data-settled] > .ui-agf__branch-in { overflow: visible; }
.ui-agf:not([data-wide]) .ui-agf__sub { width: auto; }

/* One sub-agent: rises in a moment after its connector */
.ui-agf__sub { animation: ui-agf-rise 360ms var(--ui-agf-ease) both; transition: opacity 240ms ease; }
.ui-agf__sub:focus-visible { outline: 2px solid var(--ui-agf-focus); outline-offset: 2px; }
/* Only the contents of queued and stopped trays step back. */
.ui-agf__sub:is([data-status="queued"], [data-status="stopped"]) > * { opacity: 0.6; }

/* What both cards share */
.ui-agf__top { display: flex; align-items: center; gap: 8px; min-width: 0; }
.ui-agf__avatar { display: grid; flex: none; place-items: center; width: 24px; height: 24px; border-radius: 8px; background: var(--ui-agf-card); box-shadow: 0 0 0 1px var(--ui-agf-line), 0 1px 2px rgba(0, 0, 0, 0.06); font-size: 10px; font-weight: 600; color: var(--ui-agf-text); }
.ui-agf__avatar[data-logo] > svg { width: 14px; height: 14px; }
.ui-agf__who { display: grid; flex: 1; min-width: 0; }
.ui-agf__name { overflow: hidden; font-size: 13px; font-weight: 600; line-height: 17px; color: var(--ui-agf-ink); white-space: nowrap; text-overflow: ellipsis; }
.ui-agf__status { display: inline-flex; flex: none; align-self: start; align-items: center; gap: 3px; height: 20px; padding: 0 7px 0 5px; border-radius: 999px; background: var(--ui-agf-chip); font-size: 11px; font-weight: 500; line-height: 16px; color: var(--ui-agf-text); white-space: nowrap; }
.ui-agf__status[data-status="running"] { background: var(--ui-agf-brand-bg); color: var(--ui-agf-brand-fg); }
.ui-agf__status[data-status="waiting"] { background: var(--ui-agf-warn-bg); color: var(--ui-agf-warn-fg); }
.ui-agf__status[data-status="done"] { background: var(--ui-agf-ok-bg); color: var(--ui-agf-ok-fg); }
.ui-agf__status[data-status="failed"] { background: var(--ui-agf-danger-bg); color: var(--ui-agf-danger-fg); }
.ui-agf__spin { animation: ui-agf-spin 900ms linear infinite; }
/* Task line */
.ui-agf__task { display: flex; align-items: center; gap: 6px; min-width: 0; font-size: 12.5px; line-height: 17px; color: var(--ui-agf-text); }
.ui-agf__task-text { flex: 1; min-width: 0; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
/* Branch footer */
.ui-agf__meta { display: flex; align-items: center; gap: 8px; min-height: 30px; padding: 0 4px 0 8px; }
/* Connectors draw out from the parent. */
.ui-agf__link { fill: none; stroke: var(--ui-agf-link); stroke-width: 1.75; stroke-linecap: round; stroke-dasharray: 1 1; stroke-dashoffset: 1; animation: ui-agf-draw 420ms var(--ui-agf-ease) both; transition: stroke 240ms ease; }
.ui-agf__link[data-muted] { stroke: var(--ui-agf-link-muted); }
.ui-agf__dot { fill: var(--ui-agf-dot); stroke: var(--ui-agf-link); stroke-width: 1.75; animation: ui-agf-fade-in 200ms ease both; transition: stroke 240ms ease; }
.ui-agf__dot[data-muted] { stroke: var(--ui-agf-link-muted); }

@keyframes ui-agf-draw { to { stroke-dashoffset: 0; } }
@keyframes ui-agf-rise { from { opacity: 0; transform: translateX(-8px) scale(0.98); } }
@keyframes ui-agf-open { from { grid-template-rows: 0fr; } }
@keyframes ui-agf-fade-in { from { opacity: 0; } }
@keyframes ui-agf-spin { to { transform: rotate(360deg); } }

@media (prefers-reduced-motion: reduce) {
  .ui-agf *, .ui-agf *::before, .ui-agf *::after { animation: none !important; transition: none !important; }
  .ui-agf__link { stroke-dashoffset: 0; }
}

/* Dark mode: follows a .dark class or data-theme="dark" on any ancestor, e.g. <html> */
:where(.dark, [data-theme="dark"]) .ui-agf {
  --ui-agf-tray: var(--aui-subtle, #19191c);
  --ui-agf-card: #232326;
  --ui-agf-dot: #111113;
  --ui-agf-ink: var(--aui-ink, #ededed);
  --ui-agf-text: var(--aui-muted, #a1a1a6);
  --ui-agf-muted: var(--aui-muted, #7c7c82);
  --ui-agf-line: var(--aui-border, #2a2a2e);
  --ui-agf-chip: var(--aui-subtle, #26262a);
  --ui-agf-link: var(--aui-info, #4fb0fe);
  --ui-agf-link-muted: #3a3a40;
  --ui-agf-brand-bg: #16243f;
  --ui-agf-brand-fg: #8ab4ff;
  --ui-agf-ok-bg: #123020;
  --ui-agf-ok-fg: var(--aui-green, #5fc88a);
  --ui-agf-warn-bg: #3a2610;
  --ui-agf-warn-fg: var(--aui-warning, #ffb35c);
  --ui-agf-danger-bg: #3b1c14;
  --ui-agf-danger-fg: var(--aui-danger, #ff8a7a);
  --ui-agf-focus: var(--aui-focus, rgba(77, 141, 255, 0.8));
  --ui-agf-lift: 0 0 0 1px var(--aui-border-strong, #34343a), 0 4px 12px -4px rgba(0, 0, 0, 0.5);
}
`;
