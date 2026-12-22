import { useWorkStatus } from "@/lib/workStatus";
import { WaitHistory } from "@/components/WaitContext";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { AlertTriangle, Clock, Play, Plus, Trash2, X } from "lucide-react";
import { useEffect, useState } from "react";
import { api, type FeishuConfig, type RouterConfig, type TriggerInfo } from "@/api/client";
import { Badge } from "@/components/affect/badge-clean";
import { Button } from "@/components/affect/button-clean";
import { Card, CardContent, CardHeader } from "@/components/affect/card-clean";
import { EmptyState } from "@/components/affect/empty-state-clean";
import { IconButton } from "@/components/affect/icon-button-clean";
import { SegmentedControl } from "@/components/affect/segmented-control-clean";
import { Select } from "@/components/affect/select-clean";
import { Spinner } from "@/components/affect/spinner-clean";
import { TextArea } from "@/components/affect/text-area-clean";
import { TextField } from "@/components/affect/text-field-clean";
import { ChannelLogo } from "@/components/brand/ProductLogo";
import { formatRunTime } from "@/components/models/modelUtils";

function routerBackendLabel(b?: string): string {
  switch (b) {
    case "jev":
      return "Jev";
    case "openai_small":
      return "Qwen-0.6B";
    default:
      return "规则";
  }
}

