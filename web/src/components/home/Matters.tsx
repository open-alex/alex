import { t } from "@lingui/core/macro";
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { memo, useState, type ReactNode } from "react";
import { Link, useLocation } from "wouter";
import { api, type TimelineCheck, type TimelineRow } from "@/api/client";
import { plain } from "@/lib/plain";
import { TurnOf, WrittenAt } from "@/components/chat/DeviceFile";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { useSeen } from "@/lib/useSeen";
import { Failure } from "@/components/home/AnswerRow";
import { Files } from "@/components/home/Bubble";
import { Changed } from "@/components/home/Ran";
import { Reply } from "@/components/home/Reply";
import { Ways } from "@/components/home/Ways";
import { Conclusion } from "@/components/home/Words";
import { Button, Go } from "@/components/kit/button";
import { Flex, Text } from "@/components/kit/layout";
import { Mark, Panel } from "@/components/kit/parts";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { useRefreshWork } from "@/components/MissionActions";
import { TopicAdvice } from "@/components/topics/TopicAdvice";
import { TopicTool } from "@/components/topics/TopicMenu";
import { TopicName } from "@/components/topics/TopicName";
import type { Quoted } from "@/lib/choice";
import { MARKS } from "@/lib/items";
import { locale } from "@/i18n";
import { left } from "./left";
import { hourOf } from "./SaidRow";
import { useDeskTrace } from "./DeskControls";
import { standsOut, type Checked, type Matter, type needsOf } from "./sections";
import { useWhole } from "./useTimeline";
import "./matters.css";

/** 和右栏、事项页是同一套记号。等发布也是等条件，只是这里写明等的是什么。 */
const LOOKS = { owner: MARKS.you, broke: MARKS.stuck, failed: MARKS.stuck, shipping: MARKS.wait, progress: { tone: "calm" as const }, done: MARKS.done };
export type Stands = keyof typeof LOOKS;
/** 一件事现在怎么样了。 */
export function State({ of }: { of: Stands }) {
  return <><Mark {...LOOKS[of]} />{{ owner: t`等你`, broke: t`没做完`, failed: t`没通过`, shipping: t`等上线`, progress: t`有进展`, done: t`做完了` }[of]}</>;
}

/** 点开过的几格和几行，点进对话再回来还是那样。格里来了新进展，照旧开着。 */
const opened = new Map<string, boolean>();
/** 把这一行打开：它收在哪一格的「之前」里，就一起打开。 */
export function unfold(matter: Matter, id: string) {
  for (const r of matter.rows) opened.set(r.id, true);
  if (id !== matter.head.id) for (const r of matter.rows) opened.set("earlier " + r.id, true);
  opened.set("whole " + id, true);
}
/** 把这一次核对打开。它被后来的进展盖过去了，就连那一格一起打开。 */
export function unfoldCheck(id: string, matter?: Matter) {
  opened.set("check " + id, true);
  opened.set("last check " + id, true);
  if (matter && !current(matter)) for (const r of matter.rows) opened.set(r.id, true);
}
/** 最近一次核对比格子里写的新，才写在外面。 */
const current = ({ checks, head }: Matter) => {
  const last = checks.at(-1);
  return last && Date.parse(last.at) > Date.parse(head.at) ? last : undefined;
};
/** 新来的一行还没有记过，格里别的行开着，它就也开着。 */
function useOpened(of: string, rows: { id: string }[]) {
  const [, again] = useState(0);
  const open = rows.some((r) => opened.get(of + r.id));
  return [open, () => {
    for (const r of rows) opened.set(of + r.id, !open);
    again((n) => n + 1);
  }] as const;
}

interface Acts {
  onAsked: (id: string) => boolean;
  onGoOn: (thread: string) => void;
  onQuote: (it: Quoted) => void;
  onOwner: () => void;
  /** 每一行是那条对话连着第几次停在同一个原因上。 */
  times: Map<string, number>;
}
interface GroupProps extends Acts {
  matters: Matter[];
  checked: Checked[];
  needs: ReturnType<typeof needsOf>;
  /** 上面写的是哪一天，别的日子要写明。 */
  day: string;
  fresh: (id: string) => boolean;
}

/** 两次对话之间别处的动静，合成一组。 */
export function Matters({ matters, checked, ...rest }: GroupProps) {
  return (
    <section className="companion-vrow hm-matters" aria-label={t`事项动态`} data-matters>
      <div className="hm-matters-head">{t`事项动态`}<span data-count>{matters.length + checked.length}</span></div>
      {matters.map((m) => <Cell key={m.key} matter={m} {...rest} />)}
      {checked.map((c) => <CheckedLine key={c.key} of={c} day={rest.day} />)}
    </section>
  );
}

