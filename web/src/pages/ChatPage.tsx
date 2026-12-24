import { t } from "@lingui/core/macro";
import { useWorkStatus } from "@/lib/workStatus";
import { threadActivity } from "@/components/chat/threadActivity";
import {ThreadProgress} from "./ProgressPage";
import { ThreadMission } from "@/components/MissionActions";
import { useMutation, useMutationState, useQuery, useQueryClient } from "@tanstack/react-query";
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
  type ClipboardEvent,
  type DragEvent,
  type SetStateAction,
} from "react";
import { deviceBack, Going, SendHint, sendDraft, sendOnEnter, takeBack, TakenBack, tierToSend, useTextDraft } from "@/lib/composer";
import { useDraftById } from "@/lib/useDraftById";
import { useFailure } from "@/lib/useFailure";
import { useLocation, useParams, useSearch } from "wouter";
import { useHistoryState } from "wouter/use-browser-location";
import {
  api,
  type MessageAttachment,
  type MessageInfo,
  type PermissionMode,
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
import { StoppedNotice } from "@/components/chat/StoppedNotice";
import { WaitingMessage, WordsButton } from "@/components/chat/WaitingMessage";
import { FoldedText } from "@/components/chat/FoldedText";
import { scrollToMessage } from "@/components/chat/scrollToMessage";
import { useChatStream } from "@/components/chat/useChatStream";
import { MarkdownMessage, WrappableCodeBlock } from "@/components/chat/MarkdownMessage";
import {
  isSafeInlineImage,
  MessageAttachments,
  PendingAttachmentChips,
  type PendingAttachment,
} from "@/components/chat/MediaAttachments";
import { ContextUsageRing } from "@/components/chat/ContextUsageRing";
import { ModelNodePopover } from "@/components/chat/ModelNodePopover";
import { BypassRiskBanner, PermissionModePicker } from "@/components/chat/PermissionModePicker";
import { tierName } from "@/lib/permission";
import { ThreadListRail } from "@/components/chat/ThreadListRail";
import { ApprovalContent, ApprovalFlags, approvalDeadline, rawRequest } from "@/components/approvals/ApprovalContent";
import { WorkdirPicker } from "@/components/chat/WorkdirPicker";
import { BrokenOff } from "@/components/chat/BrokenOff";
import { WorktreeDrawer, type PaneTab } from "@/components/chat/WorktreeDrawer";
import { formatTokens, tiersIn, whoRuns } from "@/components/models/modelUtils";
import {
  EMPTY_OVERRIDE,
  hasComposerOverride,
  type ComposerOverride,
} from "@/components/TierComposerBar";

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

const SENDING = { mutationKey: ["send", "chat"] };
interface Sending {
  id: string;
  at: string;
  words: string;
  files: PendingAttachment[];
  /** What was picked with these words, if anything was. */
  tier: PermissionMode | null;
  /** 发的时候一台设备都没连上，也没有哪一轮在做。有一轮在做时，总台会替本人把话留着。 */
  held: boolean;
  setDraft: (next: SetStateAction<string>) => void;
  setPendingFiles: (next: SetStateAction<PendingAttachment[]>) => void;
}

export function ChatPage() {
  const { threadId } = useParams<{ threadId?: string }>();
  const [, navigate] = useLocation();
  const qc = useQueryClient();

  const [paneOpen, setPaneOpen] = useState(false);
  const [paneTab, setPaneTab] = useState<PaneTab>("diff");
  const [paneFilePath, setPaneFilePath] = useState<string | undefined>(undefined);
  const [paneConfirm, setPaneConfirm] = useState<"merge" | "clean" | null>(null);
  const [mainTab, setMainTab] = useState<"chat" | "diff">("chat");
  const [diffTabOpen, setDiffTabOpen] = useState(false);
  const [diffTabDismissed, setDiffTabDismissed] = useState(false);
  const [composerExpanded, setComposerExpanded] = useState(false);
  const [bypassDismissed, setBypassDismissed] = useState(false);
  const [mobileRailOpen, setMobileRailOpen] = useState(false);
  const draftId = threadId ?? "new";
  const [draft, setDraft] = useTextDraft(draftId);
  const [selectedTierId, setSelectedTierId] = useState("");
  const [tierDirty, setTierDirty] = useState(false);
  const [override, setOverride] = useState<ComposerOverride>(EMPTY_OVERRIDE);
  const [cwd, setCwd] = useState("");
  const [cwdDirty, setCwdDirty] = useState(false);
  const [cwdNode, setCwdNode] = useState("");
  const [writeIntent, setWriteIntent] = useState(false);
  const [pickedPerm, setPickedPerm] = useState<PermissionMode | null>(null);
  const [popoverOpenCount, setPopoverOpenCount] = useState(0);
  const [forceNewOnDetached, setForceNewOnDetached] = useState(false);
  const [errMsg, setErrMsg] = useFailure();
  const [showScrollDown, setShowScrollDown] = useState(false);

  // Multimedia upload state
  const [pendingFiles, setPendingFiles] = useDraftById<PendingAttachment[]>(threadId, []);
  const previews = useRef(new Set<string>());
  const [dragActive, setDragActive] = useState(false);
  const dragDepthRef = useRef(0);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const inputRef = useRef<HTMLTextAreaElement | null>(null);
  const streamRef = useRef<HTMLDivElement | null>(null);

  const followTail = useRef(true);
  const [expandedGroups, setExpandedGroups] = useState<Record<string, boolean>>({});
  const toggleGroup = (id: string) => setExpandedGroups(prev => ({...prev, [id]: !prev[id]}));

  const threadsQ = useQuery({ queryKey: ["threads"], queryFn: api.threads });
  const nodesQ = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const statusQ = useQuery({ queryKey: ["status"], queryFn: api.status });
  const tiersQ = useQuery({ queryKey: ["tiers"], queryFn: api.tiers });

  const threads = threadsQ.data ?? [];
  const nodes = nodesQ.data ?? [];
  const tiers = tiersQ.data?.tiers ?? [];
  const noOnlineNodes = !!statusQ.data && statusQ.data.nodes_online === 0;

  // True empty new-chat view when visiting /c without a threadId
  const activeId = threadId || undefined;
  const replyID=new URLSearchParams(useSearch()).get("reply")||"";

  const detailQ = useQuery({
    queryKey: ["thread", activeId, replyID],
    queryFn: ({ signal }) => api.threadDetail(activeId!,replyID,signal),
    enabled: !!activeId,
    refetchInterval: (q) => q.state.data?.coverage ? 20000 : false,
  });

  const sess = detailQ.data?.session ?? null;
  const worktree = detailQ.data?.worktree ?? null;
  const undoRefs = detailQ.data?.undo_refs ?? [];
  const sessionUsage = detailQ.data?.session_usage ?? null;

  const diffSummaryQ = useQuery({
    queryKey: ["worktree-diff", sess?.ID],
    queryFn: () => api.worktreeDiff(sess!.ID),
    enabled: !!sess && (!!worktree?.branch || (!!sess.CWD && sess.CWD !== ".")),
    retry: false,
  });
  const showsChanges = !!worktree?.branch || (diffSummaryQ.data?.files.length ?? 0) > 0;
  // What a turn changed is settled when it ends.
  const turnKey = `${sess?.ID}/${sess?.Status}`;
  const seenTurn = useRef(turnKey);
  useEffect(() => {
    const [id] = turnKey.split("/");
    if (seenTurn.current.startsWith(id + "/") && seenTurn.current !== turnKey) void qc.invalidateQueries({ queryKey: ["worktree-diff", id] });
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
    if (selectedTierId || tiers.length === 0) return;
    const def = tiers.find((t) => t.is_default) ?? tiers[0];
    if (def) setSelectedTierId(def.id);
  }, [tiers, selectedTierId]);

  useEffect(() => {
    setOverride(EMPTY_OVERRIDE);
    setTierDirty(false);
    setForceNewOnDetached(false);
    setCwdDirty(false);
    setPickedPerm(null);
    setPaneConfirm(null);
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
    if (!activeId) setCwd("");
  }, [activeId]);

  useEffect(() => {
    if (!sess || !activeId) return;
    if (!cwdDirty) setCwd(sess.CWD || "");
  }, [sess, activeId, cwdDirty]);

  const chosenPerm = statusQ.data && (statusQ.data.runtime_config?.default_permission ?? "auto");
  const currentPerm = activeId ? detailQ.data?.permission_mode : chosenPerm;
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

  useEffect(() => {
    const urls = previews.current;
    return () => {
      for (const url of urls) URL.revokeObjectURL(url);
      urls.clear();
    };
  }, []);

  const releasePreview = (item: PendingAttachment) => {
    if (item.previewUrl && previews.current.delete(item.previewUrl)) URL.revokeObjectURL(item.previewUrl);
  };

  const queueFiles = useCallback((files: FileList | File[]) => {
    const arr = Array.from(files);
    if (arr.length === 0) return;

    for (const file of arr) {
      const localId = `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`;
      const previewUrl = isSafeInlineImage(file.type) ? URL.createObjectURL(file) : undefined;
      if (previewUrl) previews.current.add(previewUrl);
      setPendingFiles((prev) => [
        ...prev,
        { localId, file, previewUrl, uploading: true },
      ]);

      api
        .uploadAsset(file)
        .then((meta) => {
          setPendingFiles((prev) =>
            prev.map((it) =>
              it.localId === localId ? { ...it, assetId: meta.id, uploading: false } : it,
            ),
          );
        })
        .catch((err: unknown) => {
          const msg = err instanceof Error ? err.message : t`上传失败`;
          setPendingFiles((prev) =>
            prev.map((it) =>
              it.localId === localId ? { ...it, uploading: false, error: msg } : it,
            ),
          );
        });
    }
  }, [setPendingFiles]);

  const removePending = (localId: string) => {
    const hit = pendingFiles.find(item => item.localId === localId);
    if (hit) releasePreview(hit);
    setPendingFiles(prev => prev.filter(item => item.localId !== localId));
  };

  /** Words said before go back to where they were typed, below what is there now. */
  const fillIn = (text: string, attachments?: MessageAttachment[] | null) => {
    setDraft((typed) => [typed.trimEnd(), extractDeltaBlock(text).clean].filter(Boolean).join("\n"));
    setPendingFiles((prev) => [...prev, ...(attachments ?? []).filter((a) => !prev.some((p) => p.assetId === a.id))
      .map((a) => ({ localId: a.id, assetId: a.id, uploading: false, previewUrl: isSafeInlineImage(a.content_type) ? a.url : undefined,
        file: { name: a.name, type: a.content_type, size: a.size_bytes } }))]);
    inputRef.current?.focus();
  };

  /** All that a stopped turn was asked. */
  const putBack = (stopped: MessageInfo) => {
    const before = msgs.slice(0, msgs.indexOf(stopped)).reverse();
    const asked = before.slice(before.findIndex((m) => m.SenderType === "user"));
    const answered = asked.findIndex((m) => m.SenderType !== "user");
    const said = asked.slice(0, answered < 0 ? undefined : answered).reverse().filter((m) => !m.Recalled);
    fillIn(said.map((m) => extractDeltaBlock(m.Content).clean).join("\n"), said.flatMap((m) => m.Attachments ?? []));
  };

  const handlePaste = (e: ClipboardEvent<HTMLTextAreaElement>) => {
    const items = e.clipboardData?.items;
    if (!items) return;
    const files: File[] = [];
    for (let i = 0; i < items.length; i++) {
      const item = items[i];
      if (item.kind === "file" && item.type.startsWith("image/")) {
        const f = item.getAsFile();
        if (f) files.push(f);
      }
    }
    if (files.length > 0) {
      e.preventDefault();
      queueFiles(files);
    }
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
    onSuccess: (_res, targetThreadId) => {
      if (targetThreadId === activeId) {
        void qc.invalidateQueries({ queryKey: ["thread", activeId] });
      }
      void qc.invalidateQueries({ queryKey: ["threads"] });
      void qc.invalidateQueries({ queryKey: ["status"] });
    },
    onError: (e: Error) => setErrMsg(e),
  });

  const uploadedAssetIds = useMemo(
    () => pendingFiles.map((f) => f.assetId).filter((id): id is string => Boolean(id)),
    [pendingFiles],
  );
  const attachmentsReady = pendingFiles.every(f => !f.uploading && !f.error && f.assetId);
  const threadUnavailable = !!activeId && !detailQ.data;

  const arrived = (thread: string, sent: Sending) => {
    const reread = qc.invalidateQueries({ queryKey: ["thread", thread] });
    void qc.invalidateQueries({ queryKey: ["threads"] });
    void qc.invalidateQueries({ queryKey: ["status"] });
    sent.setDraft(current => current === sent.words ? "" : current);
    sent.files.forEach(releasePreview);
    sent.setPendingFiles(items => items.filter(item => !sent.files.includes(item)));
    if (window.location.pathname !== sent.at) return;
    setErrMsg(null);
    setForceNewOnDetached(false);
    setOverride(EMPTY_OVERRIDE);
    setTierDirty(false);
    setCwdDirty(false);
    // Not before the conversation has it, or the old one would show for a moment.
    void reread.then(() => setPickedPerm((now) => (now === sent.tier ? null : now)));
    if (replyID || sent.at !== `/c/${thread}`) navigate(`/c/${thread}`);
  };
  const sendMut = useMutation({
    ...SENDING,
    mutationFn: (sent: Sending) => {
      const overridden = hasComposerOverride(override);
      const uploaded = sent.files.map((f) => f.assetId).filter((id): id is string => Boolean(id));
      const said = {
        thread_id: activeId,
        prompt: sent.words.trim() || t`请查看附件内容并给出分析。`,
        asset_ids: uploaded.length > 0 ? uploaded : undefined,
        cwd: cwd.trim() || undefined,
        permission_mode: sent.tier ?? undefined,
        write_intent: writeIntent || undefined,
      };
      const late = ({ thread_id }: { thread_id: string }) => arrived(thread_id, sent);
      const device = sent.held ? deviceBack(qc, sent.id) : undefined;

      if (activeId && sess && !overridden && !tierDirty && !forceNewOnDetached) {
        return sendDraft(sent.id, uploaded, (external_msg_id) => api.sendChat({
          ...said,
          external_msg_id,
          node: nodes.find((n) => n.ID === sess.NodeID)?.Name || undefined,
          harness: sess.Harness || undefined,
          model: sess.Model || "default",
          effort: sess.Effort || "default",
        }), late, device);
      }
      const tier = tierToSend(qc, selectedTierId);
      return sendDraft(sent.id, uploaded, async (external_msg_id) => api.sendChat({
        ...said,
        external_msg_id,
        tier: await tier,
        node: overridden && override.node ? override.node : undefined,
        harness: overridden && override.harness ? override.harness : undefined,
        model: overridden && override.model ? override.model : undefined,
        effort: overridden && override.effort ? override.effort : undefined,
        force_new_session: forceNewOnDetached || undefined,
      }), late, Promise.all([tier, device]));
    },
    onSuccess: (res, sent) => arrived(res.thread_id, sent),
    onError: (e: Error, sent) => {
      setErrMsg(e instanceof TakenBack ? null : e);
      // 等设备时输入框是空的，那会儿写的接在拿回来的这句下面。
      if (sent.held) sent.setDraft(current => current === sent.words ? current : [sent.words, current].filter(Boolean).join("\n"));
    },
  });

  const interruptMut = useMutation({
    mutationFn: api.interruptThread,
    onMutate: () => setErrMsg(null),
    onError: (e: Error, id) => id === activeId && setErrMsg(e),
    onSettled: (_res, _err, id) => qc.invalidateQueries({ queryKey: ["thread", id] }),
  });
  const canStop = ["starting", "queued", "running", "waiting_approval"].includes(
    detailQ.data?.thread.Status ?? "",
  );
  const stopNote =
    interruptMut.isPending && interruptMut.variables === activeId
      ? t`正在停止。`
      : detailQ.data?.stop_note;
  const where = detailQ.data?.where;
  const held = where && where.state !== "running" ? where.text : "";

  const resolveMut = useMutation({
    mutationFn: ({ id, approved }: { id: string; approved: boolean }) =>
      api.resolveApproval(id, approved),
    onSettled: () => { // a refusal means that the card is out of date
      void qc.invalidateQueries({ queryKey: ["thread", activeId] });
      void qc.invalidateQueries({ queryKey: ["approvals"] });
      void qc.invalidateQueries({ queryKey: ["status"] });
    },
    onError: (e: Error) => setErrMsg(e),
  });

  const msgs = detailQ.data?.messages ?? [];
  const coverage = detailQ.data?.coverage;
  const lastMessage = msgs.at(-1);
  // When a direct status reply already contains the current checklist,
  // show it just once. The live card returns as soon as a result changes.
  const coverageInReply = coverage && lastMessage?.SenderType === "assistant" &&
    lastMessage.Content.endsWith(coverage.slice(coverage.indexOf("\n\n")));
  const replyLoaded=!!replyID&&msgs.some(m=>m.ID===replyID);
  const jump=useHistoryState<{words?:string[]}|null>();
  useEffect(()=>setMainTab("chat"),[replyID,jump]);
  useEffect(()=>{
    if(!replyLoaded||mainTab!=="chat")return;
    const id=requestAnimationFrame(()=>{
      const found=document.getElementById("reply-"+replyID);
      if(found&&streamRef.current)scrollToMessage(streamRef.current,found,jump?.words??[]);
    });
    return ()=>cancelAnimationFrame(id);
  },[replyLoaded,replyID,jump,mainTab]);
  const {liveDraft, liveTools, activityNote} = useChatStream(activeId, detailQ.data, detailQ.dataUpdatedAt);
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
    if (el && followTail.current && !replyID && !el.querySelector(":popover-open:not([role=tooltip])")) el.scrollTop = el.scrollHeight;
  }, [activeId, replyID, msgs.length, waiting.length, liveDraft, looseRuns.tail.length, aprs.length, mainTab]);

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
  const willHandoff =
    !!sess &&
    !!activeId &&
    (tierDirty ||
      (override.harness && override.harness !== sess.Harness) ||
      (override.model && override.model !== (sess.Model || "")) ||
      (override.effort && override.effort !== (sess.Effort || "")));

  const workStatus = useWorkStatus().data;
  const headerTitle = activeId
    ? (detailQ.data?.thread ? threadActivity(detailQ.data.thread, workStatus).title : t`对话`)
    : t`新对话`;

  const [going] = useMutationState({ filters: { ...SENDING, status: "pending" }, select: (m) => m.state.variables as Sending });
  const sending = going !== undefined;
  // 等设备的那句写在输入框上面，框里就空出来。
  const heldHere = going?.held && going.at === window.location.pathname ? going : undefined;
  const canSend =
    !composerBlockedByDetach &&
    !threadUnavailable &&
    attachmentsReady &&
    !sending &&
    (draft.trim().length > 0 || uploadedAssetIds.length > 0);
  // 连按两下时，第二下赶在页面重画之前，canSend 还是旧的，所以发的那一刻再查一次。
  const send = (button?: string) => {
    if (!(button || canSend) || qc.isMutating(SENDING)) return;
    sendMut.mutate({
      id: draftId + (button ?? ""), at: window.location.pathname, words: button ?? draft, files: button ? [] : pendingFiles, tier: pickedPerm,
      held: noOnlineNodes && !canStop, setDraft, setPendingFiles,
    });
  };

  const trackPopOpen = (open: boolean) =>
    setPopoverOpenCount((c) => Math.max(0, c + (open ? 1 : -1)));

  const handleOpenDiff = useCallback((path?: string) => {
    setPaneFilePath(path);
    setDiffTabDismissed(false);
    setDiffTabOpen(true);
    setMainTab("diff");
  }, []);

  const handleNewChat = useCallback(() => {
    setErrMsg(null);
    setMobileRailOpen(false);
    if (threadId) navigate("/c");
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
  const brokenOff = (told?: MessageInfo) => (
    <BrokenOff told={told} wrote={!!msgs.filter((m) => m.SenderType !== "system").at(-1)?.Unfinished}
      onGoOn={sending || composerBlockedByDetach ? undefined : () => send(t`继续`)} onNew={handleNewChat} />
  );

  const renderMessage = (m: MessageInfo) => {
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
      if (tellsOfBreak(m)) {
        return (
          <div
            key={m.ID}
            data-historical-interrupt
            className="flex items-center gap-3 py-1 text-[11.5px] text-[var(--ink-3)]"
          >
            <span className="h-px flex-1 bg-[var(--hairline)]" />
            <span>{t`上一轮没做完就断了`}</span>
            <span className="h-px flex-1 bg-[var(--hairline)]" />
          </div>
        );
      }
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
              {sanitizeDisplayText(m.Content)}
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
          <span className="font-medium text-[var(--ink-2)]">{senderLabel}</span>
          {m.Content && (
            <div className="ml-auto opacity-0 transition-opacity group-hover:opacity-100 focus-within:opacity-100 max-md:opacity-100">
              <AssistantCopyButton text={m.Content} />
            </div>
          )}
        </div>

        <TurnTimeline steps={stepRuns} answer={m.Content} expanded={expandedGroups}
          earlier active={stillGoing(stepRuns)} held={held} onToggle={toggleGroup} onOpenDiff={handleOpenDiff} />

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
            <div className="text-[14px] font-medium">{t`松开以上传图片、音视频或文件`}</div>
            <div className="text-[12px] text-[var(--ink-3)]">{t`支持 PNG / JPG / WebP / GIF / Audio / Video / PDF`}</div>
          </div>
        </div>
      )}

      {/* Level-2 Quiet Codex Thread Rail (260px, desktop >=1024px) */}
      <aside className="hidden w-[260px] shrink-0 flex-col border-r border-[var(--border)] bg-[var(--surface-l2)] lg:flex">
        <ThreadListRail
          threads={threads}
          activeId={activeId}
          activeDiffTotals={diffTotals}
          onNewChat={handleNewChat}
          onDetachThread={handleDetach}
        />
      </aside>

      {/* Mobile / Tablet Thread Rail Slide-over (<1024px) */}
      {mobileRailOpen && (
        <div
          className="fixed inset-0 z-50 flex bg-black/25 lg:hidden"
          onClick={(e) => {
            if (e.target === e.currentTarget) setMobileRailOpen(false);
          }}
        >
          <aside className="h-full w-[280px] max-w-[85%] border-r border-[var(--border)] bg-[var(--surface-l2)]">
            <ThreadListRail
              threads={threads}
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
        <header className="flex h-[40px] shrink-0 items-center justify-between gap-2 border-b border-[var(--border)] bg-[var(--surface)] px-3.5 max-md:px-2.5">
          <div className="flex min-w-0 flex-1 items-center gap-1.5">
            <IconButton
              label={t`打开会话列表`}
              size="sm"
              className="lg:hidden"
              onClick={() => setMobileRailOpen(true)}
              icon={<Menu className="size-4" strokeWidth={1.75} />}
            />
            {sess && (worktree?.branch || sessNodeName) && (
              <>
                <span className="hidden shrink-0 items-center gap-1.5 rounded-md border border-[var(--hairline)] bg-[var(--fill)] px-1.5 py-[2px] font-mono text-[11px] text-[var(--ink-2)] sm:inline-flex">
                  <ExecutorLogo executor={sess.Harness} size="xs" variant="glyph" />
                  <span className="max-w-[190px] truncate">
                    {[sessNodeName, worktree?.branch].filter(Boolean).join(" · ")}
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
                  setPaneTab(worktree ? "sources" : "sources");
                  setPaneConfirm(null);
                  setPaneOpen((v) => !v);
                }}
                icon={<PanelRight className="size-4" strokeWidth={1.75} />}
              />
            </Tooltip>
          </div>
        </header>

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
                  onClick={() => setMainTab("diff")}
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
            session={sess}
            nodeName={sessNodeName}
            threadId={activeId}
            worktree={worktree}
            toolRuns={allTraceRuns}
            messages={msgs}
            undoRefs={undoRefs}
            initialTab="diff"
            initialFilePath={paneFilePath}
          />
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
                  {isDetached && (
                    <Card className="p-3.5">
                      <div className="flex flex-wrap items-center justify-between gap-3 text-[12.5px]">
                        <div className="min-w-0 flex-1">
                          <div className="flex items-center gap-2 font-semibold text-[var(--ink)]">
                            <Terminal className="size-3.5 text-[var(--ink-3)]" strokeWidth={1.75} />
                            <span>{t`这条对话转到终端里继续了`}</span>
                          </div>
                          <div className="mt-0.5 truncate font-mono text-[11px] text-[var(--ink-3)]">
                            {sess?.CLIResumeCmd || t`Alex 不再往里写，免得盖掉终端里做的。`}
                          </div>
                        </div>
                        <Button
                          variant="secondary"
                          size="sm"
                          onClick={() => setForceNewOnDetached(true)}
                        >
                          {forceNewOnDetached ? t`已解锁新会话` : t`强制开启新会话`}
                        </Button>
                      </div>
                    </Card>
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
                  {!past && (isRunning || held || liveDraft || looseRuns.tail.length > 0) && (
                    <TurnTimeline steps={looseRuns.tail} answer={liveDraft} expanded={expandedGroups}
                      onToggle={toggleGroup} active={atWork}
                      note={activityNote} held={held} asking={aprs.length > 0} onOpenDiff={handleOpenDiff} />
                  )}

                  {!past && coverage && !coverageInReply && (
                    <Card className="min-w-0 p-3 [&_a]:underline [&_a]:underline-offset-2" data-coverage>
                      <h3 className="mb-2 text-[13px] font-semibold">{t`交接清单 · 最新进度`}</h3>
                      <MarkdownMessage content={coverage} />
                    </Card>
                  )}
                  {!past && <ThreadProgress key={activeId} id={detailQ.data?.thread.MissionID} thread={activeId} />}
                  {aprs.map((a) => {
                    return (
                      <Card key={a.ID} className="p-4" data-approval-card>
                        <div className="flex flex-col gap-3">
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="flex flex-wrap items-center gap-2 text-[13.5px] font-semibold">
                              <Stamp className="size-3.5 text-[var(--ink-2)]" strokeWidth={1.75} />
                              <span>{t`等待审批`}</span>
                              <Badge size="sm" tone="warning" dot>
                                {a.Shown.kind}
                              </Badge>
                              <ApprovalFlags shown={a.Shown} />
                            </div>
                            {(sessNodeName || a.NodeID) && <Badge size="sm">{sessNodeName || a.NodeID}</Badge>}
                          </div>
                          <div className="text-[13.5px] font-medium leading-snug text-[var(--ink)] [overflow-wrap:anywhere]">
                            {a.Shown.title}
                          </div>
                          <ApprovalContent shown={a.Shown} fold={280} />
                          <details className="text-[12px] text-[var(--ink-3)]">
                            <summary className="cursor-pointer select-none hover:text-[var(--ink-2)]">{t`查看原始请求数据`}</summary>
                            <div className="mt-2">
                              <WrappableCodeBlock
                                code={rawRequest(a.Payload)}
                                language="json"
                                filename="approval.json"
                                defaultWrap
                                maxHeight={200}
                              />
                            </div>
                          </details>
                          <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
                            <span className="text-[11.5px] text-[var(--ink-3)]" data-approval-deadline>{approvalDeadline(a)}</span>
                            <div className="flex gap-[16px] max-md:w-full">
                              <Button
                                variant="secondary"
                                className="max-md:h-[40px] max-md:flex-1"
                                onClick={() => resolveMut.mutate({ id: a.ID, approved: false })}
                              >{t`拒绝`}</Button>
                              <Button
                                variant="primary"
                                className="max-md:h-[40px] max-md:flex-1"
                                data-approve
                                onClick={() => resolveMut.mutate({ id: a.ID, approved: true })}
                              >{t`批准`}</Button>
                            </div>
                          </div>
                        </div>
                      </Card>
                    );
                  })}
                  {waiting.map((w) => (
                    <WaitingMessage key={w.id} words={w} onDropped={() => fillIn(w.text, w.attachments)}>
                      <UserMessageBubble content={w.text} jumpedTo={false} />
                    </WaitingMessage>
                  ))}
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

        {/* Codex Floating Composer Dock (INNER controls + OUTER 11px quiet status bar) */}
        <div className="shrink-0 bg-[var(--surface)] px-5 pb-3 pt-1.5 max-md:border-t max-md:border-[var(--hairline)] max-md:px-3 max-md:pb-2.5">
          <div className="mx-auto flex max-w-[740px] flex-col gap-1.5">
            {/* Where it is the tier from before, it has been said when that was chosen. */}
            {pickedPerm === "bypass" && currentPerm !== "bypass" && !bypassDismissed && popoverOpenCount === 0 && (
              <BypassRiskBanner
                once={!activeId}
                onReset={() => setPickedPerm(null)}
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

            {going?.held && <Going words={going.words} waiting={noOnlineNodes} doing={t`正在交出去`} onTakeBack={() => takeBack(going.id)} />}
            <div
              className="alex-composer-card flex flex-col gap-2 rounded-[14px] bg-[var(--card)] px-3 pb-2 pt-2.5"
              data-bypass={permissionMode === "bypass" ? "true" : undefined}
            >
              {willHandoff && (
                <div className="rounded-md bg-[var(--fill)] px-2.5 py-1 text-[11.5px] text-[var(--ink-2)]">{t`配置已变更，发送后将开启新会话并继承工作状态`}</div>
              )}

              <PendingAttachmentChips items={heldHere ? pendingFiles.filter((f) => !heldHere.files.includes(f)) : pendingFiles} onRemove={removePending} />

              <div className="flex items-start gap-1.5">
                <div className="min-w-0 flex-1">
                  <TextArea
                    ref={inputRef}
                    value={draft === heldHere?.words ? "" : draft}
                    onChange={(e) => setDraft(e.target.value)}
                    onPaste={handlePaste}
                    disabled={composerBlockedByDetach || threadUnavailable}
                    placeholder={
                      noOnlineNodes && !canStop
                        ? t`设备没连上，话照样写，连上就发…`
                        : composerBlockedByDetach
                          ? t`这条对话在终端里继续着，要在这里接着说，先点上方「强制开启新会话」…`
                          : canStop
                            ? asked.length > 0
                              ? t`它在等你批准，现在说的要等你点过以后才送到…`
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
                    accept="image/*,audio/*,video/*,.pdf,.txt,.md,.json,.csv,.zip"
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
                    onTierChange={(id) => {
                      setSelectedTierId(id);
                      if (activeId && sess) setTierDirty(true);
                    }}
                    override={override}
                    onOverrideChange={setOverride}
                    sessionHint={
                      activeId && stays
                        ? {
                            node: sessNodeName,
                            harness: sess.Harness,
                            model: sess.Model,
                            effort: sess.Effort,
                          }
                        : undefined
                    }
                    onOpenChange={trackPopOpen}
                  />

                  <PermissionModePicker
                    value={permissionMode}
                    actual={permissionActual}
                    onChange={(next) => {
                      setPickedPerm(activeId && next === currentPerm ? null : next);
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

              {stopNote && <div role="status" className="text-[12px] text-[var(--ink-2)]">{stopNote}</div>}
              {errMsg && <div className="text-[12px] text-[var(--danger-fg)]">{errMsg}</div>}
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
                  onCwdChange={(next, device) => {
                    setCwd(next);
                    setCwdDirty(true);
                    if (sess) return;
                    // The directory brings its device along, and takes it away again.
                    if (device) {
                      setOverride((o) => ({ ...o, node: device }));
                      setCwdNode(device);
                    } else if (!next && override.node === cwdNode) setOverride((o) => ({ ...o, node: "" }));
                  }}
                  writeIntent={writeIntent}
                  onWriteIntentChange={setWriteIntent}
                  nodeName={sessNodeName || override.node}
                  settled={!!sess}
                  worktreeBranch={worktree?.branch}
                  popoverSide="top"
                  compact
                  onOpenChange={trackPopOpen}
                />
                {worktree?.branch && (
                  <span className="inline-flex items-center gap-1 whitespace-nowrap font-mono">
                    <span className="truncate">{worktree.branch}</span>
                    {diffSummaryQ.data?.base_ref && <span className="opacity-70">from {diffSummaryQ.data.base_ref}</span>}
                  </span>
                )}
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
        permissionActual={detailQ.data?.permission_actual}
        nodeName={sessNodeName}
        threadId={activeId}
        worktree={worktree}
        toolRuns={allTraceRuns}
        messages={msgs}
        undoRefs={undoRefs}
        initialTab={paneTab}
        initialFilePath={paneFilePath}
        initialConfirm={paneConfirm}
      />
    </div>
  );
}
