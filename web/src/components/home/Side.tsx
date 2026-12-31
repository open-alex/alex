import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Link } from "wouter";
import { api, type OwnerChoice, type ProgressItem, type ProgressSnapshot } from "@/api/client";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { AgentInbox, AgentInboxCard, type AgentInboxCardProps } from "@/components/affect/agent-inbox";
import { CriteriaStatus, TaskPane, type TaskTopic, type TaskView } from "./TaskPane";
import { DeleteMission } from "@/components/DeleteMission";
import { DeliveryChecklist } from "@/components/DeliveryChecklist";
import { Clock } from "@/components/home/Clock";
import { Acts } from "@/components/home/Need";
import { Publishing, type Releases as Released } from "@/components/home/Publishing";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { Sheet } from "@/components/look/Menu";
import { OwnerNotice } from "@/components/OwnerNotice";
import { ApprovalRow, askedWhat, choiceActs, groupAskActs, groupAskFound, Holds, marked, ownerPhase, progressActs, rowProps, Rows, Uncommitted, Unsent, useToApprove, useUnheardWord, waited, whyAsked, type OwnerAct, type RowProps } from "@/components/OwnerList";
import { WaitContext } from "@/components/WaitContext";
import { ownerKey, useKeptRows, useOwnerRows, type KeptRows, type OwnerRows } from "@/lib/useOwnerRows";
import { brokeOff, clockTime, forOwner, goesOn, stateLine, useWorkStatus, useWorkTitle, waitTime } from "@/lib/workStatus";
import { DeskList } from "./DeskList";
import "./inbox.css";

const SHORT = 5;
/** sought：他从别处点过来，要看的就是「发布」。 */
type Releases = Released & { sought?: boolean; onSeen?: () => void };
const TOLD_MS = 8000;

/** 等他的（没做完的也在里面）、在做的、还没开始的。同一份清单，桌面放右栏，手机放抽屉。 */
export function useWork(onGoOn: (thread: string, words?: string) => void | Promise<void>, scope?: string, topic?: TaskTopic | null) {
  const [selected, select] = useState<{ scope?: string; view: TaskView | null }>();
  // The timeline passes null when showing every topic. Keep its open list
  // through navigation, but never carry a selected task into another scope.
  const keepList = topic !== undefined && typeof selected?.view === "string";
  const view = selected?.scope === scope ? selected?.view : keepList ? "list" : null;
  const pick = (view: TaskView | null) => select({ scope, view });
  // 摊开的卡片记在这里：去看一眼任务详情、关上抽屉再回来，还是摊开的。
  const [opened, setOpened] = useState<ReadonlyMap<string, boolean>>(new Map());
  const unfold = (key: string, open: boolean) => setOpened((was) => new Map(was).set(key, open));
  const progress = useWorkStatus();
  const data = progress.data, now = progress.dataUpdatedAt;
  const titleOf = useWorkTitle();
  const named = (items: ProgressItem[] = []) => items.map((item) => ({ ...item, title: titleOf(item) }));
  const waits = forOwner(data), doing = data?.doing ?? [], idle = data?.idle ?? [];
  // The main conversation switch only affects routing. The original task
  // browser is still available for history, topic scope and detailed review.
  const matters = topic !== undefined ? data?.desk ?? (typeof view !== "string" ? data?.home : undefined) : undefined;
  // The home workspace index follows the list's topic filter, but has no task count.
  const workspaces = topic === undefined || !data?.can_answer ? [] : (data.workspaces ?? []).filter((item) =>
    item.thread_id && (!topic || view !== "list" || topic.members?.threads.includes(item.thread_id)));
  const grouped = data?.desk && matters;
  const asking = grouped?.filter((it) => it.state === "owner");
  const decisions = asking ?? [...waits, ...(matters?.filter(it => it.remainder && it.state === "owner") ?? [])];
  const active = grouped?.filter((it) => it.state === "doing") ?? doing;
  const titles = new Map(matters?.map((m) => [m.id, m.title]));
  const actions = grouped ? named([...waits, ...doing].filter((it) => it.matter)).map((it) =>
    ({ ...it, title: titles.get(it.matter!) || it.title })) : named(waits.slice(0, SHORT));
  const owner = useOwnerRows(actions, now);
  // 只有一件在等就直接摊开，一下就能批。记下来，后面又来几件它也不收回去；他自己收起的不再摊开。
  const pending = asking ? owner.rows.filter((r) => r.item.matter === asking[0]?.id && !doing.some((it) => ownerKey(it) === r.key)) : owner.rows;
  const only = decisions.length === 1 && pending.length === 1 ? pending[0]!.key : "";
  useEffect(() => {
    if (only) setOpened((was) => (was.has(only) ? was : new Map(was).set(only, true)));
  }, [only]);
  return {
    data, now, waits, doing, idle, workspaces, onGoOn, view, pick, unfold, owner, matters, decisions, active,
    isOpen: (key: string) => opened.get(key) ?? key === only, topic: topic ?? undefined,
    runs: useKeptRows(grouped ? [] : named(doing.slice(0, SHORT)), runKey, now),
    parked: named(idle.slice(0, SHORT)),
  };
}
type Work = ReturnType<typeof useWork>;
const runKey = (item: ProgressItem) => (item.mission_id || item.thread_id || item.title);
const pathOf = (item: ProgressItem) => item.path || (item.thread_id ? `/c/${item.thread_id}` : item.mission_id ? `/missions/${item.mission_id}` : "");
/** 排队的和设备不在的没有在做。 */
const heldUp = (item: ProgressItem) => ["queued", "offline"].includes(item.phase);

