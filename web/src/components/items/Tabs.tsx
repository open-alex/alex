import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useInfiniteQuery, useMutation, useQuery } from "@tanstack/react-query";
import { PackageOpen, Undo2 } from "lucide-react";
import { useState, type ReactNode } from "react";
import { api, type MilestoneItem, type MissionDetail, type Product, type WorkResult } from "@/api/client";
import { endedWaits, joinWaits } from "@/api/waits";
import { MissionReply } from "@/components/MissionReply";
import { Button, Go, Jump } from "@/components/kit/button";
import { AreaField, Checkbox } from "@/components/kit/form";
import { Flex, Stack, Text } from "@/components/kit/layout";
import { Sec } from "@/components/kit/page";
import { Empty, Facts, Fold, Mark, Row, Rows } from "@/components/kit/parts";
import { harnessDisplayName } from "@/components/models/modelUtils";
import { productState } from "@/components/Products";
import { toast } from "@/components/shell/Toast";
import { Reading } from "@/components/Unread";
import { WaitContext } from "@/components/WaitContext";
import { locale } from "@/i18n";
import { useTextDraft } from "@/lib/composer";
import type { Item } from "@/lib/items";
import { itemLine } from "@/lib/itemWords";
import type { Review } from "@/components/items/useReview";
import { clockTime, instructionSummary, isRepair, isWakePrompt, originalInstruction, stateName, waitTime, workCode } from "@/lib/workStatus";
import { kindOf, past } from "./kinds";
import { Picker, ProductView } from "./Product";
import { Rounds } from "./Rounds";
import type { Dialogs, One } from "./One";

export interface Part { it: One; open: (dialog: Dialogs) => void; item: Item; say: (words: string, product?: Product) => Promise<unknown>; go: (tab: string) => void; /** Which of what was made is open */ picked?: string; pick: (id: string) => void }

/** What is still missing, said by what was made itself. */
function left(results: WorkResult[]) {
  const out: string[] = [];
  for (const r of results) {
    if (r.state === "owner" && r.detail) out.push(r.detail);
    for (const p of r.products.filter((p) => !past(p))) {
      if ((p.state === "failed" || p.state === "held") && r.state !== "failed") continue; // 后面那次已经接着处理了
      if (["queued", "checking", "failed", "held", "draft"].includes(p.state)) out.push(`${p.title}：${productState(p).text}`);
      else if (p.state === "committed" && r.products.some((o) => o.version)) out.push(t`${p.title}：已提交，没有上线记录`);
    }
  }
  return out;
}

