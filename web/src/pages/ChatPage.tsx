import { t } from "@lingui/core/macro";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { lazy, Suspense, useCallback, useEffect, useImperativeHandle, useMemo, useRef, useState, type ReactNode, type Ref } from "react";
import { useLocation, useParams, useSearch } from "wouter";
import { api, type CopyInfo, type MessageInfo, type PermissionMode } from "@/api/client";
import { useOwnerPage } from "@/api/webAccess";
import { extractDeltaBlock, withDecisions } from "@/components/chat/chatUtils";
import { BeforeBranch } from "@/components/chat/Branch";
import { Composer, type Citable } from "@/components/chat/Composer";
import { DirectoryWait } from "@/components/chat/DirectoryWait";
import { CopyNotice } from "@/components/chat/CopyNotice";
import { useDrop } from "@/components/chat/DropFiles";
import { taskRuns, runFor } from "@/components/Subtasks";
import { Talk, type TalkHandle } from "@/components/chat/Talk";
import { copyCommand, openHere, TakeOver, useOpenHere } from "@/components/chat/TakeOver";
import { ProjectGuess } from "@/components/chat/ProjectGuess";
import { TalkTop, type View } from "@/components/chat/TalkTop";
import { FlowDialog, FlowOrigin, branchOf, flowActive } from "@/components/chat/FlowDialog";
import { threadActivity } from "@/components/chat/threadActivity";
import { useChatStream } from "@/components/chat/useChatStream";
import { useSeen } from "@/components/chat/useSeen";
import { WorktreeDrawer, type PaneTab } from "@/components/chat/WorktreeDrawer";
import { useDesk } from "@/components/home/Desk";
import { Failed } from "@/components/home/Failed";
import { Banner } from "@/components/home/HomeNotices";
import { Landed, Sending } from "@/components/home/Sending";
import { Side, Strip, useWork } from "@/components/home/Side";
import { Stream, tint } from "@/components/home/Stream";
import { usePlace } from "@/components/home/usePlace";
import { Spin } from "@/components/look/Fold";
import { Icon } from "@/components/look/Icon";
import { Look, usePhone } from "@/components/look/Look";
import { OwnerAsk } from "@/components/OwnerAsk";
import { useHere, useStillAt } from "@/components/shell/PaneStage";
import { hasRoom, keyOf, openAlone, splitHere } from "@/components/shell/panes";
import { keep } from "@/components/shell/tabs";
import { toast } from "@/components/shell/Toast";
import { useNewTalk, write } from "@/components/shell/useNewTalk";
import { asideFrom, asideIn, beginAside, takeWords, useAside } from "@/lib/aside";
import { useAttachments } from "@/lib/attachments";
import { goOn, overrideOf, runsOn, tierOf, useChoice, type Choice, type Offer, type Quoted } from "@/lib/choice";
import { toSend } from "@/lib/mention";
import { branchBox, branchOfBox, contents, isGoing, NEW, unopened, noDevice, readDraft, readSent, send as handOver, sentence, take, tierToSend, typedHere, useLeftOver, useSent, useSetTextDraft, type Arrived, type Sent } from "@/lib/composer";
import { useAvailability } from "@/components/models/availability";
import { initialPermission, tierName } from "@/lib/permission";
import { useFailure } from "@/lib/useFailure";
import { useGoOn } from "@/lib/useGoOn";
import { useWorkStatus } from "@/lib/workStatus";

import "@/styles/graphite.css";
import "@/components/chat/conversation.css";

const WebTerminal = lazy(() => import("@/components/chat/WebTerminal").then((m) => ({ default: m.WebTerminal })));

const CITABLE = 6;