function Card({ name, bar, dot, count, all, children, ...rest }: { name: string; bar: string; dot: string; count: number; /** 只列了前几件，全部在哪。 */ all: string; children: ReactNode }) {
  return (
    <section className="companion-panel-card" aria-label={name} {...rest}>
      <div className="companion-panel-card-head" data-bar={count ? bar : undefined}>
        <span className="companion-panel-card-title"><span className="companion-panel-dot" data-s={count ? dot : ""} /><span>{name}</span></span>
        {" "}<span className="companion-sec-count num">{count || ""}</span>
      </div>
      <div className="companion-sec-body">
        {children}
        <All count={count} show={all} />
      </div>
    </section>
  );
}

const All = ({ count, show }: { count: number; show: string }) => count > SHORT && <Link href={`/progress?show=${show}`} className="hm-all">{t`查看全部 · ${count}`}</Link>;

/** 刚办好的是哪一件，看得清了就收走，不在右栏留一整天。 */
export function Receipt({ of }: { of: Pick<KeptRows<unknown>, "receipt" | "setReceipt" | "note"> }) {
  const { receipt, setReceipt, note } = of;
  useEffect(() => {
    if (!receipt) return;
    const id = window.setTimeout(() => setReceipt(""), TOLD_MS);
    return () => window.clearTimeout(id);
  }, [receipt, setReceipt]);
  return receipt && <div ref={note} tabIndex={-1} role="status" className="hm-note">{receipt}</div>;
}

function Workspaces({ items, onFollow }: { items: ProgressItem[]; onFollow?: () => void }) {
  if (!items.length) return null;
  return (
    <div className="ax-tasks" data-workspaces>
      <details className="ax-task-other">
        <summary className="ax-task-label"><Icon name="chev" className="xs" />{t`工作区改动`}<span>{items.length}</span></summary>
        {items.map((item) => (
          <Link className="ax-task-link" key={item.copy ?? item.thread_id} href={`/c/${item.thread_id}`} onClick={onFollow}>
            <span title={item.title}>{item.title}</span>
            <time dateTime={item.since} title={waitTime(item.since)}>{clockTime(item.since)}</time>
            <small title={item.detail}>{item.detail}</small>
            <Icon name="chev" className="xs" />
          </Link>
        ))}
      </details>
    </div>
  );
}

