// A page that has moved to components/kit stays there: it puts together parts of the kit and of components/ui, and writes
// no tags, no controls of its own and no second set of them. docs/design/ui-kit.md says why.
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import assert from "node:assert/strict";

const src = new URL("../src/", import.meta.url).pathname, AGENTS = ["agent-inbox", "agent-tree", "approval-card", "model-picker"];
const TAG = /<(div|span|p|h[1-6]|ul|ol|li|dl|dt|dd|section|article|aside|header|footer|nav|main|a|button|input|select|option|textarea|label|form|table|t[rhd]|details|summary|dialog|b|i|em|strong|small|code|pre|hr|br|img|svg)\b/;
const files = (dir) => readdirSync(join(src, dir), { withFileTypes: true }).flatMap((f) => f.isDirectory() ? files(join(dir, f.name)) : f.name.endsWith(".tsx") ? [join(dir, f.name)] : []);

/** What a page may not do once it stands on the kit. */
export function faults(text) {
  if (!/from "@\/components\/kit\/page"/.test(text)) return [];
  const code = text.replace(/\/\*[\s\S]*?\*\/|^\s*\/\/.*$/gm, ""), out = [];
  const tag = TAG.exec(code);
  if (tag) out.push(`写了 <${tag[1]}>，换成 components/kit 里的部件`);
  for (const [, name] of code.matchAll(/components\/affect\/([\w-]+)/g)) if (!AGENTS.includes(name)) out.push(`用了 affectUI 的通用控件 ${name}，换成 components/kit 里的`);
  if (/\bvar\(--(?!skin-)/.test(code)) out.push("直接取了颜色变量，换成 tone 或 text-muted-foreground 这样的类");
  return out;
}

test("用上 kit 的页面不写标签，不混用两套控件", () => {
  const off = [...files("pages"), ...files("components")].filter((f) => !/components\/(kit|ui|affect)\//.test(f))
    .flatMap((f) => faults(readFileSync(join(src, f), "utf8")).map((what) => `${f}：${what}`));
  assert.deepEqual(off, []);
});
test("真写了会被认出来", () => {
  const head = 'import { Page } from "@/components/kit/page";\n';
  assert.equal(faults(head + "export const A = () => <div />;").length, 1);
  assert.equal(faults(head + 'import { Button } from "@/components/affect/button-clean";').length, 1);
  assert.deepEqual(faults(head + 'import { AgentTree } from "@/components/affect/agent-tree";'), []);
  assert.deepEqual(faults("export const A = () => <div />;"), []);
});
