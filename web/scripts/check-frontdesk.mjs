import { readFileSync } from "node:fs";
import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

// Load the same TSX and SVGs as the app, without a listener or a live Hub.
const vite = await createServer({ server: { middlewareMode: true, hmr: false, watch: null }, optimizeDeps: { noDiscovery: true } });
try {
  const { recordView, followUpTurn } = await vite.ssrLoadModule("/src/lib/viewedTurn.ts");
  const turn = { id: "recent", thread_id: "topic", active_run_id: "r", origin: "web", source_channel: "web" };
  const detail = { thread: { id: "topic", space_id: "office", kind: "topic" }, turns: [turn] };
  const seen = recordView(null, "office", "topic", detail, 100);
  const back = recordView(seen, "office", "frontdesk", null, 500);
  assert.equal(followUpTurn(back, "office", 600), "recent");
  assert.equal(followUpTurn(back, "other", 600), undefined);
  assert.equal(followUpTurn(recordView(back,"office","frontdesk",null,300000), "office", 301000), undefined);
  assert.equal(recordView(seen, "office", "other", null, 501), null);
  assert.equal(recordView(null, "office", "topic", {...detail, turns:[{...turn, origin:"channel"}]}, 100), null);
  const { TopicNoteTime } = await vite.ssrLoadModule("/src/components/workspace/TopicNotes.tsx");
  const stamp = date => renderToStaticMarkup(createElement(TopicNoteTime,{date}));
  const before = stamp("2026-12-13T08:30:16Z"), after = stamp("2026-12-13T08:30:17Z");
  assert.ok(before.includes(":16</time>") && after.includes(":17</time>"));
  assert.ok(stamp("invalid").includes("时间未知"));
  const { ExecutionLine, deskState } = await vite.ssrLoadModule("/src/components/ade/ExecutionLine.tsx");
  assert.equal(deskState(undefined,1),"总台空闲 · 1 个关联会话运行中");
  const hint = {state:"running",thread_id:"thread",run_id:"run",activity:"command",activity_at:"2026-12-13T04:15:23Z",
    summary:"TOOL_PRIVATE",error_message:"PRIVATE_ERROR",prompt:"PRIVATE_PROMPT",updated_at:"2099-01-01"};
  const line = (props) => renderToStaticMarkup(createElement(ExecutionLine,{hint:{...hint,...props},body:true,open:()=>{}}));
  for (const [state,label] of [["queued","排队中"],["running","运行中"],["awaiting_approval","等待你审批"],["outcome_unknown","等待节点对账"],["failed_fatal","可能不完整"],["canceled","已取消"]]) {
    const output=line({state});
    assert.ok(output.includes(label)&&output.includes("15:23")&&output.includes("命令执行记录"));
    assert.doesNotMatch(output,/PRIVATE|2099/);
  }
  assert.match(line({successor:true}),/前步已结束 · 后继步骤/);
  assert.match(line({state:"succeeded",matter_state:"verifying"}),/事项待验收/);
  assert.match(line({activity_at:undefined}),/尚无可核实/);
  // Check SSR content and wrap rules; this does not measure browser layout.
  const css=readFileSync(new URL("../src/styles/workspace.css",import.meta.url),"utf8");
  const rules=css.match(/\.execution-line\s*\{([^}]+)\}/)?.[1] ?? "";
  for (const rule of ["flex-wrap: wrap", "min-width: 0", "overflow-wrap: anywhere"]) assert.ok(rules.includes(rule));
  for (const width of [320,390]) {
    const narrow=renderToStaticMarkup(createElement("div",{style:{width}},createElement(ExecutionLine,{
      hint:{...hint,state:"failed_fatal"},title:"很长的任务名称".repeat(30),body:true,open:()=>{},
    })));
    for (const bit of [width+"px","可能不完整","查看执行","最近进展"]) assert.ok(narrow.includes(bit));
  }
  const { runUsage, sessionUsage } = await vite.ssrLoadModule("/src/lib/cacheUsage.ts");
  const sample = sessionUsage([
    {usage_basis:"prompt", tokens_in:100, cache_read_tokens:90, cache_write_tokens:5},
    {usage_basis:"prompt", tokens_in:900, cache_read_tokens:0},
    {usage_basis:"prompt", tokens_in:4000},
  ]);
  for (const part of ["9.0%", "未命中 910", "写入 5", "2/3、1/3"]) assert.ok(sample.includes(part), sample);
  assert.match(runUsage({usage_basis:"prompt", tokens_in:100, resume_requested:true}), /已请求原生续接.*读取未知/);
  assert.match(runUsage({usage_basis:"prompt", tokens_in:100, cache_read_tokens:0, resume_requested:false}), /冷启动.*0\.0%/);
  assert.match(runUsage({cold_retry:true, tokens_in:40, reported_input:40}), /失效后冷重试.*口径未明/);
  assert.match(runUsage({resume_requested:true,usage_basis:"codex-0.174.0-delta", tokens_in:230,cache_read_tokens:100,reported_input:1330}), /已请求原生续接.*累计差分.*未命中 130.*1330/);
  assert.match(sessionUsage([{tokens_in:1000,cache_read_tokens:900}]), /读取未知.*口径未明/);
  const { Attention, historicalMilestones, Milestone } = await vite.ssrLoadModule("/src/components/workspace/Attention.tsx");
  const { streamStatus, nextWakeupText, outcomeText } = await vite.ssrLoadModule("/src/lib/decisions.ts");
  const receipt = (id, stamp, text) => ({
    id, origin: "system", source_message_id: "milestone:m:t:verifying:" + stamp,
    assistant_text: text, created_at: "2026-01-01T00:00:00Z",
  });
  const first = receipt("first", "1767225600000000000", "首轮已交付");
  const second = receipt("second", "1767225600000000001", "第二轮已精简");
  const other = { ...first, id: "other", source_message_id: "milestone:m2:t2:verifying:123" };
  const turns = [first, other, second];
  for (const batch of [turns, [...turns].reverse()]) {
    const old = historicalMilestones(batch);
    assert.deepEqual([...old], ["first"]);
    const render = (turn) => renderToStaticMarkup(createElement(Milestone, {
      turn, historical: old.has(turn.id), open() {},
      matters: [{ id: "m", thread_id: "t", title: "发行预演", state: "verifying", latest_summary: second.assistant_text }],
    }));
    assert.match(render(first), /首轮已交付/);
    assert.doesNotMatch(render(first), /第二轮已精简|核对交付/);
    assert.match(render(second), /第二轮已精简/);
    assert.match(render(second), /核对交付/);
  }
  const { decisionGroups } = await vite.ssrLoadModule("/src/lib/decisionNotices.ts");
  const budget = { id: "g", thread_id: "t", state: "open", kind: "budget_cap", title: "Budget guardrail breached: test" };
  const loop = { ...budget, id: "loop", kind: "human_question", title: "Watchdog (repeated_tool_loop): test" };
  const gates = [budget, loop, budget, { ...budget, id: "past", expires_at: "2001-01-01T00:00:00Z" }, { ...budget, id: "old", state: "resolved" }];
  const archived = [{ id: "t", state: "archived", group: "archived", title: "画像检查" }];
  const group = decisionGroups(gates, "main", archived, []).get("t");
  assert.equal(group.count, 2);
  assert.equal(group.dest.description, "预算确认 · 重复操作");
  assert.equal(group.dest.label, "2 项待决定");
  const desk = renderToStaticMarkup(createElement(Attention, { streams: archived, main: "main", gates, matters: [], open() {} }));
  assert.match(desk, /已归档的 1 段会话 · 2 项待决定/);
  assert.match(desk, /当前活跃会话没有待处理项/);
  const stream = { state: "open", group: "active", matter_state: "verifying" };
  assert.equal(streamStatus({...stream,active_run_state:"running",open_gate_count:1}),"运行中 · 另有待决定");
  assert.equal(streamStatus({...stream,active_run_state:"outcome_unknown",open_gate_count:1}),"待核对");
  assert.equal(streamStatus(stream), "待验收");
  assert.equal(streamStatus({ ...stream, active_run_state: "running" }), "运行中");
  assert.equal(streamStatus({ ...stream, matter_state: "waiting_external" }), "等待外部");
  assert.equal(streamStatus({ ...stream, active_run_state: "outcome_unknown" }), "待核对");
  assert.equal(streamStatus({ ...stream, open_gate_count: 1 }), "待决定");
  const blocked = { ...stream, group: "needs_you", queued_count: 1 };
  assert.equal(streamStatus(blocked), "未派发");
  assert.equal(streamStatus({ ...blocked, active_run_state: "running" }), "运行中");
  assert.equal(streamStatus({ ...blocked, open_gate_count: 1 }), "待决定");
  const timer = { ...stream, matter_state: "waiting_external", timer_count: 1, next_wakeup_at: "2099-01-01T11:23:31Z", next_wakeup_reason: "核对测试覆盖" };
  assert.match(nextWakeupText(timer), /下次唤醒.*核对测试覆盖/);
  assert.equal(nextWakeupText({ ...timer, active_run_state: "running" }), "");
  assert.match(nextWakeupText({ ...timer, next_wakeup_at: "2000-01-01T00:00:00Z" }), /等待派发确认/);
  assert.equal(outcomeText({ latest_summary: "### 复查结果\n\n**1. 备份范围**\n仅包含核心数据" }), "仅包含核心数据");
  console.log("PASS  Front desk receipts and live run states");
} finally {
  await vite.close();
}