export function Side({ work, onFollow, releases }: { work: Work; onFollow?: () => void; /** 只有总台写 */ releases?: Releases }) {
  const { data, now, waits, doing, idle, owner, runs, parked, onGoOn } = work;
  const { info, gone, unread, nodeName } = useToApprove(owner);
  if (!data) return null;
  const panelClass = releases ? "hm-side graphite-page home-rail" : "hm-side";
  const workspaces = <Workspaces items={work.workspaces} onFollow={onFollow} />;
  if (work.view && !(work.matters && typeof work.view === "string")) return <div className={panelClass} data-work-panel data-now>
    <TaskPane view={work.view} data={data} now={now} pick={work.pick} topic={work.topic} onFollow={onFollow} />
    {typeof work.view === "string" && workspaces}
    {releases && typeof work.view === "string" && <Publishing of={releases} sought={releases.sought} onSeen={releases.onSeen} />}
  </div>;
  const card = (key: string): CardState => ({ home: !!data.home && !!work.matters, open: work.isOpen(key), onOpenChange: (open) => work.unfold(key, open) });
  const goOn = (it: ProgressItem) => onGoOn(it.thread_id!);
  const action = (own: RowProps<ProgressItem>, settle?: ReactNode) => own.row.item.approval_id ? <InboxApproval key={own.row.key} card={card(own.row.key)} own={own} now={now} info={info(own.row.item)} gone={gone(own.row.item)} unread={unread} nodeName={nodeName} />
    : own.row.item.group_ask ? <GroupAskRow key={own.row.key} card={card(own.row.key)} own={own} now={now} onWrite={() => owner.ask(own.row.item, "reply")} />
    : own.row.item.choice ? <ChoiceRow key={own.row.key} card={card(own.row.key)} own={own} now={now} choice={own.row.item.choice} />
    : <WorkRow key={own.row.key} settle={settle} card={card(own.row.key)} own={own} now={now} data={data} ask={owner.ask} onReview={() => work.pick({id: own.row.item.mission_id!, thread: own.row.item.thread_id})} onGoOn={goesOn(own.row.item) ? goOn : undefined} />;
  const matters = work.matters;
  // The actionable inbox owns the ordering and lifetime of its rows.
  // In particular, a pending approval stays under the pointer while it
  // shows its receipt, even after the Hub has advanced the conversation.
  const liveCards = (settle?: (item: ProgressItem) => ReactNode, remaining: ReactNode[] = []) => <>
      <AgentInbox title={t`等你`} count={waits.length + remaining.length} data-owner-card>
        <Rows rows={owner} className="ui-ai__cards">
          {own => action(own, settle?.(own.row.item))}
        </Rows>
        {remaining}
        {!remaining.length && !waits.length && !owner.rows.length && <p className="companion-quiet-note">{t`没有要你定的`}</p>}
        <All count={waits.length} show={data.owner.length ? "owner" : "outcome_unknown"} />
        <Receipt of={owner} />
      </AgentInbox>
      <Card name={t`正在做`} data-task-group={work.matters && doing.length ? "doing" : undefined} bar="doing" dot="run" count={doing.length} all="doing" data-doing-card>
        <Rows rows={runs}>{(own) => <RunRow key={own.row.key} own={own} home={!!work.matters} />}</Rows>
        {!doing.length && !runs.rows.length && <p className="companion-quiet-note">{t`没有在做的`}</p>}
        <Receipt of={runs} />
      </Card>
  </>;
  if (matters && data.home) {
    return <div className={panelClass} data-work-panel data-now>
      <DeskList work={work} items={matters} live={liveCards} />
      {workspaces}
      {releases && <Publishing of={releases} sought={releases.sought} onSeen={releases.onSeen} />}
    </div>;
  }
  if (matters) {
    const running = new Set(doing.map(ownerKey));
    return <div className={panelClass} data-work-panel data-now>
      <Rows rows={owner} arrange={(actions) => <DeskList work={work} items={matters} actions={actions} />}>
        {(own) => running.has(own.row.key) ? <RunRow key={own.row.key} own={own} /> : action(own)}
      </Rows>
      <Receipt of={owner} />
      {workspaces}
      {releases && <Publishing of={releases} sought={releases.sought} onSeen={releases.onSeen} />}
    </div>;
  }
  return (
    <div className={panelClass} data-work-panel data-now>
      <button type="button" className="ax-task-switch" onClick={() => work.pick("list")}>
        <Icon name="list" /><span>{t`任务清单`}</span><Icon name="chev" className="xs" />
      </button>
      {liveCards()}
      {idle.length > 0 && (
        <details className="ax-task-other" data-idle-card>
          <summary className="ax-task-label"><Icon name="chev" className="xs" />{t`待开始`}<span className="num">{idle.length}</span></summary>
          {parked.map((item) => <ParkedRow key={runKey(item)} item={item} canDelete={data.can_answer} />)}
          {idle.length > SHORT && <Link href="/progress?show=idle" className="hm-all">{t`查看全部 · ${idle.length}`}</Link>}
        </details>
      )}
      {workspaces}
      {releases && <Publishing of={releases} sought={releases.sought} onSeen={releases.onSeen} />}
    </div>
  );
}