export function Out({ it, item, say, go, picked, pick }: Part) {
  const { results, mission } = it, made = it.products, at = made.find((p) => p.id === picked) ?? made[0];
  const answer = mission?.latest_result, last = mission?.mailbox?.at(-1);
  if (it.reading) return <Reading of={it.reading} />;
  const now = made.filter((p) => !past(p)), checked = [...new Set(now.flatMap((p) => p.checked || []))], unchecked = [...new Set([...now.flatMap((p) => p.unchecked || []), ...[item.desk?.unchecked_note].filter((x): x is string => !!x)])], rest = left(results);
  const standards = it.standards, missing = standards?.missing ?? [], told = results.map((r) => r.summary).filter(Boolean);
  // Words from before it went live may still say that it has not.
  const { reply_at: wrote, live_at: went } = item.desk ?? {}, early = wrote && went && Date.parse(wrote) < Date.parse(went) ? wrote : undefined;
  // What it came to, when nobody wrote it down with what was made.
  const end = item.state === "done" && !item.quiet ? itemLine(item, it.data) : "", plain = (words = "") => words.replace(/\s+/g, " "), summary = told.length || !end || end === item.title || plain(answer).includes(end.slice(0, 40)) ? told : [end];
  return (
    <>
      {at ? (
        <Stack className="gap-5" data-result-page={results[0]?.id}>
          {made.length > 1 && <Picker of={made} at={at} onPick={(p) => pick(p.id)} />}
          <ProductView key={at.id} product={at} named={made.length > 1} proves={standards?.items?.filter((x) => x.made?.some((p) => p.id === at.id)).map((x) => x.number)} onProves={() => go("check")} />
        </Stack>
      ) : answer ? null : <Empty icon={<PackageOpen />} title={t`还没有做出东西`} note={t`有了网页、代码、图片或结论，会先放在这里。`} action={item.thread ? <Go variant="secondary" to={"/c/" + item.thread}>{t`看做到哪了`}</Go> : undefined} />}
      {results.length > 1 && (
        <Sec name={t`各项成果`} note={t`${results.length} 项`}>
          {results.map((r) => { const first = r.products.find((p) => !past(p)) ?? r.products[0]; return <Row key={r.id} title={r.title} note={r.summary || undefined} lead={<Mark tone={first && first.id === at?.id ? "info" : "calm"} />} value={r.products.length > 1 && t`${r.products.length} 样`} onOpen={first && (() => pick(first.id))} opens={t`看「${r.title}」`} />; })}
        </Sec>
      )}
      {summary.length > 0 && results.length < 2 && <Sec name={t`说明`} note={early && t`上线前写的，${waitTime(early)}`} bare>{summary.map((words, i) => <Text key={i} block data-summary className="leading-6 whitespace-pre-wrap [overflow-wrap:anywhere]">{words}</Text>)}</Sec>}
      {answer && <Answer last={last} text={answer} name={at ? t`最近的回复` : t`结果`} />}
      {(at || checked.length > 0 || unchecked.length > 0 || standards) && (
        <Sec name={t`靠得住吗`}>
          {standards && <Row title={missing.length ? t`${standards.count} / ${standards.total} 条标准有证据` : t`标准都有证据`} note={missing.length ? t`缺：${missing.join(t`；`)}` : t`执行器交来的，你还可以逐条核对`} lead={<Mark {...missing.length ? { tone: "warn" as const } : { tone: "good" as const, value: 1 }} />} onOpen={() => go("check")} opens={t`看完成标准`} />}
          {standards?.verified?.map((v) => <Row key={v.commit} title={v.live ? t`${v.commit.slice(0, 12)} 已上线 ${v.version ?? ""}` : t`${v.commit.slice(0, 12)} 已进入 ${v.branch || t`目标分支`}`} note={t`Alex 已核对`} lead={<Mark tone="good" value={1} />} />)}
          {checked.map((x) => <Row key={x} title={x} lead={<Mark tone="good" value={1} />} value={t`验证过`} />)}
          {unchecked.map((x) => <Row key={x} title={x} lead={<Mark tone="warn" />} value={t`没验证`} />)}
          {!standards && !checked.length && !unchecked.length && <Row title={t`没有写验证过什么`} lead={<Mark tone="calm" dashed />} />}
          {rest.map((x) => <Row key={x} title={x} lead={<Mark tone="calm" dashed />} value={t`还剩`} />)}
          {!rest.length && at && <Row title={missing.length ? t`仍有完成标准缺少证据` : t`没有别的没做`} lead={<Mark {...missing.length ? { tone: "calm" as const, dashed: true } : { tone: "good" as const, value: 1 }} />} value={t`还剩什么`} />}
        </Sec>
      )}
      {(item.thread || at) && it.mine && <Wants key={at?.id} id={at?.id ?? item.id} name={at?.title} send={(words) => say(words, at)} />}
    </>
  );
}
function Answer({ last, text, name }: { last?: Mail; text: string; name: string }) {
  const long = text.length > 1500, [full, setFull] = useState(false);
  return (
    <Sec name={name} bare acts={last?.thread_id && last.reply_message_id && <Go to={`/c/${last.thread_id}?reply=${encodeURIComponent(last.reply_message_id)}`}>{t`定位回复`}</Go>}>
      <Stack data-execution-result className={"text-sm leading-6 [overflow-wrap:anywhere]" + (long && !full ? " max-h-[26rem] overflow-hidden mask-b-from-80%" : "")}><MissionReply item={last} text={text} /></Stack>
      {long && <Flex className="k-head"><Button variant="ghost" aria-expanded={full} onClick={() => setFull(!full)}>{full ? t`收起结果` : t`展开完整结果`}</Button></Flex>}
    </Sec>
  );
}
/** Said right below what it is about, and it goes to the conversation that made it. */
function Wants({ id, name, send }: { id: string; name?: string; send: (words: string) => Promise<unknown> }) {
  const [words, setWords] = useTextDraft("item-want:" + id);
  const go = useMutation({ mutationFn: () => send(words.trim()), onSuccess: () => { setWords(""); toast(t`已送到原来的对话，改好以后这里会跟着变`); } });
  return (
    <Sec name={t`哪里不对`} note={t`会送到做它的那条对话，接着改`} bare>
      <Stack className="-mx-3">
        <AreaField name={name ? t`「${name}」要改的` : t`要改的`} aria-label={t`哪里要改`} rows={2} value={words} readOnly={go.isPending} onChange={setWords} placeholder={t`直接说，比如「标题太长，改短一点」`} error={go.error?.message} />
        {(words.trim() || go.isPending) && <Flex className="justify-end px-3"><Button variant="primary" disabled={!words.trim()} loading={go.isPending} onClick={() => go.mutate()}>{t`发送`}</Button></Flex>}
      </Stack>
    </Sec>
  );
}

