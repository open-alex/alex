import { writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test, expect, capture, settledPanel } from "./fixture.js";
import { openBar } from "./home.js";

// 总台右栏的「等你」：每件收成一张卡，摊开才有内容和按钮。
const headers = { "X-Alex-Web": "1" };
const button = (root, name) => root.getByRole("button", { name, exact: true });
const CHOICE = { question: "导出功能差一半，先发哪一版？", options: [{ name: "等做全", result: "晚三天，一次发完" }, { name: "先发一版", result: "今天能用，大文件要等下周" }], recommended: "先发一版" };

for (const [width, scheme, calm] of [[1440, "light", false], [1440, "dark", true], [390, "light", true], [390, "dark", false]])
  test.describe(`${width}px ${scheme}${calm ? " 减少动态效果" : ""}`, () => {
    test.use({ entry: "domain", viewport: { width, height: 844 }, colorScheme: scheme, reducedMotion: calm ? "reduce" : "no-preference", hasTouch: width === 390, isMobile: width === 390 });

    test("等你收成卡片，键盘摊开和收起，按键不会替他批准，别处办掉的旧按钮跟着没了，和发布并存", async ({ page, request, hubHome }) => {
      test.setTimeout(60_000);
      const read = async (path) => (await request.get("/api/v1/" + path, { headers })).json();
      const owner = async () => (await read("progress")).owner.length;
      const say = async (prompt, n) => {
        const res = await request.post("/api/v1/chat/send", { headers, data: { prompt, harness: "fake" } });
        expect(res.ok(), await res.text()).toBeTruthy();
        await expect.poll(owner).toBe(n);
      };
      await writeFile(join(hubHome, "publishing.json"), JSON.stringify({ updated: new Date().toISOString(), items: [{ commit: "a".repeat(40), title: "右栏换一种列法", state: "queued", at: new Date().toISOString() }] }));
      await say("甲：推送发布分支 [FAKE:APPROVAL]", 1);
      await say("乙：再推一次 [FAKE:APPROVAL]", 2);
      await say(`丙：做导出 [FAKE:TOOL:alex_ask_owner:${JSON.stringify(CHOICE)}]`, 3);
      await request.post("/api/v1/chat/send", { headers, data: { prompt: "丁：同步账单 [FAKE:503]", harness: "fake" } });

      await page.goto("/");
      await openBar(page, { cards: false });
      const list = page.locator("[data-owner-card]"), cards = list.locator("[data-progress-card]");
      const card = (name) => cards.filter({ hasText: name });
      const main = (name) => card(name).locator(".ui-ai__card-main");
      await expect(cards).toHaveCount(4);
      await settledPanel(list, { parentDialog: width === 390 });
      for (const [name, word] of [["甲：", "等你批准"], ["丙：", "等你选"], ["丁：", "没做完"]]) await expect(main(name)).toContainText(word);
      await expect(list.getByRole("button", { expanded: false })).toHaveCount(4);
      await expect(button(list, "批准"), "收着时按钮碰不到").toHaveCount(0);
      await expect(page.locator("[data-publishing]:visible")).toContainText("右栏换一种列法");
      await capture(page, "shut");

      // 整栏只有外面一层框：卡片、选项、命令和按钮都不另画，两张卡之间一条线。
      expect(await list.evaluate((el) => [...el.querySelectorAll("*")].filter((n) => {
        const css = getComputedStyle(n);
        return css.boxShadow !== "none" || parseFloat(css.borderLeftWidth) > 0;
      }).map((n) => n.className))).toEqual([]);
      expect(await cards.evaluateAll((all) => all.map((el) => getComputedStyle(el).borderTopWidth))).toEqual(["0px", "1px", "1px", "1px"]);

      // 键盘：回车只摊开，Esc 收起后焦点还在这张卡上，抽屉也没有跟着关。
      await main("甲：").focus();
      await page.keyboard.press("Enter");
      await expect(main("甲：")).toHaveAttribute("aria-expanded", "true");
      await expect(button(card("甲："), "批准")).toBeEnabled();
      if (calm) expect(await card("甲：").locator(".ui-ai__fold").evaluate((el) => getComputedStyle(el).transitionDuration)).toMatch(/^0s(, 0s)*$/);
      for (const key of ["a", "y", "r", "n", "Control+Enter", "Meta+Enter", "Shift+Enter"]) {
        await main("甲：").focus();
        await page.keyboard.press(key);
      }
      expect((await read("approvals?status=pending")).approvals, "没有替他按下去的键").toHaveLength(2);
      if ((await main("甲：").getAttribute("aria-expanded")) === "false") await main("甲：").click();
      await button(card("甲："), "批准").focus();
      await page.keyboard.press("Escape");
      await expect(main("甲：")).toHaveAttribute("aria-expanded", "false");
      await expect(main("甲：")).toBeFocused();
      await expect(list).toBeVisible();

      await main("甲：").click();
      await main("丙：").click();
      await expect(list.getByRole("button", { expanded: true }), "摊开一张不收起另一张").toHaveCount(2);
      await expect(button(card("甲："), "批准")).toBeEnabled();
      await expect(card("甲：").getByRole("link", { name: "打开对话" })).toHaveAttribute("href", /^\/c\/thr_/);
      await expect(card("丙：").getByRole("button", { name: /^先发一版/ })).toContainText("今天能用");
      await settledPanel(list);
      await card("甲：").scrollIntoViewIfNeeded();
      await capture(page, "open");
      expect(await list.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);

      // 去任务清单看一眼再回来，摊开的还是摊开的。
      const panel = page.locator("[data-work-panel]");
      await button(panel, "任务清单").click();
      await button(panel, "返回现在").click();
      await expect(list.getByRole("button", { expanded: true })).toHaveCount(2);

      // 在别处拒绝了甲：这里不用刷新，旧按钮就没了。
      const first = (await read("progress")).owner.find((i) => i.title.startsWith("甲")).approval_id;
      const res = await request.post(`/api/v1/approvals/${first}/resolve`, { headers, data: { approved: false } });
      expect(res.ok(), await res.text()).toBeTruthy();
      await expect(card("甲：")).toHaveCount(0);
      await expect(button(list, "批准")).toHaveCount(0);

      await main("乙：").click();
      await button(card("乙："), "拒绝").click();
      await expect(card("乙：")).toContainText("已拒绝");
      await capture(page, "said");
      await main("丁：").click();
      await expect(button(card("丁："), "接着做")).toBeEnabled();
      await button(card("丁："), "先放着").click();
      await card("丙：").getByRole("button", { name: /^先发一版/ }).click();
      await expect.poll(async () => (await read("progress")).owner.length).toBe(0);
    });

    test("只有一件时直接摊开，一下就批；又来一件它不收回去，办完剩下的那件再摊开，刚露出来的按钮先不收点击", async ({ page, request }) => {
      const read = async (path) => (await request.get("/api/v1/" + path, { headers })).json();
      const say = async (name, n) => {
        expect((await request.post("/api/v1/chat/send", { headers, data: { prompt: name + "：推送发布分支 [FAKE:APPROVAL]", harness: "fake" } })).ok()).toBeTruthy();
        await expect.poll(async () => (await read("progress")).owner.length).toBe(n);
      };
      await say("甲", 1);
      await page.goto("/");
      await openBar(page, { cards: false });
      const list = page.locator("[data-owner-card]"), card = (name) => list.locator("[data-progress-card]").filter({ hasText: name + "：" });
      const main = (name) => card(name).locator(".ui-ai__card-main");
      await expect(main("甲")).toHaveAttribute("aria-expanded", "true");
      await expect(button(card("甲"), "批准")).toBeEnabled();
      await settledPanel(list, { parentDialog: width === 390 });
      await capture(page, "only");

      await say("乙", 2);
      await expect(main("乙")).toHaveAttribute("aria-expanded", "false");
      await expect(main("甲"), "看着的那张不收回去").toHaveAttribute("aria-expanded", "true");
      // 剩下的那件自己摊开的那一帧就按下去，不算。
      const pressed = page.evaluate(() => new Promise((done) => {
        const step = () => {
          const all = document.querySelectorAll("[data-owner-card] [data-progress-card]");
          const yes = all.length === 1 && all[0].textContent.includes("乙：") && all[0].querySelector("[data-approve]");
          if (!yes || getComputedStyle(yes).visibility === "hidden") return requestAnimationFrame(step);
          yes.click();
          done(yes.textContent);
        };
        step();
      }));
      await button(card("甲"), "批准").click();
      await expect(card("甲")).toContainText("已批准");
      expect(await pressed).toBe("批准");
      await expect(main("乙")).toHaveAttribute("aria-expanded", "true");
      await expect(button(card("乙"), "批准")).toBeEnabled();
      expect((await read("approvals?status=pending")).approvals, "没有误批").toHaveLength(1);
      // 他自己收起的不再摊开。
      await main("乙").click();
      await expect(main("乙")).toHaveAttribute("aria-expanded", "false");
      await page.waitForTimeout(500);
      await expect(main("乙")).toHaveAttribute("aria-expanded", "false");
    });
  });
