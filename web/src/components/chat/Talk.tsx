import { t } from "@lingui/core/macro";
import { useTurnDelay } from "@/lib/workStatus";
import { WaitReceipt } from "@/components/WaitContext";
import { useQuery } from "@tanstack/react-query";
import { Fragment, useEffect, useImperativeHandle, useLayoutEffect, useMemo, useRef, useState, type ReactNode, type Ref } from "react";
import { Link, useLocation } from "wouter";
import { api, type MessageInfo, type NodeInfo, type OwnerChoice, type RouteRecord, type SessionInfo, type ToolRunSummary } from "@/api/client";
import { HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { Answer, Who, type Executor } from "@/components/chat/Answer";
import { Asks } from "@/components/chat/Asks";
import { plain } from "@/lib/plain";
import { BrokenOff } from "@/components/chat/BrokenOff";
import { extractDeltaBlock, harnessShortFromSender, sanitizeDisplayText } from "@/components/chat/chatUtils";
import { TurnOf, WrittenAt } from "@/components/chat/DeviceFile";
import { BeforeBranch } from "@/components/chat/Branch";
import { InlineFlow, branchOf, flowActive, flowCalm } from "@/components/chat/FlowDialog";
import { DeskTask, deskNotice } from "./DeskTask";
import { EditSaid } from "@/components/chat/EditSaid";
import { HandoverCard } from "@/components/chat/HandoverCard";
import { InReplyTo, RunPart } from "./RunPart";
import { compareTime } from "@/lib/compareTime";
import { cutWords, isRunningStatus, separateRuns, turnParts } from "@/components/chat/LiveExecutionTimeline";
import { Matter } from "@/components/chat/Matter";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { isModelRefused, ModelRefused } from "@/components/chat/ModelRefused";
import { hasProcess, Process } from "@/components/chat/Process";
import { scrollToMessage } from "@/components/chat/scrollToMessage";
import { useAtWork } from "@/components/chat/useAtWork";
import { everything, JUST_SAID, useDraftPlace, useLive, wordsFrom, type LiveTail } from "@/lib/liveTail";
import { useWorkOpen } from "@/components/chat/useWorkOpen";
import { Copy, SaidBubble, Tool } from "@/components/home/Bubble";
import { Compacted } from "@/components/home/Compacted";
import { Clock } from "@/components/home/Clock";
import { Failed, SignInThere, Small } from "@/components/home/Failed";
import { Button } from "@/components/kit/button";
import { Line } from "@/components/home/Line";
import { MoveMenu } from "@/components/home/MoveMenu";
import { Needs } from "@/components/home/Need";
import { NoNeed } from "@/components/home/NoNeed";
import { Ran } from "@/components/home/Ran";
import { Reply, Trig } from "@/components/home/Reply";
import { From, hourOf, Kept, Moved } from "@/components/home/SaidRow";
import { Day, Stream } from "@/components/home/Stream";
import { usePlace } from "@/components/home/usePlace";
import { useTimeline } from "@/components/home/useTimeline";
import { Ways } from "@/components/home/Ways";
import { stepNow } from "@/components/home/Steps";
import { Words } from "@/components/home/Words";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { MeetPanel } from "@/components/Meet";
import { useAvailability } from "@/components/models/availability";
import { resolveCatalog, workingHarnesses } from "@/components/models/modelUtils";
import type { Quoted } from "@/lib/choice";
import { WhyHere } from "@/components/home/SaidRow";
import { routedBy } from "@/lib/routes";

export interface TalkHandle {
  /** 他刚说了一句，不管正翻到哪儿，都回到最下面。 */
  toEnd: () => void;
  /** To one line of it. */
  to: (message: string) => void;
}

type ThreadDetail = Awaited<ReturnType<typeof api.threadDetail>>;

interface Props {
  detail: ThreadDetail;
  readAt: number;
  /** 从搜索或首页点过来，要找的那一句，和它里面搜的字。 */
  reply: string;
  flowLabel?: string;
  /** 不是找到的，是往前翻到的。 */
  older?: boolean;
  words: string[];
  live: { stream: LiveTail };
  runs: ToolRunSummary[];
  stopNote?: string;
  canStop: boolean;
  notices?: ReactNode;
  handle: Ref<TalkHandle>;
  onStop: () => void;
  /** 停下重来，不能停的时候没有。 */
  onAgain?: () => void;
  onGoOn?: () => void;
  onReview?: () => void;
  onNew: () => void;
  /** 一句话放回输入框。 */
  onFill: (words: Pick<MessageInfo, "Content" | "Attachments">) => void;
  /** 说过的一句改了重发，它和后面的都换掉。现在改不了的时候没有。 */
  onAnew?: (old: MessageInfo, text: string, number: string) => Promise<void>;
  /** 停下的那一轮问的几句，都放回输入框。 */
  onPutBack: (stopped: MessageInfo) => void;
  onTake: (harness?: string) => void;
  onQuote: (it: Quoted) => void;
  /** 从这条回答分出新对话，不能分的地方没有。 */
  onBranch?: (answer: string) => void;
  onOpenDiff: (path?: string) => void;
  /** 分工那几行里要看流程图的那一件。 */
  onGraph?: (flow: string) => void;
  onError: (e: Error) => void;
  /** 刚说的、这里还没读到的几句。有一轮正在做，就排在它下一步的上面，和读到以后一样。 */
  saying?: ReactNode;
  /** 排在最后的：没送到的话、在终端里的那张卡。 */
  children: ReactNode;
}

/** Before 2026-12-23 only the words told, and they were always Chinese. */
const tellsOfBreak = (m: MessageInfo) => m.SenderType === "system" &&
  (m.SenderID === "hub-interrupted" || (m.SenderID === "hub" && /会话因.*中断|outcome_unknown|槽位已释放/.test(m.Content)));

/** 点开的一条对话，从早到晚。说过的话、回答、步骤和卡片，和首页是同一套。 */
export function Talk({ detail, readAt, reply, flowLabel, older: turned, words, live, runs, stopNote, canStop, notices, handle, onStop, onAgain, onGoOn, onReview, onNew, onFill, onAnew, onPutBack, onTake, onQuote, onBranch, onOpenDiff, onGraph, onError, saying, children }: Props) {
  const [, navigate] = useLocation();
  const nodes = useQuery({ queryKey: ["nodes"], queryFn: api.nodes }).data ?? [];
  const available = useAvailability(nodes);
  const { thread, session: sess, older_messages: older, newer_messages: past } = detail;
  const id = thread.ID;
  const { msgs, waiting } = useMemo(() => {
    const msgs = [...(detail.messages ?? [])];
    const first = msgs[0]?.CreatedAt, last = msgs.at(-1)?.CreatedAt;
    const waiting = new Map<string, NonNullable<ThreadDetail["followups"]>[number]>();
    for (const w of detail.followups ?? []) {
      const ID = w.message_id || w.id;
      if (msgs.some((m) => m.ID === ID) || (older && compareTime(w.at, first) < 0) || (past && compareTime(w.at, last) > 0)) continue;
      waiting.set(ID, w);
      msgs.push({ ID, ThreadID: id, SessionID: "", SenderType: "pending", SenderID: "", Direction: "inbound", Content: w.text, Truncated: false,
        TranscriptRef: "", TokenEstimate: 0, Attachments: w.attachments, CreatedAt: w.at });
    }
    return { msgs: msgs.sort((a, b) => compareTime(a.CreatedAt, b.CreatedAt)), waiting };
  }, [id, detail.messages, detail.followups, older, past]);
  // Keep the join next to the actual rich answer. Until it exists (or
  // when reading a page with just the question), attach to its source.
  const [openFlows, setOpenFlows] = useState<Record<string, boolean>>({});
  const { placements, joined } = useMemo(() => {
    const joined = new Set<string>();
    const byLine = new Map<string, NonNullable<ThreadDetail["flows"]>>();
    const flows = detail.flows?.filter(f => f.kind === "parallel" && f.root === id && f.source_id);
    if (flows?.length) {
      const present = new Map(msgs.map(m => [m.ID, m]));
      for (const flow of flows) {
        const source = present.get(flow.source_id!);
        const answer = flow.reply_id && present.get(flow.reply_id);
        if (source?.Recalled) continue;
        const line = answer && answer.SenderType === "assistant" && !answer.Recalled ? answer :
          source?.SenderType === "user" ? source : undefined;
        if (line) byLine.set(line.ID, [...(byLine.get(line.ID) ?? []), flow]);
        if (line && line === answer && !flowActive(flow)) joined.add(`parallel:${flow.id}:-1`);
      }
    }
    return { placements: byLine, joined };
  }, [detail.flows, id, msgs]);
  const lastQuestion = placements.size ? msgs.filter(m => m.SenderType === "user" && m.SenderID !== "handoff").at(-1)?.ID : undefined;
  const found = turned ? "" : reply;
  const place = usePlace(() => {}, useRef({ follow: !reply, places: [] }).current);
  const { pane, toEnd, toLine, look } = place;
  useImperativeHandle(handle, () => ({ toEnd, to: (id) => toLine(id, 16, true) }));

  const where = detail.where, held = where && where.state !== "running" ? where.text : "";
  const running = sess?.Status === "running" || thread.Status === "running";
  const atWork = running || !!held || sess?.Status === "waiting_approval";
  const cutsIn = !!saying && atWork && !past;
  const markers = useMemo(() => [...msgs.map((m) => ({ id: m.ID, at: m.CreatedAt })), ...(cutsIn ? [JUST_SAID] : [])], [msgs, cutsIn]);
  const draft = useDraftPlace(live.stream, detail.cuts, markers), writing = useLive(live.stream, (now) => !!now.liveDraft);
  const { byMessage, loose, cut, bodies } = useMemo(() => {
    const cut = cutWords(detail.cuts, markers.map((m) => m.id));
    const bodies = new Map<string, string>();
    cut.remaining(draft.id, draft.before);
    const original = new Map<string, ToolRunSummary[]>(), byMessage = new Map<string, ToolRunSummary[]>();
    const loose = separateRuns(runs.filter((r) => !r.message_id).map(cut.step), markers);
    for (const run of runs) {
      if (!run.message_id) continue;
      const steps = original.get(run.message_id) ?? [];
      steps.push(run);
      original.set(run.message_id, steps);
    }
    for (const [reply, steps] of original) {
      const index = markers.findIndex((m) => m.id === reply);
      const split = separateRuns(steps.map(cut.step), markers.slice(0, Math.max(0, index)));
      byMessage.set(reply, split.tail);
      for (const [before, part] of split.before) loose.before.set(before, [...(loose.before.get(before) ?? []), ...part]);
    }
    for (const m of msgs) if (m.SenderType === "assistant") {
      bodies.set(m.ID, cut.remaining(m.ID, turnParts(original.get(m.ID) ?? [], m.Content, false).final));
    }
    return { byMessage, loose, cut, bodies };
  }, [runs, msgs, markers, detail.cuts, draft.id, draft.before]);
  const notice = useMemo(() => msgs.map(deskNotice).find(Boolean), [msgs]);
  const assignment = detail.desk_task?.message === notice?.id ? detail.desk_task : undefined;
  const taskTitle = assignment?.title || thread.Title || notice?.task.slice(0, 40) || "";
  const reference = (m: MessageInfo) => m.ID === notice?.id ? taskTitle : m.Content;
  const current = msgs.find((m) => m.ID === detail.current_input);
  // 不全是他问的：等到了条件、派出的事做完了，Alex 也会自己开始一轮。
  const begins = useMemo(() => new Set([detail.current_input, ...Object.values(detail.reply_inputs ?? {}), ...runs.map((run) => run.turn)]), [detail.current_input, detail.reply_inputs, runs]);
  // 换了设备接着做，原话会再交代一遍。那不是他又问了一句。
  const laterQuestion = (m: MessageInfo) => m.SenderType === "user" && m.SenderID !== "handoff" || m.ID === notice?.id || (m.SenderType === "pending" && waiting.get(m.ID)?.status !== "apart");
  const latest = msgs.filter(laterQuestion).at(-1);
  const crossesAnswer = (input: MessageInfo, end: number) => msgs.slice(msgs.indexOf(input) + 1, end).some(
    (m) => laterQuestion(m) || m.SenderType === "assistant" && detail.reply_inputs?.[m.ID] && detail.reply_inputs[m.ID] !== input.ID,
  );
  const source = current && (cutsIn || current !== latest || crossesAnswer(current, msgs.length)) ? reference(current) : undefined;
  const asked = (detail.approvals ?? []).filter((a) => a.Status === "pending");
  const delay = useTurnDelay(id, atWork && !past);
  // 要停还没停下。转到终端的、交接里的，自己那张卡上写着。
  const stuck = !!stopNote && sess?.Status !== "detached_external" && !detail.handover;
  // What the owner says, and what it says to that, can come in between while a step still runs.
  const going = (steps: ToolRunSummary[]) => atWork && steps.some((r) => isRunningStatus(r.status));
  const orphan = sess?.Status === "outcome_unknown" || thread.Status === "outcome_unknown";
  const lastBreak = orphan ? msgs.filter(tellsOfBreak).at(-1) : undefined;
  const nodeName = (node: string) => nodes.find((n) => n.ID === node)?.Name ?? node;

  // 找到的那一句放到眼前。
  const there = !!reply && msgs.some((m) => m.ID === reply);
  useLayoutEffect(() => {
    if (!there) return;
    const land = () => {
      scrollToMessage(pane.current!, toLine(reply, "middle")!, words);
      look();
    };
    land();
    // 长的话、长的代码画出来以后才收起，位置跟着变，头几帧再对一次。
    let frames = 3, next = requestAnimationFrame(function again() {
      land();
      if (--frames) next = requestAnimationFrame(again);
    });
    return () => cancelAnimationFrame(next);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [there, reply, words]);

  const [yesInSight, setYesInSight] = useState(true);
  const firstAsked = past ? undefined : asked[0]?.ID;
  useEffect(() => {
    const yes = pane.current?.querySelector("[data-approval-card] [data-approve]");
    if (!firstAsked || !yes) return setYesInSight(true);
    const seen = new IntersectionObserver((all) => setYesInSight(all.at(-1)!.isIntersecting), { root: pane.current, threshold: 0.9 });
    seen.observe(yes);
    return () => seen.disconnect();
  }, [firstAsked, pane]);
  const need = asked.length > 0 && (past || !yesInSight) ? t`有 ${asked.length} 件等你批准` : "";

  /** 从哪儿说的、引用了哪句，只有时间线上记着，早的就不写。 */
  const lines = useTimeline().rows;
  const lineOf = useMemo(() => new Map(lines.filter((r) => r.kind === "said" && r.thread.id === id).map((r) => [r.id, r])), [lines, id]);
  const quotedFrom = (it: { id: string; thread: { id: string } }) => (toLine(it.id, "middle", true) ? undefined : navigate(`/c/${it.thread.id}?reply=${encodeURIComponent(it.id)}`));

  // 问过的排在那一轮后面，也就是问了以后他说的第一句前面。还等他选的一直在最下面。
  const choices = detail.choices ?? [], toPick = past ? undefined : choices.find((c) => c.state === "open");
  const settled = useMemo(() => {
    const before = new Map<string, OwnerChoice[]>(), end: OwnerChoice[] = [];
    for (const c of detail.choices ?? []) {
      if (c.state === "open" || (msgs[0] && Date.parse(c.at) < Date.parse(msgs[0].CreatedAt))) continue;
      const next = msgs.find((m) => m.SenderType === "user" && Date.parse(m.CreatedAt) > Date.parse(c.at));
      if (next) before.set(next.ID, [...(before.get(next.ID) ?? []), c]);
      else if (!past) end.push(c);
    }
    return { before, end };
  }, [detail.choices, msgs, past]);

  /** 一问一道刻度。预览写的是那一问最后的结论，不是中途的说明。 */
  const asks = useMemo(() => msgs.flatMap((m, i) => {
    if (m.SenderType !== "user" || m.Recalled) return [];
    const next = msgs.findIndex((it, j) => j > i && it.SenderType === "user");
    const said = plain(extractDeltaBlock(m.Content).clean) || (m.Attachments ?? []).map((f) => f.name).join("，");
    return [{ id: m.ID, text: said.slice(0, 200), answer: () => {
      const last = msgs.filter((it) => detail.reply_inputs?.[it.ID] === m.ID && it.Content).at(-1) ??
        msgs.slice(i + 1, next < 0 ? undefined : next).filter((it) => it.SenderType === "assistant" && !detail.reply_inputs?.[it.ID] && it.Content).at(-1);
      return last ? plain(turnParts(byMessage.get(last.ID) ?? [], last.Content, false).final || last.Content).slice(0, 300) : "";
    } }];
  }), [msgs, byMessage, detail.reply_inputs]);

  // 看着它做的那几轮。写完换成回答时先是摊开的样子，再收起来。
  const watched = useRef(new Set<string>()).current;
  const named = (harness: string, sender = ""): Executor => ({ harness, label: HARNESS_DISPLAY[harness]?.label || sender });
  /** 一轮的最后一段。后面可能还跟着回执、通知，不算回答；正在做的那一轮还没有。 */
  const endsTurn = (i: number) => {
    const later = msgs.slice(i + 1).find((m) => m.SenderType !== "system");
    return later ? later.SenderType === "user" : past || !atWork;
  };
  let who = "", turn = "";
  const [editing, setEditing] = useState("");
  const row = (m: MessageInfo, i: number) => {
    const at = hourOf(m.CreatedAt), hit = m.ID === found;
    if (m.Recalled) return <Line icon="undo"><span>{t`该飞书消息已撤回 · 正文已隐藏`}</span></Line>;

    const w = waiting.get(m.ID);
    if (w?.status === "apart") return <Moved words={w} />;
    if (w) return (
      <SaidBubble text={w.text} files={w.attachments} at={at} pending={w.status === "unsent" ? "rejected" : "queued_offline"}>
        <Kept id={w.id} at={w.status} note={w.note} why={w.decision} now={w.now} stopNext={w.stop_next} apart={w.apart} auto={w.auto} onApart={(to) => navigate(`/c/${to}`)}
          onDropped={() => onFill({ Content: w.text, Attachments: w.attachments })} />
        <div className="hm-go"><time dateTime={w.at}>{at}</time></div>
      </SaidBubble>
    );
    if (m.SenderType === "user") {
      turn = m.ID;
      const { clean } = extractDeltaBlock(m.Content), line = lineOf.get(m.ID), quote = line?.quote, route = detail.routes?.[m.ID];
      const from = line?.from ?? (m.SenderID === "feishu" ? { entry: "feishu" as const } : undefined);
      // 目标和定时任务自己说的不是本人的话，只存了一半的改了会丢字。
      const edits = onAnew && !m.Truncated && !route?.moved_to && ["web", "feishu", "cli"].includes(m.SenderID);
      if (edits && editing === m.ID)
        return <EditSaid said={m} busy={canStop} onSend={(text, number) => onAnew(m, text, number)} onClose={() => setEditing("")} />;
      return (
        <SaidBubble text={m.Content} files={m.Attachments} at={at} found={hit}
          quote={quote && { who: quote.kind === "said" ? t`你说的` : quote.thread.title, text: quote.text }} onQuote={quote && (() => quotedFrom(quote))}
          tools={clean && (
            <>
              <Tool icon="reply" label={t`引用这句`} onClick={() => onQuote({ id: m.ID, who: t`你说的`, text: clean.slice(0, 80), thread: { id, title: thread.Title } })} />
              {edits && <Tool icon="edit" label={t`改了重发`} onClick={() => setEditing(m.ID)} />}
              <Copy text={clean} label={t`复制这句话`} />
            </>
          )}>
          <div className="hm-go">
            {from && <From from={from} />}
            <time dateTime={m.CreatedAt}>{at}</time>
            {route && <Went route={route} thread={id} onMoved={(to) => navigate(`/c/${to}`)} />}
          </div>
        </SaidBubble>
      );
    }

    if (m.SenderType === "system") {
      // Once the answer and diagram are visible, the dispatch notice would
      // still say “merging”. Keep it when directly addressed or recalled.
      if (m.SenderID === "hub-control" && m.ExternalMsgID && joined.has(m.ExternalMsgID) && m.ID !== reply) return null;
      if (notice?.id === m.ID)
        return <DeskTask notice={notice} title={taskTitle} source={assignment?.source} reply={assignment?.reply} words={hit ? words : []} />;
      if (m === lastBreak) return brokenOff(m);
      if (m.SenderID === "hub-compacted") return <Compacted id={m.ID} title={thread.Title} at={m.CreatedAt} text={m.Content} details={m.HasCompaction} />;
      if (tellsOfBreak(m)) return <Line icon="stop" data-historical-interrupt=""><span>{t`上一轮没做完就断了`}</span></Line>;
      const news = m.SenderID === "hub-news";
      if (news || m.SenderID === "hub-receipt")
        // What Alex did because the owner asked for it in this turn, and what it came to say by itself.
        return (
          <Reply at={at} copy={m.Content} over={<div className="companion-msg-overline hm-over"><Trig news={news} id={m.ID} />{news && <time dateTime={m.CreatedAt} className="hm-sub">{at}</time>}</div>}>
            <WrittenAt value={m.CreatedAt}><TurnOf value={news ? m.SessionID ?? "" : ""}>
              <div className="md hm-c"><MarkdownMessage evidence={!news} content={m.Content} tableSource={m.Truncated || m.Unfinished ? "incomplete" : undefined} /></div>
              {!news && <WaitReceipt id={m.ID} thread={thread.ID} />}
            </TurnOf></WrittenAt>
          </Reply>
        );
      if (isModelRefused(m.Content)) {
        const mine = sess?.ID === m.SessionID, next = msgs[i + 1];
        return (
          <ModelRefused taken={!!next && next.SenderType !== "user" && next.SessionID !== m.SessionID} harness={harnessShortFromSender(m.SenderID, sess?.Harness)} model={mine ? (sess?.Model ?? "") : undefined} content={m.Content}
            others={workingHarnesses(available.nodes).filter((h) => h !== sess?.Harness)}
            onTake={mine && m === msgs.at(-1) ? (harness) => {
              onTake(harness);
              onPutBack(m);
            } : undefined} />
        );
      }
      const stop = detail.stops?.[m.ID];
      if (stop?.wait) return <Failed data-stopped="" title={stop.why} raw={stop.detail} muted acts={<NoNeed thread={id} turn={stop.wait} />} />;
      const stood = msgs.slice(0, msgs.indexOf(m) + 1).filter((x) => x.SenderType !== "user" && x.SenderType !== "pending");
      const other = [...stood].reverse().findIndex((x) => detail.stops?.[x.ID]?.why !== stop?.why), times = other < 0 ? stood.length : other;
      if (stop)
        return (
          <Failed data-stopped="" title={t`没做完：${stop.why}`} next={stop.next && `${times > 1 ? t`连着 ${times} 次停在这里。` : ""}${stop.next}。`} raw={stop.open ? undefined : stop.detail} muted={!stop.next}
            acts={stop.next && <>
              {stop.sign_in && <SignInThere thread={id} />}
              {stop.fresh_session && <Button variant="primary" disabled={!onGoOn} onClick={onGoOn}>{t`换新会话接着做`}</Button>}
              <Button onClick={() => onPutBack(m)}>{t`放回输入框`}</Button>
            </>}>
            {stop.open && <Small>{stop.detail}</Small>}
          </Failed>
        );
      // What came of a change links to its goal. Other notices may quote raw output.
      return <Line long icon="spec" data-system-notice=""><div>{m.SenderID === "hub-result" ? <MarkdownMessage evidence content={m.Content} tableSource={m.Truncated || m.Unfinished ? "incomplete" : undefined} /> : sanitizeDisplayText(m.Content)}</div></Line>;
    }

    const harness = harnessShortFromSender(m.SenderID, sess?.Harness), changed = harness !== who;
    who = harness;
    // 过程摊没摊开按他那句记着。中途又回了几段的，只有第一段接着用。
    const upon = detail.reply_inputs?.[m.ID] ?? turn;
    const question = msgs.find((q) => q.ID === upon);
    const interrupted = question && crossesAnswer(question, i);
    turn = "";
    const steps = byMessage.get(m.ID) ?? [], next = msgs[i + 1];
    return (
      <WrittenAt value={m.CreatedAt}>
        {interrupted && (steps.length > 0 || bodies.get(m.ID) !== "") && <InReplyTo text={reference(question)} />}
        <Answer id={m.ID} turn={upon || undefined} at={at} ended={m.CreatedAt} reading={place.reading}
        fresh={watched.has(upon || "doing " + id) && !next} going={atWork && !next && !past && (going(steps) || watched.has(upon))} text={bodies.get(m.ID) ?? m.Content} steps={steps} active={going(steps)} files={m.Attachments} half={m.Unfinished} truncated={m.Truncated} last={!next || next.SenderType === "user"} session={m.SessionID}
        executor={changed ? named(harness, m.SenderID || m.SenderType) : undefined}
        onQuote={m.Content ? () => onQuote({ id: m.ID, who: thread.Title, text: m.Content.replace(/\s+/g, " ").slice(0, 80), thread: { id, title: thread.Title } }) : undefined}
        onBranch={onBranch && m.SessionID && !m.Unfinished && endsTurn(i) ? () => onBranch(m.ID) : undefined}
        onOpenDiff={onOpenDiff} /></WrittenAt>
    );
  };
  const brokenOff = (told?: MessageInfo) => (
    <BrokenOff told={told} wrote={!!msgs.filter((m) => m.SenderType !== "system").at(-1)?.Unfinished} onGoOn={onGoOn} onNew={onNew} />
  );

  // When a direct status reply already contains the current checklist, the card
  // stays folded. It opens as soon as a result changes.
  const coverage = detail.coverage, final = msgs.at(-1);
  const repeated = !!coverage && final?.SenderType === "assistant" && final.Content.endsWith(coverage.slice(coverage.indexOf("\n\n")));

  return (
    <Stream place={place} notices={notices} data-talk={id} rail={<Asks asks={asks} pane={pane} onGo={(to) => toLine(to, 16, true)} />}
      jump={need ? { on: true, name: need, caption: need, lit: true, mark: "approval", go: () => {
        if (past) navigate(`/c/${id}`);
        else {
          const yes = pane.current?.querySelector<HTMLElement>(".hm-asks [data-approval-card] [data-approve]");
          if (yes) place.reveal(yes);
        }
      } } : undefined}>
      {!older && detail.branch && <BeforeBranch of={detail.branch} />}
      {detail.came_from && !detail.branch && !branchOf(detail.flows, id) && (
        <div className="companion-vrow"><Line icon="branch"><Link href={"/c/" + detail.came_from.id} data-came-from className="companion-msg-system-link">{t`从「${detail.came_from.title}」开出来的`}</Link></Line></div>
      )}
      {older && msgs[0] && (
        <div className="companion-stream-pager" data-state="end">
          <div className="companion-stream-pager-rail"><button type="button" data-older className="companion-stream-pager-pill" onClick={() => navigate(`/c/${id}?reply=${encodeURIComponent(msgs[0]!.ID)}`, { state: { older: true } })}>{t`再往前看`}</button></div>
        </div>
      )}
      {msgs.map((m, i) => {
        // Whoever took a turn over was asked the same once more.
        if (m.SenderID === "handoff") return null;
        const before = loose.before.get(m.ID) ?? [];
        const part = detail.cuts?.[m.ID]?.part;
        const step = before[0] ?? runs.find((s) => s.id === part);
        const owner = step?.turn || detail.reply_inputs?.[step?.message_id || part || ""] || detail.current_input || turn;
        const earlier = msgs.slice(0, i).filter((q) => laterQuestion(q) || begins.has(q.ID)).at(-1);
        const quoted = owner !== earlier?.ID && msgs.find((q) => q.ID === owner);
        // 最新一问的分工，还在做的、没做完的摊开着；全做完了就收成一行，结论在它上面。
        const diagrams = placements.get(m.ID)?.map(flow =>
          <InlineFlow key={flow.id} flow={flow}
            open={openFlows[flow.id] ?? (flow.source_id === found || flow.reply_id === found || ((flow.source_id === lastQuestion || (!lastQuestion && m === final)) && !flowCalm(flow)))}
            onOpen={next => setOpenFlows(old => ({ ...old, [flow.id]: next }))} onGraph={onGraph && (() => onGraph(flow.id))} />);
        return (
          <Fragment key={m.ID}>
            {settled.before.get(m.ID)?.map((c) => <div key={c.id} data-line={c.id} className="companion-vrow"><Ways of={c} /></div>)}
            <Day at={m.CreatedAt} before={msgs[i - 1]?.CreatedAt ?? (older ? undefined : detail.branch?.messages.at(-1)?.CreatedAt)} />
            <RunPart turn={owner} boundary={m.ID} steps={before} session={before[0]?.session_id ?? sess?.ID ?? ""} text={cut.before.get(m.ID)} live={draft.above === m.ID ? live.stream : undefined} from={draft.noted}
              source={quoted ? reference(quoted) : undefined} onOpenDiff={onOpenDiff} />
            <div id={"reply-" + m.ID} data-line={m.ID} data-part={(m.SenderType === "assistant" && (detail.reply_inputs?.[m.ID] || turn)) || undefined} className={"companion-vrow" + (m.ID === found ? " is-highlighted" : "")} data-alex-news={m.SenderID === "hub-news" ? "" : undefined} data-owner-receipt={m.SenderID === "hub-receipt" ? "" : undefined}>
              {m.ID === found && <span className="hm-found" data-flow-label={flowLabel ? "" : undefined}>{flowLabel ?? t`找到的这条`}</span>}
              {row(m, i)}
            </div>
            {diagrams}
          </Fragment>
        );
      })}

      {settled.end.map((c) => <div key={c.id} data-line={c.id} className="companion-vrow"><Ways of={c} /></div>)}
      {orphan && !past && !lastBreak && <div className="companion-vrow">{brokenOff()}</div>}
      {past && (
        <div className="companion-stream-pager" data-state="end">
          <div className="companion-stream-pager-rail"><button type="button" className="companion-stream-pager-pill" onClick={() => navigate("/c/" + id)}>{t`后面还有更新的消息，返回最新对话`}</button></div>
        </div>
      )}
      {cutsIn && <RunPart key="just-said" turn={detail.current_input || turn} boundary={JUST_SAID.id} steps={loose.before.get(JUST_SAID.id) ?? []} session={sess?.ID ?? ""} text={cut.before.get(JUST_SAID.id)}
        live={draft.above === JUST_SAID.id ? live.stream : undefined} from={draft.noted} source={current && crossesAnswer(current, msgs.length) ? reference(current) : undefined} onOpenDiff={onOpenDiff} />}
      {cutsIn && saying}
      {!past && (atWork || writing || loose.tail.length > 0 || stuck) && (
        <div data-line="doing" data-run-part="tail" data-turn={detail.current_input || turn} data-part={detail.current_input || turn || undefined} data-writing="" data-live-activity className="companion-vrow hm-run">
          {source && <InReplyTo text={source} />}
          <Doing turn={detail.current_input || turn || "doing " + id} watched={watched} session={sess?.ID ?? ""} source={sess?.Harness ? <div className="ax-trace-source"><Who {...named(sess.Harness)} /><RunsWith session={sess} nodes={nodes} /></div> : undefined} since={current?.CreatedAt ?? thread.UpdatedAt}
            steps={loose.tail} live={live.stream} from={draft.from} atWork={atWork} held={delay || held} asking={asked.length > 0} stopNote={stopNote} onStop={canStop ? onStop : undefined} onAgain={onAgain} onOpenDiff={onOpenDiff} />
        </div>
      )}
      {!past && detail.handover && (
        <div data-line="handover" className="companion-vrow"><HandoverCard key={"handover-" + id} id={id} list={detail.handover} repeated={repeated} stopping={!!stopNote} onStop={onStop} onError={onError} /></div>
      )}
      {!past && <MeetPanel thread={id} onDraft={() => toLine("meet", 12)} />}
      {!past && <Matter key={id} id={thread.MissionID} thread={id} onReview={onReview} />}
      {toPick && <div data-line="choice" className="companion-vrow"><Ways key={toPick.id} of={toPick} /></div>}
      {!past && <div data-line="asks" className="companion-vrow hm-asks"><Needs key={"approvals " + id} approvals={asked} readAt={readAt} nodeName={nodeName} raw /></div>}
      {!cutsIn && saying}
      {children}
    </Stream>
  );
}

/** 首页或飞书说的话由 Alex 放进了这条对话。分类器放的、他点过的一直写着，按规则放的不说；都能从这里挪走。 */
function Went({ route, thread, onMoved }: { route: RouteRecord; thread: string; onMoved: (to: string) => void }) {
  if (route.moved_to) return <Link href={`/c/${route.moved_to}`} className="hm-to">{t`已改到另一条对话`}</Link>;
  // 反问时你点过的，就是你定的。
  const by = route.picked ? "owner" : route.by, guessed = by !== "rule" && by !== "owner";
  return (
    <>
      {guessed ? <span className="hm-dot" title={routedBy(by)}>{t`Alex 放在这里`}</span> : route.picked && <span className="hm-dot">{routedBy(by)}</span>}
      <WhyHere route={route} />
      <MoveMenu route={route} threadId={thread} name={t`改到别的对话`} onMoved={onMoved} />
    </>
  );
}

/** 正在做的这一轮用什么模型、在哪台设备上。没有指定模型的，写那台设备报来的默认模型。 */
export function RunsWith({ session, nodes }: { session: SessionInfo; nodes: NodeInfo[] }) {
  const { Harness: harness, Model, Effort, NodeID } = session;
  const usual = Model || !NodeID ? undefined : resolveCatalog(nodes, NodeID, harness);
  const model = Model || usual?.default_model || t`默认模型`, node = nodes.find((n) => n.ID === NodeID)?.Name ?? NodeID;
  return <Ran inline ran={{ harness, model, effort: Effort || usual?.default_effort, node }} title={Model ? undefined : t`没有指定模型，用这台设备的默认模型`} />;
}

/** 正在跑的这一轮：做过的一行行摊开着，后面是正写的字，最下面是现在在做什么、多久了，能停下。 */
export function Doing({ turn, watched, session, source, since, steps, live, from, hush, atWork, held, asking, stopNote, onStop, onAgain, onOpenDiff }: {
  turn: string;
  watched: Set<string>;
  session: string;
  /** 谁、用什么模型、在哪台设备上做。每一轮都写，还没有步骤时写在最下面那一行。 */
  source?: ReactNode;
  since: string;
  steps: ToolRunSummary[];
  live: LiveTail;
  /** 正在写的那段话从第几个字起写在这里，前面的在他插的那句话上面。 */
  from?: number;
  /** 正写的字不露出来：核对下来没有新进展，写完也不留在这里。 */
  hush?: boolean;
  atWork: boolean;
  /** 没有在动，在等什么。 */
  held: string;
  asking: boolean;
  stopNote?: string;
  onStop?: () => void;
  onAgain?: () => void;
  onOpenDiff: (path?: string) => void;
}) {
  const { liveDraft: written, activity } = useLive(live, everything), liveDraft = wordsFrom(from, written);
  useEffect(() => void watched.add(turn), [watched, turn]);
  const { open, pick } = useWorkOpen(turn, { going: true });
  const { doing, took, still } = useAtWork({ since, steps, answer: liveDraft, activity });
  const worked = hasProcess(steps), { final } = turnParts(steps, liveDraft, atWork), writing = !hush && !!final.trim();
  // 正在跑的命令就在上面那一行，这里不再写一遍。
  const above = worked && open && activity.kind !== "background" && !!stepNow(steps);
  const told = stopNote || (asking ? t`等你批准` : held);
  return (
    <TurnOf value={session}>
      {(worked || writing) && (
        <Reply alone={!writing} activity={worked && (
          <Process steps={steps} active={atWork} atWork={atWork} unsure={!!held && !asking} writing={writing} open={open} session={session} onOpen={pick} onOpenDiff={onOpenDiff} source={source} />
        )}>
          <Words whole={{ text: final, session_id: session }} live={atWork} />
        </Reply>
      )}
      {atWork && (
        <div className="hm-runhead ax-now">
          <span className="act-ico">{asking ? <Icon name="shield" className="" /> : held ? <Icon name="hourglass" className="" /> : <Spin />}</span>
          <span className="ax-now-what" role={told ? "status" : undefined} data-live-activity-header={told ? undefined : ""} data-now>{told || (above ? "" : doing)}</span>
          {!held && took && <Clock since={since} className="hm-clock num" />}
          {!worked && source}
          <span className="ax-now-acts">
            {still && onAgain && <Button variant="ghost" size="xs" onClick={onAgain}>{t`停下重试`}</Button>}
            {onStop && <Button variant="ghost" size="xs" className="hm-stop" disabled={!!stopNote} onClick={onStop}><Icon name="stop" className="xs" /><span>{t`停下`}</span></Button>}
          </span>
        </div>
      )}
    </TurnOf>
  );
}
