import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { language } from "@/i18n";
import { useIsMutating, useMutation, useQuery } from "@tanstack/react-query";
import { Check, ChevronRight, MessagesSquare, MoveUpRight, X } from "lucide-react";
import { useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Link } from "wouter";
import { api, type ApprovalInfo, type GroupAsk, type OwnerChoice, type ProgressItem, type ProgressSnapshot, type WaitInfo } from "@/api/client";
import { Kept } from "@/components/home/SaidRow";
import { CriteriaStatus } from "@/components/home/TaskPane";
import { agreesTo, looksFirst } from "@/components/chat/chatUtils";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { ApprovalRequest } from "@/components/approvals/ApprovalRequest";
import { DeleteMission } from "@/components/DeleteMission";
import { DeliveryChecklist } from "@/components/DeliveryChecklist";
import { useNoNeed } from "@/components/home/NoNeed";
import { Issue, small, useRefreshWork } from "@/components/MissionActions";
import { OwnerNotice } from "@/components/OwnerNotice";
import { isUnread, Unread } from "@/components/Unread";
import { WaitContext } from "@/components/WaitContext";
import { RELEASES } from "@/components/home/Publishing";
import { useStage } from "@/lib/stage";
import { useInstruct } from "@/lib/instruct";
import { useSince } from "@/lib/useSince";
import { useStill, type Ask, type KeptRow, type KeptRows, type OwnerRows } from "@/lib/useOwnerRows";
import { brokeOff, clockTime, elapsed, goesOn, liveWord, stateLine, waitTime, workCode, type WorkLane } from "@/lib/workStatus";

export const linkClass =
  "inline-flex items-center gap-1 text-[12px] font-medium text-[var(--working-fg)] no-underline hover:underline";
// 一按就生效的两个按钮：隔开，手机上各占一半，免得按错。
const choices = "flex shrink-0 items-center gap-[16px] max-sm:w-full";
const choice = "max-sm:h-[40px] max-sm:min-w-max max-sm:flex-1";
// 进度页的卡片外观由 workspace.css 定，这里只管对话页。
const row = "flex min-w-0 flex-wrap items-center gap-x-4 gap-y-2.5 py-3 [overflow-wrap:anywhere] first:pt-0 last:pb-0";
/** 排队的和设备不在的没有在做，不写做了多久。 */
const held = (item: ProgressItem) => ["queued", "offline"].includes(item.phase);

export const waited = (item: ProgressItem, now: number) =>
  now - Date.parse(item.since) < 60_000 ? t`刚刚` : t`等了 ${elapsed(item.since, now)}`;

/** 等你的每一件都要能看出要你做什么，失败和等确认的先说清是哪种。 */
export const ownerPhase = (item: ProgressItem) =>
  brokeOff(item) ? t`没做完` : item.phase === "confirm" ? t`等你确认` : undefined;

/** 几行一按就生效的东西。没办成的写在上面，刚动过的先不收点击，收走一行时焦点到下一行。 */
export function Rows<T>({ rows: list, className, children, arrange }: { rows: KeptRows<T>; arrange?: (items: ReactNode[]) => ReactNode; className?: string; children: (own: RowProps<T>) => ReactNode }) {
  const { rows, box, note } = list;
  const { still, early, guard } = useStill(box);
  const items = rows.map((row) => children({ row, still: still(row.key), early: early === row.key, run: list.run }));

  // 焦点所在的那一行收走了，就近放到下一行，不掉回页面开头。
  const focused = useRef(-1);
  useLayoutEffect(() => {
    if (focused.current < 0 || document.activeElement !== document.body) return;
    const left = box.current?.querySelectorAll<HTMLElement>("[data-row]") ?? [];
    (left[Math.min(focused.current, left.length - 1)] ?? note.current)?.focus({ preventScroll: true });
  });

  return (
    <>
      {list.problem && <div role="alert" className="alex-fade-in pb-2 text-[13px] text-[var(--danger-fg)]">{list.problem}</div>}
      <div
        ref={box}
        className={className}
        onClickCapture={guard}
        onPointerMove={list.touch}
        onPointerLeave={(e) => e.pointerType === "mouse" && list.leave()}
        onKeyDown={list.touch}
        onFocus={(e) => { focused.current = rows.findIndex((r) => r.key === e.target.closest<HTMLElement>("[data-row]")?.dataset.row); }}
        onBlur={(e) => { if (e.target.isConnected) focused.current = -1; }}
      >
        {arrange ? arrange(items) : items}
      </div>
    </>
  );
}

