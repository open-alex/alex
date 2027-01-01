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
echo '{"type":"user","message":{"role":"user","content":[{"type":"text","text":"已核对 notes.md，值班手册还差交接步骤。"}]},"parent_tool_use_id":null,"isSynthetic":true}'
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
      await page.locator("main .composer-editor [role=textbox]:visible").fill(text);
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
    };
    const line = page.locator("[data-summed-up]");
    const answer = (text) => page.locator("[data-turn-answer]").filter({ hasText: text });
    const asked = page.locator("[data-user-message]").filter({ hasText: "把值班手册写完" });
    const saved = page.locator('[id^="reply-"] [data-turn-answer]').filter({ hasText: "都读完了" });
    const inOrder = async () => {
      // The live draft and the saved reply can have identical text. Read all
      // three positions in one frame once the draft has given way to the reply.
      await expect(saved).toBeVisible();
      await expect(page.locator("[data-live-activity]")).toHaveCount(0);
      await expect(answer("都读完了")).toBeVisible();
      await expect(line).toHaveCount(1);
      await expect.poll(() => asked.or(line).or(saved).evaluateAll(nodes => {
        const [question, notice, reply] = ["[data-user-message]", "[data-summed-up]", "[data-turn-answer]"].map(selector => {
          const matches = nodes.filter(node => node.matches(selector));
          if (matches.length !== 1 || !matches[0].checkVisibility({ visibilityProperty: true })) return NaN;
          const box = matches[0].getBoundingClientRect();
          return box.width && box.height ? box.top : NaN;
        });
        return question < notice && notice < reply;
      }), { message: "提问、压缩提示和已保存的回复各出现一次，按顺序从上到下显示" }).toBe(true);
    };
    await say("把值班手册写完");

    // It says so while the turn goes on.
    const expand = line.getByRole("button", { name: "前面的内容已压缩" });
    await expect(expand).toHaveAttribute("aria-expanded", "false");
    await expect(line.locator("time")).toHaveText(/\d{2}:\d{2}/);
    await expect(line).toBeInViewport({ ratio: 1 });
    await expect(answer("都读完了")).toHaveCount(0);
    await capture(page, "at-work");
    await inOrder();

    const thread = new URL(page.url()).pathname.split("/").pop();
    const id = await line.getAttribute("data-summed-up");
    const at = await line.locator("time").getAttribute("datetime");
    const title = "值班手册与交接安排";
    expect((await request.patch("/api/v1/threads/" + thread, { data: { title } })).ok()).toBeTruthy();
    await page.reload();
    await expect(line).toHaveCount(1);
    await site.restart();
    await page.reload();
    await inOrder();
    const details = async (name) => {
      await expect(line).toHaveCount(1);
      await expect(line).toContainText(title);
      await expect(line.locator("time")).toHaveAttribute("datetime", at);
      await expect(line).not.toContainText("notes.md");
      await expand.click();
      await expect(line).toContainText("压缩前 124,423 token");
      await expect(line).toContainText("压缩后 1,916 token");
      await expect(line).toContainText("已核对 notes.md，值班手册还差交接步骤。");
      await expect(line).not.toContainText("%");
      await expect(line).toBeInViewport({ ratio: 1 });
      expect(await line.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
      await capture(page, name);
      await expand.click();
      await expect(line).not.toContainText("notes.md");
    };
    await details("later");
    await page.goto("/");
    await expect(page.locator('[data-timeline] [data-kind="compacted"]')).toHaveCount(1);
    await details("home");
    await line.getByRole("link", { name: title }).click();
    await expect(page).toHaveURL(new RegExp("/c/" + thread + "\\?reply=" + id));
    await expect(line).toBeInViewport();

    // 总台开着时，别的对话压缩了不在首页说；那条对话里照样有，也照样能展开。
    const desk = async (on) => expect((await request.put("/api/v1/desk", { data: { on } })).ok()).toBeTruthy();
    await desk(true);
    const listed = page.waitForResponse(r => new URL(r.url()).pathname === "/api/v1/timeline" && r.ok());
    await page.goto("/");
    expect((await (await listed).json()).rows.filter(row => row.kind === "compacted")).toEqual([]);
    await expect(page.locator("main .composer-editor [role=textbox]:visible")).toBeVisible();
    await expect(line).toHaveCount(0);
    await capture(page, "desk");
    await page.goto("/c/" + thread);
    await details("desk-on");
    await desk(false);

    await say("标题改短一点");
    await expect(answer("标题改好了")).toBeVisible();
    await expect(line).toHaveCount(1);
  });
}
