import { test, expect, capture, inMenu } from "./fixture.js";
import { count, here, openBar, panel, unfoldHere } from "./home.js";
import { NOW, sample, still, counts, only } from "./sidebar.js";
import { group, nextStep, openItem } from "./items.js";

// 要他处理的有几件，写着数的地方不止一处。样例里 1 件等批准、1 件没做完，每一处都该是 2。
const badge = (page) => page.locator("[data-owner-count]:visible");
/** 离开的两小时里来的就是这两件，时间线上另有一句老话，那一行才有地方放。 */
const left = async (page) => {
  const ago = (hours) => new Date(Date.parse(NOW) - hours * 3_600_000).toISOString(), thread = { id: "thr_read", title: "阅读小站" };
  await page.route(/\/api\/v1\/timeline(\?|$)/, (r) => r.fulfill({ json: {
    before: "", rows: [{ id: "msg_1", kind: "said", at: ago(1), text: "旧备份太占地方，清一清", thread, turn: "ses_1", state: "owner", from: { entry: "web" } }],
    away: { from: ago(20), to: ago(0), done: 3, failed: 1, owner: 1, items: [{ thread, state: "owner", note: "等你批准" }, { thread: { id: "thr_photo", title: "照片备份" }, state: "failed", note: "没做完" }] },
  } }));
};

test.describe("域名入口", () => {
  test.use({ entry: "domain" });

  test("一件等批准、一件没做完，总台、左栏、网页标题、事项页、搜索都写 2", async ({ page }) => {
    await page.clock.install({ time: new Date(NOW) });
    const { layout } = await sample(page);
    await page.goto("/");
    await expect(badge(page)).toHaveText("2");
    await expect(page).toHaveTitle("(2) Alex");
    await counts(page, "等你", 2);
    await capture(page, "home");

    await (await inMenu(page, "事项")).click();
    const lane = group(page, "you"), stopped = group(page, "stuck");
    await expect(page.getByRole("tab", { name: /^要你处理/ })).toHaveText("要你处理2");
    await expect(lane.locator("[data-item]"), "要他定的那件").toHaveCount(1);
    await expect(stopped.locator("[data-item]"), "没做完的接着列，算在上面那个数里").toHaveCount(1);
    await expect(stopped).toContainText("没做完");
    expect(await lane.evaluate((el) => el.nextElementSibling?.getAttribute("data-item-group")), "紧跟在等你下面").toBe("stuck");
    await expect(badge(page)).toHaveText("2");
    await capture(page, "progress");

    await page.keyboard.press("Control+k");
    await expect(page.locator("[cmdk-group-heading]").filter({ visible: true }).first()).toHaveText("等你 · 2");
    await capture(page, "search");
    await page.keyboard.press("Escape");

    // 左栏收着的时候，数在打开它的按钮上，别的页也一样。
    const opener = page.getByRole("button", { name: "打开左侧栏，等你 2 件" });
    await page.keyboard.press("Control+b");
    await expect(opener).toBeVisible();
    expect(await opener.evaluate((el) => getComputedStyle(el, "::after").content)).toBe('"2"');
    await page.goto("/");
    await expect(opener.locator("[data-owner-count]")).toHaveText("2");
    await still(page);
    await capture(page, "side-away");
    await page.keyboard.press("Control+b");
    await expect(badge(page)).toHaveText("2");

    // 事项收进了「更多」，数就写在「更多」上。
    layout.menu = { order: ["/", "/projects"], more: ["/missions", "/c"], open: false };
    await page.goto("/");
    await expect(page.locator(".look .hm-nav").getByRole("button", { name: /^更多/ }).locator("[data-owner-count]")).toHaveText("2");
  });

  for (const width of [1440, 1066, 390])
    test(width + "px 同一屏上写着「等你」的每一处都是同一个数，没做完的也算", async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.clock.install({ time: new Date(NOW) });
      await sample(page);
      await left(page);
      await page.goto("/");
      const phone = width < 768;
      await expect(page.locator("[data-away]")).toHaveText("你离开的 20 小时：做完 3 件，等你 2 件，其中 1 件没做完");
      await expect(page).toHaveTitle("(2) Alex");
      await expect(badge(page)).toHaveText("2");
      if (phone) await expect(count(page, "needs")).toHaveText("要你处理 2");
      else {
        await counts(page, "等你", 2);
        // 右栏开着写在它头上，收着写在开它的按钮上。
        const turn = page.getByRole("button", { name: "要你处理", exact: true });
        await openBar(page);
        await expect(count(page, "needs")).toHaveText("2");
        await expect(turn.locator(".hm-count")).toBeHidden();
        expect(await panel(page).locator("[data-item-group]:is([data-item-group=you], [data-item-group=stuck], [data-item-group=review]) [data-count]").allTextContents(), "几组加起来就是它").toEqual(["1", "1"]);
        await turn.click();
        await expect(turn).toHaveText("2");
      }
      await still(page);
      await capture(page, "same");
      // 不认得的地方也算：屏幕上凡是写着「等你 几」「要你处理 几」的，一个别的数都没有。右栏收着，里面分组的数不在屏幕上。
      const said = await page.evaluate(() => [...document.querySelectorAll("[data-item-group]")].reduce((all, el) => all.replace(el.innerText, ""), document.body.innerText));
      expect([...new Set([...said.matchAll(/(?:等你|要你处理)\s*·?\s*(\d+)/g)].map((m) => m[1]))]).toEqual(["2"]);
    });

  for (const width of [1440, 390])
    test(width + "px 没做完的那件，在总台和事项页都能接着做、先放着", async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.clock.install({ time: new Date(NOW) });
      await sample(page);
      const acts = async (root) => { for (const act of ["接着做", "先放着"]) await expect(root.getByRole("button", { name: act })).toHaveCount(1); };
      await page.goto("/");
      await openBar(page);
      await unfoldHere(page, "照片备份");
      await acts(panel(page));
      await expect(here(page, "照片备份").locator("[data-state]")).toHaveAttribute("data-state", "stuck");
      await still(page);
      await capture(page, "home");
      await openItem(page, "照片备份", { view: "mine", state: "stuck" });
      await acts(nextStep(page));
    });

  test("等你的不都有对话：左栏的数照全部的写，列不出来的说在事项里", async ({ page }) => {
    await page.clock.install({ time: new Date(NOW) });
    await sample(page, { owner: [
      { approval_id: "apr_2", thread_id: "thr_read", title: "阅读小站", detail: "等你批准", phase: "approval", since: NOW },
      { mission_id: "mis_1", title: "搬家清单要不要包厨房", detail: "需要决策", phase: "decide", since: NOW },
    ] });
    await page.goto("/");
    await expect(badge(page)).toHaveText("4");
    await counts(page, "等你", 4);
    await only(page, "等你");
    await expect(page.locator('#hm-threads [data-node="thr_read"]'), "一条对话里有两件要批").toHaveAttribute("aria-label", /等你 2$/);
    await expect(page.locator("#hm-threads [data-thread]")).toHaveCount(2);
    const rest = page.locator(".sbb").getByRole("link", { name: "还有 1 件在「事项」里" });
    await capture(page, "elsewhere");
    await rest.click();
    await expect(page).toHaveURL(/\/missions\?at=owner$/);
    await expect(group(page, "you")).toContainText("搬家清单要不要包厨房");
  });
});
