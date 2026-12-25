import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useCallback, useEffect, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type MouseEvent, type ReactNode, type Ref, type RefObject } from "react";
import { flushSync } from "react-dom";
import type { TimelineAway, TimelineRow } from "@/api/client";
import { Icon } from "@/components/look/Icon";
import { usePhone } from "@/components/look/Look";
import { Reading } from "@/components/Unread";
import type { Quoted } from "@/lib/choice";
import { AnswerRow } from "./AnswerRow";
import { AwayLine, awayWords } from "./AwayLine";
import { DoingRow } from "./DoingRow";
import { left } from "./left";
import { SaidRow, Stopped } from "./SaidRow";
import { usePlace } from "./usePlace";
import { useSeeing, type useTimeline } from "./useTimeline";

const dayOf = (at: string) => new Date(at).toDateString();

function dayName(at: string) {
  const day = new Date(at);
  const today = new Date();
  if (day.toDateString() === today.toDateString()) return t`今天`;
  if (day.toDateString() === new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1).toDateString()) return t`昨天`;
  const date = day.toLocaleDateString(locale, { month: "long", day: "numeric", ...(day.getFullYear() !== today.getFullYear() && { year: "numeric" }) });
  return `${date} ${day.toLocaleDateString(locale, { weekday: "short" })}`;
}

/** 哪一轮的话和结果对得上。 */
function pairUp(rows: TimelineRow[]) {
  const first = new Map<string, string>();
  const last = new Map<string, string>();
  const settled = new Set<string>();
  /** 每条对话里他最后说的那句。 */
  const latest = new Map<string, string>();
  for (const { id, kind, turn, thread } of rows) {
    if (kind === "said") latest.set(thread.id, id);
    if (!turn) continue;
    if (kind === "said") {
      if (!first.has(turn)) first.set(turn, id);
      last.set(turn, id);
    } else settled.add(turn);
  }
  return { first, last, settled, latest };
}

const SPOKE = 60_000;
/** 气泡的底色由它算出来，见 styles/look。 */
export const tint = { "--companion-tint": "#eceff5", "--companion-tint-2": "#515b6e" } as CSSProperties;

export interface TimelineHandle {
  /** 他刚说了一句，不管正翻到哪儿，都回到最下面。 */
  toEnd: () => void;
}

