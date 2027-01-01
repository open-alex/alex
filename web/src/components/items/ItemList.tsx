import { t } from "@lingui/core/macro";
import { ChevronRight } from "lucide-react";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { cn } from "cn";
import type { ProgressSnapshot } from "@/api/client";
import { Button, Spinner } from "@/components/kit/button";
import { Checkbox } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Group, Mark, Row, Tag } from "@/components/kit/parts";
import { MARKS, stateMeans, stateName, STATES, type Item, type ItemState } from "@/lib/items";
import { itemLine, waitOf } from "@/lib/itemWords";
import { useStage } from "@/lib/stage";
import type { Items } from "@/lib/useItems";
import { clockTime } from "@/lib/workStatus";

export const StateMark = ({ state }: { state: ItemState }) => <Mark {...MARKS[state]} />;
export const StateTag = ({ state }: { state: ItemState }) => <Tag {...MARKS[state]}>{stateName(state)}</Tag>;

export interface Pane { id: string; state: ItemState; quiet: boolean; items: Item[] }
/** By state, the latest on top. What is over is read a part at a time, so it has no number: it would be taken for all of it. Questions that were only answered have a group of their own, out of the way. */
export const panes = (items: Item[]): Pane[] => STATES.flatMap((state) => {
  const all = items.filter((it) => it.state === state), quiet = all.filter((it) => it.quiet), rest = all.filter((it) => !it.quiet);
  return [{ id: state, state, quiet: false, items: rest }, { id: "quiet", state, quiet: true, items: quiet }].filter((g) => g.items.length);
});

/** The same thing done over and over, a daily check for one, takes one line: the latest, and a way to the others. Two are still told apart at a glance, and what waits for him is never put away. */
const MANY = 3;
function alike(items: Item[], project: (it: Item) => string | undefined): Item[][] {
  const by = new Map<string, Item[]>();
  for (const it of items) { const key = it.title.trim() + "\n" + (project(it) ?? ""); by.set(key, [...by.get(key) ?? [], it]); }
  return [...by.values()].flatMap((same) => same.length < MANY || same[0]!.state === "you" || same[0]!.state === "stuck" ? same.map((it) => [it]) : [same]);
}

export interface Picking { on: boolean; has: (it: Item) => boolean; may: (it: Item) => boolean; turn: (items: Item[], on: boolean) => void }

export function ItemGroups({ of, data, now, current, project, onOpen, pick, at }: {
  of: Pane[]; data?: ProgressSnapshot; now?: string; current?: string; project: (it: Item) => string | undefined; onOpen: (it: Item) => void; pick: Picking; /** The group a link asked for */ at?: ItemState | null;
}) {
  const sought = useRef<HTMLElement>(null), [shut, setShut] = useState<Record<string, boolean>>({});
  useEffect(() => { sought.current?.scrollIntoView({ block: "start" }); }, [at, of.length > 0]);
  // One that was opened by a link, or with the arrows, may be further down.
  const open = useRef<HTMLDivElement>(null);
  useEffect(() => { if (now) open.current?.querySelector(`[data-item="${CSS.escape(now)}"]`)?.scrollIntoView({ block: "nearest" }); }, [now, of.length > 0]);
  return <Stack ref={open}>{of.map(({ id, state, quiet, items }) => {
    const name = quiet ? t`只是问答` : stateName(state), may = items.filter(pick.may), all = may.length > 0 && may.every(pick.has);
    const open = !(shut[id] ?? ((quiet || state === "off") && of.length > 1 && at !== state)) || items.some((it) => it.id === current && it.id === now);
    return (
      <Stack key={id} as="section" aria-label={name} data-item-group={id} ref={at === state && !quiet ? sought : undefined}>
        <Group name={name} count={!quiet && (state === "done" || state === "off") ? undefined : items.length} hint={quiet ? t`问一句答一句的，没有要做的` : stateMeans(state)} lead={<StateMark state={state} />} open={open} onOpenChange={(to) => setShut({ ...shut, [id]: !to })}>
          {pick.on && may.length > 1 && <Flex className="px-2 pb-1"><Checkbox label={t`全选${name}`} checked={all} some={may.some(pick.has)} onChange={(on) => pick.turn(may, on)} /><Text size="xs" tone="soft">{t`全选 ${may.length} 件`}</Text></Flex>}
          <Stack role="list" aria-label={name}>
            {(pick.on ? items.map((it) => [it]) : alike(items, project)).sort((a, b) => items.indexOf(a[0]!) - items.indexOf(b[0]!)).map(([it, ...rest]) => {
              const row = (it: Item) => <ItemRow key={it.id} it={it} data={data} project={project(it)} current={current === it.id} onOpen={onOpen} pick={pick} />;
              return rest.length ? <Same key={it!.id} n={rest.length + 1} title={it!.title} first={row(it!)} held={rest.some((x) => x.id === current)}>{rest.map(row)}</Same> : row(it!);
            })}
          </Stack>
        </Group>
      </Stack>
    );
  })}</Stack>;
}

