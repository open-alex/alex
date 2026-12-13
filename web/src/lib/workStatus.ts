import type { MatterDTO, FrontDeskStreamItemDTO as Stream } from "../api/client";

const phases: Record<string, string> = {
  queued: "排队中",
  dispatching: "派发中",
  running: "执行中",
  awaiting_approval: "待决定",
  cancelling: "停止中",
  outcome_unknown: "待核对",
};

export function activeStates(row: {
  active_run_states?: string[];
  active_run_state?: string;
  latest_run_state?: string;
}) {
  const single = row.active_run_state ?? row.latest_run_state;
  return (row.active_run_states ?? (single ? [single] : [])).filter((state) => Object.hasOwn(phases, state));
}

export function executionSummary(states: string[]) {
  return Object.entries(phases)
    .flatMap(([key, label]) => {
      const n = states.filter((s) => s === key).length;
      return n ? [n > 1 ? label + " × " + n : label] : [];
    })
    .join(" · ");
}

export function unfinished(m: MatterDTO) {
  return m.state !== "done" && m.state !== "canceled";
}

export function systemMatter(m: MatterDTO) {
  return m.source_channel?.trim().toLowerCase().startsWith("system:") ?? false;
}

export function idleReason(m: MatterDTO) {
  if (m.state !== "active" || activeStates(m).length) return "";
  if (m.latest_run_state === "canceled") return "上次执行已取消，事项尚未关闭";
  if (m.latest_run_state?.startsWith("failed_")) return "上次执行失败，事项尚未关闭";
  return "当前没有执行";
}

export function needsDecision(m: MatterDTO, gates = 0) {
  const states = activeStates(m);
  return (
    gates > 0 ||
    m.state === "waiting_human" ||
    (m.state === "verifying" && !states.length) ||
    states.some((s) => s === "awaiting_approval" || s === "outcome_unknown")
  );
}

export function matchesWorkFilter(m: MatterDTO, filter: string, gates = 0) {
  switch (filter) {
    case "all": return true;
    case "unfinished": return unfinished(m);
    case "running": return activeStates(m).includes("running");
    case "live": return activeStates(m).length > 0;
    case "needs": return needsDecision(m,gates);
    case "stopped": return unfinished(m) && !activeStates(m).length;
    default: return m.state === filter;
  }
}

export function matchesMatter(m: MatterDTO, q: string) {
  return [
    m.title,
    m.source_channel,
    m.latest_summary,
    m.context_pack?.intent,
    idleReason(m),
    executionSummary(activeStates(m)),
  ].some((value) => value?.toLowerCase().includes(q.trim().toLowerCase()));
}

export function closureImpact(m: MatterDTO, gates?: number) {
  const active = activeStates(m);
  return [
    active.length ? "当前有 " + active.length + " 次执行在途。" : "",
    gates ? "有 " + gates + " 项审批待决定。" : "",
    "关闭会撤销关联审批和唤醒，清空专属会话的排队消息，并请求停止在途执行。停止以节点回执为准。",
  ].join("");
}

export function confirmClosure(m: MatterDTO, next: string, gates: number) {
  if (next !== "done" && next !== "canceled") return true;
  return window.confirm(
    "确定" + (next === "done" ? "完成" : "取消") + "「" + m.title + "」？\n" + closureImpact(m, gates),
  );
}

export function closedMessage(m: MatterDTO) {
  return (
    (m.state === "done" ? "事项已完成" : "事项已取消") + (activeStates(m).length ? "，正在等待停止回执" : "")
  );
}

export function confirmStop(queued = false) {
  return window.confirm(
    "确定停止这次执行？将撤销本次执行的未决审批，保留事项和其他执行。" +
      (queued ? "停止后排队消息可能继续执行。" : ""),
  );
}

export function running(stream: Stream) {
  return activeStates(stream).includes("running");
}
