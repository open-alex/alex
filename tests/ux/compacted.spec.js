import { test, expect, capture } from "./fixture.js";

// Says what Claude Code says when it sums up in the middle of a turn, as recorded in
// tests/fixtures/replay/claude/compacted.ndjson. Later turns are short.
const claude = `#!/bin/sh
[ "$1" = --version ] && echo "2.1.354 (Claude Code)" && exit 0
echo '{"type":"system","subtype":"init","session_id":"s1"}'
[ -e "$HOME/once" ] && { echo '{"type":"result","subtype":"success","is_error":false,"result":"标题改好了"}'; exit 0; }
touch "$HOME/once"
echo '{"type":"assistant","message":{"id":"m1","content":[{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"notes.md"}}]},"parent_tool_use_id":null}'
echo '{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"notes"}]},"parent_tool_use_id":null}'
echo '{"type":"system","subtype":"status","status":"compacting","compact_output_chars":0}'
sleep 1
echo '{"type":"system","subtype":"status","status":null,"compact_result":"success"}'
echo '{"type":"system","subtype":"compact_boundary","compact_metadata":{"trigger":"auto","pre_tokens":124423,"post_tokens":1916,"duration_ms":12550}}'
echo '{"type":"user","message":{"role":"user","content":[{"type":"text","text":"This session is being continued from a previous conversation."}]},"parent_tool_use_id":null,"isSynthetic":true}'
sleep 4
echo '{"type":"assistant","message":{"id":"m2","content":[{"type":"text","text":"都读完了"}]},"parent_tool_use_id":null}'
echo '{"type":"result","subtype":"success","is_error":false,"result":"都读完了"}'
`;

test.use({ entry: "domain", claude });

for (const width of [1440, 390]) {
  test(`${width} 宽：前面的内容压缩了，对话里在那个位置有一行，刷新和重启后还是一行`, async ({ page, request, site }) => {
    await page.setViewportSize({ width, height: 844 });
    expect((await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } })).ok()).toBeTruthy();
    await page.goto("/c");
    const say = async (text) => {
      await page.locator("main textarea:visible").fill(text);
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
    };
    const line = page.locator("[data-summed-up]");
    const answer = (text) => page.locator("[data-turn-answer]").filter({ hasText: text });
    const inOrder = async (...parts) => {
      const at = await Promise.all(parts.map(async (p) => (await p.boundingBox()).y));
      expect([...at].sort((a, b) => a - b)).toEqual(at);
    };
    await say("把值班手册写完");
    const asked = page.locator("[data-user-message]").filter({ hasText: "把值班手册写完" });

    // It says so while the turn goes on.
    await expect(line).toHaveText("前面的内容已压缩");
    await expect(line).toBeInViewport({ ratio: 1 });
    await expect(answer("都读完了")).toHaveCount(0);
    await capture(page, "at-work");
    await expect(answer("都读完了")).toBeVisible();
    await expect(line).toHaveCount(1);
    await inOrder(asked, line, answer("都读完了"));

    await page.reload();
    await expect(line).toHaveCount(1);
    await site.restart();
    await page.reload();
    await expect(answer("都读完了")).toBeVisible();
    await expect(line).toHaveCount(1);
    await inOrder(asked, line, answer("都读完了"));
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    await capture(page, "later");

    await say("标题改短一点");
    await expect(answer("标题改好了")).toBeVisible();
    await expect(line).toHaveCount(1);
  });
}
