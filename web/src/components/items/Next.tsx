import { t } from "@lingui/core/macro";
import { useMutation } from "@tanstack/react-query";
import { createContext, useContext, useRef, type ReactNode } from "react";
import { useLocation } from "wouter";
import { api, type ProgressItem } from "@/api/client";
import { placeOf, RELEASES, useReleases } from "@/components/home/Publishing";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { DeskSources } from "@/components/home/DeskSources";
import { useNoNeed } from "@/components/home/NoNeed";
import { Button, Go, type ButtonProps } from "@/components/kit/button";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Menu, Panel, type MenuEntry } from "@/components/kit/parts";
import { OwnerReceipt, Rows, Uncommitted, type RowProps, type useToApprove } from "@/components/OwnerList";
import { toast } from "@/components/shell/Toast";
import { WaitContext } from "@/components/WaitContext";
import { MARKS, type Item } from "@/lib/items";
import { itemLine } from "@/lib/itemWords";
import { useStage } from "@/lib/stage";
import type { useGoOn } from "@/lib/useGoOn";
import { can, type ItemAct, type Settle } from "@/components/items/useItemActs";
import { useStill, type OwnerRows } from "@/lib/useOwnerRows";
import type { Review } from "@/components/items/useReview";
import { elapsed, waitTime } from "@/lib/workStatus";
import { Approval, Choice, Decision, GroupQuestion } from "./Asks";
import type { Dialogs, One } from "./One";

interface Props {
  item: Item; it: One; now: number;
  owner: OwnerRows; approve: ReturnType<typeof useToApprove>; whose: (key?: string) => string | undefined; mineOf: (row: ProgressItem) => boolean;
  settle: Settle; goOn: ReturnType<typeof useGoOn>; review?: Review;
  open: (dialog: Dialogs) => void; go: (tab: string) => void;
  /** What the Hub said when he set it to wait. It names what it waits for, and leads there. */
  receipt?: string;
}

/** What comes next, in one place: what waits for him when something does, and else what can be done with it as it stands. */
export function NextBlock(p: Props) {
  const { owner, item, it, now, settle } = p, { data } = it, shown = owner.rows.filter((row) => p.mineOf(row.item)), about = (key?: string) => [undefined, item.id].includes(p.whose(key));
  const list = { ...owner, rows: shown, problem: about(owner.about.problem) ? owner.problem : undefined };
  /** What can also be done with it, unless one of its own buttons does that. */
  const more = ({ phase, message_id }: ProgressItem) => it.mine ? (["complete", "shelve"] as const).filter((act) => can(item, act) && (act === "complete" ? phase !== "confirm" : !message_id)).map((act): MenuEntry => ({ label: act === "complete" ? t`算做完` : t`放下`, onSelect: () => void settle.run(act) })) : [];
  return (
    <Stack data-next={item.state} className="gap-2 empty:hidden">
      {/* It stays when its last row goes, to know where the cursor was and lead it on. */}
      {data && (
          <Rows rows={list} className="flex flex-col gap-3 empty:hidden">
            {(own: RowProps<ProgressItem>) => {
              const { key, item: one } = own.row;
              if (one.approval_id) return <Approval key={key} own={own} now={now} {...p.approve} info={p.approve.info(one)} gone={p.approve.gone(one)} />;
              if (one.group_ask) return <GroupQuestion key={key} own={own} now={now} ask={one.group_ask} onWrite={() => owner.ask(one, "reply")} />;
              if (one.choice) return <Choice key={key} own={own} now={now} choice={one.choice} goOn={p.goOn} />;
              return <Decision key={key} own={own} now={now} data={data} ask={owner.ask} onGoOn={(row) => p.goOn(row.thread_id!)} more={more(one)} toReview={one.phase === "confirm" ? () => p.go("check") : undefined} />;
            }}
          </Rows>
      )}
      {(!shown.length || it.uncertain) && <Held id={item.id}>{!shown.length && <State {...p} />}{it.uncertain && <Uncertain {...p} />}</Held>}
      {p.receipt && item.state === "wait" && <Stack role="status" className="text-xs"><MarkdownMessage evidence content={p.receipt} /></Stack>}
      {about(owner.about.receipt) && <OwnerReceipt owner={owner} className="text-xs" />}
      {settle.problem && <Text size="xs" tone="bad" role="alert" block>{settle.problem}</Text>}
    </Stack>
  );
}

