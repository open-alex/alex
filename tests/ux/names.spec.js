import { execFileSync } from "node:child_process";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";
import { showAll, seek, talk } from "./sidebar.js";

test.use({ entry: "domain" });

const button = (p, name) => p.getByRole("button", { name, exact: true });
const draft = (p) => p.locator("main .composer-editor [role=textbox]:visible");

test("第一轮答完，对话列表里写的是哪件事，不是照抄第一句", async ({ page, request }) => {
  const cheap = await request.put("/api/v1/tiers/fast", { data: { candidates: [{ harness: "fake" }] } });
  expect(cheap.ok()).toBeTruthy();
  await page.goto("/c");
  await showAll(page);
  await draft(page).fill("这啥意思 [FAKE:TITLE:报税退回的原因]");
  await button(page, "发送消息").click();
  await expect(page.getByText(/ack: 这啥意思/)).toBeVisible();
  const named = talk(page, /^报税退回的原因/);
  await expect(named).toBeVisible();
  await capture(page, "named");
  // 起一次就够了，接着说别的不会换名字。
  await draft(page).fill("那怎么改 [FAKE:TITLE:别的事]");
  await button(page, "发送消息").click();
  await expect(page.getByText(/ack: 那怎么改/)).toBeVisible();
  await page.reload();
  await showAll(page);
  await expect(named).toBeVisible();
  // 名字换了，按自己说过的原话也还找得到它。
  await button(page, "新建对话").click();
  await draft(page).fill("另一件事");
  await button(page, "发送消息").click();
  await expect(page.getByText(/ack: 另一件事/)).toBeVisible();
  const other = talk(page, /^另一件事/);
  await seek(page, "这啥意思");
  await expect(named).toBeVisible();
  await expect(other).toBeHidden();
  await capture(page, "found-by-first-words");
  // 只沾上一个词的不算。
  await seek(page, "这啥意思 谁也没说过");
  await expect(page.getByText("没有匹配的对话")).toBeVisible();
});

test("说过同一句话的对话再多也都找得到；打字时上次的结果还在，断网时说搜不了", async ({ page, request }) => {
  const lead = "把这一页的措辞理顺，看看有没有重复的段落，数字和日期都对照原稿核一遍，改完告诉我动了哪几处，";
  const prompts = Array.from({ length: 25 }, (_, i) => `第 ${i + 1} 篇：${lead}还有青瓦台阶那一张图`);
  for (const prompt of [...prompts, "另一件事"]) expect((await request.post("/api/v1/chat/send", { data: { prompt } })).ok()).toBeTruthy();
  // 还在跑的，名字前面写着运行中。
  await expect.poll(async () => (await (await request.get("/api/v1/threads")).json()).threads.filter((t) => t.Status !== "completed").length).toBe(0);
  await page.goto("/c");
  const found = talk(page, /^第 \d+ 篇/);
  const none = page.getByText("没有匹配的对话");
  await seek(page, "青瓦台阶");
  await expect(found).toHaveCount(25);
  // 下一个字的结果还没到。
  let asked, answer;
  const waiting = new Promise((resolve) => (asked = resolve));
  const held = new Promise((resolve) => (answer = resolve));
  await page.route(/\/api\/v1\/threads\?.*q=[^&]/, async (route) => { asked(); await held; await route.continue(); });
  await seek(page, "青瓦台阶那一张");
  await waiting;
  expect([await found.count(), await none.count()]).toEqual([25, 0]);
  answer();
  await expect(found).toHaveCount(25);
  await page.context().setOffline(true);
  await seek(page, "青瓦台阶那一张图");
  await expect(page.getByText("说过的话现在搜不了，只按标题找了")).toBeVisible();
  await expect(none).toHaveCount(0);
  await capture(page, "offline-search");
  await seek(page, "第 7 篇");
  await expect(found).toHaveCount(1);
  await page.context().setOffline(false);
});

test("只打一个字，侧栏里已经看不到的旧对话也找得到", async ({ page, request }) => {
  const say = async (prompt) => (await (await request.post("/api/v1/chat/send", { data: { prompt } })).json()).thread_id;
  const old = await say("税单怎么退回来了");
  // 答完了才算旧的：列表按最后有动静的时间排。
  await expect.poll(async () => (await (await request.get("/api/v1/threads")).json()).threads.find((th) => th.ID === old)?.Status).toBe("completed");
  for (let i = 1; i <= 51; i++) expect(await say(`第 ${i} 件小事`)).toBeTruthy();
  const near = (await (await request.get("/api/v1/threads")).json()).threads.map((th) => th.ID);
  expect(near).not.toContain(old);
  await page.goto("/c");
  await seek(page, "税");
  await expect(talk(page, /^税单怎么退回来了/)).toBeVisible();
  await expect(talk(page, /件小事/)).toHaveCount(0);
  await capture(page, "one-letter");
});

