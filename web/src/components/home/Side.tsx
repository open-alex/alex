import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Link } from "wouter";
import { api, type OwnerChoice, type ProgressItem, type ProgressSnapshot } from "@/api/client";
import { approvalDeadline } from "@/components/approvals/ApprovalContent";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { CriteriaStatus, TaskPane, type TaskTopic, type TaskView } from "./TaskPane";
import { DeliveryChecklist } from "@/components/DeliveryChecklist";
import { Clock } from "@/components/home/Clock";
import { Acts, Asked } from "@/components/home/Need";
import { Publishing, type Releases } from "@/components/home/Publishing";
import { Spin } from "@/components/look/Fold";
import { Icon, type IconName } from "@/components/look/Icon";
import { Sheet } from "@/components/look/Menu";
import { OwnerNotice } from "@/components/OwnerNotice";
import { approvalActs, askedWhat, choiceActs, groupAskActs, groupAskFound, Holds, marked, ownerPhase, progressActs, rowProps, Rows, Uncommitted, useToApprove, useUnheardWord, waited, whyAsked, type OwnerAct, type RowProps } from "@/components/OwnerList";
import { WaitContext } from "@/components/WaitContext";
import { ownerKey, useKeptRows, useOwnerRows, type KeptRows, type OwnerRows } from "@/lib/useOwnerRows";
import { brokeOff, forOwner, goesOn, stateLine, useWorkStatus, useWorkTitle, waitTime } from "@/lib/workStatus";

const SHORT = 5;
const TOLD_MS = 8000;

/** 等他的（没做完的也在里面）、在做的、还没开始的。同一份清单，桌面放右栏，手机放抽屉。 */
export function useWork(onGoOn: (thread: string) => void | Promise<void>, scope?: string, topic?: TaskTopic | null) {
  const [selected, select] = useState<{ scope?: string; view: TaskView | null }>();
  // The timeline passes null when showing every topic. Keep its open list
  // through navigation, but never carry a selected task into another scope.
  const keepList = topic !== undefined && typeof selected?.view === "string";
  const view = selected?.scope === scope ? selected?.view : keepList ? "list" : null;
  const pick = (view: TaskView | null) => select({ scope, view });
  const progress = useWorkStatus();
  const data = progress.data, now = progress.dataUpdatedAt;
  const titleOf = useWorkTitle();
  const named = (items: ProgressItem[] = []) => items.map((item) => ({ ...item, title: titleOf(item) }));
  const waits = forOwner(data), doing = data?.doing ?? [], idle = data?.idle ?? [];
  return {
    data, now, waits, doing, idle, onGoOn, view, pick, topic: topic ?? undefined,
    owner: useOwnerRows(named(waits.slice(0, SHORT)), now),
    runs: useKeptRows(named(doing.slice(0, SHORT)), runKey, now),
    parked: named(idle.slice(0, SHORT)),
  };
}
type Work = ReturnType<typeof useWork>;
const runKey = (item: ProgressItem) => (item.mission_id || item.thread_id || item.title);
const pathOf = (item: ProgressItem) => item.path || (item.thread_id ? `/c/${item.thread_id}` : item.mission_id ? `/missions/${item.mission_id}` : "");
/** 排队的和设备不在的没有在做。 */
const heldUp = (item: ProgressItem) => ["queued", "offline"].includes(item.phase);

function Card({ name, bar, dot, count, attention, all, children, ...rest }: { name: string; bar: string; dot: string; count: number; attention?: boolean; /** 只列了前几件，全部在哪。 */ all: string; children: ReactNode }) {
  return (
    <section className={"companion-panel-card" + (attention && count ? " is-attention" : "")} aria-label={name} {...rest}>
      <div className="companion-panel-card-head" data-bar={count ? bar : undefined}>
        <span className="companion-panel-card-title"><span className="companion-panel-dot" data-s={count ? dot : ""} /><span>{name}</span></span>
        {" "}<span className="companion-sec-count num">{count || ""}</span>
      </div>
      <div className="companion-sec-body">
        {children}
        {count > SHORT && <Link href={`/progress?show=${all}`} className="hm-all">{t`查看全部 · ${count}`}</Link>}
      </div>
    </section>
  );
}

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

