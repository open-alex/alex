import { locale } from "@/i18n";
import { t } from "@lingui/core/macro";
import { ArrowDown } from "lucide-react";
import { Fragment, useCallback, useLayoutEffect, useMemo, useRef, type ReactNode, type Ref, useImperativeHandle } from "react";
import type { TimelineRow } from "@/api/client";
import { Spinner } from "@/components/affect/spinner-clean";
import { Reading } from "@/components/Unread";
import { reducedMotion } from "@/lib/motion";
import { AnswerRow } from "./AnswerRow";
import { AwayLine } from "./AwayLine";
import { DoingRow } from "./DoingRow";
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

export interface TimelineHandle {
  /** 他刚说了一句，不管正翻到哪儿，都回到最下面。 */
  toEnd: () => void;
}

/** 一条线：他在网页、域名、飞书说的话，和它们的回答，从早到晚。 */
export function Timeline({ line, onPutBack, onGoOn, onOwner, children, blank, handle }: {
  line: ReturnType<typeof useTimeline>;
  onPutBack: (row: TimelineRow) => void;
  onGoOn: (row: TimelineRow) => void;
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
  const { pane, flow, atEnd, onScroll, hold, toEnd, toLine } = usePlace(older);
  useImperativeHandle(handle, () => ({ toEnd: () => toEnd(true) }));

  const { first, last, settled, latest } = useMemo(() => pairUp(rows), [rows]);
  const lastSaid = rows.filter((r) => r.kind === "said").at(-1)?.id;
  const newestId = rows.at(-1)?.id;
  useSeeing(newestId, atEnd);

  const away = newest?.away;
  const awayAt = away && rows.find((r) => Date.parse(r.at) > Date.parse(away.from))?.id;

  // 第一次打开：有没看过的，停在离开那一行；没有就停在最下面。
  const placed = useRef(false);
  useLayoutEffect(() => {
    if (placed.current || !rows.length) return;
    placed.current = true;
    if (!awayAt || newest?.seen?.id === newestId) return;
    toLine("away", 20);
  });
  // 不够一屏就接着往上接，不等他去翻。
  useLayoutEffect(() => {
    if (pane.current && pane.current.scrollHeight <= pane.current.clientHeight + 600) older();
  }, [rows, older, pane]);
  useLayoutEffect(() => {
    if (atEnd) trim();
  }, [atEnd, trim]);

  // 打开以后才来的那几行淡进来。他自己在这儿说的，气泡早就在那儿了。
  const known = useRef<Map<string, boolean>>(undefined);
  if (query.data) {
    const was = known.current;
    known.current ??= new Map();
    const last = Math.max(-1, ...rows.flatMap((r, i) => (was?.has(r.id) ? [i] : [])));
    rows.forEach((r, i) => {
      if (!known.current!.has(r.id)) known.current!.set(r.id, !!was && i > last);
    });
  }
  const unread = useRef(newestId);
  if (atEnd || !unread.current) unread.current = newestId;
  const fresh = atEnd ? 0 : rows.length - 1 - rows.findIndex((r) => r.id === unread.current);

  /** 过程摊开着的那几轮，回答来了也摊开着；自己收起来的就照样收着。 */
  const opened = useRef(new Map<string, boolean>());
  const onOpen = useCallback((turn: string, open: boolean) => void opened.current.set(turn, open), []);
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
      <div ref={pane} data-timeline onScroll={onScroll} onClickCapture={(e) => {
        const at = (e.target as Element).closest("[aria-expanded], summary");
        if (at) hold(at);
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
              {list.map(({ row, before }) => {
                const turn = row.turn ?? row.id;
                const came = !!known.current?.get(row.id);
                // 他刚说的那句，回答一来就是全的，不用再点一下。
                const watched = opened.current.get(turn) ?? (came && !!row.more && !!row.to?.some((s) => s.id === lastSaid));
                const goes = row.kind === "said" && (row.state === "running" || row.state === "owner") && !settled.has(turn) && (last.get(turn) ?? row.id) === row.id;
                return (
                  <Fragment key={row.id}>
                    {row.id === awayAt && <div data-line="away"><AwayLine away={away!} /></div>}
                    <div data-line={row.id} className={"min-w-0 rounded-lg " + (came && !opened.current.get(turn) && (row.kind !== "said" || row.from?.entry === "feishu") ? "alex-fade-in" : "")}>
                      {row.kind === "said"
                        ? <SaidRow row={row} latest={latest.get(row.thread.id) === row.id} stopped={row.state === "stopped" && (!!row.note || !settled.has(turn))} onPutBack={onPutBack} />
                        : <AnswerRow row={row} watched={watched} onAsked={toAsked} onGoOn={onGoOn}
                            follows={row.id !== awayAt && (row.to?.length ?? 0) <= 1 && before?.kind === "said" && before.turn === row.turn} />}
                    </div>
                    {goes && <div data-line={"doing " + turn}><DoingRow row={row} first={first.get(turn) ?? row.id} latest={row.id === lastSaid} onOpen={onOpen} onOwner={onOwner} /></div>}
                  </Fragment>
                );
              })}
            </section>
          ))}
          {children}
        </div>
      </div>
      {!atEnd && (
        <button type="button" onClick={() => toEnd()} aria-label={fresh > 0 ? t`有 ${fresh} 条新的，滚动到最新消息` : t`滚动到最新消息`}
          className={"alex-float-down absolute bottom-3 left-1/2 z-10 inline-flex h-8 -translate-x-1/2 items-center justify-center gap-1.5 rounded-full bg-[var(--card)] text-[12px] font-medium text-[var(--ink-2)] transition-colors hover:text-[var(--ink)] pointer-coarse:h-10 " + (fresh > 0 ? "pl-3 pr-2.5" : "w-8 pointer-coarse:w-10")}>
          {fresh > 0 && t`${fresh} 条新的`}
          <ArrowDown className="size-4" strokeWidth={1.75} />
        </button>
      )}
    </div>
  );
}