type Mail = NonNullable<MissionDetail["mailbox"]>[number];
const facts = (data: MissionDetail) => {
  const { delivery, mission, mailbox } = data, completed = mission.Status === "completed", last = mailbox?.at(-1), answered = last?.status === "done" && !!last.reply_message_id;
  if (!completed && !delivery?.steps && !mailbox?.length) return;
  const title = completed && delivery?.verified ? t`检查通过` : completed && delivery?.ended ? t`已完成` : completed ? t`已标记完成，未核实独立交付` : answered ? t`有结果，可以看了` : t`还没做完`;
  const note = !delivery ? t`Hub 未返回交付记录。` : delivery.steps ? "" : completed ? delivery.ended || t`没有独立检查记录，是你看过以后点的完成。` : answered ? t`它给了结果，没有另外检查过。你看过没问题，就点「验收并完成」。` : "";
  return { title, note, good: completed && !!delivery?.verified };
};
/** What a criterion rests on. Each opens where it is shown in full. */
const Made = ({ of, onOpen }: { of?: MilestoneItem["made"]; onOpen: (id: string) => void }) => !of?.length ? null : (
  <Flex wrap data-made className="gap-1.5 pt-1.5">
    {of.map((p) => <Button key={p.id} className="h-auto min-h-7 max-w-full min-w-0 py-1 font-normal" title={p.title} onClick={() => onOpen(p.id)}><Text size="xs" tone="soft" className="shrink-0">{kindOf(p).name}</Text><Text size="xs" clip>{p.title}</Text><Text size="xs" tone="faint" className="shrink-0">{productState(p).text}</Text></Button>)}
  </Flex>
);
export function Verify({ it, open, item, go, pick, review: r }: Part & { review?: Review }) {
  const { mission } = it, standards = it.standards, made = mission && facts(mission), checks = mission?.delivery?.checklist ?? item.ops.find((op) => op.item.evidence?.length)?.item.evidence ?? [];
  const last = mission?.mailbox?.at(-1), repair = isRepair(last) && !r?.closed, tasks = mission?.tasks ?? [], ended = tasks.filter((x) => x.Status === "done" || x.Status === "failed").length;
  if (it.reading) return <Reading of={it.reading} />;
  const show = (id: string) => { pick(id); go("out"); };
  const goal = mission?.revisions?.at(-1)?.Goal;
  return (
    <>
      {goal && <Sec name={t`目标`} bare><Text block data-goal className="leading-6 whitespace-pre-wrap [overflow-wrap:anywhere]">{goal}</Text></Sec>}
      <Stack data-mission-review={mission && r ? mission.mission.ID : undefined} data-milestone-evidence={standards ? "" : undefined}>
        <Sec name={t`完成标准`} note={[standards && t`${standards.count}/${standards.total} 条有证据`, r && r.criteria.length > 0 && t`你已核对 ${r.checked.length} / ${r.criteria.length}`].filter(Boolean).join(" · ") || undefined}
          acts={r && !r.closed && <Button onClick={() => open("revise")}>{t`改标准`}</Button>}>
          {r ? r.criteria.map((text, i) => {
            const proof = standards?.items?.[i], on = r.checked.includes(i), bad = r.failed.includes(i);
            return (
              <Row key={i} title={text} note={<><Proof item={proof} bare={!standards} /><Made of={proof?.made} onOpen={show} /></>}
                lead={it.mine ? <Checkbox label={text} checked={on} disabled={r.closed || r.locked} onChange={(to) => r.pass(i, to)} /> : <Mark tone={on ? "good" : "calm"} value={on ? 1 : undefined} dashed={!on} />}
                value={on ? t`你核对过` : bad ? <Text size="xs" tone="bad">{t`要修改`}</Text> : undefined}
                control={[it.mine && r.canReturn && !on && <Button aria-label={bad ? t`取消标记：${text}` : t`标为需修改：${text}`} aria-pressed={bad} disabled={r.blocked} onClick={() => r.select(i)}>{bad ? t`取消标记` : t`标为需修改`}</Button>]} />
            );
          }) : standards?.items?.map((x) => <Row key={x.number} title={x.text} note={<><Proof item={x} /><Made of={x.made} onOpen={show} /></>} lead={<Mark {...x.evidence ? { tone: "good" as const, value: 1 } : { tone: "warn" as const }} />} value={x.evidence ? t`有证据` : t`缺证据`} />)}
          {!(r ? r.criteria.length : standards?.items?.length) && <Row title={t`没有单列标准`} note={r ? t`未单列验收条件，请根据目标核对结果。可在「调整目标」中补充。` : standards ? t`执行器自述 ${standards.count}/${standards.total} 条有证据` : t`按你说的那句话核对就行。`} lead={<Mark tone="calm" dashed />} />}
        </Sec>
        {r && it.mine && (
          <Stack className="gap-3 pt-3">
            {r.canReturn && r.draft && r.failed.length > 0 && (
              <Stack className="gap-2">
                <Stack className="-mx-3"><AreaField name={t`补充说明`} rows={2} value={r.draft.note} disabled={r.locked} onChange={r.setNote} placeholder={t`说明哪里不符合要求（可选）`} /></Stack>
                <Flex wrap><Text size="xs" tone="soft" className="flex-1">{t`退回 ${r.failed.length} 项，保留已通过项`}</Text><Button icon={<Undo2 />} disabled={r.blocked} loading={r.sending} onClick={r.send}>{r.retry ? t`重试` : t`退回修改`}</Button></Flex>
              </Stack>
            )}
            {r.receipt && <Text size="xs" tone="soft" role="status" block>{r.receipt}</Text>}
            {r.error && <Text size="xs" tone="bad" role="alert" block>{r.error.message}</Text>}
            {mission?.mission.Status === "active" && <Flex wrap>{r.holds && <Text size="xs" tone="soft" className="min-w-40 flex-1">{r.holds}</Text>}<Button variant={r.failed.length ? "secondary" : "primary"} disabled={!r.ready} loading={r.completing && r.ready} onClick={r.complete}>{r.leaving ? t`留下这些文件，算做完` : t`验收并完成`}</Button></Flex>}
          </Stack>
        )}
      </Stack>
      {(made || checks.length > 0 || repair) && (
        <Stack as="section" aria-label={t`交付核验`}>
          <Sec name={t`独立检查`} note={[mission?.delivery?.steps ? t`完成清单 · ${mission.delivery.passed}/${mission.delivery.steps}` : "", t`和你的核对分开记`].filter(Boolean).join(" · ")} acts={repair && it.mine && <Button onClick={() => open("repair")}>{t`填写复验指令`}</Button>}>
            {repair && last && <Row title={t`上次检查没有通过`} note={instructionSummary(last)} lead={<Mark tone="bad" />} />}
            {made && <Row title={made.title} note={made.note || undefined} lead={<Mark {...made.good ? { tone: "good" as const, value: 1 } : { tone: "calm" as const, dashed: true }} />} />}
            {checks.map((c, i) => <Row key={i} title={c.step} note={c.detail} lead={<Mark {...c.missing ? { tone: "warn" as const } : c.passed ? { tone: "good" as const, value: 1 } : { tone: "bad" as const }} />} value={c.missing ? t`待核验` : c.passed ? t`已满足` : t`未满足`} />)}
            {!!mission?.delivery?.unchecked && <Row title={t`${mission.delivery.unchecked} 条验收条件未勾选`} lead={<Mark tone="calm" dashed />} />}
            {mission?.delivery?.leftover && <Row title={mission.delivery.leftover} lead={<Mark tone="warn" />} />}
            {tasks.length > 0 && <Row title={t`子任务`} note={mission?.delivery?.open_tasks ? t`${mission.delivery.open_tasks} 个子任务未完成` : t`都已结束`} value={`${ended} / ${tasks.length}`} />}
          </Sec>
        </Stack>
      )}
    </>
  );
}
const Proof = ({ item, bare }: { item?: MilestoneItem; bare?: boolean }) => bare || !item ? null : <Text size="xs" tone={item.evidence ? "soft" : "warn"} block className="[overflow-wrap:anywhere]">{item.evidence || item.reason || (item.lost ? t`登记过的成果已经换掉、作废或没上线，要重新交证据` : t`未提供证据`)}</Text>;

