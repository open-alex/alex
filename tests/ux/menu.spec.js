import { test, expect, capture, searchBox } from "./fixture.js";
import { frames, sample, still } from "./sidebar.js";

// 左栏上面的菜单：拖着排、收进「更多」、调整面板。排好的存在 Alex 那里，换一个浏览器也是这样。
const nav = (page) => page.getByRole("navigation", { name: "页面", exact: true });
const more = (page) => nav(page).getByRole("button", { name: /^更多/ });
const line = (page, name) => nav(page).getByRole("link", { name, exact: true });
const panel = (page) => page.getByRole("dialog", { name: "调整菜单" });
const names = (page, part) => nav(page).locator(`[data-l=${part}] .act[href] .act-t`).allTextContents();
const top = async (page) => (await names(page, "top")).join(" "), rest = async (page) => (await names(page, "rest")).join(" ");
const USUAL = "总台 事项 对话 项目 自动化", USUAL_REST = "仓库 设备 知识库 设置";
const middle = async (page, at) => {
  await still(page);
  const { x, y, width, height } = await at.boundingBox();
  return [x + width / 2, y + height / 2];
};
/** 按住 from 拖到 to 那么高，不松手。 */
async function drag(page, from, y) {
  const [x, start] = await middle(page, from);
  await page.mouse.move(x, start);
  await page.mouse.down();
  await page.mouse.move(x, start + Math.sign(y - start) * 10, { steps: 3 });
  await page.mouse.move(x + 6, y, { steps: 10 });
}
const heightOf = async (page, at) => (await middle(page, at))[1];
/** 存好了没有，问 Alex，不看页面。 */
const kept = (request, site) => async () => (await (await request.get(site.hub + "/api/v1/settings/layout")).json()).menu?.order?.join(" ") ?? "";

test.describe("域名入口", () => {
  test.use({ entry: "domain" });

  test("拖着排好的顺序换一个浏览器打开还在，收起来的页也搜得到", async ({ page, browser, site, request, storageState }) => {
    await page.goto("/");
    await expect(line(page, "总台")).toHaveAttribute("aria-current", "page");
    expect(await top(page)).toBe(USUAL);
    expect(await more(page).getAttribute("aria-expanded")).toBe("false");
    const down = await Promise.all([".hm-find", ".hm-nav", ".sb-proj-head", ".sb-dock"].map(async (s) => (await page.locator(".sb " + s).boundingBox()).y));
    expect(down, "从上到下：搜索、菜单、对话、用量").toEqual([...down].sort((a, b) => a - b));

    await drag(page, line(page, "项目"), await heightOf(page, line(page, "事项")) - 4);
    await expect.poll(() => top(page), "别的当场让开").toBe("总台 项目 事项 对话 自动化");
    await capture(page, "dragging");
    await page.mouse.up();
    await page.waitForTimeout(300);
    await expect(page, "松手不当成点了一下").toHaveURL(site.url + "/");
    const other = await browser.newContext({ baseURL: site.url, ignoreHTTPSErrors: true, storageState, locale: "zh-CN", viewport: { width: 1066, height: 900 } });
    try {
      const second = await other.newPage();
      await expect(async () => {
        await second.goto("/");
        await expect(line(second, "总台")).toBeVisible();
        expect(await top(second)).toBe("总台 项目 事项 对话 自动化");
      }).toPass();
      // 那边收起一页，这边不用刷新就跟着。
      await line(second, "自动化").click({ button: "right" });
      await second.getByRole("menuitem", { name: "收进更多" }).click();
      await expect.poll(() => rest(second)).toBe("自动化 " + USUAL_REST);
      await expect.poll(() => top(page), "开着的另一个浏览器跟着变").toBe("总台 项目 事项 对话");
      await capture(second, "other-browser");
    } finally { await other.close(); }

    const search = searchBox(page);
    for (const [word, to] of [["自动化", "/automations"], ["知识库", "/knowledge"], ["可观测", "/telemetry"], ["渠道", "/channels"]]) {
      await page.keyboard.press("ControlOrMeta+k");
      await search.fill(word);
      await page.locator("[cmdk-group]").filter({ has: page.getByText("页面", { exact: true }) }).getByRole("option", { name: word }).click();
      await expect(page).toHaveURL(site.url + to);
      await expect(search).toHaveCount(0);
    }
  });
});

