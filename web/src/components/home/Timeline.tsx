import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { ArrowDown, ArrowUp } from "lucide-react";
import { useCallback, useEffect, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState, type ReactNode, type Ref, type RefObject } from "react";
import type { TimelineAway, TimelineRow } from "@/api/client";
import { Spinner } from "@/components/affect/spinner-clean";
import { Reading } from "@/components/Unread";
import { reducedMotion } from "@/lib/motion";
import { AnswerRow } from "./AnswerRow";
import { AwayLine, awayWords } from "./AwayLine";
import { DoingRow } from "./DoingRow";
import { left } from "./left";
import { SaidRow } from "./SaidRow";
import { usePlace } from "./usePlace";
import { useSeeing, type useTimeline } from "./useTimeline";

const dayOf = (at: string) => new Date(at).toDateString();

function dayName(at: string) {
  const day = new Date(at);
  const today = new Date();
  if (day.toDateString() === today.toDateString()) return t`今天`;
  if (day.toDateString() === new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1).toDateString()) return t`昨天`;
  return day.toLocaleDateString(locale, { month: "long", day: "numeric", weekday: "short", ...(day.getFullYear() !== today.getFullYear() && { year: "numeric" }) });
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

export interface TimelineHandle {
  /** 他刚说了一句，不管正翻到哪儿，都回到最下面。 */
  toEnd: () => void;
}

