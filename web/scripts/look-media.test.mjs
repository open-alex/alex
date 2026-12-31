import assert from "node:assert/strict";
import test from "node:test";
import { readdirSync, readFileSync } from "node:fs";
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

// `.look ::highlight(x)` with nothing before the pseudo asks for the style of a highlight
// on every element of the page, each time any style is worked out. Six such rules, for
// names nobody registers, took three quarters of that time.
test("no rule asks every element for the style of a highlight", () => {
  const dir = new URL("../src/styles/", import.meta.url);
  for (const file of readdirSync(dir, { recursive: true }).filter((name) => name.endsWith(".css"))) {
    postcss.parse(readFileSync(new URL(file, dir), "utf8")).walkRules((rule) => {
      assert.ok(!rule.selectors.some((s) => /(?:^|[\s>+~])::highlight\(/.test(s)), `${file}: ${rule.selector}`);
    });
  }
});
