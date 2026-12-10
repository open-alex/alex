import { ValuePill } from "../beautifui/ValuePill";

type PillTone = "neutral" | "green" | "orange" | "red" | "accent";

export const MATTER_STATES = [
  "intake",
  "active",
  "waiting_human",
  "waiting_external",
  "verifying",
  "done",
  "canceled",
] as const;

export type MatterStateValue = (typeof MATTER_STATES)[number];

const MATTER_STATE_META: Record<string, { label: string; tone: PillTone }> = {
  intake: { label: "待开始", tone: "neutral" },
  active: { label: "进行中", tone: "accent" },
  waiting_human: { label: "待决策", tone: "orange" },
  waiting_external: { label: "等待外部", tone: "orange" },
  verifying: { label: "待确认", tone: "green" },
  done: { label: "已完成", tone: "neutral" },
  canceled: { label: "已取消", tone: "neutral" },
};

const INLINE_STATE_TONE: Record<PillTone, { text: string; dot: string }> = {
  neutral: { text: "text-ink-3", dot: "bg-ink-3" },
  green: { text: "text-green", dot: "bg-green" },
  orange: { text: "text-orange", dot: "bg-orange" },
  red: { text: "text-red", dot: "bg-red" },
  accent: { text: "text-accent", dot: "bg-accent" },
};

export function getMatterStateMeta(
  state: string,
  hasActiveRun?: boolean,
): { label: string; tone: PillTone; live: boolean } {
  if (state === "active" && hasActiveRun) {
    return { label: "运行中", tone: "accent", live: true };
  }
  const m = MATTER_STATE_META[state] ?? { label: state, tone: "neutral" as PillTone };
  return { ...m, live: false };
}

const STEP_STATE_META: Record<string, { label: string; tone: PillTone }> = {
  pending: { label: "Queued", tone: "neutral" },
  ready: { label: "Ready", tone: "accent" },
  running: { label: "Running", tone: "accent" },
  blocked: { label: "Blocked", tone: "orange" },
  succeeded: { label: "Done", tone: "green" },
  failed: { label: "Failed", tone: "red" },
  skipped: { label: "Skipped", tone: "neutral" },
  canceled: { label: "Canceled", tone: "neutral" },
};

const RUN_STATE_META: Record<string, { label: string; tone: PillTone }> = {
  queued: { label: "Queued", tone: "neutral" },
  dispatching: { label: "Dispatching", tone: "accent" },
  running: { label: "Running", tone: "accent" },
  awaiting_approval: { label: "Awaiting Approval", tone: "orange" },
  cancelling: { label: "Cancelling", tone: "orange" },
  succeeded: { label: "Succeeded", tone: "green" },
  failed_quota: { label: "Quota Exhausted", tone: "red" },
  failed_transient: { label: "Rate Limited", tone: "orange" },
  failed_fatal: { label: "Failed", tone: "red" },
  canceled: { label: "Canceled", tone: "neutral" },
  outcome_unknown: { label: "Reconciling", tone: "orange" },
};

const CIRCUIT_STATE_META: Record<string, { label: string; tone: PillTone }> = {
  healthy: { label: "Healthy", tone: "green" },
  rate_limited: { label: "Rate Limited", tone: "orange" },
  quota_exhausted: { label: "Quota Exhausted", tone: "red" },
  half_open: { label: "Probing", tone: "accent" },
};

const NODE_STATE_META: Record<string, { label: string; tone: PillTone }> = {
  online: { label: "Online", tone: "green" },
  handshaking: { label: "Handshaking", tone: "accent" },
  reconciling: { label: "Reconciling", tone: "orange" },
  draining: { label: "Draining", tone: "orange" },
  offline: { label: "Offline", tone: "neutral" },
};

export function MatterStatePill({
  state,
  hasActiveRun,
}: {
  state: string;
  hasActiveRun?: boolean;
}) {
  const m = getMatterStateMeta(state, hasActiveRun);
  return (
    <ValuePill tone={m.tone}>
      {m.live && <span className="mr-1 inline-block size-1.5 animate-pulse rounded-full bg-current" />}
      {m.label}
    </ValuePill>
  );
}

/** Compact dot + label variant for metadata sublines where a boxed pill competes with the title. */
export function MatterStateInline({
  state,
  hasActiveRun,
  className = "",
}: {
  state: string;
  hasActiveRun?: boolean;
  className?: string;
}) {
  const m = getMatterStateMeta(state, hasActiveRun);
  const style = INLINE_STATE_TONE[m.tone];
  return (
    <span className={`inline-flex shrink-0 items-center gap-1 font-medium ${style.text} ${className}`}>
      <span
        className={`size-1.5 shrink-0 rounded-full ${style.dot} ${m.live ? "animate-pulse" : ""}`}
        aria-hidden="true"
      />
      <span>{m.label}</span>
    </span>
  );
}

export function StepStatePill({ state }: { state: string }) {
  const m = STEP_STATE_META[state] ?? { label: state, tone: "neutral" as PillTone };
  return <ValuePill tone={m.tone}>{m.label}</ValuePill>;
}

export function RunStatePill({ state }: { state: string }) {
  const m = RUN_STATE_META[state] ?? { label: state, tone: "neutral" as PillTone };
  return <ValuePill tone={m.tone}>{m.label}</ValuePill>;
}

export function CircuitStatePill({ state }: { state: string }) {
  const m = CIRCUIT_STATE_META[state] ?? { label: state, tone: "neutral" as PillTone };
  return <ValuePill tone={m.tone}>{m.label}</ValuePill>;
}

export function NodeStatePill({ state }: { state: string }) {
  const m = NODE_STATE_META[state] ?? { label: state, tone: "neutral" as PillTone };
  return <ValuePill tone={m.tone}>{m.label}</ValuePill>;
}

export function isActiveRunState(state: string): boolean {
  return (
    state === "queued" ||
    state === "dispatching" ||
    state === "running" ||
    state === "awaiting_approval" ||
    state === "cancelling" ||
    state === "outcome_unknown"
  );
}
