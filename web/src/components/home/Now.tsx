import { t } from "@lingui/core/macro";
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import type { ProgressItem, TimelinePage } from "@/api/client";
import { ItemHere } from "@/components/items/Here";
import { StateMark } from "@/components/items/ItemList";
import { useProjects, useWaiting } from "@/components/items/useWaiting";
import { Button, Go, GoThere } from "@/components/kit/button";
import { Chips } from "@/components/kit/form";
import { Flex, Grow, Stack, Text, Title } from "@/components/kit/layout";
import { Fold, Group, Mark, Row } from "@/components/kit/parts";
import { Sheet } from "@/components/look/Menu";
import { OwnerReceipt } from "@/components/OwnerList";
import { Reading, Unread } from "@/components/Unread";
import { asks, needsHim, stateMeans, stateName, talkOf, VIEWS, type Item, type ItemState } from "@/lib/items";
import { itemLine, waitOf } from "@/lib/itemWords";
import { useStage } from "@/lib/stage";
import type { useGoOn } from "@/lib/useGoOn";
import { useItems } from "@/lib/useItems";
import { clockTime, waitTime } from "@/lib/workStatus";
import { Clock } from "./Clock";
import { useDeskId } from "./Desk";
import { isActive, Release, type Releases } from "./Publishing";

/** What he looks at now: what waits for him, what stopped, what runs, and last what came of it, which he reads when he likes. All else is on the items page. */
const NOW = ["you", "stuck", "doing", "review"] as const satisfies readonly ItemState[];
type NowState = (typeof NOW)[number];
const SHORT: Record<NowState, number> = { you: 50, stuck: 3, review: 5, doing: 5 };
const mine = (state: ItemState) => (VIEWS.mine as readonly ItemState[]).includes(state);
export interface Topic { title: string; members?: TimelinePage["task_scope"]; loading: boolean }

/** Kept by the page, so that what is open stays open when the sheet is shut, or another conversation is looked at. */
export function useNow(goOn: ReturnType<typeof useGoOn>, topic?: Topic) {
  const all = useItems(""), { data, readAt } = all, waiting = useWaiting(all.items, data, readAt, goOn), projects = useProjects();
  const [only, setOnly] = useState(false), [more, setMore] = useState<NowState[]>([]), [shut, setShut] = useState<NowState[]>(["review"]);
  const inTopic = (it: Item) => !!topic?.members && (it.mission ? [it.mission.ID] : it.ids).some((id) => topic.members!.missions?.includes(id))
    || !!topic?.members && [it.thread, ...it.ops.map((op) => op.item.thread_id), ...it.results.map((r) => r.thread_id)].some((id) => !!id && topic.members!.threads.includes(id));
  const narrow = only && !!topic, scoped = narrow ? all.items.filter(inTopic) : all.items;

  const placed = useRef(new Map<string, { state: NowState; at: number; item: Item }>());
  // The first one is open when he comes, and when something comes to an empty list. What follows after he dealt with it is not: it would stand under his finger.
  const [chosen, choose] = useState<string | null>(), first = useRef<string>(undefined), top = scoped.find((it) => it.state === "you") ?? scoped.find((it) => it.state === "stuck");
  if (all.ready && data && !first.current) first.current = top?.id;
  if (all.ready && !top && !scoped.some((it) => it.state === "review") && !waiting.busy(chosen ?? first.current ?? "")) {
    first.current = undefined;
    // What he once opened by hand is over as well, so the next one opens by itself again.
    const was = placed.current.get(chosen ?? "")?.state;
    if (chosen !== undefined && (!was || mine(was))) choose(undefined);
  }
  const open = chosen === undefined ? first.current : chosen ?? undefined;

  // What he has open, or has just answered, stays where it is until he leaves it. What begins to wait for him goes to where he looks for it,
  // and what comes while one is open stands below it, so that its buttons stay under his finger.
  const look = open + (narrow ? " here" : ""), late = useRef({ look, ids: new Set<string>() }), turned = late.current.look !== look;
  if (turned) late.current = { look, ids: new Set() };
  const over = (it: Item) => it.state === "done" || it.state === "off";
  const groups = NOW.map((state) => {
    const items = scoped.filter((it) => {
      const was = placed.current.get(it.id)?.state;
      return (was && (waiting.busy(it.id) || it.id === open && mine(was) && !over(it)) ? was : it.state) === state;
    });
    const held = items.findIndex((it) => it.id === open), { ids } = late.current;
    if (held > 0) {
      if (!turned && placed.current.size) for (const it of items.slice(0, held)) if (!placed.current.has(it.id)) ids.add(it.id);
      const above = items.slice(0, held);
      items.splice(0, held + 1, ...above.filter((it) => !ids.has(it.id)), items[held]!, ...above.filter((it) => ids.has(it.id)));
    }
    for (const { state: was, at, item } of [...placed.current.values()].sort((a, b) => a.at - b.at)) if (was === state && waiting.busy(item.id) && !items.some((it) => it.id === item.id)) items.splice(at, 0, item);
    return { state, items };
  });
  placed.current = new Map(groups.flatMap(({ state, items }) => items.map((item, at) => [item.id, { state, at, item }] as const)));

  const count = (state: ItemState) => all.items.filter((it) => it.state === state).length;
  const workspaces = data?.can_answer ? (data.workspaces ?? []).filter((w) => w.thread_id && (!narrow || topic!.members?.threads.includes(w.thread_id))) : [];
  return {
    all, data, readAt, waiting, projects, topic, only: narrow, setOnly, groups, workspaces, open,
    choose: (id: string) => choose(id === open ? null : id),
    more, setMore, shut, setShut,
    /** How many he has to do something about, everywhere and here. */
    needs: all.items.filter(needsHim).length, here: scoped.filter(needsHim).length,
    doing: count("doing"), /** Stopped, and not in that number already */ stuck: all.items.filter((it) => it.state === "stuck" && !needsHim(it)).length, made: count("review"),
    later: scoped.filter((it) => it.state === "wait" || it.state === "todo").length,
  };
}
export type NowWork = ReturnType<typeof useNow>;

