import { useEffect, useMemo, useRef, useState } from "react";
import { AlertTriangle, ChevronDown, ChevronRight, Clock, ListChecks, RotateCcw, X } from "lucide-react";
import type { RunDTO, ScheduledTimerDTO, StepDTO } from "../../api/client";
export interface ThreadProgressTrailProps {
  steps: StepDTO[];
  runs: RunDTO[];
  timers: ScheduledTimerDTO[];
  agentLabel?: string;
  onCancelTimer?: (timerId: string) => Promise<void>;
  onResumePlan?: () => Promise<void>;
}

const stepLabels: Record<string, string> = {
  succeeded: "已完成",
  skipped: "已跳过",
  failed: "失败",
  running: "执行中",
  blocked: "受阻",
  pending: "待执行",
  ready: "已就绪",
  canceled: "已取消",
};

function stepLabel(step: StepDTO, run?: RunDTO) {
  if (step.state === "running" || step.state === "blocked" || step.state === "ready") {
    switch (run?.state) {
      case "awaiting_approval":
        return "待审批";
      case "queued":
        return "排队中";
      case "dispatching":
        return "正在分派";
      case "outcome_unknown":
        return "等待核对执行结果";
      case "cancelling":
        return "正在取消";
    }
  }
  return stepLabels[step.state] ?? "状态未知";
}