export function ChatPage() {
  const { threadId } = useParams<{ threadId?: string }>();
  const [, navigate] = useLocation();
  const qc = useQueryClient();
  const here = useHere(), still = useStillAt();

  const [paneOpen, setPaneOpen] = useState(false);
  const [paneTab, setPaneTab] = useState<PaneTab>("diff");
  const [paneFilePath, setPaneFilePath] = useState<string | undefined>(undefined);
  const [paneConfirm, setPaneConfirm] = useState<"merge" | "clean" | null>(null);
  /** 代码改动里看的是之前那份副本，不是现在这一份。 */
  const [paneCopy, setPaneCopy] = useState<CopyInfo | null>(null);
  const [mainTab, setMainTab] = useState<View>("chat");
  const [diffTabOpen, setDiffTabOpen] = useState(false);
  const [diffTabDismissed, setDiffTabDismissed] = useState(false);
  /** 要从哪条回答分出新对话。说了第一句，对话才开出来。 */
  const search = new URLSearchParams(useSearch()), forkAt = (!threadId && search.get("from")) || "";
  const draftId = threadId ?? (forkAt ? branchBox(forkAt) : NEW);
  const setDraft = useSetTextDraft(draftId);
  const { choice, choose } = useChoice(draftId);
  const [sentPerm, setSentPerm] = useState<PermissionMode | null>(null);
  const [forceNewOnDetached, setForceNewOnDetached] = useState(false);
  const [errMsg, setErrMsg] = useFailure();
  /** 送到了、对话里还没读到的那几句，先照样子留着，读到了再换下来，中间不空一下。 */
  const [landed, setLanded] = useState<{ it: Sent; thread: string; at: number }[]>([]);
  const [panel, setPanel] = useState(false);
  const [flowOpen, setFlowOpen] = useState(false);
  const [takingOver, setTakingOver] = useState(false);
  /** 从分工那几行点开流程图时，要看的是哪一件。 */
  const [flowPick, setFlowPick] = useState<string>();
  const talk = useRef<TalkHandle>(null);
  const phone = usePhone();
  const newTalk = useNewTalk();
  const desk = useDesk();
  const atDesk = !!desk?.on && !!threadId && desk.thread_id === threadId;

  const files = useAttachments(draftId);
  const { over, handlers } = useDrop(files.add);

  const nodesQ = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const statusQ = useQuery({ queryKey: ["status"], queryFn: api.status });
  const tiersQ = useQuery({ queryKey: ["tiers"], queryFn: api.tiers });

  const nodes = nodesQ.data ?? [];
  const tiers = useAvailability(nodes).tiers(tiersQ.data?.tiers ?? []);
  const noOnlineNodes = !!statusQ.data && statusQ.data.nodes_online === 0;

  // True empty new-chat view when visiting /c without a threadId
  const activeId = threadId || undefined;
  const replyID = search.get("reply") || "";
  const branchQ = useQuery({ queryKey: ["branch", forkAt], queryFn: ({ signal }) => api.branch(forkAt, signal), enabled: !!forkAt, retry: false });
  const begins = forkAt ? branchQ.data : undefined;

  const detailQ = useQuery({
    queryKey: ["thread", activeId, replyID],
    queryFn: ({ signal }) => api.threadDetail(activeId!,replyID,signal),
    enabled: !!activeId,
    refetchInterval: (q) => {
      if (q.state.data?.thread.Status === "queued") return 3000;
      if (q.state.data?.flows?.some(f => flowActive(f) &&
        (flowOpen || (mainTab === "chat" && f.kind === "parallel")))) return 3000;
      const state = q.state.data?.handover?.state;
      return state === "going" || state === "ending" ? 5000 : state ? 20000 : false;
    },
  });

  const branch = branchOf(detailQ.data?.flows, activeId);
  const unreadReply = detailQ.data?.unread_reply;
  const inWindow = mainTab === "chat" && unreadReply && detailQ.data?.messages?.some((m) => m.ID === unreadReply);
  useSeen(activeId, !!detailQ.data?.thread?.Unread, detailQ.dataUpdatedAt, inWindow ? unreadReply : undefined);

  const sess = detailQ.data?.session ?? null;
  const sessionUsage = detailQ.data?.session_usage ?? null;

  const diffSummaryQ = useQuery({
    queryKey: ["worktree-diff", sess?.ID],
    queryFn: () => api.worktreeDiff(sess!.ID),
    enabled: !!sess && !!sess.CWD && sess.CWD !== ".",
    retry: false,
  });
  const inCopy = diffSummaryQ.data ? !!diffSummaryQ.data.isolated : !!sess?.WorktreePath;
  // What cancels itself out is nothing to see, but the last turn can still be undone there.
  const showsChanges = inCopy || !!diffSummaryQ.data?.can_undo || (diffSummaryQ.data?.files.length ?? 0) > 0;
  // What a turn changed is settled when it ends, and it may get its copy only after the first look.
  const turnKey = `${sess?.ID}/${sess?.Status}/${sess?.WorktreePath}`;
  const seenTurn = useRef(turnKey);
  useEffect(() => {
    const [id] = turnKey.split("/");
    if (seenTurn.current.startsWith(id + "/") && seenTurn.current !== turnKey) {
      const queryKey = ["worktree-diff", id];
      // A first look still under way began before the end, and invalidating alone would settle for it.
      void qc.cancelQueries({ queryKey }).then(() => qc.invalidateQueries({ queryKey }));
    }
    seenTurn.current = turnKey;
  }, [turnKey, qc]);

  const diffTotals = useMemo(() => {
    const files = diffSummaryQ.data?.files ?? [];
    if (files.length === 0) return null;
    return files.reduce(
      (acc, f) => ({ added: acc.added + f.added, removed: acc.removed + f.removed }),
      { added: 0, removed: 0 },
    );
  }, [diffSummaryQ.data?.files]);

  useEffect(() => {
    setForceNewOnDetached(false);
    setSentPerm(null);
    setPaneConfirm(null);
    setPaneCopy(null);
    setPaneFilePath(undefined);
    setMainTab("chat");
    setDiffTabOpen(false);
    setDiffTabDismissed(false);
    setFlowOpen(false);
    setTakingOver(false);
    setFlowPick(undefined);
    setErrMsg(null);
  }, [activeId]);

  const chosenPerm = statusQ.data && (statusQ.data.runtime_config?.default_permission ?? initialPermission);
  const currentPerm = activeId ? detailQ.data?.permission_mode : forkAt ? begins?.permission_mode : chosenPerm;
  const pickedPerm = choice.permission ?? sentPerm;
  const permissionActual = pickedPerm ? null : detailQ.data?.permission_actual;
  // One sentence can have a tier of its own, and so can what Alex does by itself.
  const turnPerm = sess && ["starting", "running", "waiting_approval"].includes(sess.Status) && sess.PermissionMode !== currentPerm ? sess.PermissionMode : null;

  // Auto-surface on-demand diff tab when there is something to see (unless user closed it)
  useEffect(() => {
    if (showsChanges && !diffTabDismissed) {
      setDiffTabOpen(true);
    }
  }, [showsChanges, diffTabDismissed]);

  /** Words said before go back to where they were typed, below what is there now. */
  const fillIn = ({ Content: text, Attachments: attachments }: Pick<MessageInfo, "Content" | "Attachments">) => {
    setDraft((typed) => [typed.trimEnd(), extractDeltaBlock(text).clean].filter(Boolean).join("\n"));
    files.setItems((prev) => [...prev, ...(attachments ?? []).filter((a) => !prev.some((p) => p.assetId === a.id))
      .map((a) => ({ localId: a.id, assetId: a.id, uploading: false, file: { name: a.name, type: a.content_type, size: a.size_bytes } }))]);
    write();
  };
  /** So does all that a stopped turn was asked. */
  const putBack = (stopped: MessageInfo) => {
    const before = msgs.slice(0, msgs.indexOf(stopped)).reverse();
    const asked = before.slice(before.findIndex((m) => m.SenderType === "user"));
    const answered = asked.findIndex((m) => m.SenderType !== "user");
    const said = asked.slice(0, answered < 0 ? undefined : answered).reverse().filter((m) => !m.Recalled);
    fillIn({ Content: said.map((m) => m.Content).join("\n"), Attachments: said.flatMap((m) => m.Attachments ?? []) });
  };

  const handBackMut = useMutation({
    mutationFn: api.handBack,
    onSuccess: () => {
      setMainTab((at) => (at === "term" ? "chat" : at));
      setForceNewOnDetached(false);
      void qc.invalidateQueries({ queryKey: ["thread", activeId] });
      void qc.invalidateQueries({ queryKey: ["threads"] });
    },
    onError: (e: Error) => setErrMsg(e),
  });

  // 还在读的不算，刚开出来的对话都要读一下，这时候接着打的字一个都不能少。
  const threadUnavailable = !!activeId && !detailQ.data && detailQ.isError;

  const lost = useSent(draftId);
  const sending = lost.all.some(isGoing);
  const arrived = ({ thread_id: thread, offer_harness: offered }: Arrived, id: string, it: Sent) => {
    const { text, apart, picked } = it;
    if (thread) setLanded((all) => [...all, { it, thread, at: Date.now() }]);
    const reread = qc.invalidateQueries({ queryKey: ["thread", thread] });
    void qc.invalidateQueries({ queryKey: ["threads"] });
    void qc.invalidateQueries({ queryKey: ["status"] });
    void qc.invalidateQueries({ queryKey: ["timeline"] });
    if (apart || !still.current || keyOf(still.current) !== (branchOfBox(id) ? "new:" + branchOfBox(id) : id)) return;
    setErrMsg(null);
    setForceNewOnDetached(false);
    if (picked?.permission) {
      // Until the conversation has it, or the old one would show for a moment.
      setSentPerm(picked.permission);
      void reread.then(() => setSentPerm(null));
    }
    const offer: Offer | null = offered ? { harness: offered, said: text } : null;
    if (thread && (replyID || id !== thread)) navigate(`/c/${thread}`, { state: { offer } });
    else if (offer || jump?.offer) navigate(`/c/${thread}`, { replace: true, state: { offer } });
  };
  useLeftOver(draftId, arrived);
  /** What a sentence goes out with. A conversation that is there keeps what it runs on, unless the owner chose something else. */
  const payload = async (id: string, mine: Choice) => {
    // 排着的时候，前一句刚开出了这条对话。
    const opened = id !== draftId;
    const over = overrideOf(mine);
    const from = branchOfBox(id);
    const now = from ? (await qc.ensureQueryData({ queryKey: ["branch", from], queryFn: () => api.branch(from) })).session : opened || (activeId && !sess)
      ? (qc.getQueryData<typeof detailQ.data>(["thread", id, ""]) ?? (await api.threadDetail(id))).session
      : sess;
    return {
      thread_id: unopened(id) ? undefined : id,
      fork: from || undefined,
      side: (!!from && !!(here.side || asideFrom(from))) || undefined,
      ...(now && !mine.tier
        // 单换执行器时由总台核对原设备。需要换机时先让本人选。
        ? { ...goOn(runsOn(now, nodes), over, nodes, tiers.find((t) => t.id === now.Tier && t.candidates.some((c) => c.harness === over.harness)) ?? tiers.find((t) => t.id === tierOf(mine, tiers))), ...(over.harness && !over.node && { node: undefined }) }
        : {
            tier: await tierToSend(qc, tierOf(mine, tiers)),
            node: over.node || undefined,
            harness: over.harness || undefined,
            model: over.model || undefined,
            effort: over.effort || undefined,
          }),
      picked_node: !!over.node || undefined,
      confirmed_host: mine.confirmedHost,
      cwd_node: mine.cwdNode,
      cwd: mine.cwd === undefined ? (from ? now?.CWD : undefined) : mine.cwd.trim() || ".",
      filed_in: id === NEW ? mine.filed?.id : undefined,
      permission_mode: mine.permission,
      quote: mine.quote?.id,
      write_intent: (!opened && mine.inCopy) || undefined,
      urgent: (atDesk && now?.Harness !== "cc" && mine.urgent) || undefined,
      force_new_session: (!opened && forceNewOnDetached) || undefined,
    };
  };

  const interruptMut = useMutation({
    mutationFn: api.interruptThread,
    onMutate: () => setErrMsg(null),
    onError: (e: Error, id) => id === activeId && setErrMsg(e),
    onSettled: (_res, _err, id) => qc.invalidateQueries({ queryKey: ["thread", id] }),
  });
  const handover = detailQ.data?.handover;
  const turnOn = ["starting", "queued", "running", "waiting_approval"].includes(detailQ.data?.thread.Status ?? "");
  const canStop = handover?.state === "going" || turnOn;
  const stopNote =
    interruptMut.isPending && interruptMut.variables === activeId
      ? t`正在停止。`
      : detailQ.data?.stop_note;
  const msgs = detailQ.data?.messages ?? [];
  const reading = !!replyID && msgs.some((m) => m.ID === replyID);
  const jump = here.state as { words?: string[]; offer?: Offer | null; older?: boolean } | null;
  useEffect(() => setMainTab("chat"), [replyID, jump]);
  // 要在这里打开终端：从左栏来的，这时候刚换到这条对话。
  const [wanted, clearWanted] = useOpenHere();
  useEffect(() => {
    if (!wanted || wanted.thread !== activeId) return;
    setMainTab(wanted.view);
    clearWanted();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [wanted, activeId]);
  const opened = detailQ.data?.terminal?.open ?? [];
  const viewed = mainTab === "term" || mainTab === "shell" ? mainTab : undefined;
  const terminalOf = (kind: "term" | "shell") => opened.find((it) => !!it.shell === (kind === "shell"))?.id;
  const terms = (["term", "shell"] as const).filter((kind) => kind === viewed || terminalOf(kind));
  const hasViews = (phone && (diffTabOpen || terms.length > 0)) || undefined;
  const endShell = useMutation({ mutationFn: api.endTerminal, onSuccess: () => setMainTab("chat"), onError: (e: Error) => setErrMsg(e) });
  const live = useChatStream(activeId, detailQ.data, detailQ.dataUpdatedAt);
  const past = detailQ.data?.newer_messages;
  const asked = (detailQ.data?.approvals ?? []).filter((a) => a.Status === "pending");
  const isDetached = sess?.Status === "detached_external";
  const stopping = isDetached ? stopNote : undefined;
  const composerBlockedByDetach = isDetached && !forceNewOnDetached;
  const shut = composerBlockedByDetach || threadUnavailable || (!!forkAt && !begins);
  const owner = useOwnerPage();
  const directChat = owner && mainTab === "chat" && !replyID && !jump?.older && !past && !branch && !isDetached &&
    !detailQ.isError && (!activeId || (detailQ.data?.thread.ID === activeId && !detailQ.data.read_only &&
      !detailQ.data.thread.group && !detailQ.data.came_from));
  // Do not walk past an inaccessible or withdrawn request to an older one.
  const recent = useMemo(() => msgs.filter(m => m.SenderType === "user").at(-1), [msgs]);
  const previous = directChat && activeId && !lost.all.length && !detailQ.data?.followups?.some((w) => w.status !== "apart") && recent &&
    recent.ThreadID === activeId && recent.SenderID === "web" && recent.Direction === "inbound" &&
    !recent.Recalled && !recent.Truncated && !recent.Unfinished && !recent.Attachments?.length &&
    typedHere(recent.ThreadID, recent.ExternalMsgID)
    ? () => extractDeltaBlock(recent.Content).clean : undefined;
  const sessNodeName = sess
    ? (nodes.find((n) => n.ID === sess.NodeID)?.Name ?? sess.NodeID)
    : "";

  // The active session can have changed since the work was assigned.
  // Prefer the Hub's verified branch metadata. Older Hubs only provide
  // metadata for the latest session, so require an exact message match.
  const part = branch?.part;
  const branchMessage = part?.reply_id || part?.source_id;
  const branchSession = part?.session_id
    ? { ID: part.session_id, Harness: part.harness, Model: part.model, NodeID: part.node_id }
    : branchMessage && sess && msgs.some(m => m.ID === branchMessage && m.SessionID === sess.ID && !m.Recalled)
      ? sess : undefined;
  const branchNode = nodes.find(n => n.ID === branchSession?.NodeID)?.Name || branchSession?.NodeID;
  // Derive the landing label from the verified flow and message IDs only.
  // Search, paging and missing messages keep their own navigation.
  const landing = replyID && reading && !jump?.words?.length && !jump?.older;
  const missionID = detailQ.data?.thread.MissionID;
  const hasWork = owner && !branch && !!missionID && (!!landing || msgs.some(m => m.SenderID === "mission"));
  const workDetail = useQuery({
    queryKey: ["mission", missionID], queryFn: () => api.missionDetail(missionID!), enabled: hasWork,
  });
  const runsByMessage = useMemo(() => taskRuns(hasWork ? workDetail.data : undefined, activeId), [hasWork, workDetail.data, activeId]);
  const originalTask = landing ? runFor(runsByMessage, msgs.find(m => m.ID === replyID)) : undefined;
  const flowTarget = landing && detailQ.data?.flows?.find(f => f.kind === "parallel" && f.root === activeId &&
    (f.reply_id === replyID || f.source_id === replyID));
  let flowLabel: string | undefined;
  if (flowTarget) flowLabel = flowTarget.reply_id === replyID ? t`汇总回复` : t`原问题`;
  else if (originalTask) flowLabel = originalTask.session.reply_id === replyID ? t`子任务回复` : t`子任务`;
  else if (landing && part) {
    if (part.reply_id === replyID) flowLabel = t`子任务回复`;
    else if (part.source_id === replyID) flowLabel = t`子任务`;
  }
  // Never pair a prior executor's reply with the current session's
  // terminal action, changes or usage in the header.
  const original = originalTask?.session;
  const historicalBranch = original ? original.session_id !== sess?.ID : !!(part && flowLabel && branchSession?.ID !== sess?.ID);
  const allTraceRuns = useMemo(() => {
    const runs = new Map((detailQ.data?.tool_runs ?? []).map((r) => [r.id, r]));
    for (const [id, run] of Object.entries(live.liveTools)) if (!runs.get(id)?.message_id) runs.set(id, run);
    return withDecisions([...runs.values()], detailQ.data?.approvals ?? []);
  }, [detailQ.data, live.liveTools]);

  const workStatus = useWorkStatus().data;
  // An approval can reach the work list before the send response opens
  // this thread. In that order there was no detail query to invalidate.
  // Check once per missing ID, never revive a decision from a stale list.
  const missingApproval = activeId && detailQ.data && workStatus?.owner?.find(
    (item) => item.thread_id === activeId && item.approval_id && !detailQ.data?.approvals?.some((a) => a.ID === item.approval_id),
  )?.approval_id;
  useEffect(() => {
    if (missingApproval) void qc.invalidateQueries({ queryKey: ["thread", activeId, replyID], exact: true });
  }, [qc, activeId, replyID, missingApproval]);

  const headerTitle = activeId
    ? (detailQ.data?.thread ? threadActivity(detailQ.data.thread, workStatus).title : t`对话`)
    : forkAt ? t`新分支` : t`新对话`;

  /** 能带着前面的内容另开旁支的，只有本人自己的对话。 */
  const canSide = owner && !!activeId && !!detailQ.data && !detailQ.data.read_only && !detailQ.data.thread.group;
  /** 从最近一条答完的回答分出旁支，放在旁边。正在做的那一轮照样做，它不知道这边问了什么。said 是框里写着「/side 问什么」。 */
  const startSide = async (said: boolean) => {
    if (activeId && detailQ.data?.thread.group) return setErrMsg(new Error(t`群里的对话不能开旁支`));
    const seen = past && activeId ? await api.threadDetail(activeId).catch(() => undefined) : detailQ.data;
    const answer = canSide && seen ? answeredLast(seen.messages ?? [], turnOn) ?? seen.branch?.message : undefined;
    if (!answer) return setErrMsg(new Error(t`这条对话还没有完整的回答，等它答完再开旁支`));
    const it = said ? take(draftId) : undefined;
    if (said && !it) return;
    const text = it && asideIn(it.text)!;
    setErrMsg(null);
    beginAside(answer, { of: activeId!, it: it && (text || it.files.length) ? { ...it, text: text! } : undefined });
    const path = `/c?from=${encodeURIComponent(answer)}`;
    if (!phone && splitHere(path, hasRoom("right") ? "right" : "bottom", activeId)) return;
    openAlone(path);
    if (!phone) toast(t`这里放不下两格了，旁支单独打开`);
  };

  /** What is in the box, what a button says for the owner, or once more what did not arrive. */
  const send = (what?: string | Sent) => {
    if (!what && !shut && asideIn(readDraft(draftId)) !== undefined) return void startSide(true);
    if (typeof what === "string" ? readSent(draftId).some(isGoing) : !what && shut) return;
    const it = typeof what === "string" ? sentence(what) : (what ?? take(draftId));
    if (!it) return;
    setErrMsg(null);
    if (activeId) keep(activeId);
    // 他刚说的那句排在最后，不管正翻到哪儿都看得见。别的都不会把页面拉下去。
    requestAnimationFrame(() => talk.current?.toEnd());
    void handOver(draftId, it, {
      typedInChat: directChat && !what && !choice.quote && !it.files.length && !!it.text.trim() && currentPerm !== "plan",
      arrived,
      // 有一轮在做时，总台会替本人把话留着。
      away: noOnlineNodes && !canStop ? () => noDevice(qc) : undefined,
      post: async (id, { picked = {} }) => {
        const how = await payload(id, picked);
        return (external_msg_id) => api.sendChat({ ...how, ...contents(it), mentions: toSend(it.text, picked.mentions), external_msg_id, from_chat_page: true });
      },
    });
    // 引用和点名只管这一句，已经跟着它走了；没送到会一起回来。
    if (!what) choose({ quote: undefined, mentions: undefined, urgent: false });
  };

  /** 说过的一句改了重发。总台把它和后面的换掉，从它前面接着做。 */
  const sayAnew = async (old: MessageInfo, text: string, number: string) => {
    if (!activeId) return;
    await api.sendChat({ ...await payload(activeId, { ...choice, quote: undefined, mentions: undefined }), prompt: text, replaces: old.ID,
      asset_ids: old.Attachments?.map((a) => a.id), external_msg_id: number, from_chat_page: true });
    for (const key of ["threads", "status", "timeline"]) void qc.invalidateQueries({ queryKey: [key] });
    await qc.invalidateQueries({ queryKey: ["thread", activeId] });
    if (replyID) navigate(`/c/${activeId}`);
    else requestAnimationFrame(() => talk.current?.toEnd());
  };

  const handleOpenDiff = useCallback((path?: string) => {
    setPaneFilePath(path);
    setPaneConfirm(null);
    setPaneCopy(null);
    setDiffTabDismissed(false);
    setDiffTabOpen(true);
    setMainTab("diff");
  }, []);

  const handleNewChat = useCallback(() => {
    setErrMsg(null);
    setMainTab("chat");
    newTalk();
  }, [newTalk, setErrMsg]);

  // Ends the turn that hears nothing and goes on from there. What was said meanwhile goes on by itself.
  const askAgain = () => activeId && interruptMut.mutate(activeId, { onSuccess: () => { if (past || !detailQ.data?.followups?.some((w) => w.status !== "apart")) send(t`继续`); } });

  /** 右栏是同一份「现在」。别的事说「继续」，就在它那条里说，人不离开这儿。 */
  const work = useWork(useGoOn(), activeId);
  const openTask = missionID && !paneOpen ? () => {
    work.pick({ id: missionID, thread: activeId });
    setPanel(true);
  } : undefined;

  // 「/side」后面跟着的那句，旁支一开出来就替他说。
  const aside = useAside(forkAt);
  useEffect(() => {
    const it = aside?.it && takeWords(forkAt);
    if (it) send(it);
  });
  // 前面的内容读到了才能写，这时候把光标放进去。
  const ready = here.on && !phone && begins ? forkAt : "", placed = useRef("");
  useEffect(() => {
    if (!ready || placed.current === ready) return;
    placed.current = ready;
    write();
  }, [ready]);

  const branchAt = useCallback((answer: string) => {
    navigate(`/c?from=${encodeURIComponent(answer)}`);
    requestAnimationFrame(write);
  }, [navigate]);
  const quote = useCallback((it: Quoted) => choose({ quote: it }), [choose]);
  const citable = useMemo(() => {
    const all: Citable[] = [], thread = { id: activeId ?? "", title: headerTitle };
    for (let i = msgs.length - 1; i >= 0 && all.length < CITABLE; i--) {
      const { ID, SenderType, Content, CreatedAt } = msgs[i]!;
      if (SenderType === "assistant" && Content) all.push({ id: ID, who: headerTitle, text: Content.replace(/\s+/g, " ").slice(0, 80), thread, at: CreatedAt });
    }
    return all;
  }, [msgs, activeId, headerTitle]);

  /** 对话里已经有了的那句，外面就不再留一份：对话常常比发送的回音先读到。 */
  const heard = new Set(msgs.map((m) => m.ExternalMsgID));
  const waiting = landed.filter(({ it, thread, at }) => thread === activeId && detailQ.dataUpdatedAt <= at && !heard.has(it.number));
  const saying = (
    <>
      {waiting.map(({ it }) => <Landed key={it.number} it={it} />)}
      <Sending lost={lost.others.filter((it) => !isGoing(it) || !heard.has(it.number))} doing={t`正在交出去`} again={composerBlockedByDetach ? undefined : send} />
    </>
  );
  const closeDiff = () => {
    setDiffTabOpen(false);
    setDiffTabDismissed(true);
    setMainTab("chat");
  };
  return (
    <div className="relative flex min-h-0 flex-1">
      {work.data && <OwnerAsk owner={work.owner} data={work.data} />}
      <Look className="conversation-view" shut side={!paneOpen && <Side work={work} />} sideName={t`等你和正在做`} waiting={work.waits.length} open={panel} onOpened={() => setPanel(false)}>
        <div className="hm-cols" {...handlers}>
          <section className="companion-talk-stage hm-talk graphite-page" data-look="prose" data-phone-talk={phone || undefined} data-view="thread" data-backdrop="none" aria-label={t`对话`} style={tint} data-empty={(!activeId && !forkAt && !lost.others.length) || undefined}
            data-has-banner={!!replyID || !!branch || hasViews} data-has-views={hasViews}>
            <TalkTop
              key={draftId}
              title={headerTitle}
              thread={detailQ.data?.thread}
              topic={detailQ.data?.topic}
              project={detailQ.data?.project}
              canFile={!!detailQ.data && !detailQ.data.read_only && !detailQ.data.thread.group}
              noMatter={detailQ.data?.no_matter}
              harness={historicalBranch ? original?.harness ?? branchSession?.Harness : sess?.Harness}
              node={historicalBranch ? original?.node_id ?? branchNode : sessNodeName}
              usage={historicalBranch ? undefined : sessionUsage}
              diff={!historicalBranch && sess && (diffTabOpen || showsChanges) ? { shown: diffTabOpen, totals: diffTotals, onOpen: () => handleOpenDiff(), onClose: closeDiff } : undefined}
              view={viewed ?? (mainTab === "diff" && diffTabOpen ? "diff" : "chat")}
              terms={terms}
              end={viewed === "term" && sess ? { name: t`交还给 Alex`, busy: handBackMut.isPending, onEnd: () => handBackMut.mutate(sess.ID) }
                : viewed && terminalOf(viewed) ? { name: t`结束命令行`, busy: endShell.isPending, onEnd: () => endShell.mutate(terminalOf(viewed)!) } : undefined}
              onView={(to) => {
                if (to === "diff") {
                  setPaneConfirm(null);
                  setPaneCopy(null);
                }
                setMainTab(to);
              }}
              waits={asked.length > 0}
              onNew={phone ? handleNewChat : undefined}
              onTask={openTask}
              onFlow={detailQ.data?.flows?.length ? () => { setFlowOpen(true); void detailQ.refetch(); } : undefined}
              onSources={() => {
                setPaneFilePath(undefined);
                setPaneTab("sources");
                setPaneConfirm(null);
                setPaneOpen((v) => !v);
              }}
              onSide={canSide && answeredLast(msgs, turnOn) ? () => void startSide(false) : undefined}
              onTerminal={!historicalBranch && sess && !isDetached ? () => setTakingOver(true) : undefined}
            />

            {viewed && activeId ? (
              <Suspense fallback={<div className="hm-term" />}>
                <WebTerminal key={activeId + viewed} thread={activeId} shell={viewed === "shell"} id={terminalOf(viewed)}
                  onOpened={() => void qc.invalidateQueries({ queryKey: ["thread", activeId] })}
                  onLeave={() => setMainTab("chat")}
                  onEnded={(clean) => {
                    for (const key of ["thread", "threads"]) void qc.invalidateQueries({ queryKey: [key] });
                    if (!clean) return;
                    setMainTab("chat");
                    if (viewed === "term") toast(t`终端里的程序退出了，对话交还给 Alex 了`);
                  }} />
              </Suspense>
            ) : mainTab === "diff" && diffTabOpen ? (
              <WorktreeDrawer
                open
                mode="tab"
                onClose={closeDiff}
                session={sess && paneCopy ? { ...sess, ID: paneCopy.session_id, NodeID: paneCopy.node_id, CWD: paneCopy.cwd, WorktreePath: paneCopy.worktree_path } : sess}
                workDir={detailQ.data?.work_dir}
                nodeName={paneCopy?.node_name ?? sessNodeName}
                threadId={activeId}
                busy={canStop}
                toolRuns={allTraceRuns}
                messages={msgs}
            products={detailQ.data?.products}
                initialTab="diff"
                initialFilePath={paneFilePath}
                initialConfirm={paneConfirm}
              />
            ) : (
              <>
                {activeId && detailQ.data ? (
                  <Talk
                    key={activeId + replyID}
                    handle={talk}
                    detail={detailQ.data}
                    readAt={detailQ.dataUpdatedAt}
                    reply={replyID}
                    flowLabel={flowLabel}
                    taskRuns={runsByMessage}
                    older={jump?.older}
                    words={jump?.words ?? NO_WORDS}
                    live={live}
                    runs={allTraceRuns}
                    stopNote={stopNote}
                    canStop={canStop}
                    notices={<>
                      {branch && <FlowOrigin branch={branch} session={branchSession} node={branchNode} />}
                      {replyID && (!flowLabel || past) && <div className="hm-banner"><Banner icon={<Icon name="search" />}
                        title={reading ? jump?.older ? t`正在看以前说的` : t`正在看这条消息前后的对话` : t`没有找到这条消息`}
                        acts={<button type="button" className="btn xs" onClick={() => navigate("/c/" + activeId)}>{t`返回最新对话`}</button>} /></div>}
                    </>}
                    onStop={() => interruptMut.mutate(activeId)}
                    onAgain={canStop && !stopNote && !sending && !composerBlockedByDetach ? askAgain : undefined}
                    onReview={openTask}
                    onGoOn={sending || composerBlockedByDetach ? undefined : () => send(t`继续`)}
                    onNew={handleNewChat}
                    onFill={fillIn}
                    onAnew={owner && !isDetached && !detailQ.data.read_only && !detailQ.data.thread.group ? sayAnew : undefined}
                    onPutBack={putBack}
                    onTake={(harness) => choose(harness ? { harness, model: "", effort: "" } : { model: "default", effort: "default" })}
                    onQuote={quote}
                    onBranch={owner && !detailQ.data.read_only && !detailQ.data.thread.group ? branchAt : undefined}
                    onOpenDiff={handleOpenDiff}
                    onGraph={(flow) => { setFlowPick(flow); setFlowOpen(true); void detailQ.refetch(); }}
                    onError={setErrMsg}
                  >
                    {isDetached && (
                      <div className="companion-vrow">
                        <Failed muted icon="term" data-in-terminal="" title={t`这条对话在终端里继续`} next={terminalOf("term") ? t`终端里说的不会显示在这里。退出里面的程序，或者点「交还给 Alex」，它从同一份记录往下接，终端里说过的它也知道。` : t`终端里说的不会显示在这里。要回来说，先退出终端里的程序，再交还给 Alex：它从同一份记录往下接，终端里说过的它也知道。`}
                          acts={
                            <>
                              {!stopping && !terminalOf("term") && sess?.CLIResumeCmd && <button type="button" className="btn sm" onClick={() => copyCommand(sess.CLIResumeCmd).catch(setErrMsg)}><Icon name="copy" className="xs" />{t`复制命令`}</button>}
                              {!stopping && activeId && (terminalOf("term")
                                ? <button type="button" className="btn sm primary" onClick={() => setMainTab("term")}><Icon name="term" className="xs" />{t`打开终端`}</button>
                                : detailQ.data?.terminal?.access === "open" && sess?.CLIResumeCmd?.includes(" node resume ") && <button type="button" className="btn sm" title={t`先退出别处终端里的程序，两边同时写会乱`} onClick={() => openHere(activeId, "term")}><Icon name="term" className="xs" />{t`在这里打开`}</button>)}
                              <button type="button" className="btn sm primary" disabled={handBackMut.isPending} onClick={() => sess && handBackMut.mutate(sess.ID)}>{handBackMut.isPending && <Spin />}{t`交还给 Alex`}</button>
                              <button type="button" className="btn sm" onClick={() => setForceNewOnDetached(true)}>{forceNewOnDetached ? t`已解锁新会话` : t`强制开启新会话`}</button>
                            </>
                          }>
                          {stopping ? <p role="status">{t`${stopping}停下以后，这里给出终端命令。`}</p> : !terminalOf("term") && sess?.CLIResumeCmd && <pre className="companion-failure-raw">{sess.CLIResumeCmd}</pre>}
                        </Failed>
                      </div>
                    )}
                    {saying}
                  </Talk>
                ) : (
                  <Bare key={draftId} handle={talk} none={!forkAt && !lost.others.length && !waiting.length}>
                    {forkAt ? begins ? <BeforeBranch of={begins.branch} /> : (
                      <div className="hm-blank">{branchQ.isError ? <p role="alert" className="hm-note hm-bad">{branchQ.error.message}</p> : <p className="hm-note"><Spin /> {t`加载对话…`}</p>}</div>
                    ) : !activeId ? !lost.others.length && (
                      <div className="hm-blank" data-blank>
                        <div className="companion-empty-chat">
                          <div className="companion-empty-copy">
                            <h2 className="companion-empty-name">{t`想推进什么任务？`}</h2>
                            <p className="companion-empty-greeting">{t`直接提问、粘贴截图或拖入文件即可开始；仅在需要改代码或运行命令时，按需在下方绑定目录或换一档权限。`}</p>
                          </div>
                        </div>
                      </div>
                    ) : detailQ.isError ? (
                      <div role="alert" className="hm-blank"><p className="hm-note hm-bad">{t`对话加载失败，请检查链接或重试。`} <button type="button" className="btn xs" onClick={() => void detailQ.refetch()}>{t`重试`}</button></p></div>
                    ) : !waiting.length && <div className="hm-blank"><p className="hm-note"><Spin /> {t`加载对话…`}</p></div>}
                    {saying}
                  </Bare>
                )}

                {detailQ.data?.read_only ? (
                  <p role="note" data-read-only className="hm-note hm-readonly">{detailQ.data.read_only}</p>
                ) : (
                  <Composer
                    id={draftId}
                    onSend={() => send()}
                    sendLabel={t`发送消息`}
                    talk={{ session: sess ?? begins?.session ?? null, node: begins ? nodes.find((n) => n.ID === begins.session.NodeID)?.Name ?? begins.session.NodeID : sessNodeName, workDir: detailQ.data?.work_dir ?? begins?.work_dir, inCopy, shut, previous, onSide: canSide ? () => void startSide(false) : undefined, stop: canStop ? { settling: !!stopNote, onStop: () => interruptMut.mutate(activeId!) } : undefined }}
                    cutsIn={atDesk}
                    citable={citable}
                    over={over}
                    away={noOnlineNodes && !canStop}
                    offer={jump?.offer}
                    onOfferDone={() => navigate(`/c/${activeId}`, { replace: true, state: null })}
                    permission={{
                      usual: currentPerm,
                      sent: sentPerm,
                      actual: detailQ.data?.permission_actual,
                      same: !!activeId || !!forkAt,
                      scope: activeId ? t`只改这条对话，发出下一句时生效。选得更宽，它的目标和还没到点的等待也一起放宽` : t`只改这条新对话，直到你换回来`,
                    }}
                    placeholder={
                      noOnlineNodes && !canStop
                        ? { full: t`设备没连上，话照样写，连上就发…`, compact: t`连上就发` }
                        : composerBlockedByDetach
                          ? { full: t`先点「交还给 Alex」，再在这里说`, compact: t`先交还给 Alex` }
                          : canStop && !turnOn
                            ? { full: t`接着说，不用等这些做完…`, compact: t`可继续说` }
                            : canStop
                              ? asked.length > 0
                                ? detailQ.data?.hears_now
                                  ? { full: t`它在等你批准，改了主意就直接说…`, compact: t`可直接改口` }
                                  : { full: t`它在等你批准，现在说的要等你点过以后才送到…`, compact: t`审批后送达` }
                                : sess?.Harness === "cc"
                                  ? { full: t`接着说，默认排队，发送后可选择停下当前轮…`, compact: t`默认排队` }
                                  : { full: t`接着说，默认排队，可手动插话…`, compact: t`默认排队` }
                              : activeId
                                ? { full: t`接着说《${headerTitle}》`, compact: t`接着说…` }
                                : forkAt && (here.side || aside) ? { full: t`另外问一句，不打断原来那条…`, compact: t`另外问一句…` }
                                : forkAt ? { full: t`从这里接着说，原对话不受影响…`, compact: t`从这里接着说…` }
                                : { full: t`描述任务，或拖入/粘贴图片与文件…`, compact: t`描述任务…` }
                    }
                    above={
                      <>
                        {detailQ.data?.thread && !!detailQ.data.project_guesses?.length && <ProjectGuess key={activeId} thread={{ id: detailQ.data.thread.ID, title: headerTitle }} guesses={detailQ.data.project_guesses} />}
                        {phone && <Strip work={work} open={panel} onOpen={setPanel} />}
                        {turnPerm && currentPerm && <p role="status" data-turn-perm className="hm-note">{t`这一轮是「${tierName(turnPerm)}」，这条对话是「${tierName(currentPerm)}」`}</p>}
                        {permissionActual && <p role="status" data-perm-note className="hm-note hm-warn">{permissionActual.note}</p>}
                        {detailQ.data?.directory_wait && <DirectoryWait key={detailQ.data.directory_wait.command ?? activeId} thread={detailQ.data.thread.ID} wait={detailQ.data.directory_wait} />}
                        {sess && detailQ.data?.copies?.map((copy) => (
                          <CopyNotice
                            key={copy.session_id}
                            copy={copy}
                            now={copy.session_id === sess.ID}
                            busy={canStop}
                            onLook={(confirm) => {
                              handleOpenDiff();
                              setPaneConfirm(confirm);
                              setPaneCopy(copy.session_id === sess.ID ? null : copy);
                            }}
                          />
                        ))}
                      </>
                    }
                    problem={errMsg}
                  />
                )}
              </>
            )}
          </section>
          {activeId && !!detailQ.data?.flows?.length && (
            <FlowDialog key={activeId + replyID} anchor={replyID} thread={activeId} flows={detailQ.data.flows} pick={flowPick} open={flowOpen} onOpenChange={(next) => { setFlowOpen(next); if (!next) setFlowPick(undefined); }} />
          )}
          {activeId && <TakeOver thread={{ id: activeId }} open={takingOver} onClose={() => setTakingOver(false)} />}
          {/* 挨在右边的一栏，窄的时候盖住整页。 */}
          <WorktreeDrawer
            open={paneOpen}
            onClose={() => {
              setPaneOpen(false);
              setPaneConfirm(null);
              setPaneFilePath(undefined);
            }}
            session={sess}
            stopping={stopping}
            permissionActual={detailQ.data?.permission_actual}
            workDir={detailQ.data?.work_dir}
            nodeName={sessNodeName}
            threadId={activeId}
            busy={canStop}
            toolRuns={allTraceRuns}
            messages={msgs}
            products={detailQ.data?.products}
            initialTab={paneTab}
            initialFilePath={paneFilePath}
            initialConfirm={paneConfirm}
          />
        </div>
      </Look>
    </div>
  );
}

const NO_WORDS: string[] = [];
/** 最近一条答完了的。正在做的那一轮不算。 */
function answeredLast(msgs: MessageInfo[], going: boolean) {
  const late = [...msgs].reverse(), from = going ? late.findIndex((m) => m.SenderType === "user") : 0;
  return (from < 0 ? [] : late.slice(from)).find((m) => m.SenderType === "assistant" && m.SessionID && !m.Unfinished && !m.Recalled)?.ID;
}
/** 还没有内容的一条：新开的、没读到的、正在读的。刚说的那句也排在这里。 */
function Bare({ none, handle, children }: { none: boolean; handle: Ref<TalkHandle>; children: ReactNode }) {
  const place = usePlace(() => {}, useRef({ follow: true, places: [] }).current);
  useImperativeHandle(handle, () => ({ toEnd: () => place.toEnd(true) }));
  return <Stream place={place} none={none}>{children}</Stream>;
}
