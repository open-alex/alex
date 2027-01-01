import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { Check, X } from "lucide-react";
import { useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { type ApprovalInfo, type GroupAsk, type OwnerChoice, type ProgressItem, type ProgressSnapshot } from "@/api/client";
import { ApprovalRequest } from "@/components/approvals/ApprovalRequest";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { Button, Go, IconButton, Jump } from "@/components/kit/button";
import { Flex, Grow, Stack, Text } from "@/components/kit/layout";
import { Mark, Menu, Panel, type MenuEntry, type Tone } from "@/components/kit/parts";
import { askedWhat, choiceActs, groupAskActs, groupAskFound, Holds, marked, ownerPhase, progressActs, rowProps, Uncommitted, Unsent, useUnheardWord, waited, whyAsked, type OwnerAct, type RowProps, type useToApprove } from "@/components/OwnerList";
import { OwnerNotice } from "@/components/OwnerNotice";
import { SignInThere } from "@/components/home/Failed";
import { RELEASES } from "@/components/home/Publishing";
import { Badge } from "@/components/ui/badge";
import { Questionnaire, QuestionnaireChoice, QuestionnaireChoiceDescription, QuestionnaireChoices, QuestionnaireInput, QuestionnaireItem, QuestionnaireTitle } from "@/components/ui/questionnaire";
import { WaitContext } from "@/components/WaitContext";
import { useStage } from "@/lib/stage";
import type { useGoOn } from "@/lib/useGoOn";
import type { OwnerRows } from "@/lib/useOwnerRows";
import { brokeOff, goesOn, stateLine, waitTime } from "@/lib/workStatus";

/* What waits for him, one block each. When a button may be pressed, what it says once it was, and what is asked first is the
   same as at the desk and in the conversation (OwnerList, useOwnerRows). Only the looks are made here. */

type Own = RowProps<ProgressItem>;
/** The buttons of a block. After a press they keep their place, and the words of it stand there instead. */
function Foot({ own: { row, early }, children }: { own: Own; children: ReactNode }) {
  const { said } = row, result = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => { if (said && result.current?.parentElement?.contains(document.activeElement)) result.current.focus({ preventScroll: true }); }, [said]);
  return (
    <div data-choices className="relative w-full min-w-0">
      <Flex wrap className={said ? "invisible" : "k-head"}>{children}</Flex>
      {early && !said && !row.doing && <span role="status" data-early className="pointer-events-none absolute bottom-full left-0 z-10 mb-1.5 rounded-md border bg-popover px-2 py-1 text-xs text-muted-foreground shadow-sm">{t`清单刚变过，这一下没算，请再按一次`}</span>}
      {said && <span ref={result} tabIndex={-1} className="absolute inset-0 flex items-center gap-1.5 text-sm font-medium outline-none"><Check className="size-4 text-ok" />{said}</span>}
    </div>
  );
}
const press = ({ row, still }: Own, said = "") => ({
  loading: !!row.doing && row.doing === said,
  "aria-disabled": !still || !!row.doing || !!row.said || undefined,
  className: "aria-disabled:cursor-default" + (row.doing && row.doing === said ? "" : " aria-disabled:opacity-50"),
});
const MOST = 3;
/** What he would press first is filled, the next two are buttons, and the rest is one press further away. */
function Buttons({ own, acts, more = [], lead, children }: { own: Own; acts: OwnerAct[]; /** What has to be done before any of these */ lead?: ReactNode; more?: MenuEntry[]; children?: ReactNode }) {
  const main = Math.max(0, acts.findIndex((a) => a.primary)), list = [...acts.slice(main, main + 1), ...acts.filter((_, n) => n !== main)];
  const rest = [...list.slice(MOST).map((a) => ({ label: a.label, disabled: a.off || !!own.row.doing, onSelect: a.run })), ...more];
  return (
    <Foot own={own}>
      {lead}{list.slice(0, MOST).map((a, n) => <Button key={a.label} {...press(own, a.said)} disabled={a.off} variant={n || lead ? "secondary" : "primary"} onClick={a.run}>{a.label}</Button>)}
      {children}
      {rest.length > 0 && <Menu items={rest} label={t`其他处理`} />}
    </Foot>
  );
}
const Waits = ({ item, now }: { item: ProgressItem; now: number }) => <><span data-waited title={waitTime(item.since)}>{waited(item, now)}</span>{item.notice && <> · <OwnerNotice notice={item.notice} /></>}</>;

