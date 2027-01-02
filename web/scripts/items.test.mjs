// What is one thing, and what state it is in. The page, and later the sidebar and the desk, all ask lib/items.ts.
import assert from "node:assert/strict";
import { registerHooks } from "node:module";
import { test } from "node:test";

// The words are made when the page is built. Here they only have to be something.
registerHooks({ resolve: (name, at, next) => name === "@lingui/core/macro" ? { url: "data:text/javascript,export const t=(s,...v)=>String.raw({raw:s},...v)", shortCircuit: true } : next(name, at) });
const { asks, bare, find, gather, needsHim, oldState, shipOf, STATES, talkOf, VIEWS, viewOf } = await import("../src/lib/items.ts");

const at = (n) => `2026-12-${String(n).padStart(2, "0")}T08:00:00Z`;
const progress = (more = {}) => ({ doing: [], owner: [], waiting: [], done: [], summary: "", can_answer: true, ...more });
const mission = (ID, Status = "active", UpdatedAt = at(1)) => ({ ID, Title: ID + " title", Status, UpdatedAt });
const result = (id, more = {}) => ({ id, title: id + " title", thread_id: "thr_" + id, threads: [{ id: "thr_" + id, title: "" }], products: [], state: "done", at: at(2), changed_at: at(2), ...more });
const op = (more) => ({ title: "x", detail: "", phase: "running", since: at(3), ...more });
const matter = (id, state, more = {}) => ({ id, title: id + " title", state, since: at(4), ...more });
const states = (items) => Object.fromEntries(items.map((it) => [it.id, it.state]));

