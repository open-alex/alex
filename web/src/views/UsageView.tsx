import {UsageLedger} from "./UsageLedger";
import { UsageAudit } from "./UsageAudit";
import { cacheSummary } from "../lib/cacheUsage";
import { useCallback, useEffect, useMemo, useState, useRef } from "react";
import {
  Activity,
  AlertTriangle,
  BarChart3,
  CheckCircle2,
  Clock,
  PanelLeft,
  RefreshCw,
} from "lucide-react";
import {
  api,
  type NodeSubscriptionQuotaDTO,
  type QuotaBucketDTO,
  type UsageBreakdownItemDTO,
  type UsageSummaryResponse,
} from "../api/client";
import { HarnessIcon, harnessDisplayName } from "../components/ade/HarnessIcons";
import { SlidingTabs } from "../components/ade/SlidingTabs";
import { Button } from "../components/beautifui/Button";
import LoadingState from "../components/beautifui/LoadingState";
import { ValuePill } from "../components/beautifui/ValuePill";

interface UsageViewProps {
  space:string;open:(id:string)=>void;
  refreshToken: number;
  showSidebarToggle?: boolean;
  onExpandSidebar?: () => void;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

type RangeKey = "24h" | "7d" | "30d";
type ChartMetric = "tokens" | "cost";
type BreakdownTab = "model" | "harness" | "node";

function formatCompactTokens(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return "0";
  if (n >= 1_000_000_000) return `${(n / 1_000_000_000).toFixed(2)}B`;
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}K`;
  return String(Math.round(n));
}

function formatUSD(v: number): string {
  if (!Number.isFinite(v) || v <= 0) return "$0.00";
  if (v < 0.01) return `$${v.toFixed(4)}`;
  return `$${v.toFixed(2)}`;
}

function formatResetCountdown(iso?: string): string {
  if (!iso) return "";
  const ms = Date.parse(iso) - Date.now();
  if (!Number.isFinite(ms) || ms <= 0) return "即将刷新";
  const mins = Math.floor(ms / 60000);
  const days = Math.floor(mins / 1440);
  const hours = Math.floor((mins % 1440) / 60);
  const remMins = mins % 60;
  if (days > 0) return `${days}d ${hours}h`;
  if (hours > 0) return `${hours}h ${remMins}m`;
  return `${Math.max(1, remMins)}m`;
}

function bucketLabel(b: QuotaBucketDTO): string {
  const win = b.window === "weekly" ? "7d" : b.window === "5h" ? "5h" : b.window || b.name;
  return `${win} · 已用 ${Math.round(b.used_percent)}%`;
}

function healthTone(state: string): "green" | "orange" | "red" | "neutral" {
  switch (state) {
    case "healthy":
      return "green";
    case "half_open":
    case "rate_limited":
      return "orange";
    case "quota_exhausted":
      return "red";
    default:
      return "neutral";
  }
}

function healthLabel(state: string): string {
  switch (state) {
    case "healthy":
      return "健康";
    case "half_open":
      return "探活恢复";
    case "rate_limited":
      return "限流冷却";
    case "quota_exhausted":
      return "额度耗尽";
    default:
      return state || "未知";
  }
}

function progressToneClass(usedPercent: number): string {
  if (usedPercent >= 90) return "bg-red";
  if (usedPercent >= 70) return "bg-orange";
  return "bg-green";
}

function SubscriptionCard({ item }: { item: NodeSubscriptionQuotaDTO }) {
  const hasGroups = Boolean(item.groups && item.groups.length > 0);
  const maxUsed = useMemo(() => {
    let m = 0;
    for (const g of item.groups ?? []) {
      for (const b of g.buckets ?? []) {
        if (b.used_percent > m) m = b.used_percent;
      }
    }
    return Math.round(m);
  }, [item.groups]);

  return (
    <div className="ade-card flex flex-col justify-between gap-3 p-4">
      <div className="space-y-3">
        <div className="flex items-start justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2">
            <HarnessIcon id={item.harness_instance_id} kind={item.kind} className="size-4 shrink-0 text-ink-2" />
            <div className="min-w-0">
              <div className="truncate text-[13px] font-semibold text-ink">
                {harnessDisplayName(item.kind)}
              </div>
              <div className="truncate font-mono text-[11px] text-ink-3">
                {item.node_name}
                {item.node_state !== "online" ? ` · ${item.node_state}` : ""}
              </div>
            </div>
          </div>

          <div className="flex shrink-0 items-center gap-1.5">
            {item.plan_type && <ValuePill tone="green">{item.plan_type}</ValuePill>}
            {hasGroups && item.health_state === "healthy" ? (
              <ValuePill tone={maxUsed >= 85 ? "orange" : "green"}>{maxUsed}%</ValuePill>
            ) : (
              <ValuePill tone={healthTone(item.health_state)}>
                {healthLabel(item.health_state)}
              </ValuePill>
            )}
          </div>
        </div>

        {item.health_state !== "healthy" && (
          <div className="flex items-center gap-1.5 rounded-[8px] border border-orange/30 bg-orange-tint/40 px-2.5 py-1.5 text-[11.5px] text-ink-2">
            <AlertTriangle className="size-3.5 shrink-0 text-orange" />
            <span className="truncate">
              熔断状态：{healthLabel(item.health_state)}
              {item.cooldown_until ? ` · 冷却剩余 ${formatResetCountdown(item.cooldown_until)}` : ""}
            </span>
          </div>
        )}

        {hasGroups ? (
          <div className="space-y-2.5">
            {(item.groups ?? []).map((g) => (
              <div key={g.name} className="space-y-1.5">
                {g.buckets.map((b) => {
                  const pct = Math.max(0, Math.min(100, b.used_percent));
                  const reset = formatResetCountdown(b.reset_time);
                  return (
                    <div key={`${g.name}:${b.id}`} className="space-y-1">
                      <div className="h-1.5 w-full overflow-hidden rounded-full bg-inset">
                        <div
                          className={`h-full rounded-full transition-all ${progressToneClass(pct)}`}
                          style={{ width: `${Math.max(pct, pct > 0 ? 3 : 0)}%` }}
                        />
                      </div>
                      <div className="flex items-center justify-between gap-2 text-[11.5px]">
                        <span className="truncate text-ink-2">
                          {g.name} {bucketLabel(b)}
                        </span>
                        {reset && (
                          <span className="shrink-0 font-mono text-[11px] text-ink-3">
                            {reset}
                          </span>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            ))}
          </div>
        ) : (
          <p className="text-[12px] leading-relaxed text-ink-3">
            {item.error_message || "暂未采集到订阅额度窗口，调度将按 HarnessHealth 熔断器自动降级。"}
          </p>
        )}
      </div>

      {item.fetched_at && (
        <div className="flex items-center justify-between border-t border-line pt-2 text-[11px] text-ink-3">
          <span>{item.harness_instance_id}</span>
          <span className="inline-flex items-center gap-1 font-mono">
            <Clock className="size-3" />
            {new Date(item.fetched_at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })}
          </span>
        </div>
      )}
    </div>
  );
}

function BreakdownList({
  items,
  metric,
  emptyText,
}: {
  items: UsageBreakdownItemDTO[];
  metric: ChartMetric;
  emptyText: string;
}) {
  const maxVal = useMemo(() => {
    let m = 0;
    for (const it of items) {
      const v = metric === "cost" ? it.cost_usd : it.total_tokens;
      if (v > m) m = v;
    }
    return m;
  }, [items, metric]);

  if (items.length === 0) {
    return <p className="py-6 text-center text-[12.5px] text-ink-3">{emptyText}</p>;
  }

  return (
    <div className="space-y-2.5">
      {items.slice(0, 8).map((it) => {
        const val = metric === "cost" ? it.cost_usd : it.total_tokens;
        const pct = maxVal > 0 ? Math.max(4, Math.round((val / maxVal) * 100)) : 0;
        return (
          <div key={it.key} className="grid grid-cols-[minmax(0,150px)_minmax(0,1fr)_auto] items-center gap-3 text-[12px]">
            <span className="truncate font-mono text-ink-2" title={it.label+" · "+cacheSummary(it,it.runs)}>
              {it.label}
            </span>
            <div className="h-1.5 w-full overflow-hidden rounded-full bg-inset">
              <div
                className="h-full rounded-full bg-accent/80 transition-all"
                style={{ width: `${pct}%` }}
              />
            </div>
            <span className="shrink-0 font-mono text-ink tabular-nums">
              {metric === "cost" ? (it.cost_missing===it.runs?"未知":formatUSD(it.cost_usd)) : formatCompactTokens(it.total_tokens)}
              <span className="ml-1.5 text-[11px] text-ink-3">({it.runs})</span>
            </span>
          </div>
        );
      })}
    </div>
  );
}

export default function UsageView({
  space,open,
  refreshToken,
  showSidebarToggle = false,
  onExpandSidebar,
  onNotify,
}: UsageViewProps) {
  const [range, setRange] = useState<RangeKey>("7d");
  const [chartMetric, setChartMetric] = useState<ChartMetric>("tokens");
  const [rightBreakdown, setRightBreakdown] = useState<BreakdownTab>("model");
  const [data, setData] = useState<UsageSummaryResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [probing, setProbing] = useState(false);

  const request = useRef(0);
  const lastLoad = useRef(0);
  const loadSummary=useCallback(async (r:RangeKey,probe=false)=>{
    if(!space){setLoading(false);return}
    const seq=++request.current;
    lastLoad.current=Date.now();
    try{
      const res=probe?await api.refreshUsageSummary(r,space):await api.getUsageSummary(r,space);
      if(seq!==request.current)return;
      setData(res);
      if(probe)onNotify("success","已刷新在线节点订阅额度与用量统计");
    }catch(err){
      if(seq===request.current)onNotify("error",err instanceof Error?err.message:"加载用量失败");
    }finally{
      if(seq===request.current)setLoading(false)
      if(probe)setProbing(false)
    }
  },[onNotify,space]);
  useEffect(()=>{
    setData(null);setLoading(true);void loadSummary(range);
    return ()=>{request.current++}
  },[range,loadSummary]);
  useEffect(()=>{
    if(!refreshToken||probing)return;
    const timer=window.setTimeout(()=>void loadSummary(range),Math.max(0,10000-(Date.now()-lastLoad.current)));
    return ()=>window.clearTimeout(timer)
  },[range,refreshToken,loadSummary,probing]);
  const handleRefreshProbe=async()=>{setProbing(true);await loadSummary(range,true)};

  const dailyPoints = data?.daily ?? [];
  const maxDailyVal = useMemo(() => {
    let m = 0;
    for (const pt of dailyPoints) {
      const v = chartMetric === "cost" ? pt.cost_usd : pt.total_tokens;
      if (v > m) m = v;
    }
    return m;
  }, [dailyPoints, chartMetric]);

  const successRate = useMemo(() => {
    const t = data?.totals;
    if (!t || t.succeeded_runs + t.failed_runs === 0) return "—";
    return `${((t.succeeded_runs / (t.succeeded_runs+t.failed_runs)) * 100).toFixed(1)}%`;
  }, [data]);

  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden bg-surface dark:bg-canvas">
      <header className="flex h-[52px] shrink-0 items-center justify-between gap-3 border-b border-line px-4 sm:px-5">
        <div className="flex min-w-0 items-center gap-2.5">
          {showSidebarToggle && onExpandSidebar && (
            <button
              type="button"
              title="展开侧栏 (⌘B)"
              aria-label="展开侧栏"
              onClick={onExpandSidebar}
              className="inline-flex size-8 shrink-0 items-center justify-center rounded-[8px] text-ink-3 transition-colors hover:bg-hover hover:text-ink"
            >
              <PanelLeft className="size-4" />
            </button>
          )}
          <h1 className="truncate text-[14px] font-semibold text-ink">用量与订阅额度</h1>
        </div>

        <div className="flex shrink-0 items-center gap-2">
          <SlidingTabs
            ariaLabel="统计时间范围"
            variant="segmented"
            value={range}
            onChange={(v) => setRange(v as RangeKey)}
            items={[
              { id: "24h", label: "24 小时" },
              { id: "7d", label: "近 7 天" },
              { id: "30d", label: "近 30 天" },
            ]}
          />
          <Button
            variant="secondary"
            size="xs"
            disabled={probing||!space}
            onClick={() => void handleRefreshProbe()}
          >
            <RefreshCw className={`size-3.5 ${probing ? "animate-spin" : ""}`} />
            <span className="hidden sm:inline">{probing ? "探测中…" : "刷新额度"}</span>
          </Button>
        </div>
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto px-4 py-5 sm:px-6">
        {loading && !data ? (
          <div className="flex h-64 items-center justify-center">
            <LoadingState variant="Dots" label="加载订阅额度与用量统计…" />
          </div>
        ) : !data ? (
          <div className="py-12 text-center text-[13px] text-ink-3">暂无用量数据</div>
        ) : (
          <div className="ade-view-enter mx-auto w-full max-w-6xl space-y-5">
            <UsageLedger key={data.range} data={data} open={open}/>
            <UsageAudit rows={data.audit ?? []} />
            {/* Section 1: Subscription Quota & HarnessHealth */}
            <section className="space-y-2.5">
              <div className="flex items-center justify-between gap-2">
                <h2 className="text-[12.5px] font-semibold text-ink-2">订阅额度与熔断状态</h2>
                <span className="text-[11.5px] text-ink-3">
                  实时窗口（仅通过授权 CLI 与本地会话安全采样）
                </span>
              </div>
              {data.subscriptions.length === 0 ? (
                <div className="ade-card p-6 text-center text-[12.5px] text-ink-3">
                  尚无已注册的在线执行节点或 Harness。
                </div>
              ) : (
                <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
                  {data.subscriptions.map((sub) => (
                    <SubscriptionCard
                      key={`${sub.node_id}:${sub.harness_instance_id}`}
                      item={sub}
                    />
                  ))}
                </div>
              )}
            </section>

            {/* Section 2: 4 KPI Cards */}
            <p className="text-[12px] text-ink-3">每次运行按驱动上报统计，含工具交互。命中率按有读取数据的输入加权，未命中含写入，写入不重复相加。原生续接不代表命中。{data.partial && "仅展示最近 5,000 次运行。"}</p>
            <section className="grid grid-cols-2 gap-3 lg:grid-cols-4">
              <div className="ade-card p-4">
                <div className="text-[12px] text-ink-3">上报费用（非账单）</div>
                <div className="mt-1.5 font-mono text-[22px] font-bold text-ink tabular-nums">
                  {data.totals.cost_missing===data.totals.total_runs?"未知":formatUSD(data.totals.total_cost_usd)}
                </div>
                <div className="mt-1 text-[11.5px] text-ink-3">
                  {data.totals.cost_missing?"含费用口径未明记录":"均次 "+formatUSD(data.totals.avg_cost_usd)} · 共 {data.totals.total_runs} 次运行
                </div>
              </div>
              <div className="ade-card p-4">
                <div className="text-[12px] text-ink-3">输入 Token</div>
                <div className="mt-1.5 font-mono text-[22px] font-bold text-ink tabular-nums">
                  {formatCompactTokens(data.totals.tokens_in)}
                </div>
                <div className="mt-1 text-[11.5px] text-ink-3">{cacheSummary(data.totals, data.totals.total_runs)}</div>
              </div>
              <div className="ade-card p-4">
                <div className="text-[12px] text-ink-3">输出 Token</div>
                <div className="mt-1.5 font-mono text-[22px] font-bold text-ink tabular-nums">
                  {formatCompactTokens(data.totals.tokens_out)}
                </div>
                <div className="mt-1 text-[11.5px] text-ink-3">生成回复、代码与知识卡片</div>
              </div>
              <div className="ade-card p-4">
                <div className="text-[12px] text-ink-3">已判定运行成功率</div>
                <div className="mt-1.5 flex items-baseline gap-2 font-mono text-[22px] font-bold text-ink tabular-nums">
                  <span>{successRate}</span>
                  {data.totals.quota_failed_runs > 0 && (
                    <span className="text-[12px] font-medium text-orange">
                      {data.totals.quota_failed_runs} 次额度不足
                    </span>
                  )}
                </div>
                <div className="mt-1 inline-flex items-center gap-1 text-[11.5px] text-ink-3">
                  <CheckCircle2 className="size-3 text-green" />
                  <span>
                    成功 {data.totals.succeeded_runs} · 失败 {data.totals.failed_runs}
                  </span>
                </div>
              </div>
            </section>

            {/* Section 3: Daily Trend Bar Chart */}
            <section className="ade-card space-y-4 p-4 sm:p-5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <BarChart3 className="size-4 text-ink-3" />
                  <h2 className="text-[13px] font-semibold text-ink">每日趋势</h2>
                  <span className="font-mono text-[11.5px] text-ink-3">
                    {chartMetric === "cost" ? "USD / day" : "Tokens / day"}
                  </span>
                </div>
                <SlidingTabs
                  ariaLabel="趋势指标切换"
                  variant="segmented"
                  value={chartMetric}
                  onChange={(v) => setChartMetric(v as ChartMetric)}
                  items={[
                    { id: "cost", label: "费用" },
                    { id: "tokens", label: "Token" },
                  ]}
                />
              </div>

              {dailyPoints.length === 0 || maxDailyVal === 0 ? (
                <div className="py-10 text-center text-[12.5px] text-ink-3">
                  所选时间窗口内暂无 Token / 费用消耗记录。
                </div>
              ) : (
                <div className="overflow-x-auto pb-1">
                  <div
                    className="flex h-44 items-end gap-2 pt-6"
                    style={{ minWidth: dailyPoints.length > 12 ? `${dailyPoints.length * 36}px` : "100%" }}
                  >
                    {dailyPoints.map((pt) => {
                      const val = chartMetric === "cost" ? pt.cost_usd : pt.total_tokens;
                      const hPct = maxDailyVal > 0 ? Math.max(val > 0 ? 6 : 2, Math.round((val / maxDailyVal) * 100)) : 2;
                      const label = pt.date.slice(5); // MM-DD
                      return (
                        <div
                          key={pt.date}
                          className="group flex min-w-0 flex-1 flex-col items-center gap-1.5"
                          title={`${pt.date}: ${formatCompactTokens(pt.total_tokens)} tokens · ${(pt.runs && pt.cost_missing===pt.runs?"未知":formatUSD(pt.cost_usd))} · ${pt.runs} runs`}
                        >
                          <span className="truncate font-mono text-[10.5px] text-ink-3 tabular-nums">
                            {val > 0
                              ? chartMetric === "cost"
                                ? (pt.runs && pt.cost_missing===pt.runs?"未知":formatUSD(pt.cost_usd))
                                : formatCompactTokens(pt.total_tokens)
                              : ""}
                          </span>
                          <div className="flex h-28 w-full max-w-[44px] items-end justify-center">
                            <div
                              className={`w-full rounded-t-[6px] transition-all ${
                                val > 0 ? "bg-accent/80 group-hover:bg-accent" : "bg-inset"
                              }`}
                              style={{ height: `${hPct}%` }}
                            />
                          </div>
                          <span className="font-mono text-[10.5px] text-ink-3">{label}</span>
                        </div>
                      );
                    })}
                  </div>
                </div>
              )}
            </section>

            {/* Section 4: Breakdown by Harness & Model / Node */}
            <section className="grid grid-cols-1 gap-4 lg:grid-cols-2">
              <div className="ade-card space-y-3 p-4 sm:p-5">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <Activity className="size-4 text-ink-3" />
                    <h2 className="text-[13px] font-semibold text-ink">按 Harness</h2>
                  </div>
                  <span className="font-mono text-[11px] text-ink-3">
                    {chartMetric === "cost" ? "USD (RUNS)" : "TOKENS (RUNS)"}
                  </span>
                </div>
                <BreakdownList
                  items={data.by_harness}
                  metric={chartMetric}
                  emptyText="暂无 Harness 调用记录"
                />
              </div>

              <div className="ade-card space-y-3 p-4 sm:p-5">
                <div className="flex items-center justify-between gap-2">
                  <h2 className="text-[13px] font-semibold text-ink">
                    {rightBreakdown === "model" ? "按模型" : rightBreakdown === "node" ? "按执行节点" : "按 Harness"}
                  </h2>
                  <SlidingTabs
                    ariaLabel="维度切换"
                    variant="segmented"
                    value={rightBreakdown}
                    onChange={(v) => setRightBreakdown(v as BreakdownTab)}
                    items={[
                      { id: "model", label: "模型" },
                      { id: "node", label: "节点" },
                    ]}
                  />
                </div>
                <BreakdownList
                  items={rightBreakdown === "model" ? data.by_model : data.by_node}
                  metric={chartMetric}
                  emptyText="暂无统计数据"
                />
              </div>
            </section>
          </div>
        )}
      </div>
    </div>
  );
}
