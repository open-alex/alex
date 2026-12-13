import assert from "node:assert/strict";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

// Load the same TSX and SVGs as the app, without a listener or a live Hub.
const vite = await createServer({ server: { middlewareMode: true, hmr: false, watch: null }, optimizeDeps: { noDiscovery: true } });
try {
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
