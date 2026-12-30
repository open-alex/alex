/* affectUI Pro – licensed under https://www.affectui.com/license, not under this project's open-source license. Don't copy it out of this project. */
/* affectUI Pro · https://www.affectui.com/components/agent-inbox
 * Adapted for Alex. The host supplies the rows, the localized words and the
 * actions. Only the lane of what needs the owner is kept: no board, no other
 * lanes, no local decisions, no tool or source counts. Cards open on their own,
 * so opening one never pulls another from under the pointer. */
"use client";

import { useId, useRef, type HTMLAttributes, type KeyboardEvent, type ReactNode } from "react";

export type AgentInboxStatus = "waiting" | "failed";

export type AgentInboxProps = Omit<HTMLAttributes<HTMLElement>, "title"> & {
  title: string;
  count: number;
  /** The cards, and whatever the host says above or below them */
  children: ReactNode;
};

export type AgentInboxCardProps = Omit<HTMLAttributes<HTMLElement>, "title"> & {
  title: string;
  /** What it is about or where it stands. Two lines while the card is shut. */
  description?: ReactNode;
  /** The open card says it in full elsewhere */
  brief?: boolean;
  status: AgentInboxStatus;
  /** The state in a word, when the description does not say it already */
  word?: string;
  time?: ReactNode;
  /** Where it comes from, opposite the state */
  meta?: ReactNode;
  /** Must be seen even while the card is shut */
  notice?: ReactNode;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Details and actions, reachable only while the card is open */
  children: ReactNode;
};

/* ---------- Icons ---------- */

/** The agent's mark – a small four-point spark, colored by state */
const Spark = () => (
  <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true">
    <path d="M7 1.2c.4 2.9 1.9 4.4 4.8 4.8-2.9.4-4.4 1.9-4.8 4.8C6.6 7.9 5.1 6.4 2.2 6 5.1 5.6 6.6 4.1 7 1.2Z" fill="currentColor" />
    <circle cx="11.6" cy="11.4" r="1.1" fill="currentColor" opacity="0.55" />
  </svg>
);
const StateIcon = ({ status }: { status: AgentInboxStatus }) => (
  <svg className="ui-ai__state-icon" width="12" height="12" viewBox="0 0 12 12" aria-hidden="true">
    {status === "waiting" && <path d="M6 1.6 11 10.2H1L6 1.6Z" fill="currentColor" />}
    {status === "failed" && (
      <>
        <circle cx="6" cy="6" r="4.8" fill="currentColor" />
        <path className="ui-ai__state-mark" d="M6 3.6v2.8M6 8.3v.1" strokeWidth="1.5" strokeLinecap="round" />
      </>
    )}
  </svg>
);
const Chevron = () => (
  <svg className="ui-ai__chevron" width="12" height="12" viewBox="0 0 12 12" aria-hidden="true">
    <path d="m3 4.6 3 3 3-3" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
  </svg>
);

export function AgentInbox({ title, count, children, className, ...rest }: AgentInboxProps) {
  return (
    <section {...rest} className={["ui-ai", className].filter(Boolean).join(" ")} aria-label={title}>
      <style href="ui-agent-inbox" precedence="default">{css}</style>
      <header className="ui-ai__lane-head" data-bar={count ? "owner" : undefined}>
        <span className="ui-ai__lane-spark" data-idle={count ? undefined : ""}><Spark /></span>
        <span className="ui-ai__lane-name">{title}</span>
        {" "}{count > 0 && <span className="ui-ai__count">{count}</span>}
      </header>
      {children}
    </section>
  );
}

