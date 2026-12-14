import { UsageLedger, exportUsageCSV } from "./UsageLedger";
import { UsageAudit } from "./UsageAudit";
import { cacheSummary, count } from "../lib/cacheUsage";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  Activity,
  AlertTriangle,
  BarChart3,
  CheckCircle2,
  Clock,
  Download,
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
  space: string;
  open: (id: string) => void;
  refreshToken: number;
  showSidebarToggle?: boolean;
  onExpandSidebar?: () => void;
  onNotify: (tone: "success" | "error" | "info", message: string) => void;
}

type RangeKey = "24h" | "7d" | "30d";
type ChartMetric = "tokens" | "cost";
type BreakdownTab = "model" | "harness" | "node";

interface TrendPoint {
  key: string;
  label: string;
  tooltip: string;
  tokens: number;
  cost: number;
  runs: number;
  costMissing: number;
}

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

function formatRangeStamp(s: string): string {
  const ts = Date.parse(s);
  if (!Number.isFinite(ts)) return s;
  return new Date(ts).toLocaleString("zh-CN", {
    hour12: false,
    month: "numeric",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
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

function buildTrendPoints(data: UsageSummaryResponse | null, range: RangeKey): { title: string; unit: string; points: TrendPoint[] } {
  if (!data) return { title: "每日趋势", unit: "Tokens / day", points: [] };

  if (range === "24h" && data.recent && data.recent.length > 0) {
    const endMs = Date.parse(data.generated_at) || Date.now();
    const endHour = new Date(endMs);
    endHour.setMinutes(0, 0, 0);
    const buckets: Array<{ start: number; label: string; full: string; tokens: number; cost: number; runs: number; costMissing: number }> = [];
    for (let i = 23; i >= 0; i--) {
      const start = endHour.getTime() - i * 3600_000;
      const d = new Date(start);
      const hh = String(d.getHours()).padStart(2, "0");
      buckets.push({
        start,
        label: `${hh}:00`,
        full: `${d.getMonth() + 1}/${d.getDate()} ${hh}:00`,
        tokens: 0,
        cost: 0,
        runs: 0,
        costMissing: 0,
      });
    }
    const firstStart = buckets[0].start;
    for (const r of data.recent) {
      if (r.usage_known !== true) continue;
      const ts = Date.parse(r.created_at);
      if (!Number.isFinite(ts) || ts < firstStart) continue;
      const idx = Math.floor((ts - firstStart) / 3600_000);
      if (idx < 0 || idx >= buckets.length) continue;
      const b = buckets[idx];
      b.runs += 1;
      b.tokens += Math.max(0, r.tokens_in) + Math.max(0, r.tokens_out);
      if (r.cost_known) b.cost += Math.max(0, r.cost_usd);
      else b.costMissing += 1;
    }
    return {
      title: "24 小时趋势",
      unit: "per hour",
      points: buckets.map((b) => ({
        key: String(b.start),
        label: b.label,
        tooltip: `${b.full} · ${count(b.tokens)} Token · ${b.runs && b.costMissing === b.runs ? "未计价" : formatUSD(b.cost)} · ${b.runs} 次运行`,
        tokens: b.tokens,
        cost: b.cost,
        runs: b.runs,
        costMissing: b.costMissing,
      })),
    };
  }

  return {
    title: "每日趋势",
    unit: "per day",
    points: (data.daily ?? []).map((pt) => ({
      key: pt.date,
      label: pt.date.slice(5),
      tooltip: `${pt.date} · ${count(pt.total_tokens)} Token · ${pt.runs && pt.cost_missing === pt.runs ? "未计价" : formatUSD(pt.cost_usd)} · ${pt.runs} 次运行`,
      tokens: pt.total_tokens,
      cost: pt.cost_usd,
      runs: pt.runs,
      costMissing: pt.cost_missing,
    })),
  };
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
        const hitPct =
          it.cache_sample_input > 0
            ? `${((it.cache_read_tokens * 100) / it.cache_sample_input).toFixed(0)}% 缓存`
            : "";
        return (
          <div
            key={it.key}
            className="grid grid-cols-[minmax(0,150px)_minmax(0,1fr)_auto] items-center gap-3 text-[12px]"
          >
            <span
              className="truncate font-mono text-ink-2"
              title={`${it.label} · ${cacheSummary(it, it.runs)}`}
            >
              {it.label}
            </span>
            <div className="h-1.5 w-full overflow-hidden rounded-full bg-inset">
              <div
                className="h-full rounded-full bg-accent/80 transition-all"
                style={{ width: `${pct}%` }}
              />
            </div>
            <span className="shrink-0 font-mono text-ink tabular-nums">
              {metric === "cost"
                ? it.cost_missing === it.runs
                  ? "未计价"
                  : formatUSD(it.cost_usd)
                : formatCompactTokens(it.total_tokens)}
              <span className="ml-1.5 text-[11px] text-ink-3">
                ({it.runs}
                {hitPct ? ` · ${hitPct}` : ""})
              </span>
            </span>
          </div>
        );
      })}
    </div>
  );
}

