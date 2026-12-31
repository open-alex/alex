import "@/styles/graphite.css";
import "@/pages/preferences.css";
import { language } from "@/i18n";
import { t } from "@lingui/core/macro";
import { useWorkStatus } from "@/lib/workStatus";
import { PageHead } from "@/components/shell/PageHead";
import { isUnread, Unread } from "@/components/Unread";
import { WaitHistory } from "@/components/WaitContext";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, Pause, Pencil, Play, Plus, Trash2, X } from "lucide-react";
import { useCallback, useState } from "react";
import { Link } from "wouter";
import { api, type TriggerInfo } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { AlertDialog } from "@/components/affect/dialog-clean";
import { EmptyState } from "@/components/affect/empty-state-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { BudgetNotice } from "@/components/BudgetNotice";
import { useUnavailableTiers } from "@/components/models/availability";
import { TriggerDrawer, type TriggerEdit } from "@/components/TriggerDrawer";
import { ChannelLogo } from "@/components/brand/ProductLogo";
import { formatDayTime, formatRunTime } from "@/components/models/modelUtils";

// 早先能建“事件”类型，但从来没有东西会触发它，只留下手动运行和删除。
const byHand = (tr: TriggerInfo) => !["cron", "once", "interval"].includes(tr.kind);

// 到点只说一句话，不起执行器。
const reminds = (tr: TriggerInfo) => tr.action === "remind";

const UNDER_WAY = ["running", "queued", "offline"];

// 只一次的已经过去了，排到最后，免得挡住还会来的。
const over = (tr: TriggerInfo) => tr.kind === "once" && !tr.enabled && !!tr.last_run && !UNDER_WAY.includes(tr.last_run.status);

function LastRun({ tr, now }: { tr: TriggerInfo; now: number }) {
  const last = tr.last_run;
  if (!last) return null;
  const tone = last.status === "failed" || last.status === "unknown" ? "text-[var(--danger-fg)]" : UNDER_WAY.includes(last.status) ? "text-[var(--working-fg)]" : "";
  return (
    <div className="mt-1 flex min-w-0 flex-wrap items-center gap-x-1.5 text-[12px] text-[var(--ink-3)]" data-last-run={last.status}>
      <span className="tabular-nums">{t`上次 ${formatDayTime(last.at, now)}`}</span>
      <span className={tone}>{last.status === "failed" ? t`没做成：${last.words}` : last.words}</span>
      <span aria-hidden>·</span>
      <Link href={`/c/${last.thread_id}`} className="text-[var(--ink-2)] underline decoration-[var(--border-strong)] underline-offset-2 hover:text-[var(--ink)]">
        {last.status === "done" && !reminds(tr) ? t`看结果` : t`看对话`}
      </Link>
    </div>
  );
}

