import { t } from "@lingui/core/macro";
import { useMedia } from "@/lib/useMedia";
import { useWorkStatus } from "@/lib/workStatus";
import { threadActivity } from "@/components/chat/threadActivity";
import {ThreadProgress} from "./ProgressPage";
import { AlexNews, useSeen } from "@/components/chat/AlexNews";
import { ThreadMission } from "@/components/MissionActions";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  AlertTriangle,
  AlertCircle,
  ArrowDown,
  ArrowUp,
  Ban,
  Check,
  ChevronDown,
  ChevronUp,
  Copy,
  FileDiff,
  Maximize2,
  Menu,
  MessagesSquare,
  Minimize2,
  Monitor,
  PanelRight,
  Plus,
  Square,
  Stamp,
  Terminal,
  Upload,
  X,
} from "lucide-react";
import {
  Fragment,
  useCallback,
  useEffect,
  useMemo,
  useLayoutEffect,
  useRef,
  useState,
  type DragEvent,
} from "react";
import { contents, isGoing, NEW, noDevice, readSent, send as handOver, SendHint, sendOnEnter, sentence, setApart, take, tierToSend, useLeftOver, useSent, useTextDraft, type Arrived, type Sent } from "@/lib/composer";
import { useAttachments } from "@/lib/attachments";
import { goOn, overrideOf, useChoice, type Choice, type Offer } from "@/lib/choice";
import { useFailure } from "@/lib/useFailure";
import { Link, useLocation, useParams, useSearch } from "wouter";
import { useHistoryState } from "wouter/use-browser-location";
import {
  api,
  type CopyInfo,
  type MessageAttachment,
  type MessageInfo,
  type PermissionMode,
  type SessionInfo,
  type ToolRunSummary,
} from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card } from "@/components/affect/card-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { Tooltip } from "@/components/affect/tooltip-clean";
import { ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import {
  extractDeltaBlock,
  harnessShortFromSender,
  placeLooseRuns,
  sanitizeDisplayText,
  withDecisions,
} from "@/components/chat/chatUtils";
import { TurnTimeline } from "@/components/chat/LiveExecutionTimeline";
import { MoveMessage } from "@/components/chat/MoveMessage";
import { MeetPanel } from "@/components/Meet";
import { StoppedNotice } from "@/components/chat/StoppedNotice";
import { WaitingMessage, WordsButton } from "@/components/chat/WaitingMessage";
import { FoldedText } from "@/components/chat/FoldedText";
import { HandoverCard } from "@/components/chat/HandoverCard";
import { scrollToMessage } from "@/components/chat/scrollToMessage";
import { useChatStream } from "@/components/chat/useChatStream";
import { MarkdownMessage, WrappableCodeBlock } from "@/components/chat/MarkdownMessage";
import {
  MessageAttachments,
  PendingAttachmentChips,
} from "@/components/chat/MediaAttachments";
import { ContextUsageRing } from "@/components/chat/ContextUsageRing";
import { ModelNodePopover } from "@/components/chat/ModelNodePopover";
import { isModelRefused, ModelRefused } from "@/components/chat/ModelRefused";
import { OfferedExecutor } from "@/components/chat/OfferedExecutor";
import { StillAtWork } from "@/components/chat/StillAtWork";
import { TurnOf } from "@/components/chat/DeviceFile";
import { BypassRiskBanner, PermissionModePicker } from "@/components/chat/PermissionModePicker";
import { tierName } from "@/lib/permission";
import { ThreadListRail } from "@/components/chat/ThreadListRail";
import { notSent, Unheard } from "@/components/Unheard";
import { ThreadApprovals } from "@/components/approvals/ThreadApprovals";
import { WorkdirPicker } from "@/components/chat/WorkdirPicker";
import { CopyNotice } from "@/components/chat/CopyNotice";
import { BrokenOff } from "@/components/chat/BrokenOff";
import { WorktreeDrawer, type PaneTab } from "@/components/chat/WorktreeDrawer";
import { formatTokens, tiersIn, whoRuns, workingHarnesses } from "@/components/models/modelUtils";

function UserMessageBubble({ content, jumpedTo }: { content: string; jumpedTo: boolean }) {
  const [showDelta, setShowDelta] = useState(false);
  const { clean, delta } = useMemo(() => extractDeltaBlock(content), [content]);

  if (!clean && !delta) return null;

  return (
    <div data-user-message className="flex max-w-[82%] flex-col items-end gap-1 max-md:max-w-[92%]">
      {clean && (
        <div className="min-w-0 max-w-full rounded-[16px] bg-[var(--fill-strong)] px-3.5 py-2.5 text-[13.5px] leading-[1.6] text-[var(--ink)]">
          <FoldedText text={clean} jumpedTo={jumpedTo} />
        </div>
      )}
      {delta && (
        <div className="flex w-full flex-col items-end gap-1">
          <button
            type="button"
            onClick={() => setShowDelta((v) => !v)}
            className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] text-[var(--ink-3)] transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink-2)]"
          >
            <span>{t`系统上下文`}</span>
            {showDelta ? (
              <ChevronUp className="size-3" strokeWidth={1.75} />
            ) : (
              <ChevronDown className="size-3" strokeWidth={1.75} />
            )}
          </button>
          {showDelta && (
            <div className="w-full min-w-0 text-left">
              <WrappableCodeBlock code={delta} language="json" filename="context" defaultWrap maxHeight={180} />
            </div>
          )}
        </div>
      )}
    </div>
  );
}

function AssistantCopyButton({ text, label = t`复制回复内容` }: { text: string; label?: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <button
      type="button"
      onClick={() => {
        void navigator.clipboard?.writeText(text).then(() => {
          setCopied(true);
          window.setTimeout(() => setCopied(false), 1400);
        });
      }}
      aria-label={label}
      className="inline-flex size-6 items-center justify-center rounded-md text-[var(--ink-3)] transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink)]"
    >
      {copied ? (
        <Check className="size-3.5 text-[var(--success-fg)]" strokeWidth={1.75} />
      ) : (
        <Copy className="size-3.5" strokeWidth={1.75} />
      )}
    </button>
  );
}