/** 一条线：他在网页、域名、飞书说的话，和它们的回答，从早到晚。 */
export function Timeline({ line, onPutBack, onGoOn, onOwner, children, blank, handle }: {
  line: ReturnType<typeof useTimeline>;
  onPutBack: (row: TimelineRow) => void;
  onGoOn: (thread: string) => void;
  onOwner: () => void;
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

  // 打开以后才来的那几行淡进来。他自己在这儿说的，气泡早就在那儿了；看着写出来的也早就在那儿了。
  const known = useRef<Map<string, { came: boolean; fades: boolean }>>(undefined);
  if (query.data) {
    const was = known.current;
    const now = (known.current ??= new Map<string, { came: boolean; fades: boolean }>());
    const last = Math.max(-1, ...rows.flatMap((r, i) => (was?.has(r.id) ? [i] : [])));
    rows.forEach((r, i) => {
      const came = !!was && i > last;
      if (!now.has(r.id)) now.set(r.id, { came, fades: came && !left.opened.get(r.turn ?? r.id) && (r.kind !== "said" || r.from?.entry === "feishu") });
    });
  }
  left.read ??= newestId;
  const read = rows.findIndex((r) => r.id === left.read);
  const fresh = more && read >= 0 ? rows.length - 1 - read : 0;
  useLayoutEffect(() => {
    if (!below.current) left.read = newestId;
  });

  const toAsked = useCallback((id: string) => {
    const found = toLine(id, 96, true);
    if (found && !reducedMotion()) found.animate([{ backgroundColor: "var(--fill-strong)" }, { backgroundColor: "transparent" }], { duration: 1400, delay: 200, easing: "ease-out" });
    return !!found;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const days: { day: string; at: string; rows: { row: TimelineRow; before?: TimelineRow }[] }[] = [];
  rows.forEach((row, i) => {
    if (days.at(-1)?.day !== dayOf(row.at)) days.push({ day: dayOf(row.at), at: row.at, rows: [] });
    days.at(-1)!.rows.push({ row, before: rows[i - 1] });
  });

  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
      {hint && (
        <button type="button" data-away-hint onClick={toAway}
          className="alex-float-down alex-fade-in absolute top-10 left-1/2 z-10 inline-flex h-8 max-w-[86%] -translate-x-1/2 items-center gap-1.5 rounded-full bg-[var(--card)] pr-2.5 pl-3 text-[12px] font-medium tabular-nums text-[var(--ink-2)] transition-colors hover:text-[var(--ink)] pointer-coarse:h-10">
          <span className="min-w-0 truncate">{awayWords(away!)}</span>
          {hint === "up" ? <ArrowUp className="size-4 shrink-0" strokeWidth={1.75} /> : <ArrowDown className="size-4 shrink-0" strokeWidth={1.75} />}
        </button>
      )}
      <div ref={pane} data-timeline onScroll={place.onScroll} onClickCapture={(e) => {
        const at = (e.target as Element).closest("[aria-expanded], summary");
        if (at) place.hold(at);
      }}
        className="flex-1 overflow-x-hidden overflow-y-auto px-5 [overflow-anchor:none] max-md:px-3.5">
        <div ref={flow} className="mx-auto flex min-h-full max-w-[740px] flex-col gap-5 pt-5 pb-7 max-md:pt-4">
          {hasNextPage && <div className="flex h-6 items-center justify-center"><Spinner size={14} /></div>}
          {!query.data ? <div className="m-auto"><Reading of={query} /></div> : rows.length === 0 && blank}
          {days.map(({ day, at, rows: list }, i) => (
            <section key={day + days.slice(i + 1).filter((d) => d.day === day).length} aria-label={dayName(at)} className="flex min-w-0 flex-col gap-5">
              {(days.length > 1 || day !== new Date().toDateString()) && (
                <div data-day className={"pointer-events-none z-[5] flex justify-center " + (i < days.length - 1 ? "sticky top-2" : "")}>
                  <span className="rounded-full border border-[var(--hairline)] bg-[var(--surface)] px-2.5 py-0.5 text-[11.5px] tabular-nums text-[var(--ink-3)]">{dayName(at)}</span>
                </div>
              )}
              {/* 平着排，各有各的 key：他补了一句，正在写的那一行换到下面，还是原来那一行。 */}
              {list.flatMap(({ row, before }) => {
                const turn = row.turn ?? row.id;
                const { came, fades } = known.current!.get(row.id)!;
                // 他刚说的那句，回答一来就是全的，不用再点一下。
                const watched = left.opened.get(turn) ?? (came && !!row.more && !!row.to?.some((s) => s.id === lastSaid));
                const goes = row.kind === "said" && (row.state === "running" || row.state === "owner") && !settled.has(turn) && (last.get(turn) ?? row.id) === row.id;
                return [
                  row.id === awayAt && <div key="away" data-line="away"><AwayLine away={away!} /></div>,
                  <div key={row.id} data-line={row.id} data-part={row.kind === "said" ? undefined : turn} className={"min-w-0 rounded-lg " + (fades ? "alex-fade-in" : "")}>
                    {row.kind === "said"
                      ? <SaidRow row={row} latest={latest.get(row.thread.id) === row.id} stopped={row.state === "stopped" && (!!row.note || !settled.has(turn))} onPutBack={onPutBack} />
                      : <AnswerRow row={row} watched={watched} onAsked={toAsked} onGoOn={onGoOn}
                          follows={row.id !== awayAt && (row.to?.length ?? 0) <= 1 && before?.kind === "said" && before.turn === row.turn} />}
                  </div>,
                  goes && <div key={"doing " + turn} data-line={"doing " + turn} data-part={turn} data-writing=""><DoingRow row={row} first={first.get(turn) ?? row.id} latest={row.id === lastSaid} onOwner={onOwner} /></div>,
                ];
              })}
            </section>
          ))}
          {children}
        </div>
      </div>
      {more && (
        <button type="button" onClick={() => toEnd()} aria-label={fresh > 0 ? t`有 ${fresh} 条新的，滚动到最新消息` : t`滚动到最新消息`}
          className={"alex-float-down absolute bottom-3 left-1/2 z-10 inline-flex h-8 -translate-x-1/2 items-center justify-center gap-1.5 rounded-full bg-[var(--card)] text-[12px] font-medium text-[var(--ink-2)] transition-colors hover:text-[var(--ink)] pointer-coarse:h-10 " + (fresh > 0 ? "pl-3 pr-2.5" : "w-8 pointer-coarse:w-10")}>
          {fresh > 0 && t`${fresh} 条新的`}
          <ArrowDown className="size-4" strokeWidth={1.75} />
        </button>
      )}
    </div>
  );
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