/** 等他批准的那几行，要批准的是什么。 */
export function useToApprove(owner: OwnerRows) {
  const asked = owner.rows.some(({ item }) => item.approval_id);
  const approvals = useQuery({
    queryKey: ["approvals", "pending"],
    queryFn: () => api.approvals("pending"),
    enabled: asked,
    refetchInterval: 10_000,
  });
  // 批完就从清单里没了，那一行还要留一会儿。
  const seen = useRef(new Map<string, ApprovalInfo>());
  for (const a of approvals.data ?? []) seen.current.set(a.ID, a);
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, enabled: asked }).data;
  return {
    info: (item: ProgressItem) => seen.current.get(item.approval_id!),
    // 见过，待批的清单里又没有了：别处批过，或者作废了。
    gone: (item: ProgressItem) => seen.current.has(item.approval_id!) && !approvals.data?.some((a) => a.ID === item.approval_id),
    unread: isUnread(approvals) && <Unread of={approvals} />,
    nodeName: (id: string) => nodes?.find((n) => n.ID === id)?.Name ?? id,
  };
}

/** 同一条对话里的话逐句处理，始终链接到原对话。 */
export function Unsent({ item }: { item: ProgressItem }) {
  if (!item.unsent) return null;
  const { words } = item.unsent;
  return (
    <div className="hm-unsent">
      <Link href={`/c/${item.thread_id}`} className={linkClass}>{t`所属对话：${item.unsent.title}`}<MoveUpRight size={12} /></Link>
      {words.map((w) => (
        <div key={w.id} data-unsent={w.id}>
          <div>{w.text}</div>
          <Kept id={w.id} thread={item.thread_id} at="unsent" note={w.note} auto={w.auto} />
        </div>
      ))}
    </div>
  );
}

/** 进度页和对话页共用，首页的在 home/Side。办好的由页面放在下面，见 OwnerReceipt；要写点什么的见 OwnerAsk。 */
export function OwnerList({ owner, data, now, className, onGoOn, arrange }: { arrange?: (items: ReactNode[]) => ReactNode; owner: OwnerRows; data: ProgressSnapshot; now: number; className?: string; onGoOn?: (item: ProgressItem) => void | Promise<void> }) {
  const { info, gone, unread, nodeName } = useToApprove(owner);

  return (
    <Rows rows={owner} className={className} arrange={arrange}>
      {(own) => {
        const { key, item } = own.row;
        return item.approval_id ? (
          <ApprovalRow
            key={key}
            now={now}
            own={own}
            info={info(item)}
            gone={gone(item)}
            unread={unread}
            nodeName={nodeName}
          />
        ) : item.group_ask ? (
          <GroupAskRow key={key} item={item} ask={item.group_ask} now={now} own={own} onWrite={() => owner.ask(item, "reply")} />
        ) : item.choice ? (
          <ChoiceRow key={key} item={item} choice={item.choice} now={now} own={own} />
        ) : (
          <ProgressCard
            key={key}
            item={item}
            now={now}
            own={own}
            condition={data.conditions?.find((w) => w.id === item.wait_id)}
            lane="owner"
            canAnswer={data.can_answer}
            ask={owner.ask}
            onGoOn={goesOn(item) ? onGoOn : undefined}
          />
        );
      }}
    </Rows>
  );
}

/** 刚办好的是哪一件。放在清单下面，出来时不把清单往下推。 */
export function OwnerReceipt({ owner, className = "pt-2" }: { owner: Pick<OwnerRows, "receipt" | "note">; className?: string }) {
  return owner.receipt && (
    <div ref={owner.note} tabIndex={-1} role="status" className={"alex-fade-in text-[13px] text-[var(--ink)] outline-none " + className}>{owner.receipt}</div>
  );
}