const sameDay = (a: string, b: string) => new Date(a).toDateString() === new Date(b).toDateString();
const timeOf = (at: string, day: string) => sameDay(at, day) ? hourOf(at) : `${new Date(at).toLocaleDateString(locale, { month: "2-digit", day: "2-digit" })} ${hourOf(at)}`;
const told = (r: TimelineRow) => r.kind === "news" ? r.id.startsWith("desk-left-") ? t`没处理` : t`定时` : undefined;
const Label = ({ row }: { row: TimelineRow }) => <span className="hm-matter-state" data-state={row.stands ?? row.kind}>{told(row) ? <><Mark tone="calm" dashed />{told(row)}</> : <State of={row.stands ?? "progress"} />}</span>;

/** 一件事一格。等他定的单独放，整句写出来，按钮就在这儿。 */
export function Cell({ matter, needs, day, fresh, alone = false, ...acts }: Omit<GroupProps, "matters" | "checked"> & { matter: Matter; alone?: boolean }) {
  const { rows, head, earlier, name, checks } = matter, { thread } = head, last = current(matter);
  const [open, toggle] = useOpened("", rows);
  const [all, toggleAll] = useOpened("earlier ", earlier);
  useSeen(thread.id, false, 0, head.unread_reply ? head.id : undefined);
  const out = earlier.filter((r) => standsOut(r) || needs(r).length > 0);
  return (
    <div className={(alone ? "companion-vrow is-alone " : "") + "hm-matter"} data-line={head.id} data-part={matter.key} data-answer={head.id} data-kind={head.kind} data-alex-news={head.kind === "news" ? "" : undefined} data-owner-receipt={head.kind === "receipt" ? "" : undefined}
      data-matter={thread.id} data-stands={head.stands ?? "progress"} data-alone={alone || undefined} data-open={open || undefined} data-fresh={fresh(head.id) || undefined}>
      <button type="button" className="hm-matter-hit" data-f="cell" aria-expanded={open} onClick={toggle}>
        <span className="hm-matter-line"><Label row={head} /><span className="hm-matter-title ell" title={name}>{name}</span>{thread.topic && thread.topic.title !== name && <span className="hm-matter-topic ell">{thread.topic.title}</span>}<time dateTime={head.at}>{timeOf(head.at, day)}</time><Icon name="chev" className="xs" /></span>
        {!open && <span className="hm-matter-brief">{plain(head.brief || head.text)}</span>}
      </button>
      {last && <Check of={last} day={day} all={checks} />}
      {open && <Entry row={head} onAsked={acts.onAsked} onQuote={acts.onQuote} />}
      <Stuck row={head} needs={needs(head)} {...acts} />
      {/* 收在里面就看不见了，没处理的留在外面。 */}
      {!(open && all) && out.map((r) => <div key={r.id} className="hm-matter-out" data-out={r.id}><Before row={r} day={day} /><Stuck row={r} needs={needs(r)} {...acts} /></div>)}
      {open && earlier.length > 0 && (
        <div className="hm-earlier">
          <button type="button" className="hm-earlier-hit" data-f="earlier" aria-expanded={all} onClick={toggleAll}><Icon name="chev" className="xs" />{t`之前 ${earlier.length} 次进展`}</button>
          {all && earlier.map((r) => <Earlier key={r.id} row={r} day={day} needs={needs(r)} {...acts} />)}
        </div>
      )}
      {open && <Checks of={checks.filter((c) => c !== last)} day={day} />}
    </div>
  );
}

const Checks = ({ of, day }: { of: TimelineCheck[]; day: string }) => of.length > 0 && <div className="hm-earlier">{of.map((c) => <Check key={c.id} of={c} day={day} />)}</div>;

/** 一次核对：只写时间，点开才是总台那一轮的全文。写着最近一次的给 all，开着时来了新的也不合上。 */
function Check({ of, day, all }: { of: TimelineCheck; day: string; all?: TimelineCheck[] }) {
  const [open, toggle] = useOpened(all ? "last check " : "check ", all ?? [of]);
  return (
    <div className="hm-check" data-check={of.id}>
      <button type="button" className="hm-earlier-hit" data-f="check" aria-expanded={open} onClick={toggle}><Icon name="chev" className="xs" />{t`${timeOf(of.at, day)} 核对过，没有新进展`}</button>
      {open && <CheckText of={of} />}
    </div>
  );
}