test("three records of one thing are one row, by the numbers they name", () => {
  const items = gather({
    progress: progress({ desk: [matter("res_1", "replied", { result_id: "res_1", mission_id: "mis_1" })], doing: [op({ mission_id: "mis_1", matter: "res_1" })] }),
    results: [result("res_1", { mission_id: "mis_1" })], missions: [mission("mis_1")],
  });
  assert.equal(items.length, 1);
  const [it] = items;
  assert.equal(it.id, "mis_1");
  for (const id of ["mis_1", "res_1"]) assert.equal(find(items, id), it, "an old link to " + id);
  assert.equal(it.ops.length, 1);
  assert.equal(it.at, at(4), "the latest of them says when");
});
test("the same conversation or the same title does not make one of two", () => {
  const items = gather({
    progress: progress({ desk: [matter("rem_1", "failed", { title: "A", thread_id: "thr_1", remainder: "missing" }), matter("rem_2", "replied", { title: "A", thread_id: "thr_1", remainder: "review" })] }),
    results: [result("res_1", { title: "A", thread_id: "thr_1" })],
  });
  assert.deepEqual(states(items), { rem_1: "stuck", rem_2: "review", res_1: "done" });
});
test("a goal with two results is one row, and both of their links find it", () => {
  const items = gather({ results: [result("res_1", { mission_id: "mis_1" }), result("res_2", { mission_id: "mis_1" })] });
  assert.equal(items.length, 1);
  assert.equal(items[0].results.length, 2);
  assert.equal(find(items, "res_2").id, "mis_1");
});
test("made for a goal, it stands with the goal while that waits and after it has ended", () => {
  const waits = op({ mission_id: "mis_1", thread_id: "thr_1", phase: "waiting", detail: "waits for its release" });
  const made = (more) => result("res_1", { thread_id: "thr_1", mission_id: "mis_1", ...more });
  const one = gather({ progress: progress({ waiting: [waits] }), results: [made({ state: "doing", detail: waits.detail })], missions: [mission("mis_1")] });
  assert.deepEqual(states(one), { mis_1: "wait" });
  assert.equal(find(one, "res_1"), one[0]);
  assert.deepEqual(states(gather({ results: [made()], missions: [mission("mis_1", "completed")] })), { mis_1: "done" });
  // The desk knows the result alone, or both of them.
  const desk = (...of) => gather({ progress: progress({ desk: of }), results: [made()], missions: [mission("mis_1", "completed")] });
  assert.deepEqual(states(desk(matter("thr_1", "delivered", { result_id: "res_1" }))), { mis_1: "done" });
  assert.deepEqual(states(desk(matter("thr_1", "delivered", { result_id: "res_1" }), matter("mis_1", "doing", { mission_id: "mis_1" }))), { mis_1: "doing", res_1: "review" });
  // What does not name the goal is not taken for it, whatever its conversation is at.
  assert.equal(gather({ progress: progress({ waiting: [waits] }), results: [made({ mission_id: undefined, state: "doing", detail: waits.detail })] }).length, 2);
});
test("what broke off and was put aside is off, and nobody has to do anything about it", () => {
  const shelved = [op({ thread_id: "thr_1", title: "the handbook", phase: "failed", detail: "ran out of quota" })];
  for (const more of [{}, { desk: [] }, { done: [op({ thread_id: "thr_1", phase: "replied" })] }]) {
    const items = gather({ progress: progress({ shelved, ...more }) });
    assert.deepEqual(states(items), { thr_1: "off" });
    assert.equal(items[0].broke.detail, "ran out of quota");
    assert.ok(!VIEWS.mine.includes(items[0].state));
  }
});
test("the desk says what state its matters are in", () => {
  const desk = ["owner", "failed", "undelivered", "delivered", "replied", "unverified", "doing", "waiting", "idle", "answer_only"].map((state) => matter(state, state));
  const items = gather({ progress: progress({ desk }) });
  assert.deepEqual(states(items), { owner: "you", failed: "stuck", undelivered: "stuck", delivered: "review", replied: "review", unverified: "review", doing: "doing", waiting: "wait", idle: "todo", answer_only: "done" });
  assert.ok(find(items, "answer_only").quiet);
});
test("made, and waiting for its turn to go live, is under way", () => {
  const items = gather({ progress: progress({ desk: [matter("res_1", "undelivered", { result_id: "res_1" })] }), results: [result("res_1", { products: [{ state: "queued" }] })] });
  assert.deepEqual(states(items), { res_1: "doing" });
});
test("with a desk, what it does not list has been dealt with", () => {
  const items = gather({ progress: progress({ desk: [], done: [op({ thread_id: "thr_1", phase: "replied" })], replied: [op({ thread_id: "thr_2" })] }) });
  assert.deepEqual(items, []);
});
test("without a desk the lane of the progress says it", () => {
  const items = gather({ progress: progress({
    owner: [op({ thread_id: "thr_1", approval_id: "apr_1", phase: "approval" }), op({ mission_id: "mis_1", phase: "failed" }), op({ mission_id: "mis_2", phase: "confirm" })],
    interrupted: [op({ thread_id: "thr_2", phase: "outcome_unknown" })], doing: [op({ thread_id: "thr_3" })], waiting: [op({ mission_id: "mis_3" })],
    replied: [op({ mission_id: "mis_4" })], idle: [op({ mission_id: "mis_5" })], done: [op({ thread_id: "thr_4", phase: "replied" })],
  }) });
  assert.deepEqual(states(items), { thr_1: "you", mis_1: "stuck", mis_2: "you", thr_2: "stuck", thr_3: "doing", mis_3: "wait", mis_4: "review", mis_5: "todo", thr_4: "done" });
  assert.ok(find(items, "thr_4").unsaid, "nobody has said that it is done");
});
test("two approvals of one conversation are two things to decide", () => {
  const items = gather({ progress: progress({ owner: ["apr_1", "apr_2"].map((approval_id) => op({ thread_id: "thr_1", approval_id, phase: "approval" })) }) });
  assert.equal(items.length, 1);
  assert.equal(asks(items[0]), 2);
});
test("a result whose conversation waits for him carries what it asks", () => {
  const items = gather({ progress: progress({ owner: [op({ thread_id: "thr_res_1", approval_id: "apr_1", phase: "approval" })] }), results: [result("res_1", { state: "owner" })] });
  assert.deepEqual(states(items), { res_1: "you" });
  assert.equal(items[0].ops[0].item.approval_id, "apr_1");
});
test("what was made stands for the reply it came with", () => {
  const items = gather({ progress: progress({ done: [op({ thread_id: "thr_res_1", phase: "replied" })] }), results: [result("res_1")] });
  assert.deepEqual(states(items), { res_1: "done" });
});
test("his word ends it: done, dropped, archived", () => {
  const items = gather({
    results: [result("res_1", { closed: "done" }), result("res_2", { closed: "dropped" }), result("res_3")],
    missions: [mission("mis_1", "completed"), mission("mis_2", "archived"), mission("mis_3", "paused"), mission("mis_4")],
  });
  assert.deepEqual(states(items), { res_1: "done", res_2: "off", res_3: "done", mis_1: "done", mis_2: "off", mis_3: "wait", mis_4: "todo" });
  assert.deepEqual(items.filter((it) => it.unsaid).map((it) => it.id), ["res_3"]);
});
test("every state has one view of its own, and old words still lead somewhere", () => {
  const named = ["mine", "going", "done"].flatMap((view) => VIEWS[view]);
  assert.deepEqual(named, STATES.filter((state) => state !== "off"));
  assert.deepEqual(["owner", "failed", "outcome_unknown", "replied", "doing", "waiting", "idle", "done", "archived"].map((word) => viewOf(oldState(word))), ["mine", "mine", "mine", "mine", "going", "going", "going", "done", "all"]);
  assert.equal(oldState("nonsense"), undefined);
});
test("how far it is on its way out, whatever state it is in", () => {
  const product = (state) => ({ kind: "code", title: "", state });
  const of = (more) => shipOf(gather(more)[0]);
  const desk = (state, more) => of({ progress: progress({ desk: [matter("res_1", state, { result_id: "res_1", ...more })] }), results: [result("res_1")] });
  assert.deepEqual(["undelivered", "unverified", "delivered", "replied"].map((state) => desk(state)), ["undelivered", "unverified", "delivered", undefined]);
  assert.equal(desk("delivered", { released: true, live_at: at(5) }), "live");
  const made = (...states) => of({ results: [result("res_1", { products: states.map(product) })] });
  assert.equal(made("live"), "live");
  assert.equal(made("live", "queued"), "queued", "the newest change is not out yet");
  assert.equal(made("replaced", "dropped"), undefined);
  assert.equal(of({ progress: progress({ done: [op({ thread_id: "thr_1", live: "live" })] }) }), "live");
});
test("a name that came out of a reply keeps its words and loses its marks", () => {
  for (const [was, is] of [
    ["! 走势看板已上线，**已核对**", "走势看板已上线，已核对"], ["2. 两台设备**先不用重新登录**", "两台设备先不用重新登录"], ["- [ ] 看 `go.mod`", "看 go.mod"],
    ["见 [方案](https://example.com/a)", "见 方案"], ["3.0.3083 已上线", "3.0.3083 已上线"], ["#193 的回执", "#193 的回执"], ["__init__ 里的 a * b", "__init__ 里的 a * b"], ["!", "!"],
  ]) assert.equal(bare(was), is);
  assert.equal(bare(undefined), "");
  const [it] = gather({ progress: progress({ desk: [matter("m1", "owner", { title: "! 看板 **好了**" })] }) });
  assert.equal(it.title, "看板 好了");
});

test("only what he has to do is said to need him: not what stopped, and not what is there to read", () => {
  const desk = (id, state, more) => ({ id, state, title: id, thread_id: "thr_" + id, since: "2027-01-02T01:00:00Z", ...more });
  const list = gather({ progress: { owner: [], interrupted: [], doing: [], waiting: [], replied: [], idle: [], done: [], desk: [desk("ask", "owner", { reply: "msg_1" }), desk("left", "failed", { remainder: "pending" }), desk("read", "replied")] } });
  assert.deepEqual(list.filter(needsHim).map((it) => it.title), ["ask"]);
  assert.equal(talkOf(list.find((it) => it.title === "ask")), "/c/thr_ask?reply=msg_1");
  assert.equal(talkOf(list.find((it) => it.title === "ask"), "thr_ask"), "/?reply=msg_1");
});