export function AutomationsPage() {
  const qc = useQueryClient();
  const [tab, setTab] = useState<"triggers" | "feishu">("triggers");
  const [drawer, setDrawer] = useState<TriggerEdit | null>(null);
  const [actionMsg, setActionMsg] = useState<string | null>(null);

  const [deleting, setDeleting] = useState<TriggerInfo | null>(null);
  const [asked, setAsked] = useState(false);

  // Refetching also moves "today" and "tomorrow" on while the page stays open.
  const triggersQ = useQuery({ queryKey: ["triggers"], queryFn: api.triggers, refetchInterval: 60_000 });
  const tiersQ = useQuery({ queryKey: ["tiers"], queryFn: api.tiers });
  const projectsQ = useQuery({ queryKey: ["projects"], queryFn: api.projects });
  const feishuStQ = useQuery({ queryKey: ["feishuStatus"], queryFn: api.feishuStatus });

  // 总开关和每个任务自己的开关分开存，恢复后各回各的。
  const allPaused = useQuery({ queryKey: ["triggers", "paused"], queryFn: api.triggersPaused }).data;

  const closeDrawer = useCallback(() => setDrawer(null), []);

  const flash = (msg: string) => {
    setActionMsg(msg);
    window.setTimeout(() => setActionMsg((prev) => (prev === msg ? null : prev)), 2500);
  };

  const fireMut = useMutation({
    mutationFn: (id: string) => api.fireTrigger(id),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ["triggers"] });
      flash(reminds(res.trigger) ? t`已提醒「${res.trigger.name}」` : !res.coalesced ? t`开始运行「${res.trigger.name}」` : res.again ? t`上一轮还没跑完，等它做完再跑一次` : t`上一轮还没跑完，没有再开一轮`);
    },
    onError: (e: Error) => setActionMsg(t`没跑成：${e.message}`),
  });

  const toggleMut = useMutation({
    mutationFn: (tr: TriggerInfo) => api.updateTrigger(tr.id, { enabled: !tr.enabled }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["triggers"] });
    },
    onError: (e: Error, tr) => {
      if (tr.enabled) setActionMsg(e.message);
      else setDrawer({ trigger: tr, then: "enable", problem: e.message });
    },
  });

  const pauseAllMut = useMutation({
    mutationFn: api.pauseTriggers,
    onSuccess: () => qc.invalidateQueries({ queryKey: ["triggers"] }),
    onError: (e: Error, pause) => setActionMsg(pause ? t`没能全部暂停：${e.message}` : t`没能全部恢复：${e.message}`),
  });

  const resumeMut = useMutation({
    mutationFn: (tr: TriggerInfo) => api.resumeTrigger(tr.id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["triggers"] });
      flash(t`已恢复`);
    },
    onError: (e: Error, tr) => setDrawer({ trigger: tr, then: "resume", problem: e.message }),
  });

  const deleteMut = useMutation({
    mutationFn: (tr: TriggerInfo) => api.deleteTrigger(tr.id),
    onSuccess: (_, tr) => {
      void qc.invalidateQueries({ queryKey: ["triggers"] });
      flash(t`已删掉「${tr.name}」`);
    },
  });
  const askToDelete = (tr: TriggerInfo) => {
    deleteMut.reset();
    setDeleting(tr);
    setAsked(true);
  };

  const toggleFeishuRunMut = useMutation({
    mutationFn: (running: boolean) => (running ? api.stopFeishu() : api.startFeishu()),
    onError: (e: Error) => setActionMsg(t`切换监听失败，${e.message}`),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["feishuStatus"] });
    },
  });

  const triggers = (triggersQ.data ?? []).filter(trigger => trigger.kind !== "condition").sort((a, b) => Number(over(a)) - Number(over(b)));
  const progress = useWorkStatus();
  const tiers = tiersQ.data?.tiers ?? [];
  const pausedRestoreCount = triggers.filter((tr) => tr.paused_by_restore && !byHand(tr)).length;
  const feishuRunning = feishuStQ.data?.running ?? false;

  const disabledTiers = useUnavailableTiers(tiers);
  const tierOptions = tiers.length > 0
    ? tiers.map((tier) => ({ value: tier.id, label: tier.is_default ? t`${tier.name} · 默认` : tier.name, description: language === "en" ? tier.id : undefined, disabled: disabledTiers.has(tier.id) }))
    : [
        { value: "fast", label: t`便宜快速`, description: language === "en" ? "fast" : undefined },
        { value: "workhorse", label: t`日常主力`, description: language === "en" ? "workhorse" : undefined },
        { value: "review", label: t`独立把关`, description: language === "en" ? "review" : undefined },
        { value: "frontier", label: t`最强推理`, description: language === "en" ? "frontier" : undefined },
      ];

  return (
    <div className="graphite-page preferences-page automations-page flex min-h-0 min-w-0 flex-1 flex-col">
      <PageHead path="/automations" name={t`自动化与渠道`} note={triggersQ.data && <Badge size="sm" className="hidden shrink-0 sm:inline-flex">{t`${triggers.length} 个定时任务`}</Badge>}>
        <div className="hidden sm:block">
          <SegmentedControl
            size="sm"
            kind="tabs"
            variant="underline"
            value={tab}
            onChange={(v) => setTab(v as "triggers" | "feishu")}
            options={[
              { value: "triggers", label: t`定时任务` },
              { value: "feishu", label: t`飞书` },
            ]}
          />
        </div>
        {tab === "triggers" && triggers.length > 0 && (
          <Button
            variant="primary"
            size="sm"
            icon={<Plus className="size-3.5" strokeWidth={1.75} />}
            onClick={() => setDrawer({})}
          >
            <span className="hidden sm:inline">{t`新建定时任务`}</span>
            <span className="sm:hidden">{t`新建`}</span>
          </Button>
        )}
      </PageHead>

      <div className="page-body">
        <div className="preferences-body mx-auto flex max-w-[1020px] flex-col gap-5">
          {/* Mobile tab switcher */}
          <div className="sm:hidden">
            <SegmentedControl
              size="sm"
              kind="tabs"
              variant="underline"
              fullWidth
              value={tab}
              onChange={(v) => setTab(v as "triggers" | "feishu")}
              options={[
                { value: "triggers", label: t`定时任务`, count: triggersQ.data && triggers.length },
                { value: "feishu", label: t`飞书` },
              ]}
            />
          </div>

          {actionMsg && (
            <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--border-strong)] bg-[var(--sunken)] px-3.5 py-2 text-[12.5px] text-[var(--ink-2)]">
              <span>{actionMsg}</span>
              <IconButton label={t`关闭提示`} size="sm" onClick={() => setActionMsg(null)} icon={<X className="size-3.5" strokeWidth={1.75} />} />
            </div>
          )}

          {tab === "triggers" ? (
            <>
              <BudgetNotice reminds />
              {allPaused && (
                <div role="status" data-triggers-paused className="flex flex-wrap items-start gap-x-3 gap-y-2 rounded-xl border border-[var(--attention)]/35 bg-[var(--attention-soft)] px-4 py-3 text-[13px]">
                  <AlertTriangle className="mt-0.5 size-4 shrink-0 text-[var(--attention-fg)]" strokeWidth={1.75} />
                  <div className="min-w-[200px] flex-1">
                    <div className="font-semibold text-[var(--attention-fg)]">{t`定时任务全部暂停着`}</div>
                    <div className="mt-0.5 text-[12px] text-[var(--ink-2)]">{t`一个都不会开始。恢复后各自回到原来的开关，这期间过了的点不补；已经开始的那一轮照常做完。`}</div>
                  </div>
                  <Button variant="primary" size="sm" loading={pauseAllMut.isPending} onClick={() => pauseAllMut.mutate(false)}>{t`全部恢复`}</Button>
                </div>
              )}
              {pausedRestoreCount > 0 && (
                <div className="flex items-start gap-2.5 rounded-xl border border-[var(--attention)]/35 bg-[var(--attention-soft)] px-4 py-3 text-[13px]">
                  <AlertTriangle className="mt-0.5 size-4 shrink-0 text-[var(--attention-fg)]" strokeWidth={1.75} />
                  <div className="min-w-0 flex-1">
                    <div className="font-semibold text-[var(--attention-fg)]">
                      {t`${pausedRestoreCount} 个定时任务是从备份恢复的，先停着`}</div>
                    <div className="mt-0.5 text-[12px] text-[var(--ink-2)]">{t`确认原来那台电脑不再运行它们，再逐个点「恢复」，免得同一件事做两遍。`}</div>
                  </div>
                </div>
              )}

              <Card>
                <CardHeader
                  title={t`定时任务`}
                  description={t`到点提醒你，或者自己去做。在对话里说一声就能定，也能取消。`}
                  action={allPaused === false && triggers.length > 0 && (
                    <Button variant="ghost" size="sm" className="whitespace-nowrap" icon={<Pause className="size-3" strokeWidth={1.75} />} loading={pauseAllMut.isPending} onClick={() => pauseAllMut.mutate(true)}>{t`全部暂停`}</Button>
                  )}
                />
                <CardContent>
                  {triggersQ.isLoading ? (
                    <div className="flex items-center gap-2 py-4 text-[var(--ink-3)]"><Spinner size={14} />{" "}{t`正在加载…`}</div>
                  ) : isUnread(triggersQ) ? (
                    <Unread of={triggersQ} />
                  ) : triggers.length === 0 ? (
                    <EmptyState
                      bare
                      title={t`还没有定时任务`}
                      text={t`在对话里说一声就行，比如「提醒我明天早上 9 点交周报」，也可以在这里新建。`}
                      action={
                        <Button
                          variant="primary"
                          size="sm"
                          icon={<Plus className="size-3.5" strokeWidth={1.75} />}
                          onClick={() => setDrawer({})}
                        >{t`新建定时任务`}</Button>
                      }
                    />
                  ) : (
                    <div className="divide-y divide-[var(--hairline)]">
                      {triggers.map((tr: TriggerInfo) => (
                        <div
                          key={tr.id}
                          className="flex flex-wrap items-center justify-between gap-4 py-4 max-md:gap-2"
                          data-trigger-row={tr.name}
                        >
                          <div className="min-w-0 flex-1 max-md:basis-full">
                            <div className="flex flex-wrap items-center gap-2">
                              <span className="text-[13.5px] font-semibold text-[var(--ink)]">{tr.name}</span>
                              <span className={`text-[12px] text-[var(--ink-2)] ${byHand(tr) || tr.when === tr.schedule_expr ? "font-mono" : "tabular-nums"}`}>
                                {byHand(tr) ? tr.event_topic : tr.when}
                              </span>
                              {byHand(tr) ? (
                                <Badge size="sm" tone="neutral" dot>{t`不会自动运行`}</Badge>
                              ) : tr.paused_by_restore ? (
                                <Badge size="sm" tone="warning" dot>{t`已暂停`}</Badge>
                              ) : tr.enabled ? (
                                <Badge size="sm" tone="success" dot>{t`启用`}</Badge>
                              ) : over(tr) ? (
                                <Badge size="sm" tone="neutral" dot>{reminds(tr) ? t`已提醒` : t`已跑完`}</Badge>
                              ) : (
                                <Badge size="sm" tone="neutral" dot>{t`未启用`}</Badge>
                              )}
                            </div>
                            {tr.prompt && (
                              <p className="m-0 mt-1 truncate text-[12px] text-[var(--ink-2)]" title={tr.prompt}>
                                {reminds(tr) ? t`到点提醒你：${tr.prompt}` : t`到点去做：${tr.prompt}`}
                              </p>
                            )}
                            {tr.said && (
                              <p className="m-0 mt-1 flex min-w-0 text-[12px] text-[var(--ink-3)]" title={tr.said} data-said>
                                <Link href={`/c/${tr.thread_id}`} className="truncate text-inherit underline decoration-[var(--border-strong)] underline-offset-2 hover:text-[var(--ink)]">
                                  {t`你说的：「${tr.said}」`}
                                </Link>
                              </p>
                            )}
                            <div className="mt-1 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-[12px] text-[var(--ink-3)]">
                              {tr.project_id && !reminds(tr) && (
                                <>
                                  <span>{projectsQ.data?.find((p) => p.id === tr.project_id)?.name ?? t`项目`}</span>
                                  <span>·</span>
                                </>
                              )}
                              {!reminds(tr) && (
                                <>
                                  <span>{t`档位 ${tiers.find((x) => x.id === (tr.tier || "fast"))?.name ?? (tr.tier || "fast")}`}</span>
                                  <span>·</span>
                                </>
                              )}
                              <span className="tabular-nums">{reminds(tr) ? t`已提醒 ${tr.run_count} 次` : t`已运行 ${tr.run_count} 次`}</span>
                              {tr.enabled && !allPaused && !tr.paused_by_restore && tr.next_run_at && new Date(tr.next_run_at).getTime() > Date.now() && (
                                <>
                                  <span>·</span>
                                  <span>{t`下次 ${formatRunTime(tr.next_run_at, triggersQ.dataUpdatedAt)}`}</span>
                                </>
                              )}
                              {tr.report === "feishu" && (
                                <>
                                  <span>·</span>
                                  <span>{t`做完发到飞书私聊`}</span>
                                </>
                              )}
                              {tr.report === "back" && !reminds(tr) && (
                                <>
                                  <span>·</span>
                                  <span>{tr.news_only ? t`有新情况才告诉你` : t`做完告诉你`}</span>
                                </>
                              )}
                              {tr.coalesced_count > 0 && (
                                <>
                                  <span>·</span>
                                  <span className="tabular-nums">{t`上一轮没跑完，跳过 ${tr.coalesced_count} 次`}</span>
                                </>
                              )}
                            </div>
                            <LastRun tr={tr} now={triggersQ.dataUpdatedAt} />
                            {tr.waiting && <p className="m-0 mt-1 break-words text-[12px] text-[var(--attention-fg)]">{tr.waiting}</p>}
                            {tr.last_error && <p className="m-0 mt-1 break-words text-[12px] text-[var(--danger-fg)]">{tr.last_error}</p>}
                          </div>

                          <div className="trigger-actions flex flex-wrap items-center gap-1.5">
                            {tr.paused_by_restore && !byHand(tr) ? (
                              <Button
                                variant="primary"
                                size="sm"
                                className="whitespace-nowrap"
                                disabled={resumeMut.isPending}
                                onClick={() => resumeMut.mutate(tr)}
                              >{t`恢复`}</Button>
                            ) : (
                              <>
                                <Button
                                  variant="secondary"
                                  size="sm"
                                  className="whitespace-nowrap"
                                  icon={<Play className="size-3" strokeWidth={1.75} />}
                                  disabled={fireMut.isPending || allPaused}
                                  onClick={() => fireMut.mutate(tr.id)}
                                >{reminds(tr) ? t`现在提醒一次` : t`现在跑一次`}</Button>
                                {!byHand(tr) && (
                                  <Button variant="ghost" size="sm" className="whitespace-nowrap" disabled={toggleMut.isPending} onClick={() => toggleMut.mutate(tr)}>
                                    {tr.enabled ? t({ message: "停用", context: "按钮" }) : t({ message: "启用", context: "按钮" })}
                                  </Button>
                                )}
                              </>
                            )}
                            {!byHand(tr) && (
                              <IconButton
                                label={t`编辑 ${tr.name}`}
                                size="sm"
                                onClick={() => setDrawer({ trigger: tr })}
                                icon={<Pencil className="size-3.5" strokeWidth={1.75} />}
                              />
                            )}
                            <IconButton
                              label={t`删除 ${tr.name}`}
                              size="sm"
                              onClick={() => askToDelete(tr)}
                              icon={<Trash2 className="size-3.5" strokeWidth={1.75} />}
                            />
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                </CardContent>
              </Card>
              <WaitHistory conditions={progress.data?.conditions ?? []} />
              {progress.isError && <p role="alert">{t`事项等待暂时无法读取，请刷新重试。`}</p>}
            </>
          ) : (
            <div className="preferences-body max-w-[560px]">
              {/* Feishu: Feishu IM Connector summary -> single source of truth at /channels */}
              <Card className="flex flex-col">
                <CardHeader
                  icon={<ChannelLogo channel="feishu" size="md" variant="tile" />}
                  title={t`飞书 / Lark 渠道`}
                  description={t`在「渠道」页连接和管理飞书。`}
                  action={
                    <Badge
                      size="sm"
                      tone={feishuRunning ? "success" : feishuStQ.data?.last_error ? "danger" : "neutral"}
                      dot
                    >
                      {feishuRunning ? t`运行中` : feishuStQ.data?.last_error ? t`异常` : feishuStQ.data?.configured ? t`已停止` : feishuStQ.data ? t`未接入` : isUnread(feishuStQ) ? t`没读到` : t`加载中…`}
                    </Badge>
                  }
                />
                <CardContent className="flex flex-1 flex-col justify-between gap-4">
                  <div className="flex flex-col gap-3 text-[12.5px] text-[var(--ink-2)]">
                    {feishuStQ.data?.last_error && (
                      <div className="rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger-fg)]">
                        {feishuStQ.data.last_error}
                      </div>
                    )}
                  </div>

                  <div className="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--border)] pt-3">
                    <Button
                      variant="secondary"
                      size="sm"
                      className="shrink-0 whitespace-nowrap"
                      disabled={toggleFeishuRunMut.isPending || (!feishuRunning && !feishuStQ.data?.configured)}
                      onClick={() => toggleFeishuRunMut.mutate(feishuRunning)}
                    >
                      {feishuRunning ? t`停止监听` : t`启动监听`}
                    </Button>
                    <a
                      href="/channels"
                      className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-[var(--primary)] px-3 text-[12.5px] font-medium text-[var(--on-primary)] no-underline hover:bg-[var(--primary-hover)]"
                    >{t`去「渠道」页`}</a>
                  </div>
                </CardContent>
              </Card>
            </div>
          )}
        </div>
      </div>

      <AlertDialog
        open={asked}
        onOpenChange={setAsked}
        title={t`删掉「${deleting?.name ?? ""}」？`}
        description={t`以后不再运行。它跑过的对话都还在。`}
        cancelLabel={t`取消`}
        confirmLabel={t`删掉`}
        danger
        onConfirm={async () => {
          if (deleting) await deleteMut.mutateAsync(deleting);
        }}
      >
        {deleteMut.isError && <p role="alert" className="m-0 text-[12.5px] text-[var(--danger-fg)]">{t`没删掉：${deleteMut.error.message}`}</p>}
      </AlertDialog>

      {drawer && <TriggerDrawer {...drawer} tiers={tierOptions} onClose={closeDrawer} onSaved={flash} />}
    </div>
  );
}
