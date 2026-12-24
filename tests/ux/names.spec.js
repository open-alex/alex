import { execFileSync } from "node:child_process";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";

test.use({ entry: "domain" });

const button = (p, name) => p.getByRole("button", { name, exact: true });
const draft = (p) => p.locator("main textarea:visible");

test("第一轮答完，对话列表里写的是哪件事，不是照抄第一句", async ({ page, request }) => {
  const cheap = await request.put("/api/v1/tiers/fast", { data: { candidates: [{ harness: "fake" }] } });
  expect(cheap.ok()).toBeTruthy();
  await page.goto("/c");
  await draft(page).fill("这啥意思 [FAKE:TITLE:报税退回的原因]");
  await button(page, "发送消息").click();
  await expect(page.getByText(/ack: 这啥意思/)).toBeVisible();
  const named = page.getByRole("link", { name: /^报税退回的原因/ });
  await expect(named).toBeVisible();
  await capture(page, "named");
  // 起一次就够了，接着说别的不会换名字。
  await draft(page).fill("那怎么改 [FAKE:TITLE:别的事]");
  await button(page, "发送消息").click();
  await expect(page.getByText(/ack: 那怎么改/)).toBeVisible();
  await page.reload();
  await expect(named).toBeVisible();
  // 名字换了，按自己说过的原话也还找得到它。
  await button(page, "新建对话").click();
  await draft(page).fill("另一件事");
  await button(page, "发送消息").click();
  await expect(page.getByText(/ack: 另一件事/)).toBeVisible();
  const other = page.getByRole("link", { name: /^另一件事/ });
  const search = page.getByLabel("搜索对话").filter({ visible: true });
  await search.fill("这啥意思");
  await expect(named).toBeVisible();
  await expect(other).toBeHidden();
  await capture(page, "found-by-first-words");
  // 只沾上一个词的不算。
  await search.fill("这啥意思 谁也没说过");
  await expect(page.getByText("没有匹配的对话")).toBeVisible();
});

test("说过同一句话的对话再多也都找得到；打字时上次的结果还在，断网时说搜不了", async ({ page, request }) => {
  const lead = "把这一页的措辞理顺，看看有没有重复的段落，数字和日期都对照原稿核一遍，改完告诉我动了哪几处，";
  const prompts = Array.from({ length: 25 }, (_, i) => `第 ${i + 1} 篇：${lead}还有青瓦台阶那一张图`);
  for (const prompt of [...prompts, "另一件事"]) expect((await request.post("/api/v1/chat/send", { data: { prompt } })).ok()).toBeTruthy();
  await page.goto("/c");
  const search = page.getByLabel("搜索对话").filter({ visible: true });
  const found = page.getByRole("link", { name: /^第 \d+ 篇/ });
  const none = page.getByText("没有匹配的对话");
  await search.fill("青瓦台阶");
  await expect(found).toHaveCount(25);
  // 下一个字的结果还没到。
  let asked, answer;
  const waiting = new Promise((resolve) => (asked = resolve));
  const held = new Promise((resolve) => (answer = resolve));
  await page.route("**/api/v1/threads?find=*", async (route) => { asked(); await held; await route.continue(); });
  await search.fill("青瓦台阶那一张");
  await waiting;
  expect([await found.count(), await none.count()]).toEqual([25, 0]);
  answer();
  await expect(page.getByText("搜索中…")).toHaveCount(0);
  await expect(found).toHaveCount(25);
  await page.context().setOffline(true);
  await search.fill("青瓦台阶那一张图");
  await expect(page.getByText("说过的话现在搜不了，只按标题找了")).toBeVisible();
  await expect(none).toHaveCount(0);
  await capture(page, "offline-search");
  await search.fill("第 7 篇");
  await expect(found).toHaveCount(1);
  await page.context().setOffline(false);
});

test("便宜档写明会用它给新对话起标题", async ({ page }) => {
  await page.goto("/models");
  await expect(page.getByText(/新对话会用它起标题/)).toBeVisible();
});

test("话里说到清单里的仓库，执行器就知道它在这台设备的哪个目录", async ({ page, hubHome }) => {
  const dir = join(hubHome, "work", "todo-cli");
  execFileSync("git", ["init", "-q", "-b", "main", dir]);
  await page.goto("/repositories");
  await button(page, "扫描设备").click();
  await button(page, "扫描并更新清单").click();
  await expect(page.getByText(/1 个仓库 · 1 个工作目录/)).toBeVisible();
  await page.goto("/c");
  await draft(page).fill("todo-cli 的 done 命令好像不好使，看看是咋回事 [FAKE:NOTE]");
  await button(page, "发送消息").click();
  await expect(page.getByText(/^带来的记录：/)).toContainText("「todo-cli」在 " + dir);
});