/** Over the pane, and on top of the sheet. */
export const NowHead = ({ now }: { now: NowWork }) => (
  <Flex className="w-full pr-1">
    <Title level={2}>{now.needs || !now.groups.some((g) => g.items.length) ? t`要你处理` : t`没有要你处理的`}</Title>{now.needs > 0 && <Text size="xs" tone="faint" className="tabular-nums" data-needs>{now.needs}</Text>}
    <Grow /><Go to="/missions" className="-mr-2">{t`全部事项`}</Go>
  </Flex>
);

function NowRow({ it, now }: { it: Item; now: NowWork }) {
  const { data, open, choose, projects, waiting, readAt } = now, there = talkOf(it, useDeskId()), here = open === it.id, wait = it.state === "wait" ? waitOf(it, data) : undefined, stage = useStage(wait?.broke ? null : wait);
  const line = stage?.line ?? itemLine(it, data), run = it.state === "doing" ? it.ops.find((op) => op.lane === "doing" && op.item.phase === "running")?.item : undefined, n = asks(it);
  return (
    <Stack role="listitem" className={here ? "mb-2" : undefined} onKeyDown={(e) => {
      // Esc shuts what is open here, and not the sheet around it. A menu or dialog over it has taken its own Esc.
      if (e.key !== "Escape" || !here || e.defaultPrevented || !e.currentTarget.contains(e.target as Element)) return;
      e.preventDefault(); e.stopPropagation();
      e.currentTarget.querySelector<HTMLElement>("[data-item] button[aria-expanded]")?.focus();
      choose(it.id);
    }}>
      <Row title={it.title} note={here || !line || line === it.title ? undefined : line} lead={<StateMark state={it.state} />} expanded={here} onOpen={() => choose(it.id)}
        time={run?.since ? <Clock since={run.since} className="tabular-nums" /> : it.at ? <span title={waitTime(it.at)}>{clockTime(it.at)}</span> : ""} end={!here && it.state === "you" && n > 1 ? t`${n} 样` : undefined} hooks={{ "data-item": it.id, "data-state": it.state }} control={[there && <GoThere key="talk" to={there} label={t`打开「${it.title}」的对话`} />]} bare />
      {here && <Stack className="px-2 pt-0.5"><ItemHere item={it} data={data} now={readAt} filed={{ project: projects.name(it), projectID: projects.id(it) }} waiting={waiting} /></Stack>}
    </Stack>
  );
}

