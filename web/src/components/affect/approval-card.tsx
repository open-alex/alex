/* affectUI Pro – licensed under https://www.affectui.com/license, not under this project's open-source license. Don't copy it out of this project. */
/* affectUI Pro · https://www.affectui.com/components/approval-card
 * Adapted for Alex. The host supplies localized text and the request itself, and the
 * Hub alone decides. Nothing here runs out, answers by itself or listens for keys, and
 * a settled card keeps its height: the rows below must not slide under the pointer. */
"use client";

import { useId, useLayoutEffect, useRef, type ComponentPropsWithRef, type ReactNode } from "react";

export type ApprovalAction = {
  label: string;
  /** On its way: a spinner over the label. */
  busy?: boolean;
  /** Takes no press for now. The button keeps the focus. */
  locked?: boolean;
  /** Cannot be chosen at all. */
  disabled?: boolean;
  onClick: () => void;
};

export type ApprovalCardProps = Omit<ComponentPropsWithRef<"article">, "title"> & {
  title: ReactNode;
  /** One line of context below the title */
  description?: ReactNode;
  /** What kind of step it is */
  kind?: string;
  /** What to look at twice */
  flags?: string[];
  /** Where it runs and since when, right below the title */
  meta?: ReactNode;
  /** No frame of its own: the list around it has one, and lines keep the rows apart */
  plain?: boolean;
  /** Only the request and the buttons: the card it opens in has said the rest */
  bare?: boolean;
  /** What is to be approved */
  children?: ReactNode;
  /** Beside the buttons */
  note?: ReactNode;
  approve: ApprovalAction;
  deny: ApprovalAction;
  /** Said over the buttons for a moment */
  hint?: ReactNode;
  /** Stands where the buttons were */
  settled?: { status: "approved" | "denied"; label: string };
};

export function ApprovalCard({ title, description, kind, flags, meta, plain, bare, children, note, approve, deny, hint, settled, className, ...rest }: ApprovalCardProps) {
  const id = useId();
  const result = useRef<HTMLSpanElement>(null);
  // The pressed button is gone, the focus stays in the card.
  useLayoutEffect(() => {
    if (settled && result.current?.parentElement?.contains(document.activeElement)) result.current.focus({ preventScroll: true });
  }, [settled?.status]);

  const button = (action: ApprovalAction, primary: boolean) => (
    <button
      type="button"
      className={"ui-ap__btn " + (primary ? "ui-ap__btn--primary" : "ui-ap__btn--quiet")}
      data-approve={primary || undefined}
      disabled={action.disabled}
      aria-disabled={action.locked || undefined}
      aria-busy={action.busy || undefined}
      onClick={() => !action.locked && action.onClick()}
    >
      <span>{action.label}</span>
      {action.busy && <svg className="ui-ap__spinner" viewBox="0 0 16 16" aria-hidden="true"><circle cx="8" cy="8" r="6" /></svg>}
    </button>
  );

  const tags = (kind || !!flags?.length) && (
    <div className="ui-ap__tags">
      {kind && <span className="ui-ap__tag">{kind}</span>}
      {flags?.map((flag) => <span key={flag} className="ui-ap__tag" data-flag>{flag}</span>)}
    </div>
  );
  const Box = bare ? "div" : "article";

  return (
    <Box role={bare ? "group" : undefined} aria-labelledby={rest["aria-label"] ? undefined : id} {...rest as ComponentPropsWithRef<"div">} className={["ui-ap", className].filter(Boolean).join(" ")} data-status={settled?.status ?? "pending"} data-plain={plain || undefined} data-bare={bare || undefined}>
      <style href="ui-approval-card" precedence="default">{css}</style>
      {bare ? tags : <div className="ui-ap__head">
        <span className="ui-ap__icon" aria-hidden="true">
          <svg viewBox="0 0 24 24">
            <path d="M12 3 5 5.8v5.4c0 4.3 2.9 8.2 7 9.8 4.1-1.6 7-5.5 7-9.8V5.8L12 3Z" />
            <path d="m9.2 12.2 2 2 3.8-4" />
          </svg>
        </span>
        <div className="ui-ap__titles">
          <h3 className="ui-ap__title" dir="auto" id={id}>{title}</h3>
          {meta && <p className="ui-ap__desc">{meta}</p>}
          {description && <p className="ui-ap__desc" dir="auto">{description}</p>}
        </div>
        {tags}
      </div>}
      {children}
      <div className="ui-ap__foot">
        {note && <div className="ui-ap__note">{note}</div>}
        <div className="ui-ap__actions" data-choices>
          {button(approve, true)}
          {button(deny, false)}
          {hint && !settled && <span role="status" data-early className="ui-ap__hint">{hint}</span>}
          {settled && (
            <span ref={result} tabIndex={-1} className="ui-ap__result">
              <span className="ui-ap__mark" aria-hidden="true">
                <svg viewBox="0 0 16 16">
                  <path d={settled.status === "approved" ? "M4.2 8.4 6.9 11 11.8 5.6" : "M5.2 5.2 10.8 10.8M10.8 5.2 5.2 10.8"} pathLength={1} />
                </svg>
              </span>
              {settled.label}
            </span>
          )}
        </div>
      </div>
    </Box>
  );
}