type CardState = Pick<AgentInboxCardProps, "open" | "onOpenChange"> & { home?: boolean };

const Waited = ({ item, now }: { item: ProgressItem; now: number }) => <span data-waited title={waitTime(item.since)}>{waited(item, now)}</span>;

/** 等他的一张卡：收着写是什么、哪一种、等了多久，摊开才有内容和按钮。 */
function InboxRow({ own, now, card, failed, title, text, brief, word, meta, to = pathOf(own.row.item), notice, acts, children, ...rest }: {
  own: RowProps<ProgressItem>;
  now: number;
  card: CardState;
  failed?: boolean;
  title: string;
  text?: ReactNode;
  /** 摊开的里面有全文。 */
  brief?: boolean;
  word?: string;
  meta?: ReactNode;
  to?: string;
  /** 收着也要看得到的。 */
  notice?: ReactNode;
  acts: OwnerAct[];
  children?: ReactNode;
}) {
  const { item } = own.row;
  const mission = item.mission_id && `/missions/${item.mission_id}`;
  const opens = to.startsWith("/c/") ? t`打开对话` : to === "/automations" ? t`打开自动化` : t`打开`;
  return (
    <AgentInboxCard data-progress-card data-desk-matter={card.home ? item.matter : undefined} {...rowProps(own)} {...rest} open={card.open} onOpenChange={card.onOpenChange} title={title} description={text} brief={brief} meta={meta} notice={item.unsent ? <>{notice}<Unsent item={item} /></> : notice}
      status={failed ? "failed" : "waiting"} word={word} time={<Waited item={item} now={now} />}>
      {children && <div className="hm-sw-more">{children}</div>}
      {acts.length > 0 && <Acts own={own} acts={acts} />}
      {(to || mission) && (
        <div className="hm-in-links">
          {to && to !== mission && <Link href={to} className="hm-to hm-soft" title={opens}>{opens}</Link>}
          {mission && <Link href={mission} className="hm-to hm-soft">{t`事项详情`}</Link>}
        </div>
      )}
    </AgentInboxCard>
  );
}

/** 等他批准的一步。摊开的内容和按钮就是各处共用的那张审批卡。 */
function InboxApproval({ card, ...row }: { card: CardState } & Parameters<typeof ApprovalRow>[0]) {
  const { own, now, info, gone, nodeName } = row, { item, doing, said } = own.row;
  return (
    <InboxRow own={own} now={now} card={card} data-approval-row acts={[]} title={info?.Shown.title ?? item.detail}
      word={gone && !doing && !said ? t`这一步已经处理过了` : t`等你批准`}
      text={<span title={t`所属对话：${item.title}`}>{item.title}</span>}
      meta={<>{info?.Shown.kind ?? t`审批`}{info?.NodeID && ` · ${nodeName(info.NodeID)}`}</>}>
      <ApprovalRow {...row} bare />
    </InboxRow>
  );
}

