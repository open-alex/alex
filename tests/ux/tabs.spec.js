import { test, expect, capture } from "./fixture.js";
import { showAll, frames, NOW, sample, still, thread, threads } from "./sidebar.js";

// 对话顶上的标签：每条打开的对话一格，新对话一格。总台和菜单里的页不占标签，它们在左栏里。选中的是哪个只看地址。用起来和 Chrome 的一样。
const strip = (page) => page.getByRole("tablist", { name: "打开着的" });
const tabs = (page) => strip(page).getByRole("tab");
const tab = (page, name) => strip(page).getByRole("tab", { name, exact: true });
const names = (page) => strip(page).locator(".tt").allTextContents();
const chosen = (page) => strip(page).getByRole("tab", { selected: true });
const row = (page, name) => page.getByRole("tree", { name: "对话" }).locator("[data-thread]").filter({ hasText: name });
/** 左栏里双击，开出来就留着；点一下只是看一眼，下一条会用它那一格。 */
const open = (page, name) => row(page, name).dblclick();
const group = (page, name) => strip(page).getByRole("button", { name: new RegExp(`^项目「${name}」`) });
const pick = async (page, from, name) => {
  await tab(page, from).click({ button: "right" });
  await page.getByRole("menuitem", { name, exact: true }).click();
  await expect(page.getByRole("menu", { name: "标签" })).toHaveCount(0);
};
const nav = (page, name) => page.getByRole("navigation", { name: "页面", exact: true }).getByRole("link", { name, exact: true });
/** 选中的那一格整个露在外面，没有被左边切掉、被右上角压着。 */
const inSight = (page) => expect.poll(() => page.evaluate(() => {
  const at = (s) => document.querySelector(s).getBoundingClientRect();
  const on = at(".tab[aria-selected=true]"), all = at(".strip"), bar = at(".topbar");
  return [on.left >= all.left - 1, on.right <= bar.left + 1];
})).toEqual([true, true]);
const many = Array.from({ length: 14 }, (_, i) => thread("n" + i, "第 " + (i + 1) + " 件要紧的事", "codex", "工作", 0, "08:" + (50 - i)));

for (const [width, entry] of [[1440, "domain"], [1066, "local"]])
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry, viewport: { width, height: 900 } });

    test(width + "px 开十二个还看得见选中的，关一个落到旁边，刷新后都在，前进后退对得上", async ({ page }) => {
      await page.clock.install({ time: new Date(NOW) });
      await sample(page, { rows: [...many, ...threads], layout: { tree: { by: "device", shut: {} } } });
      await page.goto("/");
      await showAll(page);
      await expect(strip(page), "总台上没有标签").toHaveCount(0);
      const more = page.getByRole("treeitem", { name: /^还有 \d+ 条$/ });
      while (await more.count()) await more.first().click();
      for (let i = 0; i < 12; i++) {
        await row(page, `第 ${i + 1} 件要紧的事`).filter({ hasText: new RegExp(`第 ${i + 1} 件`) }).dblclick();
        await expect(chosen(page)).toHaveAttribute("title", `第 ${i + 1} 件要紧的事`);
        await inSight(page);
      }
      await expect(tabs(page)).toHaveCount(12);
      expect(await strip(page).evaluate((el) => el.scrollWidth - el.clientWidth), "放不下了，横着滚").toBeGreaterThan(0);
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
      expect(left).toHaveLength(9);
      await page.reload();
      await expect(chosen(page)).toHaveAttribute("title", "第 10 件要紧的事");
      await expect.poll(() => names(page), "刷新后都在").toEqual(left);
      await inSight(page);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    });
  });

