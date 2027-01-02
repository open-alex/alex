import { laptop } from "./device.js";
import { test, expect, expectMenuChoices, capture, corner, openAccount, openMore, searchBox, signOut } from "./fixture.js";
import { frames, NOW, openTree, sample, showAll, still, threads, tools } from "./sidebar.js";

// 左栏上面的菜单：拖着排、收进「更多」、调整面板。排好的存在 Alex 那里，换一个浏览器也是这样。
const nav = (page) => page.getByRole("navigation", { name: "页面", exact: true });
const more = (page) => nav(page).getByRole("button", { name: /^更多/ });
const line = (page, name) => nav(page).getByRole("link", { name, exact: true });
const panel = (page) => page.getByRole("dialog", { name: "调整菜单" });
const names = (page, part) => nav(page).locator(`[data-l=${part}] .act[href] .act-t`).allTextContents();
const top = async (page) => (await names(page, "top")).join(" "), rest = async (page) => (await names(page, "rest")).join(" ");
const USUAL = "总台 事项 飞书 项目 知识库 设备", USUAL_REST = "自动化 运行";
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

  test("旧菜单按路径保留，并进事项的那一项就是事项，新增入口接在更多里，跨项目切换仍能找到置顶对话", async ({ page }) => {
    await page.clock.install({ time: new Date(NOW) });
    const order = ["/projects", "/", "/progress", "/c", "/automations"];
    const menu = { order, more: ["/settings", "/knowledge", "/nodes"], open: false };
    const rows = threads.map(row => row.ID === "thr_book" ? { ...row, pinned_at: NOW } : row);
    const kept = await sample(page, { layout: { menu }, rows });
    await page.goto("/progress?show=owner");
    await expect(line(page, "事项")).toHaveAttribute("aria-current", "page");
    expect(await top(page)).toBe("项目 总台 事项 自动化");
    expect(await rest(page)).toBe("知识库 设备 飞书 运行");
    await expect(page.locator(".hm-pins [data-thread]")).toHaveAttribute("data-thread", "thr_book");
    await page.getByRole("button", { name: "外观和退出登录" }).click();
    await page.getByRole("menuitemradio", { name: "深色", exact: true }).click();
    await page.reload();
    await expect(page).toHaveURL("/missions?at=owner");
    await expect(page.locator("html")).toHaveAttribute("data-theme", "dark");
    expect(await top(page)).toBe("项目 总台 事项 自动化");
    await showAll(page);
    for (const [width, id] of [[1440, "thr_photo"], [390, "thr_list"]]) {
      await page.setViewportSize({ width, height: 844 });
      await openTree(page);
      await expect(page.locator(".hm-pins [data-thread]")).toHaveAttribute("data-thread", "thr_book");
      await page.locator(`#hm-threads [data-thread="${id}"] a`).click();
      await expect(page).toHaveURL("/c/" + id);
    }
    await expect(nav(page).locator("a, button")).toHaveText(["项目", "2总台", "事项", "对话", "更多"]);
    expect(kept.saved, "读取旧偏好不写回默认值").toEqual([]);
  });

  for (const theme of ["dark", "light"]) {
    test("常用菜单和跨项目清单 " + theme, async ({ page }) => {
      await page.emulateMedia({ colorScheme: theme });
      await page.clock.install({ time: new Date(NOW) });
      await sample(page);
      await page.goto("/nodes");
      await expect(line(page, "设备")).toHaveAttribute("aria-current", "page");
      await expect(nav(page).locator("[aria-current=page]")).toHaveCount(1);
      await expect(page.locator(".hm-nav-list[data-l=top] a .act-t")).toHaveText(USUAL.split(" "));
      await showAll(page);
      await expect(page.locator("#hm-threads .row.ws .n")).toHaveText(["阅读小站", "家里", "工作", "账本", "没归项目"]);
      await still(page);
      await capture(page, "menu-" + theme);
      await more(page).click();
      await still(page);
      await expect(nav(page).getByRole("button", { name: "调整菜单" })).toBeInViewport();
      await capture(page, "expanded-" + theme);
    });
  }

  test("拖着排好的顺序换一个浏览器打开还在，收起来的页也搜得到", async ({ page, browser, site, request, storageState }) => {
    await page.goto("/");
    await expect(line(page, "总台")).toHaveAttribute("aria-current", "page");
    expect(await top(page)).toBe(USUAL);
    expect(await more(page).getAttribute("aria-expanded")).toBe("false");
    const down = await Promise.all([".hm-find", ".hm-nav", ".sb-proj-head", ".sb-dock"].map(async (s) => (await page.locator(".sb " + s).boundingBox()).y));
    expect(down, "从上到下：搜索、菜单、对话、用量").toEqual([...down].sort((a, b) => a - b));

    await drag(page, line(page, "项目"), await heightOf(page, line(page, "事项")) - 4);
    await expect.poll(() => top(page), "别的当场让开").toBe("总台 项目 事项 飞书 知识库 设备");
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
        expect(await top(second)).toBe("总台 项目 事项 飞书 知识库 设备");
      }).toPass();
      // 那边收起一页，这边不用刷新就跟着。
      await line(second, "设备").click({ button: "right" });
      await second.getByRole("menuitem", { name: "收进更多" }).click();
      await expect.poll(() => rest(second)).toBe("设备 " + USUAL_REST);
      await expect.poll(() => top(page), "开着的另一个浏览器跟着变").toBe("总台 项目 事项 飞书 知识库");
      await capture(second, "other-browser");
    } finally { await other.close(); }

    const search = searchBox(page);
    for (const [word, to, name = word] of [["仓库", "/nodes?view=repo"], ["自动化", "/automations"], ["知识库", "/knowledge"], ["运行状况", "/health", "运行"], ["可观测", "/health?view=use", "用量与额度"], ["每日反馈", "/health?view=day"], ["渠道", "/settings?section=feishu", "飞书连接"]]) {
      await page.keyboard.press("ControlOrMeta+k");
      await search.fill(word);
      await page.locator("[cmdk-group]").filter({ has: page.getByText("页面", { exact: true }) }).getByRole("option", { name }).click();
      await expect(page).toHaveURL(site.url + to);
      await expect(search).toHaveCount(0);
    }
  });

  test("平时不写设备和飞书的情况，打开时也不闪；设备掉线、飞书不通才用提醒色写出来，好了自己收起", async ({ page, request, site }) => {
    test.setTimeout(60_000);
    let feishu = { configured: true, running: true, mode: "ws" };
    await page.route("**/api/v1/channels/feishu/status", (r) => r.fulfill({ json: feishu }));
    await page.addInitScript(() => {
      window.shown = [];
      new MutationObserver(() => document.querySelectorAll(".hm-now, [data-remote-access]").forEach((el) => window.shown.push(el.textContent))).observe(document, { childList: true, subtree: true });
    });
    const device = await laptop(request, site);
    const read = Promise.all(["/api/v1/status", "/api/v1/channels/feishu/status"].map((path) => page.waitForResponse((r) => new URL(r.url()).pathname === path)));
    await page.goto("/");
    await read;
    await expect(page.getByRole("button", { name: "外观和退出登录", exact: true })).toBeVisible();
    await still(page);
    await expect(corner(page)).toHaveCount(0);
    expect(await page.evaluate(() => window.shown), "从打开到读完一次都没出现过").toEqual([]);
    await capture(page, "corner-empty");

    const warns = (at) => at.locator(".text-dot-warn").count().then((n) => n === 1);
    const devices = page.locator(".sb .hm-now", { hasText: "台设备在线" }), pill = page.locator(".sb .hm-now", { hasText: "飞书" });
    device.leave();
    await expect(devices).toHaveText("1/2 台设备在线", { timeout: 15_000 });
    expect(await warns(devices)).toBe(true);
    await capture(page, "corner-device");
    await device.restart();
    await expect(devices).toHaveCount(0, { timeout: 15_000 });

    for (const [at, words] of [[{ configured: true, running: false }, "飞书已停止"], [{ configured: true, running: false, last_error: "timeout" }, "飞书异常"], [{ configured: true, running: true, needs_owner: true }, "飞书没填账号"]]) {
      feishu = { mode: "ws", ...at };
      await page.reload();
      await expect(pill).toHaveText(words);
      await expect.poll(() => warns(pill)).toBe(true);
    }
    await capture(page, "corner-feishu");
    await pill.click();
    await expect(page).toHaveURL(site.url + "/settings?section=feishu");
    feishu = { mode: "ws", configured: false, running: false };
    await expect(pill, "没接入的不提").toHaveCount(0, { timeout: 15_000 });
  });

  test("手机首页右上角也是设备掉线了才写", async ({ page, request, site }) => {
    test.setTimeout(60_000);
    await page.setViewportSize({ width: 390, height: 844 });
    const device = await laptop(request, site);
    const read = page.waitForResponse((r) => new URL(r.url()).pathname === "/api/v1/status");
    await page.goto("/");
    await read;
    await expect(page.locator(".mob-top").getByRole("button", { name: "搜索", exact: true })).toBeVisible();
    await expect(corner(page)).toHaveCount(0);
    device.leave();
    await expect(corner(page)).toHaveText("1/2 台在线", { timeout: 15_000 });
    await capture(page, "phone-device");
    await device.restart();
    await expect(corner(page)).toHaveCount(0, { timeout: 15_000 });
  });

  for (const width of [390, 1440])
    test(width + "px 从菜单退出登录，没退成写明还登录着，再点一次就退了", async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.goto("/");
      const out = (await openAccount(page)).getByRole("menuitem", { name: "退出登录", exact: true });
      await expect(out).toBeVisible();
      await page.waitForTimeout(500); // 等它拉到位
      if (width === 390) {
        const tab = await page.locator(".mob-btab").last().boundingBox(), at = await out.boundingBox();
        expect(at.y + at.height, "不压在「更多」上面，连点两下不会退出").toBeLessThan(tab.y);
      }
      await capture(page, "sign-out-" + width);
      await page.keyboard.press("Escape");
      await expect(page.getByRole("menu")).toHaveCount(0);
      await page.route("**/api/v1/auth/logout", (r) => r.fulfill({ status: 500, body: "boom" }), { times: 1 });
      await signOut(page);
      await expect(page.locator(".toast")).toHaveText("退出失败，请重试。");
      await expect(page.getByRole("menu")).toHaveCount(0);
      await signOut(page);
      await expect(page.getByLabel("访问令牌")).toBeVisible();
    });
});