test("拖过更多它自己打开，放进去随后收起；Esc 放回去；总台不会收起来", async ({ page, request, site }) => {
  await page.goto("/");
  const saved = kept(request, site);
  await drag(page, line(page, "自动化"), await heightOf(page, more(page)) + 24);
  await expect(more(page)).toHaveAttribute("aria-expanded", "true");
  await capture(page, "into-more");
  await page.mouse.up();
  await expect(more(page)).toHaveAttribute("aria-expanded", "false");
  expect(await rest(page)).toBe("自动化 " + USUAL_REST);
  await expect.poll(saved).toBe("/ /progress /c /projects");

  await more(page).click();
  await drag(page, line(page, "设备"), await heightOf(page, line(page, "事项")) - 6);
  await expect.poll(() => top(page)).toContain("设备");
  await page.keyboard.press("Escape");
  await expect.poll(() => top(page), "拖到一半按 Esc 放回去").toBe("总台 事项 对话 项目");
  await page.mouse.up();
  expect(await rest(page)).toBe("自动化 " + USUAL_REST);

  await drag(page, line(page, "设备"), await heightOf(page, line(page, "事项")) - 6);
  await page.mouse.up();
  await expect.poll(saved).toContain("/nodes");
  await drag(page, line(page, "总台"), await heightOf(page, line(page, "知识库")));
  await page.mouse.up();
  await expect.poll(() => top(page), "总台能挪，不会进更多").toMatch(/总台$/);
  await expect(more(page), "他自己打开的更多不会合上").toHaveAttribute("aria-expanded", "true");
  await page.reload();
  await expect(more(page), "刷新后还记得是开着的").toHaveAttribute("aria-expanded", "true");
  expect(await top(page)).toMatch(/总台$/);
});

test("键盘、右键和调整面板都能排，恢复默认能撤销", async ({ page }) => {
  await page.goto("/");
  await line(page, "项目").focus();
  await page.keyboard.press("Alt+ArrowUp");
  await expect(line(page, "项目"), "焦点跟着走").toBeFocused();
  expect(await top(page)).toBe("总台 事项 项目 对话 自动化");
  await line(page, "对话").click({ button: "right" });
  await capture(page, "row-menu");
  await page.getByRole("menuitem", { name: "调整菜单" }).click();
  await expect(panel(page)).toBeVisible();
  await expect(panel(page).getByRole("switch")).toHaveCount(9);
  await expect(panel(page).getByRole("switch", { name: "总台 留在菜单里" })).toBeDisabled();
  const shows = (name) => panel(page).getByRole("button", { name }).evaluate((el) => Number(getComputedStyle(el).opacity));
  await page.mouse.move(5, 5);
  await expect.poll(async () => [await shows("总台 上移"), await shows("事项 上移")], "箭头平时都不露，按不了的也不露").toEqual([0, 0]);
  await panel(page).locator(".hm-ns-row").filter({ hasText: "事项" }).hover();
  await expect.poll(() => shows("事项 上移"), "指到那一行才出来").toBe(1);
  await panel(page).getByRole("switch", { name: "知识库 留在菜单里" }).click();
  await expect(panel(page).getByRole("switch", { name: "知识库 留在菜单里" })).toBeChecked();
  expect(await top(page), "旁边当场变").toBe("总台 事项 项目 对话 自动化 知识库");
  const up = panel(page).getByRole("button", { name: "知识库 上移" });
  await up.click();
  await expect(up, "一直按下去，焦点还在这个按钮上").toBeFocused();
  await up.press("Enter");
  expect(await top(page)).toBe("总台 事项 项目 知识库 对话 自动化");
  const row = (name) => panel(page).locator(".hm-ns-row").filter({ hasText: name });
  await drag(page, row("设置").locator(".hm-ns-grip"), await heightOf(page, row("事项")));
  await capture(page, "panel-drag");
  await page.mouse.up();
  await expect.poll(() => top(page)).toContain("设置");
  const mine = await top(page);
  await capture(page, "panel");
  await panel(page).getByRole("button", { name: "恢复默认" }).click();
  await expect.poll(() => top(page)).toBe(USUAL);
  await page.getByRole("button", { name: "撤销" }).click();
  await expect.poll(() => top(page)).toBe(mine);
  await line(page, "总台").click({ button: "right" });
  await page.getByRole("menuitem", { name: "调整菜单" }).click();
  await expect(panel(page)).toBeVisible();
  for (let i = 0; i < 40; i++) await page.keyboard.press("Tab");
  expect(await panel(page).evaluate((el) => el.contains(document.activeElement)), "Tab 不会跑出面板").toBe(true);
  await page.keyboard.press("Escape");
  await expect(panel(page)).toHaveCount(0);
});