export function AutomationsPage() {
  const qc = useQueryClient();
  const [tab, setTab] = useState<"triggers" | "feishu">("triggers");
  const [drawerOpen, setDrawerOpen] = useState(false);

  // Trigger create form state
  const [trName, setTrName] = useState("");
  const [trKind, setTrKind] = useState<"cron" | "once" | "event" | "interval">("cron");
  const [trExpr, setTrExpr] = useState("0 9 * * *");
  const [trTopic, setTrTopic] = useState("");
  const [trCoalesce, setTrCoalesce] = useState("");
  const [trTier, setTrTier] = useState("fast");
  const [trMode, setTrMode] = useState<"new_session" | "enqueue">("new_session");
  const [trPrompt, setTrPrompt] = useState("");
  const [trErr, setTrErr] = useState<string | null>(null);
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

  // Router form state
  const [routerDraft, setRouterDraft] = useState<RouterConfig>({
    backend: "heuristic",
    endpoint: "",
    model: "",
    confidence_threshold: 0.62,
    timeout_ms: 2000,
  });
  const [threshold, setThreshold] = useState("0.62");
  const [timeoutMs, setTimeoutMs] = useState("2000");
  const thresholdValid = Number(threshold) > 0 && Number(threshold) <= 1;
  const timeoutValid = Number.isSafeInteger(Number(timeoutMs)) && Number(timeoutMs) > 0;
  const [routerApiKey, setRouterApiKey] = useState("");
  const [routerDirty, setRouterDirty] = useState(false);
  const [routerSaved, setRouterSaved] = useState(false);

  // Refetching also moves "today" and "tomorrow" on while the page stays open.
  const triggersQ = useQuery({ queryKey: ["triggers"], queryFn: api.triggers, refetchInterval: 60_000 });
  const tiersQ = useQuery({ queryKey: ["tiers"], queryFn: api.tiers });
  const feishuCfgQ = useQuery({ queryKey: ["feishu"], queryFn: api.feishuConfig });
  const feishuStQ = useQuery({ queryKey: ["feishuStatus"], queryFn: api.feishuStatus });
  const routerQ = useQuery({ queryKey: ["router"], queryFn: api.routerConfig });

  useEffect(() => {
    if (!feishuCfgQ.data || feishuDirty) return;
    setFeishuDraft(feishuCfgQ.data);
  }, [feishuCfgQ.data, feishuDirty]);

  useEffect(() => {
    if (!routerQ.data || routerDirty) return;
    setRouterDraft(routerQ.data);
    setThreshold(String(routerQ.data.confidence_threshold ?? 0.62));
    setTimeoutMs(String(routerQ.data.timeout_ms ?? 2000));
  }, [routerQ.data, routerDirty]);

  useEffect(() => {
    if (!drawerOpen) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") setDrawerOpen(false);
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [drawerOpen]);

  const flash = (msg: string) => {
    setActionMsg(msg);
    window.setTimeout(() => setActionMsg((prev) => (prev === msg ? null : prev)), 2500);
  };

  const createTrMut = useMutation({
    mutationFn: () =>
      api.createTrigger({
        name: trName.trim() || `${trKind}:${trKind === "event" ? trTopic : trExpr}`,
        kind: trKind,
        schedule_expr: trKind === "event" ? "" : trExpr.trim(),
        event_topic: trKind === "event" ? trTopic.trim() : "",
        coalesce_key: trCoalesce.trim(),
        tier: trTier,
        mode: trMode,
        prompt: trPrompt.trim(),
        enabled: true,
      }),
    onSuccess: () => {
      setDrawerOpen(false);
      setTrName("");
      setTrKind("cron");
      setTrExpr("0 9 * * *");
      setTrTopic("");
      setTrCoalesce("");
      setTrPrompt("");
      setTrErr(null);
      void qc.invalidateQueries({ queryKey: ["triggers"] });
      flash("已创建触发器");
    },
    onError: (e: Error) => setTrErr(e.message),
  });

  const fireMut = useMutation({
    mutationFn: (id: string) => api.fireTrigger(id),
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ["triggers"] });
      flash(res.coalesced ? "已按 coalesce_key 合并本次触发" : "触发器已执行");
    },
    onError: (e: Error) => setActionMsg(`触发失败: ${e.message}`),
  });

  const toggleMut = useMutation({
    mutationFn: ({ id, enabled }: { id: string; enabled: boolean }) =>
      api.updateTrigger(id, { enabled }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["triggers"] });
    },
  });

  const resumeMut = useMutation({
    mutationFn: (id: string) => api.resumeTrigger(id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["triggers"] });
      flash("已恢复触发器");
    },
  });

  const deleteMut = useMutation({
    mutationFn: (id: string) => api.deleteTrigger(id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["triggers"] });
      flash("已删除触发器");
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
    onError: (e: Error) => setActionMsg("切换监听失败，" + e.message),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ["feishuStatus"] });
    },
  });

  const saveRouterMut = useMutation({
    mutationFn: () =>
      api.updateRouterConfig({
        ...routerDraft,
        confidence_threshold: Number(threshold),
        timeout_ms: Number(timeoutMs),
        api_key: routerApiKey.trim() || undefined,
      }),
    onError: (e: Error) => setActionMsg("保存路由配置失败，" + e.message),
    onSuccess: (saved) => {
      qc.setQueryData(["router"], saved);
      setRouterDirty(false);
      setRouterApiKey("");
      setRouterSaved(true);
      void qc.invalidateQueries({ queryKey: ["router"] });
      window.setTimeout(() => setRouterSaved(false), 1800);
    },
  });

  const triggers = (triggersQ.data ?? []).filter(t => t.kind !== "condition");
  const progress = useWorkStatus();
  const tiers = tiersQ.data?.tiers ?? [];
  const pausedRestoreCount = triggers.filter((t) => t.paused_by_restore).length;
  const feishuRunning = feishuStQ.data?.running ?? false;

  const tierOptions = tiers.length > 0
    ? tiers.map((t) => ({ value: t.id, label: t.is_default ? `${t.name} · 默认` : t.name, description: t.id }))
    : [
        { value: "fast", label: "便宜快速", description: "fast" },
        { value: "workhorse", label: "日常主力", description: "workhorse" },
        { value: "review", label: "独立把关", description: "review" },
        { value: "frontier", label: "最强推理", description: "frontier" },
      ];

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <header className="flex h-12 shrink-0 items-center justify-between gap-2 border-b border-[var(--hairline)] px-5 max-md:px-4">
        <div className="flex min-w-0 items-center gap-2">
          <Clock className="size-4 shrink-0 text-[var(--ink-2)]" strokeWidth={1.75} />
          <h1 className="m-0 truncate text-[13.5px] font-semibold">自动化与渠道</h1>
          <Badge size="sm" className="hidden shrink-0 sm:inline-flex">{triggers.length} 触发器</Badge>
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
                { value: "triggers", label: "定时与触发器" },
                { value: "feishu", label: "飞书与路由" },
              ]}
            />
          </div>
          {tab === "triggers" && triggers.length > 0 && (
            <Button
              variant="primary"
              size="sm"
              icon={<Plus className="size-3.5" strokeWidth={1.75} />}
              onClick={() => {
                setTrErr(null);
                setDrawerOpen(true);
              }}
            >
              <span className="hidden sm:inline">新建触发器</span>
              <span className="sm:hidden">新建</span>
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
                { value: "triggers", label: "定时与触发器", count: triggers.length },
                { value: "feishu", label: "飞书与路由" },
              ]}
            />
          </div>

          {actionMsg && (
            <div className="flex items-center justify-between gap-2 rounded-lg border border-[var(--border-strong)] bg-[var(--sunken)] px-3.5 py-2 text-[12.5px] text-[var(--ink-2)]">
              <span>{actionMsg}</span>
              <IconButton label="关闭提示" size="sm" onClick={() => setActionMsg(null)} icon={<X className="size-3.5" strokeWidth={1.75} />} />
            </div>
          )}

          {tab === "triggers" ? (
            <>
              {pausedRestoreCount > 0 && (
                <div className="flex items-start gap-2.5 rounded-xl border border-[var(--attention)]/35 bg-[var(--attention-soft)] px-4 py-3 text-[13px]">
                  <AlertTriangle className="mt-0.5 size-4 shrink-0 text-[var(--attention-fg)]" strokeWidth={1.75} />
                  <div className="min-w-0 flex-1">
                    <div className="font-semibold text-[var(--attention-fg)]">
                      {pausedRestoreCount} 个触发器因备份恢复处于暂停态（paused_by_restore）
                    </div>
                    <div className="mt-0.5 text-[12px] text-[var(--ink-2)]">
                      确认目标环境安全后，请手动点击「恢复」才会重新参与定时或事件调度。
                    </div>
                  </div>
                </div>
              )}

              <Card>
                <CardHeader
                  title="定时与事件"
                  description="按时间或事件独立运行的自动化任务。"
                  action={<Badge size="sm">{triggers.length}</Badge>}
                />
                <CardContent>
                  {triggersQ.isLoading ? (
                    <div className="flex items-center gap-2 py-4 text-[var(--ink-3)]"><Spinner size={14} /> 加载触发器…</div>
                  ) : triggers.length === 0 ? (
                    <EmptyState
                      bare
                      title="暂无触发器"
                      text="点击下方按钮配置定时巡检、单次任务或事件驱动工作流。"
                      action={
                        <Button
                          variant="primary"
                          size="sm"
                          icon={<Plus className="size-3.5" strokeWidth={1.75} />}
                          onClick={() => setDrawerOpen(true)}
                        >
                          新建触发器
                        </Button>
                      }
                    />
                  ) : (
                    <div className="divide-y divide-[var(--hairline)]">
                      {triggers.map((tr: TriggerInfo) => (
                        <div
                          key={tr.id}
                          className="flex flex-wrap items-center justify-between gap-4 py-3 first:pt-0 last:pb-0"
                          data-trigger-row={tr.name}
                        >
                          <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-2">
                              <span className="text-[13.5px] font-semibold text-[var(--ink)]">{tr.name}</span>
                              <Badge size="sm" tone={tr.kind === "cron" ? "info" : "neutral"}>{tr.kind}</Badge>
                              <span className="font-mono text-[11.5px] text-[var(--ink-3)]">
                                {tr.kind === "event" ? tr.event_topic || "*" : tr.schedule_expr || "—"}
                              </span>
                              {tr.paused_by_restore ? (
                                <Badge size="sm" tone="warning" dot>已暂停</Badge>
                              ) : tr.enabled ? (
                                <Badge size="sm" tone="success" dot>启用</Badge>
                              ) : (
                                <Badge size="sm" tone="neutral" dot>未启用</Badge>
                              )}
                            </div>
                            <div className="mt-1 flex flex-wrap items-center gap-2 text-[12px] text-[var(--ink-3)]">
                              <span className="font-mono tabular-nums">档位 {tr.tier || "fast"}</span>
                              <span>·</span>
                              <span className="tabular-nums">已运行 {tr.run_count} 次</span>
                              {tr.enabled && !tr.paused_by_restore && tr.kind !== "event" && tr.next_run_at && new Date(tr.next_run_at).getTime() > Date.now() && (
                                <>
                                  <span>·</span>
                                  <span>下次 {formatRunTime(tr.next_run_at, triggersQ.dataUpdatedAt)}</span>
                                </>
                              )}
                              {tr.coalesce_key && (
                                <>
                                  <span>·</span>
                                  <span
                                    className={`font-mono text-[11px] ${tr.coalesced_count > 0 ? "text-[var(--attention-fg)]" : "text-[var(--ink-3)]"}`}
                                  >
                                    合并键 {tr.coalesce_key}
                                    {tr.coalesced_count > 0 ? `（已合并 ${tr.coalesced_count}）` : ""}
                                  </span>
                                </>
                              )}
                              {tr.last_error && (
                                <>
                                  <span>·</span>
                                  <span className="truncate text-[var(--danger-fg)]">{tr.last_error}</span>
                                </>
                              )}
                            </div>
                          </div>

                          <div className="flex shrink-0 items-center gap-1.5">
                            {tr.paused_by_restore ? (
                              <Button
                                variant="primary"
                                size="sm"
                                disabled={resumeMut.isPending}
                                onClick={() => resumeMut.mutate(tr.id)}
                              >
                                恢复
                              </Button>
                            ) : (
                              <>
                                <Button
                                  variant="secondary"
                                  size="sm"
                                  icon={<Play className="size-3" strokeWidth={1.75} />}
                                  disabled={fireMut.isPending}
                                  onClick={() => fireMut.mutate(tr.id)}
                                >
                                  触发
                                </Button>
                                <Button
                                  variant="ghost"
                                  size="sm"
                                  disabled={toggleMut.isPending}
                                  onClick={() => toggleMut.mutate({ id: tr.id, enabled: !tr.enabled })}
                                >
                                  {tr.enabled ? "停用" : "启用"}
                                </Button>
                              </>
                            )}
                            <IconButton
                              label={`删除 ${tr.name}`}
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
              {progress.isError && <p role="alert">事项等待暂时无法读取，请刷新重试。</p>}
            </>
          ) : (
            <div className="grid grid-cols-1 items-stretch gap-4 lg:grid-cols-2">
              {/* Left Card: Feishu IM Connector summary -> single source of truth at /channels */}
              <Card className="flex flex-col">
                <CardHeader
                  icon={<ChannelLogo channel="feishu" size="md" variant="tile" />}
                  title="飞书 / Lark 渠道"
                  description="扫码一键创建、OpenLark WebSocket 长连接与 Vault 凭证管理已收口至独立「渠道」页面。"
                  action={
                    <Badge
                      size="sm"
                      tone={feishuRunning ? "success" : feishuStQ.data?.last_error ? "danger" : "neutral"}
                      dot
                    >
                      {feishuRunning ? "运行中" : feishuStQ.data?.last_error ? "异常" : feishuStQ.data?.configured ? "已停止" : "未接入"}
                    </Badge>
                  }
                />
                <CardContent className="flex flex-1 flex-col justify-between gap-4">
                  <div className="flex flex-col gap-3 text-[12.5px] text-[var(--ink-2)]">
                    <div className="rounded-lg border border-[var(--border)] bg-[var(--sunken)]/70 px-3.5 py-2.5">
                      <div>当前模式：<span className="font-mono">{feishuStQ.data?.mode || "ws"}</span></div>
                      <div className="mt-1 text-[var(--ink-3)]">
                        支持手机扫码一键建应用、手动 3 步引导及连通性测试；外部文本自动以随机 nonce 包裹防注入。
                      </div>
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
                      {feishuRunning ? "停止监听" : "启动监听"}
                    </Button>
                    <a
                      href="/channels"
                      className="inline-flex h-8 items-center gap-1.5 rounded-lg bg-[var(--primary)] px-3 text-[12.5px] font-medium text-[var(--on-primary)] no-underline hover:bg-[var(--primary-hover)]"
                    >
                      前往渠道接入与管理
                    </a>
                  </div>
                </CardContent>
              </Card>

              {/* Right Card: Intake Router */}
              <Card className="flex flex-col">
                <CardHeader
                  title="总台 Intake 路由器"
                  description="在合法活跃会话候选内打分；超时或异常时自动平滑回退至规则启发式。"
                  action={
                    <Badge size="sm" tone="info">
                      {routerBackendLabel(routerDraft.backend)}
                    </Badge>
                  }
                />
                <CardContent className="flex flex-1 flex-col justify-between gap-4">
                  <div className="flex flex-col gap-3">
                    <div className="flex flex-col gap-1">
                      <label className="text-[12px] font-medium text-[var(--ink-2)]">分类器后端</label>
                      <Select
                        size="sm"
                        value={routerDraft.backend || "heuristic"}
                        aria-label="路由分类器后端"
                        options={[
                          { value: "heuristic", label: "规则启发式（零网络默认）" },
                          { value: "jev", label: "Jev（外部服务）" },
                          { value: "openai_small", label: "本地小模型 Qwen-0.6B（OpenAI 兼容）" },
                        ]}
                        onChange={(val) => {
                          setRouterDirty(true);
                          setRouterDraft((prev) => ({ ...prev, backend: val }));
                        }}
                      />
                    </div>

                    {routerDraft.backend === "jev" && (
                      <p className="m-0 text-[12px] text-[var(--ink-2)]">启用后，你在首页和飞书说的话，连同近期对话的标题，会发到下面的地址。</p>
                    )}

                    {routerDraft.backend !== "heuristic" && (
                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                        <div className="flex flex-col gap-1">
                          <label className="text-[12px] font-medium text-[var(--ink-2)]">Endpoint</label>
                          <TextField
                            value={routerDraft.endpoint ?? ""}
                            onChange={(e) => {
                              setRouterDirty(true);
                              setRouterDraft((prev) => ({ ...prev, endpoint: e.target.value }));
                            }}
                            placeholder={routerDraft.backend === "jev" ? "https://api.typesafe.ai/v1/systemone" : "http://127.0.0.1:11434/v1"}
                            aria-label="路由器 Endpoint"
                          />
                        </div>
                        <div className="flex flex-col gap-1">
                          <label className="text-[12px] font-medium text-[var(--ink-2)]">模型名</label>
                          <TextField
                            value={routerDraft.model ?? ""}
                            onChange={(e) => {
                              setRouterDirty(true);
                              setRouterDraft((prev) => ({ ...prev, model: e.target.value }));
                            }}
                            placeholder={routerDraft.backend === "jev" ? "jev-latest" : "qwen2.5-0.5b-instruct"}
                            aria-label="路由器模型名"
                          />
                        </div>
                      </div>
                    )}

                    <div className="grid grid-cols-2 gap-3">
                      <div className="flex flex-col gap-1">
                        <label className="text-[12px] font-medium text-[var(--ink-2)]">置信度阈值 (0–1)</label>
                        <TextField
                          inputMode="decimal"
                          value={threshold}
                          error={!thresholdValid && "请输入大于 0 且不超过 1 的数值"}
                          onChange={(e) => {
                            setRouterDirty(true);
                            setThreshold(e.target.value);
                          }}
                          aria-label="置信度阈值"
                        />
                      </div>
                      <div className="flex flex-col gap-1">
                        <label className="text-[12px] font-medium text-[var(--ink-2)]">超时 (ms)</label>
                        <TextField
                          type="number"
                          value={timeoutMs}
                          error={!timeoutValid && "请输入正整数毫秒数"}
                          onChange={(e) => {
                            setRouterDirty(true);
                            setTimeoutMs(e.target.value);
                          }}
                          aria-label="路由超时毫秒"
                        />
                      </div>
                    </div>

                    <div className="flex flex-col gap-1">
                      <div className="flex items-center justify-between gap-2">
                        <label className="text-[12px] font-medium text-[var(--ink-2)]">API Key（加密存入 AES Vault）</label>
                        {routerQ.data?.has_api_key && (
                          <Badge size="sm" tone="success" dot>已配置密钥</Badge>
                        )}
                      </div>
                      <TextField
                        type="password"
                        value={routerApiKey}
                        onChange={(e) => setRouterApiKey(e.target.value)}
                        placeholder={routerQ.data?.has_api_key ? "留空保持现有密钥不变" : "可选，仅需要鉴权的评分器端点使用"}
                        aria-label="路由器 API Key"
                      />
                    </div>
                  </div>

                  <div className="flex flex-wrap items-center justify-end gap-2 border-t border-[var(--border)] pt-3">
                    {routerSaved && <Badge size="sm" tone="success" dot>已保存</Badge>}
                    <Button
                      variant="primary"
                      size="sm"
                      className="shrink-0 whitespace-nowrap"
                      loading={saveRouterMut.isPending}
                      disabled={saveRouterMut.isPending || !thresholdValid || !timeoutValid || !routerQ.data}
                      onClick={() => saveRouterMut.mutate()}
                    >
                      保存路由配置
                    </Button>
                  </div>
                </CardContent>
              </Card>
            </div>
          )}
        </div>
      </div>

      {/* Create Trigger Slide-Over Drawer */}
      {drawerOpen && (
        <div
          className="fixed inset-0 z-40 flex justify-end bg-black/30"
          onClick={(e) => {
            if (e.target === e.currentTarget) setDrawerOpen(false);
          }}
        >
          <aside className="alex-sheet-panel flex h-full w-full max-w-[460px] flex-col border-l border-[var(--border)] bg-[var(--card)] shadow-[var(--elev-popover)]">
            <div className="flex shrink-0 items-center justify-between border-b border-[var(--hairline)] px-5 py-3.5">
              <div>
                <h2 className="m-0 text-[14.5px] font-semibold">新建触发器</h2>
                <div className="text-[11.5px] text-[var(--ink-3)]">创建后由 Hub 后台调度器自动检查并执行。</div>
              </div>
              <IconButton label="关闭抽屉" size="sm" onClick={() => setDrawerOpen(false)} icon={<X className="size-4" strokeWidth={1.75} />} />
            </div>

            <div className="flex flex-1 flex-col gap-3.5 overflow-y-auto px-5 py-4">
              <div className="flex flex-col gap-1">
                <label className="text-[12px] font-medium text-[var(--ink-2)]">名称</label>
                <TextField value={trName} onChange={(e) => setTrName(e.target.value)} placeholder="例如：每日工程晨报" aria-label="触发器名称" />
              </div>
              <div className="grid grid-cols-2 gap-3">
                <div className="flex flex-col gap-1">
                  <label className="text-[12px] font-medium text-[var(--ink-2)]">类型</label>
                  <Select
                    size="sm"
                    value={trKind}
                    aria-label="触发器类型"
                    options={[
                      { value: "cron", label: "cron（定时）" },
                      { value: "once", label: "once（单次）" },
                      { value: "event", label: "event（事件）" },
                      { value: "interval", label: "interval（间隔）" },
                    ]}
                    onChange={(val) => {
                      const next = val as "cron" | "once" | "event" | "interval";
                      setTrKind(next);
                      if (next === "once") setTrExpr("+10m");
                      else if (next === "interval") setTrExpr("15m");
                      else if (next === "cron") setTrExpr("0 9 * * *");
                    }}
                  />
                </div>
                <div className="flex flex-col gap-1">
                  <label className="text-[12px] font-medium text-[var(--ink-2)]">执行档位</label>
                  <Select size="sm" value={trTier} aria-label="触发器档位" options={tierOptions} onChange={setTrTier} />
                </div>
              </div>

              {trKind === "event" ? (
                <div className="flex flex-col gap-1">
                  <label className="text-[12px] font-medium text-[var(--ink-2)]">事件主题</label>
                  <TextField value={trTopic} onChange={(e) => setTrTopic(e.target.value)} placeholder="例如：ci.failed 或 *" aria-label="事件主题" />
                </div>
              ) : (
                <div className="flex flex-col gap-1">
                  <label className="text-[12px] font-medium text-[var(--ink-2)]">调度表达式</label>
                  <TextField value={trExpr} onChange={(e) => setTrExpr(e.target.value)} placeholder={trKind === "once" ? "2026-12-23 20:00 / +10m" : "0 9 * * * / @every 5m"} aria-label="调度表达式" />
                </div>
              )}

              <div className="grid grid-cols-2 gap-3">
                <div className="flex flex-col gap-1">
                  <label className="text-[12px] font-medium text-[var(--ink-2)]">coalesce_key（可选）</label>
                  <TextField value={trCoalesce} onChange={(e) => setTrCoalesce(e.target.value)} placeholder="例如：ci-main" aria-label="合并键" />
                </div>
                <div className="flex flex-col gap-1">
                  <label className="text-[12px] font-medium text-[var(--ink-2)]">派发模式</label>
                  <Select
                    size="sm"
                    value={trMode}
                    aria-label="派发模式"
                    options={[
                      { value: "new_session", label: "new_session（新建）" },
                      { value: "enqueue", label: "enqueue（经路由）" },
                    ]}
                    onChange={(v) => setTrMode(v as "new_session" | "enqueue")}
                  />
                </div>
              </div>

              <div className="flex flex-col gap-1">
                <label className="text-[12px] font-medium text-[var(--ink-2)]">提示词</label>
                <TextArea
                  value={trPrompt}
                  onChange={(e) => setTrPrompt(e.target.value)}
                  minRows={4}
                  maxRows={8}
                  placeholder="触发后自动派发给 Alex 的指令…"
                />
              </div>

              {trErr && (
                <div className="rounded-lg border border-[var(--danger)]/35 bg-[var(--danger-soft)] px-3 py-2 text-[12px] text-[var(--danger-fg)]">
                  {trErr}
                </div>
              )}
            </div>

            <div className="flex shrink-0 items-center justify-end gap-2 border-t border-[var(--hairline)] px-5 py-3">
              <Button variant="secondary" size="sm" onClick={() => setDrawerOpen(false)}>取消</Button>
              <Button
                variant="primary"
                size="sm"
                disabled={!trPrompt.trim() || createTrMut.isPending}
                onClick={() => createTrMut.mutate()}
              >
                {createTrMut.isPending ? "创建中…" : "创建触发器"}
              </Button>
            </div>
          </aside>
        </div>
      )}
    </div>
  );
}
