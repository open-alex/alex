import { activeStates, executionSummary, idleReason } from "./workStatus";
import type { GateDTO, GateOptionDTO, MatterDTO, FrontDeskStreamItemDTO } from "../api/client";
import { cleanSummaryLine } from "./format";

const kinds: Record<string, string> = {
  code_merge: "代码合并",
  design_confirm: "方案确认",
  budget_cap: "预算确认",
  mitigation_approval: "止损审批",
  high_risk_tool: "工具授权",
  permission_request: "权限申请",
  human_question: "需要决定",
  outbound_send: "对外发送",
  secret_grant: "凭据授权",
  external_inquiry: "外部问询",
};
const builtInLabels: Record<string, string> = {
  "Keep Waiting": "继续等待",
  "Cancel Matter": "取消事项",
  "Approve & Continue": "提高预算并继续",
  "Approve & Merge": "批准合并",
  "Approve, Merge & Push": "合并并推送",
  Reject: "拒绝",
  "Approve & Publish HTML": "批准并发布网页",
  "Approve & Start Coding": "批准并开始实施",
  "Request Changes": "要求修改",
  "Approve Once": "仅授权一次",
  "Allow Once": "仅允许这次",
  Deny: "拒绝",
  Retry: "重试",
};
export function choiceLabel(gate: GateDTO, opt: GateOptionDTO) {
  if (opt.id === "abort" && !gate.matter_id && opt.label === "Cancel Matter") return "停止本次运行";
  return builtInLabels[opt.label] || opt.label || opt.id;
}
export function isStall(gate: GateDTO) {
  return gate.kind === "human_question" && gate.title.startsWith("Watchdog (stall):");
}
export function decisionKind(gate: GateDTO) {
  if (isStall(gate)) return "进度停滞";
  if (gate.kind === "human_question" && gate.title.startsWith("Watchdog (repeated_tool_loop):")) return "重复操作";
  if (gate.kind === "human_question" && gate.title.startsWith("Watchdog (consecutive_tool_failures):")) return "连续失败";
  return kinds[gate.kind] || "待确认";
}
export function decisionTitle(gate: GateDTO) {
  if (isStall(gate)) return "执行长时间没有新进展，要继续等吗？";
  if (gate.kind === "budget_cap" && gate.title.startsWith("Budget guardrail breached:"))
    return "已触及预算上限，如何处理？";
  return gate.title || decisionKind(gate);
}
export function decisionSummary(gate: GateDTO) {
  const stall = gate.summary.match(
    /^Run \S+ on node (.+?) \((.+?)\) emitted no progress for (?:(\d+)h)?(?:(\d+)m)?(\d+)s\.$/,
  );
  if (stall && isStall(gate)) {
    const [, node, agent, h, m, s] = stall;
    return `${node} 上的 ${agent} 已有 ${h ? h + " 小时 " : ""}${m ? m + " 分 " : ""}${s} 秒没有上报进展。暂时无法确认执行是否卡住。`;
  }
  const cost = gate.summary.match(
    /^(matter|daily|run) cost ([\d.]+) > limit ([\d.]+): budget limit exceeded$/,
  );
  if (cost && gate.kind === "budget_cap")
    return `${cost[1] === "matter" ? "本事项" : cost[1] === "daily" ? "当日" : "本轮"}已用 $${cost[2]}，上限 $${cost[3]}。`;
  return gate.summary;
}
export function consequence(gate: GateDTO, opt: GateOptionDTO) {
  if (gate.kind === "human_question" && opt.id === "execute_after_success_once")
    return "前序运行及步骤成功后，仅执行这一步一次。若已成功则立即复核派发。目标变更、暂停或授权过期时停止。";
  if (gate.kind === "human_question" && opt.id === "execute_now_once")
    return "批准后立即执行这一步，仅执行一次。计划或权限变化时停止，结果回到总台，不自动进入下一阶段。";
  if (opt.id === "abort" && opt.label === "Cancel Matter")
    return gate.matter_id ? "将取消整个事项，并请求停止关联运行。" : "将请求停止本次运行。";
  if (opt.id === "continue" && opt.label === "Keep Waiting") return "保留本次运行。若接下来仍无新进展，系统会在下一个检测周期再次提醒。";
  if (opt.id === "raise_budget" && gate.matter_id)
    return "事项预算将提高到当前上限和已用金额中较大者再加 10 美元。单次和每日上限仍然有效。";
  if (gate.kind === "code_merge" && opt.id === "approve")
    return gate.evidence_refs?.includes("push:true")
      ? "合并后将向远端推送。"
      : "将提交合并决定，实际结果以执行回执为准。";
  if (gate.kind === "secret_grant" && opt.id === "approve_once")
    return "允许本事项在执行时使用这项凭据一次。";
  if (gate.kind === "permission_request" && opt.id === "authorize_and_continue")
    return "确认你已完成相应外部权限授权后，Alex 将自动继续完成原任务。";
  if (gate.kind === "permission_request" && opt.id === "fallback_text")
    return "本次不授权外部写入，由 Alex 直接把整理后的正文发回当前对话。";
  if (gate.kind === "permission_request" && opt.id === "cancel")
    return "取消本次任务，不会向对话发送冗长替代内容。";
  if (gate.kind === "design_confirm" && opt.id === "publish_html") return "将批准方案并请求发布网页。";
  if (gate.kind === "design_confirm" && opt.id === "spawn_coding") return "将批准方案并请求开始实施。";
  return "仅提交本次选择。执行结果将在会话中更新。";
}
export function streamStatus(s: FrontDeskStreamItemDTO) {
  const live = activeStates(s);
  if (live.length > 1) return executionSummary(live) + (s.open_gate_count && !live.includes("awaiting_approval") ? " · 另有待决定" : "");
  if (!live.length && !s.open_gate_count && !["waiting_human","verifying","active","waiting_external"].includes(s.matter_state || "") && (s.group === "archived" || s.state === "archived"))
    return s.matter_state === "done" ? "已完成" : s.matter_state === "canceled" ? "已取消" : "已归档";
  if (live.length === 1 && !s.active_run_state) return executionSummary(live);
  if (s.active_run_state === "outcome_unknown") return "待核对";
  if (s.active_run_state === "running" && s.open_gate_count) return "运行中 · 另有待决定";
  if (s.open_gate_count || s.active_run_state === "awaiting_approval" || s.matter_state === "waiting_human")
    return "待决定";
  if (s.dispatch_missing) return "未启动";
  if (s.active_run_state === "queued") return "排队中";
  if (s.active_run_state === "cancelling") return "停止中";
  if (s.active_run_stall_at && Date.parse(s.active_run_stall_at) <= Date.now()) return "无新进展";
  if (s.active_run_state === "dispatching") return "派发中";
  if (s.active_run_state === "running") return "运行中";
  if (s.group === "needs_you" && s.queued_count > 0) return "未派发";
  if (s.matter_state === "verifying") return "待验收";
  if (s.group === "needs_you") return "需关注";
  if (s.matter_state === "done") return "已完成";
  if (s.matter_state === "canceled") return "已取消";
  if (s.matter_state === "waiting_external") return "等待外部";
  if (s.timer_count) return "已定时";
  if (s.matter_state === "active") return "未结束 · 无执行";
  return "空闲";
}
export function matterStatus(m: MatterDTO) {
  const labels: Record<string, string> = {
    done: "已完成",
    canceled: "已取消",
    waiting_external: "等待外部",
    waiting_human: "待决定",
    verifying: "待验收",
    intake: "待开始",
    active: "进行中",
  };
  return executionSummary(activeStates(m)) || idleReason(m) || labels[m.state] || "查看状态";
}
export function nextWakeupText(s: FrontDeskStreamItemDTO) {
  if (!s.next_wakeup_at || s.active_run_state || !["等待外部", "已定时"].includes(streamStatus(s))) return "";
  const at = new Date(s.next_wakeup_at);
  if (Number.isNaN(at.getTime())) return "";
  const time = at.toLocaleString(undefined, {
    month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false,
  });
  const label = at.getTime() <= Date.now() ? "已到预约时间，等待派发确认" : "下次唤醒";
  return [label + " " + time, s.next_wakeup_reason].filter(Boolean).join(" · ");
}

export function outcomeText(m?: MatterDTO) {
  const lines = m?.latest_summary?.trim().split("\n").map((s) => s.trim()).filter(Boolean) ?? [];
  const summary = lines.find((line) => !/^#{1,6}\s|^\*\*[^*]+\*\*$|^\d+[.)]\s.{1,25}$/u.test(line)) ?? lines[0];
  if (
    !summary ||
    /^(?:run_command|read_file|write_file|edit_file|update_steps|command_execution)\s*\[/i.test(summary)
  )
    return "";
  return cleanSummaryLine(summary).replace(/\*\*(.+?)\*\*/g, "$1");
}