export function Side({ work, onFollow, releases }: { work: Work; onFollow?: () => void; /** 只有总台写 */ releases?: Releases }) {
  const { data, now, waits, doing, idle, owner, runs, parked, onGoOn } = work;
  const { info, unread, nodeName } = useToApprove(owner);
  if (!data) return null;
  if (work.view) return <div className="hm-side" data-work-panel data-now>
    <TaskPane view={work.view} data={data} now={now} pick={work.pick} topic={work.topic} onFollow={onFollow} />
    {releases && typeof work.view === "string" && <Publishing of={releases} />}
  </div>;
  const goOn = (it: ProgressItem) => onGoOn(it.thread_id!);
  return (
    <div className="hm-side" data-work-panel data-now>
      <button type="button" className="ax-task-switch" onClick={() => work.pick("list")}>
        <Icon name="list" /><span>{t`任务清单`}</span><Icon name="chev" className="xs" />
      </button>
      <Card name={t`等你`} bar="owner" dot="wait" count={waits.length} attention all={data.owner.length ? "owner" : "outcome_unknown"} data-owner-card>
        <Rows rows={owner}>
          {(own) => own.row.item.approval_id ? <ApprovalRow key={own.row.key} own={own} now={now} info={info(own.row.item)} unread={unread} nodeName={nodeName} />
            : own.row.item.group_ask ? <GroupAskRow key={own.row.key} own={own} now={now} onWrite={() => owner.ask(own.row.item, "reply")} />
            : own.row.item.choice ? <ChoiceRow key={own.row.key} own={own} now={now} choice={own.row.item.choice} />
            : <WorkRow key={own.row.key} own={own} now={now} data={data} ask={owner.ask} onReview={() => work.pick({id: own.row.item.mission_id!, thread: own.row.item.thread_id})} onGoOn={goesOn(own.row.item) ? goOn : undefined} />}
        </Rows>
        {!waits.length && !owner.rows.length && <p className="companion-quiet-note">{t`没有要你定的`}</p>}
        <Receipt of={owner} />
      </Card>
      <Card name={t`正在做`} bar="doing" dot="run" count={doing.length} all="doing" data-doing-card>
        <Rows rows={runs}>{(own) => <RunRow key={own.row.key} own={own} />}</Rows>
        {!doing.length && !runs.rows.length && <p className="companion-quiet-note">{t`没有在做的`}</p>}
        <Receipt of={runs} />
      </Card>
      {idle.length > 0 && (
        <details className="ax-task-other" data-idle-card>
          <summary className="ax-task-label"><Icon name="chev" className="xs" />{t`待开始`}<span className="num">{idle.length}</span></summary>
          {parked.map((item) => <ParkedRow key={runKey(item)} item={item} />)}
          {idle.length > SHORT && <Link href="/progress?show=idle" className="hm-all">{t`查看全部 · ${idle.length}`}</Link>}
        </details>
      )}
      {releases && <Publishing of={releases} />}
    </div>
  );
}

/** 等他的一行：是什么、写着什么、能按哪几样、是哪件事里的。 */
function Row({ own, icon, tone, title, sub, to, from, acts, children, ...rest }: {
  own: RowProps<ProgressItem>;
  icon: IconName;
  tone?: "attention" | "error";
  title: ReactNode;
  sub?: ReactNode;
  to: string;
  /** 是哪件事里的，写在按钮后面。 */
  from?: ReactNode;
  acts: OwnerAct[];
  children?: ReactNode;
}) {
  const copy = (
    <>
      <span className="companion-orow-ic" data-tone={tone}><Icon name={icon} /></span>
      <span className="companion-orow-copy"><span className="companion-orow-title">{title}</span>{sub && <span className="companion-orow-sub">{sub}</span>}</span>
    </>
  );
  return (
    <article data-progress-card {...rowProps(own)} className="hm-sw" {...rest}>
      {to ? <Link href={to} className="hm-sw-main" title={to.startsWith("/c/") ? t`打开对话` : to === "/automations" ? t`打开自动化` : t`打开`}>{copy}</Link> : <div className="hm-sw-main">{copy}</div>}
      {children && <div className="hm-sw-more">{children}</div>}
      {acts.length > 0 ? <Acts own={own} acts={acts} tail={from} /> : from && <div className="hm-sw-acts">{from}</div>}
    </article>
  );
}