/* What takes effect with one press holds still first, like the rows that wait for him (useStill): the next item may have come under
   a finger that was already on its way down, and a button that moved is not the one he meant. */
const Still = createContext(true);
function Held({ id, children }: { id: string; children: ReactNode }) {
  const box = useRef<HTMLDivElement>(null), { still, early, guard } = useStill(box);
  return (
    <Still value={still(id)}>
      <Stack ref={box} onClickCapture={guard} className="empty:hidden">
        <Stack data-row={id} className="gap-2 empty:hidden">{children}{early === id && <Text size="xs" tone="soft" role="status" data-early>{t`刚换过，这一下没算，请再按一次`}</Text>}</Stack>
      </Stack>
    </Still>
  );
}
function Once({ variant, loading, disabled, onClick, children }: Pick<ButtonProps, "variant" | "loading" | "disabled" | "onClick" | "children">) {
  const still = useContext(Still);
  return <Flex data-choices><Button variant={variant} loading={loading} disabled={disabled} aria-disabled={!still || undefined} className="aria-disabled:cursor-default aria-disabled:opacity-50" onClick={onClick}>{children}</Button></Flex>;
}

/** The connection broke after it was handed over. Nobody can tell from here whether it was done, so it is not sent again. */
function Uncertain({ it }: Props) {
  const mail = it.uncertain!, done = useMutation({ mutationFn: () => api.reviewMissionRun(it.mission!.mission.ID, mail.id), onSettled: () => it.renew() });
  return (
    <Stack role="alert" data-uncertain>
      <Panel tone="bad" title={t`执行结果待核对`} note={t`连接中断或由备份恢复，请先检查原对话及实际产出。核对后不重发此指令，后续排队任务可继续执行。`}
        foot={it.mine && <><Once variant="primary" loading={done.isPending} onClick={() => done.mutate()}>{t`已核对，不重发`}</Once>{mail.thread_id && <Go variant="secondary" to={"/c/" + mail.thread_id}>{t`检查原对话`}</Go>}</>}>
        <Text size="xs" tone="soft" block className="whitespace-pre-wrap [overflow-wrap:anywhere]">{mail.instruction}</Text>
        {done.error && <Text size="xs" tone="bad" block>{done.error.message}</Text>}
      </Panel>
    </Stack>
  );
}