export function AgentInboxCard({ title, description, brief, status, word, time, meta, notice, open, onOpenChange, children, className, ...rest }: AgentInboxCardProps) {
  const panel = useId();
  const main = useRef<HTMLButtonElement>(null);
  // Escape only folds the card, and only then keeps the key from what is around it.
  const onKeyDown = (e: KeyboardEvent) => {
    if (e.key !== "Escape" || !open || e.nativeEvent.isComposing) return;
    e.preventDefault();
    e.stopPropagation();
    main.current?.focus({ preventScroll: true });
    onOpenChange(false);
  };
  return (
    <article {...rest} className={["ui-ai__card", className].filter(Boolean).join(" ")} data-status={status} data-open={open ? "" : undefined} onKeyDown={onKeyDown}>
      <button ref={main} type="button" className="ui-ai__card-main" aria-expanded={open} aria-controls={panel} aria-labelledby={panel + "t"} aria-describedby={`${panel}d ${panel}f`} onClick={() => onOpenChange(!open)}>
        <span className="ui-ai__title-row">
          <span className="ui-ai__spark"><Spark /></span>
          <span id={panel + "t"} className="ui-ai__title" dir="auto">{title}</span>
          <Chevron />
        </span>
        {description && !(brief && open) && <span id={panel + "d"} className="ui-ai__desc" dir="auto">{description}</span>}
        <span id={panel + "f"} className="ui-ai__foot">
          <span className="ui-ai__state">
            <StateIcon status={status} />
            {word && <span>{word}</span>}
            {word && time && <span aria-hidden="true">·</span>}
            {time}
          </span>
          {meta && <span className="ui-ai__meta">{meta}</span>}
        </span>
      </button>
      {notice && <div className="ui-ai__notice">{notice}</div>}
      <div id={panel} className="ui-ai__fold" inert={!open}>
        <div className="ui-ai__clip"><div className="ui-ai__more">{children}</div></div>
      </div>
    </article>
  );
}