/** 一条线：他在网页、域名、飞书说的话，和它们的回答，从早到晚。 */
export function Timeline({ line, onPutBack, onGoOn, onOwner, onQuote, notices, children, blank, handle }: {
  line: ReturnType<typeof useTimeline>;
  onPutBack: (row: TimelineRow) => void;
  onGoOn: (thread: string) => void;
  onOwner: () => void;
  onQuote: (it: Quoted) => void;
  /** 线上面的几条提示。 */
  notices?: ReactNode;
  /** 排在最后的：正在交出去的话、没听准的反问、打招呼。 */
  children: ReactNode;
  /** 一句都没有的时候。 */
  blank: ReactNode;
  handle: Ref<TimelineHandle>;
}) {
  const { query, rows, trim, newest } = line;
  const { hasNextPage, isFetchingNextPage, fetchNextPage } = query;
  const older = useCallback(() => {
    if (hasNextPage && !isFetchingNextPage) void fetchNextPage();
  }, [hasNextPage, isFetchingNextPage, fetchNextPage]);
  const place = usePlace(older);
  const { pane, flow, more, below, resting, toEnd, toLine } = place;
  const spoke = useRef(0);
  useImperativeHandle(handle, () => ({
    toEnd: () => {
      spoke.current = Date.now();
      toEnd(true);
    },
  }));

  const { first, last, settled, latest } = useMemo(() => pairUp(rows), [rows]);
  const lastSaid = rows.filter((r) => r.kind === "said").at(-1)?.id;
  const newestId = rows.at(-1)?.id;
  useSeeing(newestId, place.near, place.isNear);

  const away = newest?.away;
  const { row: awayAt, due, hint, toAway } = useAway({ away, line, pane, older, place, spoke });

  // 不够一屏就接着往上接，不等他去翻。
  useLayoutEffect(() => {
    if (pane.current && pane.current.scrollHeight <= pane.current.clientHeight + 600) older();
  }, [rows, older, pane]);
  useLayoutEffect(() => {
    if (resting && !due) trim();
  }, [resting, due, trim]);

  // 打开以后才来的那几行慢慢出来。他自己在这儿说的，气泡早就在那儿了；看着写出来的也早就在那儿了。
  const known = useRef<Map<string, { came: boolean; fresh: boolean }>>(undefined);
  if (query.data) {
    const was = known.current;
    const now = (known.current ??= new Map<string, { came: boolean; fresh: boolean }>());
    const last = Math.max(-1, ...rows.flatMap((r, i) => (was?.has(r.id) ? [i] : [])));
    rows.forEach((r, i) => {
      const came = !!was && i > last;
      if (!now.has(r.id)) now.set(r.id, { came, fresh: came && !left.opened.get(r.turn ?? r.id) && (r.kind !== "said" || r.from?.entry === "feishu") });
    });
  }
  left.read ??= newestId;
  const read = rows.findIndex((r) => r.id === left.read);
  const fresh = more && read >= 0 ? rows.length - 1 - read : 0;
  useLayoutEffect(() => {
    if (!below.current) left.read = newestId;
  });

  const all = useRef(rows);
  all.current = rows;
  /** 回到那一句，亮一下。引用没做完的那一轮时，记的是断之前写的那一条。 */
  const toAsked = useCallback((id: string) => {
    const at = all.current.find((r) => r.id === id || r.wrote === id);
    const found = at && toLine(at.id, "middle", true);
    if (!found) return false;
    found.classList.add("is-highlighted");
    window.setTimeout(() => found.classList.remove("is-highlighted"), 1700);
    return true;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const phone = usePhone();
  /** 手机上没有悬停，点一下气泡才出来引用、复制那几样。 */
  const reveal = (e: MouseEvent) => {
    const on = e.target as Element, bubble = on.closest(".companion-msg-user-bubble, .companion-msg-bubble");
    if (!phone || !bubble || on.closest("a, button, summary, input")) return;
    const row = bubble.closest<HTMLElement>(".companion-vrow")!, shown = row.dataset.shown;
    for (const el of flow.current!.querySelectorAll<HTMLElement>("[data-shown]")) delete el.dataset.shown;
    if (!shown) row.dataset.shown = "true";
  };

  const { day, onHand } = useFloatingDay(pane, place.gap);
  const none = !!blank && !!query.data && !rows.length;
  return (
    <div className="companion-stream-host">
      {notices}
      <div className="companion-talk-capsule hm-date" data-on={day.on} data-here={day.here || undefined} aria-hidden="true"><span>{day.name}</span></div>
      {hint && (
        <button type="button" data-away-hint className="companion-talk-capsule hm-hint" onClick={toAway}>
          <span className="ell">{awayWords(away!)}</span><Icon name={hint} className="xs" />
        </button>
      )}
      <div className="companion-stream-wrap" data-backdrop="none" data-scroll-top={place.above} data-scroll-bottom={more} style={tint}>
        <div ref={pane} data-timeline className={"companion-stream-scroll" + (none ? " is-empty" : "")} tabIndex={0} role="region" aria-label={t`对话记录`}
          onScroll={() => place.onScroll() && onHand()} onClick={reveal} onClickCapture={(e) => {
            const at = (e.target as Element).closest("[aria-expanded], summary");
            if (at) place.hold(at);
          }}>
          <div ref={flow} className={"companion-stream-inner" + (none ? " is-empty" : "")}>
            {!query.data ? <div className="hm-blank"><Reading of={query} /></div> : none && blank}
            {rows.length > 0 && (
              <div className="companion-stream-pager" data-state={hasNextPage ? "loading" : "end"}>
                <div className="companion-stream-pager-rail"><span className="companion-stream-pager-pill" aria-busy={hasNextPage || undefined}>{hasNextPage ? t`正在取更早的` : t`最早的一句`}</span></div>
              </div>
            )}
            {/* 平着排，各有各的 key：他补了一句，正在写的那一行换到下面，还是原来那一行。 */}
            {rows.flatMap((row, i) => {
              const { id, kind, turn = id, thread } = row;
              const before = rows[i - 1], after = rows[i + 1], said = kind === "said", told = kind === "news" || kind === "receipt";
              const { came, fresh } = known.current!.get(id)!;
              // 他刚说的那句，回答一来就是全的，不用再点一下。
              const watched = left.opened.get(turn) ?? (came && !!row.more && !!row.to?.some((s) => s.id === lastSaid));
              const goes = said && (row.state === "running" || row.state === "owner") && !settled.has(turn) && (last.get(turn) ?? id) === id;
              const newDay = !before || dayOf(before.at) !== dayOf(row.at);
              return [
                newDay && <div key={"day " + id} className="companion-vrow is-date" data-day={dayName(row.at)}><div className="companion-date-marker">{dayName(row.at)}</div></div>,
                id === awayAt && <div key="away" data-line="away" data-away className="companion-vrow hm-away"><AwayLine away={away!} /></div>,
                <div key={id} data-line={id} data-part={said ? undefined : turn} className="companion-vrow" data-fresh={fresh || undefined}
                  data-mine={said ? id : undefined} data-state={said ? row.state : undefined}
                  data-answer={said || told ? undefined : id} data-kind={said ? undefined : kind} data-alex-news={kind === "news" ? "" : undefined} data-owner-receipt={kind === "receipt" ? "" : undefined}>
                  {said
                    ? <SaidRow row={row} latest={latest.get(thread.id) === id} answered={!!after && after.kind !== "said" && after.turn === row.turn} onPutBack={onPutBack} onQuote={onQuote} onAsked={toAsked} />
                    : <AnswerRow row={row} watched={watched} onAsked={toAsked} onGoOn={onGoOn} onQuote={onQuote}
                        follows={id !== awayAt && (row.to?.length ?? 0) <= 1 && before?.kind === "said" && before.turn === row.turn} />}
                </div>,
                said && row.state === "stopped" && (!!row.note || !settled.has(turn)) && <div key={"stopped " + id} className="companion-vrow"><Stopped row={row} onGoOn={onGoOn} /></div>,
                goes && <div key={"doing " + turn} data-line={"doing " + turn} data-part={turn} data-writing="" data-doing={turn} data-doing-thread={thread.id} className="companion-vrow hm-run"><DoingRow row={row} first={first.get(turn) ?? id} latest={id === lastSaid} onOwner={onOwner} /></div>,
              ];
            })}
            {children}
          </div>
        </div>
        <div className="jump-dock" data-visible={more}>
          <button type="button" className={"jump-target " + (fresh > 0 ? "is-new" : "is-bare")} disabled={!more} tabIndex={more ? 0 : -1} aria-hidden={!more} onClick={() => toEnd()}
            aria-label={fresh > 0 ? t`有 ${fresh} 条新的，滚动到最新消息` : t`滚动到最新消息`}>
            <span className="jump"><Icon name="down" /><span className="jump-caption">{fresh > 0 ? t`${fresh} 条新的` : t`回到最新`}</span></span>
          </button>
        </div>
      </div>
    </div>
  );
}

/** 他往上翻的时候，上面浮着写翻到了哪一天，停下来就收走。那一天开头的一行就在眼前时不写，两个会叠在一起。 */
function useFloatingDay(pane: RefObject<HTMLDivElement | null>, gap: () => number) {
  const [day, setDay] = useState({ name: "", on: false, here: false });
  const still = useRef(0);
  useEffect(() => () => window.clearTimeout(still.current), []);
  const onHand = () => {
    const box = pane.current!, from = box.getBoundingClientRect().top + (parseFloat(getComputedStyle(box).scrollPaddingTop) || 0);
    window.clearTimeout(still.current);
    const off = (here = false) => setDay((was) => (was.on || was.here !== here ? { ...was, on: false, here } : was));
    if (gap() <= 500 || box.scrollTop <= 40) return off();
    const at = [...box.querySelectorAll<HTMLElement>("[data-day]")].filter((el) => el.getBoundingClientRect().top <= from + 40).at(-1);
    if (!at) return off();
    // 这一帧就收走，等下一帧就已经叠上了。
    if (at.lastElementChild!.getBoundingClientRect().bottom > from) return flushSync(() => off(true));
    const name = at.dataset.day!;
    setDay((was) => (was.on && was.name === name ? was : { name, on: true, here: false }));
    still.current = window.setTimeout(off, 1100);
  };
  return { day, onHand };
}

/** 你离开的那一行。回来第一眼停在那里；他正翻着看别处，或者一来就说了话，就只写一条，点了才过去。 */
function useAway({ away, line, pane, older, place, spoke }: {
  away?: TimelineAway;
  line: ReturnType<typeof useTimeline>;
  pane: RefObject<HTMLDivElement | null>;
  older: () => void;
  place: ReturnType<typeof usePlace>;
  spoke: RefObject<number>;
}) {
  const { query, rows, newest } = line;
  const [hint, setHint] = useState<"up" | "down">();
  // 页面在后台时先不动，回到眼前再说。
  const [, back] = useState(0);
  useEffect(() => {
    const look = () => back((n) => n + 1);
    document.addEventListener("visibilitychange", look);
    return () => document.removeEventListener("visibilitychange", look);
  }, []);

  const at = away && rows.find((r) => Date.parse(r.at) > Date.parse(away.from));
  // 离开的时候来了很多，那一刻还在更早的一页里。
  const deeper = !!at && at === rows[0] && query.hasNextPage;
  const row = deeper ? undefined : at?.id;
  const due = !!away && left.away !== away.from;
  useLayoutEffect(() => {
    if (!query.data) return;
    const first = !left.been;
    left.been = true;
    if (!due || document.hidden) return;
    // 刚打开，而这一段在别处已经看过了，就停在最下面。
    if (first && newest?.seen && Date.parse(newest.seen.at) >= Date.parse(away.to)) left.away = away.from;
    else if (deeper) older();
    else if (row) {
      left.away = away.from;
      if (!place.reading() && Date.now() - spoke.current > SPOKE) return void place.toLine("away", 20);
      const line = pane.current?.querySelector("[data-line=away]");
      setHint(line && line.getBoundingClientRect().top > pane.current!.getBoundingClientRect().top ? "down" : "up");
    }
  });

  // 看到了，或者翻到最下面了，就不用再写。
  const { resting } = place;
  const was = useRef(resting);
  useEffect(() => {
    if (resting && !was.current) setHint(undefined);
    was.current = resting;
  }, [resting]);
  useEffect(() => {
    const target = hint && pane.current?.querySelector("[data-line=away]");
    if (!target) return;
    const seen = new IntersectionObserver(([it]) => it!.isIntersecting && setHint(undefined), { root: pane.current, threshold: 1 });
    seen.observe(target);
    return () => seen.disconnect();
  }, [hint, pane, row]);

  return {
    row, due, hint: row && hint,
    toAway: () => {
      setHint(undefined);
      place.toLine("away", 20, true);
    },
  };
}
