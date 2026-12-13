import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import assert from "node:assert/strict";
import { createServer } from "vite";

// Exercise the production parser without a model, network requests or a live Hub.
const vite = await createServer({
  server: { middlewareMode: true, hmr: false, watch: null },
  optimizeDeps: { noDiscovery: true },
});
try {
  const { GoalWorkDetail, goalSummary, proofLabel, historicalProof, workLabel, needsAttention } =
    await vite.ssrLoadModule("/src/views/GoalProgress.tsx");
  const base = { id:"a", name:"甲", phase:1, status:"active", standard:"核对", next:"回查", evidence:"", matter:"" };
  const shared = {matter_thread:"work", matter_state:"active", pending_gates:1, gate_state:"open",
    execution:{run_id:"run",thread_id:"work",state:"failed_fatal",step_id:"step",summary:"NEVER_EXPOSE"}};
  const failed={...base,id:"b",matter:"m",work:shared,pending:"范围未定",blocker:"等待对齐"};
  const stale={...base,id:"c",matter:"m",work:shared,evidence:"样本",expires:"2001-01-01"};
  const summary=goalSummary([base,failed,stale,failed]);
  for(const part of ["3 个目标","需关注 2","受阻 1","有待讨论项 1","缺证据 2","证据过期 1","待审批 1"]) assert.ok(summary.includes(part),summary);
  assert.doesNotMatch(summary,/%|待审批 2/);
  assert.equal(workLabel(base),"无关联事项");
  assert.equal(workLabel({...base,matter:"unknown"}),"事项状态未知");
  assert.equal(proofLabel(stale),"证据已过期");
  assert.equal(proofLabel({...base,status:"done",evidence:"已核验"}),"已验收");
  assert.match(historicalProof(stale,{...stale,phase:2}),/不计入当前验收/);
  assert.match(historicalProof(stale,{...stale,standard:"新标准"}),/不计入当前验收/);
  assert.match(workLabel({...failed,work:{...shared,execution:{state:"succeeded"}}}),/运行成功，目标未达成/);
  assert.ok(needsAttention({...base,matter:"m",work:{...shared,pending_gates:0}}));
  const rendered=renderToStaticMarkup(createElement(GoalWorkDetail,{goal:failed,select:()=>{}}));
  assert.match(rendered,/执行失败/);
  assert.match(rendered,/查看待审批事项/);
  assert.doesNotMatch(rendered,/NEVER_EXPOSE|%/);
  const { TopicPlanPreview, selectedPlans, reviewRole } = await vite.ssrLoadModule("/src/views/GoalsView.tsx");
  const source = {id:"entry",kind:"conclusion",plans:[{thread:"line",title:"<script>ignored</script>",next:"核对差异",standard:"来源可查",questions:["q"]}]};
  const preview=renderToStaticMarkup(createElement(TopicPlanPreview,{entry:source,entries:[source,{kind:"question",id:"q",body:"范围未定"}]}));
  for(const text of ["建立待办","核对差异","来源可查","范围未定","先对齐","entry","line"]) assert.ok(preview.includes(text));
  assert.ok(!preview.includes("<script>"));
  assert.equal(reviewRole({kind:"conclusion",body:"重复 /?t=line"},[source]),"log");
  assert.equal(reviewRole({kind:"conclusion",body:"新口径"},[source]),"conclusion");
  const earlier={...source,plans:[{...source.plans[0],question_bodies:{q:"首条待核实"}}]};
  const linked=renderToStaticMarkup(createElement(TopicPlanPreview,{entry:earlier,entries:[earlier]}));
  assert.ok(linked.includes("首条待核实") && linked.includes("跨页依赖"));
  const planForm=new FormData();
  assert.deepEqual(selectedPlans(source,planForm),[]);
  planForm.set("review-plan-line","on");
  planForm.append("review-question-line","extra");
  assert.deepEqual(selectedPlans(source,planForm)[0].questions,["q","extra"]);
  assert.ok(!JSON.stringify(selectedPlans(earlier,planForm)).includes("首条待核实"));
  const { AgentTurnCard } = await vite.ssrLoadModule("/src/components/ade/AgentTurnCard.tsx");
  const full = "复查".repeat(2500) + "末尾凭据";
  const run = { id: "run", state: "succeeded", harness_instance_id: "codex", summary: "截断摘要..." };
  for (const events of [[], [
    { kind: "run.message", summary: "中途进度" },
    { kind: "run.tool_call", summary: "command_execution [completed]: TOOL_PRIVATE" },
    { kind: "run.terminal", summary: run.summary },
  ]]) {
    const render = (fallbackText) => renderToStaticMarkup(createElement(AgentTurnCard, {
      run, events, fallbackText, isLatest: true,
    }));
    assert.match(render(full), /末尾凭据/);
    assert.doesNotMatch(render(full), /截断摘要|中途进度|TOOL_PRIVATE/);
    assert.doesNotMatch(render(""), /截断摘要|中途进度|TOOL_PRIVATE/);
  }
  const interrupted = renderToStaticMarkup(createElement(AgentTurnCard, {
    run:{...run,state:"failed_fatal",error_code:"execution_failed",error_message:"PRIVATE_ERROR"},
    events:[{kind:"run.tool_call",summary:"command_execution [completed]: PRIVATE_COMMAND"}],
    resumed:true,fallbackText:"已收到的正文",isLatest:true,
  }));
  for (const label of ["执行失败","可能不完整","已收到的正文","已请求续接"]) assert.ok(interrupted.includes(label));
  assert.doesNotMatch(interrupted,/PRIVATE_ERROR|PRIVATE_COMMAND|运行中/);
  const { candidates, duplicate } = await vite.ssrLoadModule("/src/views/goalCandidates.ts");
  const metric = { name: "响应时间", direction: "down", baseline: 30, current: 22, target: 15, unit: "分钟" };
  const proposal = {
    name: "改善响应", kind: "KPI", cycle: "Q1", due: "2030-03-31",
    next: "复查样本", standard: "验证响应时间", metrics: [metric],
    note: "原表第 3 行", reason: "负责人缺失",
    action: "finish", id: "foreign", turn: "foreign", thread: "foreign",
    evidence: "untrusted", status: "done", matter: "foreign",
  };
  const parse = (x) => candidates(JSON.stringify([x]), "source", "turn")[0];
  const result = parse(proposal);
  assert.equal(result.action, "create");
  assert.equal(result.thread, "source");
  assert.equal(result.turn, "turn");
  for (const k of ["id", "evidence", "status", "matter"]) assert.equal(result[k], undefined);
  assert.equal(result.reason, proposal.reason);
  assert.deepEqual(result.metrics, [metric]);
  assert.equal(duplicate(result, [proposal]), proposal);
  assert.equal(duplicate({ ...result, cycle: "Q2" }, [proposal]), undefined);
  assert.throws(() => parse({ ...proposal, metrics: [{ ...metric, current: null }] }));
  assert.throws(() => parse({ ...proposal, metrics: [{ ...metric, direction: "unknown" }] }));
  assert.throws(() => parse({ ...proposal, note: "" }));
  assert.throws(() => candidates("[]", "source", "turn"));
  console.log("Goal candidate validation passed.");
} finally {
  await vite.close();
}