test("拖过更多它自己打开，放进去随后收起；Esc 放回去；总台不会收起来", async ({ page, request, site }) => {
  await page.goto("/");
  const saved = kept(request, site);
  await drag(page, line(page, "设备"), await heightOf(page, more(page)) + 24);
  await expect(more(page)).toHaveAttribute("aria-expanded", "true");
  await capture(page, "into-more");
  await page.mouse.up();
  await expect(more(page)).toHaveAttribute("aria-expanded", "false");
  expect(await rest(page)).toBe("设备 " + USUAL_REST);
  await expect.poll(saved).toBe("/ /c /missions /feishu /projects /knowledge");

  await more(page).click();
  await drag(page, line(page, "设备"), await heightOf(page, line(page, "事项")) - 6);
  await expect.poll(() => top(page)).toContain("设备");
  await page.keyboard.press("Escape");
  await expect.poll(() => top(page), "拖到一半按 Esc 放回去").toBe("总台 事项 飞书 项目 知识库");
  await page.mouse.up();
  expect(await rest(page)).toBe("设备 " + USUAL_REST);

  await drag(page, line(page, "设备"), await heightOf(page, line(page, "事项")) - 6);
  await page.mouse.up();
  await expect.poll(saved).toContain("/nodes");
  await drag(page, line(page, "总台"), await heightOf(page, more(page)) + 40);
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
  await page.keyboard.press("Alt+ArrowUp");
  expect(await top(page)).toBe("总台 项目 事项 飞书 知识库 设备");
  await line(page, "事项").click({ button: "right" });
  await capture(page, "row-menu");
  await page.getByRole("menuitem", { name: "调整菜单" }).click();
  await expect(panel(page)).toBeVisible();
  await expectMenuChoices(panel(page));
  await expect(panel(page).getByRole("switch", { name: "总台 留在菜单里" })).toBeDisabled();
  const shows = (name) => panel(page).getByRole("button", { name }).evaluate((el) => Number(getComputedStyle(el).opacity));
  await page.mouse.move(5, 5);
  await expect.poll(async () => [await shows("总台 上移"), await shows("事项 上移")], "箭头平时都不露，按不了的也不露").toEqual([0, 0]);
  await panel(page).locator(".hm-ns-row").filter({ hasText: "事项" }).hover();
  await expect.poll(() => shows("事项 上移"), "指到那一行才出来").toBe(1);
  await panel(page).getByRole("button", { name: "总台 下移" }).focus();
  await page.keyboard.press("Tab");
  await expect(panel(page).getByRole("button", { name: "项目 上移" }), "跳过不能关闭的总台开关").toBeFocused({ timeout: 1500 });
  await panel(page).getByRole("switch", { name: "自动化 留在菜单里" }).click();
  await expect(panel(page).getByRole("switch", { name: "自动化 留在菜单里" })).toBeChecked();
  expect(await top(page), "旁边当场变").toBe("总台 项目 事项 飞书 知识库 设备 自动化");
  const up = panel(page).getByRole("button", { name: "自动化 上移" });
  await up.click();
  await expect(up, "一直按下去，焦点还在这个按钮上").toBeFocused();
  await up.press("Enter");
  expect(await top(page)).toBe("总台 项目 事项 飞书 自动化 知识库 设备");
  const row = (name) => panel(page).locator(".hm-ns-row").filter({ hasText: name });
  await drag(page, row("运行").locator(".hm-ns-grip"), await heightOf(page, row("事项")));
  await capture(page, "panel-drag");
  await page.mouse.up();
  await expect.poll(() => top(page)).toContain("运行");
  const mine = await top(page);
  await still(page);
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

test("全都留在菜单里就没有更多；正看着的页在更多里它自己打开；待处理数跟着事项", async ({ page }) => {
  // 存过的名单里还有并掉的那两页，一样排得出来。
  const all = ["/", "/progress", "/c", "/missions", "/results", "/feishu", "/projects", "/automations", "/repositories", "/nodes", "/knowledge", "/health", "/settings", "/telemetry"];
  const { layout } = await sample(page, { layout: { menu: { order: all, more: [], open: false } } });
  await page.goto("/");
  await expect(line(page, "运行")).toBeVisible();
  await expect(more(page)).toBeHidden();
  await expect(line(page, "设备")).toBeVisible();
  await expect(line(page, "仓库"), "仓库归到设备里了，记着旧菜单的也不再单列").toHaveCount(0);
  await expect(nav(page).getByRole("button", { name: "调整菜单" })).toBeVisible();
  await expect(line(page, "运行"), "运行自己是一项").toBeVisible();
  await expect(nav(page).locator('a[href="/telemetry"], a[href*="view="]'), "它里面的视图不在菜单上").toHaveCount(0);
  const [x, y] = await middle(page, line(page, "运行"));
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x, y + 12, { steps: 3 });
  await expect(more(page), "一开始拖就出来接着").toBeVisible();
  await page.mouse.move(x, y + 70, { steps: 6 });
  await page.mouse.up();
  await expect.poll(() => rest(page)).toBe("运行");

  layout.menu = { order: ["/", "/projects"], more: all.filter((p) => p !== "/" && p !== "/projects"), open: false };
  await page.reload();
  await expect(more(page).locator("[data-owner-count]"), "事项收在更多里，数露在更多上").toHaveText("2");
  await capture(page, "count");
  await more(page).click();
  await expect(line(page, "事项").locator("[data-owner-count]")).toHaveText("2");
  await expect(more(page).locator("[data-owner-count]")).toHaveCount(0);
  await more(page).click();
  await page.goto("/health");
  await expect(more(page), "正在看的页在更多里").toHaveAttribute("aria-expanded", "true");
  await expect(line(page, "运行")).toHaveAttribute("aria-current", "page");
  await line(page, "总台").click();
  await expect(more(page), "离开后收回去").toHaveAttribute("aria-expanded", "false");
});

test("设置在电脑上只有左下角一处，在手机的更多里；电脑上排菜单不动它在手机上的位置", async ({ page }) => {
  const { saved } = await sample(page, { layout: { menu: { order: ["/", "/c", "/missions"], more: ["/settings", "/knowledge", "/nodes", "/projects", "/automations", "/health"], open: true } } });
  await page.goto("/");
  const gear = page.locator("aside, .sb").getByRole("link", { name: "设置", exact: true });
  await expect(gear, "整条左栏只有一个设置").toHaveCount(1);
  expect(await rest(page)).toBe("知识库 设备 项目 自动化 运行 飞书");
  await gear.click();
  await expect(page).toHaveURL("/settings");
  await expect(gear).toHaveAttribute("aria-current", "page");
  await line(page, "事项").focus();
  await page.keyboard.press("Alt+ArrowDown");
  await expect.poll(() => saved.at(-1)?.menu).toEqual({ order: ["/", "/c"], more: ["/settings", "/missions", "/knowledge", "/nodes", "/projects", "/automations", "/health", "/feishu"], open: true });
  await page.setViewportSize({ width: 390, height: 844 });
  await expect((await openMore(page)).getByRole("menuitem", { name: "设置", exact: true })).toHaveCount(1);
});

for (const mode of ["dark", "light"])
  test(`域名入口 半透明侧栏是一整块，从标题到菜单没有一条条的色带 ${mode}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: mode });
    await sample(page);
    await page.goto("/");
    await expect(line(page, "总台")).toBeVisible();
    await page.evaluate(() => { document.documentElement.dataset.translucent = "true"; });
    await still(page);
    const grounds = await page.evaluate(() => [".hd-left", ".sb"].map((at) => { const css = getComputedStyle(document.querySelector(".sh-frame " + at)); return [css.backgroundColor, css.backgroundImage, css.backdropFilter].join(" "); }));
    expect(new Set(grounds), "底色由外面那一整块铺，里面两截都不另铺").toEqual(new Set(["rgba(0, 0, 0, 0) none none"]));
    expect(await page.locator(".sh-frame").first().evaluate((el) => getComputedStyle(el).backgroundImage)).toContain("gradient");
    await capture(page, "translucent-" + mode);
  });

test("矮窗口里更多开着，对话还有地方", async ({ page }) => {
  await page.setViewportSize({ width: 1180, height: 640 });
  await sample(page, { layout: { menu: { order: [], more: [], open: true } } });
  await page.goto("/");
  await expect(line(page, "运行")).toBeVisible();
  expect(await page.locator(".hm-tree-list").evaluate((el) => el.clientHeight)).toBeGreaterThanOrEqual(120);
  await still(page);
  const room = () => page.locator(".hm-tree-list").evaluate(el => el.clientHeight);
  expect(await room()).toBeGreaterThanOrEqual(120);
  await capture(page, "short");
  await (await tools(page)).getByRole("button", { name: "在对话里找" }).click();
  expect(await room(), "查找对话时仍能读到列表").toBeGreaterThanOrEqual(96);
  await line(page, "运行").focus();
  await expect(line(page, "运行")).toBeInViewport({ratio:0.98});
  expect(await room()).toBeGreaterThanOrEqual(96);
  await capture(page, "short-search");
});

for (const calm of [false, true])
  test(calm ? "减弱动效时直接到终态" : "让开的那几行是滑过去的，更多是慢慢撑开的", async ({ page }) => {
    await page.emulateMedia({ reducedMotion: calm ? "reduce" : "no-preference" });
    await page.goto("/");
    await expect(line(page, "事项")).toBeVisible();
    await still(page);
    await line(page, "项目").focus();
    const slid = await frames(page, ".hm-nav [data-p='/feishu']", "y", () => page.keyboard.press("Alt+ArrowUp"));
    expect(slid.at(-1) - slid[0], "往下让了一行").toBeGreaterThan(24);
    if (calm) expect(slid, "一步到位").toHaveLength(2);
    else expect(slid.length, "中间有好几帧").toBeGreaterThan(3);
    const grew = await frames(page, "#hm-nav-rest", "height", () => more(page).click());
    expect(grew.at(-1), "里面三行都撑开了").toBeGreaterThan(80);
    if (calm) expect(grew).toHaveLength(2);
    else expect(grew.length).toBeGreaterThan(3);
  });