const tone = (status: string) => ["done"].includes(status) ? { tone: "good" as const, value: 1 } : ["failed"].includes(status) ? { tone: "bad" as const } : ["needs_review", "blocked", "waiting_approval"].includes(status) ? { tone: "warn" as const } : ["in_flight", "running"].includes(status) ? { tone: "live" as const } : { tone: "calm" as const, dashed: true };
const mailState = (m: Mail) => m.reply_message_id && m.status === "done" ? t`有结果` : stateName(m.status);
const SOME = 5;
export function Progress({ it, open, item }: Part) {
  const { mission, data, wait } = it, m = mission?.mission, ledger = m?.Ledger, op = item.ops[0]?.item;
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes, staleTime: 60_000 }).data, device = (id?: string) => id ? nodes?.find((n) => n.ID === id)?.Name || t`原设备` : undefined;
  const older = useInfiniteQuery({ queryKey: ["waits", m?.ID ?? item.thread], queryFn: ({ pageParam }) => endedWaits({ ...m ? { mission: m.ID } : { thread: item.thread! }, ...pageParam ? { before: pageParam } : {} }), enabled: !!data?.older_waits && !!(m || item.thread), initialPageParam: "", getNextPageParam: (page) => page.next || undefined });
  const waits = joinWaits(data?.conditions, older.data?.pages.flatMap((page) => page.waits)).filter((w) => m ? w.mission_id === m.ID : w.thread_id === item.thread), now = waits.filter((w) => w.state === "waiting" || w.state === "paused"), past = waits.filter((w) => !now.includes(w));
  const mails = [...mission?.mailbox ?? []].reverse(), [all, setAll] = useState(false), revision = mission?.revisions?.at(-1), goal = originalInstruction(revision?.Goal || ledger?.objective || "");
  const plain = wait && (wait.commit && goal.includes(wait.commit) || wait.state === "waiting" && goal === wait.action), closed = m && ["completed", "archived"].includes(m.Status);
  if (it.reading) return <Reading of={it.reading} />;
  const state: [string, ReactNode][] = [
    [t`当前任务`, ledger?.active_task || (item.state === "doing" && op ? op.step || (op.delay ? undefined : op.detail) : undefined)], [t`下一步`, ledger?.next_action],
    [t`受阻`, ledger?.blockers?.length ? <Text tone="bad">{ledger.blockers.join(t`；`)}</Text> : undefined], [t`出错`, ledger?.last_error ? <Text tone="bad" role="alert">{ledger.last_error}</Text> : undefined],
    [t`已完成`, ledger?.milestones_done?.join(t`、`)], [t`关键文件`, ledger?.key_files?.length ? <Stack>{ledger.key_files.map((f) => <Text key={f} mono className="break-all">{f}</Text>)}</Stack> : undefined],
    [t`没提交的文件`, op?.files?.length ? <Fold name={t`${op.files.length} 个文件`}><Stack data-uncommitted>{op.files.map((f) => <Text key={f} mono className="break-all">{f}</Text>)}</Stack></Fold> : undefined], [t`后面在等它的`, op?.holds?.join(t`、`)],
  ];
  const shown = state.filter(([, v]) => v);
  return (
    <>
      {mission && <Sec name={t`目标`} note={t`第 ${m!.CurrentRevisionNo} 版`} bare acts={<>{!closed && it.mine && <Button onClick={() => open("revise")}>{t`调整目标`}</Button>}{(mission.revisions?.length ?? 0) > 1 && <Button onClick={() => open("versions")}>{t`历史版本`}</Button>}</>}>
        <Text block className="leading-6 whitespace-pre-wrap [overflow-wrap:anywhere]" data-goal>{plain ? wait.title : goal || item.title}</Text>
      </Sec>}
      {(shown.length > 0 || mission && !closed && it.mine) && (
        <Sec name={t`现在`} bare>
          {shown.length > 0 && <Facts wide of={shown} />}
          {mission && !closed && it.mine && <Rows><Row title={m!.Status === "paused" ? t`恢复并接着做` : t`交代下一步`} note={it.busy ? t`正在推进，做完这一步再交代` : it.uncertain ? t`先核对上一步的结果` : t`写清要做什么，会送到做它的那条对话`} onOpen={() => open("run")} /></Rows>}
        </Sec>
      )}
      {!!mission?.tasks?.length && <Sec name={t`子任务`} note={t`${mission.tasks.length} 个`}>{mission.tasks.map((task) => {
        const s = mission.task_sessions?.[task.ID], message = s?.reply_id || s?.source_id, there = s?.session_id && s.thread_id && message && task.MissionID === m!.ID;
        return (
          <Row key={task.ID} title={task.Title} hooks={{ "data-subtask": task.ID }} lead={<Mark {...tone(task.Status)} />} value={stateName(task.Status)} note={(
            <Stack className="gap-0.5">
              {task.ReportSummary && <Text size="xs" tone="soft" className="whitespace-pre-wrap [overflow-wrap:anywhere]">{task.ReportSummary}</Text>}
              {s?.session_id && <Text size="xs" tone="faint" className="[overflow-wrap:anywhere]" data-task-session={task.ID}>{[device(s.node_id), s.harness && harnessDisplayName(s.harness), s.model, s.session_id].filter(Boolean).join(" · ")}</Text>}
            </Stack>
          )} control={[there && <Go variant="secondary" to={`/c/${encodeURIComponent(s.thread_id)}?reply=${encodeURIComponent(message)}`}>{s.reply_id ? t`查看原回复` : t`查看原问题`}</Go>]} />
        );
      })}</Sec>}
      {(waits.length > 0 || mission && !closed) && (
        <Sec name={t`等待条件`} note={now.length ? t`现在 ${now.length} 条` : t`现在没有在等的`} bare acts={mission && !closed && it.mine && item.state !== "todo" && !now.length && !it.busy && !it.uncertain && <Button onClick={() => open("wait")}>{t`等条件再开始`}</Button>}>
          {now.length > 0 && <Rows>{now.map((w) => <Row key={w.id} title={w.plain || w.target || w.title} lead={<Mark tone="calm" dashed />} note={<WaitContext wait={w} compact full />} />)}</Rows>}
          {past.length > 0 && <Fold name={t`早先等过的`} note={older.hasNextPage ? undefined : past.length}><Rows>{past.map((w) => <Row key={w.id} title={w.title} note={<WaitContext wait={w} compact full />} />)}</Rows>{older.hasNextPage && <Button variant="ghost" loading={older.isFetchingNextPage} onClick={() => void older.fetchNextPage()}>{t`再看更早的`}</Button>}</Fold>}
        </Sec>
      )}
      {mission?.pursuit && <Rounds key={mission.pursuit.id} data={mission} mine={it.mine} />}
      {mission && <Sec name={t`执行记录`} note={mails.length ? undefined : t`尚无执行记录。`}>{(all ? mails : mails.slice(0, SOME)).map((mail) => <MailRow key={mail.id} mail={mail} device={device(mail.node_id)} reads={it.mine} />)}</Sec>}
      {mails.length > SOME && !all && <Flex className="k-head -mt-6"><Button variant="ghost" onClick={() => setAll(true)}>{t`更早的 ${mails.length - SOME} 条`}</Button></Flex>}
      {!mission && !shown.length && !waits.length && <Empty title={t`过程都在对话里`} note={t`这件事没有单独立目标，做的每一步都写在原来的对话里。`} action={item.thread ? <Go variant="secondary" to={"/c/" + item.thread}>{t`打开对话`}</Go> : undefined} />}
    </>
  );
}
/** A long instruction is read where it is opened. */
const cut = (words: string) => words.length > 90 ? words.slice(0, 88).trimEnd() + "…" : words;
function MailRow({ mail: m, device, reads }: { mail: Mail; device?: string; reads: boolean }) {
  const [open, setOpen] = useState(false), wake = m.author_id === "condition" || isWakePrompt(m.instruction);
  return (
    <Row title={cut(instructionSummary(m))} hooks={{ "data-mail": m.id }} lead={<Mark {...tone(m.status)} />} value={<Text size="xs" tone="soft" title={new Date(m.enqueued_at).toLocaleString(locale)}>{clockTime(m.enqueued_at)}</Text>}
      control={[m.thread_id && <Go variant="secondary" to={`/c/${m.thread_id}${m.reply_message_id ? "?reply=" + encodeURIComponent(m.reply_message_id) : ""}`}>{m.reply_message_id ? t`定位回复` : t`回到对话`}</Go>]}
      note={(
        <Stack className="gap-1.5">
          <Text size="xs" tone="soft">{[mailState(m), wake && t`等到条件后自动接着做`, device].filter(Boolean).join(" · ")}</Text>
          {m.error && <Text size="xs" tone="bad" className="whitespace-pre-wrap [overflow-wrap:anywhere]">{m.error}</Text>}
          {!reads && m.reply_message_id && <Text size="xs" tone="soft" data-reply-source><Trans>本人可在此预览。旁观时请到原对话查看这条回复。</Trans></Text>}
          <Flex className="-ml-2"><Button size="xs" variant="ghost" aria-expanded={open} onClick={() => setOpen(!open)} className="relative z-10">{open ? t`收起详情` : t`执行详情`}</Button></Flex>
          {open && <Stack className="gap-2"><Text size="xs" tone="faint" className="break-all">{t`执行编号 ${m.id}`}</Text>{originalInstruction(m.instruction) !== cut(instructionSummary(m)) && <Text size="xs" tone="soft" className="whitespace-pre-wrap [overflow-wrap:anywhere]">{originalInstruction(m.instruction)}</Text>}</Stack>}
          {open && m.result && <Stack data-execution-result className="text-sm leading-6 text-foreground [overflow-wrap:anywhere]"><MissionReply item={m} text={m.result} /></Stack>}
        </Stack>
      )} />
  );
}

