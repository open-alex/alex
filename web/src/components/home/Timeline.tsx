import { t } from "@lingui/core/macro";
import { Fragment, useCallback, useEffect, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState, type ReactNode, type Ref, type RefObject } from "react";
import { useSearch } from "wouter";
import type { TimelineAway, TimelineRow } from "@/api/client";
import { Icon } from "@/components/look/Icon";
import { Reading } from "@/components/Unread";
import type { Quoted } from "@/lib/choice";
import { Compacted } from "./Compacted";
import { AnswerRow } from "./AnswerRow";
import { AwayLine, useAwayWords } from "./AwayLine";
import { InReplyTo } from "@/components/chat/RunPart";
import { JUST_SAID } from "@/lib/liveTail";
import { useDeskParts } from "./useDeskParts";
import { DoingRow, DoingTurn } from "./DoingRow";
import { left, type Kept } from "./left";
import { Cell, Matters, unfold, unfoldCheck } from "./Matters";
import { needsOf, sectionsOf, type Matter } from "./sections";
import { ReportRow } from "./ReportRow";
import { ResultRow } from "./ResultRow";
import { SaidRow, Stopped } from "./SaidRow";
import { Day, Stream } from "./Stream";
import { usePlace } from "./usePlace";
import { useSeeing, useWhole, type useTimeline } from "./useTimeline";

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
    if (kind === "said" || kind === "news" && id === turn) {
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
export function Timeline({ line, keep, apart = false, onPutBack, onGoOn, onOwner, onQuote, notices, saying, more: toldMore, children, blank, handle }: {
  line: ReturnType<typeof useTimeline>;
  /** 从哪儿看起，走的时候也记在里面。 */
  keep: Kept;
  /** 开着总台主会话：别处的动静不和对话混着排，见 Matters。 */
  apart?: boolean;
  onPutBack: (row: TimelineRow) => void;
  onGoOn: (thread: string) => void;
  onOwner: () => void;
  onQuote: (it: Quoted) => void;
  /** 线上面的几条提示。 */
  notices?: ReactNode;
  /** 刚说的、线上还没读到的几句。是说给正在做的那一轮听的，就排在它下一步的上面，和读到以后一样；more 是说给了哪条对话。 */
  saying?: ReactNode;
  more?: string;
  /** 排在最后的：没送到的话、没听准的反问、打招呼。 */
  children: ReactNode;
  /** 一句都没有的时候。 */
  blank: ReactNode;
  handle: Ref<TimelineHandle>;
}) {
  const { query, rows, checks, trim, newest } = line;
  const target = new URLSearchParams(useSearch()).get("reply");
  const landed = useRef<string | null>(null);
  const seeking = keep === left && target && target !== landed.current;
  const present = seeking && rows.some(r => r.id === target);
  // Check that old links still resolve before paging backwards through history.
  const original = useWhole(target || "", !!seeking && !!query.data && !present && !!query.hasNextPage);
  const { hasNextPage, isFetchingNextPage, fetchNextPage } = query, reaching = hasNextPage || query.isPlaceholderData;
  const older = useCallback(() => {
    if (hasNextPage && !isFetchingNextPage) void fetchNextPage();
  }, [hasNextPage, isFetchingNextPage, fetchNextPage]);
  const place = usePlace(older, keep);
  const { pane, more, below, resting, toEnd, toLine } = place;
  const spoke = useRef(0);
  useImperativeHandle(handle, () => ({
    toEnd: () => {
      spoke.current = Date.now();
      toEnd();
    },
  }));

  const { first, last, settled, latest } = useMemo(() => pairUp(rows), [rows]);
  const needs = useMemo(() => needsOf(rows), [rows]);
  const sections = useMemo(() => apart ? sectionsOf(rows, needs, checks) : [{ talk: rows, matters: [], checked: [], tail: [] }], [rows, needs, checks, apart]);
  /** 对话里的几行。别处的动静不在中间隔开一轮的步骤。 */
  const talk = useMemo(() => sections.flatMap((s) => [...s.talk, ...s.tail]), [sections]);
  const desk = useDeskParts(talk, settled, saying ? toldMore : undefined);
  const lastSaid = rows.filter((r) => r.kind === "said").at(-1)?.id;
  const newestId = rows.at(-1)?.id;
  // 只看着一件事，不算把新来的都看到了。
  useSeeing(keep === left ? newestId : undefined, place.near, place.isNear);

  const away = newest?.away;
  const { row: awayAt, due, hint, toAway } = useAway({ away, line, keep, pane, older, place, spoke });
  const { words } = useAwayWords(away);

  // 不够一屏就接着往上接，不等他去翻。
  useLayoutEffect(() => {
    if (pane.current && pane.current.scrollHeight <= pane.current.clientHeight + 600) older();
  }, [rows, older, pane]);
  useLayoutEffect(() => {
    if (resting && !due && !seeking) trim();
  }, [resting, due, trim, seeking]);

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
  keep.read ??= newestId;
  const read = rows.findIndex((r) => r.id === keep.read);
  const fresh = more && read >= 0 ? rows.length - 1 - read : 0;
  useLayoutEffect(() => {
    if (!below.current) keep.read = newestId;
  });

  const all = useRef(rows);
  all.current = rows;
  const cells = useRef(sections);
  cells.current = sections;
  const [, redraw] = useState(0);
  /** 回到那一句，亮一下。引用没做完的那一轮时，记的是断之前写的那一条。收在一格里的，先把那一格打开。 */
  const toAsked = useCallback((id: string) => {
    const at = all.current.find((r) => r.id === id || r.wrote === id);
    const cell = at && cells.current.flatMap((s) => s.matters).find((m) => m.rows.includes(at));
    if (cell) {
      unfold(cell, at.id);
      redraw((n) => n + 1);
    }
    const check = at ? undefined : cells.current.flatMap((s) => [...s.matters.map((m) => ({ m, line: m.head.id, checks: m.checks })), ...s.checked.map((c) => ({ m: undefined, line: "check " + c.checks.at(-1)!.id, checks: c.checks }))]).find((c) => c.checks.some((one) => one.id === id));
    if (check) {
      unfoldCheck(id, check.m);
      redraw((n) => n + 1);
    }
    const found = check ? toLine(check.line, "middle", true) : at && toLine(cell ? cell.head.id : at.id, "middle", true);
    if (!found) return false;
    found.classList.add("is-highlighted");
    window.setTimeout(() => found.classList.remove("is-highlighted"), 1700);
    return true;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useLayoutEffect(() => {
    if (!target) landed.current = null;
    if (!seeking || !query.data || query.isPlaceholderData) return;
    if (toAsked(target) || !hasNextPage || query.isFetchNextPageError || original.isError) landed.current = target;
    else if (original.data && !query.isFetching) older();
  });

  const none = !!blank && !!query.data && !rows.length;
  // 主会话最新答他的那条直接摊开全文：总台页就是他看它的地方。它自己去核对说的收在格子里。
  const answered = [...talk].reverse().find((r) => r.thread.desk && r.kind === "answer")?.id;
  // 同一条对话连着几次停在同一个原因上，最后那张卡写明第几次。
  const times = new Map<string, number>(), stood = new Map<string, { why: string; n: number }>();
  for (const r of rows) {
    if (r.kind !== "answer" && r.kind !== "failed") continue;
    const why = r.stop?.why ?? "", n = why && stood.get(r.thread.id)?.why === why ? stood.get(r.thread.id)!.n + 1 : 1;
    stood.set(r.thread.id, { why, n });
    times.set(r.id, n);
  }
  /** 办完了也留在原处，不从他手底下挪进组里。 */
  const alone = useRef(new Set<string>());
  const apartOf = (m: Matter) => m.asks || alone.current.has(m.key);
  useLayoutEffect(() => {
    for (const m of sections.flatMap((s) => s.matters)) if (m.asks) alone.current.add(m.key);
  }, [sections]);
  const cell = { needs, times, onAsked: toAsked, onGoOn, onQuote, onOwner, fresh: (id: string) => !!known.current?.get(id)?.fresh };
  const awayLine = <div key="away" data-line="away" data-away className="companion-vrow hm-away"><AwayLine away={away!} /></div>;
  const lastBefore = (row: TimelineRow) => rows[rows.indexOf(row) - 1]?.at;
  const doing = desk.running && desk.live && [
    desk.cutsIn && desk.before.get(JUST_SAID.id),
    desk.cutsIn && <Fragment key="just-said">{saying}</Fragment>,
    <div key={"doing " + desk.running.turn} data-line={"doing " + desk.running.turn} data-part={desk.running.turn} data-writing="" data-run-part="tail" data-turn={desk.running.turn} data-doing={desk.running.turn} data-doing-thread={desk.running.thread.id} data-follows="" className="companion-vrow hm-run">
      {(desk.cutsIn || desk.running.id !== talk.at(-1)?.id) && <InReplyTo text={desk.running.text} />}
      <DoingTurn row={desk.running} live={desk.live} rest={desk.rest} onOwner={onOwner} />
    </div>,
  ];
  const lay = (row: TimelineRow, k: number, list: TimelineRow[]) => {
    const { id, kind, turn = id, thread } = row;
    const i = talk.indexOf(row), before = talk[i - 1], after = talk[i + 1], said = kind === "said", told = kind === "news" || kind === "receipt" || kind === "result" || kind === "compacted";
    const { came, fresh } = known.current!.get(id)!;
    // 当场答他的，一来就是全的，不用再点一下。动手做的只写结论。
    const watched = left.opened.get(turn) ?? (id === answered || came && !!row.more && !row.steps && !!row.to?.some((s) => s.id === lastSaid));
    /** 接着上面那句话的：它的回答，或者他补的一句。别的都是另一件，隔开一截。 */
    const follows = id !== awayAt && before?.kind === "said" && before.turn === row.turn;
    const goes = !thread.desk && turn !== desk.running?.turn && (said || kind === "news" && row.turn === id) && (row.state === "running" || row.state === "owner") && !settled.has(turn) && (last.get(turn) ?? id) === id;
    return [
      desk.before.get(id),
      <Day key={"day " + id} at={row.at} before={k ? list[k - 1]!.at : lastBefore(row)} />,
      id === awayAt && awayLine,
      <div key={id} data-line={id} data-part={said ? undefined : turn} className="companion-vrow" data-fresh={fresh || undefined} data-follows={follows && turn !== id ? "" : undefined}
        data-mine={said ? id : undefined} data-state={said ? row.state : undefined}
        data-answer={said || told ? undefined : id} data-kind={said ? undefined : kind} data-alex-news={kind === "news" ? "" : undefined} data-owner-receipt={kind === "receipt" ? "" : undefined}>
        {said
          ? <SaidRow row={row} latest={latest.get(thread.id) === id} answered={!!after && after.kind !== "said" && after.turn === row.turn} onPutBack={onPutBack} onQuote={onQuote} onAsked={toAsked} />
          : kind === "compacted" ? <Compacted id={id} title={thread.title} thread={thread.id} at={row.at} text={row.text} details={row.has_compaction} />
          : kind === "result" ? <ResultRow row={row} />
          : row.report ? <ReportRow row={row} latest={id === answered} onAsked={toAsked} onGoOn={onGoOn} onQuote={onQuote} onOwner={onOwner} needs={needs(row)} />
          : <AnswerRow row={row} times={times.get(id)} separated={desk.split.get(row.id)} watched={watched} onAsked={toAsked} onGoOn={onGoOn} onQuote={onQuote} onOwner={onOwner} needs={needs(row)}
              follows={follows && (row.to?.length ?? 0) <= 1} />}
      </div>,
      said && row.state === "stopped" && (!!row.note || !settled.has(turn)) && <div key={"stopped " + id} className="companion-vrow" data-follows=""><Stopped row={row} onGoOn={onGoOn} /></div>,
      goes && <div key={"doing " + turn} data-line={"doing " + turn} data-part={turn} data-writing="" data-doing={turn} data-doing-thread={thread.id} data-follows="" className="companion-vrow hm-run"><DoingRow row={row} first={first.get(turn) ?? id} onOwner={onOwner} /></div>,
    ];
  };
  return (
    <Stream
      place={place}
      notices={notices}
      none={none}
      data-timeline
      hint={hint && (
        <button type="button" data-away-hint className="companion-talk-capsule hm-hint" onClick={toAway}>
          <span className="ell">{words}</span><Icon name={hint} className="xs" />
        </button>
      )}
      jump={{ on: more, name: fresh > 0 ? t`有 ${fresh} 条新的，滚动到最新消息` : t`滚动到最新消息`, caption: fresh > 0 ? t`${fresh} 条新的` : t`回到最新`, lit: fresh > 0, go: () => toEnd() }}
    >
      {!query.data ? <div className="hm-blank"><Reading of={query} /></div> : none && blank}
      {rows.length > 0 && (
        <div className="companion-stream-pager" data-state={reaching ? "loading" : "end"}>
          <div className="companion-stream-pager-rail"><span className="companion-stream-pager-pill" aria-busy={reaching || undefined}>{reaching ? t`正在取更早的` : t`最早的一句`}</span></div>
        </div>
      )}
      {/* 平着排，各有各的 key：他补了一句，正在写的那一行换到下面，还是原来那一行。 */}
      {sections.flatMap(({ talk: here, matters, checked, tail }, n): ReactNode[] => {
        const end = n === sections.length - 1, groups = matters.filter((m) => !apartOf(m)), day = matters.at(-1)?.head.at ?? checked[0]?.checks.at(-1)!.at;
        // 总台自己去跟进的那一轮写在最后，答他的那一轮接着他的话写。
        const late = desk.running?.kind === "news" || !here.length;
        return [
          ...here.flatMap(lay),
          ...(end && !late && doing || []).flat(),
          day && <Day key={"day " + (matters[0] ?? checked[0])!.key} at={day} before={here.at(-1)?.at} />,
          matters.some((m) => m.rows.some((r) => r.id === awayAt)) && awayLine,
          groups.length + checked.length > 0 && <Matters key={"matters " + (here[0]?.id ?? n)} matters={groups} checked={checked} day={day!} {...cell} />,
          ...matters.filter(apartOf).map((m) => <Cell key={m.key} matter={m} day={day!} alone {...cell} />),
          ...tail.flatMap(lay),
          ...(end && late && doing || []).flat(),
        ];
      })}
      {!desk.cutsIn && saying}
      {children}
    </Stream>
  );
}

/** 你离开的那一行。回来第一眼停在那里；他正翻着看别处，或者一来就说了话，就只写一条，点了才过去。 */
function useAway({ away, line, keep, pane, older, place, spoke }: {
  away?: TimelineAway;
  line: ReturnType<typeof useTimeline>;
  keep: Kept;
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
  const due = !!away && keep.away !== away.from;
  useLayoutEffect(() => {
    if (!query.data) return;
    const first = !keep.been;
    keep.been = true;
    if (!due || document.hidden) return;
    // 刚打开，而这一段在别处已经看过了，就停在最下面。
    if (first && newest?.seen && Date.parse(newest.seen.at) >= Date.parse(away.to)) keep.away = away.from;
    else if (deeper) older();
    else if (row) {
      keep.away = away.from;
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
