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
    {usage_known:true, usage_basis:"prompt", tokens_in:100, cache_read_tokens:90, cache_write_tokens:5},
    {usage_known:true, usage_basis:"prompt", tokens_in:900, cache_read_tokens:0},
    {usage_known:true, usage_basis:"prompt", tokens_in:4000},
  ]);
  for (const part of ["9.0%", "未命中 910", "写入 5", "2/3、1/3"]) assert.ok(sample.includes(part), sample);
  assert.match(runUsage({usage_known:true, usage_basis:"prompt", tokens_in:100, resume_requested:true}), /已请求原生续接.*读取未知/);
  assert.match(runUsage({usage_known:true, usage_basis:"prompt", tokens_in:100, cache_read_tokens:0, resume_requested:false}), /冷启动.*0\.0%/);
  assert.match(runUsage({cold_retry:true, tokens_in:40, reported_input:40}), /失效后冷重试.*口径未明/);
  assert.match(runUsage({usage_known:true, resume_requested:true, usage_basis:"codex-cumulative-delta", tokens_in:230, cache_read_tokens:100, reported_input:1330}), /已请求原生续接.*累计差分.*未命中 130.*1330/);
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
  {
  const { deskWork } = await vite.ssrLoadModule("/src/lib/decisionNotices.ts");
  const { matchesMatter, activeStates, closedMessage, closureImpact } = await vite.ssrLoadModule("/src/lib/workStatus.ts");
  const stopped = { id:"a",thread_id:"one",title:"体验评审",state:"active",latest_run_state:"canceled" };
  const verify = { id:"b",thread_id:"two",title:"范围讨论",state:"verifying",latest_run_state:"succeeded" };
  const system = { ...stopped,id:"sys",thread_id:"job",source_channel:"system:profile" };
  const sample = [stopped,verify,system];
  const feeds = [{ id:"two",matter_id:"b",state:"archived",group:"needs_you",matter_state:"verifying",title:verify.title }];
  const view = deskWork(feeds,sample,[],"main");
  assert.equal(view.buckets.执行中.length,0);
  assert.equal(view.buckets.未结束.length,2);
  const { matchesWorkFilter,systemMatter } = await vite.ssrLoadModule("/src/lib/workStatus.ts");
  const { getMatterStateMeta } = await vite.ssrLoadModule("/src/components/ade/StatusPills.tsx");
  assert.notEqual(getMatterStateMeta("active").label,"未结束");
  assert.notEqual(view.buckets.未结束[0].description, view.buckets.未结束[0].label);
  const inBoard = (rows,filter) => rows.filter(m => !systemMatter(m) && matchesWorkFilter(m,filter));
  assert.equal(inBoard(sample,"unfinished").length,2);
  assert.equal(inBoard(sample,"active").length,1);
  assert.equal(inBoard(sample,"verifying").length,1);
  const matrix = ["active","verifying","intake","waiting_human","waiting_external","done","canceled"].flatMap(
    state => ["running","queued","dispatching","awaiting_approval","cancelling","outcome_unknown","canceled","succeeded"]
      .map(latest_run_state => ({...stopped,state,latest_run_state,id:state+latest_run_state,thread_id:state+latest_run_state})));
  assert.equal(inBoard(matrix,"unfinished").length,40);
  assert.deepEqual(inBoard(matrix,"unfinished").map(m=>m.thread_id),deskWork([],matrix,[],"main").buckets.未结束.map(x=>x.thread));
  const {default: Board} = await vite.ssrLoadModule("/src/views/MattersBoardView.tsx");
  const boardMarkup = renderToStaticMarkup(createElement(Board,{drafts:{},matters:sample,gates:[],nodes:[]}));
  assert.match(boardMarkup,/<option value="unfinished">未结束<\/option>/);
  assert.match(boardMarkup,/<option value="active">推进阶段<\/option>/);

  assert.equal(view.needs,1);
  assert.equal(view.buckets.等我处理[0].thread,"two");
  assert.equal(view.buckets.等我处理[0].label,"待验收");
  assert.equal(deskWork(archived,[],gates,"main").needs,1);
  assert.equal(deskWork([],sample,[{...budget,thread_id:"job",matter_id:"sys"}],"main").needs,2);
  assert.equal(sample.slice(0,2).filter(m=>matchesMatter(m,"上次执行已取消")).length,1);
  for (const word of ["!activeRun","<span","className"]) assert.equal(sample.some(m=>matchesMatter(m,word)),false);
  for (const state of ["queued","dispatching","awaiting_approval","cancelling","outcome_unknown","running"]) {
    const matter = {...stopped,latest_run_state:"succeeded",active_run_states:[state]};
    const work = deskWork([], [matter,matter], [], "main");
    assert.equal(work.buckets.执行中.length, Number(state==="running"));
    assert.equal(work.buckets.未结束.length,1);
    assert.equal(work.needs,Number(["outcome_unknown","awaiting_approval"].includes(state)));
    assert.equal(matchesMatter(matter,"当前没有执行"),false);
  }
  const parallel = {...stopped,latest_run_state:"succeeded",active_run_states:["running","awaiting_approval","running"]};
  const busy = deskWork([], [parallel], [{...budget,matter_id:"a",thread_id:"one"}], "main");
  assert.equal(busy.buckets.执行中.length,1);
  assert.equal(busy.needs,1);
  assert.match(busy.buckets.执行中[0].label,/执行中 × 2/);
  assert.equal(activeStates(parallel).length,3);
  assert.match(closureImpact(parallel,1),/3 次执行.*1 项审批.*唤醒/);
  assert.match(closedMessage({...parallel,state:"done",active_run_states:["cancelling"]}),/等待停止回执/);
  assert.equal(deskWork([], [{...stopped,state:"waiting_external"}], [],"main").buckets.等待外部.length,1);
  assert.equal(deskWork([{id:"solo",active_run_state:"running",group:"working",title:"会话"}],[],[],"main").buckets.执行中.length,1);
  }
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
  const sessionsCss = readFileSync(new URL("../src/components/workspace/sessions.css", import.meta.url), "utf8");
  assert.match(sessionsCss, /\.ws-stage:has\(\.quick-rail\)\s*\{\s*flex-direction:\s*column;/);
  console.log("PASS  Front desk receipts and live run states");
} finally {
  await vite.close();
}
