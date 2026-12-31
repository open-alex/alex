import { test, expect, capture, inMenu } from "./fixture.js";
import { bar as work, count as doing, openBar } from "./home.js";
import { NOW, sample, still } from "./sidebar.js";

// 等他的有几件，写着数的地方不止一处。样例里 1 件等批准、1 件没做完，每一处都该是 2。
const filter = (page) => page.getByRole("group", { name: "按状态筛选" }).getByRole("button", { name: /^等你/ });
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
    await expect(filter(page)).toHaveText("等你2");
    await capture(page, "home");

    await (await inMenu(page, "全部进度")).click();
    const lane = page.locator("[data-progress-lane=owner]"), stopped = page.locator("[data-progress-state=outcome_unknown]");
    await expect(lane.getByRole("heading", { level: 2 })).toHaveText("等你2");
    await expect(lane.locator("article"), "要他定的那件").toHaveCount(1);
    await expect(stopped.locator("article"), "没做完的接着列，算在上面那个数里").toHaveCount(1);
    await expect(stopped).toContainText("没做完");
    expect(await lane.evaluate((el) => el.nextElementSibling?.getAttribute("data-progress-state")), "紧跟在等你下面").toBe("outcome_unknown");
    await expect(badge(page)).toHaveText("2");
    await capture(page, "progress");

    await page.keyboard.press("Control+k");
    await expect(page.locator("[cmdk-group-heading]").filter({ visible: true }).first()).toHaveText("等你 · 2");
    await capture(page, "search");
    await page.keyboard.press("Escape");

    // 左栏收着的时候，数写在打开它的按钮上，别的页也看得见。
    await page.keyboard.press("Control+b");
    await expect(page.getByRole("button", { name: "打开左侧栏，等你 2 件" }).locator("[data-owner-count]")).toHaveText("2");
    await still(page);
    await capture(page, "side-away");
    await page.keyboard.press("Control+b");
    await expect(badge(page)).toHaveText("2");

    layout.menu = { order: ["/", "/projects"], more: ["/progress", "/c"], open: false };
    await page.goto("/");
    await expect(page.locator(".look .hm-nav").getByRole("link", { name: "总台", exact: true }).locator("[data-owner-count]")).toHaveText("2");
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
      if (phone) await expect(doing(page, "owner")).toHaveText("等你 2 件");
      else {
        await expect(filter(page)).toHaveText("等你2");
        // 右栏开着写在卡片上，收着写在开它的按钮上。
        const turn = page.getByRole("button", { name: "等你和正在做" });
        if ((await turn.getAttribute("aria-pressed")) === "true") {
          await expect(work(page).filter({ hasText: "等你" })).toHaveText(/^等你\s*2$/);
          await expect(turn.locator(".hm-count")).toBeHidden();
          await turn.click();
        }
        await expect(turn).toHaveText("2");
      }
      await still(page);
      await capture(page, "same");
      // 不认得的地方也算：屏幕上凡是写着「等你 几」的，一个别的数都没有。
      const said = await page.locator("body").innerText();
      expect([...new Set([...said.matchAll(/等你\s*·?\s*(\d+)/g)].map((m) => m[1]))]).toEqual(["2"]);
    });

  for (const width of [1440, 390])
    test(width + "px 没做完的那件，在总台和在对话里都能接着做、先放着", async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.clock.install({ time: new Date(NOW) });
      await sample(page);
      for (const path of ["/", "/c"]) {
        await page.goto(path);
        await openBar(page);
        const panel = page.locator("[data-work-panel]");
        await expect(panel).toContainText("照片备份");
        for (const act of ["接着做", "先放着"]) await expect(panel.getByRole("button", { name: act }), path).toHaveCount(1);
        await still(page);
        await capture(page, path === "/" ? "home" : "talk");
      }
    });

  test("等你的不都有对话：左栏的数照全部的写，列不出来的说在全部进度里", async ({ page }) => {
    await page.clock.install({ time: new Date(NOW) });
    await sample(page, { owner: [
      { approval_id: "apr_2", thread_id: "thr_read", title: "阅读小站", detail: "等你批准", phase: "approval", since: NOW },
      { mission_id: "mis_1", title: "搬家清单要不要包厨房", detail: "需要决策", phase: "decide", since: NOW },
    ] });
    await page.goto("/");
    await expect(badge(page)).toHaveText("4");
    await expect(filter(page)).toHaveText("等你4");
    await filter(page).click();
    await expect(page.locator('#hm-threads [data-node="thr_read"]'), "一条对话里有两件要批").toContainText("等你 2");
    await expect(page.locator("#hm-threads [data-thread]")).toHaveCount(2);
    const rest = page.locator(".sbb").getByRole("link", { name: "还有 1 件在「全部进度」里" });
    await capture(page, "elsewhere");
    await rest.click();
    await expect(page).toHaveURL(/\/progress\?show=owner$/);
    await expect(page.locator("[data-progress-lane=owner]")).toContainText("搬家清单要不要包厨房");
  });
});
