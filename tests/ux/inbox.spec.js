import { test, expect, capture, settledPanel } from "./fixture.js";
import { count, fits, here, inPanel, openBar, panel, tally, unfoldHere } from "./home.js";
import { choose } from "./items.js";
import { knownGap } from "./known.js";
import { publish } from "./publishing.js";

// 总台右栏：最该先看的那件开着，别的点开才有内容和按钮，一次开一件。
const headers = { "X-Alex-Web": "1" };
const button = (root, name) => root.getByRole("button", { name, exact: true });
const CHOICE = { question: "导出功能差一半，先发哪一版？", options: [{ name: "等做全", result: "晚三天，一次发完" }, { name: "先发一版", result: "今天能用，大文件要等下周" }], recommended: "先发一版" };

for (const [width, scheme, calm] of [[1440, "light", false], [1440, "dark", true], [390, "light", true], [390, "dark", false]])
  test.describe(`${width}px ${scheme}${calm ? " 减少动态效果" : ""}`, () => {
    test.use({ entry: "domain", viewport: { width, height: 844 }, colorScheme: scheme, reducedMotion: calm ? "reduce" : "no-preference", hasTouch: width === 390, isMobile: width === 390 });
    const turn = (page, name) => here(page, name).locator("[data-item] button[aria-expanded]");
    const needs = (page, n) => expect(count(page, "needs")).toHaveText(tally("要你处理", n));
    const read = async (request, path) => (await request.get("/api/v1/" + path, { headers })).json();
    const pending = async (request) => (await read(request, "approvals?status=pending")).approvals;
    const say = async (request, prompt, n) => {
      const res = await request.post("/api/v1/chat/send", { headers, data: { prompt, harness: "fake" } });
      expect(res.ok(), await res.text()).toBeTruthy();
      await expect.poll(async () => { const { owner, interrupted } = await read(request, "progress"); return owner.length + (interrupted?.length ?? 0); }).toBe(n);
    };

    test("最该先看的开着，一次开一件，键盘能开能收，按键不会替他批准，别处办掉的旧按钮跟着没了，和发布并存", async ({ page, request, hubHome }) => {
      test.setTimeout(60_000);
      await publish(hubHome, [{ commit: "a".repeat(40), title: "右栏换一种列法", state: "queued", at: new Date().toISOString() }]);
      await say(request, "丁：同步账单 [FAKE:503]", 1);
      await say(request, `丙：做导出 [FAKE:TOOL:alex_ask_owner:${JSON.stringify(CHOICE)}]`, 2);
      await say(request, "乙：再推一次 [FAKE:APPROVAL]", 3);
      await say(request, "甲：推送发布分支 [FAKE:APPROVAL]", 4);

      await page.goto("/");
      await needs(page, 4);
      const list = await openBar(page), blocks = list.locator("[data-next]");
      await expect(inPanel(page, "you").locator("[data-item]"), "新来的在上").toHaveText([/甲：/, /乙：/, /丙：/]);
      await expect(inPanel(page, "stuck").locator("[data-item]")).toHaveText([/丁：/]);
      await expect(inPanel(page, "doing").locator("[data-release=queued]")).toContainText("右栏换一种列法");
      await expect(turn(page, "甲：")).toHaveAttribute("aria-expanded", "true");
      await expect(blocks).toHaveCount(1);
      await expect(here(page, "丙：")).toContainText("导出功能差一半");
      await settledPanel(list, { parentDialog: width === 390 });
      await capture(page, "first-open");

      // 键盘：回车只打开，Esc 收起后焦点还在这一行上，抽屉也没有跟着关。
      await turn(page, "乙：").focus();
      await page.keyboard.press("Enter");
      await expect(turn(page, "乙：")).toHaveAttribute("aria-expanded", "true");
      await expect(turn(page, "甲："), "打开一件，另一件收起").toHaveAttribute("aria-expanded", "false");
      await expect(blocks).toHaveCount(1);
      await expect(button(here(page, "乙："), "批准")).toBeEnabled();
      for (const key of ["a", "y", "r", "n", "Control+Enter", "Meta+Enter", "Shift+Enter"]) {
        await turn(page, "乙：").focus();
        await page.keyboard.press(key);
      }
      expect(await pending(request), "没有替他按下去的键").toHaveLength(2);
      await unfoldHere(page, "乙：");
      await button(here(page, "乙："), "批准").focus();
      await page.keyboard.press("Escape");
      await expect(turn(page, "乙：")).toHaveAttribute("aria-expanded", "false");
      await expect(turn(page, "乙：")).toBeFocused();
      await expect(list).toBeVisible();
      await expect(button(list, "批准"), "收着时按钮碰不到").toHaveCount(0);

      // 组收起来就只剩名字和几件。
      const head = inPanel(page, "stuck").getByRole("button", { name: /^没做完/ });
      await head.click();
      if (calm) expect(await inPanel(page, "stuck").evaluate((el) => el.getAnimations({ subtree: true }).length)).toBe(0);
      await expect(turn(page, "丁：")).toHaveCount(0);
      await head.click();

      await unfoldHere(page, "丙：");
      await expect(here(page, "丙：").getByRole("radio", { name: /^先发一版/ })).toBeVisible();
      await expect(here(page, "丙：")).toContainText("今天能用");
      await expect(here(page, "丙：").getByRole("link", { name: "看这件事的全部" })).toHaveAttribute("href", /^\/missions\//);
      await settledPanel(list, { parentDialog: width === 390 });
      await here(page, "丙：").scrollIntoViewIfNeeded();
      await capture(page, "open");
      await fits(page);

      // 在别处拒绝了甲：这里不用刷新，旧按钮就没了。
      await unfoldHere(page, "甲：");
      await expect(button(list, "批准")).toBeEnabled();
      const first = (await read(request, "progress")).owner.find((i) => i.title.startsWith("甲")).approval_id;
      const res = await request.post(`/api/v1/approvals/${first}/resolve`, { headers, data: { approved: false } });
      expect(res.ok(), await res.text()).toBeTruthy();
      await expect(button(list, "批准")).toHaveCount(0);
      await needs(page, 3);

      await button(await unfoldHere(page, "乙："), "拒绝").click();
      await expect(here(page, "乙：")).toContainText("已拒绝");
      await capture(page, "said");
      await needs(page, 2);
      await expect(here(page, "乙："), "看过结果才收走").toHaveCount(0);
      await expect(blocks, "下一件不自己打开").toHaveCount(0);
      await button(await unfoldHere(page, "丁："), "先放着").click();
      await needs(page, 1);
      await choose(await unfoldHere(page, "丙："), "先发一版");
      await expect(count(page, "needs")).toHaveCount(0);
      expect((await read(request, "progress")).owner).toHaveLength(0);
    });

    test("来了新的，看着的那件不动；刚露出来的按钮先不收点击；都办完以后再来一件，自己打开", async ({ page, request }) => {
      const approval = (name, n) => say(request, name + "：推送发布分支 [FAKE:APPROVAL]", n);
      await page.goto("/");
      await expect(page.locator("main textarea:visible")).toBeVisible();
      await approval("甲", 1);
      await needs(page, 1);
      await openBar(page);
      await expect(turn(page, "甲：")).toHaveAttribute("aria-expanded", "true");
      await expect(button(here(page, "甲："), "批准")).toBeEnabled();

      await approval("乙", 2);
      await expect(turn(page, "乙：")).toHaveAttribute("aria-expanded", "false");
      await expect(turn(page, "甲："), "看着的那件不收回去").toHaveAttribute("aria-expanded", "true");
      await button(here(page, "甲："), "批准").click();
      await expect(here(page, "甲：")).toContainText("已批准");
      await capture(page, "said-first");
      await expect(here(page, "甲：").locator("[data-next]")).toHaveCount(0);
      await expect(turn(page, "乙："), "下一件不自己打开").toHaveAttribute("aria-expanded", "false");

      // 点开的那一帧就按下去，不算。
      const pressed = page.evaluate(() => new Promise((done) => {
        const step = () => {
          const yes = document.querySelector("[data-work-panel] [data-next] [data-approve]");
          if (!yes || getComputedStyle(yes).visibility === "hidden") return requestAnimationFrame(step);
          yes.click();
          done(yes.textContent);
        };
        step();
      }));
      await turn(page, "乙：").click();
      expect(await pressed).toBe("批准");
      await expect(button(here(page, "乙："), "批准")).toBeEnabled();
      expect(await pending(request), "没有误批").toHaveLength(1);
      await button(here(page, "乙："), "批准").click();
      await expect(count(page, "needs")).toHaveCount(0);

      await approval("丙", 1);
      await needs(page, 1);
      await openBar(page);
      await expect(turn(page, "丙：")).toBeVisible();
      const shown = await turn(page, "丙：").getAttribute("aria-expanded");
      await knownGap("他自己点开过一件以后，空清单再来一件不自己打开", () => expect(shown).toBe("true"));
    });
  });