export function Approval({ own, now, info, gone, unread, nodeName }: { own: Own; now: number } & Omit<ReturnType<typeof useToApprove>, "info" | "gone"> & { info?: ApprovalInfo; gone: boolean }) {
  const { item } = own.row;
  return (
    <ApprovalRequest {...rowProps(own)} data-progress-card data-approval-row raw own={own} id={item.approval_id!} info={info} gone={gone} readAt={now} fallback={item.detail} fold={76} unread={unread} name={item.title}
      meta={<>{info?.NodeID && `${nodeName(info.NodeID)} · `}<Waits item={item} now={now} /></>}>
      <Unsent item={item} /><Holds item={item} />
    </ApprovalRequest>
  );
}

/** A question with a few ways to go on. He picks one, or says it in his own words, and then says that this is it. */
export function Choice({ own, now, choice: c, goOn }: { own: Own; now: number; choice: OwnerChoice; goOn: ReturnType<typeof useGoOn> }) {
  const { item } = own.row, acts = choiceActs(c, item.title, own), ways = acts.slice(0, -1), later = acts.at(-1)!;
  const [picked, pick] = useState<string>(), [words, setWords] = useState(""), mine = words.trim();
  const go = () => mine
    ? own.run(own.row, t`已送到原对话`, () => goOn(c.thread_id, mine).then(() => t`照你说的接着做「${item.title}」`))
    : ways[Number(picked)]?.run();
  return (
    <Stack as="article" data-progress-card data-choice={c.id} {...rowProps(own)} className="outline-none">
      <Panel>
        <Questionnaire items={[{ name: "way", choices: ways.map((_, n) => ({ value: String(n) })) }]} defaultItem="way" shortcuts="numbers" onSubmit={(e) => e.preventDefault()}>
          <QuestionnaireItem name="way">
            <QuestionnaireTitle><MarkdownMessage content={c.question} /></QuestionnaireTitle>
            <Text size="xs" tone="soft" block className="mt-1 mb-3">{t`选完就开始`} · <Waits item={item} now={now} /></Text>
            <QuestionnaireChoices>
              {ways.map((way, n) => (
                <QuestionnaireChoice key={way.label} value={String(n)} checked={!mine && picked === String(n)} onChange={() => { pick(String(n)); setWords(""); }}>
                  <Flex wrap className="gap-x-2 gap-y-0.5 font-medium"><span className="min-w-0">{way.label}</span>{way.recommended && <Badge variant="secondary" className="rounded-[4px] px-1.5 font-normal">{t`推荐`}</Badge>}</Flex>
                  {way.result && <QuestionnaireChoiceDescription>{way.result}</QuestionnaireChoiceDescription>}
                </QuestionnaireChoice>
              ))}
              <div className="px-2 pt-1"><QuestionnaireInput aria-label={t`自己写`} placeholder={t`或者自己写…`} value={words} onChange={(e) => setWords(e.target.value)} /></div>
            </QuestionnaireChoices>
          </QuestionnaireItem>
        </Questionnaire>
        <Unsent item={item} />
        <Stack className="mt-3">
          <Foot own={own}>
            <Go to={"/c/" + c.thread_id} className="-ml-2">{t`打开原对话`}</Go><Grow />
            <Button variant="ghost" {...press(own, later.said)} onClick={later.run}>{later.label}</Button>
            <Button variant="primary" {...press(own, mine ? t`已送到原对话` : ways[Number(picked)]?.said)} disabled={!mine && picked === undefined} onClick={go}>{t`就这么定`}</Button>
          </Foot>
        </Stack>
      </Panel>
    </Stack>
  );
}

/** Somebody asked in a group, and the bot was not sure that it may say this, or could not answer. */
export function GroupQuestion({ own, now, ask, onWrite }: { own: Own; now: number; ask: GroupAsk; onWrite: () => void }) {
  const { item } = own.row, found = ask.found ?? [], about = groupAskFound(ask), failed = ask.state === "failed";
  return (
    <Stack as="article" data-progress-card data-group-ask {...rowProps(own)} className="outline-none">
      <Panel tone={failed ? "bad" : "warn"} title={askedWhat(ask)} note={<>{failed ? t`没答上` : t`拿不准`} · {ask.group ? t`${ask.by} · 群「${ask.group}」` : ask.by} · <Waits item={item} now={now} /></>} foot={<Buttons own={own} acts={groupAskActs(ask, own, onWrite)} />}>
        <Stack className="gap-2 [overflow-wrap:anywhere]">
          {about.length > 0 && (
            <Text size="xs" tone="warn" block>{t`草稿没有发出去，里面可能带出${about.join(t`、`)}。`}
              {ask.profile && found.every((f) => f.kind === "code") && <Trans>这些要是可以说，到<Jump to={"/profiles/" + ask.profile}>它的机器人档案</Jump>里打开「可以讲代码细节」，以后就直接答。</Trans>}
            </Text>
          )}
          {ask.why && <Text size="xs" tone="soft" block className="whitespace-pre-wrap">{ask.why}</Text>}
          {ask.draft && <blockquote data-draft aria-label={t`草稿`} tabIndex={0} className="max-h-48 overflow-y-auto rounded-md bg-fill px-3 py-2 text-sm leading-6 whitespace-pre-wrap">{marked(ask.draft, found.map((f) => f.text))}</blockquote>}
        </Stack>
      </Panel>
    </Stack>
  );
}