function ApprovalRow({ own, now, info, unread, nodeName }: { own: RowProps<ProgressItem>; now: number; info: ReturnType<ReturnType<typeof useToApprove>["info"]>; unread: ReactNode; nodeName: (id: string) => string }) {
  const { item } = own.row;
  return (
    <Row own={own} icon="shield" tone="attention" title={info?.Shown.title ?? item.detail} to={pathOf(item)} data-approval-row acts={approvalActs(item, own, info)}
      sub={<>{info?.Shown.kind ?? t`审批`}{info?.NodeID && ` · ${nodeName(info.NodeID)}`} · <span data-waited title={waitTime(item.since)}>{waited(item, now)}</span></>}
      from={<span className="hm-sub" title={t`所属对话：${item.title}`}>{item.title}</span>}>
      {info?.Shown.flags && <span className="approval-eyebrow">{info.Shown.flags.map((flag) => <span key={flag} className="approval-risk-badge">{flag}</span>)}</span>}
      {info ? <Asked shown={info.Shown} fold={76} /> : unread}
      {info && <span data-approval-deadline className="hm-sub">{approvalDeadline(info)}</span>}
      {item.notice && <span className="hm-sub"><OwnerNotice notice={item.notice} /></span>}
      <Holds item={item} />
    </Row>
  );
}

/** 群里的一问，机器人拿不准，或者没答上。 */
function GroupAskRow({ own, now, onWrite }: { own: RowProps<ProgressItem>; now: number; onWrite: () => void }) {
  const { item } = own.row, ask = item.group_ask!;
  const failed = ask.state === "failed", found = ask.found ?? [], about = groupAskFound(ask);
  return (
    <Row own={own} icon="chat" tone={failed ? "error" : "attention"} title={askedWhat(ask)} to="" data-group-ask acts={groupAskActs(ask, own, onWrite)}
      sub={<>{failed ? t`没答上` : t`拿不准`} · {ask.group ? t`${ask.by} · 群「${ask.group}」` : ask.by} · <span data-waited title={waitTime(item.since)}>{waited(item, now)}</span></>}>
      {about.length > 0 && (
        <p className="hm-sub">
          {t`草稿没有发出去，里面可能带出${about.join(t`、`)}。`}
          {ask.profile && found.every((f) => f.kind === "code") && <Trans>这些要是可以说，到<Link className="hm-to" href={"/profiles/" + ask.profile}>它的 profile</Link> 里打开「可以讲代码细节」，以后就直接答。</Trans>}
        </p>
      )}
      {ask.why && <p className="hm-sub">{ask.why}</p>}
      {ask.draft && <blockquote data-draft aria-label={t`草稿`} tabIndex={0} className="hm-draft">{marked(ask.draft, found.map((f) => f.text))}</blockquote>}
    </Row>
  );
}

/** 拿不准的，要他选一个做法。 */
function ChoiceRow({ own, now, choice: c }: { own: RowProps<ProgressItem>; now: number; choice: OwnerChoice }) {
  const { item } = own.row;
  return (
    <Row own={own} icon="branch" tone="attention" title={item.title} to={pathOf(item)} data-choice={c.id} acts={choiceActs(c, item.title, own)}
      sub={<>{t`等你选`} · <span data-waited title={waitTime(item.since)}>{waited(item, now)}</span></>}>
      <div className="md hm-c hm-way-q"><MarkdownMessage content={c.question} /></div>
      {item.notice && <span className="hm-sub"><OwnerNotice notice={item.notice} /></span>}
    </Row>
  );
}

/** 没做完、等你确认、等得太久的。 */
export function WorkRow({ own, now, data, ask, onGoOn, onReview, compactCriteria }: { compactCriteria?: boolean; onReview?: () => void; own: RowProps<ProgressItem>; now: number; data: ProgressSnapshot; ask: OwnerRows["ask"]; onGoOn?: (item: ProgressItem) => void | Promise<void> }) {
  const { item } = own.row;
  const wait = data.conditions?.find((w) => w.id === item.wait_id);
  const stuck = wait?.state === "waiting" && item.phase === "waiting" ? wait : undefined;
  const phase = ownerPhase(item);
  const { lost, settle } = useUnheardWord(item, true);
  const to = pathOf(item);
  return (
    <Row own={own} icon={brokeOff(item) ? "x" : item.phase === "confirm" ? "check" : "hourglass"} tone={brokeOff(item) ? "error" : "attention"}
      title={item.title} to={to} acts={progressActs(item, own, { canAnswer: data.can_answer, ask, onGoOn })}
      sub={
        <>
          {item.trigger_id && <>{t`定时任务`} · </>}
          {phase && !item.detail.includes(phase) && <>{phase} · </>}
          <span data-waited title={waitTime(item.since)}>{waited(item, now)}</span>
          {!stuck && item.detail && <> · {item.detail}</>}
        </>
      }
      from={item.mission_id && to !== `/missions/${item.mission_id}` && <span className="hm-sub"><Link className="hm-to hm-soft" href={`/missions/${item.mission_id}`}>{t`事项详情`}</Link></span>}>
      {stuck && <><b>{whyAsked(stuck)}</b><WaitContext wait={stuck} compact /></>}
      <Holds item={item} />
      <Uncommitted files={item.files} />
      {lost && (
        <div role="status" data-unheard className="hm-sub">
          {t`没等到回音，不知道送到没有`}「{lost.text}」
          <button type="button" className="ibtn sm" aria-label={t`不管它了`} title={t`不管它了`} onClick={() => settle(lost)}><Icon name="x" className="xs" /></button>
        </div>
      )}
      {item.notice && <span className="hm-sub"><OwnerNotice notice={item.notice} /></span>}
      <DeliveryChecklist checks={item.evidence} />
      <CriteriaStatus item={item} compact={compactCriteria} onReview={onReview} canAnswer={data.can_answer} />
    </Row>
  );
}