const css = /* css */ `
.ui-ap {
  --ui-ap-hover: color-mix(in srgb, var(--aui-ink) 8%, transparent);
  --ui-ap-scale: var(--type-scale-text, 1);
  position: relative;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 12px;
  box-sizing: border-box;
  width: 100%;
  min-width: 0;
  container-type: inline-size;
  padding: 14px;
  border-radius: var(--aui-radius-lg);
  background: var(--aui-surface);
  box-shadow: var(--aui-shadow-card);
  color: var(--aui-muted);
  font-family: var(--aui-font);
  font-size: calc(13px * var(--ui-ap-scale));
  line-height: 1.45;
  text-align: start;
  outline: none;
}
.ui-ap *, .ui-ap *::before, .ui-ap *::after { box-sizing: border-box; }
.ui-ap:focus-visible { outline: 2px solid var(--aui-focus); outline-offset: 2px; }

.ui-ap[data-bare] { padding: 0; border-radius: 0; background: none; box-shadow: none; }
.ui-ap[data-bare] > .ui-ap__tags { justify-content: flex-start; padding-top: 0; }
.ui-ap[data-plain] { padding: 12px 8px; border-radius: 0; background: none; box-shadow: none; }

.ui-ap__head {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) fit-content(45%);
  align-items: start;
  gap: 8px 12px;
}
.ui-ap__icon {
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  border-radius: 9px;
  background: var(--aui-warning-soft);
  color: var(--aui-warning);
}
.ui-ap__icon svg {
  width: 16px;
  height: 16px;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.7;
  stroke-linecap: round;
  stroke-linejoin: round;
}
.ui-ap__titles { min-width: 0; padding-top: 5px; }
/* The whole of it: this is what gets approved */
.ui-ap__title {
  margin: 0;
  color: var(--aui-ink);
  font-size: calc(14px * var(--ui-ap-scale));
  font-weight: 550;
  line-height: 1.45;
  overflow-wrap: anywhere;
}
.ui-ap__title a { color: inherit; text-decoration: none; }
.ui-ap__title a:hover { text-decoration: underline; text-underline-offset: 2px; }
.ui-ap__desc {
  margin: 2px 0 0;
  font-size: calc(12px * var(--ui-ap-scale));
  overflow-wrap: anywhere;
}
.ui-ap a:focus-visible, .ui-ap__btn:focus-visible {
  outline: 2px solid var(--aui-focus);
  outline-offset: 2px;
  border-radius: var(--aui-radius-sm);
}
.ui-ap__tags { display: flex; flex-wrap: wrap; justify-content: flex-end; gap: 4px; padding-top: 5px; }
.ui-ap__tag {
  padding: 2px 8px;
  border-radius: 999px;
  background: var(--ui-ap-hover);
  color: var(--aui-muted);
  font-size: calc(12px * var(--ui-ap-scale));
  font-weight: 500;
  line-height: 1.4;
}
.ui-ap__tag[data-flag] { background: var(--aui-warning-soft); color: var(--aui-warning); }

.ui-ap__foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 16px;
}
.ui-ap__note {
  flex: 1 1 0;
  min-width: 0;
  font-size: calc(12px * var(--ui-ap-scale));
  overflow-wrap: anywhere;
}
/* Both take effect at one press, so they stand apart */
.ui-ap__actions { position: relative; display: flex; flex: none; gap: 16px; margin-inline-start: auto; }
.ui-ap__btn {
  position: relative;
  min-width: 68px;
  min-height: 34px;
  padding: 0 14px;
  border: 0;
  border-radius: var(--aui-radius-sm);
  font: inherit;
  font-weight: 500;
  text-align: center;
  white-space: nowrap;
  cursor: pointer;
  -webkit-tap-highlight-color: transparent;
  transition: background-color 160ms ease, transform 160ms var(--aui-ease), opacity 160ms ease;
}
.ui-ap__btn:active:not(:disabled, [aria-disabled="true"]) { transform: scale(0.97); }
.ui-ap__btn--primary { background: var(--aui-primary); color: var(--aui-on-primary); }
.ui-ap__btn--quiet { background: var(--ui-ap-hover); color: var(--aui-ink); }
@media (hover: hover) {
  .ui-ap__btn--primary:hover:not(:disabled, [aria-disabled="true"]) { background: var(--aui-primary-hover); }
  .ui-ap__btn--quiet:hover:not(:disabled, [aria-disabled="true"]) { background: color-mix(in srgb, var(--aui-ink) 14%, transparent); }
}
.ui-ap__btn:disabled, .ui-ap__btn[aria-disabled="true"]:not([aria-busy="true"]) { opacity: 0.45; cursor: default; }
.ui-ap__btn[aria-busy="true"] { cursor: progress; }
.ui-ap__btn[aria-busy="true"] > span { opacity: 0; }
/* Over the label, so that neither button moves */
.ui-ap__spinner {
  position: absolute;
  inset: 0;
  width: 16px;
  height: 16px;
  margin: auto;
  fill: none;
  stroke: currentColor;
  stroke-width: 1.8;
  stroke-linecap: round;
  stroke-dasharray: 26 38;
  animation: ui-ap-spin 800ms linear infinite;
}
.ui-ap__hint {
  position: absolute;
  right: 0;
  bottom: 100%;
  z-index: 1;
  width: max-content;
  max-width: min(280px, 80cqw);
  margin-bottom: 8px;
  padding: 5px 9px;
  border-radius: var(--aui-radius-sm);
  background: var(--aui-overlay);
  box-shadow: var(--aui-shadow-popover);
  color: var(--aui-warning);
  font-size: calc(12px * var(--ui-ap-scale));
  pointer-events: none;
}

/* Settled: the buttons keep their place, the outcome is written over them */
.ui-ap:not([data-status="pending"]) .ui-ap__btn { visibility: hidden; }
.ui-ap__result {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  color: var(--aui-ink);
  font-weight: 500;
  white-space: nowrap;
  outline: none;
  animation: ui-ap-in 320ms var(--aui-ease) both;
}
.ui-ap__mark {
  display: grid;
  flex: none;
  place-items: center;
  width: 22px;
  height: 22px;
  border-radius: 50%;
  background: var(--aui-success-soft);
  color: var(--aui-success);
}
.ui-ap[data-status="denied"] .ui-ap__mark { background: var(--ui-ap-hover); color: var(--aui-muted); }
.ui-ap__mark svg { width: 14px; height: 14px; fill: none; stroke: currentColor; stroke-width: 1.9; stroke-linecap: round; stroke-linejoin: round; }
.ui-ap__mark path { stroke-dasharray: 1; animation: ui-ap-draw 420ms var(--aui-ease) 100ms both; }

@container (max-width: 460px) {
  .ui-ap__head { grid-template-columns: auto minmax(0, 1fr); }
  .ui-ap__tags { grid-column: 1 / -1; justify-content: flex-start; padding-top: 0; }
  .ui-ap__note { flex-basis: 100%; }
  .ui-ap__actions { flex: 1 1 100%; }
  .ui-ap__btn { flex: 1 1 0; }
  .ui-ap__result { justify-content: center; }
}
@media (pointer: coarse), (max-width: 767px) { .ui-ap__btn { min-height: 40px; } }

@keyframes ui-ap-in { from { opacity: 0; transform: translateY(3px); } }
@keyframes ui-ap-draw { from { stroke-dashoffset: 1; } to { stroke-dashoffset: 0; } }
@keyframes ui-ap-spin { to { transform: rotate(360deg); } }
@media (prefers-reduced-motion: reduce) {
  .ui-ap__btn { transition: none; }
  .ui-ap__btn:active { transform: none !important; }
  .ui-ap__result, .ui-ap__mark path { animation: none; }
  .ui-ap__spinner { animation-duration: 1.6s; }
}
:root.reduce-motion .ui-ap__btn { transition: none; transform: none !important; }
:root.reduce-motion :is(.ui-ap__result, .ui-ap__mark path) { animation: none; }
:root.reduce-motion .ui-ap__spinner { animation-duration: 1.6s; }
@media (forced-colors: active) {
  .ui-ap:not([data-plain], [data-bare]), .ui-ap__btn { border: 1px solid CanvasText; }
}
`;
