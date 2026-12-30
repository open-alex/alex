import { execFileSync } from "node:child_process";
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
const codex = (home, id, text, cwd = "/work") => put(join(home, ".codex", "sessions", "2026", "12", "20", `rollout-${id}.jsonl`), [
  { type: "session_meta", timestamp: at, payload: { id, cwd, originator: "codex-tui", source: "cli" } },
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

for (const width of [390, 1440]) {
  test(width + "px 按仓库给出归类建议，改掉一条再确认，项目页列出来，重扫后还在", async ({ page, request, hubHome }) => {
    const [node] = (await (await request.get("/api/v1/nodes")).json()).nodes;
    const shop = join(hubHome, "shop");
    execFileSync("git", ["init", "-q", shop]);
    execFileSync("git", ["-C", shop, "remote", "add", "origin", "https://example.org/me/shop.git"]);
    const headers = { "X-Alex-Web": "1" };
    await request.post("/api/v1/projects/map", { headers, data: { Action: "scan", Nodes: [node.ID] } });
    for (const project of [{ name: "小店", folders: [{ node_id: node.ID, path: shop }] }, { name: "值班", folders: [] }])
      expect((await request.post("/api/v1/projects", { headers, data: { description: "", mission_ids: [], ...project } })).ok()).toBe(true);
    await codex(hubHome, "in-shop", "修结算页", shop);
    await codex(hubHome, "alarm", "看一下报警", shop);
    await codex(hubHome, "elsewhere", "随便聊聊");

    await page.setViewportSize({ width, height: 900 });
    await page.goto("/nodes/" + node.ID);
    const card = page.getByRole("region", { name: "其他工具里的会话" });
    await card.getByRole("button", { name: "扫描并登记" }).click();
    await expect(card).toContainText("有 2 条归类建议");
    await expect(card.locator('[data-device-session="in-shop"]')).toContainText("me/shop");
    await expect(card.locator('[data-device-session="elsewhere"]')).toContainText("没归项目");
    await card.getByRole("button", { name: "核对建议" }).click();
    await expect(card.locator("[data-device-session]")).toHaveCount(2);
    await card.scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    await capture(page, "review-" + width);
    await card.getByRole("button", { name: "「看一下报警」归到哪个项目" }).or(card.getByRole("combobox", { name: "「看一下报警」归到哪个项目" })).click();
    await page.getByRole("option", { name: "值班" }).click();
    await expect(card.locator("[data-device-session]")).toHaveCount(1);
    await card.getByRole("button", { name: "确认这 1 条" }).click();
    await expect(card).not.toContainText("归类建议");
    await expect(card.locator("[data-device-session]").first()).toBeVisible();
    await card.getByRole("button", { name: "重新扫描" }).click();
    await expect(card).not.toContainText("归类建议");

    for (const [name, title] of [["小店", "修结算页"], ["值班", "看一下报警"]]) {
      const { id } = (await (await request.get("/api/v1/projects", { headers })).json()).find((p) => p.name === name);
      await page.goto("/projects/" + id);
      const listed = page.getByRole("region", { name: "其他工具里的会话" });
      await expect(listed.locator("[data-project-session]")).toHaveCount(1);
      await expect(listed).toContainText(title);
    }
    await capture(page, "project-" + width);
  });
}
