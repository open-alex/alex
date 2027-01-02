import assert from "node:assert/strict";
import { test } from "node:test";
import { needsOf, sectionsOf } from "../src/components/home/sections.ts";

let clock = 0;
const row = (id, kind, thread, more = {}) => ({ id, kind, text: id, at: new Date(Date.UTC(2027, 0, 2, 1, clock++)).toISOString(), thread: { id: thread, title: thread }, ...more });
const said = (id, thread, more) => row(id, "said", thread, { turn: id, ...more });
const answer = (id, thread, turn, more) => row(id, "answer", thread, { turn, stands: "progress", ...more });
const shape = (rows) => sectionsOf(rows, needsOf(rows)).map((s) => [s.talk.map((r) => r.id), s.matters.map((m) => [m.head.id, m.earlier.map((r) => r.id), m.asks]), s.tail.map((r) => r.id)]);

test("一件事在一组里只占一格，他又说了一句就另起一组，前面的不变", () => {
  const rows = [
    said("问一", "总台"), answer("答一", "总台", "问一", { at_desk: true }),
    answer("甲一", "甲", "旧"), answer("乙一", "乙", "旧"), answer("甲二", "甲", "新"), row("日报", "news", "定时"),
  ];
  const first = [["问一", "答一"], [["乙一", [], false], ["甲二", ["甲一"], false], ["日报", [], false]], []];
  assert.deepEqual(shape(rows), [first]);
  rows.push(said("问二", "总台"), answer("甲三", "甲", "又"), answer("答二", "总台", "问二", { at_desk: true }));
  assert.deepEqual(shape(rows), [first, [["问二", "答二"], [["甲三", [], false]], []]]);
});

test("要他定的单独放，写在最新的一行上，旧组里不再写一遍", () => {
  const needs = [{ id: "rem", version: "v", title: "选日期" }];
  const rows = [said("问一", "总台"), answer("甲一", "甲", "旧", { needs }), said("问二", "总台"), answer("甲二", "甲", "新", { needs }), answer("乙一", "乙", "旧", { choice: { state: "open" } }), answer("乙二", "乙", "新")];
  assert.deepEqual(shape(rows), [[["问一"], [["甲一", [], false]], []], [["问二"], [["甲二", [], true], ["乙二", ["乙一"], true]], []]]);
});

test("直接说给别的对话：紧接着的回答算对话，动手做的和隔了别的话才到的算动静", () => {
  assert.deepEqual(shape([said("问", "甲"), answer("答", "甲", "问", { report: "done" })]), [[["问", "答"], [], []]]);
  assert.deepEqual(shape([said("做", "甲", { desk_work: true }), answer("好了", "甲", "做", { desk_work: true, report: "done" })]), [[["做"], [["好了", [], false]], []]]);
  assert.deepEqual(shape([said("问", "甲"), said("再问", "乙"), answer("答", "甲", "问")]), [[["问"], [], []], [["再问"], [["答", [], false]], []]]);
  assert.deepEqual(shape([said("问", "总台"), row("跟进", "news", "总台", { turn: "跟进", state: "running" })]), [[["问"], [], ["跟进"]]]);
});

test("总台回报的算在那件事里；核对过没有新进展的只写到那一格上，没有格子的只占一行", () => {
  const matter = { id: "手册对话", title: "写手册", thread_id: "手册对话" };
  const check = (id, event, more = {}) => ({ id, event, at: new Date(Date.UTC(2027, 0, 2, 1, clock++)).toISOString(), matter: { id: event, title: event }, thread: { id: "总台", title: "总台", desk: true }, ...more });
  const seen = (rows, checks) => sectionsOf(rows, needsOf(rows), checks).map((s) => [s.matters.map((m) => [m.name, m.rows.map((r) => r.id), m.checks.map((c) => c.id)]), s.checked.map((c) => [c.name, c.checks.map((one) => one.id)])]);
  const rows = [
    said("问", "总台"), answer("答", "总台", "问", { at_desk: true }),
    answer("手册好了", "总台", "叫醒一", { matter, events: ["件一", "原话"] }), answer("账单好了", "总台", "叫醒二", { matter: { id: "账单对话", title: "对账单" }, events: ["件二", "原话二"] }),
  ];
  const cells = (on) => [["写手册", ["手册好了"], on], ["对账单", ["账单好了"], []]];
  // 收件箱里的那一件、派出去的那条对话，都认得出是同一格。
  const one = check("核一", "原话"), two = check("核二", "别的", { about: ["手册对话"] }), other = check("核三", "看构建"), again = check("核四", "看构建");
  assert.deepEqual(seen(rows, [one]), [[cells(["核一"]), []]]);
  assert.deepEqual(seen([...rows, answer("手册自己说的", "手册对话", "他写的")], [two])[0][0][1], ["手册对话", ["手册好了", "手册自己说的"], ["核二"]]);
  assert.deepEqual(seen(rows, [one, other, again]), [[cells(["核一"]), [["看构建", ["核三", "核四"]]]]]);
  // 他又说了话，同一件再核对一次也还是一行。
  const later = [...rows, said("问二", "总台"), answer("答二", "总台", "问二", { at_desk: true })];
  assert.deepEqual(seen(later, [other, check("核五", "看构建")]), [[cells([]), []], [[], [["看构建", ["核三", "核五"]]]]]);
  assert.deepEqual(seen([said("问", "总台")], [check("核六", "看构建")]), [[[], [["看构建", ["核六"]]]]]);
});