function State({ item, it, now, open, go, review, settle, owner }: Props) {
  const { state } = item, { data } = it, op = item.ops[0]?.item, thread = item.thread, line = itemLine(item, data), tone = MARKS[state].tone;
  const [, navigate] = useLocation(), there = "/c/" + thread + (item.desk?.reply ? "?reply=" + encodeURIComponent(item.desk.reply) : "");
  const talk = (name: string, variant: "secondary" | "ghost" = "secondary") => thread && <Go variant={variant} to={there}>{name}</Go>;
  const act = (act: ItemAct, name: string, variant: "primary" | "secondary" | "ghost" = "secondary") => it.mine && can(item, act) && <Once key={act} variant={variant} loading={settle.doing === act} disabled={!!settle.doing} onClick={() => void settle.run(act)}>{name}</Once>;
  const say = it.mine && thread && <Button onClick={() => open("say")}>{t`退回修改`}</Button>;
  /** What is asked of him here, and what comes of the buttons. */
  const how = (words: string) => <Text data-how size="xs" tone="soft" block>{words}</Text>;
  if (it.uncertain) return null;
  switch (state) {
    case "stuck": {
      const release = item.results.length > 0 && item.desk?.state !== "failed";
      return <Panel tone={tone} title={line || t`没有做完`} note={item.desk?.quote || (item.desk?.source && item.desk.source !== item.title ? t`出自「${item.desk.source}」` : undefined) || (release ? t`做出来的都在，交付还差一步。` : t`可以从断开的地方接着做。`)}
        foot={<>{act("continue", t`继续`, "primary")}{act("complete", t`完成`)}{act("shelve", t`放下`, "ghost")}{talk(t`打开对话`, "ghost")}</>}>
        {it.mine && can(item, "continue") && how(can(item, "complete") ? t`点「继续」，Alex 在原对话里接着做。已经办好点「完成」，不做了点「放下」。` : t`点「继续」，Alex 在原对话里接着做。`)}
      </Panel>;
    }
    case "review": {
      const missing = it.standards?.missing ?? [], unchecked = item.desk?.unchecked_note ?? item.results[0]?.unchecked_note, open_ = review && review.criteria.length > review.checked.length;
      const title = missing.length ? t`还缺 ${missing.length} 条证据` : it.standards ? t`标准都有证据，看一眼就能收` : unchecked ? t`做出来了，有一处没验证` : t`做出来了，等你看过`;
      const why = missing.length ? missing.join(t`；`) : unchecked || line;
      return <Panel tone={tone} title={title} note={why}
        foot={<>{open_ ? <Button variant="primary" onClick={() => go("check")}>{t`去逐条核对`}</Button> : act("complete", t`完成`, "primary")}{say}{act("shelve", t`放下`, "ghost")}<Menu label={t`其他处理`} items={[it.mine && can(item, "continue") && { label: t`继续`, onSelect: () => void settle.run("continue") }, !!thread && { label: t`看回复`, onSelect: () => navigate(there) }]} /></>}>
        {it.mine && !open_ && can(item, "complete") && how(say ? t`看过没问题点「完成」，要改点「退回修改」。` : t`看过没问题点「完成」。`)}
      </Panel>;
    }
    case "doing": return <Doing item={item} it={it} now={now} line={line} say={it.mine && thread ? () => open("say") : undefined} talk={talk(t`看过程`)} />;
    case "wait": return <Waiting item={item} it={it} line={line} owner={owner} talk={<>{item.desk?.remainder && <>{act("continue", t`继续`)}{act("complete", t`完成`)}{act("shelve", t`放下`, "ghost")}</>}{talk(t`打开对话`, "ghost")}</>} run={() => open("run")} />;
    case "todo": return <Panel tone={tone} title={t`还没派出去`} note={line && line !== item.title ? line : t`选好对话和目录就能开始。`}
      foot={<>{it.mine && it.mission && <><Button variant="primary" onClick={() => open("run")}>{t`开始执行`}</Button><Button onClick={() => open("wait")}>{t`等条件再开始`}</Button></>}{act("shelve", t`放下`, "ghost")}{talk(it.mission ? t`打开对话` : t`去安排`, it.mission ? "ghost" : "secondary")}</>} />;
    case "off": if (item.broke) return <Panel tone={tone} title={t`没做完，先放着了`} note={[line, t`接着做会从断开的地方继续。`].filter(Boolean).join(" ")} foot={<>{act("continue", t`接着做`, "primary")}{talk(t`打开对话`, "ghost")}</>} />;
      return <Panel tone={tone} title={item.mission ? t`已归档，对话和文件都在` : t`你说过不要了`} note={t`恢复以后会回到原来的清单里。`} foot={act("reopen", t`恢复`, "primary")} />;
    case "done": {
      // Nothing was handed in on its own: where it ended is in the conversation, and that is said here.
      if (!item.unsaid && !item.quiet && it.mission && !it.reading && !it.products.length && !it.mission.latest_result && thread) return <Panel tone="calm" title={line || t`已完成`} foot={talk(t`打开对话`)} />;
      if (!item.unsaid || item.quiet) return null;
      const confirm = act("complete", t`确认完成`);
      return <Panel tone="calm" title={t`做完了，没有单独确认`} note={t`你没提过它，就当已经完成。看过可以确认一下，不对就退回去改。`} foot={confirm || say ? <>{confirm}{say}</> : talk(t`打开对话`)} />;
    }
    default: {
      const since = item.desk?.since, why = item.desk?.quote ?? (item.desk?.source ? t`出自「${item.desk.source}」` : undefined);
      return op ? <Panel tone={tone} title={line || item.title} note={item.desk?.quote} foot={talk(t`去对话里答复`)} /> : <Panel tone={tone} title={line || t`等你拿主意`} note={<>{why !== line && why && <>{why} · </>}{since && <time data-waited dateTime={since} title={waitTime(since)}>{t`等了 ${elapsed(since, now)}`}</time>}</>}
        foot={<>{!item.desk?.same && talk(t`去对话里答复`)}{act("complete", t`完成`)}{act("shelve", t`放下`, "ghost")}{it.mine && can(item, "continue") && <Menu label={t`其他处理`} items={[{ label: t`继续`, onSelect: () => void settle.run("continue") }]} />}</>}>
        {item.desk?.same && <DeskSources item={item.desk} />}
        {it.mine && can(item, "complete") && how(t`要你做的就是上面这件。办好了点「完成」，有话要说就去对话里答复。`)}
      </Panel>;
    }
  }
}

