import {executionSummary} from "../lib/workStatus";
import type { Goal } from "../api/client";
import { ExecutionLine, executionLabel } from "../components/ade/ExecutionLine";

const matterStates: Record<string,string> = {
  intake: "待规划", active: "推进阶段", waiting_human: "等你决定",
  waiting_external: "等待外部条件", verifying: "待验收", done: "已完成", canceled: "已取消",
};
const gateStates: Record<string,string> = {
  open: "待审批", resolving: "裁决中", resolved: "已裁决", expired: "已过期", canceled: "已取消",
};

export function expired(g: Goal) {
  return Boolean(g.evidence && g.expires && g.expires < new Date().toISOString().slice(0, 10));
}

export function historicalProof(row: Goal, current: Goal) {
  if (row.phase !== current.phase || row.standard !== current.standard ||
      row.cycle !== current.cycle || row.evidence !== current.evidence ||
      row.expires !== current.expires || row.proofSource !== current.proofSource)
    return "历史证据，不计入当前验收";
  return proofLabel(current);
}

export function proofLabel(g: Goal) {
  if (!g.evidence?.trim()) return "无达标证据";
  if (expired(g)) return "证据已过期";
  return g.status === "done" ? "已验收" : "有证据，待验收";
}

function needsReview(g: Goal) {
  const work = g.work;
  const state = work?.execution?.state;
  return Boolean(g.matter && (!work?.matter_thread || work.pending_gates ||
    ["waiting_human","waiting_external","verifying","canceled"].includes(work.matter_state) ||
    work.active_run_states?.some(state => state === "awaiting_approval" || state === "outcome_unknown") || state?.startsWith("failed_") || state === "outcome_unknown" || state === "awaiting_approval"));
}

export function needsAttention(g: Goal) {
  return expired(g) || needsReview(g) || (g.status !== "done" && Boolean(g.blocker || g.pending || g.status === "paused"));
}

// Counts follow the same filtered rows. Approvals belong to a matter and are
// counted only once even when several goals reference that matter.
export function goalSummary(rows: Goal[]) {
  const goals = [...new Map(rows.map(g => [g.id,g])).values()];
  const matters = new Map(goals.filter(g => g.matter).map(g => [g.matter,g.work]));
  const count = (test: (g: Goal) => boolean) => goals.filter(test).length;
  const pending = [...matters.values()].reduce((n,m) => n + (m?.pending_gates ?? 0),0);
  const blocked = count(g => Boolean(g.blocker));
  const outdated = count(expired);
  const pendingEvidence = count(g => !g.evidence?.trim() && g.status !== "done");
  const pendingQuestions = count(g => Boolean(g.pending) && g.status !== "done");
  return [
    goals.length + " 个目标",
    "已完成 " + count(g => g.status === "done"),
    "需关注 " + count(needsAttention),
    blocked ? "受阻 " + blocked : "",
    pendingQuestions ? "有待讨论项 " + pendingQuestions : "",
    pendingEvidence ? "缺证据 " + pendingEvidence : "",
    pending ? "待审批 " + pending : "",
    outdated ? "证据过期 " + outdated : "",
  ].filter(Boolean).join(" · ");
}

export function workLabel(g: Goal) {
  if (!g.matter) return "无关联事项";
  const work = g.work;
  if (!work?.matter_thread) return "事项状态未知";
  const state = work.execution?.state;
  const status = state === "succeeded"
    ? g.status === "done" ? "运行成功" : "运行成功，目标未达成"
    : state ? executionLabel(state) : "暂无运行";
  const live = executionSummary(work.active_run_states ?? []);
  const previous = live && state && !work.active_run_states?.includes(state) ? "最近一次 · " + status : "";
  return [live || status, previous,work.pending_gates ? "待审批 " + work.pending_gates : ""].filter(Boolean).join(" · ");
}

export function GoalWorkDetail({goal:g,select}:{goal:Goal;select:(id:string)=>void}) {
  const w=g.work;
  if (!w?.matter_thread || !g.matter) return <p>{workLabel(g)}</p>;
  const open=()=>select(w.matter_thread);
  return <>
    <p>事项 · {matterStates[w.matter_state] ?? "状态未知"}　{workLabel(g)}</p>
    {w.execution && <>
      <ExecutionLine hint={w.execution} open={open} showActivity={false} />
      <small>运行 {w.execution.run_id} {w.run_created_at && " · 创建于 " + new Date(w.run_created_at).toLocaleString()}</small>
    </>}
    <p>最近审批 · {w.gate_state ? gateStates[w.gate_state] ?? "状态未知" : "暂无记录"}
      {w.gate_at && " · " + new Date(w.gate_at).toLocaleString()}
      {w.pending_gates > 0 && <button type="button" onClick={open}>查看待审批事项</button>}
    </p>
  </>;
}