/** 群里的一问，机器人拿不准，或者没答上。 */
function GroupAskRow({ own, now, card, onWrite }: { card: CardState; own: RowProps<ProgressItem>; now: number; onWrite: () => void }) {
  const { item } = own.row, ask = item.group_ask!;
  const failed = ask.state === "failed", found = ask.found ?? [], about = groupAskFound(ask);
  return (
    <InboxRow own={own} now={now} card={card} failed={failed} title={askedWhat(ask)} to="" data-group-ask acts={groupAskActs(ask, own, onWrite)}
      word={failed ? t`没答上` : t`拿不准`} text={ask.group ? t`${ask.by} · 群「${ask.group}」` : ask.by}>
      {about.length > 0 && (
        <p className="hm-sub">
          {t`草稿没有发出去，里面可能带出${about.join(t`、`)}。`}
          {ask.profile && found.every((f) => f.kind === "code") && <Trans>这些要是可以说，到<Link className="hm-to" href={"/profiles/" + ask.profile}>它的机器人档案</Link>里打开「可以讲代码细节」，以后就直接答。</Trans>}
        </p>
      )}
      {ask.why && <p className="hm-sub">{ask.why}</p>}
      {ask.draft && <blockquote data-draft aria-label={t`草稿`} tabIndex={0} className="hm-draft">{marked(ask.draft, found.map((f) => f.text))}</blockquote>}
    </InboxRow>
  );
}

/** 拿不准的，要他选一个做法。 */
function ChoiceRow({ own, now, card, choice: c }: { card: CardState; own: RowProps<ProgressItem>; now: number; choice: OwnerChoice }) {
  const { item } = own.row;
  return (
    <InboxRow own={own} now={now} card={card} title={item.title} text={c.question} brief word={t`等你选`} data-choice={c.id} acts={choiceActs(c, item.title, own)}>
      <div className="md hm-c hm-way-q"><MarkdownMessage content={c.question} /></div>
      {item.notice && <span className="hm-sub"><OwnerNotice notice={item.notice} /></span>}
    </InboxRow>
  );
}

/** 没做完、等你确认、等得太久的。总台右栏里是一张卡，对话里就是一行。 */
export function WorkRow({ own, now, data, ask, onGoOn, onReview, compactCriteria, card, settle: deskButtons }: { settle?: ReactNode; /** 总台右栏里的才有 */ card?: CardState; compactCriteria?: boolean; onReview?: () => void; own: RowProps<ProgressItem>; now: number; data: ProgressSnapshot; ask: OwnerRows["ask"]; onGoOn?: (item: ProgressItem) => void | Promise<void> }) {
  const { item } = own.row;
  const wait = data.conditions?.find((w) => w.id === item.wait_id);
  const stuck = wait?.state === "waiting" && item.phase === "waiting" ? wait : undefined;
  const phase = ownerPhase(item), word = phase && !item.detail.includes(phase) ? phase : undefined;
  const { lost, settle } = useUnheardWord(item, true);
  const to = pathOf(item), failed = brokeOff(item);
  const acts = progressActs(item, own, { canAnswer: data.can_answer, ask, onGoOn });
  const unheard = lost && (
    <div role="status" data-unheard className="hm-sub">
      {t`没等到回音，不知道送到没有`}「{lost.text}」
      <button type="button" className="ibtn sm" aria-label={t`不管它了`} title={t`不管它了`} onClick={() => settle(lost)}><Icon name="x" className="xs" /></button>
    </div>
  );
  const about = (
    <>
      <Holds item={item} />
      <Uncommitted files={item.files} />
      {!card && unheard}
      {item.notice && <span className="hm-sub"><OwnerNotice notice={item.notice} /></span>}
      <DeliveryChecklist checks={item.evidence} />
      <CriteriaStatus item={item} compact={compactCriteria} onReview={onReview} canAnswer={data.can_answer} />
    </>
  );
  if (card && item.phase === "unsent") return (
    <article data-progress-card {...rowProps(own)} className="ui-ai__card hm-unsent-card">
      <Unsent item={item} />
    </article>
  );
  if (card) return (
    <InboxRow own={own} now={now} card={card} failed={failed} title={item.title} text={stuck ? whyAsked(stuck) : item.detail} word={word} meta={item.trigger_id && t`定时任务`} notice={unheard} acts={acts}>
      {stuck && <WaitContext wait={stuck} compact />}
      {about}
      {deskButtons && <div inert={!!(own.row.said || own.row.doing)} className={own.row.said || own.row.doing ? "invisible" : undefined}>{deskButtons}</div>}
    </InboxRow>
  );
  const copy = (
    <>
      <span className="companion-orow-ic" data-tone={failed ? "error" : "attention"}><Icon name={failed ? "x" : item.phase === "confirm" ? "check" : "hourglass"} /></span>
      <span className="companion-orow-copy">
        <span className="companion-orow-title">{item.title}</span>
        <span className="companion-orow-sub">
          {item.trigger_id && <>{t`定时任务`} · </>}
          {word && <>{word} · </>}
          <Waited item={item} now={now} />
          {!stuck && item.detail && <> · {item.detail}</>}
        </span>
      </span>
    </>
  );
  const from = item.mission_id && to !== `/missions/${item.mission_id}` && <span className="hm-sub"><Link className="hm-to hm-soft" href={`/missions/${item.mission_id}`}>{t`事项详情`}</Link></span>;
  return (
    <article data-progress-card {...rowProps(own)} className="hm-sw">
      {to ? <Link href={to} className="hm-sw-main" title={to.startsWith("/c/") ? t`打开对话` : to === "/automations" ? t`打开自动化` : t`打开`}>{copy}</Link> : <div className="hm-sw-main">{copy}</div>}
      <div className="hm-sw-more">
        {stuck && <><b>{whyAsked(stuck)}</b><WaitContext wait={stuck} compact /></>}
        {about}
      </div>
      {acts.length > 0 ? <Acts own={own} acts={acts} tail={from} /> : from && <div className="hm-sw-acts">{from}</div>}
    </article>
  );
}