test("档位里写明起标题时话会发给谁，没有合适的也说清", async ({ page, request }) => {
  const cheap = async (...candidates) => expect((await request.put("/api/v1/tiers/fast", { data: { candidates } })).ok()).toBeTruthy();
  const row = page.getByRole("dialog", { name: "编辑档位：便宜快速" });
  const open = () => page.locator('[data-tier-row="fast"]').getByRole("button").click();
  await page.goto("/settings?section=tiers");
  await open();
  await expect(row.getByLabel("用途说明")).toHaveValue(/新对话会用它起标题/);
  await cheap({ harness: "codex", model: "gpt-big" }, { harness: "fake", model: "small-one" });
  await page.reload();
  await open();
  await expect(row.getByText(/起标题时，你在新对话里说的头三句和回答的开头会发给 .+ · small-one。Alex 替项目提交前，你就那处改动说过的话、回答的开头.+也会发给它/)).toBeVisible();
  await capture(page, "who-names");
  await cheap({ harness: "codex", model: "gpt-big" });
  await page.reload();
  await open();
  await expect(row).toContainText("现在没有适合起标题的执行器，新对话先用你说的第一句当标题");
});

test("先打招呼、隔一句才说正事的对话，也用正事当标题", async ({ page, request }) => {
  const cheap = await request.put("/api/v1/tiers/fast", { data: { candidates: [{ harness: "fake" }] } });
  expect(cheap.ok()).toBeTruthy();
  await page.goto("/c");
  await showAll(page);
  const say = async (words) => {
    await draft(page).fill(words);
    await button(page, "发送消息").click();
    await expect(page.getByText("ack: " + words)).toBeVisible();
  };
  await say("在吗");
  await expect(talk(page, /^在吗/)).toBeVisible();
  await say("税单怎么退回来了 [FAKE:TITLE:税单退回的原因]");
  const named = talk(page, /^税单退回的原因/);
  await expect(named).toBeVisible();
  await expect(talk(page, /^在吗/)).toHaveCount(0);
  await page.reload();
  await showAll(page);
  await expect(named).toBeVisible();
  await capture(page, "named-later");
});

test("撤回第一句以后，标题不是那句话，也不是用它起的名字，按那句话也搜不到", async ({ page, request }) => {
  expect((await request.put("/api/v1/tiers/fast", { data: { candidates: [{ harness: "fake" }] } })).ok()).toBeTruthy();
  const say = async (prompt, external_msg_id) => expect((await request.post("/api/v1/chat/send", { data: { prompt, external_msg_id } })).ok()).toBeTruthy();
  await say("密码是 778899 存一下 [FAKE:ECHO_ENV] [FAKE:TITLE:保存密码]", "web_pw");
  await say("另一件事");
  await page.goto("/c");
  await showAll(page);
  const link = (name) => talk(page, name);
  await expect(link(/^保存密码/)).toBeVisible();
  await seek(page, "778899");
  await expect(link(/^保存密码/)).toBeVisible();
  await expect(link(/^另一件事/)).toBeHidden();
  expect((await request.post("/api/v1/channels/feishu/recall", { data: { message_id: "web_pw" } })).ok()).toBeTruthy();
  await expect(page.getByText("没有匹配的对话")).toBeVisible();
  await button(page, "清除搜索").click();
  await expect(link(/^已撤回 · \d\d:\d\d/)).toBeVisible();
  await page.reload();
  await showAll(page);
  await expect(link(/^已撤回 · \d\d:\d\d/)).toBeVisible();
  await expect(link(/保存密码|778899/)).toHaveCount(0);
  await capture(page, "taken-back");
});

test("话里说到清单里的仓库，执行器就知道它在这台设备的哪个目录", async ({ page, hubHome }) => {
  const dir = join(hubHome, "work", "todo-cli");
  execFileSync("git", ["init", "-q", "-b", "main", dir]);
  await page.goto("/repositories");
  await button(page, "扫描仓库").click();
  await button(page, "扫描并更新清单").click();
  await expect(page.getByText(/1 个仓库 · 1 个工作目录/)).toBeVisible();
  await page.goto("/c");
  await draft(page).fill("todo-cli 的 done 命令好像不好使，看看是咋回事 [FAKE:NOTE]");
  await button(page, "发送消息").click();
  await expect(page.getByText(/^带来的记录：/)).toContainText("「todo-cli」在 " + dir);
});