function Same({ n, title, first, held, children }: { n: number; title: string; first: ReactNode; /** The open one is among them */ held: boolean; children: ReactNode }) {
  const [on, turn] = useState(false), open = on || held;
  return (
    <>
      {first}
      <Flex className="-mt-1 mb-1 px-2"><Button variant="ghost" size="xs" className="-ml-2 text-muted-foreground" data-same aria-expanded={open} aria-label={t`《${title}》同名 ${n} 条`} disabled={held} icon={<ChevronRight className={cn("transition-transform", open && "rotate-90")} />} onClick={() => turn(!on)}>{t`同名 ${n} 条`}</Button></Flex>
      {open && children}
    </>
  );
}

function ItemRow({ it, data, project, current, onOpen, pick }: { it: Item; data?: ProgressSnapshot; project?: string; current: boolean; onOpen: (it: Item) => void; pick: Picking }) {
  // What waits for its release says how far that is.
  const wait = it.state === "wait" ? waitOf(it, data) : undefined, stage = useStage(wait?.broke ? null : wait), line = stage?.line ?? itemLine(it, data), may = pick.may(it);
  return (
    <Row title={it.title} note={line && line !== it.title ? line : it.unsaid ? t`没有单独确认` : undefined} time={it.at ? clockTime(it.at) : ""} end={project} current={current}
      lead={pick.on ? <Checkbox label={t`选择 ${it.title}`} checked={pick.has(it)} disabled={!may} onChange={(on) => pick.turn([it], on)} /> : undefined}
      onOpen={() => pick.on && may ? pick.turn([it], !pick.has(it)) : onOpen(it)} hooks={{ "data-item": it.id, "data-state": it.state }} />
  );
}

const DRY = 3;
/** Older ones are read when the end of the list comes into view. When a few turns bring nothing that fits, it stops and asks. */
export function Older({ of, shown, view }: { of: Items["older"]; shown: number; /** A change of what is looked for starts again */ view: string }) {
  const end = useRef<HTMLDivElement>(null), [dry, setDry] = useState({ view, shown: -1, times: 0 });
  const rare = dry.view === view && dry.shown === shown && dry.times >= DRY;
  const turn = () => { setDry({ view, shown, times: dry.view === view && dry.shown === shown ? (dry.times % DRY) + 1 : 1 }); of.turn(); };
  useEffect(() => {
    if (!end.current || !of.more || of.turning || of.stuck || rare) return;
    const io = new IntersectionObserver(([seen]) => seen?.isIntersecting && turn(), { rootMargin: "600px 0px" });
    io.observe(end.current);
    return () => io.disconnect();
  });
  if (!of.more && !of.stuck) return null;
  return (
    <Flex ref={end} data-older className="h-10 shrink-0 px-2">
      {of.stuck ? <><Text size="xs" tone="soft">{t`更早的没读到`}</Text><Button size="xs" onClick={turn}>{t`重试`}</Button></>
        : rare && !of.turning ? <><Text size="xs" tone="soft">{t`已看过最近 ${of.seen} 条`}</Text><Button size="xs" onClick={turn}>{t`继续往前找`}</Button></>
        : <Spinner label={t`正在读更早的`} />}
    </Flex>
  );
}