/** It failed, is done and waits for his word, or has waited too long. */
export function Decision({ own, now, data, ask, onGoOn, more, toReview }: { own: Own; now: number; data: ProgressSnapshot; ask: OwnerRows["ask"]; onGoOn: (item: ProgressItem) => void | Promise<void>; more?: MenuEntry[]; /** To its standards, when there are some */ toReview?: () => void }) {
  const { item } = own.row, wait = data.conditions?.find((w) => w.id === item.wait_id), stuck = wait?.state === "waiting" && item.phase === "waiting" ? wait : undefined;
  const { lost, settle } = useUnheardWord(item, true), stage = useStage(stuck?.broke ? null : stuck);
  const acts = progressActs(item, own, { canAnswer: data.can_answer, ask, onGoOn: goesOn(item) ? onGoOn : undefined });
  const line = stuck ? whyAsked(stuck) : stateLine(item, wait), phase = ownerPhase(item), n = item.checked?.length ?? 0, total = item.criteria?.length ?? 0;
  const tone: Tone = brokeOff(item) ? "bad" : item.phase === "confirm" ? "info" : "warn";
  const path = item.path && !item.path.startsWith("/c/") ? item.path : item.trigger_id ? "/automations" : "";
  const about = stuck || item.detail && item.detail !== line || item.phase === "confirm" && total > 0 && !n && data.can_answer || lost || item.unsent || item.holds?.length || item.files?.length;
  return (
    <Stack as="article" data-progress-card {...rowProps(own)} className="outline-none">
      <Panel tone={tone} title={line || phase} note={<>{[item.trigger_id && t`定时任务`, phase && !line.includes(phase) && phase].filter(Boolean).map((x) => <span key={x as string}>{x} · </span>)}<Waits item={item} now={now} />{total > 0 && item.phase === "confirm" && <> · {t`你已核对 ${n} / ${total}`}</>}</>}
        foot={acts.length || more?.length || item.thread_id || path ? (
          <Buttons own={own} acts={acts} more={more} lead={item.sign_in && item.thread_id && data.can_answer && <SignInThere thread={item.thread_id} />}>
            {toReview && total > 0 && <Button data-goes onClick={toReview}>{t`逐项验收`}</Button>}
            {item.phase === "copy" && item.thread_id && <Go variant="secondary" to={"/c/" + item.thread_id}>{t`看执行副本并放回`}</Go>}
            {path && <Go to={path}>{t`打开自动化`}</Go>}
            {item.thread_id && item.phase !== "copy" && <Go to={"/c/" + item.thread_id}>{t`打开对话`}</Go>}
            {stage?.there && <Go to={RELEASES}>{t`看发布`}</Go>}
          </Buttons>
        ) : undefined}>
        {about && <Stack className="gap-2 text-xs [overflow-wrap:anywhere]">
          {stuck && <WaitContext wait={stuck} compact full />}
          {item.detail && item.detail !== line && !stuck && <Text size="xs" tone="soft" block className="whitespace-pre-wrap">{item.detail}</Text>}
          {item.phase === "confirm" && total > 0 && !n && data.can_answer && <><Text size="xs" tone="soft" block>{t`点「确认做完」会通过全部条件`}</Text><Stack as="ul" className="gap-1">{item.criteria!.map((x, i) => <Flex key={i} as="li" className="items-start text-sm"><Mark tone="calm" dashed /><Text>{x}</Text></Flex>)}</Stack></>}
          {lost && (
            <Flex role="status" data-unheard><Text size="xs" tone="warn">{t`没等到回音，不知道送到没有`}</Text><Text size="xs" tone="soft" clip>「{lost.text}」</Text>
              <IconButton size="xs" label={t`不管它了`} icon={<X />} onClick={() => settle(lost)} /></Flex>
          )}
          <Unsent item={item} /><Holds item={item} /><Uncommitted files={item.files} />
        </Stack>}
      </Panel>
    </Stack>
  );
}
