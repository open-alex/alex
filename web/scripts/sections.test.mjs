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