test("总台和菜单里的页不占标签，从那边回来，开着的对话还在；都关完就是总台", async ({ page, site }) => {
  await sample(page);
  await page.goto("/settings?section=models");
  await showAll(page);
  await expect(strip(page)).toHaveCount(0);
  await open(page, "搬家清单");
  await expect.poll(() => names(page)).toEqual(["搬家清单"]);
  await nav(page, "项目").click();
  await expect(page.locator("main h1")).toHaveText("项目");
  await expect(strip(page)).toHaveCount(0);
  await page.goBack();
  await expect(chosen(page)).toHaveAttribute("title", "搬家清单");
  await expect.poll(() => names(page)).toEqual(["搬家清单"]);
  await nav(page, "总台").click();
  await expect(page).toHaveURL(site.url + "/");
  await expect(strip(page)).toHaveCount(0);
  await open(page, "搬家清单");
  await tab(page, "搬家清单").getByRole("button").click();
  await expect(page, "都关完就是总台").toHaveURL(site.url + "/");
  // 键盘：左右换，Delete 关掉。
  await open(page, "搬家清单");
  await open(page, "阳台浇水提醒");
  await chosen(page).focus();
  await page.keyboard.press("ArrowLeft");
  await expect(tab(page, "搬家清单")).toBeFocused();
  await expect(page).toHaveURL(/\/c\/thr_move$/);
  await page.keyboard.press("Delete");
  await expect.poll(() => names(page)).toEqual(["阳台浇水提醒"]);
  await capture(page, "pages");
});

test("先变窄再横着滚，四个字的名字不截断", async ({ page }) => {
  await page.clock.install({ time: new Date(NOW) });
  await sample(page);
  await page.goto("/");
  await showAll(page);
  const width = async (name) => (await tab(page, name).boundingBox()).width;
  await open(page, "搬家清单");
  await still(page);
  const wide = await width("搬家清单");
  for (const name of ["阳台浇水提醒", "照片备份", "菜谱整理", "周报模板", "值班手册", "每周书单"]) await open(page, name);
  await still(page);
  await expect(tabs(page)).toHaveCount(7);
  expect(await width("搬家清单")).toBeLessThanOrEqual(wide);
  expect(await strip(page).locator(".tt").evaluateAll((all) => all.filter((el) => el.textContent.length <= 4 && el.scrollWidth > el.clientWidth + 1).map((el) => el.textContent))).toEqual([]);
  await inSight(page);
  await capture(page, "eight");
});

test("选中的标签填了底色，左栏收起后内容到窗口左边", async ({ page }) => {
  await sample(page);
  await page.goto("/");
  await showAll(page);
  await open(page, "搬家清单");
  await still(page);
  const join = () => page.evaluate(() => {
    const on = document.querySelector(".tab[aria-selected=true]"), main = document.querySelector("main");
    return [getComputedStyle(on.querySelector(".tab-content")).backgroundColor, Math.round(on.getBoundingClientRect().bottom - main.getBoundingClientRect().top), Math.round(main.getBoundingClientRect().left)];
  });
  const [paper, gap, left] = await join();
  expect(gap, "标签下面到正文留 8").toBe(-8);
  expect(left).toBe(256);
  expect(paper).not.toBe("rgba(0, 0, 0, 0)");
  const slid = await frames(page, "main", "x", () => page.keyboard.press("ControlOrMeta+b"));
  expect(slid.at(-1), "收起来以后内容贴着窗口").toBe(0);
  await expect(page.getByRole("tree", { name: "对话" })).not.toBeInViewport();
  await capture(page, "left-off");
  await page.reload();
  await expect(chosen(page)).toBeVisible();
  expect((await join())[2], "收着也记得").toBe(0);
  await page.getByRole("button", { name: "打开左侧栏" }).click();
  await expect.poll(async () => (await join())[2]).toBe(256);
});

test("一样宽、叉一直在，加号挨着最后一个，开的新对话自己占一格", async ({ page }) => {
  await page.clock.install({ time: new Date(NOW) });
  await sample(page);
  await page.goto("/");
  await showAll(page);
  for (const name of ["周报模板", "搬家清单", "阳台浇水提醒"]) await open(page, name);
  await page.mouse.move(700, 600);
  await still(page);
  const boxes = await strip(page).locator(".tab").evaluateAll((all) => all.map((el) => [el.offsetWidth, getComputedStyle(el.querySelector(".x")).opacity > 0.5]));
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
  await expect(page.locator("main .composer-editor [role=textbox]")).toBeFocused();
  expect(await names(page), "开着的都还在").toEqual(["周报模板", "搬家清单", "阳台浇水提醒", "新对话"]);
  await tab(page, "搬家清单").click();
  await tab(page, "新对话").click();
  await open(page, "照片备份");
  await expect.poll(() => names(page), "从新对话去了一条，就用那一格").toEqual(["周报模板", "搬家清单", "阳台浇水提醒", "照片备份"]);
});