/** 正在做的：哪件、到哪一步、多久了，能停下。 */
function RunRow({ own }: { own: RowProps<ProgressItem> }) {
  const { row, still } = own, { item, doing, said } = row;
  const idle = heldUp(item);
  return (
    <article data-progress-card {...rowProps(own)} className="hm-sr">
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

function ParkedRow({ item }: { item: ProgressItem }) {
  return (
    <article data-progress-card className="hm-sr">
      <Link href={pathOf(item)} className="hm-sw-main" title={t`打开《${item.title}》`}>
        <span className="companion-orow-ic"><Icon name="hourglass" /></span>
        <span className="companion-orow-copy"><span className="companion-orow-title ell">{item.title}</span><span className="companion-orow-sub ell">{item.detail}</span></span>
      </Link>
    </article>
  );
}

/** 手机没有右栏：输入框上面一条写几件，点开是同一份清单。 */
export function Strip({ work, open, onOpen, releases }: { work: Work; open: boolean; onOpen: (open: boolean) => void; releases?: Releases }) {
  const { waits, doing, owner, runs } = work;
  const button = useRef<HTMLButtonElement>(null);
  const count = waits.length + doing.length, going = releases?.going.length ?? 0;
  const lists = [owner, runs];
  // 都办完了，办好的那句看得清了就自己收起来。
  const over = open && !work.view && !count && !releases?.items.length && !lists.some((list) => list.rows.length || list.problem), told = lists.some((list) => list.receipt);
  const close = useRef(onOpen);
  close.current = onOpen;
  useEffect(() => {
    if (!over) return;
    const id = window.setTimeout(() => close.current(false), told ? 4000 : 0);
    return () => window.clearTimeout(id);
  }, [over, told]);
  return (
    <>
      {count + going > 0 && (
        <button ref={button} type="button" className="hm-strip" data-work-bar aria-haspopup="dialog" aria-expanded={open} onClick={() => { if (work.topic) work.pick(null); onOpen(true); }}>
          {waits.length > 0 && <span className="hm-strip-w" data-bar="owner"><span className="companion-panel-dot" data-s="wait" />{t`等你 ${waits.length} 件`}</span>}
          {doing.length > 0 && <span className="hm-strip-r" data-bar="doing"><Spin />{t`正在做 ${doing.length} 件`}</span>}
          {going > 0 && <span data-releases-going><span className="companion-panel-dot" data-s={releases!.stuck ? "wait" : "run"} />{t`发布 ${going} 项`}</span>}
          <span className="hm-strip-go"><Icon name="up" className="xs" /></span>
        </button>
      )}
      <Sheet open={open} onClose={() => onOpen(false)} anchor={button} title={t`现在`}>
        {/* A reply can be in this very thread. Navigating to its anchor keeps the page mounted. */}
        {work.view ? <Side work={work} releases={releases} onFollow={() => onOpen(false)} /> : <Capped work={work} releases={releases}><Side work={work} releases={releases} /></Capped>}
      </Sheet>
    </>
  );
}

/** 抽屉停在底部，长高就把每一条往上顶。摊开以后来了新的、刚按过哪一条，都先不长高，正要按的那一条还在原处。新来的点了才让它长。 */
function Capped({ work, releases, children }: { work: Work; releases?: Releases; children: ReactNode }) {
  const { waits, doing, owner, runs } = work;
  const box = useRef<HTMLDivElement>(null);
  const [cap, setCap] = useState<number>();
  const tall = useRef(0);
  const ids = [...waits.map(ownerKey), ...doing.map((i) => "doing " + runKey(i)), ...(releases?.going ?? []).map((i) => "release " + (i.commit ?? i.title))];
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
