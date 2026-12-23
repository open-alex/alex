import { t } from "@lingui/core/macro";
import { Trans } from "@lingui/react/macro";
import { useWorkStatus } from "@/lib/workStatus";
import { WaitHistory } from "@/components/WaitContext";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, Clock, Pencil, Play, Plus, Trash2, X } from "lucide-react";
import { useCallback, useEffect, useState } from "react";
import { api, type FeishuConfig, type TriggerInfo } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { EmptyState } from "@/components/affect/empty-state-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { BudgetNotice } from "@/components/BudgetNotice";
import { TriggerDrawer, type TriggerEdit } from "@/components/TriggerDrawer";
import { ChannelLogo } from "@/components/brand/ProductLogo";
import { formatRunTime } from "@/components/models/modelUtils";

// 早先能建“事件”类型，但从来没有东西会触发它，只留下手动触发和删除。
const byHand = (tr: TriggerInfo) => !["cron", "once", "interval"].includes(tr.kind);

export function AutomationsPage() {
  const qc = useQueryClient();
  const [tab, setTab] = useState<"triggers" | "feishu">("triggers");
  const [drawer, setDrawer] = useState<TriggerEdit | null>(null);
  const [actionMsg, setActionMsg] = useState<string | null>(null);

  // Feishu form state
  const [feishuDraft, setFeishuDraft] = useState<FeishuConfig>({
    enabled: false,
    mode: "lark_cli",
    base_url: "",
    context_window: 10,
    default_tier: "workhorse",
  });
  const [feishuDirty, setFeishuDirty] = useState(false);
  const [feishuSaved, setFeishuSaved] = useState(false);

  // Refetching also moves "today" and "tomorrow" on while the page stays open.
  const triggersQ = useQuery({ queryKey: ["triggers"], queryFn: api.triggers, refetchInterval: 60_000 });
  const tiersQ = useQuery({ queryKey: ["tiers"], queryFn: api.tiers });
  const feishuCfgQ = useQuery({ queryKey: ["feishu"], queryFn: api.feishuConfig });
  const feishuStQ = useQuery({ queryKey: ["feishuStatus"], queryFn: api.feishuStatus });

  useEffect(() => {
    if (!feishuCfgQ.data || feishuDirty) return;
    setFeishuDraft(feishuCfgQ.data);
  }, [feishuCfgQ.data, feishuDirty]);

  const closeDrawer = useCallback(() => setDrawer(null), []);

  const flash = (msg: string) => {
    setActionMsg(msg);
    window.setTimeout(() => setActionMsg((prev) => (prev === msg ? null : prev)), 2500);
  };

  const fireMut = useMutation({
    mutationFn: (id: string) => api.fireTrigger(id),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ["triggers"] });
      flash(res.coalesced ? t`已按 coalesce_key 合并本次触发` : t`触发器已执行`);
    },
    onError: (e: Error) => setActionMsg(t`触发失败: ${e.message}`),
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

  const resumeMut = useMutation({
    mutationFn: (tr: TriggerInfo) => api.resumeTrigger(tr.id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["triggers"] });
      flash(t`已恢复触发器`);
    },
    onError: (e: Error, tr) => setDrawer({ trigger: tr, then: "resume", problem: e.message }),
  });

  const deleteMut = useMutation({
    mutationFn: (id: string) => api.deleteTrigger(id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["triggers"] });
      flash(t`已删除触发器`);
    },
  });

  const saveFeishuMut = useMutation({
    mutationFn: () => api.updateFeishuConfig(feishuDraft),
    onSuccess: () => {
      setFeishuDirty(false);
      setFeishuSaved(true);
      void qc.invalidateQueries({ queryKey: ["feishu"] });
      void qc.invalidateQueries({ queryKey: ["feishuStatus"] });
      window.setTimeout(() => setFeishuSaved(false), 1800);
    },
  });

  const toggleFeishuRunMut = useMutation({
    mutationFn: (running: boolean) => (running ? api.stopFeishu() : api.startFeishu()),
    onError: (e: Error) => setActionMsg(t`切换监听失败，${e.message}`),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["feishuStatus"] });
    },
  });

  const triggers = (triggersQ.data ?? []).filter(trigger => trigger.kind !== "condition");
  const progress = useWorkStatus();
  const tiers = tiersQ.data?.tiers ?? [];
  const pausedRestoreCount = triggers.filter((tr) => tr.paused_by_restore && !byHand(tr)).length;
  const feishuRunning = feishuStQ.data?.running ?? false;

  const tierOptions = tiers.length > 0
    ? tiers.map((tier) => ({ value: tier.id, label: tier.is_default ? t`${tier.name} · 默认` : tier.name, description: tier.id }))
    : [
        { value: "fast", label: t`便宜快速`, description: "fast" },
        { value: "workhorse", label: t`日常主力`, description: "workhorse" },
        { value: "review", label: t`独立把关`, description: "review" },
        { value: "frontier", label: t`最强推理`, description: "frontier" },
      ];

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-[var(--hairline)] px-5 max-md:px-4">
        <div className="flex min-w-0 items-center gap-2">
          <Clock className="size-4 shrink-0 text-[var(--ink-2)]" strokeWidth={1.75} />
          <h1 className="m-0 truncate text-[13.5px] font-semibold">{t`自动化与渠道`}</h1>
          <Badge size="sm" className="hidden shrink-0 sm:inline-flex">{t`${triggers.length} 触发器`}</Badge>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <div className="hidden sm:block">
            <SegmentedControl
              size="sm"
              kind="tabs"
              variant="tray"
              value={tab}
              onChange={(v) => setTab(v as "triggers" | "feishu")}
              options={[
                { value: "triggers", label: t`定时与触发器` },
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
              <span className="hidden sm:inline">{t`新建触发器`}</span>
              <span className="sm:hidden">{t`新建`}</span>
            </Button>
          )}
        </div>
      </header>

      <div className="flex-1 overflow-y-auto px-6 py-5 max-md:px-4">
        <div className="mx-auto flex max-w-[1120px] flex-col gap-5">
          {/* Mobile tab switcher */}
          <div className="sm:hidden">
            <SegmentedControl
              size="sm"
              kind="tabs"
              variant="tray"
              fullWidth
              value={tab}
              onChange={(v) => setTab(v as "triggers" | "feishu")}
              options={[
                { value: "triggers", label: t`定时与触发器`, count: triggers.length },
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
              {pausedRestoreCount > 0 && (
                <div className="flex items-start gap-2.5 rounded-xl border border-[var(--attention)]/35 bg-[var(--attention-soft)] px-4 py-3 text-[13px]">
                  <AlertTriangle className="mt-0.5 size-4 shrink-0 text-[var(--attention-fg)]" strokeWidth={1.75} />
                  <div className="min-w-0 flex-1">
                    <div className="font-semibold text-[var(--attention-fg)]">
                      {t`${pausedRestoreCount} 个触发器因备份恢复处于暂停态（paused_by_restore）`}</div>
                    <div className="mt-0.5 text-[12px] text-[var(--ink-2)]">{t`确认目标环境安全后，请手动点击「恢复」才会重新按时间运行。`}</div>
                  </div>
                </div>
              )}

              <Card>
                <CardHeader
                  title={t`定时任务`}
                  description={t`到点自己运行的任务。`}
                  action={<Badge size="sm">{triggers.length}</Badge>}
                />
                <CardContent>
                  {triggersQ.isLoading ? (
                    <div className="flex items-center gap-2 py-4 text-[var(--ink-3)]"><Spinner size={14} />{" "}{t`加载触发器…`}</div>
                  ) : triggers.length === 0 ? (
                    <EmptyState
                      bare
                      title={t`暂无触发器`}
                      text={t`点击下方按钮配置定时巡检或单次任务。`}
                      action={
                        <Button
                          variant="primary"
                          size="sm"
                          icon={<Plus className="size-3.5" strokeWidth={1.75} />}
                          onClick={() => setDrawer({})}
                        >{t`新建触发器`}</Button>
                      }
                    />
                  ) : (
                    <div className="divide-y divide-[var(--hairline)]">
                      {triggers.map((tr: TriggerInfo) => (
                        <div
                          key={tr.id}
                          className="flex flex-wrap items-center justify-between gap-4 max-md:gap-2 py-3 first:pt-0 last:pb-0"
                          data-trigger-row={tr.name}
                        >
                          <div className="min-w-0 flex-1 max-md:basis-full">
                            <div className="flex flex-wrap items-center gap-2">
                              <span className="text-[13.5px] font-semibold text-[var(--ink)]">{tr.name}</span>
                              <Badge size="sm" tone={tr.kind === "cron" ? "info" : "neutral"}>{tr.kind}</Badge>
                              <span className="font-mono text-[11.5px] text-[var(--ink-3)]">
                                {byHand(tr) ? tr.event_topic : tr.schedule_expr || "—"}
                              </span>
                              {byHand(tr) ? (
                                <Badge size="sm" tone="neutral" dot>{t`不会自动运行`}</Badge>
                              ) : tr.paused_by_restore ? (
                                <Badge size="sm" tone="warning" dot>{t`已暂停`}</Badge>
                              ) : tr.enabled ? (
                                <Badge size="sm" tone="success" dot>{t`启用`}</Badge>
                              ) : (
                                <Badge size="sm" tone="neutral" dot>{t`未启用`}</Badge>
                              )}
                            </div>
                            <div className="mt-1 flex flex-wrap items-center gap-2 text-[12px] text-[var(--ink-3)]">
                              <span className="font-mono tabular-nums">{t`档位 ${tr.tier || "fast"}`}</span>
                              <span>·</span>
                              <span className="tabular-nums">{t`已运行 ${tr.run_count} 次`}</span>
                              {tr.enabled && !tr.paused_by_restore && tr.next_run_at && new Date(tr.next_run_at).getTime() > Date.now() && (
                                <>
                                  <span>·</span>
                                  <span>{t`下次 ${formatRunTime(tr.next_run_at, triggersQ.dataUpdatedAt)}`}</span>
                                </>
                              )}
                              {tr.coalesce_key && (
                                <>
                                  <span>·</span>
                                  <span
                                    className={`font-mono text-[11px] ${tr.coalesced_count > 0 ? "text-[var(--attention-fg)]" : "text-[var(--ink-3)]"}`}
                                  >{t`合并键 ${tr.coalesce_key}${tr.coalesced_count > 0 ? t`（已合并 ${tr.coalesced_count}）` : ""}`}
                                  </span>
                                </>
                              )}
                              {tr.last_error && (
                                <>
                                  <span>·</span>
                                  <span className="min-w-0 break-words text-[var(--danger-fg)]">{tr.last_error}</span>
                                </>
                              )}
                            </div>
                          </div>

                          <div className="flex shrink-0 items-center gap-1.5">
                            {tr.paused_by_restore && !byHand(tr) ? (
                              <Button
                                variant="primary"
                                size="sm"
                                disabled={resumeMut.isPending}
                                onClick={() => resumeMut.mutate(tr)}
                              >{t`恢复`}</Button>
                            ) : (
                              <>
                                <Button
                                  variant="secondary"
                                  size="sm"
                                  icon={<Play className="size-3" strokeWidth={1.75} />}
                                  disabled={fireMut.isPending}
                                  onClick={() => fireMut.mutate(tr.id)}
                                >{t`触发`}</Button>
                                {!byHand(tr) && (
                                  <Button variant="ghost" size="sm" disabled={toggleMut.isPending} onClick={() => toggleMut.mutate(tr)}>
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
                              disabled={deleteMut.isPending}
                              onClick={() => deleteMut.mutate(tr.id)}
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
            <div className="max-w-[560px]">
              {/* Feishu: Feishu IM Connector summary -> single source of truth at /channels */}
              <Card className="flex flex-col">
                <CardHeader
                  icon={<ChannelLogo channel="feishu" size="md" variant="tile" />}
                  title={t`飞书 / Lark 渠道`}
                  description={t`扫码一键创建、OpenLark WebSocket 长连接与 Vault 凭证管理已收口至独立「渠道」页面。`}
                  action={
                    <Badge
                      size="sm"
                      tone={feishuRunning ? "success" : feishuStQ.data?.last_error ? "danger" : "neutral"}
                      dot
                    >
                      {feishuRunning ? t`运行中` : feishuStQ.data?.last_error ? t`异常` : feishuStQ.data?.configured ? t`已停止` : t`未接入`}
                    </Badge>
                  }
                />
                <CardContent className="flex flex-1 flex-col justify-between gap-4">
                  <div className="flex flex-col gap-3 text-[12.5px] text-[var(--ink-2)]">
                    <div className="rounded-lg border border-[var(--border)] bg-[var(--sunken)]/70 px-3.5 py-2.5">
                      <div><Trans>当前模式：<span className="font-mono">{feishuStQ.data?.mode || "ws"}</span></Trans></div>
                      <div className="mt-1 text-[var(--ink-3)]">{t`支持手机扫码一键建应用、手动 3 步引导及连通性测试；外部文本自动以随机 nonce 包裹防注入。`}</div>
                    </div>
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
                    >{t`前往渠道接入与管理`}</a>
                  </div>
                </CardContent>
              </Card>
            </div>
          )}
        </div>
      </div>

      {drawer && <TriggerDrawer {...drawer} tiers={tierOptions} onClose={closeDrawer} onSaved={flash} />}
    </div>
  );
}