export function Now({ now, releases, onFollow, sheet }: { now: NowWork; releases: Releases; /** He goes somewhere from here */ onFollow?: () => void; /** In the sheet of a phone, which has its name above and its own edges */ sheet?: boolean }) {
  const { all, data, groups, topic, only, more, setMore, shut, setShut, waiting, workspaces } = now, { owner } = waiting;
  const box = useRef<HTMLDivElement>(null), { sought, onSeen, going, live, items: shipped } = releases, active = going.filter(isActive), held = going.filter((r) => !isActive(r));
  const [lately, setLately] = useState(false), has = shipped.length > 0;
  useEffect(() => {
    if (!sought || !has) return;
    if (going.length) setShut((was) => was.filter((s) => s !== "doing")); else setLately(true);
    // The pane, or the sheet, is still moving when it was only just opened.
    const id = window.setTimeout(() => {
      box.current?.querySelector("[data-release]:not([data-release=live]), [data-released]")?.scrollIntoView({ block: "start" });
      onSeen?.();
    }, 360);
    return () => window.clearTimeout(id);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [sought, has]);
  const total = groups.reduce((sum, g) => sum + g.items.length, 0), shown = groups.some((g) => g.items.some((it) => it.id === now.open));
  // Said where the one it is about is open, and here when that is gone.
  const loose = (key?: string) => !shown || ![undefined, now.open].includes(waiting.whose(key));
  const release = (r: (typeof going)[number], i: number) => <Release key={r.board + (r.commit ?? r.title) + i} it={r} of={releases} />;
  return (
    <Stack ref={box} className={sheet ? "-mx-2.5 px-1.5 pb-2" : "k-scroll-pane h-full overflow-y-auto overscroll-contain px-2 pt-2 pb-4"} data-work-panel data-now onClick={(e) => (e.target as Element).closest("a[href]") && onFollow?.()}>
      {topic && <Stack className="gap-1 px-2 pb-3">
        <Chips label={t`事项范围`} value={only ? "topic" : "all"} onChange={(to) => now.setOnly(to === "topic")} of={[{ value: "all", label: t`全部` }, { value: "topic", label: t`当前话题` }]} />
        {only && now.needs > now.here && <Text size="xs" tone="soft" block>{t`别的话题里还有 ${now.needs - now.here} 件要你处理`}</Text>}
      </Stack>}
      {all.lost.length > 0 && <Unread of={all.lost} className="px-2 pb-2" />}
      {!data ? !all.lost.length && <Stack className="px-2"><Reading of={all.progress} /></Stack>
        : only && topic && !topic.members ? <Text size="xs" tone="soft" block role="status" className="px-2 py-1">{topic.loading ? t`加载中…` : t`没读到这个话题有哪些事，先看全部的`}</Text>
        : !total && !active.length && !all.lost.length && <Text size="xs" tone="soft" block role="status" className="px-2 py-1" data-nothing>{only ? t`这个话题没有要你处理的，也没有在做的` : t`没有要你处理的，也没有在做的`}</Text>}
      {groups.map(({ state, items }) => {
        const extra = state === "doing" ? active : [], n = items.length + extra.length, whole = more.includes(state), cut = whole ? items : items.filter((it, i) => i < SHORT[state] || it.id === now.open);
        return n > 0 && (
          <Stack key={state} as="section" aria-label={stateName(state)} data-item-group={state}>
            <Group name={stateName(state)} count={n} hint={stateMeans(state)} lead={<StateMark state={state} />} open={!shut.includes(state)} onOpenChange={(to) => setShut(to ? shut.filter((s) => s !== state) : [...shut, state])}>
              <Stack role="list" aria-label={stateName(state)}>{cut.map((it) => <NowRow key={it.id} it={it} now={now} />)}{extra.map(release)}</Stack>
              {items.length > SHORT[state] && <Flex className="px-2"><Button variant="ghost" size="xs" className="-ml-2" aria-expanded={whole} onClick={() => setMore(whole ? more.filter((s) => s !== state) : [...more, state])}>{whole ? t`收起` : t`另外 ${items.length - cut.length} 件`}</Button></Flex>}
            </Group>
          </Stack>
        );
      })}
      {owner.problem && loose(owner.about.problem) && <Text size="xs" tone="bad" role="alert" block className="px-2 pb-3">{owner.problem}</Text>}
      {owner.receipt && loose(owner.about.receipt) && <OwnerReceipt owner={owner} className="px-2 pb-3 text-xs" />}
      {held.length > 0 && <Stack as="section" aria-label={t`没上线的`} data-item-group="held"><Group name={t`没上线的`} count={held.length} lead={<Mark tone="warn" />}><Stack role="list" aria-label={t`没上线的`}>{held.map(release)}</Stack></Group></Stack>}
      <Stack className="items-start gap-0.5 px-2">
        {sheet && <Go to="/missions" className="-ml-2">{t`全部事项`}</Go>}
        {now.later > 0 && <Go to="/missions?view=going" className="-ml-2">{t`还有 ${now.later} 件在等条件或没开始`}</Go>}
        {live[0] && <Stack data-released className="w-full"><Fold name={t`最近上线`} note={[live[0].version, live[0].at && clockTime(live[0].at)].filter(Boolean).join(" · ")} open={lately} onOpenChange={setLately}><Stack role="list" className="-mx-2">{live.map(release)}</Stack></Fold></Stack>}
        {workspaces.length > 0 && <Stack data-workspaces className="w-full"><Fold name={t`工作区改动`} note={String(workspaces.length)}><Stack role="list" className="-mx-2">{workspaces.map((w) => <Workspace key={w.copy ?? w.thread_id} of={w} />)}</Stack></Fold></Stack>}
      </Stack>
    </Stack>
  );
}
const Workspace = ({ of: w }: { of: ProgressItem }) => <Row title={w.title} note={w.detail} time={w.since ? <span title={waitTime(w.since)}>{clockTime(w.since)}</span> : ""} to={"/c/" + w.thread_id} />;

/** A phone has no pane beside it: one line over the composer says how much there is, and opens the same list. */
export function NowStrip({ now, releases, open, onOpen }: { now: NowWork; releases: Releases; open: boolean; onOpen: (open: boolean) => void }) {
  const button = useRef<HTMLButtonElement>(null), { needs, doing, stuck, made, workspaces, waiting: { owner } } = now, going = releases.going.length, busy = needs + stuck + doing + going > 0, any = busy || made + workspaces.length > 0;
  // When all is done, what was said about the last one can still be read, and then the sheet goes by itself. Opened with nothing in it, it stays and says so.
  const [had, setHad] = useState(false);
  if (had !== (open && (had || any))) setHad(open && (had || any));
  const over = had && open && !!now.data && !any && !now.later && !releases.items.length && !owner.rows.length && !owner.problem, told = !!owner.receipt, close = useRef(onOpen);
  close.current = onOpen;
  useEffect(() => {
    if (!over) return;
    const id = window.setTimeout(() => close.current(false), told ? 4000 : 0);
    return () => window.clearTimeout(id);
  }, [over, told]);
  return (
    <>
      {any && (
        <button ref={button} type="button" className="hm-strip" data-work-bar aria-haspopup="dialog" aria-expanded={open} onClick={() => onOpen(true)}>
          {needs > 0 && <span data-bar="needs"><Mark tone="warn" />{t`要你处理 ${needs}`}</span>}
          {stuck > 0 && <span data-bar="stuck"><Mark tone="bad" />{t`没做完 ${stuck}`}</span>}
          {doing > 0 && <span data-bar="doing"><Mark tone="live" />{t`在做 ${doing}`}</span>}
          {going > 0 && <span data-releases-going><Mark tone={releases.stuck ? "warn" : "live"} />{t`发布 ${going}`}</span>}
          {!busy && <span>{made > 0 ? t`有结果 ${made}` : t`工作区改动`}</span>}
        </button>
      )}
      <Sheet open={open} onClose={() => onOpen(false)} anchor={button} title={needs ? t`要你处理 ${needs}` : t`现在`}>
        <Steady now={now} releases={releases}><Now sheet now={now} releases={releases} onFollow={() => onOpen(false)} /></Steady>
      </Sheet>
    </>
  );
}

/** 抽屉停在底部，长高就把每一条往上顶。摊开以后来了新的、刚按过哪一条，都先不长高，正要按的那一条还在原处。新来的点了才让它长。 */
function Steady({ now, releases, children }: { now: NowWork; releases: Releases; children: ReactNode }) {
  const { groups, shut, waiting: { owner } } = now, box = useRef<HTMLDivElement>(null), [cap, setCap] = useState<number>(), tall = useRef(0);
  const ids = [...groups.flatMap((g) => shut.includes(g.state) ? [] : g.items.map((it) => it.id)), ...releases.going.map((r) => "release " + (r.commit ?? r.title))], known = useRef(ids);
  // A group he folds or unfolds brings nothing new.
  const folds = useRef(shut);
  if (folds.current !== shut) { folds.current = shut; known.current = ids; }
  const came = ids.filter((id) => !known.current.includes(id)).length, pressed = !!owner.receipt || !!owner.problem || owner.rows.some((r) => r.doing || r.said);
  useLayoutEffect(() => {
    if (!came && !pressed) setCap(undefined);
    else if (cap === undefined && tall.current) setCap(tall.current);
  });
  useLayoutEffect(() => {
    tall.current = box.current!.getBoundingClientRect().height;
    const seen = new ResizeObserver(([it]) => { tall.current = it!.target.getBoundingClientRect().height; });
    seen.observe(box.current!);
    return () => seen.disconnect();
  }, []);
  const grow = () => { known.current = ids; setCap(undefined); };
  return (
    <>
      <div ref={box} className="hm-capped" style={{ maxHeight: cap }} onClickCapture={(e) => (e.target as Element).closest("[aria-expanded]") && grow()}>{children}</div>
      {cap !== undefined && came > 0 && <Button data-more-came className="hm-came" onClick={grow}>{t`又来了 ${came} 件`}</Button>}
    </>
  );
}
