import type { RunDTO } from "../../api/client";

type Hint = NonNullable<RunDTO["execution"]>;

const activity: Record<string,string> = {
  command: "有命令执行记录",
  file_change: "记录了文件变更",
  tool: "调用了工具",
  "run.message": "更新了答复",
  "run.tool_call": "调用了工具",
  "run.tool_result": "收到工具结果",
  "run.artifact": "记录了产物",
};
const labels: Record<string,string> = {
  queued: "排队中，等待执行节点",
  dispatching: "派发中，等待节点确认",
  running: "运行中",
  awaiting_approval: "等待你审批",
  outcome_unknown: "结果未知，等待节点对账",
  cancelling: "正在停止，等待节点确认",
  canceled: "已取消",
  failed_quota: "额度受限，本次已停止",
  failed_transient: "执行失败，已停止",
  failed_fatal: "执行失败，已停止",
  succeeded: "本轮已结束",
};

function stamp(iso?: string) {
  if (!iso || !Number.isFinite(Date.parse(iso))) return "";
  return new Date(iso).toLocaleString("zh-CN", {month:"2-digit",day:"2-digit",hour:"2-digit",minute:"2-digit",second:"2-digit",hour12:false});
}

export function executionLabel(state: string) {
  return labels[state] ?? "状态待核对";
}

export function deskState(state: string | undefined, working: number) {
  return (state ? "总台本轮 · " + executionLabel(state) : "总台空闲") +
    (working ? " · " + working + " 个关联会话运行中" : "");
}

// Only typed state and allowlisted categories are rendered. Raw event data
// and driver errors stay out of the status line.
export function ExecutionLine({hint,body=false,open,title,showActivity=true}:{
  hint:Hint; showActivity?:boolean; body?:boolean; open?:()=>void; title?:string;
}) {
  const failed = hint.state.startsWith("failed_");
  const waiting = ["outcome_unknown","awaiting_approval","cancelling"].includes(hint.state);
  const live = ["queued","dispatching","running"].includes(hint.state);
  const at = stamp(hint.activity_at);
  const ended = stamp(hint.finished_at);
  const subject = hint.successor ? "前步已结束 · 后继步骤" : hint.step_id ? "事项步骤" : "会话";
  const phase = hint.matter_state === "verifying" ? "事项待验收" :
    hint.matter_state === "waiting_human" ? "事项待你决定" :
    hint.matter_state === "waiting_external" ? "事项等待外部条件" :
    hint.matter_state === "canceled" ? "事项已取消" :
    hint.matter_state === "done" ? "事项已结束" : "";
  return <div className="execution-line" data-tone={failed?"error":waiting?"wait":live?"live":"quiet"}>
    <strong>{subject} · {executionLabel(hint.state)}</strong>
    {title && <span className="execution-title">{title}</span>}
    {phase && <span>{phase}</span>}
    {at && activity[hint.activity] ? <span>最近进展 · {activity[hint.activity]} <time dateTime={hint.activity_at}>{at}</time></span>
      : showActivity && live && <span>尚无可核实的进展记录</span>}
    {ended && !waiting && !live && <span>结束于 <time dateTime={hint.finished_at}>{ended}</time></span>}
    {failed && body && <span>已保留收到的正文，可能不完整，不能据此确认成功。</span>}
    {hint.state==="outcome_unknown" && <span>请勿重复派发</span>}
    {open && <button type="button" className="ws-link" onClick={open}>{hint.state==="awaiting_approval" && title ? "进入会话审批" : "查看执行"}</button>}
  </div>;
}
