import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { missionDisplay, useWorkStatus } from "@/lib/workStatus";
import { threadActivity, type Activity } from "@/components/chat/threadActivity";
import { ProgressStrip } from "./ProgressPage";
import { OwnerNotice } from "@/components/OwnerNotice";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { useIsMutating, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUp, CheckCircle2, Compass, Monitor, ServerOff, Stamp, Target, X } from "lucide-react";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Link, useLocation } from "wouter";
import { api, type PermissionMode, type SendChatResult } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { EmptyState } from "@/components/affect/empty-state-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { BypassRiskBanner, PermissionModePicker } from "@/components/chat/PermissionModePicker";
import { approvalDeadline, presentApproval } from "@/components/approvals/approvalPresenter";
import { ChannelLogo, ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { harnessDisplayName, healthBadgeMeta } from "@/components/models/modelUtils";
import { BudgetNotice } from "@/components/BudgetNotice";
import { RouteQuestions } from "@/components/RouteQuestions";
import { routedBy } from "@/lib/routes";
import { SendHint, sendDraft, sendOnEnter, useTextDraft } from "@/lib/composer";
import { EMPTY_OVERRIDE, hasComposerOverride, TierComposerBar, type ComposerOverride } from "@/components/TierComposerBar";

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

function actionLabel(action?: string): string {
  switch (action) {
    case "steer_running":
      return t`追加至运行中会话`;
    case "append_warm":
      return t`接续热会话`;
    default:
      return t`新建会话`;
  }
}

const SENDING = { mutationKey: ["send", "home"] };

export function OverviewPage() {
  const qc = useQueryClient();
  const [, navigate] = useLocation();
  const [prompt, setPrompt] = useTextDraft("home");
  const [autoRoute, setAutoRoute] = useState(true);
  const [selectedTierId, setSelectedTierId] = useState("");
  const [override, setOverride] = useState<ComposerOverride>(EMPTY_OVERRIDE);
  const [permissionMode, setPermissionMode] = useState<PermissionMode>("default");
  const [bypassDismissed, setBypassDismissed] = useState(false);
  const [lastRoute, setLastRoute] = useState<SendChatResult | null>(null);
  const [sendErr, setSendErr] = useState<string | null>(null);
  const replyRef = useRef<HTMLDivElement>(null);

  // The composer stays fixed below its own scroll pane. Reveal a new
  // answer once, without jumping again when the dashboard refreshes.
  useLayoutEffect(() => {
    if (lastRoute?.status_text) replyRef.current?.scrollIntoView({ block: "nearest" });
  }, [lastRoute]);

  const handlePermissionChange = (next: PermissionMode) => {
    setPermissionMode(next);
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
  useEffect(() => {
    if (selectedTierId || tiers.length === 0) return;
    const def = tiers.find((t) => t.is_default) ?? tiers[0];
    if (def) setSelectedTierId(def.id);
  }, [tiers, selectedTierId]);

  const resolveMut = useMutation({
    mutationFn: ({ id, approved }: { id: string; approved: boolean }) => api.resolveApproval(id, approved),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["approvals"] });
      void qc.invalidateQueries({ queryKey: ["status"] });
      void qc.invalidateQueries({ queryKey: ["threads"] });
    },
  });

  const follow = (res: SendChatResult) => {
    if (!["status_reply", "stopped"].includes(res.route_action ?? "") && res.thread_id) navigate(`/c/${res.thread_id}`);
  };

  const sendMut = useMutation({
    ...SENDING,
    onMutate: () => prompt,
    mutationFn: () => {
      const overridden = hasComposerOverride(override);
      const payload = {
        prompt: prompt.trim(),
        tier: selectedTierId || undefined,
        node: overridden && override.node ? override.node : undefined,
        harness: overridden && override.harness ? override.harness : undefined,
        model: overridden && override.model ? override.model : undefined,
        effort: overridden && override.effort ? override.effort : undefined,
        permission_mode: permissionMode,
      };
      return sendDraft("home", autoRoute ? api.intakeSend(payload) : api.sendChat(payload));
    },
    onSuccess: (res, _, sent) => {
      setPrompt((current) => (current === sent ? "" : current));
      setSendErr(null);
      setOverride(EMPTY_OVERRIDE);
      setLastRoute(res.asking ? null : res);
      void qc.invalidateQueries({ queryKey: ["routeQuestions"] });
      void qc.invalidateQueries({ queryKey: ["threads"] });
      void qc.invalidateQueries({ queryKey: ["status"] });
      follow(res);
    },
    onError: (e: Error) => setSendErr(e.message),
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
  const sending = useIsMutating(SENDING) > 0;
  const canSend = !noOnlineNodes && !!prompt.trim() && !sending;
  // 连按两下时，第二下赶在页面重画之前，canSend 还是旧的，所以发的那一刻再查一次。
  const send = () => {
    if (canSend && !qc.isMutating(SENDING)) sendMut.mutate();
  };
  const reusePct = ((st?.telemetry.prefix_reuse_rate ?? 0) * 100).toFixed(1);
  const enabledTriggers = triggers.filter((t) => t.enabled && !t.paused_by_restore).length;
  const pausedRestoreTriggers = triggers.filter((t) => t.paused_by_restore).length;
  const feishuRunning = feishuStQ.data?.running ?? false;
  const classifier = classifierQ.data?.on ? classifierQ.data.candidates[0]?.model || t`已开启` : t`未开启`;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-[var(--hairline)] px-5 max-md:px-4">
        <div className="flex min-w-0 items-center gap-2">
          <span className="text-[13.5px] font-semibold">{t`总台`}</span>
          <Badge size="sm" tone="info" dot={activeSlots > 0} live={activeSlots > 0}>{t`槽位 ${activeSlots}/${slotCap}`}
          </Badge>
          <Badge size="sm" className="hidden xl:inline-flex">{t`有缓存读取的记录 ${st?.telemetry.event_count ? reusePct+"%" : "—"}`}</Badge><Badge size="sm" className="hidden sm:inline-flex">{t`分类器: ${classifier}`}</Badge>
        </div>
        <span className="hidden shrink-0 text-[12px] text-[var(--ink-3)] sm:inline">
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
                  <span className="font-semibold text-[var(--working-fg)]">
                    {lastRoute.status_text ? t`Alex 的回答` : t`最近分流：${actionLabel(lastRoute.route_action)}`}
                  </span>
                  {lastRoute.route_backend && (
                    <Badge size="sm" tone="info">
                      {routedBy(lastRoute.route_backend)}
                      {lastRoute.route_confidence && lastRoute.route_backend !== "owner" ? ` · ${(lastRoute.route_confidence * 100).toFixed(0)}%` : ""}
                    </Badge>
                  )}
                </div>
                <div className="mt-1 text-[12.5px] text-[var(--ink-2)]">
                  {lastRoute.status_text ? <MarkdownMessage content={lastRoute.status_text}/> : (
                    <span className="whitespace-pre-wrap">{lastRoute.route_reason}</span>
                  )}
                </div>
                {lastRoute.status_text && lastRoute.thread_id && (
                  <Link href={`/c/${lastRoute.thread_id}`} className="mt-1 inline-block text-[12px] text-[var(--working-fg)] no-underline hover:underline">{t`查看记录`}</Link>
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

          <RouteQuestions onPicked={(res) => { setLastRoute(res); follow(res); }} />

          <BudgetNotice />

          {noOnlineNodes && (
            <div className="flex flex-wrap items-start gap-3 rounded-xl border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-4 py-3 text-[13px]">
              <ServerOff className="mt-0.5 size-4 shrink-0 text-[var(--danger-fg)]" strokeWidth={1.75} />
              <div className="min-w-0 flex-1">
                <div className="font-semibold text-[var(--danger-fg)]">{t`当前没有在线设备，暂时无法派发任务`}</div>
                <div className="mt-0.5 text-[12.5px] text-[var(--ink-2)]"><Trans>
                  请使用默认启用本地设备的 <code className="rounded bg-[var(--sunken)] px-1 py-0.5 font-mono text-[11.5px]">alex hub serve</code>，或在远端机器运行配对命令。
                </Trans></div>
              </div>
              <Link href="/nodes" className="shrink-0 text-[12px] font-medium text-[var(--danger-fg)] no-underline hover:underline">{t`查看设备`}</Link>
            </div>
          )}

          <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-[minmax(0,1fr)_324px]">
            <div className="flex flex-col gap-4">
              <Card>
                <CardHeader
                  title={t`需要你`}
                  description={t`待拍板的工具审批与敏感操作`}
                  action={<Badge tone={pending.length > 0 ? "warning" : "success"}>{pending.length}</Badge>}
                />
                <CardContent>
                  {(resolveMut.error || resolveMut.data?.saved) && (
                    <div role="status" className="pb-2 text-[13px] text-[var(--ink)]">
                      {resolveMut.error?.message ?? resolveMut.data?.saved}
                    </div>
                  )}
                  {approvalsQ.isLoading ? (
                    <div className="flex items-center gap-2 py-2 text-[var(--ink-3)]"><Spinner size={14} />{" "}{t`加载中…`}</div>
                  ) : pending.length === 0 ? (
                    <div className="flex items-center gap-2 py-1 text-[13px] text-[var(--ink-3)]">
                      <CheckCircle2 className="size-4 text-[var(--success)]" strokeWidth={1.75} />{t`当前没有阻塞等待审批的操作。`}</div>
                  ) : (
                    <div className="flex flex-col divide-y divide-[var(--hairline)]">
                      {pending.map((a) => {
                        const nodeName = nodes.find((n) => n.ID === a.NodeID)?.Name;
                        const th = threads.find((t) => t.ID === a.ThreadID);
                        const thTitle = th && threadActivity(th, progress).title;
                        const notice = progress?.owner.find((i) => i.approval_id === a.ID)?.notice;
                        const info = presentApproval(a, { nodeName, threadTitle: thTitle });
                        const subMeta = [
                          info.detail,
                          info.threadTitle ? t`所属对话：${info.threadTitle}` : undefined,
                          info.cwd ? t`目录 ${info.cwd}` : undefined,
                        ]
                          .filter(Boolean)
                          .join(" · ");
                        return (
                          <div
                            key={a.ID}
                            data-approval-row
                            className="flex flex-col gap-3 py-3 first:pt-0 last:pb-0 sm:flex-row sm:items-start sm:justify-between"
                          >
                            <div className="flex min-w-0 flex-1 flex-col gap-1.5">
                              <div className="flex flex-wrap items-center gap-2">
                                <Badge size="sm" tone="warning" icon={<Stamp strokeWidth={1.75} />}>
                                  {info.kindLabel}
                                </Badge>
                                {a.ThreadID ? (
                                  <Link
                                    href={`/c/${a.ThreadID}`}
                                    className="min-w-0 text-[13px] font-medium text-[var(--ink)] no-underline hover:underline"
                                  >
                                    {info.title}
                                  </Link>
                                ) : (
                                  <span className="min-w-0 text-[13px] font-medium text-[var(--ink)]">
                                    {info.title}
                                  </span>
                                )}
                                {info.nodeLabel && <Badge size="sm">{info.nodeLabel}</Badge>}
                              </div>
                              {(info.command || info.target) && (
                                <div
                                  title={info.command ? `$ ${info.command}` : info.target}
                                  className="truncate rounded-md border border-[var(--hairline)] bg-[var(--sunken)] px-2.5 py-1 font-mono text-[11.5px] text-[var(--ink-2)]"
                                >
                                  {info.command ? `$ ${info.command}` : info.target}
                                </div>
                              )}
                              <div className="flex flex-wrap gap-x-3 text-[11.5px] text-[var(--ink-3)]">
                                <span data-approval-deadline>{approvalDeadline(a)}</span>
                                {notice && <OwnerNotice notice={notice} />}
                              </div>
                              {subMeta && (
                                <div className="truncate text-[11.5px] text-[var(--ink-3)]" title={subMeta}>
                                  {subMeta}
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
                  title={t`活跃与热会话槽位`}
                  description={t`来自 Web、飞书 @bot 与 Trigger 的统一时间线`}
                  action={<Link href="/c" className="text-[12px] text-[var(--working-fg)] no-underline hover:underline">{t`全部对话`}</Link>}
                />
                <CardContent>
                  {threadsQ.isLoading ? (
                    <div className="flex items-center gap-2 py-2 text-[var(--ink-3)]"><Spinner size={14} />{" "}{t`加载中…`}</div>
                  ) : threads.length === 0 ? (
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
                                  {(activity.state === "waiting" || activity.state === "owner") && <span className="truncate">{activity.note} · </span>}
                                  <span>{harnessLabel}</span>
                                  <span>·</span>
                                  <span className="max-w-[180px] truncate font-mono text-[11px] text-[var(--ink-2)]">{modelLabel}</span>
                                  <span>·</span>
                                  <span className="truncate">{nodeLabel}</span>
                                </div>
                              </div>
                            </div>
                            <Badge size="sm" tone={sm.tone} dot live={th.Status === "running"} className="shrink-0">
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
                      <span className="text-[var(--ink-2)]">{t`活跃触发器`}</span>
                      <span className="font-mono text-[12px] tabular-nums text-[var(--ink-3)]">
                        {t`${enabledTriggers} 启用${pausedRestoreTriggers > 0 ? t` · ${pausedRestoreTriggers} 待恢复` : ""}`}
                      </span>
                    </div>
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[var(--ink-2)]">{t`分类器`}</span>
                      <Link href="/models" className="no-underline"><Badge size="sm" tone={classifierQ.data?.on ? "success" : "neutral"} dot>{classifier}</Badge></Link>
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
                  {nodes.length === 0 ? (
                    <div className="text-[12.5px] text-[var(--ink-3)]">{t`尚未配对任何设备。`}</div>
                  ) : (
                    <div className="flex flex-col gap-3">
                      {nodes.map((n) => (
                        <div key={n.ID} className="flex flex-col gap-1.5 text-[12.5px]">
                          <div className="flex items-center justify-between gap-2">
                            <Link href={`/nodes/${encodeURIComponent(n.ID)}`} className="flex min-w-0 items-center gap-2 truncate text-[var(--ink)] no-underline hover:underline">
                              <Monitor className="size-3.5 shrink-0 text-[var(--ink-3)]" strokeWidth={1.75} />
                              <span className="truncate font-medium">{n.Name}</span>
                            </Link>
                            <Badge size="sm" tone={n.Status === "online" ? "success" : "neutral"} dot>
                              {n.Status === "online" ? t`在线` : t`离线`}
                            </Badge>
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
                                    title={`${disp}: ${meta.label}${h.Health?.note ? ` · ${h.Health.note}` : ""}`}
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
                  {missions.length === 0 ? (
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
          <div
            className={`rounded-xl border bg-[var(--card)] p-2.5 max-md:p-2 ${
              permissionMode === "bypass"
                ? "border-[var(--danger)]/45"
                : "border-[var(--border-strong)]"
            }`}
          >
          <TextArea
            value={prompt}
            onChange={(e) => setPrompt(e.target.value)}
            disabled={noOnlineNodes}
            placeholder={
              noOnlineNodes
                ? t`请先上线至少一个设备后再派发任务…`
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
                onClick={() => setAutoRoute((v) => !v)}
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
                <span>{autoRoute ? t`自动分流` : t`直派`}</span>
              </button>
              <PermissionModePicker
                value={permissionMode}
                onChange={handlePermissionChange}
                disabled={noOnlineNodes}
                popoverSide="top"
              />
              <TierComposerBar
                tiers={tiers}
                nodes={nodes}
                selectedTierId={selectedTierId}
                onTierChange={setSelectedTierId}
                override={override}
                onOverrideChange={setOverride}
                disabled={noOnlineNodes}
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
