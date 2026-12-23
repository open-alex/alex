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