function Doing({ item, it, now, line, say, talk }: { item: Item; it: One; now: number; line: string; say?: () => void; talk: ReactNode }) {
  const op = item.ops.find((o) => o.lane === "doing")?.item, { items, going } = useReleases(it.mine), commits = item.results.flatMap((r) => r.products.map((p) => p.commit?.toLowerCase())).filter(Boolean) as string[];
  const release = items.find((r) => r.commit && commits.some((c) => c.startsWith(r.commit!.toLowerCase()) || r.commit!.toLowerCase().startsWith(c)));
  const pace = op?.since && op.phase === "running" && t`做了 ${elapsed(op.since, now)}`;
  const stop = useMutation({ mutationFn: () => api.interruptThread(op!.thread_id!), onSuccess: (res) => toast(res.message || t`已停下`), onSettled: () => it.renew() });
  const queue = release?.state === "queued" ? t`排队上线，${placeOf(release, going)}` : release?.state === "checking" ? t`正在检查，过了就上线` : "";
  return (
    <Panel tone="live" title={queue || line || t`正在做`} note={[queue && line !== queue && line, pace, op?.delay && op.detail !== line && op.detail].filter(Boolean).join(" · ") || undefined}
      foot={<>{say && op?.phase !== "waiting" && <Button variant="primary" onClick={say}>{t`补一句话`}</Button>}{it.mine && op?.thread_id && <Once variant="secondary" loading={stop.isPending} onClick={() => stop.mutate()}>{op.checking ? t`停止检查` : t`停下`}</Once>}{talk}{release && <Go to={RELEASES}>{t`看发布`}</Go>}</>}>
      {stop.error && <Text size="xs" tone="bad" role="alert" block>{stop.error.message}</Text>}
    </Panel>
  );
}

function Waiting({ item, it, line, owner, talk, run }: { item: Item; it: One; line: string; owner: OwnerRows; talk: ReactNode; run: () => void }) {
  const op = item.ops.find((o) => o.lane === "waiting")?.item, { wait } = it, stage = useStage(wait?.broke ? null : wait), off = useNoNeed(op?.thread_id ?? "", op?.limit ?? "");
  const paused = it.mission?.mission.Status === "paused" && !wait;
  // A time comes by itself, and so does the end of other work here. Anything else is looked at now and then.
  const looks = wait?.early && wait.kind !== "time" ? !wait.broke && t`做完就自动开始` : op?.next_check && !op.limit && wait?.kind !== "time" && (Date.parse(op.next_check) > Date.now() ? t`下次检查 ${waitTime(op.next_check)}` : t`等待下一次检查`);
  const cancel = it.mine && !op?.limit && op?.mission_id && op.generation;
  return (
    <Panel tone="calm" title={stage?.line ?? line ?? t`在等条件`} note={[looks, op?.ask_at && t`${waitTime(op.ask_at)} 仍无进展就问你`].filter(Boolean).join(" · ") || (paused ? t`已经暂停，恢复后接着做。` : undefined)}
      foot={<>{paused && it.mine && <Button variant="primary" onClick={run}>{t`恢复并接着做`}</Button>}
        {cancel && <Button onClick={() => owner.ask(op, "cancel-wait")}>{t`取消等待`}</Button>}
        {op?.limit && it.mine && <Once variant="secondary" loading={off.isPending} onClick={() => void off.mutateAsync().then((res) => toast(res.text), () => {})}>{t`不用了`}</Once>}
        {stage?.there && <Go variant="secondary" to={RELEASES}>{t`看发布`}</Go>}{talk}</>}>
      {wait && <WaitContext wait={wait} compact full />}
      {!!op?.files?.length && <Stack className="text-xs"><Uncommitted files={op.files} /></Stack>}
      {cancel && <Text size="xs" tone="faint" block className="mt-2">{t`想现在就做，先取消等待，再交代下一步。`}</Text>}
      {off.error && <Text size="xs" tone="bad" role="alert" block>{off.error.message}</Text>}
    </Panel>
  );
}
