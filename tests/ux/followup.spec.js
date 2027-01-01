import { existsSync, readFileSync } from "node:fs";
import { writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";
import { mode, waits } from "./home.js";

// What the owner says while a turn is under way: it stays on the page with how
// it stands, and is done once. The executor cannot hear anything mid-turn. It
// writes down each turn it is given and answers once the file "go" exists.
const claude = `#!${process.execPath}
if (process.argv.includes("--version")) process.exit(0);
const fs = require("node:fs");
const line = (v) => console.log(JSON.stringify(v));
const words = process.argv.at(-1).trim().split("\\n").at(-1);
const mode = process.argv[process.argv.indexOf("--permission-mode") + 1];
line({ type: "system", subtype: "init", session_id: "native", permissionMode: mode });
if (words === "整理值班手册") fs.writeFileSync(process.env.HOME + "/manual.md", "值班手册草稿");
fs.appendFileSync(process.env.HOME + "/turns", JSON.stringify({ words, mode, resumed: process.argv.includes("--resume"), prompt: process.argv.at(-1) }) + "\\n");
(function finish() {
  if (!fs.existsSync(__filename)) return;
  if (!fs.existsSync(process.env.HOME + "/go")) return setTimeout(finish, 30);
  const text = "办好了：" + words;
  line({ type: "assistant", message: { content: [{ type: "text", text }] } });
  line({ type: "result", is_error: false, result: text, usage: { input_tokens: 1, output_tokens: 1 } });
})();
`;
test.use({ initialPermission: "auto", claude, entry: "domain" });

const button = (page, name) => page.getByRole("button", { name, exact: true });
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
/** 已经在对话里的那句。还在交出去、没送到的不算。 */
const said = (page, text) => page.locator("[data-user-message]:not([data-sending] *, [data-unheard] *)").filter({ hasText: text });
const waiting = (page) => waits(page);
const notice = (page) => page.locator("[data-system-notice]");
const turns = (home) =>
  existsSync(join(home, "turns")) ? readFileSync(join(home, "turns"), "utf8").split("\n").slice(0, -1).map((l) => JSON.parse(l)) : [];
const finish = (home) => writeFile(join(home, "go"), "");
const say = async (page, text) => {
  await box(page).fill(text);
  await button(page, "发送消息").click();
};

// A turn that goes on until the test ends it, in a conversation of its own.
const busy = async (page, home) => {
  const tier = await page.request.put("/api/v1/tiers/workhorse", {
    headers: { "X-Alex-Web": "1", Origin: new URL(page.url()).origin },
    data: { candidates: [{ harness: "cc" }], is_default: true },
  });
  expect(tier.ok(), await tier.text()).toBeTruthy();
  await page.goto("/c");
  await say(page, "整理值班手册");
  await expect(page).toHaveURL(/\/c\/[^/]+$/);
  await expect.poll(() => turns(home).length).toBe(1);
};

for (const width of [390, 1440]) {
  test(width + "px 任务在跑时再说一句，写着等它做完就发，做完自动接着做，只做一次", async ({ page, hubHome }) => {
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/");
    await busy(page, hubHome);
    await say(page, "顺便把标题改短");
    await expect(box(page)).toHaveValue("");
    await expect(waiting(page)).toContainText("顺便把标题改短");
    await expect(waiting(page).getByRole("status")).toHaveText("等它做完就发");
    await page.reload();
    await expect(waiting(page).getByRole("status")).toHaveText("等它做完就发");
    await capture(page, "waits");
    expect(turns(hubHome)).toHaveLength(1);
    await finish(hubHome);
    await expect(page.getByText("办好了：顺便把标题改短")).toBeVisible();
    await expect(waiting(page)).toHaveCount(0);
    await expect(said(page, "顺便把标题改短")).toHaveCount(1);
    expect(turns(hubHome).map((t) => t.words)).toEqual(["整理值班手册", "顺便把标题改短"]);
  });

  test(width + "px 停止之后，等着的那句写没有送到，可以重发也可以删除", async ({ page, hubHome }) => {
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/");
    await busy(page, hubHome);
    await say(page, "顺便把标题改短");
    await say(page, "再补一段说明");
    await expect(waiting(page)).toHaveCount(2);
    await button(page, "停止执行").click();
    await expect(notice(page)).toHaveText("已停止。");
    for (const i of [0, 1]) await expect(waiting(page).nth(i).getByRole("status")).toHaveText("没有送到：你停止了上一轮。");
    await expect(page.locator("main, aside").getByText(/执行中/)).toHaveCount(0);
    await capture(page, "not-sent");
    await finish(hubHome);
    await button(waiting(page).filter({ hasText: "再补一段说明" }), "删除").click();
    await expect(waiting(page)).toHaveCount(1);
    await page.reload();
    await expect(waiting(page)).toHaveCount(1);
    expect(turns(hubHome)).toHaveLength(1);
    await button(waiting(page), "重发").click();
    await expect(page.getByText("办好了：顺便把标题改短")).toBeVisible();
    await expect(waiting(page)).toHaveCount(0);
    await expect(said(page, "再补一段说明")).toHaveCount(0);
    expect(turns(hubHome).map((t) => t.words)).toEqual(["整理值班手册", "顺便把标题改短"]);
  });
}

for (const width of [390, 1440]) {
  test(width + "px Claude Code 只有本人点停下才先办选中的这句，保留原会话和其他排队消息", async ({ page, hubHome }) => {
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/");
    await busy(page, hubHome);
    const where = page.url();
    await say(page, "再加一个日期");
    await say(page, "先别动标题");
    await expect(waiting(page)).toHaveCount(2);
    if (width === 1440) await page.goto("/");
    const row = page.locator("[data-waiting]").last();
    const stop = button(row, "停下当前这轮，接着做这句");
    await expect(stop).toBeVisible();
    await expect(button(row, "插话")).toHaveCount(0);
    await expect(button(row, "另开对话")).toBeVisible();
    await capture(page, "cut-in");
    expect(turns(hubHome)).toHaveLength(1);
    await stop.click();
    await expect.poll(() => turns(hubHome).length).toBe(2);
    expect(turns(hubHome)[1]).toMatchObject({ words: "先别动标题", resumed: true });
    expect(readFileSync(join(hubHome, "manual.md"), "utf8")).toBe("值班手册草稿");
    await page.goto(where);
    await expect(waiting(page)).toHaveCount(1);
    await expect(waiting(page)).toContainText("再加一个日期");
    await capture(page, "resumed");
    await finish(hubHome);
    await expect(page.getByText("办好了：再加一个日期")).toBeVisible();
    await expect(waiting(page)).toHaveCount(0);
    expect(turns(hubHome).map((t) => t.words)).toEqual(["整理值班手册", "先别动标题", "再加一个日期"]);
  });

  test(width + "px 总台那句排在别的事后面，点另开对话就单独开始，原来的照常做", async ({ page, hubHome }) => {
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/");
    await busy(page, hubHome);
    const first = new URL(page.url()).pathname;
    await say(page, "查一下明天的天气");
    await expect(waiting(page)).toHaveCount(1);
    await page.goto("/");
    const row = page.locator("[data-waiting]");
    await expect(row).toContainText("等它做完就发");
    await capture(page, "apart");
    const line = await waiting(page).getAttribute("data-line");
    expect(line).toBeTruthy();
    const moved = page.waitForResponse(/\/api\/v1\/followups\/[^/]+\/apart$/);
    await button(row, "另开对话").click();
    const child = "/c/" + (await (await moved).json()).thread_id;
    expect(child).not.toBe(first);
    await expect.poll(() => turns(hubHome).length).toBe(2);
    await expect(row).toHaveCount(0);
    await expect(page).toHaveURL(/\/$/);
    const hidden = async () => {
      await expect(page.locator(`main [data-line="${line}"]`)).toHaveCount(0);
      await expect(page.locator("main a[data-moved-to]")).toHaveCount(0);
      await expect(said(page, "查一下明天的天气")).toHaveCount(0);
    };
    await hidden();
    await finish(hubHome);
    await page.goto(first);
    await expect(page.getByText("办好了：整理值班手册")).toBeVisible();
    await hidden();
    await page.reload();
    await expect(page.getByText("办好了：整理值班手册")).toBeVisible();
    await hidden();
    await capture(page, "parent");
    await page.goto(child);
    await expect(page).toHaveURL(child);
    await expect(said(page, "查一下明天的天气")).toHaveCount(1);
    expect(turns(hubHome)).toHaveLength(2);
  });
}

test("等着的时候删掉就不会再做，附件跟着自己那句话走", async ({ page, hubHome }) => {
  await page.goto("/");
  await busy(page, hubHome);
  await say(page, "这句不要了");
  await expect(waiting(page)).toHaveCount(1);
  await page.locator("input[type=file]").setInputFiles({ name: "notes.txt", mimeType: "text/plain", buffer: Buffer.from("release 42") });
  await say(page, "按附件改");
  await expect(waiting(page)).toHaveCount(2);
  await expect(waiting(page).last().getByLabel("下载 notes.txt")).toBeVisible();
  await button(waiting(page).first(), "撤回").click();
  await expect(waiting(page)).toHaveCount(1);
  await finish(hubHome);
  await expect(page.getByText("办好了：", { exact: false }).last()).toBeVisible();
  await expect.poll(() => turns(hubHome).length).toBe(2);
  expect(turns(hubHome)[1].prompt).toContain("按附件改");
  expect(turns(hubHome)[1].prompt).toContain("notes.txt");
  expect(turns(hubHome)[1].prompt).not.toContain("这句不要了");
  await expect(waiting(page)).toHaveCount(0);
  await expect(page.locator("[data-message-attachments]")).toHaveCount(1);
});

test("改成询问再说一句，先停下在做的，再按询问接着", async ({ page, hubHome }) => {
  await page.goto("/");
  await busy(page, hubHome);
  await (await mode(page)).click();
  await page.locator('[data-perm-option="default"]').click();
  await say(page, "先别动文件，只看看");
  await expect(notice(page).first()).toHaveText("已停下，按新的权限继续。");
  await expect.poll(() => turns(hubHome).length).toBe(2);
  expect(turns(hubHome)[1]).toMatchObject({ words: "先别动文件，只看看", mode: "default" });
  await finish(hubHome);
  await expect(page.getByText("办好了：先别动文件，只看看")).toBeVisible();
  await capture(page, "asks-first");
});

test("换权限后回执丢失，刷新时紧接着发的两句按同一档排队，分别执行一次", async ({ page, hubHome }) => {
  // Widening leaves the first turn running. This gives us a deterministic
  // queue while the owner reloads and continues before the receipt arrives.
  await page.goto("/settings?section=permission");
  await page.getByRole("radiogroup", { name: "权限", exact: true }).getByRole("radio", { name: "询问", exact: true }).click();
  await expect(page.locator('[data-permission="default"]')).toBeVisible();
  await busy(page, hubHome);
  expect(turns(hubHome)[0].mode).toBe("default");
  await (await mode(page)).click();
  await page.locator('[data-perm-option="auto"]').click();
  const sent = [], release = Promise.withResolvers();
  page.on("request", r => { if (r.url().endsWith("/chat/send")) sent.push(r.postDataJSON()); });
  await page.route("**/api/v1/chat/said/**", r => r.abort());
  await page.route("**/api/v1/chat/send", async route => {
    expect((await route.fetch()).ok()).toBeTruthy();
    await route.abort();
  }, { times: 1 });
  const first = "先补上交接日期", second = "然后列出联系人";
  await say(page, first);
  await expect(page.locator("[data-sending]")).toContainText("没等到回音");
  await page.unroute("**/api/v1/chat/said/**");
  await page.route("**/api/v1/chat/said/**", async route => {
    await release.promise;
    await route.continue();
  });
  try {
    await page.reload();
    await expect(await mode(page)).toHaveText("自动");
    await expect(page.locator("[data-sending]")).toContainText(first);
    await say(page, second);
    await expect(box(page)).toHaveValue("");
  } finally { release.resolve(); }
  await expect(waiting(page)).toHaveCount(2);
  expect(sent.map(r => [r.prompt, r.permission_mode])).toEqual([[first, "auto"], [second, "auto"]]);
  await finish(hubHome);
  await expect(page.getByText("办好了：" + second)).toBeVisible();
  const runs = turns(hubHome);
  expect(runs.map((r) => [r.words, r.mode])).toEqual([["整理值班手册", "default"], [first, "auto"], [second, "auto"]]);
  await page.reload();
  for (const text of [first, second]) await expect(said(page, text)).toHaveCount(1);
  await expect(await mode(page)).toHaveText("自动");
});

test("发出去了但没等到回音就刷新，自己问到送到了，不回到框里让人再发一遍，只做一次", async ({ page, hubHome }) => {
  await page.goto("/");
  await busy(page, hubHome);
  const url = page.url();
  const numbers = [];
  page.on("request", (r) => r.url().endsWith("/chat/send") && numbers.push(r.postDataJSON().external_msg_id));
  await page.route("**/api/v1/chat/said/**", (route) => route.abort());
  await page.route("**/api/v1/chat/send", async (route) => {
    await route.fetch(); // it arrives, the answer does not
    await route.abort();
  }, { times: 1 });
  await say(page, "顺便把标题改短");
  const unsure = page.locator("[data-sending]");
  await expect(unsure).toContainText(/顺便把标题改短\s*没等到回音，不知道送到没有/);
  await page.reload();
  await expect(unsure).toContainText(/顺便把标题改短\s*没等到回音，不知道送到没有/);
  await expect(box(page)).toHaveValue("");
  await page.unroute("**/api/v1/chat/said/**");
  await expect(unsure).toHaveCount(0);
  await expect(box(page)).toHaveValue("");
  await expect(page).toHaveURL(url);
  await expect(waiting(page)).toHaveCount(1);
  expect(numbers).toEqual([expect.stringMatching(/^web_/)]);
  await finish(hubHome);
  await expect(page.getByText("办好了：顺便把标题改短")).toBeVisible();
  // Said again on purpose, it is another sentence.
  await say(page, "顺便把标题改短");
  await expect(page.getByText("办好了：顺便把标题改短")).toHaveCount(2);
  expect(numbers[1]).not.toBe(numbers[0]);
  expect(turns(hubHome)).toHaveLength(3);
});
