import { test, expect, capture } from "./fixture.js";
import { frames, NOW, sample, still, thread, threads } from "./sidebar.js";

// 顶上的标签：总台固定在最前，每条打开的对话一格，新对话一格，菜单里的页共用一格。选中的是哪个只看地址。用起来和 Chrome 的一样。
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

test("选中的标签填了底色、整栏高都点得到，左栏收起后正文到窗口左边", async ({ page }) => {
  await sample(page);
  await page.goto("/");
  await row(page, "搬家清单").click();
  await still(page);
  const join = () => page.evaluate(() => {
    const on = document.querySelector(".tab[aria-selected=true]"), main = document.querySelector("main");
    return [getComputedStyle(on.querySelector(".tab-content")).backgroundColor, Math.round(on.getBoundingClientRect().bottom - main.getBoundingClientRect().top), Math.round(main.getBoundingClientRect().left)];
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

test("一样宽、叉一直在，加号挨着最后一个，开的新对话自己占一格", async ({ page }) => {
  await sample(page);
  await page.goto("/settings");
  await row(page, "搬家清单").click();
  await row(page, "阳台浇水提醒").click();
  await page.mouse.move(700, 600);
  await still(page);
  const boxes = await strip(page).locator(".tab:not([data-tid=home])").evaluateAll((all) => all.map((el) => [el.offsetWidth, getComputedStyle(el.querySelector(".x")).opacity > 0.5]));
  expect(boxes).toEqual([[220, true], [220, true], [220, true]]);
  const plus = page.getByRole("button", { name: "新标签", exact: true });
  const last = async () => { const [a, b] = [await tabs(page).last().boundingBox(), await plus.boundingBox()]; return b.x - a.x - a.width; };
  expect(await last()).toBeGreaterThanOrEqual(0);
  expect(await last()).toBeLessThan(8);
  await capture(page, "three");
  await page.emulateMedia({ colorScheme: "dark" });
  await still(page);
  await capture(page, "three-dark");
  await plus.click();
  await expect(page).toHaveURL(/\/c$/);
  await expect(page.locator("main .composer-editor")).toBeFocused();
  expect(await names(page), "设置还在，不被顶掉").toEqual(["总台", "设置", "搬家清单", "阳台浇水提醒", "新对话"]);
  await tab(page, "搬家清单").click();
  await tab(page, "新对话").click();
  await row(page, "照片备份").click();
  await expect.poll(() => names(page), "从新对话去了一条，就用那一格").toEqual(["总台", "设置", "搬家清单", "阳台浇水提醒", "照片备份"]);
});

test("拖着排，别的当场让开，排到哪儿刷新后还在；Esc 放回去，总台前面排不进去", async ({ page }) => {
  await sample(page);
  await page.goto("/");
  for (const name of ["搬家清单", "阳台浇水提醒", "照片备份"]) await row(page, name).click();
  await still(page);
  const middle = async (name) => { const b = await tab(page, name).boundingBox(); return [b.x + b.width / 2, b.y + b.height / 2]; };
  const [x, y] = await middle("照片备份"), [first] = await middle("搬家清单");
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x - 60, y, { steps: 4 });
  await page.mouse.move(first, y, { steps: 12 });
  await expect.poll(async () => (await middle("搬家清单"))[0], "让开一格").toBeCloseTo(first + 220, 0);
  await capture(page, "dragging");
  await page.keyboard.press("Escape");
  await page.mouse.up();
  expect(await names(page)).toEqual(["总台", "搬家清单", "阳台浇水提醒", "照片备份"]);
  await still(page);
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(100, y, { steps: 15 });
  await expect.poll(async () => (await middle("搬家清单"))[0]).toBeCloseTo(first + 220, 0);
  await page.mouse.up();
  const now = ["总台", "照片备份", "搬家清单", "阳台浇水提醒"];
  await expect.poll(() => names(page)).toEqual(now);
  await expect(page).toHaveURL(/\/c\/thr_photo$/);
  await page.reload();
  await expect.poll(() => names(page)).toEqual(now);
  // 按下就选中。
  await page.mouse.move(...(await middle("搬家清单")));
  await page.mouse.down();
  await expect(chosen(page)).toHaveAttribute("title", "搬家清单");
  await page.mouse.up();
  await page.keyboard.press("Alt+ArrowRight");
  await expect.poll(() => names(page), "键盘也能挪").toEqual(["总台", "照片备份", "阳台浇水提醒", "搬家清单"]);
});

test("连着关几个，下一个叉就在手底下，指针离开才变宽", async ({ page }) => {
  await page.clock.install({ time: new Date(NOW) });
  await sample(page);
  await page.goto("/");
  for (const name of ["搬家清单", "阳台浇水提醒", "照片备份", "菜谱整理", "周报模板", "值班手册"]) await row(page, name).click();
  await tab(page, "搬家清单").click();
  const cross = await chosen(page).getByRole("button").boundingBox(), at = [cross.x + cross.width / 2, cross.y + cross.height / 2];
  for (const left of [6, 5, 4]) {
    await page.mouse.click(...at);
    await expect(tabs(page)).toHaveCount(left);
  }
  const held = (await chosen(page).boundingBox()).width;
  await page.mouse.move(700, 600);
  await expect.poll(async () => (await chosen(page).boundingBox()).width).toBeGreaterThan(held + 20);
});

test("箭头里看全名、按名字找、回车就到", async ({ page }) => {
  await sample(page);
  await page.goto("/");
  for (const name of ["搬家清单", "阳台浇水提醒", "照片备份"]) await row(page, name).click();
  await page.getByRole("button", { name: "查找标签" }).click();
  const box = page.getByRole("dialog", { name: "打开着的" });
  await expect(box.getByRole("radio")).toHaveCount(4);
  await expect(box.getByRole("radio", { checked: true })).toHaveText("照片备份");
  await capture(page, "find");
  await box.getByPlaceholder("按名字找").fill("浇水");
  await expect(box.getByRole("radio")).toHaveCount(1);
  await page.keyboard.press("Enter");
  await expect(box).toHaveCount(0);
  await expect(chosen(page)).toHaveAttribute("title", "阳台浇水提醒");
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
  const pages = [["/progress", "事项", "事项", "事项"], ["/missions", "事项", "事项", "事项"], ["/c", "对话", "新对话", "新对话"], ["/projects", "项目", "项目", "项目"], ["/automations", "自动化", "自动化", "自动化与渠道"], ["/repositories", "仓库", "仓库", "仓库"],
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