export function Talk({ it, open, item, split }: Part & { split?: () => void }) {
  const { mission, results, project, projectID, device, directory } = it, said = [...new Set([...results.map((r) => r.said), item.desk?.quote, it.wait?.origin?.text].filter((x): x is string => !!x))];
  const threads = new Map<string, { id: string; title: string; note?: string }>();
  for (const th of mission?.threads ?? []) threads.set(th.ID, { id: th.ID, title: it.wait?.thread_id === th.ID && it.wait.commit && th.Title.includes(it.wait.commit) ? it.wait.title : th.Title, note: `${stateName(th.Status)} · ${waitTime(th.UpdatedAt)}` });
  for (const r of results) for (const th of r.threads) if (!threads.has(th.id)) threads.set(th.id, th);
  if (item.thread && !threads.has(item.thread)) threads.set(item.thread, { id: item.thread, title: item.desk?.source || it.threadTitle || item.title });
  const beside = [...new Map(results.flatMap((r) => r.beside ?? []).map((x) => [x.id, x])).values()].filter((x) => !item.ids.includes(x.id)), history = item.desk?.history ?? [];
  const closed = mission && ["completed", "archived"].includes(mission.mission.Status), reply = item.desk?.reply ? "?reply=" + encodeURIComponent(item.desk.reply) : "";
  if (it.reading) return <Reading of={it.reading} />;
  return (
    <>
      {said.length > 0 && <Sec name={t`你说的`} bare>{said.map((x) => <Text key={x} block data-said className="leading-6 whitespace-pre-wrap [overflow-wrap:anywhere]">{x}</Text>)}</Sec>}
      <Sec name={t`对话`} note={t`过程都在对话里，事项只收结果`} acts={mission ? !closed && it.mine && <Button onClick={() => open("link")}>{t`关联对话`}</Button> : item.thread && it.mine && !item.desk?.remainder && <Button onClick={() => open("new")}>{t`转为事项`}</Button>}>
        {[...threads.values()].map((th) => <Row key={th.id} title={th.title || t`没有标题`} note={th.note} control={[<Go key="o" variant="secondary" to={"/c/" + th.id + (th.id === item.thread ? reply : "")}>{t`打开对话`}</Go>]} />)}
        {!threads.size && <Row title={t`还没有关联对话`} note={t`可关联本人已有讨论，也可在推进时新建。`} />}
      </Sec>
      {history.length > 0 && <Sec name={t`之前的说法`} note={t`${history.length} 次`} acts={split && <Button onClick={split}>{t`拆开`}</Button>}>{history.map((old) => <Row key={old.id} title={old.title} control={[<Go key="o" variant="secondary" to={"/c/" + item.thread + (old.reply ? "?reply=" + encodeURIComponent(old.reply) : "")}>{t`定位回复`}</Go>]} />)}</Sec>}
      {beside.length > 0 && <Sec name={t`同一条对话还做了`}>{beside.map((x) => <Row key={x.id} title={<Jump to={"/missions/" + x.id} className="no-underline">{x.title}</Jump>} control={[<Go key="o" variant="secondary" to={"/missions/" + x.id}>{t`打开`}</Go>]} />)}</Sec>}
      <Sec name={t`归属`} acts={mission && it.mine && <Button onClick={() => open("belong")}>{projectID ? t`换项目` : t`放进项目`}</Button>}>
        <Row title={project ?? t`独立事项`} note={project ? t`项目` : t`没有归进项目`} control={[projectID ? <Go key="o" variant="secondary" to={"/projects/" + projectID}>{t`打开`}</Go> : <Go key="o" variant="secondary" to="/projects">{t`管理项目`}</Go>]} />
        {device && <Row title={device.name} note={directory || t`设备`} control={[<Go key="o" variant="secondary" to={"/nodes/" + device.id}>{t`打开`}</Go>]} />}
      </Sec>
      {mission && <Text size="xs" tone="faint" block>{t`编号`} <Text mono tone="soft" data-work-code>{workCode(mission.mission.ID)}</Text></Text>}
    </>
  );
}