const css = /* css */ `
/* Colors and motion as variables – override them on .ui-ai. They follow the host's theme through --aui-*. */
.ui-ai {
  --ui-ai-tray: var(--aui-subtle);
  --ui-ai-card: var(--aui-surface);
  --ui-ai-line: var(--aui-border);
  --ui-ai-ink: var(--aui-ink);
  --ui-ai-text: var(--aui-muted);
  --ui-ai-focus: var(--aui-focus);
  --ui-ai-ease: var(--aui-ease);
  --ui-ai-size: 13.5px;
  --ui-ai-small: 12px;
  box-sizing: border-box;
  width: 100%;
  min-width: 0;
  padding: 4px;
  border-radius: var(--aui-radius-lg);
  background: var(--ui-ai-tray);
  box-shadow: inset 0 0 0 1px var(--ui-ai-line);
  color: var(--ui-ai-text);
  text-align: left;
}
.ui-ai *, .ui-ai *::before, .ui-ai *::after { box-sizing: border-box; }
.ui-ai__lane-head svg, .ui-ai__card-main svg { display: block; flex: none; }

/* ----- Heading on the tray, cards below ----- */
.ui-ai__lane-head { display: flex; align-items: center; gap: 8px; min-height: 32px; padding: 0 10px; }
.ui-ai__lane-spark { display: grid; color: var(--aui-amber); }
.ui-ai__lane-spark[data-idle] { color: var(--aui-placeholder); }
.ui-ai__lane-name { font-size: var(--ui-ai-small); font-weight: 600; color: var(--ui-ai-ink); }
.ui-ai__count { display: grid; place-items: center; min-width: 20px; height: 20px; padding: 0 6px; border-radius: 999px; background: var(--ui-ai-card); box-shadow: 0 0 0 1px var(--ui-ai-line); font-size: 11.5px; font-weight: 500; font-variant-numeric: tabular-nums; }
.ui-ai__cards { display: grid; grid-template-columns: minmax(0, 1fr); gap: 4px; }

/* ----- A card ----- */
.ui-ai__card { position: relative; min-width: 0; border-radius: var(--aui-radius); background: var(--ui-ai-card); box-shadow: var(--aui-shadow-card); transition: box-shadow 200ms ease; }
.ui-ai__card:hover, .ui-ai__card[data-open] { box-shadow: var(--aui-shadow-card-hover); }
.ui-ai__card:focus { outline: none; }
.ui-ai__card:focus-visible, .ui-ai__card-main:focus-visible { outline: 2px solid var(--ui-ai-focus); outline-offset: -2px; }
.ui-ai__card-main { display: grid; grid-template-columns: minmax(0, 1fr); gap: 6px; width: 100%; margin: 0; padding: 12px; border: 0; border-radius: var(--aui-radius); background: none; font: inherit; color: inherit; text-align: start; cursor: pointer; -webkit-tap-highlight-color: transparent; }
/* Top-aligned: the spark stays on the first line when a long title wraps */
.ui-ai__title-row { display: flex; align-items: flex-start; gap: 8px; min-width: 0; }
.ui-ai__spark { display: grid; flex: none; place-items: center; width: 14px; height: 20px; color: var(--aui-amber); }
.ui-ai__card[data-status="failed"] .ui-ai__spark { color: var(--aui-red); }
/* Three lines at most – the open card shows all of it */
.ui-ai__title { display: -webkit-box; flex: 1; min-width: 0; overflow: hidden; font-size: var(--ui-ai-size); font-weight: 600; line-height: 20px; color: var(--ui-ai-ink); overflow-wrap: anywhere; -webkit-line-clamp: 3; -webkit-box-orient: vertical; }
.ui-ai__chevron { margin-top: 4px; transition: transform 200ms var(--ui-ai-ease); }
.ui-ai__card[data-open] .ui-ai__chevron { transform: rotate(180deg); }
.ui-ai__desc { display: -webkit-box; overflow: hidden; font-size: var(--ui-ai-small); line-height: 1.5; overflow-wrap: anywhere; -webkit-line-clamp: 2; -webkit-box-orient: vertical; }
.ui-ai__card[data-open] :is(.ui-ai__title, .ui-ai__desc) { -webkit-line-clamp: unset; }
.ui-ai__foot { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 6px 10px; min-width: 0; margin-top: 2px; }
/* The state: a pill on a soft tone, with its glyph */
.ui-ai__state { display: inline-flex; flex-wrap: wrap; align-items: center; gap: 0 5px; min-width: 0; min-height: 22px; padding: 2px 9px 2px 7px; border-radius: 11px; background: var(--aui-warning-soft); font-size: var(--ui-ai-small); font-weight: 500; line-height: 18px; color: var(--aui-warning); font-variant-numeric: tabular-nums; }
.ui-ai__card[data-status="failed"] .ui-ai__state { background: var(--aui-danger-soft); color: var(--aui-danger); }
.ui-ai__state-mark { stroke: var(--ui-ai-card); }
.ui-ai__meta { min-width: 0; font-size: var(--ui-ai-small); overflow-wrap: anywhere; }
.ui-ai__notice { padding: 0 12px 12px; font-size: var(--ui-ai-small); overflow-wrap: anywhere; }

/* Open: details and decisions unfold under the card's text */
.ui-ai__fold { display: grid; grid-template-columns: minmax(0, 1fr); grid-template-rows: 0fr; visibility: hidden; opacity: 0; transition: grid-template-rows 200ms var(--ui-ai-ease), opacity 160ms ease, visibility 0s 200ms; }
.ui-ai__card[data-open] .ui-ai__fold { grid-template-rows: 1fr; visibility: visible; opacity: 1; transition-delay: 0s; }
.ui-ai__clip { min-height: 0; overflow: hidden; }
.ui-ai__more { display: grid; grid-template-columns: minmax(0, 1fr); gap: 10px; margin: 0 12px; padding: 10px 0 12px; border-top: 1px solid var(--ui-ai-line); }

@media (pointer: coarse) {
  .ui-ai__card-main { min-height: 44px; }
}
@media (prefers-reduced-motion: reduce) {
  .ui-ai__card, .ui-ai__chevron, .ui-ai__fold { transition: none; }
}
.reduce-motion :is(.ui-ai__card, .ui-ai__chevron, .ui-ai__fold) { transition: none; }
`;
