import assert from "node:assert/strict";
import test from "node:test";
import postcss from "postcss";
import { responsive } from "./look-media.mjs";

test("each viewport keeps its cascade, including repeated and reordered rules", () => {
  const a = ".a{color:red}", b = ".b{color:blue}", c = "@media print{.c{color:black}}";
  const wide = [a, b, a, c], phone = [b, a, b, c];
  const blocks = postcss.parse(responsive(wide, phone)).nodes;
  const rules = (media) => blocks.filter((n) => n.params.split(", ").includes(media)).flatMap((n) => n.nodes.map(String));
  assert.deepEqual(rules("(min-width: 768px)"), wide);
  assert.deepEqual(rules("(max-width: 767.98px)"), phone);
  assert.equal(blocks.flatMap((n) => n.nodes).length, 5);
});
