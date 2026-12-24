import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { missionDisplay, useWorkStatus, useWorkTitle } from "@/lib/workStatus";
import { threadActivity, type Activity } from "@/components/chat/threadActivity";
import { ProgressStrip } from "./ProgressPage";
import { OwnerAsk } from "@/components/OwnerAsk";
import { linkClass, OwnerList, OwnerReceipt, ownerPhase, pace } from "@/components/OwnerList";
import { isUnread, Reading, Unread } from "@/components/Unread";
import { MarkdownMessage } from "@/components/chat/MarkdownMessage";
import { useMutation, useMutationState, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUp, Compass, Monitor, MoveUpRight, ServerOff, Target, X } from "lucide-react";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { Link } from "wouter";
import { api, unheard, type PermissionMode, type ProgressItem, type SendChatResult, type ThreadInfo, type WaitingWords } from "@/api/client";
import { answered } from "@/api/webAccess";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { EmptyState } from "@/components/affect/empty-state-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { BypassRiskBanner, PermissionModePicker } from "@/components/chat/PermissionModePicker";
import { ChannelLogo, ExecutorLogo, HARNESS_DISPLAY } from "@/components/brand/ProductLogo";
import { harnessDisplayName, healthBadgeMeta, healthNote } from "@/components/models/modelUtils";
import { BudgetNotice } from "@/components/BudgetNotice";
import { RouteQuestions } from "@/components/RouteQuestions";
import { Unheard } from "@/components/Unheard";
import { routedBy } from "@/lib/routes";
import { useOwnerRows } from "@/lib/useOwnerRows";
import { SendHint, sendDraft, sendOnEnter, useTextDraft, useUnheard } from "@/lib/composer";
import { useFailure } from "@/lib/useFailure";
import { NodeState } from "@/components/nodes/NodeVersion";
import { EMPTY_OVERRIDE, hasComposerOverride, TierComposerBar, type ComposerOverride } from "@/components/TierComposerBar";

function threadStatusMeta(th: ThreadInfo, activity: Activity, item?: ProgressItem): {
  label: string;
  tone: "info" | "warning" | "success" | "danger" | "neutral";
} {
  const failed = item?.phase === "failed" || th.Status === "failed";
  switch (activity.state) {
    case "doing":
      return { label: t`正在做`, tone: "info" };
    case "owner":
      return { label: (item && ownerPhase(item)) ?? t`等你`, tone: failed ? "danger" : "warning" };
    case "waiting":
      return { label: t`等条件`, tone: "neutral" };
    case "interrupted":
      return { label: failed ? t`没做完` : t`已中断`, tone: "danger" };
    case "ended":
      return activity.verified
        ? { label: t`检查通过`, tone: "success" }
        : { label: t`已结束`, tone: "neutral" };
  }
}

/** 这句话交代给了谁，按它现在的样子写，不停在刚发出去那一刻。 */
function handedOver(res: SendChatResult, status?: string, activity?: Activity, item?: ProgressItem, words?: WaitingWords | "dropped"): string {
  if (words === "dropped") return t`已删掉，没有发出`;
  if (words) return words.status === "unsent" ? t`没发出` : t`已存着，还没发出`;
  if (activity?.held) return t`已交代，${activity.note}`;
  switch (activity?.state) {
    case "owner":
      return t`已交代，${(item && ownerPhase(item)) ?? t`现在等你`}`;
    case "waiting":
      return t`已交代，正在等条件`;
    case "interrupted":
    case "ended":
      return (
        {
          interrupted: t`已停止`, outcome_unknown: t`已中断，结果未确认`, detached_external: t`已转交终端`,
          failed: t`已交代，没做完`, paused_quota: t`已交代，没做完`, completed: t`已回复`,
        } as Record<string, string>
      )[status ?? ""] ?? t`这一轮已结束`;
    case "doing":
      return t`已交代，正在做`;
    default:
      return res.queued || res.held ? t`已交代，排队中` : t`已交代，正在做`;
  }
}