test("拖着排，别的当场让开，排到哪儿刷新后还在；Esc 放回去，拖过头就排在最前", async ({ page }) => {
  await sample(page);
  await page.goto("/");
  await showAll(page);
  for (const name of ["搬家清单", "阳台浇水提醒", "照片备份"]) await open(page, name);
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
  expect(await names(page)).toEqual(["搬家清单", "阳台浇水提醒", "照片备份"]);
  await still(page);
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(100, y, { steps: 15 });
  await expect.poll(async () => (await middle("搬家清单"))[0]).toBeCloseTo(first + 220, 0);
  await page.mouse.up();
  const now = ["照片备份", "搬家清单", "阳台浇水提醒"];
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
  await expect.poll(() => names(page), "键盘也能挪").toEqual(["照片备份", "阳台浇水提醒", "搬家清单"]);
});

test("连着关几个，下一个叉就在手底下，指针离开才变宽", async ({ page }) => {
  await page.clock.install({ time: new Date(NOW) });
  await sample(page);
  await page.goto("/");
  await showAll(page);
  for (const name of ["搬家清单", "阳台浇水提醒", "照片备份", "菜谱整理", "周报模板", "值班手册"]) await open(page, name);
  await tab(page, "搬家清单").click();
  // 选中的那格还在变宽、旁边的还在滑过来时，量到的位置和点下去的地方都不算数。
  const button = chosen(page).getByRole("button");
  let seen = "";
  await expect.poll(async () => { const was = seen; seen = JSON.stringify(await button.boundingBox()); return seen === was; }, { intervals: [120] }).toBe(true);
  const cross = await button.boundingBox(), at = [cross.x + cross.width / 2, cross.y + cross.height / 2];
  const under = () => page.evaluate(([x, y]) => document.elementFromPoint(x, y)?.closest("button")?.getAttribute("aria-label") ?? "", at);
  for (const left of [5, 4, 3]) {
    await expect.poll(async () => await under() === `关闭 ${(await chosen(page).getAttribute("title")).split("\n")[0]}`, "下一个叉就在手底下").toBe(true);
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
  await showAll(page);
  for (const name of ["搬家清单", "阳台浇水提醒", "照片备份"]) await open(page, name);
  await page.getByRole("button", { name: "查找标签" }).click();
  const box = page.getByRole("dialog", { name: "打开着的" });
  await expect(box.getByRole("radio")).toHaveCount(3);
  await expect(box.getByRole("radio", { checked: true })).toHaveText("照片备份");
  await capture(page, "find");
  await box.getByPlaceholder("按名字找").fill("浇水");
  await expect(box.getByRole("radio")).toHaveCount(1);
  await page.keyboard.press("Enter");
  await expect(box).toHaveCount(0);
  await expect(chosen(page)).toHaveAttribute("title", "阳台浇水提醒");
});

test("左栏点一下只占一格临时的，下一次点击替换它；双击、拖过、在里面说了话就留下来", async ({ page }) => {
  await sample(page, { layout: { tree: { by: "device", shut: {} } } });
  await page.goto("/");
  await showAll(page);
  const italic = (name) => tab(page, name).locator(".tt").evaluate((el) => getComputedStyle(el).fontStyle);
  await row(page, "搬家清单").click();
  await expect.poll(() => names(page)).toEqual(["搬家清单"]);
  expect(await italic("搬家清单")).toBe("italic");
  await still(page);
  const widths = page.evaluate(() => new Promise((done) => {
    const seen = new Set(), until = performance.now() + 900;
    const look = () => {
      seen.add(document.querySelector(".strip").lastElementChild.offsetWidth);
      if (performance.now() < until) requestAnimationFrame(look);
      else done([...seen]);
    };
    look();
  }));
  await row(page, "周报模板").click();
  await expect.poll(() => names(page), "用同一格").toEqual(["周报模板"]);
  expect(await widths, "换的时候那一格不缩不长").toEqual([220]);
  await capture(page, "glance");
  await tab(page, "周报模板").dblclick();
  await expect.poll(() => italic("周报模板")).toBe("normal");
  await row(page, "搬家清单").click();
  await row(page, "旧账本导入").click();
  await expect.poll(() => names(page), "留下的不动，临时的换掉").toEqual(["周报模板", "旧账本导入"]);
  await page.reload();
  await showAll(page);
  await expect.poll(() => italic("旧账本导入"), "刷新后还是临时的").toBe("italic");
  const box = await tab(page, "旧账本导入").boundingBox(), y = box.y + box.height / 2;
  await page.mouse.move(box.x + 60, y);
  await page.mouse.down();
  await page.mouse.move(box.x - 200, y, { steps: 10 });
  await page.mouse.up();
  await expect.poll(() => names(page)).toEqual(["旧账本导入", "周报模板"]);
  expect(await italic("旧账本导入"), "拖过就留下").toBe("normal");
  await open(page, "搬家清单");
  expect(await italic("搬家清单"), "左栏里双击也留下").toBe("normal");
  await page.goBack();
  await expect(chosen(page), "双击只多记一步").toHaveAttribute("title", "旧账本导入");
});

test("临时的那一格，在里面说了话就留下来", async ({ page }) => {
  await page.goto("/c");
  await showAll(page);
  const composer = page.locator("main .composer-editor [role=textbox]:visible");
  await composer.fill("记一下周末要买的东西");
  await page.getByRole("button", { name: "发送消息", exact: true }).click();
  await expect(page).toHaveURL(/\/c\/thr_/);
  const id = page.url().split("/").at(-1), at = strip(page).locator(`[data-key="${id}"]`);
  await expect(at, "自己开的对话不是临时的").not.toHaveAttribute("data-glance");
  await at.locator(".x").click();
  await expect(strip(page), "关完就回到总台").toHaveCount(0);
  await page.locator(`#hm-threads [data-thread="${id}"]`).click();
  await expect(at).toHaveAttribute("data-glance");
  await composer.fill("再加一样牛奶");
  await page.getByRole("button", { name: /^(发送消息|排队发送)/ }).first().click();
  await expect(at).not.toHaveAttribute("data-glance");
});

test.describe("右键", () => {
  test.use({ entry: "domain" });
  test("关其他、左侧、右侧、做完且看过的，撤销按原来的位置放回去", async ({ page }) => {
    await page.clock.install({ time: new Date(NOW) });
    await sample(page, { layout: { tree: { by: "device", shut: {} } } });
    await page.goto("/");
    await showAll(page);
    const five = ["周报模板", "旧账本导入", "每周书单", "写三封回信草稿", "搬家清单"], all = five;
    for (const name of five) await open(page, name);
    await expect.poll(() => names(page)).toEqual(all);
    await tab(page, "每周书单").click({ button: "right" });
    await expect(chosen(page), "右键不换页").toHaveAttribute("title", "搬家清单");
    await still(page);
    await capture(page, "menu");
    await page.keyboard.press("Escape");
    await pick(page, "每周书单", "关闭右侧全部");
    await expect.poll(() => names(page)).toEqual(all.slice(0, 3));
    await expect(chosen(page), "正看着的关了，落到最近的").toHaveAttribute("title", /^每周书单/);
    await pick(page, "每周书单", "撤销关闭");
    await expect.poll(() => names(page)).toEqual(all);
    await expect(chosen(page), "回到当时看着的").toHaveAttribute("title", "搬家清单");
    await pick(page, "每周书单", "关闭左侧全部");
    await expect.poll(() => names(page)).toEqual([...five.slice(2)]);
    await page.reload();
    await pick(page, "每周书单", "撤销关闭");
    await expect.poll(() => names(page), "刷新后也撤得回").toEqual(all);
    await pick(page, "旧账本导入", "关闭其他");
    await expect.poll(() => names(page)).toEqual(["旧账本导入"]);
    await expect(chosen(page)).toHaveAttribute("title", "旧账本导入");
    await page.getByRole("button", { name: "撤销", exact: true }).click();
    await expect.poll(() => names(page), "提示里也能撤").toEqual(all);
    // 有新回复的、在跑的、正看着的都留着。
    await pick(page, "周报模板", "关闭做完且看过的");
    await expect.poll(() => names(page)).toEqual(["每周书单", "写三封回信草稿", "搬家清单"]);
    await tab(page, "每周书单").click({ button: "right" });
    await expect(page.getByRole("menuitem", { name: "关闭左侧全部", exact: true }), "最前面那个左边没有").toHaveAttribute("aria-disabled", "true");
  });
});

for (const colorScheme of ["light", "dark"])
  test("同一个项目两个以上成一组，新开的排在组末尾，收起、刷新、整组拖都对 " + colorScheme, async ({ page }) => {
    await page.clock.install({ time: new Date(NOW) });
    await page.emulateMedia({ colorScheme });
    await sample(page, { layout: { tree: { by: "device", shut: {} } } });
    await page.goto("/");
    await showAll(page);
    await open(page, "搬家清单");
    await open(page, "周报模板");
    await expect(group(page, "家里"), "只有一个不成组").toHaveCount(0);
    await open(page, "阳台浇水提醒");
    await expect(group(page, "家里")).toHaveAttribute("aria-expanded", "true");
    await open(page, "旧账本导入");
    await open(page, "照片备份");
    await open(page, "每周书单");
    await expect.poll(() => names(page)).toEqual(["搬家清单", "阳台浇水提醒", "照片备份", "周报模板", "旧账本导入", "每周书单"]);
    await open(page, "写三封回信草稿");
    await tab(page, "周报模板").click();
    await still(page);
    for (const [name, sign] of [["照片备份", "failed"], ["每周书单", "fresh"], ["写三封回信草稿", "running"]]) await expect(tab(page, name)).toHaveAttribute("data-sign", sign);
    await page.mouse.move(700, 600);
    await capture(page, "groups-" + colorScheme);
    const slid = await frames(page, `.tab[data-key="thr_week"]`, "x", () => group(page, "家里").click());
    expect(slid.length, "收起来是滑过去的").toBeGreaterThan(4);
    await still(page);
    for (const name of ["搬家清单", "阳台浇水提醒", "照片备份"]) await expect(tab(page, name)).toHaveCount(0);
    await expect(group(page, "家里")).toHaveText(/家里\s*3/);
    await page.mouse.move(700, 600);
    await capture(page, "folded-" + colorScheme);
    await page.reload();
    await showAll(page);
    await expect(group(page, "家里"), "刷新后还收着").toHaveAttribute("aria-expanded", "false");
    await row(page, "阳台浇水提醒").click();
    await expect(chosen(page), "收着的组里，正看着的露出来").toHaveAttribute("title", "阳台浇水提醒");
    await expect(tab(page, "搬家清单")).toHaveCount(0);
    await tab(page, "周报模板").click();
    await expect(tab(page, "阳台浇水提醒")).toHaveCount(0);
    // 收着的整组拖到周报模板后面，松手不算点了它。
    await still(page);
    const from = await group(page, "家里").boundingBox(), to = await tab(page, "周报模板").boundingBox(), y = from.y + from.height / 2;
    await page.mouse.move(from.x + 20, y);
    await page.mouse.down();
    await page.mouse.move(to.x + to.width - 10, y, { steps: 12 });
    await page.mouse.up();
    await expect(group(page, "家里")).toHaveAttribute("aria-expanded", "false");
    await group(page, "家里").click();
    await expect.poll(() => names(page)).toEqual(["周报模板", "搬家清单", "阳台浇水提醒", "照片备份", "旧账本导入", "每周书单", "写三封回信草稿"]);
    await expect(tab(page, "照片备份")).toBeVisible();
    // 关到只剩一个，组就散了。
    await still(page);
    await tab(page, "搬家清单").click({ button: "middle" });
    await tab(page, "阳台浇水提醒").click({ button: "middle" });
    await expect(group(page, "家里")).toHaveCount(0);
  });

test.describe("手机", () => {
  test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
  test("390px 没有标签栏，各页都没有横向滚动", async ({ page }) => {
    test.setTimeout(60_000);
    await sample(page);
    for (const path of ["/", "/progress", "/c", "/c/thr_move", "/projects", "/automations", "/repositories", "/nodes", "/knowledge", "/settings", "/channels", "/profiles", "/models", "/health", "/health?view=use", "/health?view=day"]) {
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
  const pages = [["/progress", "事项", "事项", "事项", "/missions$"], ["/results", "事项", "事项", "事项", "/missions\\?view=all$"], ["/missions", "事项", "事项", "事项"], ["/c", "", "新对话", "新对话"], ["/projects", "项目", "项目", "项目"], ["/automations", "自动化", "自动化", "自动化"], ["/repositories", "设备", "设备", "设备", "/nodes[?]view=repo$"],
    ["/nodes", "设备", "设备", "设备"], ["/knowledge", "知识库", "知识库", "知识库"], ["/settings", "设置", "设置", "设置"], ["/channels", "设置", "设置", "设置", "/settings\\?section=feishu$"], ["/profiles", "设置", "设置", "设置", "/settings\\?section=bots$"], ["/models", "设置", "设置", "设置", "/settings\\?section=tiers$"], ["/health", "运行", "运行", "运行"], ["/telemetry", "运行", "运行", "运行", "/health\\?view=use$"]];
  for (const width of [1440, 1066])
    test(width + "px 都落在自己那一页，菜单上亮的对得上", async ({ page }) => {
      test.setTimeout(60_000);
      await page.setViewportSize({ width, height: 900 });
      for (const [path, lit, name, title, lands = path] of pages) {
        await page.goto(path);
        if (path === "/c") await expect(chosen(page), path).toHaveAttribute("title", name);
        else await expect(strip(page), path).toHaveCount(0);
        const on = page.getByRole("navigation", { name: "页面", exact: true }).locator("[aria-current=page]");
        // 设置不在菜单里，亮的是左下角的齿轮。
        if (lit === "设置") await expect(page.locator(".sb-dock").getByRole("link", { name: lit, exact: true }), path).toHaveAttribute("aria-current", "page");
        else if (lit) await expect(on, path).toHaveText(new RegExp("^" + lit));
        else await expect(on, path + "：对话不在菜单里，亮的是标签").toHaveCount(0);
        await expect(page.locator("main h1"), path).toHaveText(title);
        await expect(page).toHaveURL(new RegExp(lands));
        expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth), path).toBeLessThanOrEqual(0);
      }
    });
});

test.describe("并进设置的旧地址", () => {
  test.use({ entry: "domain" });
  test("模型、渠道和机器人档案的旧地址打开对应的那一项，带着的参数还在", async ({ page }) => {
    for (const [path, section, tab] of [["/models", "tiers", "默认与档位"], ["/channels", "feishu", "连接"], ["/profiles", "bots", "机器人档案"]]) {
      await page.goto(path + "?from=card");
      await expect(page.locator("main").getByRole("tab", { name: tab, exact: true })).toHaveAttribute("aria-selected", "true");
      const at = new URL(page.url());
      expect([at.pathname, at.searchParams.get("section"), at.searchParams.get("from")]).toEqual(["/settings", section, "card"]);
    }
  });
});

test.describe("键盘整理标签", () => {
  test.use({ entry: "domain", reducedMotion: "reduce" });
  test("移动标签、打开菜单，换项目后刷新重分组，保留等你记号", async ({ page }) => {
    await page.clock.install({ time: new Date(NOW) });
    const kept = await sample(page, { layout: { tree: { by: "device", shut: {} } } });
    await page.goto("/");
    await showAll(page);
    for (const name of ["搬家清单", "周报模板"]) await open(page, name);
    await page.getByRole("treeitem", { name: /^阅读小站，等你批准/ }).dblclick();
    const week = tab(page, "周报模板");
    await expect(tab(page, "阅读小站")).toHaveAttribute("data-sign", "wait");
    await week.press("Alt+ArrowLeft");
    await expect.poll(() => names(page)).toEqual(["周报模板", "搬家清单", "阅读小站"]);
    await expect(week).toHaveCSS("transition-duration", "0s");
    await week.press("Alt+ArrowRight");
    await expect.poll(() => names(page)).toEqual(["搬家清单", "周报模板", "阅读小站"]);
    await week.press("Shift+F10");
    await expect(page.getByRole("menu", { name: "标签" })).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(group(page, "家里")).toHaveCount(0);
    const home = kept.rows.find((t) => t.ID === "thr_move").project;
    kept.rows = kept.rows.map((t) => t.ID === "thr_week" ? { ...t, project: home } : t);
    await page.reload();
    await expect(group(page, "家里")).toHaveAccessibleName("项目「家里」，2 个标签");
    await capture(page, "keyboard-regroup");
  });
});
