import { t } from "@lingui/core/macro";
import { missionDisplay, useWorkStatus } from "@/lib/workStatus";
import { threadActivity, type Activity } from "@/components/chat/threadActivity";
import { ProgressStrip } from "./ProgressPage";
import { OwnerNotice } from "@/components/OwnerNotice";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { useMutation, useMutationState, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUp, CheckCircle2, Compass, Monitor, ServerOff, Stamp, Target, X } from "lucide-react";
import { useLayoutEffect, useRef, useState } from "react";
import { Link, useLocation } from "wouter";
import { api, normalizePermissionMode, type PermissionMode, type SendChatResult } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { EmptyState } from "@/components/affect/empty-state-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { BypassRiskBanner, PermissionModePicker } from "@/components/chat/PermissionModePicker";
import { ApprovalContent, ApprovalFlags, approvalDeadline } from "@/components/approvals/ApprovalContent";
import { ChannelLogo, ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { harnessDisplayName, healthBadgeMeta, healthNote } from "@/components/models/modelUtils";
import { BudgetNotice } from "@/components/BudgetNotice";
import { Reading } from "@/components/Unread";
import { RouteQuestions } from "@/components/RouteQuestions";
import { routedBy } from "@/lib/routes";
import { useChoice, type Offer } from "@/lib/choice";
import { deviceBack, Going, SendHint, sendDraft, sendOnEnter, takeBack, TakenBack, tierToSend, useTextDraft } from "@/lib/composer";
import { useAttachments } from "@/lib/attachments";
import { useFailure } from "@/lib/useFailure";
import { PendingAttachmentChips, type PendingAttachment } from "@/components/chat/MediaAttachments";
import { NodeState } from "@/components/nodes/NodeVersion";
import { EMPTY_OVERRIDE, hasComposerOverride, TierComposerBar } from "@/components/TierComposerBar";

function threadStatusMeta(activity: Activity): {
  label: string;
  tone: "info" | "warning" | "success" | "danger" | "neutral";
} {
  switch (activity.state) {
    case "doing":
      return { label: t`正在做`, tone: "info" };
    case "owner":
      return { label: t`等你`, tone: "warning" };
    case "waiting":
      return { label: t`等条件`, tone: "neutral" };
    case "interrupted":
      return { label: t`已中断`, tone: "danger" };
    case "ended":
      return activity.verified
        ? { label: t`已交付`, tone: "success" }
        : { label: t`已结束`, tone: "neutral" };
  }
}

const SENDING = { mutationKey: ["send", "home"] };

type Sent = { said: string; files: PendingAttachment[] };
const called = ({ said, files }: Sent) => said.trim() || files.map((it) => it.file.name).join("、");

export function OverviewPage() {
  const qc = useQueryClient();
  const [, navigate] = useLocation();
  const [prompt, setPrompt] = useTextDraft("home");
  const files = useAttachments("home");
  const { choice, choose, override } = useChoice("home");
  const autoRoute = !choice.direct;
  const permissionMode = normalizePermissionMode(choice.permission);
  const [bypassDismissed, setBypassDismissed] = useState(false);
  const [lastRoute, setLastRoute] = useState<{ res: Partial<SendChatResult>; said: string } | null>(null);
  const [sendErr, setSendErr] = useFailure();
  const replyRef = useRef<HTMLDivElement>(null);

  // The composer stays fixed below its own scroll pane. Reveal a new
  // answer once, without jumping again when the dashboard refreshes.
  useLayoutEffect(() => {
    if (lastRoute?.res.status_text) replyRef.current?.scrollIntoView({ block: "nearest" });
  }, [lastRoute]);

  const handlePermissionChange = (next: PermissionMode) => {
    choose({ permission: next });
    setBypassDismissed(false);
  };

  const statusQ = useQuery({ queryKey: ["status"], queryFn: api.status });
  const approvalsQ = useQuery({ queryKey: ["approvals", "pending"], queryFn: () => api.approvals("pending") });
  const threadsQ = useQuery({ queryKey: ["threads"], queryFn: api.threads });
  const nodesQ = useQuery({ queryKey: ["nodes"], queryFn: api.nodes });
  const missionsQ = useQuery({ queryKey: ["missions"], queryFn: api.missions });
  const tiersQ = useQuery({ queryKey: ["tiers"], queryFn: api.tiers });
  const triggersQ = useQuery({ queryKey: ["triggers"], queryFn: api.triggers });
  const classifierQ = useQuery({ queryKey: ["classifier"], queryFn: api.classifier });
  const feishuStQ = useQuery({ queryKey: ["feishuStatus"], queryFn: api.feishuStatus });

  const tiers = tiersQ.data?.tiers ?? [];
  const selectedTierId = choice.tier || (tiers.find((t) => t.is_default) ?? tiers[0])?.id || "";

  const resolveMut = useMutation({
    mutationFn: ({ id, approved }: { id: string; approved: boolean }) => api.resolveApproval(id, approved),
    onSettled: () => { // a refusal means that the list is out of date
      void qc.invalidateQueries({ queryKey: ["approvals"] });
      void qc.invalidateQueries({ queryKey: ["status"] });
      void qc.invalidateQueries({ queryKey: ["threads"] });
    },
  });

  const follow = (res: SendChatResult, said = "") => {
    const offer: Offer | null = res.offer_harness ? { harness: res.offer_harness, said } : null;
    if (!["status_reply", "stopped"].includes(res.route_action ?? "") && res.thread_id) navigate(`/c/${res.thread_id}`, { state: { offer } });
  };

  const sendMut = useMutation({
    ...SENDING,
    onMutate: (): Sent => ({ said: prompt, files: files.items }),
    mutationFn: () => {
      const overridden = hasComposerOverride(override);
      const tier = tierToSend(qc, selectedTierId);
      const payload = {
        prompt: prompt.trim() || t`请查看附件内容并给出分析。`,
        asset_ids: files.assetIds.length ? files.assetIds : undefined,
        node: overridden && override.node ? override.node : undefined,
        harness: overridden && override.harness ? override.harness : undefined,
        model: overridden && override.model ? override.model : undefined,
        effort: overridden && override.effort ? override.effort : undefined,
        permission_mode: permissionMode,
      };
      return sendDraft("home", files.assetIds, async (external_msg_id) => (autoRoute ? api.intakeSend : api.sendChat)({ ...payload, tier: await tier, external_msg_id }), ({ thread_id }) => {
        // 断开后又写的接在拿回来的那句下面，要留着。
        setPrompt((current) => (current === prompt ? "" : current.startsWith(prompt + "\n") ? current.slice(prompt.length + 1) : current));
        files.remove(files.items);
        setSendErr(null);
        setLastRoute(thread_id ? { res: { thread_id, status_text: t`刚才断开了一会儿，这句已经送到。` }, said: called({ said: prompt, files: files.items }) } : null);
        void qc.invalidateQueries();
      }, Promise.all([tier, deviceBack(qc, "home")]));
    },
    onSuccess: (res, _, sent) => {
      setPrompt((current) => (current === sent.said ? "" : current));
      files.remove(sent.files);
      setSendErr(null);
      choose({ ...EMPTY_OVERRIDE, tier: "", permission: "", direct: false });
      setLastRoute(res.asking ? null : { res, said: called(sent) });
      void qc.invalidateQueries({ queryKey: ["routeQuestions"] });
      void qc.invalidateQueries({ queryKey: ["threads"] });
      void qc.invalidateQueries({ queryKey: ["status"] });
      follow(res, sent.said);
    },
    onError: (e: Error, _, sent) => {
      setSendErr(e instanceof TakenBack ? null : e);
      if (sent) setPrompt((current) => (current === sent.said ? current : [sent.said, current].filter(Boolean).join("\n")));
    },
  });

  const pending = approvalsQ.data ?? [];
  const threads = threadsQ.data ?? [];
  const progress = useWorkStatus().data;
  const nodes = nodesQ.data ?? [];
  const missions = (missionsQ.data ?? []).filter(m => !["completed", "archived"].includes(m.Status));
  const triggers = (triggersQ.data ?? []).filter(t => t.kind !== "condition");
  const st = statusQ.data;
  const activeSlots = st?.slot_status.active ?? 0;
  const slotCap = st?.slot_status.slot_cap ?? 2;
  const nodesOnline = st?.nodes_online ?? 0;
  const noOnlineNodes = !!st && nodesOnline === 0;
  // 发出去还没着落的那句和附件。它们已经不在输入框里了，没发成才回去。
  const [going] = useMutationState({ filters: { ...SENDING, status: "pending" }, select: (m) => m.state.context as Sent });
  const sending = going !== undefined;
  const canSend = (!!prompt.trim() || files.assetIds.length > 0) && files.ready && !sending;
  // 连按两下时，第二下赶在页面重画之前，canSend 还是旧的，所以发的那一刻再查一次。
  const send = () => {
    if (canSend && !qc.isMutating(SENDING)) sendMut.mutate();
  };
  const enabledTriggers = triggers.filter((t) => t.enabled && !t.paused_by_restore).length;
  const pausedRestoreTriggers = triggers.filter((t) => t.paused_by_restore).length;
  const feishuRunning = feishuStQ.data?.running ?? false;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-[var(--hairline)] px-5 max-md:px-4">
        <div className="flex min-w-0 items-center gap-2">
          <span className="text-[13.5px] font-semibold">{t`总台`}</span>
          <Badge data-now size="sm" tone="info" dot={activeSlots > 0} live={activeSlots > 0}>{t`正在做 ${activeSlots}/${slotCap}`}
          </Badge>
        </div>
        <span data-now className="hidden shrink-0 text-[12px] text-[var(--ink-3)] sm:inline">
          {st
            ? t`${feishuStQ.data?.configured ? (feishuRunning ? t`飞书运行中` : feishuStQ.data?.last_error ? t`飞书异常` : t`飞书已停止`) : t`飞书未接入`} · ${st.nodes_online}/${st.nodes_total} 设备在线`
            : t`加载中…`}
        </span>
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto px-6 py-5 max-md:px-4 max-md:py-4">
        <div className="mx-auto flex max-w-[1120px] flex-col gap-5">
          <div>
            <h1 className="m-0 text-[21px] font-semibold tracking-tight">{t`现在的进度`}</h1>
            <p className="mt-1 mb-3 text-[13px] text-[var(--ink-2)]">{t`在下方交代新目标，或点开一栏查看具体进展。`}</p>
            <ProgressStrip />
          </div>

          {lastRoute && (
            <div
              ref={replyRef}
              className="flex items-start gap-2.5 rounded-xl border border-[var(--working)]/30 bg-[var(--working-soft)] px-4 py-3 text-[13px]"
              data-route-banner
            >
              <Compass className="mt-0.5 size-4 shrink-0 text-[var(--working-fg)]" strokeWidth={1.75} />
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-semibold text-[var(--working-fg)]" title={routedBy(lastRoute.res.route_backend)}>{t`Alex 的回答`}</span>
                  <span className="min-w-0 truncate text-[12.5px] text-[var(--ink-2)]" title={lastRoute.said}>{t`你说：${lastRoute.said}`}</span>
                </div>
                <div className="mt-1 text-[12.5px] text-[var(--ink-2)]">
                  {lastRoute.res.status_text ? <MarkdownMessage content={lastRoute.res.status_text}/> : (
                    <span className="whitespace-pre-wrap">{lastRoute.res.route_reason}</span>
                  )}
                </div>
                {lastRoute.res.status_text && lastRoute.res.thread_id && (
                  <Link href={`/c/${lastRoute.res.thread_id}`} className="mt-1 inline-block text-[12px] text-[var(--working-fg)] no-underline hover:underline">{t`查看记录`}</Link>
                )}
              </div>
              <IconButton
                label={t`关闭分流提示`}
                size="sm"
                onClick={() => setLastRoute(null)}
                icon={<X className="size-3.5" strokeWidth={1.75} />}
              />
            </div>
          )}

          <RouteQuestions onPicked={(res, said) => { setLastRoute({ res, said }); follow(res); }} />

          <BudgetNotice />

          {noOnlineNodes && (
            <div data-no-device className="flex flex-wrap items-start gap-3 rounded-xl border border-[var(--border-strong)] bg-[var(--card)] px-4 py-3 text-[13px]">
              <ServerOff className="mt-0.5 size-4 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
              <div className="min-w-0 flex-1">
                <div className="font-semibold">
                  {!st.nodes_total ? t`还没有接入设备` : st.nodes_total === 1 ? t`设备 ${nodes[0]?.Name ?? ""} 断开了，正在等它回来` : t`设备都断开了，正在等它们回来`}
                </div>
                <div className="mt-0.5 text-[12.5px] text-[var(--ink-2)]">
                  {st.nodes_total ? t`话照样可以写。现在发的先留在这一页，有设备连上就交给它。` : t`活是在设备上做的，先到设备页接入一台。`}
                </div>
              </div>
              <Link href="/nodes" className="shrink-0 text-[12px] font-medium text-[var(--working-fg)] no-underline hover:underline">{t`查看设备`}</Link>
            </div>
          )}

          <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-[minmax(0,1fr)_324px]">
            <div className="flex flex-col gap-4">
              <Card>
                <CardHeader
                  title={t`需要你`}
                  description={t`要你点头才会做的操作`}
                  action={approvalsQ.data && <Badge data-now tone={pending.length > 0 ? "warning" : "success"}>{pending.length}</Badge>}
                />
                <CardContent>
                  {(resolveMut.error || resolveMut.data?.saved) && (
                    <div role="status" className="pb-2 text-[13px] text-[var(--ink)]">
                      {resolveMut.error?.message ?? resolveMut.data?.saved}
                    </div>
                  )}
                  {!approvalsQ.data ? <Reading of={approvalsQ} /> : pending.length === 0 ? (
                    <div className="flex items-center gap-2 py-1 text-[13px] text-[var(--ink-3)]">
                      <CheckCircle2 className="size-4 text-[var(--success)]" strokeWidth={1.75} />{t`现在没有要你批准的操作`}</div>
                  ) : (
                    <div className="flex flex-col divide-y divide-[var(--hairline)]">
                      {pending.map((a) => {
                        const nodeName = nodes.find((n) => n.ID === a.NodeID)?.Name;
                        const th = threads.find((t) => t.ID === a.ThreadID);
                        const thTitle = th && threadActivity(th, progress).title;
                        const notice = progress?.owner.find((i) => i.approval_id === a.ID)?.notice;
                        return (
                          <div
                            key={a.ID}
                            data-approval-row
                            className="flex flex-col gap-3 py-3 first:pt-0 last:pb-0 sm:flex-row sm:items-start sm:justify-between"
                          >
                            <div className="flex min-w-0 flex-1 flex-col gap-1.5">
                              <div className="flex flex-wrap items-center gap-2">
                                <Badge size="sm" tone="warning" icon={<Stamp strokeWidth={1.75} />}>
                                  {a.Shown.kind}
                                </Badge>
                                <ApprovalFlags shown={a.Shown} />
                                {a.ThreadID ? (
                                  <Link
                                    href={`/c/${a.ThreadID}`}
                                    className="min-w-0 text-[13px] font-medium text-[var(--ink)] no-underline [overflow-wrap:anywhere] hover:underline"
                                  >
                                    {a.Shown.title}
                                  </Link>
                                ) : (
                                  <span className="min-w-0 text-[13px] font-medium text-[var(--ink)] [overflow-wrap:anywhere]">
                                    {a.Shown.title}
                                  </span>
                                )}
                                {(nodeName || a.NodeID) && <Badge size="sm">{nodeName || a.NodeID}</Badge>}
                              </div>
                              <ApprovalContent shown={a.Shown} fold={76} />
                              <div className="flex flex-wrap gap-x-3 text-[11.5px] text-[var(--ink-3)]">
                                <span data-approval-deadline>{approvalDeadline(a)}</span>
                                {notice && <OwnerNotice notice={notice} />}
                              </div>
                              {thTitle && (
                                <div className="truncate text-[11.5px] text-[var(--ink-3)]" title={thTitle}>
                                  {t`所属对话：${thTitle}`}
                                </div>
                              )}
                            </div>
                            <div className="flex shrink-0 items-center gap-1.5 sm:pt-0.5">
                              <Button variant="secondary" size="sm" disabled={resolveMut.isPending} onClick={() => resolveMut.mutate({ id: a.ID, approved: false })}>{t`拒绝`}</Button>
                              <Button variant="primary" size="sm" disabled={resolveMut.isPending} onClick={() => resolveMut.mutate({ id: a.ID, approved: true })}>{t`批准`}</Button>
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  )}
                </CardContent>
              </Card>

              <Card>
                <CardHeader
                  title={t`最近的对话`}
                  description={t`网页、飞书和自动化里的都在这里`}
                  action={<Link href="/c" className="text-[12px] text-[var(--working-fg)] no-underline hover:underline">{t`全部对话`}</Link>}
                />
                <CardContent>
                  {!threadsQ.data ? <Reading of={threadsQ} /> : threads.length === 0 ? (
                    <EmptyState bare title={t`还没有会话`} text={t`在下方输入框发送第一条任务，或先启动设备。`} />
                  ) : (
                    <div className="flex flex-col divide-y divide-[var(--hairline)]">
                      {threads.slice(0, 8).map((th) => {
                        const activity = threadActivity(th, progress);
                        const sm = threadStatusMeta(activity);
                        const ls = th.latest_session;
                        const nodeLabel =
                          ls?.node_name ||
                          ls?.node_id ||
                          nodes.find((n) => n.ID === th.TargetNodeID)?.Name ||
                          th.TargetNodeID ||
                          t`自动设备`;
                        const harnessKey = ls?.harness || "";
                        const harnessLabel = HARNESS_DISPLAY[harnessKey]?.label ?? (harnessKey ? harnessDisplayName(harnessKey) : t`自动执行`);
                        const modelLabel = ls?.model || t`默认模型`;
                        return (
                          <Link
                            key={th.ID}
                            href={`/c/${th.ID}`}
                            className="flex items-center justify-between gap-3 py-2.5 text-[var(--ink)] no-underline transition-colors first:pt-0 last:pb-0 hover:text-[var(--ink)]"
                          >
                            <div className="flex min-w-0 flex-1 items-center gap-2.5">
                              <ExecutorLogo executor={harnessKey} size="sm" variant="tile" />
                              <div className="min-w-0 flex-1">
                                <div className="truncate text-[13px] font-medium">
                                  {activity.title}
                                </div>
                                <div className="mt-0.5 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11.5px] text-[var(--ink-3)]">
                                  {(activity.state === "waiting" || activity.state === "owner" || activity.held) && <span className="truncate">{activity.note} · </span>}
                                  <span>{harnessLabel}</span>
                                  <span>·</span>
                                  <span className="max-w-[180px] truncate font-mono text-[11px] text-[var(--ink-2)]">{modelLabel}</span>
                                  <span>·</span>
                                  <span className="truncate">{nodeLabel}</span>
                                </div>
                              </div>
                            </div>
                            <Badge size="sm" tone={sm.tone} dot live={th.Status === "running" && !activity.held} className="shrink-0">
                              {sm.label}
                            </Badge>
                          </Link>
                        );
                      })}
                    </div>
                  )}
                </CardContent>
              </Card>
            </div>

            <aside className="flex flex-col gap-4">
              <Card>
                <CardHeader
                  title={t`渠道与自动化状态`}
                  action={<Link href="/automations" className="text-[12px] text-[var(--working-fg)] no-underline hover:underline">{t`管理`}</Link>}
                />
                <CardContent>
                  <div className="flex flex-col gap-2.5 text-[12.5px]">
                    <Link href="/channels" className="flex items-center justify-between gap-2 no-underline hover:opacity-85">
                      <span className="flex items-center gap-2 text-[var(--ink-2)]">
                        <ChannelLogo channel="feishu" size="sm" variant="tile" />
                        <span>{t`飞书 / Lark`}</span>
                      </span>
                      <Badge
                        size="sm"
                        tone={feishuRunning ? "success" : feishuStQ.data?.last_error ? "danger" : "neutral"}
                        dot
                      >
                        {feishuRunning ? t`运行中` : feishuStQ.data?.last_error ? t`异常` : feishuStQ.data?.configured ? t`已停止` : t`未接入`}
                      </Badge>
                    </Link>
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[var(--ink-2)]">{t`定时与触发器`}</span>
                      <span className="font-mono text-[12px] tabular-nums text-[var(--ink-3)]">
                        {t`${enabledTriggers} 启用${pausedRestoreTriggers > 0 ? t` · ${pausedRestoreTriggers} 待恢复` : ""}`}
                      </span>
                    </div>
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[var(--ink-2)]">{t`分类器`}</span>
                      <Link href="/models" className="no-underline"><Badge size="sm" tone={classifierQ.data?.on ? "success" : "neutral"} dot title={classifierQ.data?.candidates[0]?.model}>{classifierQ.data?.on ? t`已开启` : t`未开启`}</Badge></Link>
                    </div>
                  </div>
                </CardContent>
              </Card>

              <Card>
                <CardHeader
                  title={t`设备与执行器`}
                  action={<Link href="/nodes" className="text-[12px] text-[var(--working-fg)] no-underline hover:underline">{t`管理`}</Link>}
                />
                <CardContent>
                  {!nodesQ.data ? <Reading of={nodesQ} /> : nodes.length === 0 ? (
                    <div className="text-[12.5px] text-[var(--ink-3)]">{t`尚未配对任何设备。`}</div>
                  ) : (
                    <div data-now className="flex flex-col gap-3">
                      {nodes.map((n) => (
                        <div key={n.ID} className="flex flex-col gap-1.5 text-[12.5px]">
                          <div className="flex items-center justify-between gap-2">
                            <Link href={`/nodes/${encodeURIComponent(n.ID)}`} className="flex min-w-0 items-center gap-2 truncate text-[var(--ink)] no-underline hover:underline">
                              <Monitor className="size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
                              <span className="truncate font-medium">{n.Name}</span>
                            </Link>
                            <NodeState node={n} />
                          </div>
                          {(n.Harnesses ?? []).length > 0 && (
                            <div className="flex flex-wrap gap-1.5 pl-5">
                              {(n.Harnesses ?? []).map((h) => {
                                const meta = healthBadgeMeta(h.Health, n.Status === "online", h.Status);
                                const disp = HARNESS_DISPLAY[h.Harness]?.label ?? harnessDisplayName(h.Harness);
                                return (
                                  <span
                                    key={h.Harness}
                                    className={`inline-flex items-center gap-1.5 rounded-md border px-1.5 py-0.5 text-[11px] ${
                                      meta.tone === "warning"
                                        ? "border-[var(--attention)]/40 bg-[var(--attention-soft)] text-[var(--attention-fg)]"
                                        : meta.tone === "danger"
                                          ? "border-[var(--danger)]/40 bg-[var(--danger-soft)] text-[var(--danger-fg)]"
                                          : "border-[var(--border)] bg-[var(--surface)] text-[var(--ink-2)]"
                                    }`}
                                    title={`${disp}: ${meta.label}${healthNote(h) ? ` · ${healthNote(h)}` : ""}`}
                                  >
                                    <ExecutorLogo
                                      executor={h.Harness}
                                      size="xs"
                                      variant="glyph"
                                      muted={n.Status !== "online" || meta.tone === "danger"}
                                    />
                                    <span className="font-medium">{disp}</span>
                                    {meta.tone !== "success" && n.Status === "online" && (
                                      <span className="text-[10px]">{meta.label}</span>
                                    )}
                                  </span>
                                );
                              })}
                            </div>
                          )}
                        </div>
                      ))}
                    </div>
                  )}
                </CardContent>
              </Card>

              <Card>
                <CardHeader
                  title={t`未完结的事项`}
                  action={<Link href="/missions" className="text-[12px] text-[var(--working-fg)] no-underline hover:underline">{t`详情`}</Link>}
                />
                <CardContent>
                  {!missionsQ.data ? <Reading of={missionsQ} /> : missions.length === 0 ? (
                    <div className="text-[12.5px] text-[var(--ink-3)]">{t`没有未完结的事项。`}</div>
                  ) : (
                    <div className="flex flex-col gap-2">
                      {missions.slice(0, 5).map((m) => {
                        const {title, label} = missionDisplay(m, progress);
                        return (
                          <Link
                            key={m.ID}
                            href={`/missions/${m.ID}`}
                            className="flex items-center justify-between gap-2 text-[12.5px] text-[var(--ink)] no-underline hover:underline"
                          >
                            <span className="flex min-w-0 items-center gap-2 truncate">
                              <Target className="size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
                              <span className="truncate font-medium">{title}</span>
                            </span>
                            <Badge size="sm" className="shrink-0">{label}</Badge>
                          </Link>
                        );
                      })}
                    </div>
                  )}
                </CardContent>
              </Card>
            </aside>
          </div>
        </div>
      </div>

      <div className="shrink-0 border-t border-[var(--hairline)] bg-[var(--surface)] px-5 py-3 max-md:px-3 max-md:py-2">
        <div className="mx-auto flex max-w-[780px] flex-col gap-2">
          {permissionMode === "bypass" && !bypassDismissed && (
            <BypassRiskBanner
              onReset={() => handlePermissionChange("default")}
              onDismiss={() => setBypassDismissed(true)}
            />
          )}
          {going && <Going words={called(going)} waiting={noOnlineNodes} doing={autoRoute ? t`在想这句放哪儿` : t`正在交出去`} onTakeBack={() => takeBack("home")} />}
          <div
            className={`rounded-xl border bg-[var(--card)] p-2.5 max-md:p-2 ${
              permissionMode === "bypass"
                ? "border-[var(--danger)]/45"
                : "border-[var(--border-strong)]"
            }`}
          >
          <PendingAttachmentChips items={files.items.filter((it) => !going?.files.includes(it))} onRemove={(it) => files.remove([it])} />
          <TextArea
            value={prompt === going?.said ? "" : prompt}
            onChange={(e) => setPrompt(e.target.value)}
            onPaste={files.onPaste}
            placeholder={
              noOnlineNodes
                ? t`设备没连上，话照样写，连上就发…`
                : autoRoute
                  ? t`直接问进度、追问运行中任务，或派发新任务…`
                  : t`问 Alex，或直接派发新任务…`
            }
            minRows={1}
            maxRows={4}
            onKeyDown={sendOnEnter(send)}
          />
          <div className="mt-2 flex flex-wrap items-center justify-between gap-1.5">
            <div className="flex min-w-0 flex-wrap items-center gap-1.5">
              <button
                type="button"
                data-auto-route-toggle
                onClick={() => choose({ direct: autoRoute })}
                className={`inline-flex h-7 shrink-0 items-center gap-1.5 rounded-md border px-2 text-[12px] font-medium whitespace-nowrap transition-colors ${
                  autoRoute
                    ? "border-[var(--working)]/40 bg-[var(--working-soft)] text-[var(--working-fg)]"
                    : "border-[var(--border)] bg-[var(--sunken)] text-[var(--ink-2)] hover:border-[var(--border-strong)]"
                }`}
                title={t`开启时由 Alex 判断这句是接着哪件事，还是一件新事；关闭时每次都新开一条`}
              >
                <span
                  className="size-1.5 rounded-full"
                  style={{ background: autoRoute ? "var(--working)" : "var(--ink-3)" }}
                />
                <span>{autoRoute ? t`自动接上` : t`每次新开`}</span>
              </button>
              <PermissionModePicker
                value={permissionMode}
                onChange={handlePermissionChange}
                popoverSide="top"
              />
              <TierComposerBar
                tiers={tiers}
                nodes={nodes}
                selectedTierId={selectedTierId}
                onTierChange={(tier) => choose({ tier })}
                override={override}
                onOverrideChange={choose}
                popoverSide="top"
              />
            </div>
            <SendHint />
            <Button
              variant="primary"
              size="sm"
              className="ml-auto shrink-0 whitespace-nowrap"
              iconRight={<ArrowUp className="size-3.5" strokeWidth={1.75} />}
              disabled={!canSend}
              onClick={send}
            >{t`发送`}</Button>
          </div>
          {sendErr && <div className="mt-1.5 text-[12px] text-[var(--danger-fg)]">{sendErr}</div>}
          </div>
        </div>
      </div>
    </div>
  );
}