export type RowProps<T> = {
  row: KeptRow<T>;
  still: boolean;
  /** 刚动过的那一会儿里按了它。 */
  early: boolean;
  run: KeptRows<T>["run"];
};
type RowState = Pick<RowProps<unknown>, "row" | "still">;
/** 挂在每一行最外面，useStill 靠它们认行。 */
export const rowProps = ({ row }: RowState) => ({ "data-row": row.key, "data-said": row.said, tabIndex: -1 });

/** 一行的按钮。办好以后按钮还占着地方，只写结果，上下的行都不动。 */
export function Choices({ own: { row, early }, children }: { own: Pick<RowProps<unknown>, "row" | "early">; children: ReactNode }) {
  const { said } = row;
  const result = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    if (said && result.current?.parentElement?.contains(document.activeElement)) result.current.focus({ preventScroll: true });
  }, [said]);
  return (
    <div data-choices className="relative max-sm:w-full">
      <div className={choices + " flex-wrap" + (said ? " invisible" : "")}>{children}</div>
      {early && !said && !row.doing && (
        <span role="status" data-early className="alex-fade-in pointer-events-none absolute right-0 bottom-full z-10 mb-1.5 rounded-md border border-[var(--border-strong)] bg-[var(--card)] px-2 py-1 text-[12px] whitespace-nowrap text-[var(--ink-2)] shadow-sm">
          {t`清单刚变过，这一下没算，请再按一次`}
        </span>
      )}
      {said && (
        <span ref={result} tabIndex={-1} className="alex-fade-in absolute inset-0 flex items-center justify-end gap-1.5 whitespace-nowrap text-[13px] font-medium text-[var(--ink-2)] outline-none max-sm:justify-center">
          <Check size={14} className="text-[var(--ink-3)]" />{said}
        </span>
      )}
    </div>
  );
}

/** 刚动过的那一会儿、正在办和办好以后都不收点击，焦点留在按钮上。正在办的那一个不变淡，和别的分得开。 */
export const act = ({ row, still }: RowState, said = "") => ({
  size: "lg" as const,
  className: choice + " aria-disabled:cursor-default" + (row.doing && row.doing === said ? "" : " aria-disabled:opacity-40"),
  loading: !!row.doing && row.doing === said,
  "aria-disabled": !still || !!row.doing || !!row.said || undefined,
});

/** 一行上能按的一样。一行有几样时，最该按的那样排在最前面。 */
export interface OwnerAct {
  label: string;
  /** 按了会怎样。有这一句的一行一样，字写全。 */
  result?: string;
  recommended?: boolean;
  /** 办好以后写在按钮的位置上。没有就是还要写点什么，按了打开对话框。 */
  said?: string;
  primary?: boolean;
  /** 现在还不能按。 */
  off?: boolean;
  run: () => void;
}
/** 问他的一个问题，几样做法，和先放着。选了就在那条对话里接着做，不等于批准。 */
export function choiceActs(c: OwnerChoice, title: string, own: RowProps<ProgressItem>): OwnerAct[] {
  const pick = (name: string, option: number) => () => own.run(own.row, t`选了「${name}」`, () => api.pickChoice(c.id, option).then((res) =>
    res.held ? res.status_text || t`记下了，那边能接的时候自动送过去` : t`照「${name}」接着做「${title}」`));
  return [
    ...c.options.map((o, i) => ({ label: o.name, result: o.result, recommended: o.recommended, said: t`选了「${o.name}」`, run: pick(o.name, i) })),
    { label: t`先放着`, said: t`已收起`, run: () => own.run(own.row, t`已收起`, () => api.dismissChoice(c.id).then(() => t`「${title}」先放着了`)) },
  ];
}

const buttons = (own: RowProps<ProgressItem>, acts: OwnerAct[]) => acts.map(({ label, said, primary, off, run }) => (
  <Button key={label} {...act(own, said)} variant={primary ? "primary" : "secondary"} disabled={off} onClick={run}>{label}</Button>
));

