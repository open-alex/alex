import { test, expect, capture } from "./fixture.js";
import { frames, NOW, sample, still, thread, threads } from "./sidebar.js";

// 顶上的标签：总台固定在最前，每条打开的对话一格，菜单里的页共用一格。选中的是哪个只看地址。
const strip = (page) => page.getByRole("tablist", { name: "打开着的" });
const tabs = (page) => strip(page).getByRole("tab");
const tab = (page, name) => strip(page).getByRole("tab", { name, exact: true });
const names = (page) => strip(page).locator(".tt").allTextContents();
const chosen = (page) => strip(page).getByRole("tab", { selected: true });
const row = (page, name) => page.getByRole("tree", { name: "对话" }).locator("[data-thread]").filter({ hasText: name });
const nav = (page, name) => page.getByRole("navigation", { name: "页面", exact: true }).getByRole("link", { name, exact: true });
/** 选中的那一格整个露在外面，没有被总台、被右上角压着。 */
const inSight = (page) => expect.poll(() => page.evaluate(() => {
  const at = (s) => document.querySelector(s).getBoundingClientRect();
  const on = at(".tab[aria-selected=true]"), home = at(".tab[data-tid=home]"), bar = at(".topbar");
  return [on.left >= home.right - 1, on.right <= bar.left + 1];
})).toEqual([true, true]);
const many = Array.from({ length: 14 }, (_, i) => thread("n" + i, "第 " + (i + 1) + " 件要紧的事", "codex", "工作", 0, "08:" + (50 - i)));

for (const [width, entry] of [[1440, "domain"], [1066, "local"]])
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry, viewport: { width, height: 900 } });

    test(width + "px 开十二个还看得见选中的，关一个落到旁边，刷新后都在，前进后退对得上", async ({ page }) => {
      await page.clock.install({ time: new Date(NOW) });
      await sample(page, { rows: [...many, ...threads], layout: { tree: { by: "device", shut: {} } } });
      await page.goto("/");
      await expect(tabs(page)).toHaveCount(1);
      await expect(tab(page, "总台").getByRole("button"), "总台关不掉").toHaveCount(0);
      const place = await tab(page, "总台").boundingBox();
      const more = page.getByRole("treeitem", { name: /^还有 \d+ 条$/ });
      while (await more.count()) await more.first().click();
      for (let i = 0; i < 12; i++) {
        await row(page, `第 ${i + 1} 件要紧的事`).filter({ hasText: new RegExp(`第 ${i + 1} 件`) }).click();
        await expect(chosen(page)).toHaveAttribute("title", `第 ${i + 1} 件要紧的事`);
        await inSight(page);
      }
      await expect(tabs(page)).toHaveCount(13);
      expect(await strip(page).evaluate((el) => el.scrollWidth - el.clientWidth), "放不下了，横着滚").toBeGreaterThan(0);
      expect(await tab(page, "总台").boundingBox(), "总台一直在原地").toEqual(place);
      expect(await strip(page).locator("img").count(), "写着是谁做的").toBe(12);
      await still(page);
      await capture(page, "twelve");

      for (const [key, name] of [["goBack", 11], ["goBack", 10], ["goForward", 11]]) {
        await page[key]();
        await expect(chosen(page)).toHaveAttribute("title", `第 ${name} 件要紧的事`);
        await inSight(page);
      }
      await tab(page, "第 11 件要紧的事").getByRole("button", { name: "关闭 第 11 件要紧的事" }).click();
      await expect(chosen(page), "关的是正看着的，落到右边那个").toHaveAttribute("title", "第 12 件要紧的事");
      await expect(page).toHaveURL(/\/c\/thr_n11$/);
      await chosen(page).getByRole("button").click();
      await expect(chosen(page), "右边没有了就落到左边").toHaveAttribute("title", "第 10 件要紧的事");
      await tab(page, "第 3 件要紧的事").click({ button: "middle" });
      await expect(chosen(page), "关别的，正看着的不动").toHaveAttribute("title", "第 10 件要紧的事");
      const left = await names(page);
      expect(left).toHaveLength(10);
      await page.reload();
      await expect(chosen(page)).toHaveAttribute("title", "第 10 件要紧的事");
      await expect.poll(() => names(page), "刷新后都在").toEqual(left);
      await inSight(page);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    });
  });

test("菜单里的页共用一格，换页时换名字，回来还停在那一页", async ({ page, site }) => {
  await sample(page);
  await page.goto("/progress");
  await expect.poll(() => names(page)).toEqual(["总台", "事项"]);
  await nav(page, "项目").click();
  await expect.poll(() => names(page)).toEqual(["总台", "项目"]);
  await row(page, "搬家清单").click();
  await expect.poll(() => names(page)).toEqual(["总台", "项目", "搬家清单"]);
  await page.goto("/settings?section=models");
  await expect(chosen(page)).toHaveAttribute("title", "设置");
  await tab(page, "搬家清单").click();
  await expect(page).toHaveURL(/\/c\/thr_move$/);
  await tab(page, "设置").click();
  await expect(page, "记着停在哪一栏").toHaveURL(/\/settings\?section=models$/);
  await tab(page, "设置").getByRole("button", { name: "关闭 设置" }).click();
  await expect(page).toHaveURL(/\/c\/thr_move$/);
  await tab(page, "搬家清单").getByRole("button").click();
  await expect(page, "都关完就是总台").toHaveURL(site.url + "/");
  // 键盘：左右换，Delete 关掉。
  await row(page, "搬家清单").click();
  await row(page, "阳台浇水提醒").click();
  await chosen(page).focus();
  await page.keyboard.press("ArrowLeft");
  await expect(tab(page, "搬家清单")).toBeFocused();
  await expect(page).toHaveURL(/\/c\/thr_move$/);
  await page.keyboard.press("Delete");
  await expect.poll(() => names(page)).toEqual(["总台", "阳台浇水提醒"]);
  await capture(page, "pages");
});

