import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { nameAmong, plainName } from "../src/lib/modelNames.ts";

// The same examples the Hub is held to, see internal/hub/model_names_test.go.
const on = JSON.parse(readFileSync(new URL("../../internal/hub/testdata/model_names.json", import.meta.url), "utf8"));

test("one model under several names, and two models that look alike", () => {
  for (const [a, b] of on.same) assert.equal(plainName(a), plainName(b));
  for (const [a, b] of on.other) assert.notEqual(plainName(a), plainName(b));
});

test("the name it has on a device", () => {
  for (const c of on.listed) assert.equal(c.ids[nameAmong(c.ids, c.usual, c.pick)] ?? "", c.name, JSON.stringify(c));
});