/** 等他批准的一步，首页右栏和事项页共用。右栏里它摊开在收件卡里，行的标记和标题都在那张卡上。 */
export function ApprovalRow({ own, now, info, gone, unread, nodeName, bare }: { own: RowProps<ProgressItem>; now: number; bare?: boolean } & Omit<ReturnType<typeof useToApprove>, "info" | "gone"> & { info?: ApprovalInfo; gone: boolean }) {
  const { item } = own.row;
  return (
    <ApprovalRequest
      {...(bare ? { bare } : { ...rowProps(own), "data-progress-card": true, "data-approval-row": true, plain: true })}
      own={own}
      id={item.approval_id!}
      info={info}
      gone={gone}
      readAt={now}
      fallback={item.detail}
      title={(words) => (item.thread_id ? <Link href={`/c/${item.thread_id}`} title={t`打开对话`}>{words}</Link> : words)}
      from={item.thread_id && t`所属对话：${item.title}`}
      meta={<>{info?.NodeID && `${nodeName(info.NodeID)} · `}<span data-waited title={waitTime(item.since)}>{waited(item, now)}</span></>}
      name={item.title}
      fold={76}
      unread={unread}
    >
      {!bare && <Unsent item={item} />}
      {item.notice && <div className={small}><OwnerNotice notice={item.notice} /></div>}
      <Holds item={item} />
    </ApprovalRequest>
  );
}

export const askedWhat = (ask: GroupAsk) => (ask.question ? t`有人问：「${ask.question}」` : t`有人只 @ 了它，没写别的`);
export const postedTo = (ask: GroupAsk) => (ask.group ? t`已发到「${ask.group}」` : t`已发到群里`);