/** 正在做的：哪件、到哪一步、多久了，能停下。 */
function RunRow({ own, home }: { own: RowProps<ProgressItem>; home?: boolean }) {
  const { row, still } = own, { item, doing, said } = row;
  const idle = heldUp(item);
  return (
    <article data-progress-card data-desk-matter={home ? item.matter : undefined} {...rowProps(own)} className="hm-sr">
      <Link href={pathOf(item)} className="hm-sw-main" title={t`打开《${item.title}》`}>
        <span className="companion-orow-ic" data-tone={idle ? undefined : "working"}>{idle ? <Icon name="hourglass" /> : <Spin />}</span>
        <span className="companion-orow-copy"><span className="companion-orow-title ell">{item.title}</span><span className="companion-orow-sub ell" data-pace>{said ?? stateLine(item)}</span></span>
        {!idle && <Clock since={item.since} className="companion-orow-meta num" />}
      </Link>
      {item.thread_id && (
        <span data-choices>
          <button type="button" className="ibtn sm hm-sr-stop" aria-label={item.checking ? t`停止检查` : t`停下：${item.title}`} title={item.checking ? t`停止检查` : t`停下`}
            aria-disabled={!still || !!doing || !!said || undefined}
            onClick={() => own.run(row, t`已停下`, () => api.interruptThread(item.thread_id!).then((res) => res.message ?? ""))}>
            {doing ? <Spin /> : <Icon name="stop" className="xs" />}
          </button>
        </span>
      )}
    </article>
  );
}

function ParkedRow({ item, canDelete }: { item: ProgressItem; canDelete: boolean }) {
  return (
    <article data-progress-card className="hm-sr">
      <Link href={pathOf(item)} className="hm-sw-main" title={t`打开《${item.title}》`}>
        <span className="companion-orow-ic"><Icon name="hourglass" /></span>
        <span className="companion-orow-copy"><span className="companion-orow-title ell">{item.title}</span><span className="companion-orow-sub ell">{item.detail}</span></span>
      </Link>
      {canDelete && item.mission_id && <DeleteMission icon="side" id={item.mission_id} title={item.title} />}
    </article>
  );
}