test("先变窄再横着滚，四个字的名字不截断", async ({ page }) => {
  await page.clock.install({ time: new Date(NOW) });
  await sample(page);
  await page.goto("/");
  const width = async (name) => (await tab(page, name).boundingBox()).width;
  await row(page, "搬家清单").click();
  const wide = await width("搬家清单");
  for (const name of ["阳台浇水提醒", "照片备份", "菜谱整理", "周报模板", "值班手册", "每周书单"]) await row(page, name).click();
  await still(page);
  await expect(tabs(page)).toHaveCount(8);
  expect(await width("搬家清单")).toBeLessThanOrEqual(wide);
  expect(await strip(page).locator(".tt").evaluateAll((all) => all.filter((el) => el.textContent.length <= 4 && el.scrollWidth > el.clientWidth + 1).map((el) => el.textContent))).toEqual([]);
  await inSight(page);
  await capture(page, "eight");
});

test("选中的标签和正文连成一片，左栏收起后正文到窗口左边", async ({ page }) => {
  await sample(page);
  await page.goto("/");
  await row(page, "搬家清单").click();
  await still(page);
  const join = () => page.evaluate(() => {
    const on = document.querySelector(".tab[aria-selected=true]"), main = document.querySelector("main");
    return [getComputedStyle(on).backgroundColor, Math.round(on.getBoundingClientRect().bottom - main.getBoundingClientRect().top), Math.round(main.getBoundingClientRect().left)];
  });
  const [paper, gap, left] = await join();
  expect(gap).toBe(0);
  expect(left).toBe(304);
  expect(paper).not.toBe("rgba(0, 0, 0, 0)");
  const slid = await frames(page, "main", "x", () => page.keyboard.press("ControlOrMeta+b"));
  expect(slid.at(-1)).toBe(0);
  await expect(page.getByRole("tree", { name: "对话" })).not.toBeInViewport();
  await capture(page, "left-off");
  await page.reload();
  expect((await join())[2], "收着也记得").toBe(0);
  await page.getByRole("button", { name: "打开左侧栏" }).click();
  await expect.poll(async () => (await join())[2]).toBe(304);
});

test.describe("手机", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  test("390px 没有标签栏，各页都没有横向滚动", async ({ page }) => {
    await sample(page);
    for (const path of ["/", "/progress", "/c", "/c/thr_move", "/projects", "/automations", "/repositories", "/nodes", "/knowledge", "/settings", "/channels", "/profiles", "/models", "/telemetry"]) {
      await page.goto(path);
      await expect(page.locator("main")).toBeVisible();
      await expect(strip(page)).toHaveCount(0);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), path).toBeLessThanOrEqual(0);
    }
  });
});

// 旧地址：收藏的、发给别人的都还能打开，落在写着这个的页面上。
test.describe("旧地址", () => {
  test.use({ entry: "domain" });
  // 地址，菜单上亮的那一项，标签上写的，页面自己的标题
  const pages = [["/progress", "事项", "事项", "事项"], ["/missions", "事项", "事项", "事项"], ["/c", "对话", "对话", "新对话"], ["/projects", "项目", "项目", "项目"], ["/automations", "自动化", "自动化", "自动化与渠道"], ["/repositories", "仓库", "仓库", "仓库"],
    ["/nodes", "设备", "设备", "设备"], ["/knowledge", "知识库", "知识库", "知识库"], ["/settings", "设置", "设置", "设置"], ["/channels", "设置", "渠道", "渠道"], ["/profiles", "设置", "Profile", "Profile"], ["/models", "设置", "模型", "模型与执行器"], ["/telemetry", "设置", "可观测", "可观测与用量"]];
  for (const width of [1440, 1066])
    test(width + "px 都落在自己那一页，菜单上亮的、标签上写的对得上", async ({ page }) => {
      test.setTimeout(60_000);
      await page.setViewportSize({ width, height: 900 });
      for (const [path, lit, name, title] of pages) {
        await page.goto(path);
        await expect(chosen(page), path).toHaveAttribute("title", name);
        await expect(page.getByRole("navigation", { name: "页面", exact: true }).locator("[aria-current=page]"), path).toHaveText(new RegExp("^" + lit));
        await expect(page.locator("main h1"), path).toHaveText(title);
        await expect(page).toHaveURL(new RegExp(path));
        expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth), path).toBeLessThanOrEqual(0);
      }
    });
});
