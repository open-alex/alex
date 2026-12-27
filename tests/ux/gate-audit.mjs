// Exercise the real reporter without starting a browser. The negative fixtures
// deliberately fail, so capture their output and check the receipt and verdict.
import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import RequiredFlows from "./required.js";

const file = "probe.spec.js";
const record = (id, ...statuses) => ({
  id, title: "example", location: { file, line: 1 },
  parent: { project: () => ({ name: "本机" }) }, titlePath: () => ["", "本机", file, "example"],
  results: statuses.map((status) => ({ status, duration: 10, annotations: [] })),
});

test("selected UI gate requires exactly one pass and a complete runner", () => {
  const results = mkdtempSync(join(tmpdir(), "alex-gate-"));
  const ok = record("one", "passed");
  const log = console.error;
  try {
    console.error = () => {};
    for (const [tests, state, passes] of [
      [[ok], "passed", true],
      [[], "passed", false],
      [[ok, ok], "passed", false],
      [[record("one", "skipped")], "passed", false],
      [[record("one", "failed", "passed")], "passed", false],
      [[ok], "interrupted", false],
    ]) {
      const gate = new RequiredFlows({ results, strict: true, selected: [file] });
      gate.onBegin({}, { allTests: () => tests });
      const verdict = gate.onEnd({ status: state });
      const receipt = JSON.parse(readFileSync(join(results, "flows.json"), "utf8"));
      assert.equal(receipt.scope, "selected");
      assert.equal(!receipt.failed.length && !receipt.missing.length, passes);
      assert.equal((verdict?.status ?? state) === "passed", passes);
    }
  } finally {
    console.error = log;
    rmSync(results, { recursive: true, force: true });
  }
});