test("全都留在菜单里就没有更多；正看着的页在更多里它自己打开；等你的事露在更多上", async ({ page }) => {
  const all = ["/", "/progress", "/c", "/projects", "/automations", "/repositories", "/nodes", "/knowledge", "/settings"];
  const { layout } = await sample(page, { layout: { menu: { order: all, more: [], open: false } } });
  await page.goto("/");
  await expect(line(page, "设置")).toBeVisible();
  await expect(more(page)).toBeHidden();
  const [x, y] = await middle(page, line(page, "设置"));
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x, y + 12, { steps: 3 });
  await expect(more(page), "一开始拖就出来接着").toBeVisible();
  await page.mouse.move(x, y + 70, { steps: 6 });
  await page.mouse.up();
  await expect.poll(() => rest(page)).toBe("设置");

  layout.menu = { order: ["/", "/projects"], more: all.filter((p) => p !== "/" && p !== "/projects"), open: false };
  await page.reload();
  await expect(more(page).locator("[data-owner-count]")).toHaveText("2");
  await capture(page, "count");
  await page.goto("/c");
  await expect(more(page), "正在看的页在更多里").toHaveAttribute("aria-expanded", "true");
  await expect(line(page, "对话")).toHaveAttribute("aria-current", "page");
  await line(page, "总台").click();
  await expect(more(page), "离开后收回去").toHaveAttribute("aria-expanded", "false");
});

test("矮窗口里更多开着，对话还有地方", async ({ page }) => {
  await page.setViewportSize({ width: 1180, height: 640 });
  await sample(page, { layout: { menu: { order: [], more: [], open: true } } });
  await page.goto("/");
  await expect(line(page, "设置")).toBeVisible();
  expect(await page.locator(".hm-tree-list").evaluate((el) => el.clientHeight)).toBeGreaterThanOrEqual(120);
  await still(page);
  await expect(page.locator(".hm-tree").getByRole("button", {name: /未读/})).toBeVisible();
  const room = () => page.locator(".hm-tree-list").evaluate(el => el.clientHeight);
  expect(await room()).toBeGreaterThanOrEqual(120);
  await capture(page, "short");
  await page.getByRole("button", {name:"在对话里找"}).click();
  expect(await room(), "查找对话时仍能读到列表").toBeGreaterThanOrEqual(96);
  await line(page, "设置").focus();
  await expect(line(page, "设置")).toBeInViewport({ratio:0.98});
  expect(await room()).toBeGreaterThanOrEqual(96);
  await capture(page, "short-search");
});

for (const calm of [false, true])
  test(calm ? "减弱动效时直接到终态" : "让开的那几行是滑过去的，更多是慢慢撑开的", async ({ page }) => {
    await page.emulateMedia({ reducedMotion: calm ? "reduce" : "no-preference" });
    await page.goto("/");
    await expect(line(page, "对话")).toBeVisible();
    await still(page);
    await line(page, "项目").focus();
    const slid = await frames(page, ".hm-nav [data-p='/c']", "y", () => page.keyboard.press("Alt+ArrowUp"));
    expect(slid.at(-1) - slid[0], "往下让了一行").toBeGreaterThan(24);
    if (calm) expect(slid, "一步到位").toHaveLength(2);
    else expect(slid.length, "中间有好几帧").toBeGreaterThan(3);
    const grew = await frames(page, "#hm-nav-rest", "height", () => more(page).click());
    expect(grew.at(-1)).toBeGreaterThan(100);
    if (calm) expect(grew).toHaveLength(2);
    else expect(grew.length).toBeGreaterThan(3);
  });
