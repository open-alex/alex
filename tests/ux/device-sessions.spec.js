import { mkdir, readFile, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import { capture, expect, test } from "./fixture.js";

// 走域名入口，由真的设备程序去读一个临时用户目录里的记录。
test.use({ entry: "domain" });

const at = "2026-12-20T12:00:00Z";
const put = async (path, rows) => {
  await mkdir(dirname(path), { recursive: true });
  await writeFile(path, rows.map((row) => JSON.stringify(row)).join("\n") + "\n");
};
const codex = (home, id, text) => put(join(home, ".codex", "sessions", "2026", "12", "20", `rollout-${id}.jsonl`), [
  { type: "session_meta", timestamp: at, payload: { id, cwd: "/work", originator: "codex-tui", source: "cli" } },
  { type: "response_item", timestamp: at, payload: { type: "message", role: "user", id: "m" + id, content: [{ type: "input_text", text }] } },
  { type: "response_item", timestamp: at, payload: { type: "message", role: "assistant", id: "r" + id, content: [{ type: "output_text", text: "只在原设备上的回答" }] } },
]);
const cursor = (home, id, text) => put(join(home, ".cursor", "projects", "work", "agent-transcripts", id, id + ".jsonl"),
  [{ role: "user", message: { content: [{ type: "text", text: `<user_query>\n${text}\n</user_query>` }] } }]);

for (const width of [390, 1440]) {
  test(width + "px 在设备页扫描并登记其他工具里的会话，刷新和重启后还在，再扫不重复", async ({ page, request, site, hubHome }) => {
    for (let i = 0; i < 23; i++) await codex(hubHome, "codex-" + String(i).padStart(2, "0"), "排查慢查询 " + i);
    await cursor(hubHome, "cursor-1", "把结算页的按钮对齐");
    const [node] = (await (await request.get("/api/v1/nodes")).json()).nodes;
    await page.setViewportSize({ width, height: 900 });
    await page.goto("/nodes/" + node.ID);
    const card = page.getByRole("region", { name: "其他工具里的会话" });
    const rows = card.locator("[data-device-session]");
    await expect(card).toContainText("还没有扫描过");
    await card.getByRole("button", { name: "扫描并登记" }).click();
    await expect(rows).toHaveCount(20);
    await card.getByRole("button", { name: "还有 4 条，再看一些" }).click();
    await expect(rows).toHaveCount(24);

    await card.getByRole("radio", { name: "Cursor 1" }).click();
    await expect(rows).toHaveCount(1);
    await expect(rows).toContainText("把结算页的按钮对齐");
    await card.scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    await capture(page, "device-sessions-" + width);

    await codex(hubHome, "codex-new", "刚聊的一段");
    await card.getByRole("button", { name: "重新扫描" }).click();
    await expect(card.getByRole("radio", { name: "全部 25" })).toBeVisible();
    await site.restart();
    await page.reload();
    await expect(card.getByRole("radio", { name: "全部 25" })).toBeVisible();
    await expect(card).toContainText("刚聊的一段");
    // 正文没有离开设备。
    expect((await readFile(join(hubHome, "alex.db"))).includes("只在原设备上的回答")).toBe(false);
  });
}