export function ChatPage() {
  const { threadId } = useParams<{ threadId?: string }>();
  const [, navigate] = useLocation();
  const qc = useQueryClient();

  const [paneOpen, setPaneOpen] = useState(false);
  const [paneTab, setPaneTab] = useState<PaneTab>("diff");
  const [paneFilePath, setPaneFilePath] = useState<string | undefined>(undefined);
  const [paneConfirm, setPaneConfirm] = useState<"merge" | "clean" | null>(null);
  /** 代码改动里看的是之前那份副本，不是现在这一份。 */
  const [paneCopy, setPaneCopy] = useState<CopyInfo | null>(null);
  const [mainTab, setMainTab] = useState<"chat" | "diff">("chat");
  const [diffTabOpen, setDiffTabOpen] = useState(false);
  const [diffTabDismissed, setDiffTabDismissed] = useState(false);
  const [composerExpanded, setComposerExpanded] = useState(false);
  const [bypassDismissed, setBypassDismissed] = useState(false);
  const [mobileRailOpen, setMobileRailOpen] = useState(false);
  const draftId = threadId ?? NEW;
  const [draft, setDraft] = useTextDraft(draftId);
  const { choice, choose, override } = useChoice(draftId);
  const [writeIntent, setWriteIntent] = useState(false);
  const [sentPerm, setSentPerm] = useState<PermissionMode | null>(null);
  const [popoverOpenCount, setPopoverOpenCount] = useState(0);
  const [forceNewOnDetached, setForceNewOnDetached] = useState(false);
  const [errMsg, setErrMsg] = useFailure();
  const [showScrollDown, setShowScrollDown] = useState(false);

  // Multimedia upload state
  const {
    items: pendingFiles,
    setItems: setPendingFiles,
    add: queueFiles,
    remove: removeFiles,
    onPaste: handlePaste,
    assetIds: uploadedAssetIds,
    ready: attachmentsReady,
  } = useAttachments(draftId);
  const [dragActive, setDragActive] = useState(false);
  const dragDepthRef = useRef(0);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const inputRef = useRef<HTMLTextAreaElement | null>(null);
  const streamRef = useRef<HTMLDivElement | null>(null);

  const followTail = useRef(true);
  const [expandedGroups, setExpandedGroups] = useState<Record<string, boolean>>({});
  const toggleGroup = (id: string) => setExpandedGroups(prev => ({...prev, [id]: !prev[id]}));

  const nodesQ = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const statusQ = useQuery({ queryKey: ["status"], queryFn: api.status });
  const tiersQ = useQuery({ queryKey: ["tiers"], queryFn: api.tiers });

  const nodes = nodesQ.data ?? [];
  const tiers = tiersQ.data?.tiers ?? [];
  const noOnlineNodes = !!statusQ.data && statusQ.data.nodes_online === 0;

  // True empty new-chat view when visiting /c without a threadId
  const activeId = threadId || undefined;
  const wide = useMedia("(min-width: 1024px)"); // the list has a column of its own
  const listFirst = !wide && !activeId;
  const replyID=new URLSearchParams(useSearch()).get("reply")||"";

  const detailQ = useQuery({
    queryKey: ["thread", activeId, replyID],
    queryFn: ({ signal }) => api.threadDetail(activeId!,replyID,signal),
    enabled: !!activeId,
    refetchInterval: (q) => {
      const state = q.state.data?.handover?.state;
      return state === "going" || state === "ending" ? 5000 : state ? 20000 : false;
    },
  });

  useSeen(activeId, !!detailQ.data?.thread?.Unread, detailQ.dataUpdatedAt);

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

  const tierOf = ({ tier }: Choice) => tier || (tiers.find((t) => t.is_default) ?? tiers[0])?.id || "";
  const selectedTierId = tierOf(choice);
  const tierDirty = !!activeId && !!sess && !!choice.tier;
  // What an open conversation runs on. A tier picked for it takes the place of all that.
  const runsOn = (s: SessionInfo) => ({ node: nodes.find((n) => n.ID === s.NodeID)?.Name, harness: s.Harness, model: s.Model, effort: s.Effort });
  const running = activeId && sess && !tierDirty ? runsOn(sess) : undefined;
  const cwd = choice.cwd ?? sess?.CWD ?? "";

  useEffect(() => {
    setForceNewOnDetached(false);
    setSentPerm(null);
    setPaneConfirm(null);
    setPaneCopy(null);
    setPaneFilePath(undefined);
    setMainTab("chat");
    setDiffTabOpen(false);
    setDiffTabDismissed(false);
    setBypassDismissed(false);
    setComposerExpanded(false);
    setExpandedGroups({});
    setErrMsg(null);
    setShowScrollDown(false);
    setWriteIntent(false);
  }, [activeId]);

  const chosenPerm = statusQ.data && (statusQ.data.runtime_config?.default_permission ?? "auto");
  const currentPerm = activeId ? detailQ.data?.permission_mode : chosenPerm;
  const pickedPerm = choice.permission ?? sentPerm;
  const permissionMode = pickedPerm ?? currentPerm;
  const permissionActual = pickedPerm ? null : detailQ.data?.permission_actual;
  // One sentence can have a tier of its own, and so can what Alex does by itself.
  const turnPerm = sess && ["starting", "running", "waiting_approval"].includes(sess.Status) && sess.PermissionMode !== currentPerm ? sess.PermissionMode : null;

  // Auto-surface on-demand diff tab when there is something to see (unless user closed it)
  useEffect(() => {
    if (showsChanges && !diffTabDismissed) {
      setDiffTabOpen(true);
    }
  }, [showsChanges, diffTabDismissed]);

  // Track scroll position for floating scroll-to-bottom pill
  const handleStreamScroll = useCallback(() => {
    const el = streamRef.current;
    if (!el) return;
    const distFromBottom = el.scrollHeight - el.scrollTop - el.clientHeight;
    followTail.current = distFromBottom <= 100;
    setShowScrollDown(!followTail.current);
  }, []);

  const scrollToEnd = () => { if (streamRef.current) streamRef.current.scrollTop = streamRef.current.scrollHeight; };
  const scrollToBottom = useCallback(() => {
    const el = streamRef.current;
    if (!el) return;
    el.scrollTo({ top: el.scrollHeight, behavior: "smooth" });
  }, []);

  // Re-evaluate scroll button after messages load/resize
  useEffect(() => {
    const id = window.requestAnimationFrame(handleStreamScroll);
    return () => window.cancelAnimationFrame(id);
  }, [activeId, detailQ.data?.messages?.length, handleStreamScroll]);

  /** Words said before go back to where they were typed, below what is there now. */
  const fillIn = (text: string, attachments?: MessageAttachment[] | null) => {
    setDraft((typed) => [typed.trimEnd(), extractDeltaBlock(text).clean].filter(Boolean).join("\n"));
    setPendingFiles((prev) => [...prev, ...(attachments ?? []).filter((a) => !prev.some((p) => p.assetId === a.id))
      .map((a) => ({ localId: a.id, assetId: a.id, uploading: false, file: { name: a.name, type: a.content_type, size: a.size_bytes } }))]);
    inputRef.current?.focus();
  };
  /** So does all that a stopped turn was asked. */
  const putBack = (stopped: MessageInfo) => {
    const before = msgs.slice(0, msgs.indexOf(stopped)).reverse();
    const asked = before.slice(before.findIndex((m) => m.SenderType === "user"));
    const answered = asked.findIndex((m) => m.SenderType !== "user");
    const said = asked.slice(0, answered < 0 ? undefined : answered).reverse().filter((m) => !m.Recalled);
    fillIn(said.map((m) => m.Content).join("\n"), said.flatMap((m) => m.Attachments ?? []));
  };

  const handleDragEnter = (e: DragEvent<HTMLDivElement>) => {
    if (!Array.from(e.dataTransfer.types).includes("Files")) return;
    e.preventDefault();
    dragDepthRef.current += 1;
    setDragActive(true);
  };
  const handleDragOver = (e: DragEvent<HTMLDivElement>) => {
    if (!Array.from(e.dataTransfer.types).includes("Files")) return;
    e.preventDefault();
  };
  const handleDragLeave = (e: DragEvent<HTMLDivElement>) => {
    if (!Array.from(e.dataTransfer.types).includes("Files")) return;
    e.preventDefault();
    dragDepthRef.current = Math.max(0, dragDepthRef.current - 1);
    if (dragDepthRef.current === 0) setDragActive(false);
  };
  const handleDrop = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    dragDepthRef.current = 0;
    setDragActive(false);
    if (e.dataTransfer.files?.length > 0) {
      queueFiles(e.dataTransfer.files);
    }
  };

  const detachMut = useMutation({
    mutationFn: (targetThreadId: string) =>
      api.detachThread(targetThreadId, "owner took over CLI from Web ADE"),
    onMutate: () => setErrMsg(null),
    onSuccess: (_res, targetThreadId) => {
      if (targetThreadId === activeId) {
        void qc.invalidateQueries({ queryKey: ["thread", activeId] });
      }
      void qc.invalidateQueries({ queryKey: ["threads"] });
      void qc.invalidateQueries({ queryKey: ["status"] });
    },
    onError: (e: Error) => setErrMsg(e),
  });

  const handBackMut = useMutation({
    mutationFn: api.handBack,
    onSuccess: () => {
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
  const arrived = ({ thread_id: thread, offer_harness: offered }: Arrived, id: string, { text, apart, picked }: Sent) => {
    const reread = qc.invalidateQueries({ queryKey: ["thread", thread] });
    void qc.invalidateQueries({ queryKey: ["threads"] });
    void qc.invalidateQueries({ queryKey: ["status"] });
    if (apart || window.location.pathname !== (id === NEW ? "/c" : `/c/${id}`)) return;
    setErrMsg(null);
    setForceNewOnDetached(false);
    setWriteIntent(false); // it goes for this one thing
    if (picked?.permission) {
      // Until the conversation has it, or the old one would show for a moment.
      setSentPerm(picked.permission);
      void reread.then(() => setSentPerm(null));
    }
    // Whoever reads further up and says something wants to see that it arrived. Nothing else pulls the page down.
    followTail.current = true;
    scrollToEnd();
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
    const now = opened || (activeId && !sess)
      ? (qc.getQueryData<typeof detailQ.data>(["thread", id, ""]) ?? (await api.threadDetail(id))).session
      : sess;
    return {
      thread_id: id === NEW ? undefined : id,
      ...(now && !mine.tier
        // 换了执行器又没选设备：总台留在原设备，那里没有它才去别的设备找。
        ? { ...goOn(runsOn(now), over, nodes, tiers.find((t) => t.id === tierOf(mine))), ...(over.harness && !over.node && { node: undefined }) }
        : {
            tier: await tierToSend(qc, tierOf(mine)),
            node: over.node || undefined,
            harness: over.harness || undefined,
            model: over.model || undefined,
            effort: over.effort || undefined,
          }),
      cwd: (mine.cwd ?? now?.CWD ?? "").trim() || undefined,
      permission_mode: mine.permission,
      write_intent: (!opened && writeIntent) || undefined,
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
  const where = detailQ.data?.where;
  const held = where && where.state !== "running" ? where.text : "";

  const msgs = detailQ.data?.messages ?? [];
  const coverage = detailQ.data?.coverage;
  const lastMessage = msgs.at(-1);
  // When a direct status reply already contains the current checklist, the card
  // stays folded. It opens as soon as a result changes.
  const coverageInReply = coverage && lastMessage?.SenderType === "assistant" &&
    lastMessage.Content.endsWith(coverage.slice(coverage.indexOf("\n\n")));
  const replyLoaded=!!replyID&&msgs.some(m=>m.ID===replyID);
  const jump=useHistoryState<{words?:string[];offer?:Offer|null}|null>();
  useEffect(()=>setMainTab("chat"),[replyID,jump]);
  useEffect(()=>{
    if(!replyLoaded||mainTab!=="chat")return;
    const id=requestAnimationFrame(()=>{
      const found=document.getElementById("reply-"+replyID);
      if(found&&streamRef.current)scrollToMessage(streamRef.current,found,jump?.words??[]);
    });
    return ()=>cancelAnimationFrame(id);
  },[replyLoaded,replyID,jump,mainTab]);
  const {liveDraft, liveTools, activity} = useChatStream(activeId, detailQ.data, detailQ.dataUpdatedAt);
  // The page stops before the latest message, so what is going on now has no place at its end.
  const past = detailQ.data?.newer_messages;
  const waiting = past ? [] : (detailQ.data?.followups ?? []);
  const asked = (detailQ.data?.approvals ?? []).filter((a) => a.Status === "pending");
  const aprs = past ? [] : asked;
  const isRunning = sess?.Status === "running" || detailQ.data?.thread.Status === "running";
  const atWork = isRunning || !!held || sess?.Status === "waiting_approval";
  // What the owner says, and what it says to that, can come in between while a step still runs.
  const stillGoing = (steps: ToolRunSummary[]) => atWork && steps.some((r) => r.status === "running");
  const isOrphan =
    sess?.Status === "outcome_unknown" || detailQ.data?.thread.Status === "outcome_unknown";
  const isDetached = sess?.Status === "detached_external";
  const stopping = isDetached ? stopNote : undefined;
  const composerBlockedByDetach = isDetached && !forceNewOnDetached;
  const sessNodeName = sess
    ? (nodes.find((n) => n.ID === sess.NodeID)?.Name ?? sess.NodeID)
    : "";

  // Where the owner wants to be asked, Antigravity hands over to somebody who does.
  const stays = !tierDirty && !(permissionMode === "default" && sess?.Harness === "agy") && sess;
  const usable = tiersIn(permissionMode, tiers);
  const runs = whoRuns(nodes, usable, selectedTierId, {
    harness: override.harness || (stays && sess.Harness) || "",
    node: override.node || (stays && sess.NodeID) || "",
  });

  const allTraceRuns = useMemo(() => {
    const runs = new Map((detailQ.data?.tool_runs ?? []).map((r) => [r.id, r]));
    for (const [id, live] of Object.entries(liveTools)) {
      if (!runs.get(id)?.message_id) runs.set(id, live);
    }
    return withDecisions([...runs.values()], detailQ.data?.approvals ?? []);
  }, [detailQ.data, liveTools]);

  const { toolRunsByMsgId, unattachedRuns } = useMemo(() => {
    const byMsg = new Map<string, ToolRunSummary[]>();
    const loose: ToolRunSummary[] = [];
    for (const run of allTraceRuns) {
      if (run.message_id) {
        const list = byMsg.get(run.message_id) ?? [];
        list.push(run);
        byMsg.set(run.message_id, list);
      } else {
        loose.push(run);
      }
    }
    return { toolRunsByMsgId: byMsg, unattachedRuns: loose };
  }, [allTraceRuns]);

  const looseRuns = useMemo(
    () => placeLooseRuns(unattachedRuns, msgs, detailQ.data?.older_messages),
    [unattachedRuns, msgs, detailQ.data?.older_messages],
  );

  useLayoutEffect(() => {
    followTail.current = !replyID;
  }, [activeId, replyID]);
  useLayoutEffect(() => {
    const el = streamRef.current;
    // 跟着正文往下滚，会把刚打开的选单一起带出屏幕。
    if (!el || !followTail.current || replyID || el.querySelector(":popover-open:not([role=tooltip])")) return;
    scrollToEnd();
    el.querySelector("[data-meet=draft] h3")?.scrollIntoView({ block: "nearest" }); // 草稿从头看起
  }, [activeId, replyID, msgs.length, waiting.length, liveDraft, looseRuns.tail.length, aprs.length, handover, mainTab]);

  const toApproval = () => {
    if (past) navigate("/c/" + activeId);
    else streamRef.current?.querySelector("[data-approval-card]")?.scrollIntoView({ behavior: "smooth", block: "end" });
  };
  const firstAsked = mainTab === "chat" ? aprs[0]?.ID : undefined;
  const [yesInSight, setYesInSight] = useState(true);
  useEffect(() => {
    const yes = streamRef.current?.querySelector("[data-approve]");
    if (!firstAsked || !yes) return setYesInSight(true);
    const seen = new IntersectionObserver((all) => setYesInSight(all.at(-1)!.isIntersecting), { root: streamRef.current, threshold: 0.9 });
    seen.observe(yes);
    return () => seen.disconnect();
  }, [firstAsked]);
  const willHandoff = tierDirty || !!running && ([["node", running.node], ["harness", running.harness], ["model", running.model], ["effort", running.effort]] as const)
    .some(([k, now]) => override[k] && override[k] !== (now || "default"));

  const workStatus = useWorkStatus().data;
  const headerTitle = activeId
    ? (detailQ.data?.thread ? threadActivity(detailQ.data.thread, workStatus).title : t`对话`)
    : t`新对话`;

  const wrong = errMsg ?? (lost.box && notSent(lost.box));
  const canSend =
    !composerBlockedByDetach &&
    !threadUnavailable &&
    attachmentsReady &&
    (draft.trim().length > 0 || uploadedAssetIds.length > 0);
  /** What is in the box, what a button says for the owner, or once more what did not arrive. */
  const send = (what?: string | Sent) => {
    if (typeof what === "string" ? readSent(draftId).some(isGoing) : !what && !canSend) return;
    const it = typeof what === "string" ? sentence(what) : (what ?? take(draftId));
    if (!it) return;
    setErrMsg(null);
    void handOver(draftId, it, {
      arrived,
      // 有一轮在做时，总台会替本人把话留着。
      away: noOnlineNodes && !canStop ? () => noDevice(qc) : undefined,
      post: async (id, { picked = {} }) => {
        const how = await payload(id, picked);
        return (external_msg_id) => api.sendChat({ ...how, ...contents(it), external_msg_id });
      },
    });
  };

  const trackPopOpen = (open: boolean) =>
    setPopoverOpenCount((c) => Math.max(0, c + (open ? 1 : -1)));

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
    setMobileRailOpen(false);
    setApart();
    if (threadId) navigate("/c");
    requestAnimationFrame(() => inputRef.current?.focus());
  }, [threadId, navigate]);

  const handleDetach = useCallback(
    (targetId: string) => {
      detachMut.mutate(targetId);
    },
    [detachMut],
  );

  // Before 2026-12-23 only the words told, and they were always Chinese.
  const tellsOfBreak = (m: MessageInfo) => m.SenderType === "system" &&
    (m.SenderID === "hub-interrupted" || (m.SenderID === "hub" && /会话因.*中断|outcome_unknown|槽位已释放/.test(m.Content)));
  const lastBreak = isOrphan ? msgs.filter(tellsOfBreak).at(-1) : undefined;
  // Ends the turn that hears nothing and goes on from there. What was said meanwhile goes on by itself.
  const askAgain = () => activeId && interruptMut.mutate(activeId, { onSuccess: () => { if (!waiting.length) send(t`继续`); } });
  const brokenOff = (told?: MessageInfo) => (
    <BrokenOff told={told} wrote={!!msgs.filter((m) => m.SenderType !== "system").at(-1)?.Unfinished}
      onGoOn={sending || composerBlockedByDetach ? undefined : () => send(t`继续`)} onNew={handleNewChat} />
  );

  const renderMessage = (m: MessageInfo) => {
    // Whoever took a turn over was asked the same once more.
    if (m.SenderID === "handoff") return null;

    if (m.Recalled) {
      return (
        <div
          key={m.ID}
          className="inline-flex items-center gap-2 self-start rounded-lg border border-dashed border-[var(--border-strong)] px-3 py-1.5 text-[12px] italic text-[var(--ink-3)]"
        >
          <Ban className="size-3.5 shrink-0" strokeWidth={1.75} />
          <span>{t`该飞书消息已撤回 · 正文已隐藏`}</span>
        </div>
      );
    }

    if (m.SenderType === "user") {
      return (
        <div key={m.ID} className="group flex flex-col items-end gap-2">
          {m.Attachments && m.Attachments.length > 0 && (
            <MessageAttachments attachments={m.Attachments} align="end" />
          )}
          {m.Content && <UserMessageBubble content={m.Content} jumpedTo={m.ID === replyID} />}
          <div className="-mb-3 -mt-1 flex flex-wrap items-center justify-end gap-x-1.5">
            {activeId && detailQ.data?.routes?.[m.ID] && <MoveMessage route={detailQ.data.routes[m.ID]!} threadId={activeId} />}
            {extractDeltaBlock(m.Content).clean && (
              <div className="flex items-center text-[11.5px] text-[var(--ink-3)] opacity-0 transition-opacity group-hover:opacity-100 focus-within:opacity-100 pointer-coarse:opacity-100">
                <WordsButton onClick={() => fillIn(m.Content, m.Attachments)}>{t`改了重发`}</WordsButton>
                <AssistantCopyButton text={extractDeltaBlock(m.Content).clean} label={t`复制这句话`} />
              </div>
            )}
          </div>
        </div>
      );
    }

    if (m.SenderType === "system") {
      if (m === lastBreak) return brokenOff(m);
      const summedUp = m.SenderID === "hub-compacted"; // by the executor, to go on with less
      if (summedUp || tellsOfBreak(m)) {
        return (
          <div
            key={m.ID}
            data-historical-interrupt={summedUp ? undefined : ""}
            data-summed-up={summedUp ? "" : undefined}
            className="flex items-center gap-3 py-1 text-[11.5px] text-[var(--ink-3)]"
          >
            <span className="h-px flex-1 bg-[var(--hairline)]" />
            <span>{summedUp ? m.Content : t`上一轮没做完就断了`}</span>
            <span className="h-px flex-1 bg-[var(--hairline)]" />
          </div>
        );
      }
      if (m.SenderID === "hub-news") return <AlexNews key={m.ID} message={m} />;
      if (m.SenderID === "hub-receipt") {
        // What Alex did because the owner asked for it in this turn.
        return (
          <Card key={m.ID} className="p-3" data-owner-receipt>
            <div className="flex items-start gap-2.5">
              <Check
                className="mt-0.5 size-4 shrink-0 text-[var(--ink-3)]"
                strokeWidth={1.75}
              />
              <div className="min-w-0 flex-1 break-words text-[12.5px] text-[var(--ink-2)]">
                <MarkdownMessage evidence content={m.Content} />
              </div>
            </div>
          </Card>
        );
      }
      if (isModelRefused(m.Content)) {
        const mine = sess?.ID === m.SessionID;
        return (
          <ModelRefused key={m.ID} harness={harnessShortFromSender(m.SenderID, sess?.Harness)} model={mine ? (sess?.Model ?? "") : undefined} content={m.Content}
            others={workingHarnesses(nodes).filter((h) => h !== sess?.Harness)}
            onTake={mine && m === msgs.at(-1) ? (harness) => {
              choose(harness ? { harness, model: "", effort: "" } : { model: "default", effort: "default" });
              putBack(m);
            } : undefined} />
        );
      }
      const stop = detailQ.data?.stops?.[m.ID];
      if (stop) return <StoppedNotice key={m.ID} stop={stop} onPutBack={() => putBack(m)} />;
      return (
        <Card key={m.ID} className="p-3" data-system-notice>
          <div className="flex items-start gap-2.5 text-[13px]">
            <AlertCircle
              className="mt-0.5 size-4 shrink-0 text-[var(--ink-3)]"
              strokeWidth={1.75}
            />
            <div className="min-w-0 flex-1 break-words text-[12.5px] text-[var(--ink-2)]">
              {/* What came of a change links to its goal. Other notices may quote raw output. */}
              {m.SenderID === "hub-result" ? <MarkdownMessage evidence content={m.Content} /> : sanitizeDisplayText(m.Content)}
            </div>
          </div>
        </Card>
      );
    }

    const senderHarness = harnessShortFromSender(m.SenderID, sess?.Harness);
    const senderLabel =
      HARNESS_DISPLAY[senderHarness]?.label || m.SenderID || m.SenderType;
    const stepRuns = toolRunsByMsgId.get(m.ID) ?? [];

    return (
      <div key={m.ID} className="group flex min-w-0 flex-col gap-2">
        <div className="flex items-center gap-2 text-[12px] text-[var(--ink-3)]">
          <ExecutorLogo executor={senderHarness} size="xs" variant="glyph" />
          <span className="font-medium text-[var(--ink-2)]" data-turn-executor>{senderLabel}</span>
          {m.Content && (
            <div className="ml-auto opacity-0 transition-opacity group-hover:opacity-100 focus-within:opacity-100 max-md:opacity-100">
              <AssistantCopyButton text={m.Content} />
            </div>
          )}
        </div>

        <TurnOf value={m.SessionID}>
          <TurnTimeline steps={stepRuns} answer={m.Content} expanded={expandedGroups}
            earlier active={stillGoing(stepRuns)} held={held} onToggle={toggleGroup} onOpenDiff={handleOpenDiff} />
        </TurnOf>

        {m.Attachments && m.Attachments.length > 0 && (
          <MessageAttachments attachments={m.Attachments} align="start" />
        )}

        {m.Unfinished && (
          <div data-unfinished className="text-[12px] text-[var(--ink-3)]">{t`停在半截`}</div>
        )}
      </div>
    );
  };

  return (
    <div
      className="relative flex min-h-0 flex-1"
      onDragEnter={handleDragEnter}
      onDragOver={handleDragOver}
      onDragLeave={handleDragLeave}
      onDrop={handleDrop}
    >
      {/* Drag-and-drop full-pane overlay */}
      {dragActive && (
        <div className="pointer-events-none fixed inset-0 z-50 flex items-center justify-center bg-[var(--surface)]/80 backdrop-blur-[2px]">
          <div className="flex flex-col items-center gap-2 rounded-2xl border border-dashed border-[var(--border-strong)] bg-[var(--card)] px-8 py-6 text-[var(--ink)]">
            <Upload className="size-6 text-[var(--ink-2)]" strokeWidth={1.75} />
            <div className="text-[14px] font-medium">{t`松开就加进来`}</div>
            <div className="text-[12px] text-[var(--ink-3)]">{t`什么文件都行，单个不超过 32 MB`}</div>
          </div>
        </div>
      )}

      {/* Level-2 Quiet Codex Thread Rail (260px, desktop >=1024px) */}
      {wide && (
        <aside className="flex w-[260px] shrink-0 flex-col border-r border-[var(--border)] bg-[var(--surface-l2)]">
          <ThreadListRail
            activeId={activeId}
            activeDiffTotals={diffTotals}
            onNewChat={handleNewChat}
            onDetachThread={handleDetach}
          />
        </aside>
      )}

      {/* Mobile / Tablet Thread Rail Slide-over (<1024px) */}
      {!wide && mobileRailOpen && (
        <div
          className="fixed inset-0 z-50 flex bg-black/25"
          onClick={(e) => {
            if (e.target === e.currentTarget) setMobileRailOpen(false);
          }}
        >
          <aside className="h-full w-[280px] max-w-[85%] border-r border-[var(--border)] bg-[var(--surface-l2)]">
            <ThreadListRail
              activeId={activeId}
              activeDiffTotals={diffTotals}
              onSelectThread={() => setMobileRailOpen(false)}
              onNewChat={handleNewChat}
              onDetachThread={handleDetach}
              onCloseMobile={() => setMobileRailOpen(false)}
            />
          </aside>
        </div>
      )}

      {/* Main Conversation Column */}
      <div className="flex min-w-0 flex-1 flex-col bg-[var(--surface)]">
        {/* Compact 40px Single-line Breadcrumb Header */}
        {!listFirst && <header className="flex h-[40px] shrink-0 items-center justify-between gap-2 border-b border-[var(--border)] bg-[var(--surface)] px-3.5 max-md:px-2.5">
          <div className="flex min-w-0 flex-1 items-center gap-1.5">
            <IconButton
              label={t`打开对话列表`}
              size="sm"
              className="lg:hidden"
              onClick={() => setMobileRailOpen(true)}
              icon={<Menu className="size-4" strokeWidth={1.75} />}
            />
            {sess && sessNodeName && (
              <>
                <span className="hidden shrink-0 items-center gap-1.5 rounded-md border border-[var(--hairline)] bg-[var(--fill)] px-1.5 py-[2px] font-mono text-[11px] text-[var(--ink-2)] sm:inline-flex">
                  <ExecutorLogo executor={sess.Harness} size="xs" variant="glyph" />
                  <span className="max-w-[190px] truncate">
                    {sessNodeName}
                  </span>
                </span>
                <span className="hidden shrink-0 text-[12px] text-[var(--ink-3)] sm:inline">/</span>
              </>
            )}
            <h1 className="m-0 min-w-0 truncate text-[13px] font-semibold tracking-tight text-[var(--ink)]">
              {headerTitle}
            </h1>
            {showsChanges && sess && !diffTabOpen && (
              <button
                type="button"
                onClick={() => handleOpenDiff()}
                className="inline-flex h-[20px] shrink-0 items-center gap-1 rounded-[5px] bg-[var(--fill)] px-1.5 font-mono text-[11px] tabular-nums transition-colors hover:bg-[var(--fill-strong)]"
                title={t`打开代码改动标签页`}
              >
                {diffTotals ? (
                  <>
                    <span className="text-[var(--success-fg)]">+{diffTotals.added}</span>
                    <span className="text-[var(--danger-fg)]">-{diffTotals.removed}</span>
                  </>
                ) : (
                  <span className="text-[var(--ink-2)]">{t`代码改动`}</span>
                )}
              </button>
            )}
          </div>

          <div className="flex shrink-0 items-center gap-0.5">
            {detailQ.data?.thread && <ThreadMission key={detailQ.data.thread.ID} thread={detailQ.data.thread} />}
            <Tooltip content={t`新建对话`} side="bottom">
              <IconButton
                label={t`新建对话`}
                size="sm"
                className="lg:hidden"
                onClick={handleNewChat}
                icon={<Plus className="size-4" strokeWidth={1.75} />}
              />
            </Tooltip>
            {canStop && (
              <Tooltip content={t`中断执行`} side="bottom">
                <IconButton
                  label={t`中断执行`}
                  size="sm"
                  disabled={!!stopNote}
                  onClick={() => interruptMut.mutate(activeId!)}
                  icon={<Square className="size-3.5" strokeWidth={1.75} />}
                />
              </Tooltip>
            )}
            <Tooltip content={t`辅助信息与工程详情`} side="bottom">
              <IconButton
                label={t`辅助信息与工程详情`}
                size="sm"
                onClick={() => {
                  setPaneFilePath(undefined);
                  setPaneTab("sources");
                  setPaneConfirm(null);
                  setPaneOpen((v) => !v);
                }}
                icon={<PanelRight className="size-4" strokeWidth={1.75} />}
              />
            </Tooltip>
          </div>
        </header>}

        {replyID && <div className="flex items-center justify-between gap-2 bg-[var(--working-soft)] px-4 py-2 text-[12px]">
          <span>{replyLoaded?t`正在看这条消息前后的对话`:detailQ.isLoading?t`正在打开这条消息…`:t`没有找到这条消息`}</span>
          <button className="text-[var(--working-fg)]" onClick={()=>navigate("/c/"+activeId)}>{t`返回最新对话`}</button>
        </div>}
        {/* On-demand Main Area Tab Bar (only Chat + optional Diff, zero telemetry report tab) */}
        {(diffTabOpen || showsChanges) && (
          <div
            role="tablist"
            aria-label={t`主区视图标签`}
            data-main-tabbar
            className="flex h-[34px] shrink-0 items-center gap-1 overflow-x-auto border-b border-[var(--border)] bg-[var(--surface)] px-3"
          >
            <button
              type="button"
              role="tab"
              aria-selected={mainTab === "chat"}
              onClick={() => setMainTab("chat")}
              className={`inline-flex h-[26px] shrink-0 items-center gap-1.5 whitespace-nowrap rounded-[6px] px-2.5 text-[12px] transition-colors ${
                mainTab === "chat"
                  ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                  : "text-[var(--ink-3)] hover:bg-[var(--fill)] hover:text-[var(--ink-2)]"
              }`}
            >
              <MessagesSquare className="size-3.5 shrink-0" strokeWidth={1.75} />
              <span>{t`对话`}</span>
              {mainTab === "diff" && asked.length > 0 && <Badge size="sm" tone="warning">{t`等你批准`}</Badge>}
            </button>

            {diffTabOpen && (
              <div
                className={`inline-flex h-[26px] shrink-0 items-center gap-1 rounded-[6px] pl-2.5 pr-1 text-[12px] transition-colors ${
                  mainTab === "diff"
                    ? "bg-[var(--fill-strong)] font-medium text-[var(--ink)]"
                    : "text-[var(--ink-3)] hover:bg-[var(--fill)] hover:text-[var(--ink-2)]"
                }`}
              >
                <button
                  type="button"
                  role="tab"
                  aria-selected={mainTab === "diff"}
                  data-tab-diff
                  onClick={() => {
                    setPaneConfirm(null);
                    setPaneCopy(null);
                    setMainTab("diff");
                  }}
                  className="inline-flex items-center gap-1.5 whitespace-nowrap"
                >
                  <FileDiff className="size-3.5 shrink-0" strokeWidth={1.75} />
                  <span>{t`代码改动`}</span>
                  {diffTotals && (
                    <span className="inline-flex items-center gap-1 font-mono text-[10.5px] tabular-nums">
                      <span className="text-[var(--success-fg)]">+{diffTotals.added}</span>
                      <span className="text-[var(--danger-fg)]">-{diffTotals.removed}</span>
                    </span>
                  )}
                </button>
                <button
                  type="button"
                  aria-label={t`关闭代码改动标签`}
                  onClick={() => {
                    setDiffTabOpen(false);
                    setDiffTabDismissed(true);
                    if (mainTab === "diff") setMainTab("chat");
                  }}
                  className="inline-flex size-4 items-center justify-center rounded text-[var(--ink-3)] hover:bg-[var(--fill-strong)] hover:text-[var(--ink)]"
                >
                  <X className="size-3" strokeWidth={1.75} />
                </button>
              </div>
            )}

            {!diffTabOpen && (
              <Tooltip content={t`重新打开代码改动`} side="bottom">
                <button
                  type="button"
                  aria-label={t`打开代码改动标签`}
                  onClick={() => handleOpenDiff()}
                  className="inline-flex size-6 shrink-0 items-center justify-center rounded-[6px] text-[var(--ink-3)] transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink)]"
                >
                  <Plus className="size-3.5" strokeWidth={1.75} />
                </button>
              </Tooltip>
            )}
          </div>
        )}

        {mainTab === "diff" && diffTabOpen ? (
          <WorktreeDrawer
            open
            mode="tab"
            onClose={() => {
              setDiffTabOpen(false);
              setDiffTabDismissed(true);
              setMainTab("chat");
            }}
            session={sess && paneCopy ? { ...sess, ID: paneCopy.session_id, NodeID: paneCopy.node_id, CWD: paneCopy.cwd, WorktreePath: paneCopy.worktree_path } : sess}
            workDir={detailQ.data?.work_dir}
            nodeName={paneCopy?.node_name ?? sessNodeName}
            threadId={activeId}
            busy={canStop}
            toolRuns={allTraceRuns}
            messages={msgs}
            initialTab="diff"
            initialFilePath={paneFilePath}
            initialConfirm={paneConfirm}
          />
        ) : (
        <>
        {listFirst ? (
          <div className="min-h-0 flex-1">
            <ThreadListRail isPage activeDiffTotals={null} onNewChat={handleNewChat} onDetachThread={handleDetach} />
          </div>
        ) : (
        <>
        {/* Scroll viewport wrapper so floating scroll-down button sits STRICTLY above composer */}
        <div className="relative flex min-h-0 flex-1 flex-col">
          <div
            ref={streamRef}
            onScroll={handleStreamScroll}
            className="flex-1 overflow-y-auto overflow-x-hidden px-5 py-7 max-md:px-3.5 max-md:py-4"
          >
            <div className="mx-auto flex max-w-[740px] flex-col gap-6 pb-16">
              {!activeId ? (
                <div className="flex flex-col items-center justify-center py-16 text-center">
                  <h2 className="m-0 text-[18px] font-semibold tracking-tight text-[var(--ink)]">{t`想推进什么任务？`}</h2>
                  <p className="mt-2 max-w-[440px] text-[13px] leading-relaxed text-[var(--ink-2)]">{t`直接提问、粘贴截图或拖入文件即可开始；仅在需要改代码或运行命令时，按需在下方绑定目录或换一档权限。`}</p>
                </div>
              ) : detailQ.isError && !detailQ.data ? (
                <div role="alert" className="flex items-center gap-3 text-[13px] text-[var(--danger-fg)]">{t`对话加载失败，请检查链接或重试。`}<Button size="sm" variant="secondary" onClick={() => void detailQ.refetch()}>{t`重试`}</Button>
                </div>
              ) : detailQ.isLoading ? (
                <div className="flex items-center gap-2 text-[13px] text-[var(--ink-3)]">
                  <Spinner size={14} />{" "}{t`加载对话…`}</div>
              ) : (
                <>
                  {detailQ.data?.came_from && (
                    <Link href={"/c/" + detailQ.data.came_from.id} data-came-from className="self-start text-[12px] text-[var(--ink-3)] underline-offset-2 hover:text-[var(--ink)] hover:underline">
                      {t`从「${detailQ.data.came_from.title}」开出来的`}
                    </Link>
                  )}

                  {msgs.map((m) => (
                    <Fragment key={m.ID}>
                      {looseRuns.before.has(m.ID) && (
                        <TurnTimeline steps={looseRuns.before.get(m.ID)!} answer="" expanded={expandedGroups}
                          earlier active={stillGoing(looseRuns.before.get(m.ID)!)}
                          held={held} onToggle={toggleGroup} onOpenDiff={handleOpenDiff} />
                      )}
                      <div id={"reply-"+m.ID} className={m.ID===replyID?"flex flex-col gap-2 rounded-lg bg-[var(--working-soft)] p-3":"contents"}>
                        {m.ID===replyID&&<span className="text-[12px] text-[var(--working-fg)]">{t`找到的这条`}</span>}
                        {renderMessage(m)}
                      </div>
                    </Fragment>
                  ))}

                  {isOrphan && !past && !lastBreak && brokenOff()}
                  {past && (
                    <button type="button" className="self-center py-2 text-[12px] text-[var(--working-fg)]" onClick={() => navigate("/c/" + activeId)}>{t`后面还有更新的消息，返回最新对话`}</button>
                  )}
                  <TurnOf value={sess?.ID ?? ""}>
                  {!past && (isRunning || held || liveDraft || looseRuns.tail.length > 0) && (
                    <TurnTimeline steps={looseRuns.tail} answer={liveDraft} expanded={expandedGroups}
                      onToggle={toggleGroup} active={atWork} held={held} asking={aprs.length > 0} onOpenDiff={handleOpenDiff}>
                      <StillAtWork since={msgs.filter((m) => m.SenderType === "user").at(-1)?.CreatedAt} steps={looseRuns.tail} answer={liveDraft} activity={activity} onAgain={canStop && !stopNote && !sending && !composerBlockedByDetach ? askAgain : undefined} />
                    </TurnTimeline>
                  )}
                  </TurnOf>

                  {!past && handover && (
                    <HandoverCard key={"handover-" + activeId} id={activeId!} list={handover} repeated={!!coverageInReply}
                      stopping={!!stopNote} onStop={() => interruptMut.mutate(activeId!)} onError={setErrMsg} />
                  )}
                  {!past && <MeetPanel thread={activeId} />}
                  {!past && <ThreadProgress key={activeId} id={detailQ.data?.thread.MissionID} thread={activeId} />}
                  {!past && (
                    <ThreadApprovals
                      key={"approvals " + activeId}
                      approvals={asked}
                      readAt={detailQ.dataUpdatedAt}
                      nodeName={(id) => sessNodeName || id}
                    />
                  )}
                  {waiting.map((w) => (
                    <WaitingMessage key={w.id} words={w} onDropped={() => fillIn(w.text, w.attachments)}>
                      <UserMessageBubble content={w.text} jumpedTo={false} />
                    </WaitingMessage>
                  ))}
                  {isDetached && (
                    <Card className="p-3.5" data-in-terminal>
                      <div className="flex flex-wrap items-center justify-between gap-3">
                        <div className="min-w-[240px] flex-1">
                          <div className="flex items-center gap-2 text-[12.5px] font-semibold text-[var(--ink)]">
                            <Terminal className="size-3.5 text-[var(--ink-3)]" strokeWidth={1.75} />
                            <span>{t`这条对话在终端里继续`}</span>
                          </div>
                          {stopping ? (
                            <div role="status" className="mt-1 text-[12px] text-[var(--ink)]">{t`${stopping}停下以后，这里给出终端命令。`}</div>
                          ) : sess?.CLIResumeCmd && (
                            <div className="mt-0.5 truncate font-mono text-[11px] text-[var(--ink-3)]">{sess.CLIResumeCmd}</div>
                          )}
                          <div className="mt-1 text-[12px] text-[var(--ink-2)]">{t`终端里说的不会显示在这里。要回来说，先退出终端里的程序，再交还给 Alex：它从同一份记录往下接，终端里说过的它也知道。`}</div>
                        </div>
                        <div className="flex gap-2">
                          <Button size="sm" loading={handBackMut.isPending} onClick={() => sess && handBackMut.mutate(sess.ID)}>{t`交还给 Alex`}</Button>
                          <Button variant="secondary" size="sm" onClick={() => setForceNewOnDetached(true)}>
                            {forceNewOnDetached ? t`已解锁新会话` : t`强制开启新会话`}
                          </Button>
                        </div>
                      </div>
                    </Card>
                  )}
                </>
              )}
            </div>
          </div>

          {asked.length > 0 && (past || !yesInSight) ? (
            <button
              type="button"
              onClick={toApproval}
              data-to-approval
              className="alex-float-down absolute bottom-3 left-1/2 z-10 inline-flex h-8 -translate-x-1/2 items-center gap-1.5 whitespace-nowrap rounded-full bg-[var(--card)] pl-3 pr-2.5 text-[12.5px] font-medium text-[var(--ink)] pointer-coarse:h-10"
            >
              <Stamp className="size-3.5 text-[var(--attention-fg)]" strokeWidth={1.75} />
              {t`有 ${asked.length} 件等你批准`}
              <ArrowDown className="size-3.5 text-[var(--ink-3)]" strokeWidth={1.75} />
            </button>
          ) : showScrollDown && (
            <button
              type="button"
              onClick={scrollToBottom}
              aria-label={t`滚动到最新消息`}
              className="alex-float-down absolute bottom-3 left-1/2 z-10 inline-flex size-8 -translate-x-1/2 items-center justify-center rounded-full bg-[var(--card)] text-[var(--ink-2)] transition-colors hover:text-[var(--ink)]"
            >
              <ArrowDown className="size-4" strokeWidth={1.75} />
            </button>
          )}
        </div>
        </>
        )}

        {/* Codex Floating Composer Dock (INNER controls + OUTER 11px quiet status bar) */}
        {detailQ.data?.read_only ? (
          <p role="note" data-read-only className="m-0 shrink-0 border-t border-[var(--hairline)] bg-[var(--surface)] px-5 py-3 text-center text-[12.5px] text-[var(--ink-2)]">{detailQ.data.read_only}</p>
        ) : (
        <div className="shrink-0 bg-[var(--surface)] px-5 pb-3 pt-1.5 max-md:border-t max-md:border-[var(--hairline)] max-md:px-3 max-md:pb-2.5">
          <div className="mx-auto flex max-w-[740px] flex-col gap-1.5">
            {/* Where it is the tier from before, it has been said when that was chosen. */}
            {pickedPerm === "bypass" && currentPerm !== "bypass" && !bypassDismissed && popoverOpenCount === 0 && (
              <BypassRiskBanner
                once={!activeId}
                onReset={() => choose({ permission: undefined })}
                onDismiss={() => setBypassDismissed(true)}
              />
            )}
            {turnPerm && currentPerm && (
              <p role="status" data-turn-perm className="m-0 px-1 text-[12px] leading-snug text-[var(--ink-2)]">
                {t`这一轮是「${tierName(turnPerm)}」，这条对话是「${tierName(currentPerm)}」`}
              </p>
            )}
            {permissionActual && (
              <div role="status" data-perm-note className="flex items-start gap-1.5 px-1 text-[12px] leading-snug text-[var(--ink-2)]">
                <AlertTriangle className="mt-[2px] size-3.5 shrink-0 text-[var(--attention-fg)]" strokeWidth={1.75} />
                <span className="min-w-0">{permissionActual.note}</span>
              </div>
            )}

            {sess && detailQ.data?.copies?.map((copy) => (
              <CopyNotice
                key={copy.worktree_path}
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

            <Unheard lost={lost.others} slowly again={composerBlockedByDetach ? undefined : send} />
            <div
              className="alex-composer-card flex flex-col gap-2 rounded-[14px] bg-[var(--card)] px-3 pb-2 pt-2.5"
              data-bypass={permissionMode === "bypass" ? "true" : undefined}
            >
              {jump?.offer && jump.offer.harness !== runs.harness && (
                <OfferedExecutor
                  harness={jump.offer.harness}
                  onTake={() => {
                    const { harness, said } = jump.offer!;
                    choose({ harness, model: "", effort: "" });
                    setDraft((typed) => typed || said);
                    navigate(`/c/${activeId}`, { replace: true, state: null });
                  }}
                  onDrop={() => navigate(`/c/${activeId}`, { replace: true, state: null })}
                />
              )}

              {willHandoff && (
                <div className="rounded-md bg-[var(--fill)] px-2.5 py-1 text-[11.5px] text-[var(--ink-2)]">{t`配置已变更，发送后将开启新会话并继承工作状态`}</div>
              )}

              <PendingAttachmentChips items={pendingFiles} onRemove={(it) => removeFiles([it])} />

              <div className="flex items-start gap-1.5">
                <div className="min-w-0 flex-1">
                  <TextArea
                    ref={inputRef}
                    value={draft}
                    onChange={(e) => setDraft(e.target.value)}
                    onPaste={handlePaste}
                    disabled={composerBlockedByDetach || threadUnavailable}
                    placeholder={
                      noOnlineNodes && !canStop
                        ? t`设备没连上，话照样写，连上就发…`
                        : composerBlockedByDetach
                          ? t`先点「交还给 Alex」，再在这里说`
                          : canStop && !turnOn
                            ? t`接着说，不用等这些做完…`
                          : canStop
                            ? asked.length > 0
                              ? detailQ.data?.hears_now
                                ? t`它在等你批准，改了主意就直接说…`
                                : t`它在等你批准，现在说的要等你点过以后才送到…`
                              : detailQ.data?.hears_now
                                ? t`接着说，它马上就能听到…`
                                : t`接着说，等它做完这一轮就交给它…`
                            : activeId
                              ? t`继续对话，或拖入/粘贴图片与文件…`
                              : t`描述任务，或拖入/粘贴图片与文件…`
                    }
                    minRows={composerExpanded ? 5 : 1}
                    maxRows={composerExpanded ? 12 : 5}
                    onKeyDown={sendOnEnter(() => send())}
                  />
                </div>
                <Tooltip content={composerExpanded ? t`收起输入框高度` : t`展开输入框高度`} side="left">
                  <button
                    type="button"
                    aria-label={composerExpanded ? t`收起输入框高度` : t`展开输入框高度`}
                    onClick={() => setComposerExpanded((v) => !v)}
                    className="mt-0.5 inline-flex size-6 shrink-0 items-center justify-center rounded-md text-[var(--ink-3)] transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink)]"
                  >
                    {composerExpanded ? (
                      <Minimize2 className="size-3.5" strokeWidth={1.75} />
                    ) : (
                      <Maximize2 className="size-3.5" strokeWidth={1.75} />
                    )}
                  </button>
                </Tooltip>
              </div>

              <div className="flex flex-nowrap items-end justify-between gap-2">
                <div className="flex min-w-0 flex-1 flex-wrap items-center gap-0.5">
                  <input
                    ref={fileInputRef}
                    type="file"
                    multiple
                    className="hidden"
                    onChange={(e) => {
                      if (e.target.files) queueFiles(e.target.files);
                      e.target.value = "";
                    }}
                  />
                  <Tooltip content={t`添加附件（支持拖拽与粘贴截图）`} side="top">
                    <button
                      type="button"
                      disabled={composerBlockedByDetach || threadUnavailable}
                      onClick={() => fileInputRef.current?.click()}
                      aria-label={t`添加附件`}
                      className="inline-flex size-7 shrink-0 items-center justify-center rounded-[7px] text-[var(--ink-2)] transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink)] disabled:opacity-45"
                    >
                      <Plus className="size-4" strokeWidth={1.75} />
                    </button>
                  </Tooltip>

                  <ModelNodePopover
                    tiers={usable}
                    nodes={nodes}
                    selectedTierId={selectedTierId}
                    onTierChange={(tier) => choose({ tier })}
                    override={override}
                    onOverrideChange={choose}
                    now={stays ? running : undefined}
                    onOpenChange={trackPopOpen}
                  />

                  <PermissionModePicker
                    value={permissionMode}
                    actual={permissionActual}
                    onChange={(next) => {
                      choose({ permission: activeId && next === currentPerm ? undefined : next });
                      setBypassDismissed(false);
                    }}
                    runs={runs}
                    scope={activeId ? t`只改这条对话，发出下一句时生效。选得更宽，它的目标和还没到点的等待也一起放宽` : t`新对话以后都用它，「完全放开」只管第一句`}
                    popoverSide="top"
                    onOpenChange={trackPopOpen}
                  />
                  <SendHint />
                </div>

                <div className="flex shrink-0 items-center gap-1.5">
                  <ContextUsageRing
                    usage={sessionUsage}
                    onNavigateTelemetry={() => navigate("/telemetry")}
                    onOpenChange={trackPopOpen}
                  />

                  {canStop && (
                    <button
                      type="button"
                      aria-label={t`停止执行`}
                      disabled={!!stopNote}
                      onClick={() => interruptMut.mutate(activeId!)}
                      className="inline-flex size-[30px] shrink-0 items-center justify-center rounded-full bg-[var(--primary)] text-[var(--on-primary)] transition-transform hover:opacity-90 active:scale-95 disabled:opacity-35"
                    >
                      <Square className="size-3" strokeWidth={1.75} fill="currentColor" />
                    </button>
                  )}
                  {(!canStop || draft.trim() || uploadedAssetIds.length > 0) && (
                    <button
                      type="button"
                      aria-label={t`发送消息`}
                      disabled={!canSend}
                      onClick={() => send()}
                      className="inline-flex size-[30px] shrink-0 items-center justify-center rounded-full bg-[var(--primary)] text-[var(--on-primary)] transition-transform hover:opacity-90 active:scale-95 disabled:opacity-35"
                    >
                      <ArrowUp className="size-4" strokeWidth={1.75} />
                    </button>
                  )}
                </div>
              </div>

              {stopNote && !stopping && <div role="status" className="text-[12px] text-[var(--ink-2)]">{stopNote}</div>}
              {wrong && <div role="alert" className="text-[12px] text-[var(--danger-fg)]">{wrong}</div>}
            </div>

            {/* Quiet 11px OUTER Status Bar */}
            <div
              data-composer-meta
              className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 px-1 text-[11px] text-[var(--ink-3)]"
            >
              <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
                {(sessNodeName || override.node) && (
                  <span className="inline-flex items-center gap-1 whitespace-nowrap">
                    <Monitor className="size-3 shrink-0" strokeWidth={1.75} />
                    <span>{sessNodeName || override.node}</span>
                  </span>
                )}
                <WorkdirPicker
                  cwd={cwd}
                  workDir={cwd === "." ? detailQ.data?.work_dir : ""}
                  onCwdChange={(next, device) => choose({
                    cwd: next,
                    // The directory brings its device along, and takes it away again.
                    ...(!sess && (device ? { node: device, cwdNode: device } : !next && override.node === choice.cwdNode && { node: "", cwdNode: "" })),
                  })}
                  writeIntent={writeIntent}
                  onWriteIntentChange={setWriteIntent}
                  nodeName={sessNodeName || override.node}
                  settled={!!sess}
                  inCopy={inCopy && choice.cwd === undefined}
                  popoverSide="top"
                  compact
                  onOpenChange={trackPopOpen}
                />
              </div>

              <div className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                {sessionUsage && sessionUsage.turns > 0 && (
                  <button
                    type="button"
                    onClick={() => navigate("/telemetry")}
                    title={t`查看可观测`}
                    className="inline-flex items-center gap-1 whitespace-nowrap rounded px-1 py-0.5 font-mono text-[11px] tabular-nums text-[var(--ink-3)] transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink-2)]"
                  >
                    <span>{formatTokens(sessionUsage.total_tokens)} tok</span>
                    <span className="opacity-50">·</span>
                    <span>{t`缓存 ${Math.round(sessionUsage.cache_hit_rate * 100)}%`}</span>
                    {sessionUsage.cost_usd > 0 && (
                      <>
                        <span className="opacity-50">·</span>
                        <span>{t`估 $${sessionUsage.cost_usd.toFixed(2)}`}</span>
                      </>
                    )}
                  </button>
                )}
                {sess && !isDetached && (
                  <button
                    type="button"
                    disabled={detachMut.isPending}
                    onClick={() => detachMut.mutate(activeId!)}
                    className="inline-flex items-center gap-1 whitespace-nowrap rounded px-1 py-0.5 text-[11px] text-[var(--ink-3)] transition-colors hover:bg-[var(--fill)] hover:text-[var(--ink-2)] disabled:opacity-45"
                  >
                    <Terminal className="size-3 shrink-0" strokeWidth={1.75} />
                    <span>{t`终端接管`}</span>
                  </button>
                )}
              </div>
            </div>
          </div>
        </div>
        )}
        </>
        )}
      </div>

      {/* Desktop Right Split Pane (slide-over on <lg mobile) */}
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
        initialTab={paneTab}
        initialFilePath={paneFilePath}
        initialConfirm={paneConfirm}
      />
    </div>
  );
}