/** 线上没有这件事的格子，只写一行。 */
function CheckedLine({ of: { name, checks }, day }: { of: Checked; day: string }) {
  const last = checks.at(-1)!, [open, toggle] = useOpened("last check ", checks);
  return (
    <div className="hm-matter" data-line={"check " + last.id} data-check={last.id} data-checked>
      <button type="button" className="hm-matter-hit" data-f="check" aria-expanded={open} onClick={toggle}>
        <span className="hm-matter-line"><span className="hm-matter-state"><Mark tone="calm" dashed />{t`没有新进展`}</span><span className="hm-matter-title ell" title={name}>{name}</span><time dateTime={last.at}>{t`${timeOf(last.at, day)} 核对过`}</time><Icon name="chev" className="xs" /></span>
      </button>
      {open && <><CheckText of={last} /><Checks of={checks.slice(0, -1)} day={day} /></>}
    </div>
  );
}

function CheckText({ of }: { of: TimelineCheck }) {
  const whole = useWhole(of.id, true), trace = useDeskTrace(of.thread.id);
  return (
    <div className="hm-matter-body">
      {whole.data ? <WrittenAt value={of.at}><Conclusion whole={{ ...whole.data, session_id: whole.data.session_id }} /></WrittenAt>
        : whole.isError ? <p role="alert" className="hm-note">{t`没读到`} <Button size="xs" onClick={() => void whole.refetch()}>{t`重试`}</Button></p> : <Spin />}
      <Flex className="hm-foot">
        {!!whole.data?.tool_runs?.length && trace && <button type="button" className="companion-msg-foot-btn" data-f="proc" onClick={() => trace(of.id)}>{t`过程 ${whole.data.tool_runs.length} 步`}<Icon name="chev" className="xs" /></button>}
        {!of.thread.desk && <Link href={`/c/${of.thread.id}?reply=${encodeURIComponent(of.id)}`} className="companion-msg-foot-btn" data-f="thread">{t`打开对话`}<Icon name="chev" className="xs" /></Link>}
      </Flex>
    </div>
  );
}

const Before = ({ row, day, children }: { row: TimelineRow; day: string; children?: ReactNode }) => <span className="hm-matter-line"><Label row={row} /><span className="hm-matter-brief">{plain(row.brief || row.text)}</span><time dateTime={row.at}>{timeOf(row.at, day)}</time>{children}</span>;

/** 这件事更早的一次进展。 */
function Earlier({ row, day, needs, ...acts }: Acts & { row: TimelineRow; day: string; needs: NonNullable<TimelineRow["needs"]> }) {
  const [open, toggle] = useOpened("whole ", [row]);
  return (
    <div className="hm-earlier-row" data-earlier={row.id} data-stands={row.stands}>
      <button type="button" className="hm-matter-hit" aria-expanded={open} onClick={toggle}><Before row={row} day={day}><Icon name="chev" className="xs" /></Before></button>
      {open && <Entry row={row} onAsked={acts.onAsked} onQuote={acts.onQuote} />}
      <Stuck row={row} needs={needs} {...acts} />
    </div>
  );
}

/** 不点开也要看得到的：为什么没做完、要他选的、要他办的。 */
function Stuck({ row, needs, times, onGoOn, onOwner }: Pick<Acts, "times" | "onGoOn" | "onOwner"> & { row: TimelineRow; needs: NonNullable<TimelineRow["needs"]> }) {
  const choice = row.choice?.state === "open" && row.choice;
  if (row.kind !== "failed" && !choice && !needs.length) return null;
  return <div className="hm-matter-stuck">{row.kind === "failed" && <Failure row={row} times={times.get(row.id)} onGoOn={onGoOn} />}{choice && <Ways of={choice} />}<Needed thread={row.thread.id} needs={needs} onOwner={onOwner} /></div>;
}