/** 草稿里没过检查的那几段标出来。整篇都没过就不标。 */
export const marked = (draft: string, parts: string[]) => {
  const held = parts.filter((p) => p && p.length < draft.length).map((p) => p.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"));
  if (!held.length) return draft;
  return draft.split(new RegExp(`(${held.join("|")})`)).map((text, i) =>
    i % 2 ? <mark key={i} className="rounded-sm bg-[var(--attention-soft)] text-[var(--ink)]">{text}</mark> : text);
};

/** 群里的一问，草稿里可能带出什么。 */
export function groupAskFound(ask: GroupAsk) {
  const kinds = {
    secret: t`密钥或口令`,
    login: t`你登录用的邮箱`,
    privacy: t`个人的事`,
    runtime: t`你的设备和 Alex 怎么跑的`,
    context: t`你在别处说的、打算的事`,
    code: t`程序内部的细节`,
  };
  return [...new Set((ask.found ?? []).map((f) => kinds[f.kind] ?? f.kind))];
}

export function groupAskActs(ask: GroupAsk, own: RowProps<ProgressItem>, onWrite: () => void): OwnerAct[] {
  const settle = (how: "dismiss" | "retry", said: string, receipt: string) => () => own.run(own.row, said, () => api.settleAsk(ask.id, how).then(() => receipt));
  return [
    ask.draft
      ? { label: t`照这个发`, said: t`已发到群里`, primary: true, run: () => own.run(own.row, t`已发到群里`, () => api.answerAsk(ask.id, ask.draft!).then(() => postedTo(ask))) }
      : { label: t`再试一次`, said: t`已重新去答`, primary: true, run: settle("retry", t`已重新去答`, t`已重新去答，答好会直接发到群里`) },
    { label: ask.draft ? t`改了再发` : t`我来回`, run: onWrite },
    { label: t`不回`, said: t`不回了`, run: settle("dismiss", t`不回了`, t`这一问不回了`) },
  ];
}

/** 群里的一问，机器人拿不准，或者没答上。 */
function GroupAskRow({ item, ask, now, own, onWrite }: { item: ProgressItem; ask: GroupAsk; now: number; own: RowProps<ProgressItem>; onWrite: () => void }) {
  const failed = ask.state === "failed";
  const found = ask.found ?? [];
  const about = groupAskFound(ask);
  return (
    <article data-progress-card data-group-ask {...rowProps(own)} className={row}>
      <div className="flex min-w-0 flex-[1_1_335px] flex-col gap-1.5">
        <div className={"flex flex-wrap items-center gap-2 " + small}>
          <Badge size="sm" tone={failed ? "danger" : "warning"} icon={<MessagesSquare strokeWidth={1.75} />}>{failed ? t`没答上` : t`拿不准`}</Badge>
          <span className="min-w-0 [overflow-wrap:anywhere]">{ask.group ? t`${ask.by} · 群「${ask.group}」` : ask.by}</span>
          <span data-waited title={waitTime(item.since)}>{waited(item, now)}</span>
        </div>
        <h3 className="text-[13px] font-medium text-[var(--ink)] [overflow-wrap:anywhere]">{askedWhat(ask)}</h3>
        {about.length > 0 && (
          <p className={small}>
            {t`草稿没有发出去，里面可能带出${about.join(t`、`)}。`}
            {ask.profile && found.every((f) => f.kind === "code") && <Trans>这些要是可以说，到<Link className="font-medium text-[var(--working-fg)] no-underline hover:underline" href={"/profiles/" + ask.profile}>它的 profile</Link> 里打开「可以讲代码细节」，以后就直接答。</Trans>}
          </p>
        )}
        {ask.why && <p className={small + " whitespace-pre-wrap [overflow-wrap:anywhere]"}>{ask.why}</p>}
        {ask.draft && (
          <blockquote data-draft aria-label={t`草稿`} tabIndex={0} className="m-0 max-h-40 overflow-y-auto border-l-2 border-[var(--border-strong)] pl-2.5 text-[12.5px] leading-relaxed whitespace-pre-wrap text-[var(--ink-2)] [overflow-wrap:anywhere]">
            {marked(ask.draft, found.map((f) => f.text))}
          </blockquote>
        )}
      </div>
      <Choices own={own}>
        {buttons(own, groupAskActs(ask, own, onWrite))}
      </Choices>
    </article>
  );
}

/** 拿不准的，要他选一个做法。 */
function ChoiceRow({ item, choice: c, now, own }: { item: ProgressItem; choice: OwnerChoice; now: number; own: RowProps<ProgressItem> }) {
  return (
    <article data-progress-card data-choice={c.id} {...rowProps(own)} className={row}>
      <div className="flex min-w-0 flex-[1_1_100%] flex-col gap-1.5">
        <div className={"flex flex-wrap items-center gap-2 " + small}>
          <Badge size="sm" tone="warning">{t`等你选`}</Badge>
          <span data-waited title={waitTime(item.since)}>{waited(item, now)}</span>
          {item.notice && <OwnerNotice notice={item.notice} />}
        </div>
        <h3 className="text-[14px] font-semibold leading-snug whitespace-pre-wrap [overflow-wrap:anywhere]">{c.question}</h3>
        <Link href={`/c/${c.thread_id}`} className={linkClass + " self-start"}>{t`所属对话：${item.title}`}<MoveUpRight size={12} /></Link>
      </div>
      <Unsent item={item} />
      <Choices own={own}>
        <ul className="m-0 flex w-full list-none flex-col gap-2 p-0">
          {choiceActs(c, item.title, own).map(({ label, said, result, recommended, run }) => (
            <li key={label} className="flex flex-wrap items-center gap-x-3 gap-y-1 max-sm:grid">
              <Button {...act(own, said)} variant="secondary" onClick={run}>{label}</Button>
              {result && <span className={"min-w-0 [overflow-wrap:anywhere] " + small}>{recommended && <b className="font-medium text-[var(--ink)]">{t`推荐`} · </b>}{result}</span>}
            </li>
          ))}
        </ul>
      </Choices>
    </article>
  );
}

/** 说过一句、没等到回音就关了对话框的，在这一行上写着。这件事已经不是那一版了，就先看那句是不是交到了。 */
export function useUnheardWord(item: ProgressItem, on: boolean) {
  const { lost: [lost], settle } = useInstruct(item.mission_id!);
  const moved = !!lost && item.generation !== lost.number;
  const { news, told } = useSince(item, lost?.number ?? "", on && moved);
  const unsure = lost && (!moved || ((news.data || news.isError) && !told.includes(lost.text.trim())));
  const saying = useIsMutating({ mutationKey: ["say", item.mission_id] }) > 0;
  return { lost: on && unsure && !saying ? lost : undefined, settle };
}

const answers = (item: ProgressItem, canAnswer: boolean) => canAnswer && item.mission_id && item.generation;

/** 副本里的改动放回你的目录。放之前的样子要是得先看过，就不在清单上放。 */
async function putBack(session: string) {
  const diff = await api.worktreeDiff(session);
  if (diff.read_only) throw new Error(diff.undo_note);
  if (looksFirst(diff)) throw new Error(t`这次要先看过再放：打开这条对话，在上面点「放回去」`);
  return (await api.worktreeMerge(session, false, agreesTo(diff))).message;
}

/** 没做完、等你确认、做到一半断了、改动还在副本里的，能按哪几样。 */
export function progressActs(item: ProgressItem, own: RowProps<ProgressItem>, { canAnswer, ask, onGoOn }: {
  canAnswer: boolean; ask: OwnerRows["ask"]; onGoOn?: (item: ProgressItem) => void | Promise<void>;
}): OwnerAct[] {
  const allow = answers(item, canAnswer), confirm = item.phase === "confirm";
  if (!canAnswer) return [];
  const seen = () => api.seen(item.message_id!).then(() => t`「${item.title}」不再列在这里`);
  const complete = () =>
    api.changeMission(item.mission_id!, item.revision!, {
      action: "complete", checked: (item.criteria ?? []).map((_, i) => i),
      expected_checked: item.checked ?? [], result_id: item.result_id,
    }).then(() => t`已确认做完「${item.title}」`);
  const recheck = () => api.controlMission(item.mission_id!, "answer", { generation: item.generation, instruction: item.recheck }).then((res) => res.receipt);
  const copied = item.phase === "copy";
  // Once he has accepted part of the work, only the detailed review can finish it.
  const partial = !!item.checked?.length && item.checked.length < (item.criteria?.length ?? 0);
  const all: (OwnerAct | false | undefined | "" | 0)[] = [
    (allow || item.message_id) && confirm && !partial && item.revision && { label: t`确认做完`, said: t`已确认做完`, primary: true, run: () => own.run(own.row, t`已确认做完`, complete) },
    allow && item.recheck && { label: item.recheck, said: t`已安排检查`, primary: true, run: () => own.run(own.row, t`已安排检查`, recheck) },
    allow && { label: askTitle("instruction", item), primary: !confirm && !item.recheck, run: () => ask(item, "instruction") },
    allow && !confirm && item.ask_at && { label: askTitle("extend", item), run: () => ask(item, "extend") },
    onGoOn && item.message_id && !copied && { label: t`接着做`, said: t`在接着做`, primary: true, run: () => own.run(own.row, t`在接着做`, async () => { await onGoOn(item); return ""; }) },
    copied && !item.copy_read_only && { label: t`放回去`, said: t`已交代放回`, primary: true, run: () => own.run(own.row, t`已交代放回`, () => putBack(item.copy!)) },
    (brokeOff(item) || copied) && item.message_id && { label: t`先放着`, said: t`已收起`, run: () => own.run(own.row, t`已收起`, seen) },
  ];
  return all.filter((a): a is OwnerAct => !!a);
}

/** 一件在等的事为什么来问本人。 */
export const whyAsked = (wait: WaitInfo) => (wait.broke ? t`前一件没做完，这一件还没开始` : t`没有新进展 · 请决定再等多久或直接干预`);

export const askTitle = (mode: Ask, item: ProgressItem) =>
  mode === "reply" ? t`回到群里` : mode === "extend" ? t`再等多久` : mode === "cancel-wait" ? t`取消等待` : item.phase === "confirm" ? t`说下一步` : t`直接干预`;

/** 事项页上的一件事：标题一行，现在怎么样一行，其余的点「详情」才摊开。要他拿主意的，按钮另起一行。 */
export function ProgressCard({
  item,
  condition,
  lane,
  canAnswer,
  now,
  ask,
  onReceipt,
  onGoOn,
  own,
  same,
  project,
}: {
  item: ProgressItem;
  condition?: WaitInfo;
  lane: WorkLane;
  canAnswer: boolean;
  now: number;
  ask: OwnerRows["ask"];
  onReceipt?: OwnerRows["setReceipt"];
  /** 断掉的，在那条对话里说一声「继续」。 */
  onGoOn?: (item: ProgressItem) => void | Promise<void>;
  /** 只有“等你”和断掉的才有。 */
  own?: RowProps<ProgressItem>;
  /** 同名的另外几条，收在详情里。 */
  same?: ReactNode[];
  /** 和别的项目里的同名时才有。 */
  project?: string;
}) {
  const [open, setOpen] = useState(false);
  const more = useId();
  const his = lane === "owner" || lane === "interrupted";
  const wait = condition?.state === "waiting" && item.phase === "waiting" ? condition : null;
  const originalTitle = !!item.title && wait?.origin?.text === item.title;
  const phase = his && ownerPhase(item);
  const stage = useStage(wait?.broke ? null : wait);
  const said = stage?.line ?? stateLine(item, condition);
  const line = his && wait ? [whyAsked(wait), wait.broke ? wait.note : said, wait.broke && wait.way].filter(Boolean).join(" · ") : said;
  const to = item.path || (item.thread_id ? "/c/" + item.thread_id : item.mission_id ? "/missions/" + item.mission_id : "");
  const opens = to.startsWith("/c/") ? t`打开对话` : to.startsWith("/missions/") ? t`打开事项` : t`打开自动化`;
  const { lost, settle } = useUnheardWord(item, !!own);
  const acts = own ? progressActs(item, own, { canAnswer, ask, onGoOn }) : [];
  const n = (same?.length ?? 0) + 1;
  const folded = !!item.mission_id || n > 1 || !!item.notice || !!item.evidence?.length || !!item.holds?.length || !!item.files?.length || (!item.outcome && Array.from(line).length > 40);
  return (
    <article data-progress-card {...(own && rowProps(own))} className="ws-item">
      <div className="ws-item-top">
        <h3 title={item.title}>{item.title}</h3>
        {n > 1 && <span className="ws-item-n">{t`同名 ${n} 条`}</span>}
        {his ? <span data-waited className="ws-item-at" title={waitTime(item.since)}>{waited(item, now)}</span>
          : lane === "doing" && !held(item) ? <span data-pace className="ws-item-at" title={waitTime(item.since)}>{elapsed(item.since, now)}</span>
          : <time dateTime={item.since} className="ws-item-at" title={waitTime(item.since)}>{clockTime(item.since)}</time>}
        {to && <Link className={linkClass} href={to} aria-label={opens} title={opens}>{t`打开`}<MoveUpRight size={12} /></Link>}
        {canAnswer && item.mission_id && ["idle", "replied", "done"].includes(lane) && <DeleteMission icon="page" id={item.mission_id} title={item.title} />}
      </div>
      <div className="ws-item-now">
        {phase && !item.detail.includes(phase) && <Badge size="sm" tone={brokeOff(item) ? "danger" : "warning"}>{phase}</Badge>}
        <p title={line}>{item.trigger_id && <>{t`定时任务`} · </>}{project && <>{project} · </>}{line}</p>
        <Live item={item} />
        {stage?.there && <Link className={linkClass} href={RELEASES}>{t`看发布`}</Link>}
        {lane === "waiting" && !item.limit && answers(item, canAnswer) && (
          <button type="button" className={linkClass} onClick={() => ask(item, "cancel-wait")}>{askTitle("cancel-wait", item)}</button>
        )}
        {item.limit && <NoNeedLink thread={item.thread_id!} turn={item.limit} onReceipt={onReceipt} />}
        {lane === "doing" && canAnswer && onReceipt && <StopCheck item={item} onReceipt={onReceipt} />}
        {folded && <button type="button" className="ws-item-fold" aria-expanded={open} aria-controls={more} onClick={() => setOpen(!open)}>{t`详情`}<ChevronRight size={13} /></button>}
      </div>
      {lost && (
        <div role="status" data-unheard className="alex-fade-in flex min-w-0 items-center gap-x-2 text-[12.5px] max-md:flex-wrap">
          <span className="shrink-0 text-[var(--attention-fg)]">{t`没等到回音，不知道送到没有`}</span>
          <span className="min-w-0 truncate text-[var(--ink-3)]">「{lost.text}」</span>
          <IconButton size="sm" className="ml-auto" label={t`不管它了`} onClick={() => settle(lost)} icon={<X className="size-3.5" strokeWidth={1.75} />} />
        </div>
      )}
      <Unsent item={item} />
      {lane === "owner" && <CriteriaStatus compact item={item} canAnswer={canAnswer} />}
      {lane === "owner" && <Uncommitted files={item.files} />}
      {own && acts.length > 0 && <Choices own={own}>{buttons(own, acts)}</Choices>}
      {folded && (
        <div id={more} className="ws-item-more" hidden={!open} data-item-more>
          {item.mission_id && (
            <p className={small}>
              <code className="ws-code mr-3">{workCode(item.mission_id)}</code>
              {!to.startsWith("/missions/") && <Link className={linkClass} href={"/missions/" + item.mission_id}>{t`事项详情`}<ChevronRight size={13} /></Link>}
            </p>
          )}
          {wait ? <WaitContext wait={wait} compact full originalShown={originalTitle} /> : (his || (item.detail !== line && !(item.outcome && item.unassigned))) && <p>{item.detail}</p>}
          {lane === "waiting" && !item.limit && (
            <p className={small}>
              {wait?.kind === "time"
                ? t`到点自动继续`
                : wait?.early
                  ? t`做完就自动开始`
                  : item.next_check && Date.parse(item.next_check) > now
                    ? t`下次检查 ${waitTime(item.next_check)}`
                    : t`等待下一次检查`}
              {item.ask_at ? t` · ${waitTime(item.ask_at)} 仍无进展就问你` : ""}
            </p>
          )}
          <Holds item={item} />
          {lane !== "owner" && <Uncommitted files={item.files} />}
          {item.notice && <p className={small}><OwnerNotice notice={item.notice} /></p>}
          <DeliveryChecklist checks={item.evidence} />
          {n > 1 && <div className="ws-item-same" role="group" aria-label={t`同名的另外几条`}>{same}</div>}
        </div>
      )}
    </article>
  );
}

/** 上线没有：一个点加两三个字，不铺底色。 */
export function Live({ item }: { item: ProgressItem }) {
  const word = liveWord(item);
  return word && <span className="ws-live" data-live={item.live} title={item.live_at && t`${waitTime(item.live_at)} 上线`}>{word}</span>;
}

/** 等额度恢复的，和对话里那一行旁边的是同一个。 */
function NoNeedLink({ thread, turn, onReceipt }: { thread: string; turn: string; onReceipt?: (said: string) => void }) {
  const off = useNoNeed(thread, turn);
  return (
    <>
      <button type="button" className={linkClass} disabled={off.isPending} onClick={() => off.mutate(undefined, { onSuccess: (res) => onReceipt?.(res.text) })}>{t`不用了`}</button>
      <Issue error={off.error} />
    </>
  );
}

export function Holds({ item }: { item: ProgressItem }) {
  if (!item.holds?.length) return null;
  if (language === "en") return <p data-holds className={small}>{t`后续在等这件事`} · {item.holds.join(", ")}</p>;
  const names = item.holds.map((name) => `「${name}」`).join("");
  return <p data-holds className={small}>{t`后面的${names}在等它`}</p>;
}

export function Uncommitted({ files }: { files?: string[] }) {
  if (!files?.length) return null;
  return (
    <details data-uncommitted className={small}>
      <summary className="cursor-pointer">{t`没提交的文件 · ${files.length}`}</summary>
      <ul className="mt-1 max-h-40 overflow-y-auto">
        {files.map((f) => (
          <li key={f} className="[overflow-wrap:anywhere]">
            <code>{f}</code>
          </li>
        ))}
      </ul>
    </details>
  );
}

export function StopCheck({ item, onReceipt }: { item: ProgressItem; onReceipt: (said: string) => void }) {
  const refresh = useRefreshWork();
  const stop = useMutation({
    mutationFn: () => api.interruptThread(item.thread_id!),
    onSuccess: (res) => onReceipt(res.message ?? ""),
    onSettled: () => refresh(),
  });
  if (!item.checking || !item.thread_id) return null;
  return (
    <div>
      <Button size="sm" variant="secondary" loading={stop.isPending} onClick={() => stop.mutate()}>{t`停止检查`}</Button>
      <Issue error={stop.error} />
    </div>
  );
}