export default function UsageView({
  space,
  open,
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
  const loadSummary = useCallback(
    async (r: RangeKey, probe = false) => {
      if (!space) {
        setLoading(false);
        return;
      }
      const seq = ++request.current;
      lastLoad.current = Date.now();
      try {
        const res = probe ? await api.refreshUsageSummary(r, space) : await api.getUsageSummary(r, space);
        if (seq !== request.current) return;
        setData(res);
        if (probe) onNotify("success", "已刷新在线节点订阅额度与用量统计");
      } catch (err) {
        if (seq === request.current) {
          onNotify("error", err instanceof Error ? err.message : "加载用量失败");
        }
      } finally {
        if (seq === request.current) setLoading(false);
        if (probe) setProbing(false);
      }
    },
    [onNotify, space],
  );

  useEffect(() => {
    setData(null);
    setLoading(true);
    void loadSummary(range);
    return () => {
      request.current++;
    };
  }, [range, loadSummary]);

  useEffect(() => {
    if (!refreshToken || probing) return;
    const timer = window.setTimeout(
      () => void loadSummary(range),
      Math.max(0, 10000 - (Date.now() - lastLoad.current)),
    );
    return () => window.clearTimeout(timer);
  }, [range, refreshToken, loadSummary, probing]);

  const handleRefreshProbe = async () => {
    setProbing(true);
    await loadSummary(range, true);
  };

  const trend = useMemo(() => buildTrendPoints(data, range), [data, range]);
  const maxTrendVal = useMemo(() => {
    let m = 0;
    for (const pt of trend.points) {
      const v = chartMetric === "cost" ? pt.cost : pt.tokens;
      if (v > m) m = v;
    }
    return m;
  }, [trend.points, chartMetric]);

  const totalAudit = useMemo(() => (data?.audit ?? []).find((x) => x.dimension === "total"), [data]);
  const prevAudit = data?.previous;

  const cacheHitRate = useMemo(() => {
    const t = data?.totals;
    if (!t || t.cache_sample_input <= 0) return null;
    return Math.max(0, Math.min(100, (100 * t.cache_read_tokens) / t.cache_sample_input));
  }, [data]);

  const prevCacheHitRate = useMemo(() => {
    if (!prevAudit || prevAudit.cache_sample_input <= 0) return null;
    return Math.max(0, Math.min(100, (100 * prevAudit.cache_read_tokens) / prevAudit.cache_sample_input));
  }, [prevAudit]);

  const successRate = useMemo(() => {
    const t = data?.totals;
    if (!t || t.succeeded_runs + t.failed_runs === 0) return "—";
    return `${((t.succeeded_runs / (t.succeeded_runs + t.failed_runs)) * 100).toFixed(1)}%`;
  }, [data]);

  const uncertainRuns = totalAudit?.uncertain_runs ?? 0;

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
          <h1 className="truncate text-[14px] font-semibold text-ink">统计</h1>
          <span className="hidden text-xs text-ink-3 sm:inline">运行、缓存命中与订阅额度</span>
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
            disabled={probing || !space}
            onClick={() => void handleRefreshProbe()}
          >
            <RefreshCw className={`size-3.5 ${probing ? "animate-spin" : ""}`} />
            <span className="hidden sm:inline">{probing ? "探测中…" : "刷新统计"}</span>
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
            {/* Section 1: Single Unified Overview Header + 4 High-SNR KPIs */}
            <section className="space-y-3" aria-label="运行概览">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-baseline gap-2">
                  <h2 className="text-[15px] font-semibold text-ink">运行概览</h2>
                  <span className="text-xs text-ink-3">
                    {formatRangeStamp(data.since)} – {formatRangeStamp(data.generated_at)} · {data.timezone}
                  </span>
                </div>
                <button
                  type="button"
                  className="ws-link"
                  disabled={data.partial}
                  title={data.partial ? "数据超出范围，请缩短时段" : "导出每日汇总 CSV，不含消息正文"}
                  onClick={() => exportUsageCSV(data)}
                >
                  <Download className="size-3.5" />
                  导出 CSV
                </button>
              </div>

              {data.partial && (
                <p className="rounded-lg border border-orange/30 bg-orange-tint/35 px-3 py-2 text-xs text-orange">
                  本期或上期超过 5,000 次执行，仅展示每期最近的 5,000 次，已关闭同期比较。
                </p>
              )}

              <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
                {/* KPI 1: Cache Hit Rate Hero */}
                <article className="ade-card flex flex-col justify-between gap-2 p-4">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[12px] text-ink-3">缓存命中率</span>
                    {cacheHitRate !== null && prevCacheHitRate !== null && (
                      <span
                        className={`font-mono text-[11px] tabular-nums ${
                          cacheHitRate >= prevCacheHitRate ? "text-green" : "text-orange"
                        }`}
                      >
                        {cacheHitRate - prevCacheHitRate >= 0 ? "+" : ""}
                        {(cacheHitRate - prevCacheHitRate).toFixed(1)}pp
                      </span>
                    )}
                  </div>
                  <div className="font-mono text-[24px] font-bold text-accent tabular-nums">
                    {cacheHitRate === null ? "未知" : `${cacheHitRate.toFixed(1)}%`}
                  </div>
                  <div
                    role="meter"
                    aria-label="缓存命中率"
                    aria-valuemin={0}
                    aria-valuemax={100}
                    aria-valuenow={cacheHitRate === null ? 0 : Math.round(cacheHitRate)}
                    className="h-1.5 w-full overflow-hidden rounded-full bg-inset"
                  >
                    <div
                      className="h-full rounded-full bg-accent transition-all"
                      style={{ width: `${cacheHitRate ?? 0}%` }}
                    />
                  </div>
                  <div
                    className="text-[11.5px] text-ink-3"
                    title={cacheSummary(data.totals, data.totals.total_runs)}
                  >
                    有效样本 {data.totals.cache_read_samples} / {data.totals.total_runs} 次
                    {uncertainRuns > 0 ? ` · 已排除 ${uncertainRuns} 次旧口径` : ""}
                  </div>
                </article>

                {/* KPI 2: Input Tokens */}
                <article className="ade-card flex flex-col justify-between gap-1.5 p-4">
                  <div className="text-[12px] text-ink-3">输入 Token</div>
                  <div
                    className="font-mono text-[22px] font-bold text-ink tabular-nums"
                    title={data.totals.tokens_in.toLocaleString("zh-CN")}
                  >
                    {count(data.totals.tokens_in)}
                  </div>
                  <div className="text-[11.5px] text-ink-3">
                    缓存读取{" "}
                    {data.totals.cache_read_samples > 0 ? count(data.totals.cache_read_tokens) : "未上报"}
                  </div>
                </article>

                {/* KPI 3: Output Tokens + Success Rate */}
                <article className="ade-card flex flex-col justify-between gap-1.5 p-4">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[12px] text-ink-3">输出 Token</span>
                    <span className="inline-flex items-center gap-1 font-mono text-[11px] text-ink-3 tabular-nums">
                      <CheckCircle2 className="size-3 text-green" />
                      {successRate}
                    </span>
                  </div>
                  <div
                    className="font-mono text-[22px] font-bold text-ink tabular-nums"
                    title={data.totals.tokens_out.toLocaleString("zh-CN")}
                  >
                    {count(data.totals.tokens_out)}
                  </div>
                  <div className="text-[11.5px] text-ink-3">
                    共 {data.totals.total_runs} 次 · 成功 {data.totals.succeeded_runs} · 失败{" "}
                    {data.totals.failed_runs}
                    {data.totals.quota_failed_runs > 0 ? `（${data.totals.quota_failed_runs} 额度不足）` : ""}
                  </div>
                </article>

                {/* KPI 4: Verified Cost Estimate */}
                <article className="ade-card flex flex-col justify-between gap-1.5 p-4">
                  <div className="text-[12px] text-ink-3">可核实费用估算</div>
                  <div className="font-mono text-[22px] font-bold text-ink tabular-nums">
                    {data.totals.total_runs > 0 && data.totals.cost_missing === data.totals.total_runs
                      ? "未计价"
                      : formatUSD(data.totals.total_cost_usd) +
                        (data.totals.cost_missing > 0 ? " 起" : "")}
                  </div>
                  <div className="text-[11.5px] text-ink-3">
                    {data.totals.cost_missing > 0
                      ? `${data.totals.cost_missing} 次未计价 · 非订阅账单`
                      : `均次 ${formatUSD(data.totals.avg_cost_usd)} · 非订阅账单`}
                  </div>
                </article>
              </div>

              <p className="text-[11.5px] text-ink-3">
                口径说明：仅纳入可核实口径运行；命中率按有缓存读取数据的输入加权，不与未上报或历史旧口径混算。
                {data.prior_start
                  ? ` 上期对照：${formatRangeStamp(data.prior_start)} 至 ${formatRangeStamp(data.since)}。`
                  : ""}
              </p>
            </section>

            {/* Section 2: Trend Bar Chart (Daily for 7d/30d, Hourly for 24h) */}
            <section className="ade-card space-y-4 p-4 sm:p-5">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <BarChart3 className="size-4 text-ink-3" />
                  <h2 className="text-[13px] font-semibold text-ink">{trend.title}</h2>
                  <span className="font-mono text-[11.5px] text-ink-3">
                    {chartMetric === "cost" ? `USD ${trend.unit}` : `Tokens ${trend.unit}`}
                  </span>
                </div>
                <SlidingTabs
                  ariaLabel="趋势指标切换"
                  variant="segmented"
                  value={chartMetric}
                  onChange={(v) => setChartMetric(v as ChartMetric)}
                  items={[
                    { id: "tokens", label: "Token" },
                    { id: "cost", label: "费用" },
                  ]}
                />
              </div>

              {trend.points.length === 0 || maxTrendVal === 0 ? (
                <div className="py-10 text-center text-[12.5px] text-ink-3">
                  所选时间窗口内暂无可核实的 {chartMetric === "cost" ? "费用" : "Token"} 消耗记录。
                </div>
              ) : (
                <div className="overflow-x-auto pb-1">
                  <div
                    className="flex h-44 items-end gap-1.5 pt-6"
                    style={{
                      minWidth: trend.points.length > 14 ? `${trend.points.length * 32}px` : "100%",
                    }}
                  >
                    {trend.points.map((pt, idx) => {
                      const val = chartMetric === "cost" ? pt.cost : pt.tokens;
                      const hPct =
                        maxTrendVal > 0 ? Math.max(val > 0 ? 6 : 2, Math.round((val / maxTrendVal) * 100)) : 2;
                      const showTick =
                        trend.points.length <= 14 || idx % 2 === 0 || idx === trend.points.length - 1;
                      return (
                        <div
                          key={pt.key}
                          className="group flex min-w-0 flex-1 flex-col items-center gap-1.5"
                          title={pt.tooltip}
                        >
                          <span className="truncate font-mono text-[10px] text-ink-3 tabular-nums">
                            {val > 0
                              ? chartMetric === "cost"
                                ? pt.runs && pt.costMissing === pt.runs
                                  ? "—"
                                  : formatUSD(pt.cost)
                                : formatCompactTokens(pt.tokens)
                              : ""}
                          </span>
                          <div className="flex h-28 w-full max-w-[40px] items-end justify-center">
                            <div
                              className={`w-full rounded-t-[6px] transition-all ${
                                val > 0 ? "bg-accent/80 group-hover:bg-accent" : "bg-inset"
                              }`}
                              style={{ height: `${hPct}%` }}
                            />
                          </div>
                          <span className="font-mono text-[10px] text-ink-3">
                            {showTick ? pt.label : ""}
                          </span>
                        </div>
                      );
                    })}
                  </div>
                </div>
              )}
            </section>

            {/* Section 3: Breakdown by Harness & Model / Node */}
            <section className="grid grid-cols-1 gap-4 lg:grid-cols-2">
              <div className="ade-card space-y-3 p-4 sm:p-5">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <Activity className="size-4 text-ink-3" />
                    <h2 className="text-[13px] font-semibold text-ink">按执行器</h2>
                  </div>
                  <span className="font-mono text-[11px] text-ink-3">
                    {chartMetric === "cost" ? "USD (RUNS)" : "TOKENS (RUNS)"}
                  </span>
                </div>
                <BreakdownList
                  items={data.by_harness}
                  metric={chartMetric}
                  emptyText="暂无执行器调用记录"
                />
              </div>

              <div className="ade-card space-y-3 p-4 sm:p-5">
                <div className="flex items-center justify-between gap-2">
                  <h2 className="text-[13px] font-semibold text-ink">
                    {rightBreakdown === "model" ? "按模型" : "按执行节点"}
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

            {/* Section 4: Audit Drilldown & Per-Run Ledger */}
            <UsageAudit rows={data.audit ?? []} />
            <UsageLedger key={data.range} data={data} open={open} />

            {/* Section 5: Subscription Quota & HarnessHealth */}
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
          </div>
        )}
      </div>
    </div>
  );
}