function formatElapsed(run: RunDTO, now: number) {
  if (!run.started_at) return;
  const end = run.finished_at ? Date.parse(run.finished_at) : run.state === "running" ? now : NaN;
  const ms = end - Date.parse(run.started_at);
  if (!Number.isFinite(ms) || ms < 0) return;
  const seconds = Math.floor(ms / 1000);
  return seconds < 60 ? seconds + " 秒" : Math.floor(seconds / 60) + " 分 " + (seconds % 60) + " 秒";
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
  const [expandedStepId, setExpandedStepId] = useState<string | null>(null);
  const [cancelingId, setCancelingId] = useState<string | null>(null);
  const [resumingPlan, setResumingPlan] = useState(false);

  const ticking = activeTimers.length > 0 || runs.some((r) => r.state === "running");
  useEffect(() => {
    if (!ticking) return;
    setNowMs(Date.now());
    const id = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [ticking]);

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

  const stepList = useRef<HTMLOListElement>(null);
  const current = steps.flatMap((step, index) =>
    step.state === "running" || step.state === "blocked" ? [index] : [],
  );
  const finished = steps.filter((s) => s.state === "succeeded").length;
  const skipped = steps.filter((s) => s.state === "skipped").length;

  const planInterrupt = useMemo(() => {
    if (steps.length === 0) return null;
    let done = 0;
    let active = 0;
    let failed = 0;
    let canceled = 0;
    for (const st of steps) {
      switch (st.state) {
        case "succeeded":
          done++;
          break;
        case "skipped":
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

  if (!steps.length && !activeTimers.length) return null;

  return (
    <div className="ade-view-enter w-full space-y-2.5">
      {steps.length > 0 && (
        <div className="space-y-2">
          <details open className="ade-card px-4 py-3 text-[13px]">
            <summary className="cursor-pointer font-medium">
              <ListChecks className="mr-2 inline size-4" aria-hidden="true" />
              推进计划 · 已完成 {finished}/{steps.length}
              {skipped > 0 && " · 跳过 " + skipped}
              {agentLabel && <span className="ml-2 break-all text-xs text-ink-3">{agentLabel}</span>}
            </summary>
            {current.length > 0 && (
              <div className="mt-2 flex flex-wrap gap-2">
                {current.map((index) => {
                  const step = steps[index];
                  return (
                    <button
                      type="button"
                      key={step.id}
                      className="max-w-full truncate rounded-md bg-inset px-2 py-1 text-xs font-medium text-accent-ink"
                      onClick={() => {
                        const item = stepList.current?.children[index] as HTMLLIElement | undefined;
                        item?.focus({ preventScroll: true });
                        item?.scrollIntoView({ block: "nearest" });
                      }}
                    >
                      {stepLabel(step, latestRunByStep.get(step.id))} · 第 {index + 1} 步 {step.name}
                    </button>
                  );
                })}
              </div>
            )}
            <ol
              ref={stepList}
              className="mt-3 max-h-80 overflow-auto pr-1"
              aria-label="计划步骤"
            >
              {steps.map((step, index) => {
                const run = latestRunByStep.get(step.id);
                const elapsed = run && formatElapsed(run, nowMs);
                const isLast = index === steps.length - 1;
                const isDone = step.state === "succeeded";
                const isRunning = step.state === "running";
                const isWarn =
                  step.state === "failed" ||
                  step.state === "blocked" ||
                  run?.state === "awaiting_approval";
                const isSkipped = step.state === "skipped" || step.state === "canceled";
                const expanded = expandedStepId === step.id;
                const info = [
                  run?.node_id ? `@${run.node_id}` : null,
                  run?.harness_instance_id,
                  run?.model || step.model,
                  elapsed,
                  run?.cost_usd && run.cost_usd > 0 ? `估算 $${run.cost_usd.toFixed(4)}` : null,
                ]
                  .filter(Boolean)
                  .join(" · ");
                return (
                  <li
                    key={step.id}
                    tabIndex={-1}
                    className="relative flex gap-3 pb-3 last:pb-0 focus-visible:outline-offset-[-2px]"
                  >
                    {/* Self-authored lightweight SVG vertical progress rail */}
                    <div className="relative flex w-5 shrink-0 flex-col items-center">
                      <svg
                        width="20"
                        height="20"
                        viewBox="0 0 20 20"
                        aria-hidden="true"
                        className="relative z-10 shrink-0"
                      >
                        {isRunning && (
                          <circle
                            cx="10"
                            cy="10"
                            r="8.5"
                            fill="none"
                            stroke="var(--accent)"
                            strokeWidth="1.5"
                            opacity="0.35"
                            className="animate-ping"
                            style={{ transformOrigin: "10px 10px" }}
                          />
                        )}
                        <circle
                          cx="10"
                          cy="10"
                          r="7"
                          fill={
                            isDone
                              ? "var(--accent)"
                              : isRunning
                                ? "var(--accent-tint)"
                                : isWarn
                                  ? "var(--orange-tint, #fff4e5)"
                                  : "var(--surface)"
                          }
                          stroke={
                            isDone || isRunning
                              ? "var(--accent)"
                              : isWarn
                                ? "var(--orange, #b76921)"
                                : "var(--line-strong)"
                          }
                          strokeWidth="1.6"
                        />
                        {isDone && (
                          <path
                            d="M6.8 10.2 L9 12.4 L13.4 7.8"
                            fill="none"
                            stroke="#fff"
                            strokeWidth="1.8"
                            strokeLinecap="round"
                            strokeLinejoin="round"
                          />
                        )}
                        {isRunning && <circle cx="10" cy="10" r="2.8" fill="var(--accent)" />}
                        {isWarn && (
                          <path
                            d="M10 6.8 V10.6 M10 13.1 V13.3"
                            stroke="var(--orange, #b76921)"
                            strokeWidth="1.8"
                            strokeLinecap="round"
                          />
                        )}
                        {isSkipped && (
                          <path
                            d="M7.2 10 H12.8"
                            stroke="var(--ink-3)"
                            strokeWidth="1.6"
                            strokeLinecap="round"
                          />
                        )}
                      </svg>
                      {!isLast && (
                        <svg
                          width="2"
                          className="mt-0.5 min-h-[18px] w-0.5 flex-1"
                          preserveAspectRatio="none"
                          aria-hidden="true"
                        >
                          <line
                            x1="1"
                            y1="0"
                            x2="1"
                            y2="100%"
                            stroke={isDone ? "var(--accent)" : "var(--line-strong)"}
                            strokeWidth="1.5"
                            strokeDasharray={isDone || isRunning ? undefined : "3 3"}
                          />
                        </svg>
                      )}
                    </div>

                    <div className="min-w-0 flex-1 pt-0.5">
                      <button
                        type="button"
                        onClick={() => setExpandedStepId(expanded ? null : step.id)}
                        className="flex w-full items-start justify-between gap-2 text-left"
                      >
                        <span className="flex min-w-0 items-center gap-1.5 break-words font-medium text-ink">
                          {expanded ? (
                            <ChevronDown className="size-3.5 shrink-0 text-ink-3" />
                          ) : (
                            <ChevronRight className="size-3.5 shrink-0 text-ink-3" />
                          )}
                          <span>
                            {index + 1}. {step.name || "未命名步骤"}
                          </span>
                        </span>
                        <span
                          className={
                            isWarn
                              ? "shrink-0 text-xs font-semibold text-orange"
                              : isRunning
                                ? "shrink-0 text-xs font-semibold text-accent-ink"
                                : isDone
                                  ? "shrink-0 text-xs text-accent-ink"
                                  : "shrink-0 text-xs text-ink-3"
                          }
                        >
                          {stepLabel(step, run)}
                        </span>
                      </button>
                      {info && <p className="mt-0.5 pl-5 break-all text-xs text-ink-3">{info}</p>}
                      {expanded && (
                        <div className="mt-1.5 ml-5 space-y-1 rounded-md border border-line bg-inset/60 px-2.5 py-2 text-xs text-ink-2">
                          {step.prompt && (
                            <p className="whitespace-pre-wrap break-words text-ink-2">
                              {step.prompt.slice(0, 240)}
                              {step.prompt.length > 240 ? "…" : ""}
                            </p>
                          )}
                          {run?.summary && (
                            <p className="whitespace-pre-wrap break-words text-ink">
                              最近结果：{run.summary.slice(0, 240)}
                            </p>
                          )}
                          {run?.error_message && (
                            <p className="break-words text-orange">
                              异常：{run.error_message.slice(0, 200)}
                            </p>
                          )}
                          {!step.prompt && !run?.summary && !run?.error_message && (
                            <p className="text-ink-3">暂无步骤执行详情。</p>
                          )}
                        </div>
                      )}
                    </div>
                  </li>
                );
              })}
            </ol>
          </details>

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
