import { useEffect, useMemo, useState, type CSSProperties } from "react";
import { AlertTriangle, ChevronDown, ChevronRight, Clock, ListChecks, RotateCcw, X } from "lucide-react";
import type { RunDTO, ScheduledTimerDTO, StepDTO } from "../../api/client";
import {
  AgentTrail,
  type TrailStep,
  type TrailStepState,
  type TrailSubstep,
} from "../affect/AgentTrail";

export interface ThreadProgressTrailProps {
  steps: StepDTO[];
  runs: RunDTO[];
  timers: ScheduledTimerDTO[];
  agentLabel?: string;
  onCancelTimer?: (timerId: string) => Promise<void>;
  onResumePlan?: () => Promise<void>;
}

function mapStepState(state: string): TrailStepState {
  switch (state) {
    case "succeeded":
    case "skipped":
      return "done";
    case "running":
      return "running";
    case "blocked":
      return "waiting";
    case "failed":
      return "failed";
    case "canceled":
      return "declined";
    default:
      return "pending";
  }
}

function formatCountdown(fireAtIso: string, nowMs: number): string {
  const target = Date.parse(fireAtIso);
  if (!Number.isFinite(target)) return "已计划";
  const diffSec = Math.max(0, Math.round((target - nowMs) / 1000));
  if (diffSec === 0) return "即将唤醒";
  if (diffSec < 60) return `${diffSec}s 后唤醒`;
  const min = Math.floor(diffSec / 60);
  const sec = diffSec % 60;
  if (min < 60) return sec > 0 ? `${min}m ${sec}s 后唤醒` : `${min}m 后唤醒`;
  const hr = Math.floor(min / 60);
  const remMin = min % 60;
  return remMin > 0 ? `${hr}h ${remMin}m 后唤醒` : `${hr}h 后唤醒`;
}

function formatRunDurationMs(run?: RunDTO): number | undefined {
  if (!run?.started_at) return undefined;
  const start = Date.parse(run.started_at);
  if (!Number.isFinite(start)) return undefined;
  const end = run.finished_at ? Date.parse(run.finished_at) : Date.now();
  if (!Number.isFinite(end) || end < start) return undefined;
  return end - start;
}

