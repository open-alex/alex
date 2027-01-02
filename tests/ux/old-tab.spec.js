import { mkdir, mkdtemp, realpath, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test as base, expect, capture } from "./fixture.js";
import { more } from "./home.js";

// 页面开着的时候上线了：它要的文件名已经没有了，拿到的是 Hub 对没有的文件的真实答复。
const released = (page) => page.route("**/assets/*", (route) => route.continue({ url: route.request().url().replace(/-[^/-]*\.(\w+)$/, "-gone.$1") }));

const claude = `#!${process.execPath}
const args = process.argv.slice(2);
if (args[0] !== "-p") { console.log("2.1.0"); process.exit(0); }
const line = (v) => console.log(JSON.stringify({ ...v, session_id: "native-qa" }));
line({ type: "system", subtype: "init" });
line({ type: "result", subtype: "success", is_error: false, result: args.at(-1).match(/【([^]*?)】/)[1], usage: { input_tokens: 1, output_tokens: 1 } });
`;
const test = base.extend({
  made: async ({}, use) => {
    const top = await realpath(await mkdtemp(join(tmpdir(), "alex-old-tab-")));
    await mkdir(join(top, "opened"));
    await writeFile(join(top, "opened", "说明.md"), "# 先看这份\n");
    await writeFile(join(top, "opened", "容量.xlsx"), Buffer.from([0x50, 0x4b, 3, 4, 0, 0, 0, 0]));
    try { await use(join(top, "opened")); } finally { await rm(top, { recursive: true, force: true }); }
  },
  roots: async ({ made }, use) => use([made]),
});
test.use({ entry: "domain", claude });

const notice = (where) => where.getByRole("alert").filter({ hasText: "新版本已上线，刷新后可以继续用这里" });
async function answered(page, request, text) {
  expect((await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness: "cc" }], is_default: true } })).ok()).toBeTruthy();
  const sent = await request.post("/api/v1/chat/send", { data: { prompt: "照着说【" + text + "】", tier: "workhorse" } });
  expect(sent.ok(), await sent.text()).toBeTruthy();
  await page.goto("/c/" + (await sent.json()).thread_id);
  const answer = page.locator("[data-turn-answer]").last();
  await expect(answer).toBeVisible();
  return answer;
}

test("上线后旧页面打开命令行：别处都在，原地说明，刷新后能用，写到一半的话还在", async ({ page, request }) => {
  await answered(page, request, "好了");
  await page.locator("main .composer-editor [role=textbox]:visible").fill("写到一半的话");
  const parts = await page.locator("#root *").count();
  await released(page);
  const open = async () => {
    await more(page, "终端接管");
    await page.getByRole("dialog", { name: "在终端里继续" }).getByRole("button", { name: "只开命令行", exact: true }).click();
  };
  await open();
  await expect(notice(page)).toBeVisible();
  expect(await page.locator("#root *").count(), "页面没有变空白").toBeGreaterThan(parts / 2);
  await capture(page, "old-tab-terminal");
  await page.unrouteAll();
  await notice(page).getByRole("button", { name: "刷新", exact: true }).click();
  await expect(page.locator("main .composer-editor [role=textbox]:visible")).toHaveValue("写到一半的话");
  await expect(notice(page)).toHaveCount(0);
  await open();
  await expect(page.locator("[data-web-terminal=live]")).toBeVisible();
});

test("断网时打开命令行，说的是网络，不说成有新版本", async ({ page, request, context }) => {
  await answered(page, request, "好了");
  await more(page, "终端接管");
  const open = page.getByRole("dialog", { name: "在终端里继续" }).getByRole("button", { name: "只开命令行", exact: true });
  await expect(open).toBeVisible();
  await context.setOffline(true);
  await open.click();
  const beside = page.getByRole("region", { name: "旁边的终端" });
  await expect(beside.getByRole("alert")).toContainText("网络");
  await expect(notice(page)).toHaveCount(0);
  await capture(page, "old-tab-offline");
  await context.setOffline(false);
  await beside.getByRole("button", { name: "新开终端" }).click();
  await expect(page.locator("[data-web-terminal=live]")).toBeVisible();
});

test("上线后旧页面预览文件：不说成文件坏了，已经打开的照样能看", async ({ page, request, made }) => {
  const answer = await answered(page, request, ["说明.md", "容量.xlsx"].map((name) => `- [${name}](${join(made, name)})`).join("\n"));
  const panel = page.getByRole("region", { name: "文件预览", exact: true });
  const open = (name) => answer.getByRole("button", { name: "预览 " + name, exact: true }).click();
  await open("说明.md");
  await expect(panel.getByRole("heading", { name: "先看这份" })).toBeVisible();
  await released(page);
  await open("容量.xlsx");
  await expect(notice(panel)).toBeVisible();
  await expect(panel).not.toContainText("画不出来");
  await capture(page, "old-tab-preview");
  await panel.getByRole("tab", { name: "说明.md", exact: true }).click();
  await expect(panel.getByRole("heading", { name: "先看这份" })).toBeVisible();

  // 文件真坏了，说的还是文件。
  await page.unrouteAll();
  await page.reload();
  await open("容量.xlsx");
  await expect(panel.getByRole("alert")).toContainText("可能坏了");
});
