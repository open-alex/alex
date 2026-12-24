import { test, expect, capture } from "./fixture.js";
import { decider, useDecider } from "./decider.js";

// The home page says at once what became of the words, and what it did not get.
const box = (page) => page.locator("main textarea:visible");
const button = (page, name) => page.getByRole("button", { name, exact: true });
const answer = (page, text) => page.locator("[data-turn-answer]").filter({ hasText: "ack: " + text });
/** 首页发完留在首页，点横幅上的“打开”才看到回答。 */
const open = (page) => page.locator("[data-route-banner]").getByRole("link", { name: "打开" }).click();
const going = (page) => page.locator("[data-sending]");
const SEND = /\/api\/v1\/(chat|intake)\/send$/;

let service;
test.afterEach(() => { service?.close(); service = undefined; });

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`首页一按发送，话就离开输入框，写着在想放哪儿；没发成，话和原因都回来 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      let tries = 0;
      await page.route(SEND, async (route) => {
        await new Promise((r) => setTimeout(r, 2000));
        return tries++ ? route.continue() : route.fulfill({ status: 503, body: "设备都不在线" });
      });
      await page.goto("/");
      await box(page).fill("整理值班手册");
      await button(page, "发送").click();
      await expect(going(page)).toHaveText("在想这句放哪儿「整理值班手册」", { timeout: 500 });
      await expect(box(page)).toHaveValue("", { timeout: 500 });
      await expect(page.locator("main").getByRole("status").filter({ hasText: "在想这句放哪儿" })).toBeInViewport({ ratio: 1 });
      await capture(page, "on-its-way");
      await expect(page.getByText("设备都不在线")).toBeVisible();
      await expect(going(page)).toHaveCount(0);
      await expect(box(page)).toHaveValue("整理值班手册");
      await button(page, "发送").click();
      await expect(going(page)).toBeVisible({ timeout: 500 });
      await open(page);
      await expect(answer(page, "整理值班手册")).toBeVisible();
      await page.goto("/");
      await expect(box(page)).toHaveValue("");
    });

    test(`没听准的攒了几句，只摊开最近一句，其余收成一行，都不丢 ${entry} ${width}`, async ({ page, request }) => {
      await page.setViewportSize({ width, height: 844 });
      const words = ["那个再弄一下", "先这样吧", "换个说法"];
      service = await decider(Object.fromEntries(words.map((w) => [w, ["say_new", undefined, 0.3]])));
      await useDecider(request, service);
      await page.goto("/");
      const questions = page.locator("[data-route-question]");
      for (const w of words) {
        await box(page).fill(w);
        await button(page, "发送").click();
        await expect(page.getByRole("region", { name: "没听准：" + w })).toBeVisible();
      }
      await expect(questions).toHaveCount(1);
      await expect(questions).toContainText("换个说法");
      const more = page.locator("[data-more-questions]");
      await expect(more).toHaveText("还有 2 句没听准");
      await capture(page, "folded");
      await page.reload();
      await expect(questions).toHaveCount(1);
      await more.click();
      await expect(questions).toHaveCount(3);
      await expect(questions.nth(2)).toContainText("那个再弄一下");
      await capture(page, "unfolded");
      await more.click();
      await expect(questions).toHaveCount(1);
      await questions.getByRole("button", { name: "不发了" }).click();
      await expect(questions).toContainText("先这样吧");
      await expect(more).toHaveText("还有 1 句没听准");
    });
  });
}

// Without a tier the Hub takes the first executor that can work, not the owner's choice.
for (const [name, path, send, entry] of [["首页", "/", "发送", "domain"], ["对话页", "/c", "发送消息", "local"]]) {
  test.describe(() => {
    test.use({ entry });

    test(`${name}刚打开、档位还没读到就按发送，发出去的话带着默认档位 ${entry}`, async ({ page, request }) => {
      const tiers = await (await request.get("/api/v1/tiers", { headers: { "X-Alex-Web": "1" } })).json();
      const usual = (tiers.tiers ?? tiers).find((t) => t.is_default).id;
      await page.route("**/api/v1/tiers", async (route) => {
        await new Promise((r) => setTimeout(r, 2500));
        await route.continue();
      });
      const sent = page.waitForRequest(SEND);
      await page.goto(path);
      await box(page).fill("整理值班手册");
      await box(page).press("Enter");
      expect((await sent).postDataJSON()).toMatchObject({ tier: usual, prompt: "整理值班手册" });
      if (path === "/") await open(page);
      await expect(answer(page, "整理值班手册")).toBeVisible();
    });

    test(`${name}的档位读不到，话照样发出去 ${entry}`, async ({ page }) => {
      await page.route("**/api/v1/tiers", (route) => route.abort());
      await page.goto(path);
      await box(page).fill("整理值班手册");
      await box(page).press("Enter");
      if (path === "/") await page.locator("[data-route-banner]").getByRole("link", { name: "打开" }).click({ timeout: 15000 });
      await expect(answer(page, "整理值班手册")).toBeVisible({ timeout: 15000 });
    });
  });
}