export function ThreadProgressTrail({
  steps,
  runs,
  timers,
  agentLabel,
  onCancelTimer,
  onResumePlan,
}: ThreadProgressTrailProps) {
  const activeTimers = useMemo(
    () =>
      timers
        .filter((t) => t.state === "scheduled")
        .slice()
        .sort((a, b) => a.fire_at.localeCompare(b.fire_at)),
    [timers],
  );

  const [nowMs, setNowMs] = useState(() => Date.now());
  const [expandedTimerId, setExpandedTimerId] = useState<string | null>(null);
  const [cancelingId, setCancelingId] = useState<string | null>(null);
  const [resumingPlan, setResumingPlan] = useState(false);

  useEffect(() => {
    if (activeTimers.length === 0) return;
    setNowMs(Date.now());
    const id = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [activeTimers.length]);

  const latestRunByStep = useMemo(() => {
    const map = new Map<string, RunDTO>();
    for (const r of runs) {
      if (!r.step_id) continue;
      const prev = map.get(r.step_id);
      if (!prev || (r.created_at ?? "") > (prev.created_at ?? "")) {
        map.set(r.step_id, r);
      }
    }
    return map;
  }, [runs]);

  const trailSteps = useMemo<TrailStep[]>(() => {
    const out: TrailStep[] = [];
    for (const st of steps) {
      const run = latestRunByStep.get(st.id);
      const state = mapStepState(st.state);
      const startedAt =
        state === "running" && run?.started_at
          ? Date.parse(run.started_at)
          : undefined;
      const duration = state === "done" ? formatRunDurationMs(run) : undefined;
      const substeps: TrailSubstep[] = [];
      if (run?.node_id || run?.harness_instance_id) {
        substeps.push({
          id: `${st.id}:exec`,
          title: [run.node_id, run.harness_instance_id, run.model].filter(Boolean).join(" · "),
          state: state === "running" ? "running" : state === "done" ? "done" : "pending",
          detail: run.cost_usd ? `$${run.cost_usd.toFixed(3)}` : undefined,
        });
      }
      out.push({
        id: st.id,
        title: st.name || "未命名步骤",
        state,
        startedAt: Number.isFinite(startedAt) ? startedAt : undefined,
        duration,
        status: state === "running" ? run?.node_id || "执行中" : undefined,
        substeps: substeps.length > 0 ? substeps : undefined,
      });
    }
    return out;
  }, [steps, latestRunByStep]);

  const planInterrupt = useMemo(() => {
    if (steps.length === 0) return null;
    let done = 0;
    let active = 0;
    let failed = 0;
    let canceled = 0;
    for (const st of steps) {
      switch (st.state) {
        case "succeeded":
        case "skipped":
          done++;
          break;
        case "pending":
        case "ready":
        case "running":
        case "blocked":
          active++;
          break;
        case "failed":
          failed++;
          break;
        case "canceled":
          canceled++;
          break;
      }
    }
    if (active > 0 || failed + canceled === 0) return null;
    const hasOutcomeUnknown = runs.some((r) => r.state === "outcome_unknown");
    return { done, total: steps.length, failed, canceled, hasOutcomeUnknown };
  }, [steps, runs]);

  if (trailSteps.length === 0 && activeTimers.length === 0) return null;

  const fullWidthStyle = { "--ui-atrc-w": "100%" } as CSSProperties;

  return (
    <div className="ade-view-enter w-full space-y-2.5">
      {/* Multi-step DAG plan via affectUI Pro AgentTrail (full-width flush with reading column) */}
      {trailSteps.length > 0 && (
        <div style={fullWidthStyle} className="space-y-2">
          <AgentTrail
            steps={trailSteps}
            title="推进计划"
            agent={
              agentLabel
                ? { name: agentLabel, logo: <ListChecks className="size-3.5 text-ink-3" /> }
                : undefined
            }
            labels={{
              title: "推进计划",
              running: "执行中",
              approval: "需审批",
              waiting: "等待中",
              failed: "失败",
              declined: "已取消",
              done: "已完成",
              pending: "待执行",
              empty: "暂无步骤",
              untitled: "未命名步骤",
              earlier: "更早",
              more: "更多",
              fewer: "收起",
              approve: "确认",
              decline: "取消",
            }}
            className="w-full"
          />

          {planInterrupt && onResumePlan && (
            <div className="flex flex-wrap items-center justify-between gap-2.5 rounded-[10px] border border-orange/30 bg-orange-tint/45 px-3.5 py-2.5 text-[12px]">
              <div className="flex min-w-0 items-center gap-2 text-ink-2">
                <AlertTriangle className="size-3.5 shrink-0 text-orange" />
                <span className="min-w-0">
                  <strong className="font-medium text-ink">推进计划已中断</strong>
                  {" · "}
                  已完成 {planInterrupt.done}/{planInterrupt.total}
                  {planInterrupt.failed > 0 ? ` · ${planInterrupt.failed} 步失败` : ""}
                  {planInterrupt.canceled > 0 ? ` · ${planInterrupt.canceled} 步已取消` : ""}
                  {planInterrupt.hasOutcomeUnknown
                    ? "（存在待节点对账记录，请稍候）"
                    : "（将保留已完成步骤，从中断处继续）"}
                </span>
              </div>
              <button
                type="button"
                disabled={resumingPlan || planInterrupt.hasOutcomeUnknown}
                onClick={() => {
                  setResumingPlan(true);
                  void onResumePlan().finally(() => setResumingPlan(false));
                }}
                className="ade-press inline-flex h-7 shrink-0 items-center gap-1.5 rounded-[7px] bg-ink px-3 text-[12px] font-medium text-canvas transition-opacity hover:opacity-90 disabled:opacity-45"
              >
                <RotateCcw className={`size-3 ${resumingPlan ? "animate-spin" : ""}`} />
                <span>{resumingPlan ? "正在恢复调度…" : "恢复并继续执行"}</span>
              </button>
            </div>
          )}
        </div>
      )}

      {/* Slim, full-width hairline wakeup timer bar(s) — crisp countdown, zero visual clutter */}
      {activeTimers.length > 0 && (
        <div className="overflow-hidden rounded-[10px] border border-line bg-surface shadow-hairline">
          {activeTimers.map((tm) => {
            const countdown = formatCountdown(tm.fire_at, nowMs);
            const fireClock = new Date(tm.fire_at).toLocaleTimeString([], {
              hour: "2-digit",
              minute: "2-digit",
            });
            const reason = tm.reason?.trim() || "定时自动唤醒复检";
            const expanded = expandedTimerId === tm.id;
            const busy = cancelingId === tm.id;

            return (
              <div key={tm.id} className="border-b border-line last:border-b-0">
                <div className="flex items-center justify-between gap-3 px-3.5 py-2.5">
                  <button
                    type="button"
                    onClick={() => setExpandedTimerId(expanded ? null : tm.id)}
                    className="flex min-w-0 flex-1 items-center gap-2 text-left"
                  >
                    <span className="flex size-5 shrink-0 items-center justify-center rounded-[6px] bg-orange-tint text-orange">
                      <Clock className="size-3" />
                    </span>
                    <span className="truncate text-[12.5px] font-medium text-ink">{reason}</span>
                    {tm.cron_expr && (
                      <span className="hidden shrink-0 items-center rounded-[5px] border border-line bg-inset px-1.5 py-0.5 font-mono text-[10.5px] text-ink-2 sm:inline-flex">
                        ↻ {tm.cron_expr}
                      </span>
                    )}
                    {tm.prompt && (
                      <span className="shrink-0 text-ink-3">
                        {expanded ? (
                          <ChevronDown className="size-3.5" />
                        ) : (
                          <ChevronRight className="size-3.5" />
                        )}
                      </span>
                    )}
                  </button>

                  <div className="flex shrink-0 items-center gap-2">
                    <span className="inline-flex items-center gap-1.5 rounded-full bg-orange-tint px-2.5 py-0.5 text-[11.5px] font-medium text-orange tabular-nums">
                      <span>{countdown}</span>
                      <span className="opacity-55">·</span>
                      <span className="font-mono text-[11px]">{fireClock}</span>
                    </span>
                    {onCancelTimer && (
                      <button
                        type="button"
                        disabled={busy}
                        title="取消这次定时唤醒"
                        onClick={() => {
                          setCancelingId(tm.id);
                          void onCancelTimer(tm.id).finally(() => setCancelingId(null));
                        }}
                        className="inline-flex h-6 items-center gap-1 rounded-[6px] px-2 text-[11.5px] text-ink-3 transition-colors hover:bg-hover hover:text-ink disabled:opacity-50"
                      >
                        <X className="size-3" />
                        <span>{busy ? "取消中" : "取消"}</span>
                      </button>
                    )}
                  </div>
                </div>

                {expanded && tm.prompt && (
                  <div className="border-t border-line/70 bg-inset/45 px-3.5 py-2 text-[12px] leading-relaxed text-ink-2 whitespace-pre-wrap break-words">
                    {tm.prompt}
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