/** 给他的结论全文，和从这里能去的地方。 */
const Entry = memo(function Entry({ row, onAsked, onQuote }: Pick<Acts, "onAsked" | "onQuote"> & { row: TimelineRow }) {
  const [, navigate] = useLocation();
  const { thread } = row, failed = row.kind === "failed", id = failed ? row.wrote : row.id;
  // 总台的对话就是这一页：过程在旁边打开，对话去做这件事的那一条。
  const trace = useDeskTrace(thread.id), there = trace ? row.matter?.thread_id && `/c/${row.matter.thread_id}` : `/c/${thread.id}?reply=${encodeURIComponent(row.id)}`;
  const whole = useWhole(id ?? "", !!id && !id.endsWith(":end"));
  const asked = row.to?.[0] ?? row.asked;
  const quoted = id?.endsWith(":end") ? undefined : id;
  const toSteps = () => {
    if (trace) return trace(row.id);
    left.steps.set(row.turn ?? row.id, "all");
    navigate(there!);
  };
  return (
    <div className="hm-matter-body">
      <Reply
        alone={!whole.data && !row.text}
        copy={whole.data ? whole.data.final ?? whole.data.text : row.text}
        onQuote={quoted ? () => onQuote({ id: quoted, who: thread.title, text: (row.brief || row.text).slice(0, 80), thread }) : undefined}
        of={whole.data ? "full" : "short"}
        tools={<TopicTool thread={thread} />}
        below={
          <>
            <Files files={row.attachments} />
            {row.topic_advice && <TopicAdvice thread={thread.id} advice={row.topic_advice} />}
            {row.choice && row.choice.state !== "open" && <Ways of={row.choice} />}
            {whole.isError && !whole.data && <p role="alert" className="hm-note">{t`没读到`} <Button size="xs" onClick={() => void whole.refetch()}>{t`重试`}</Button></p>}
          </>
        }
        foot={
          <>
            {whole.isLoading && !!id && <Spin />}
            {!!row.steps && <button type="button" className="companion-msg-foot-btn" data-f="proc" onClick={toSteps}>{t`过程 ${row.steps} 步`}<Icon name="chev" className="xs" /></button>}
            {row.files && <Changed files={row.files} onOpen={toSteps} />}
            {there && <Link href={there} className="companion-msg-foot-btn" data-f="thread">{t`打开对话`}<Icon name="chev" className="xs" /></Link>}
            <TopicName of={thread} />
            {asked && (
              <button type="button" data-answers className="companion-msg-foot-btn hm-report-asked" title={t`回到这句话`} onClick={() => onAsked(asked.id) || navigate(`/c/${thread.id}?reply=${encodeURIComponent(asked.id)}`)}>
                <Icon name="reply" className="xs" /><span className="ell">{t`你说的：${asked.text}`}</span>
              </button>
            )}
          </>
        }
      >
        <WrittenAt value={row.at}>
          {whole.data ? <Conclusion whole={{ ...whole.data, session_id: whole.data.session_id ?? row.session_id }} /> : (
            <TurnOf value={row.session_id ?? ""}><div className="md hm-c" data-turn-answer><MarkdownMessage content={row.brief || row.text} tableSource="preview" /></div></TurnOf>
          )}
        </WrittenAt>
        {whole.data?.truncated && there && <Link href={there} className="hm-rest">{t`后面还有，打开对话看完`}</Link>}
      </Reply>
    </div>
  );
});

/** 这件事要他办的，按钮就在原处。和右栏那一件是同一条登记，在哪边办都一样。 */
export function Needed({ thread, needs, onOwner }: { thread: string; needs: NonNullable<TimelineRow["needs"]>; onOwner: () => void }) {
  const qc = useQueryClient(), refresh = useRefreshWork();
  const settle = useMutation({
    mutationFn: ({ it, act }: { it: (typeof needs)[number]; act: "complete" | "shelve" }) => api.changeThread(thread, { settle: act, remainder_id: it.id, remainder_version: it.version }),
    onSettled: () => Promise.all([refresh(), qc.invalidateQueries({ queryKey: ["timeline"] })]),
  });
  return needs.map((it) => it.id ? (
    <Panel key={it.id} tone="warn" title={it.title} hooks={{ "data-need": it.id }} foot={<Flex className="flex-wrap gap-2">
      <Go to={`/c/${thread}`} variant="secondary">{t`去对话里答复`}</Go>
      <Button size="sm" variant="secondary" disabled={settle.isPending} onClick={() => settle.mutate({ it, act: "complete" })}>{t`完成`}</Button>
      <Button size="sm" variant="ghost" disabled={settle.isPending} onClick={() => settle.mutate({ it, act: "shelve" })}>{t`放下`}</Button>
    </Flex>}>{settle.isError && settle.variables.it.id === it.id && <Text size="xs" tone="bad" role="alert" block>{settle.error.message}</Text>}</Panel>
  ) : <Button key="approval" data-asks onClick={onOwner}>{t`等你批准，点开看`}</Button>);
}
