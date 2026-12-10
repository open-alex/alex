import { useEffect, useMemo, useState } from "react";
import { Clock, ListChecks } from "lucide-react";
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

    for (const tm of activeTimers) {
      const countdown = formatCountdown(tm.fire_at, nowMs);
      const fireClock = new Date(tm.fire_at).toLocaleTimeString([], {
        hour: "2-digit",
        minute: "2-digit",
      });
      const reason = tm.reason?.trim() || "定时自动唤醒复检";
      out.push({
        id: `timer:${tm.id}`,
        title: `${reason}（${countdown}）`,
        state: "waiting",
        tool: { logo: <Clock className="size-3.5 text-orange" />, name: "定时唤醒" },
        ask: `计划于 ${fireClock} 自动唤醒执行：\n${tm.prompt}`,
      });
    }

    return out;
  }, [steps, latestRunByStep, activeTimers, nowMs]);

  if (trailSteps.length === 0) return null;

  const title =
    steps.length > 0 && activeTimers.length > 0
      ? "推进计划与定时唤醒"
      : steps.length > 0
        ? "推进计划"
        : "定时唤醒";

  return (
    <div className="ade-view-enter w-full">
      <AgentTrail
        steps={trailSteps}
        title={title}
        agent={
          agentLabel
            ? { name: agentLabel, logo: <ListChecks className="size-3.5 text-ink-3" /> }
            : undefined
        }
        onDecline={
          onCancelTimer
            ? (step) => {
                if (step.id.startsWith("timer:")) {
                  void onCancelTimer(step.id.slice("timer:".length));
                }
              }
            : undefined
        }
        labels={{
          title,
          running: "执行中",
          approval: "需审批",
          waiting: activeTimers.length > 0 ? "定时唤醒" : "等待中",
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
          decline: "取消唤醒",
        }}
        className="w-full"
      />
    </div>
  );
}