/** 直接答了的那几种，没有新的事在做。 */
const ANSWERED = ["status_reply", "stopped", "receipt"];
const SHORT = 5;

const SENDING = { mutationKey: ["send", "home"] };

export function OverviewPage() {
  const qc = useQueryClient();
  const [prompt, setPrompt] = useTextDraft("home");
  const [autoRoute, setAutoRoute] = useState(true);
  const [selectedTierId, setSelectedTierId] = useState("");
  const [override, setOverride] = useState<ComposerOverride>(EMPTY_OVERRIDE);
  const [permissionMode, setPermissionMode] = useState<PermissionMode>("default");
  const [bypassDismissed, setBypassDismissed] = useState(false);
  const [lastRoute, setLastRoute] = useState<{ res: SendChatResult; said: string; at: number } | null>(null);
  const replyRef = useRef<HTMLDivElement>(null);
  // 最近发的一句，离开这一页再回来也还在。没着落以前它不在输入框里，没发成才回去。
  const last = useMutationState({ filters: SENDING, select: (m) => m.state }).at(-1);
  const going = last?.status === "pending" ? (last.variables as string) : undefined;
  const sending = going !== undefined;
  // 没等到回音的那句要是不在输入框里，由 Unheard 写。
  const failed = last?.status === "error" && (answered(last.error) || last.variables === prompt) ? last.error : null;
  const [sendErr, setSendErr] = useFailure();
  useLayoutEffect(() => setSendErr(failed), [failed, setSendErr]);
  const lost = useUnheard("home");
  // 上一句还没着落就又按了发送。
  const [early, setEarly] = useState<string>();

  // The composer stays fixed below its own scroll pane. Reveal what came of the last message
  // once, without jumping again when the dashboard refreshes.
  useLayoutEffect(() => {
    const still = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    replyRef.current?.scrollIntoView({ block: "nearest", behavior: still ? "auto" : "smooth" });
  }, [lastRoute]);

  const handlePermissionChange = (next: PermissionMode) => {
    setPermissionMode(next);
    setBypassDismissed(false);
  };

  const statusQ = useQuery({ queryKey: ["status"], queryFn: api.status });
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

  const sendMut = useMutation({
    ...SENDING,
    gcTime: Infinity, // 离开多久再回来，没发成的都还写着
    mutationFn: (said: string) => {
      const overridden = hasComposerOverride(override);
      const payload = {
        prompt: said.trim(),
        tier: selectedTierId || undefined,
        node: overridden && override.node ? override.node : undefined,
        harness: overridden && override.harness ? override.harness : undefined,
        model: overridden && override.model ? override.model : undefined,
        effort: overridden && override.effort ? override.effort : undefined,
        permission_mode: permissionMode,
      };
      return sendDraft("home", [], (external_msg_id) => (autoRoute ? api.intakeSend : api.sendChat)({ ...payload, external_msg_id }), said);
    },
    onSuccess: (res, sent) => {
      setPrompt((current) => (current === sent ? "" : current));
      setOverride(EMPTY_OVERRIDE);
      since.current = "";
      setLastRoute(res.asking ? null : { res, said: sent, at: Date.now() });
      void qc.invalidateQueries({ queryKey: ["routeQuestions"] });
      void qc.invalidateQueries({ queryKey: ["threads"] });
      void qc.invalidateQueries({ queryKey: ["progress"] });
      void qc.invalidateQueries({ queryKey: ["status"] });
    },
    // 不知道送到没有的，不能跟后来写的并成一句，见 Unheard。
    onError: (e: Error, sent) =>
      setPrompt((current) => (current === sent || !current ? sent : answered(e) ? sent + "\n" + current : current)),
  });

  const threads = threadsQ.data ?? [];
  const progressQ = useWorkStatus();
  const progress = progressQ.data;
  const now = progressQ.dataUpdatedAt;
  const titleOf = useWorkTitle();
  const waits = progress?.owner ?? [];
  const owner = useOwnerRows(waits.slice(0, SHORT).map((item) => ({ ...item, title: titleOf(item) })), now);
  const itemOf = (id: string) => progress && [...progress.owner, ...progress.doing].find((i) => i.thread_id === id);
  const nodes = nodesQ.data ?? [];
  const missions = (missionsQ.data ?? []).filter(m => !["completed", "archived"].includes(m.Status));
  const triggers = (triggersQ.data ?? []).filter(t => t.kind !== "condition");
  const st = statusQ.data;
  const activeSlots = st?.slot_status.active ?? 0;
  const slotCap = st?.slot_status.slot_cap ?? 2;
  const nodesOnline = st?.nodes_online ?? 0;
  const noOnlineNodes = !!st && nodesOnline === 0;
  const channels = [feishuStQ, triggersQ, classifierQ];
  const text = prompt === going ? "" : prompt;
  // 连按两下时，第二下赶在页面重画之前，sending 还是旧的，所以发的那一刻再查一次。
  const send = (said = text) => {
    if (sending) setEarly(text.trim() && going);
    else if (!noOnlineNodes && said.trim() && !qc.isMutating(SENDING)) sendMut.mutate(said);
  };
  const reusePct = ((st?.telemetry.prefix_reuse_rate ?? 0) * 100).toFixed(1);
  const enabledTriggers = triggers.filter((t) => t.enabled && !t.paused_by_restore).length;
  const pausedRestoreTriggers = triggers.filter((t) => t.paused_by_restore).length;
  const feishuRunning = feishuStQ.data?.running ?? false;
  const sent = lastRoute && !ANSWERED.includes(lastRoute.res.route_action ?? "") && lastRoute.res.thread_id;
  const sentTo = threads.find((th) => th.ID === sent);
  const sentNow = sentTo && threadActivity(sentTo, progress);
  // 接着一条说完的对话说，刚发出去时读到的还是上一轮的样子。
  const fresh = lastRoute && Math.min(threadsQ.dataUpdatedAt, now) > lastRoute.at;
  // 前一轮没说完，这句先存着。它自己发没发出，跟那一轮的结果是两回事。
  const kept = !!sent && !!lastRoute.res.held;
  const keptQ = useQuery({ queryKey: ["thread", sent], queryFn: ({ signal }) => api.threadDetail(sent as string, "", signal), enabled: kept });
  const said = lastRoute?.said.trim();
  const keptIn = kept && keptQ.dataUpdatedAt > lastRoute.at ? keptQ.data : undefined;
  const words = keptIn?.followups?.filter((w) => w.text === said).at(-1);
  // 不在等着的里面，从存下那时起对话里也没有这一句，就是在别处删掉了。
  const since = useRef("");
  if (words) since.current = words.at;
  const dropped = keptIn && !words && !keptIn.messages?.some((m) => m.SenderType === "user" && m.Content === said && Date.parse(m.CreatedAt) >= Date.parse(since.current || m.CreatedAt));
  const resend = useMutation({ mutationFn: api.resendWords, onSettled: () => qc.invalidateQueries({ queryKey: ["thread", sent] }) });
  const classifier = !classifierQ.data ? "—" : classifierQ.data.on ? classifierQ.data.candidates[0]?.model || t`已开启` : t`未开启`;

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {progress && <OwnerAsk owner={owner} data={progress} />}
      <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-[var(--hairline)] px-5 max-md:px-4">
        <div className="flex min-w-0 items-center gap-2">
          <span className="text-[13.5px] font-semibold">{t`总台`}</span>
          <Badge size="sm" tone="info" dot={activeSlots > 0} live={activeSlots > 0}>{st ? t`正在做 ${activeSlots}/${slotCap}` : t`正在做 —`}
          </Badge>
          <Badge size="sm" className="hidden xl:inline-flex">{t`有缓存读取的记录 ${st?.telemetry.event_count ? reusePct+"%" : "—"}`}</Badge><Badge size="sm" className="hidden sm:inline-flex">{t`分类器: ${classifier}`}</Badge>
        </div>
        <span className="hidden shrink-0 text-[12px] text-[var(--ink-3)] sm:inline">
          {st
            ? t`${!feishuStQ.data ? t`飞书 —` : feishuStQ.data.configured ? (feishuRunning ? t`飞书运行中` : feishuStQ.data?.last_error ? t`飞书异常` : t`飞书已停止`) : t`飞书未接入`} · ${st.nodes_online}/${st.nodes_total} 设备在线`
            : isUnread(statusQ) ? t`没读到` : t`加载中…`}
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
              role="status"
              className="alex-fade-in flex scroll-my-3 items-start gap-2.5 rounded-xl border border-[var(--working)]/30 bg-[var(--working-soft)] px-4 py-3 text-[13px]"
              data-route-banner
            >
              <Compass className="mt-0.5 size-4 shrink-0 text-[var(--working-fg)]" strokeWidth={1.75} />
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-semibold text-[var(--working-fg)]">
                    {sent ? handedOver(lastRoute.res, sentTo?.Status, fresh ? sentNow : undefined, itemOf(sent), dropped ? "dropped" : words) : t`Alex 的回答`}
                  </span>
                  {lastRoute.res.route_backend && (
                    <Badge size="sm" tone="info">
                      {routedBy(lastRoute.res.route_backend)}
                      {lastRoute.res.route_confidence && lastRoute.res.route_backend !== "owner" ? ` · ${(lastRoute.res.route_confidence * 100).toFixed(0)}%` : ""}
                    </Badge>
                  )}
                  {words?.status === "unsent" && (
                    <Button variant="secondary" size="sm" loading={resend.isPending} onClick={() => resend.mutate(words.id)}>{t`重发`}</Button>
                  )}
                  {lastRoute.res.thread_id && (
                    <Link href={`/c/${lastRoute.res.thread_id}`} className={linkClass}>{sent ? t`打开` : t`查看记录`}<MoveUpRight size={12} /></Link>
                  )}
                </div>
                <div className="mt-1 text-[12.5px] text-[var(--ink-2)] [overflow-wrap:anywhere]">
                  {sent && (
                    <div className="line-clamp-3 whitespace-pre-wrap">
                      「{lastRoute.said}」{lastRoute.res.route_reason && ` · ${lastRoute.res.route_reason}`}
                    </div>
                  )}
                  {words?.note || (!kept && lastRoute.res.status_text && <MarkdownMessage content={lastRoute.res.status_text} />)}
                  {resend.isError && <div role="alert" className="text-[var(--danger-fg)]">{resend.error.message}</div>}
                </div>
              </div>
              <IconButton
                label={t`关闭分流提示`}
                size="sm"
                onClick={() => setLastRoute(null)}
                icon={<X className="size-3.5" strokeWidth={1.75} />}
              />
            </div>
          )}

          <RouteQuestions onPicked={(res, said) => setLastRoute({ res, said, at: Date.now() })} />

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
                  title={t`等你`}
                  description={t`要你批准、确认或决定的事`}
                  action={<Badge tone={waits.length > 0 ? "warning" : "neutral"}>{progress ? waits.length : "—"}</Badge>}
                />
                <CardContent>
                  <div data-owner-card>
                    {progress ? (
                      <OwnerList owner={owner} data={progress} now={now} className="flex flex-col divide-y divide-[var(--hairline)]" />
                    ) : (
                      <Reading of={progressQ} />
                    )}
                    {progress && !owner.rows.length && <div className="py-1 text-[13px] text-[var(--ink-3)]">{t`没有需要你决定的事`}</div>}
                    {waits.length > SHORT && <Link href="/progress?show=owner" className={linkClass + " mt-3"}>{t`查看全部 · ${waits.length}`}</Link>}
                    <OwnerReceipt owner={owner} />
                  </div>
                </CardContent>
              </Card>

              <Card>
                <CardHeader
                  title={t`最近的对话`}
                  description={t`来自 Web、飞书 @bot 与 Trigger 的统一时间线`}
                  action={<Link href="/c" className="text-[12px] text-[var(--working-fg)] no-underline hover:underline">{t`全部对话`}</Link>}
                />
                <CardContent>
                  {!threadsQ.data ? (
                    <Reading of={threadsQ} />
                  ) : threads.length === 0 ? (
                    <EmptyState bare title={t`还没有对话`} text={t`在下方输入框发送第一条任务，或先启动设备。`} />
                  ) : (
                    <div className="flex flex-col divide-y divide-[var(--hairline)]">
                      {threads.slice(0, 8).map((th) => {
                        const activity = threadActivity(th, progress);
                        const item = itemOf(th.ID);
                        const sm = threadStatusMeta(th, activity, item);
                        const note =
                          activity.state === "doing"
                            ? item && (pace(item, now) || activity.note)
                            : ["owner", "waiting"].includes(activity.state) && activity.note;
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
                                  {note && <span className="truncate" data-pace={activity.state === "doing" ? "" : undefined}>{note} · </span>}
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
                    {channels.some(isUnread) && <Unread of={channels} />}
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
                        {!feishuStQ.data ? "—" : feishuRunning ? t`运行中` : feishuStQ.data?.last_error ? t`异常` : feishuStQ.data?.configured ? t`已停止` : t`未接入`}
                      </Badge>
                    </Link>
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[var(--ink-2)]">{t`活跃触发器`}</span>
                      <span className="font-mono text-[12px] tabular-nums text-[var(--ink-3)]">
                        {triggersQ.data ? t`${enabledTriggers} 启用${pausedRestoreTriggers > 0 ? t` · ${pausedRestoreTriggers} 待恢复` : ""}` : "—"}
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
                  {!nodesQ.data ? (
                    <Reading of={nodesQ} />
                  ) : nodes.length === 0 ? (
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
                  {!missionsQ.data ? (
                    <Reading of={missionsQ} />
                  ) : missions.length === 0 ? (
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
          {!sending && <Unheard id="home" lost={lost.others} again={noOnlineNodes ? undefined : (it) => send(it.text)} />}
          {going && (
            <div role="status" data-sending className="alex-fade-in flex min-w-0 items-center gap-2 px-1 text-[12.5px] text-[var(--ink-2)]">
              <Spinner size={12} />
              <span className="shrink-0">{autoRoute ? t`在想这句放哪儿` : t`正在交出去`}</span>
              <span className="min-w-0 truncate text-[var(--ink-3)]">「{going}」</span>
            </div>
          )}
          <div
            className={`rounded-xl border bg-[var(--card)] p-2.5 max-md:p-2 ${
              permissionMode === "bypass"
                ? "border-[var(--danger)]/45"
                : "border-[var(--border-strong)]"
            }`}
          >
          <TextArea
            value={text}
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
            onKeyDown={sendOnEnter(() => send())}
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
              className="ml-auto shrink-0 whitespace-nowrap aria-disabled:opacity-40"
              iconRight={<ArrowUp className="size-3.5" strokeWidth={1.75} />}
              disabled={noOnlineNodes || !text.trim()}
              aria-disabled={sending || undefined}
              onClick={() => send()}
            >{t`发送`}</Button>
          </div>
          {sending ? early === going && <div role="status" className="mt-1.5 text-[12px] text-[var(--ink-2)]">{t`上一句还在安排，安排好再发这句。`}</div>
            : (sendErr || lost.here) && <div role="alert" className="mt-1.5 text-[12px] text-[var(--danger-fg)]">{sendErr ?? unheard()}</div>}
          </div>
        </div>
      </div>
    </div>
  );
}
