import { test, expect, capture, inMenu } from "./fixture.js";
import { NOW, sample, still } from "./sidebar.js";

// 等他的有几件，写着数的地方不止一处。样例里 1 件等批准、1 件没做完，每一处都该是 2。
const filter = (page) => page.getByRole("group", { name: "按状态筛选" }).getByRole("button", { name: /^等你/ });
const badge = (page) => page.locator("[data-owner-count]:visible");

test.describe("域名入口", () => {
  test.use({ entry: "domain" });

  test("一件等批准、一件没做完，菜单、更多、左栏、网页标题、事项页、搜索都写 2", async ({ page }) => {
    await page.clock.install({ time: new Date(NOW) });
    const { layout } = await sample(page);
    await page.goto("/");
    await expect(badge(page)).toHaveText("2");
    await expect(page).toHaveTitle("(2) Alex");
    await expect(filter(page)).toHaveText("等你2");
    await capture(page, "home");

    await (await inMenu(page, "事项")).click();
    const lane = page.locator("[data-progress-lane=owner]"), stopped = page.locator("[data-progress-state=outcome_unknown]");
    await expect(lane.getByRole("heading")).toHaveText("等你2");
    await expect(lane.locator("article"), "要他定的那件").toHaveCount(1);
    await expect(stopped.locator("summary"), "没做完的单列，算在上面那个数里").toHaveText("已中断 · 结果待核对 · 1");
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
    await expect(page.locator(".look .hm-nav").getByRole("button", { name: "更多", exact: true }).locator("[data-owner-count]")).toHaveText("2");
  });

  test("等你的不都有对话：左栏的数照全部的写，列不出来的说在事项里", async ({ page }) => {
    await page.clock.install({ time: new Date(NOW) });
    await sample(page, { owner: [
      { approval_id: "apr_2", thread_id: "thr_read", title: "阅读小站", detail: "等你批准", phase: "approval", since: NOW },
      { mission_id: "mis_1", title: "搬家清单要不要包厨房", detail: "需要决策", phase: "decide", since: NOW },
    ] });
    await page.goto("/");
    await expect(badge(page)).toHaveText("4");
    await expect(filter(page)).toHaveText("等你4");
    await expect(page.locator('#hm-threads [data-node="thr_read"]'), "一条对话里有两件要批").toContainText("等你 2");
    await filter(page).click();
    await expect(page.locator("#hm-threads [data-thread]")).toHaveCount(2);
    const rest = page.locator(".sbb").getByRole("link", { name: "还有 1 件在「事项」里" });
    await capture(page, "elsewhere");
    await rest.click();
    await expect(page).toHaveURL(/\/progress\?show=owner$/);
    await expect(page.locator("[data-progress-lane=owner]")).toContainText("搬家清单要不要包厨房");
  });
});