/** 手机没有右栏：输入框上面一条写几件，点开是同一份清单。 */
export function Strip({ work, open, onOpen, releases }: { work: Work; open: boolean; onOpen: (open: boolean) => void; releases?: Releases }) {
  const { decisions: waits, active: doing, owner, runs, matters } = work;
  const button = useRef<HTMLButtonElement>(null);
  // Ordinary replies stay in the task list at the top. They do not keep
  // the live work strip above the composer open after the last turn ends.
  const outstanding = matters?.filter(it => !it.released && !(work.data?.home && it.state === "replied"));
  const count = Math.max(outstanding?.length ?? 0, waits.length + doing.length);
  const going = releases?.going.length ?? 0;
  const lists = [owner, runs];
  // 都办完了，办好的那句看得清了就自己收起来。
  const over = open && !!work.data && !matters && !work.view && !count && !work.workspaces.length && !releases?.items.length && !lists.some((list) => list.rows.length || list.problem), told = lists.some((list) => list.receipt);
  const close = useRef(onOpen);
  close.current = onOpen;
  useEffect(() => {
    if (!over) return;
    const id = window.setTimeout(() => close.current(false), told ? 4000 : 0);
    return () => window.clearTimeout(id);
  }, [over, told]);
  return (
    <>
      {(count + going > 0 || work.workspaces.length > 0) && (
        <button ref={button} type="button" className="hm-strip" data-work-bar aria-haspopup="dialog" aria-expanded={open} onClick={() => { if (work.topic || matters) work.pick(null); onOpen(true); }}>
          {waits.length > 0 && <span className="hm-strip-w" data-bar="owner"><span className="companion-panel-dot" data-s="wait" />{t`等你 ${waits.length} 件`}</span>}
          {doing.length > 0 && <span className="hm-strip-r" data-bar="doing"><Spin />{t`正在做 ${doing.length} 件`}</span>}
          {matters && count > 0 && !waits.length && !doing.length && <span>{t`任务清单 · ${count}`}</span>}
          {!count && !going && work.workspaces.length > 0 && <span>{t`工作区改动`}</span>}
          {going > 0 && <span data-releases-going><span className="companion-panel-dot" data-s={releases!.stuck ? "wait" : "run"} />{t`发布 ${going} 项`}</span>}
          <span className="hm-strip-go"><Icon name="up" className="xs" /></span>
        </button>
      )}
      <Sheet open={open} onClose={() => onOpen(false)} anchor={button} title={t`现在`}>
        {/* A reply can be in this very thread. Navigating to its anchor keeps the page mounted. */}
        {work.view ? <Side work={work} releases={releases} onFollow={() => onOpen(false)} /> : <Capped work={work} releases={releases}><Side work={work} releases={releases} onFollow={() => onOpen(false)} /></Capped>}
      </Sheet>
    </>
  );
}

/** 抽屉停在底部，长高就把每一条往上顶。摊开以后来了新的、刚按过哪一条，都先不长高，正要按的那一条还在原处。新来的点了才让它长。 */
function Capped({ work, releases, children }: { work: Work; releases?: Releases; children: ReactNode }) {
  const { owner, runs, matters } = work;
  const box = useRef<HTMLDivElement>(null);
  const [cap, setCap] = useState<number>();
  const tall = useRef(0);
  const ids = [...(matters?.map((m) => m.id) ?? [...work.waits.map(ownerKey), ...work.doing.map((i) => "doing " + runKey(i))]), ...(releases?.going ?? []).map((i) => "release " + (i.commit ?? i.title))];
  const known = useRef(ids);
  const came = ids.filter((id) => !known.current.includes(id)).length;
  const pressed = [owner, runs].some((list) => !!list.receipt || !!list.problem || list.rows.some((r) => r.doing || r.said));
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
  const grow = () => {
    known.current = ids;
    setCap(undefined);
  };
  return (
    <>
      <div ref={box} className="hm-capped" style={{ maxHeight: cap }} onClickCapture={(e) => (e.target as Element).closest("[aria-expanded], summary") && grow()}>{children}</div>
      {cap !== undefined && came > 0 && <button type="button" data-more-came className="btn sm hm-came" onClick={grow}>{t`又来了 ${came} 件`}<Icon name="down" className="xs" /></button>}
    </>
  );
}
