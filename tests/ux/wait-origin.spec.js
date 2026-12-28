import { checkCardWidth } from "./card-width.js";
import { writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";

// The actual user message and the executor's tool arguments are deliberately different.
const original = "等依赖升级那条做完，再核对更新说明。只给我草稿，先别发。";
const action = "核对更新说明并发到项目群";
const claude = `#!${process.execPath}
const args = process.argv;
if (!args.includes("-p")) { console.log("qa"); process.exit(0); }
const fs = require("node:fs");
const alex = JSON.parse(fs.readFileSync(args[args.indexOf("--mcp-config")+1],"utf8")).mcpServers.alex;
const request = {action:"wait", until:"conversation", thread_id:fs.readFileSync(__dirname+"/dependency","utf8"), then:${JSON.stringify(action)}};
console.log(JSON.stringify({type:"system",subtype:"init",session_id:"wait-test",permissionMode:"auto"}));
const input = [["initialize",{}],["tools/call",{name:"alex_owner_request",arguments:request}]].map(([method,params],i)=>JSON.stringify({jsonrpc:"2.0",id:i+1,method,params})+"\\n").join("");
require("node:child_process").execFileSync(alex.command,alex.args,{input,env:{...process.env,...alex.env}});
console.log(JSON.stringify({type:"result",result:"好的。",usage:{input_tokens:5,output_tokens:2}}));`;

for (const width of [390, 1440]) test.describe(width + "px", () => {
  test.use({ entry: "domain", claude, sealed: true, viewport: { width, height: 900 }, hasTouch: width < 768, isMobile: width < 768 });
  test("等待回执对照本人原话和实际动作，重启后仍能核对并取消", async ({ page, request, hubHome, site }) => {
    const headers = { "X-Alex-Web": "1" };
    const res = await request.post("/api/v1/chat/send", { headers, data: { prompt: "依赖升级 [FAKE:APPROVAL]", harness: "fake" } });
    expect(res.ok()).toBeTruthy();
    const first = (await res.json()).thread_id;
    expect((await request.patch("/api/v1/threads/" + first, { headers, data: { title: "依赖升级" } })).ok()).toBeTruthy();
    const progress = async () => (await request.get("/api/v1/progress", { headers })).json();
    await expect.poll(async () => (await progress()).owner.some((it) => it.thread_id === first && it.approval_id)).toBe(true);
    await writeFile(join(hubHome, "dependency"), first);
    expect((await request.put("/api/v1/tiers/workhorse", { headers, data: { candidates: [{ harness: "cc" }], is_default: true } })).ok()).toBeTruthy();
    await page.goto("/c");
    await page.locator("main textarea:visible").fill(original);
    await page.getByRole("button", { name: "发送消息", exact: true }).click();
    const receipt = page.locator("[data-owner-receipt]").filter({ hasText: action });
    await expect(receipt).toContainText("做完就开始这一件");
    await expect(receipt.locator("[data-wait-original]")).toContainText(original);
    await expect(receipt.locator("[data-wait-original]")).toBeVisible();
    const details = page.locator('[data-line="matter"] section').filter({ has: page.locator('[data-wait-context="waiting"]') });
    await expect(details).toContainText("在等《依赖升级》那条做完");
    await expect(details).toContainText(action);
    await checkCardWidth(details, "wait");
    await capture(page, "receipt");
    const originalText = details.locator("[data-wait-original]");
    await originalText.locator("summary").click();
    await expect(originalText.getByText(original, { exact: true })).toBeVisible();
    await checkCardWidth(details, "wait-open");
    await site.restart();
    await page.reload();
    await expect(receipt.locator("[data-wait-original]")).toContainText(original);
    await page.getByRole("link", { name: "查看进度", exact: true }).click();
    const row = page.locator("[data-progress-lane=waiting] article").filter({ hasText: action });
    await expect(row.locator("[data-wait-original]")).toBeVisible();
    await expect(row.locator("[data-wait-original]")).toContainText(original);
    await expect(row).toContainText("在等《依赖升级》那条做完");
    await expect(row).toContainText(action);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    await capture(page, "compare");
    const record = (await progress()).conditions.find((it) => it.after_thread_id === first);
    expect(record.origin.text).toBe(original);
    expect(record.origin.action).toBe(action);
    await row.getByRole("button", { name: "取消等待", exact: true }).click();
    await page.getByRole("button", { name: "确认取消等待" }).click();
    await expect.poll(async () => (await progress()).conditions.find((it) => it.id === record.id)?.state).toBe("cancelled");
    await expect(row).toHaveCount(0);
    await capture(page, "cancelled");
    await page.goto("/automations");
    const history = page.locator("[data-mission-waits]");
    await history.locator("summary").filter({ hasText: "已结束的等待" }).click();
    const previous = history.locator("[data-wait-context=cancelled]");
    await expect(previous.locator("[data-wait-original]")).toContainText(original);
    await expect(previous).toContainText(action);
    await capture(page, "history");
    await page.goto("/");
    await expect(receipt.locator("[data-wait-original]")).toContainText(original);
    await capture(page, "home");
  });
});
