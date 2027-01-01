/* affectUI Pro – licensed under https://www.affectui.com/license, not under this project's open-source license. Don't copy it out of this project. */
/* affectUI Pro · https://www.affectui.com/components/model-picker
 * Adapted for Alex. The host filters the models, words the rows and keeps the
 * choice. The look's Menu places the panel (a sheet on the phone), closes it and
 * returns the focus. Ratings, prices, first-token times and the switches for
 * thinking and web search are gone: no device reports them.
 * This component is part of the licensed app. */
"use client";

import { memo, useCallback, useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { t } from "@lingui/core/macro";

export type PickerModel = {
  /** Empty for the executor's own default. */
  id: string;
  name: string;
  /** One line under the name. The tray shows all of it. */
  description?: string;
  /** The account was refused this one last time. It can still be picked. */
  warn?: boolean;
};

export type ModelPickerProps = {
  models: PickerModel[];
  /** The chosen id. One that is not in the list ticks no row. */
  value: string;
  /** Also for the row that is chosen already. */
  onPick: (id: string) => void;
  search: string;
  onSearch: (text: string) => void;
  /** The row Enter takes before the arrows or the pointer choose another. Without one Enter does nothing. */
  suggested?: string;
  /** Said when what was typed cannot be used. */
  notice?: string;
  /** What this model accepts. "" is its default. None: it is not chosen here. */
  efforts: { id: string; label: string }[];
  effort: string;
  onEffort: (id: string) => void;
  /** Where the list comes from, on the tray while the row has no description. */
  source: string;
  /** Start in the search field. On the phone that would bring up the keyboard. */
  typeFirst: boolean;
  /** Rows under the effort. */
  children?: ReactNode;
};

/**
 * Text that changes without a jump: the old line stays for a moment and fades out underneath while the new one fades in.
 * Quick changes just retarget – nothing piles up.
 */
function Swap({ id, children }: { id: string; children: ReactNode }) {
  type Line = { id: string; node: ReactNode };
  const last = useRef<Line>({ id, node: children });
  const [shownId, setShownId] = useState(id);
  const [out, setOut] = useState<Line | null>(null);
  if (shownId !== id) {
    setShownId(id);
    setOut(last.current);
  }
  last.current = { id, node: children };
  useEffect(() => {
    if (!out) return;
    const timer = window.setTimeout(() => setOut(null), 260);
    return () => window.clearTimeout(timer);
  }, [out]);
  return (
    <span className="ui-mdp__swap">
      {out && (
        <span key={`out-${out.id}`} className="ui-mdp__swap-item" data-out="" aria-hidden="true">
          {out.node}
        </span>
      )}
      <span key={id} className="ui-mdp__swap-item" dir="auto">
        {children}
      </span>
    </span>
  );
}

const line = { stroke: "currentColor", strokeWidth: 1.4, strokeLinecap: "round", strokeLinejoin: "round" } as const;
const CheckIcon = () => (
  <svg className="ui-mdp__check" width="14" height="14" viewBox="0 0 14 14" fill="none" aria-hidden="true">
    <path d="m3.4 7.3 2.4 2.4 4.8-5.2" {...line} strokeWidth={1.6} />
  </svg>
);

type OptionProps = {
  model: PickerModel;
  optionId: string;
  selected: boolean;
  active: boolean;
  onPoint: (id: string) => void;
  onPick: (id: string) => void;
};

/** One model row – memoized, so pointing at a row in a long list stays quick */
const Option = memo(function Option({ model: m, optionId, selected, active, onPoint, onPick }: OptionProps) {
  return (
    <div
      id={optionId}
      role="option"
      aria-selected={selected}
      aria-labelledby={`${optionId}-name`}
      aria-describedby={m.description ? `${optionId}-desc` : undefined}
      className="ui-mdp__option"
      data-active={active ? "" : undefined}
      // Not on enter: the list also scrolls under a pointer that stays where it is
      onPointerMove={(e) => e.pointerType === "mouse" && !active && onPoint(m.id)}
      onClick={() => onPick(m.id)}
    >
      <span className="ui-mdp__text">
        <span id={`${optionId}-name`} className="ui-mdp__title-name" dir="auto" title={m.name}>{m.name}</span>
        {m.description && <span id={`${optionId}-desc`} className="ui-mdp__desc" dir="auto" data-warn={m.warn ? "" : undefined}>{m.description}</span>}
      </span>
      {selected && <CheckIcon />}
    </div>
  );
});

export function ModelPicker({ models, value, onPick, search, onSearch, suggested, notice, efforts, effort, onEffort, source, typeFirst, children }: ModelPickerProps) {
  const uid = useId();
  const listRef = useRef<HTMLDivElement>(null);
  const effortRef = useRef<HTMLDivElement>(null);

  /** The row the arrows or the pointer went to. By id, the list can change while it is open. */
  const [moved, setMoved] = useState<string>();
  const at = models.findIndex((m) => m.id === moved);
  const active = at >= 0 ? at : models.findIndex((m) => m.id === suggested);
  const lit = models[active];

  // The rows get stable handlers, so pointing at one row re-renders only the rows that change
  const latest = useRef(onPick);
  latest.current = onPick;
  const pick = useCallback((id: string) => latest.current(id), []);

  // A long list scrolls – the row the arrows are on stays in view
  useEffect(() => {
    const list = listRef.current;
    const row = list?.children[active] as HTMLElement | undefined;
    if (!list || !row) return;
    if (row.offsetTop < list.scrollTop) list.scrollTop = row.offsetTop;
    else if (row.offsetTop + row.offsetHeight > list.scrollTop + list.clientHeight)
      list.scrollTop = row.offsetTop + row.offsetHeight - list.clientHeight;
  }, [active, models.length]);

  /* ---------- Keyboard ---------- */

  const onListKey = (e: KeyboardEvent) => {
    // Enter and the arrows belong to the input method while it is composing
    if (e.nativeEvent.isComposing) return;
    const n = models.length;
    const typing = e.target instanceof HTMLInputElement;
    const move = (to: number) => n && setMoved(models[((to % n) + n) % n]!.id);
    if (e.key === "ArrowDown") move(active + 1);
    else if (e.key === "ArrowUp") move(active < 0 ? n - 1 : active - 1);
    else if (e.key === "Home" && !typing) move(0);
    else if (e.key === "End" && !typing) move(n - 1);
    else if (e.key === "Enter" || (e.key === " " && !typing)) lit && onPick(lit.id);
    else return;
    e.preventDefault();
    e.stopPropagation();
  };
  const onEffortKey = (e: KeyboardEvent) => {
    const step = e.key === "ArrowRight" || e.key === "ArrowDown" ? 1 : e.key === "ArrowLeft" || e.key === "ArrowUp" ? -1 : 0;
    if (!step) return;
    e.preventDefault();
    e.stopPropagation();
    const from = efforts.findIndex((x) => x.id === effort);
    const to = from < 0 ? 0 : (from + step + efforts.length) % efforts.length;
    onEffort(efforts[to]!.id);
    effortRef.current?.querySelectorAll<HTMLElement>("[role=radio]")[to]?.focus();
  };

  // Ids by position – a model id may hold spaces or slashes, which an element id can't
  const activeId = lit ? `${uid}-opt-${active}` : undefined;
  const caption = lit?.description || source;

  return (
    <div className="ui-mdp" data-model-picker>
      <style href="ui-model-picker" precedence="default">
        {css}
      </style>

      <div className="ui-mdp__seek">
        <input
          type="text"
          role="combobox"
          aria-label={t`搜索模型`}
          aria-expanded="true"
          aria-autocomplete="list"
          aria-controls={`${uid}-list`}
          aria-activedescendant={activeId}
          data-first={typeFirst ? "" : undefined}
          placeholder={t`搜索模型或输入自定义 ID…`}
          autoComplete="off"
          autoCapitalize="off"
          spellCheck={false}
          value={search}
          onChange={(e) => {
            setMoved(undefined);
            onSearch(e.target.value);
          }}
          onKeyDown={onListKey}
        />
      </div>

      {notice && <p className="ui-mdp__empty" role="status">{notice}</p>}
      {!models.length && !notice && <p className="ui-mdp__empty" role="status">{t`没有可选的模型`}</p>}
      <div
        ref={listRef}
        id={`${uid}-list`}
        className="ui-mdp__list"
        role="listbox"
        aria-label={t`模型`}
        tabIndex={typeFirst ? -1 : 0}
        data-first={typeFirst ? undefined : ""}
        aria-activedescendant={activeId}
        onKeyDown={onListKey}
        onPointerLeave={(e) => e.pointerType === "mouse" && setMoved(undefined)}
      >
        {models.map((m, i) => (
          <Option key={m.id} model={m} optionId={`${uid}-opt-${i}`} selected={m.id === value} active={i === active} onPoint={setMoved} onPick={pick} />
        ))}
      </div>

      {(efforts.length > 0 || !!children) && <div className="ui-mdp__settings">
        {efforts.length > 0 && <div className="ui-mdp__effort">
          <span className="ui-mdp__effort-label" id={`${uid}-effort`}>{t`思考强度`}</span>
          <div ref={effortRef} className="ui-mdp__segmented" role="radiogroup" aria-labelledby={`${uid}-effort`} onKeyDown={onEffortKey}>
            {efforts.map((x, i) => {
              const on = x.id === effort;
              return (
                <button key={x.id} type="button" role="radio" aria-checked={on} tabIndex={on || (i === 0 && !efforts.some((e) => e.id === effort)) ? 0 : -1} className="ui-mdp__seg-btn" onClick={() => onEffort(x.id)}>
                  {x.label}
                </button>
              );
            })}
          </div>
        </div>}
        {children}
      </div>}

      {/* The tray: all that is known about the row you are on */}
      <div className="ui-mdp__foot" aria-hidden="true">
        <span className="ui-mdp__caption"><Swap id={caption}>{caption}</Swap></span>
        <span className="ui-mdp__keys"><kbd>↑↓</kbd><kbd>↵</kbd></span>
      </div>
    </div>
  );
}

const css = /* css */ `
.ui-mdp {
  --ui-mdp-ease: cubic-bezier(0.32, 0.72, 0.24, 1);
  min-width: 0;
  min-height: 0;
  font-family: var(--aui-font);
  font-size: 13px;
  line-height: 20px;
  color: var(--aui-ink);
  text-align: left;
}
.ui-mdp *, .ui-mdp *::before, .ui-mdp *::after { box-sizing: border-box; }
.ui-mdp svg { display: block; flex: none; }
/* Near the top of the window the list gives way, the effort and the tray stay in sight */
:has(> .ui-mdp) { display: flex; flex-direction: column; }
.ui-mdp { display: flex; flex-direction: column; }
.ui-mdp > * { flex: none; }

/* ----- Search ----- */
.ui-mdp__seek { padding: 0 2px 6px; }
.ui-mdp__seek input { width: 100%; height: 34px; margin: 0; padding: 0 10px; border: 0; border-radius: var(--aui-radius-sm); background: var(--aui-subtle); box-shadow: inset 0 0 0 1px var(--aui-border); font: inherit; color: var(--aui-ink); outline: none; transition: box-shadow 160ms ease; }
.ui-mdp__seek input::placeholder { color: var(--aui-muted); opacity: 1; }
.ui-mdp__seek input:focus-visible { box-shadow: inset 0 0 0 1.5px var(--aui-focus); }

/* ----- Rows ----- */
.ui-mdp > .ui-mdp__list { flex: 0 1 auto; min-height: 0; }
.ui-mdp__list { display: grid; grid-auto-rows: max-content; align-content: start; gap: 1px; border-radius: var(--aui-radius-sm); position: relative; max-height: min(300px, 38vh); overflow-y: auto; overscroll-behavior: contain; outline: none; }
.ui-mdp__empty { margin: 0; padding: 10px; font-size: 12px; line-height: 17px; color: var(--aui-muted); }
.ui-mdp__option { display: flex; align-items: center; gap: 10px; min-height: 36px; min-width: 0; padding: 6px 10px; border-radius: var(--aui-radius-sm); cursor: pointer; transition: background-color 160ms ease; -webkit-tap-highlight-color: transparent; }
.ui-mdp__option[data-active] { background: var(--aui-subtle); }
.ui-mdp__list:focus-visible .ui-mdp__option[data-active], .ui-mdp__seek:has(input:focus-visible) ~ .ui-mdp__list .ui-mdp__option[data-active] { box-shadow: inset 0 0 0 1px var(--aui-border-strong); }
.ui-mdp__text { display: grid; flex: 1; min-width: 0; }
.ui-mdp__title-name { min-width: 0; overflow: hidden; font-weight: 500; white-space: nowrap; text-overflow: ellipsis; }
.ui-mdp__check { color: var(--aui-ink); animation: ui-mdp-pop 320ms var(--ui-mdp-ease) both; }
.ui-mdp__desc { overflow: hidden; font-size: 12px; line-height: 17px; color: var(--aui-muted); white-space: nowrap; text-overflow: ellipsis; }
.ui-mdp__desc[data-warn] { color: var(--aui-warning); }

/* ----- Effort: as many as the model has, on more than one line when they do not fit ----- */
.ui-mdp__settings { margin-top: 6px; padding-top: 6px; border-top: 1px solid var(--aui-border); }
.ui-mdp__effort { display: grid; gap: 4px; padding: 2px 2px 6px; }
.ui-mdp__effort-label { padding: 0 8px; font-size: 12px; color: var(--aui-muted); }
.ui-mdp__segmented { display: flex; flex-wrap: wrap; gap: 2px; padding: 2px; border-radius: calc(var(--aui-radius) - 1px); background: var(--aui-subtle); box-shadow: inset 0 0 0 1px var(--aui-border); }
.ui-mdp__seg-btn { flex: 1 0 auto; min-width: 36px; height: 26px; margin: 0; padding: 0 6px; border: 0; border-radius: calc(var(--aui-radius) - 3px); background: none; font: inherit; font-size: 12px; font-weight: 500; color: var(--aui-muted); text-align: center; white-space: nowrap; cursor: pointer; transition: color 200ms ease, background-color 200ms ease, box-shadow 200ms ease; -webkit-tap-highlight-color: transparent; }
.ui-mdp__seg-btn[aria-checked="true"] { background: var(--aui-surface); box-shadow: 0 0 0 1px var(--aui-border-strong); color: var(--aui-ink); }
@media (hover: hover) and (pointer: fine) { .ui-mdp__seg-btn:hover { color: var(--aui-ink); } }
.ui-mdp__seg-btn:focus-visible { outline: 2px solid var(--aui-focus); outline-offset: 1px; }

/* ----- Tray ----- */
.ui-mdp__foot { display: flex; align-items: center; gap: 8px; min-height: 34px; padding: 6px 8px 2px 10px; }
.ui-mdp__caption { flex: 1; min-width: 0; overflow: hidden; font-size: 12px; line-height: 17px; color: var(--aui-muted); }
.ui-mdp__swap { display: grid; min-width: 0; }
/* The caption may take two lines */
.ui-mdp__swap-item { grid-area: 1 / 1; display: -webkit-box; min-width: 0; overflow: hidden; overflow-wrap: anywhere; -webkit-line-clamp: 2; -webkit-box-orient: vertical; animation: ui-mdp-swap-in 320ms ease both; }
.ui-mdp__swap-item[data-out] { animation: ui-mdp-swap-out 220ms ease both; }
.ui-mdp__keys { display: flex; flex: none; gap: 3px; }
.ui-mdp__keys kbd { display: grid; place-items: center; min-width: 20px; height: 18px; padding: 0 4px; border-radius: calc(var(--aui-radius-sm) - 2px); background: var(--aui-surface); box-shadow: 0 0 0 1px var(--aui-border); font-family: inherit; font-size: 10.5px; line-height: 1; color: var(--aui-muted); }

@keyframes ui-mdp-swap-in { from { opacity: 0; filter: blur(2px); } }
@keyframes ui-mdp-swap-out { from { opacity: 1; } to { opacity: 0; filter: blur(2px); } }
@keyframes ui-mdp-pop { from { opacity: 0; transform: scale(0.6); } }

/* A very low window scrolls as a whole instead of losing the list */
@media (max-height: 560px) { .ui-mdp { flex: none; } .ui-mdp > .ui-mdp__list { flex: none; max-height: 132px; } }

@media (pointer: coarse) {
  /* Below 16px iOS zooms the page in */
  .ui-mdp__seek input { height: 42px; font-size: 16px; }
  .ui-mdp__option { min-height: 46px; }
  .ui-mdp__seg-btn { height: 38px; min-width: 44px; font-size: 13px; }
  .ui-mdp__keys { display: none; }
}

@media (prefers-reduced-motion: reduce) {
  .ui-mdp *, .ui-mdp *::before, .ui-mdp *::after { animation: none !important; transition: none !important; }
  .ui-mdp__swap-item[data-out] { display: none; }
}
`;
