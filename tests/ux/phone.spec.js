import { test, expect, expectMenuChoices, capture, settledPanel, bar, openMore, openSearch, searchBox, visit } from "./fixture.js";
import { frames, NOW, sample, still, showAll, counts } from "./sidebar.js";

// 手机的外壳：底栏、从它拉出来的「对话」和「更多」。放哪几页、树长什么样，和电脑上的左栏是同一份。
test.use({ viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });

const tab = (page, name) => bar(page).locator("a, button").filter({ hasText: new RegExp("^\\d*" + name + "$") });
const tabs = async (page) => (await bar(page).locator("a, button").allTextContents()).map((t) => t.replace(/\d+/, "")).join(" ");
const drawer = (page) => page.getByRole("dialog", { name: "对话", exact: true });
const panel = (page) => page.getByRole("dialog", { name: "调整菜单", exact: true });
const talks = (page) => drawer(page).locator("[data-thread]");
const count = (page) => page.locator("[data-owner-count]:visible");
const PAGES = ["/", "/progress", "/missions", "/missions?view=all", "/missions?view=all&as=out", "/results", "/c", "/projects", "/automations", "/repositories", "/nodes", "/knowledge", "/settings", "/channels", "/profiles", "/models", "/health", "/health?view=use", "/health?view=day"];

for (const theme of ["light", "dark"])
  test.describe("域名入口 " + theme, () => {
    test.use({ entry: "domain", colorScheme: theme });

    test("底栏放菜单的前四页，等他的一处一个数；对话拉出同一棵树，点开一条就收起来", async ({ page }) => {
      await page.clock.install({ time: new Date(NOW) });
      const { layout } = await sample(page);
      await page.goto("/");
      await expect.poll(() => tabs(page)).toBe("总台 对话 事项 飞书 更多");
      await expect(tab(page, "总台")).toHaveAttribute("aria-current", "page");
      await expect(count(page), "1 件等批准，1 件没做完").toHaveText("2");
      await expect(page).toHaveTitle("(2) Alex");
      await capture(page, "home");

      await tab(page, "对话").click();
      await showAll(page);
      await still(page);
      const fill = await drawer(page).evaluate((el) => {
        const swatch = document.createElement("span");
        swatch.style.backgroundColor = "var(--glass-dialog)";
        el.append(swatch);
        const expected = getComputedStyle(swatch).backgroundColor;
        swatch.remove();
        return { actual: getComputedStyle(el).backgroundColor, expected };
      });
      expect(fill.expected).not.toBe("rgba(0, 0, 0, 0)");
      expect(fill.actual).toBe(fill.expected);
      await counts(page, "等你", 2);
      await expect(drawer(page).getByRole("treeitem", { level: 1 }).locator(".n")).toHaveText(["阅读小站", "家里", "工作", "账本", "没归项目"]);
      // 等抽屉和列表排好，不等「等你」标记的多次脉冲。
      await settledPanel(drawer(page), { parentDialog: true });
      await drawer(page).evaluate(el => Promise.allSettled(el.getAnimations({ subtree: true })
        .filter(a => a.effect.getComputedTiming().endTime < 2000).map(a => a.finished)));
      await capture(page, "talks");
      await drawer(page).locator('[data-thread="thr_photo"] a').click();
      await expect(page).toHaveURL("/c/thr_photo");
      await expect(drawer(page)).toHaveCount(0);
      await expect(tab(page, "对话")).toHaveAttribute("aria-current", "page");

      // 自选顺序把总台排在第五以后，数露在更多上，里面那一行也写着。
      layout.menu = { order: ["/projects", "/progress", "/nodes", "/settings", "/"], more: ["/c"], open: false };
      await page.goto("/");
      await expect.poll(() => tabs(page)).toBe("项目 事项 设备 设置 更多");
      await expect(count(page)).toHaveCount(1);
      await expect(tab(page, "更多").locator("[data-owner-count]")).toHaveText("2");
      const more = await openMore(page);
      await expect(more.getByRole("menuitem", { name: /^总台/ })).toHaveText("总台等你 2 件");
      await still(page);
      await capture(page, "more");
      // 对话不在底栏上，从更多里一样拉得出来。
      await more.getByRole("menuitem", { name: "对话" }).click();
      await expect(talks(page).first()).toBeVisible();
      await drawer(page).getByRole("button", { name: "新建对话", exact: true }).click();
      await expect(page).toHaveURL("/c");
      await expect(drawer(page)).toHaveCount(0);
      await expect(page.locator("main .composer-editor [role=textbox]:visible"), "接着就能写").toBeFocused();
      await page.locator("main .composer-editor [role=textbox]:visible").evaluate((el) => el.blur()); // 收起键盘，底栏才回来
      await expect(tab(page, "更多"), "正看着的页在更多里").toHaveAttribute("aria-current", "page");
    });

    test("每一页都不用横着滚，最下面的东西不压在底栏下面", async ({ page, request }) => {
      test.setTimeout(60_000);
      await request.post("/api/v1/chat/send", { data: { prompt: "推送发布分支 [FAKE:APPROVAL]", harness: "fake" } });
      for (const path of PAGES) {
        await page.goto(path);
        await expect(bar(page)).toBeVisible();
        await expect(page.locator("main").locator("h1, .k-detail h2, [data-companion-talk]").first()).toBeVisible();
        await page.waitForLoadState("networkidle").catch(() => {}); // 有一条一直开着的连接，等不到就算了
        const seen = await page.evaluate(async () => {
          const main = document.querySelector("main"), top = document.querySelector(".mob-bnav").getBoundingClientRect().top;
          for (const el of main.querySelectorAll("*")) if (/auto|scroll/.test(getComputedStyle(el).overflowY)) el.scrollTop = el.scrollHeight;
          await new Promise(requestAnimationFrame);
          // 找到最下面能看能点的那一样，看它的中间点到的是不是它。
          const last = [...main.querySelectorAll("a, button, input, textarea, [role=textbox], select, p, h1, h2, h3, li, td, small, span")].map((el) => [el, el.getBoundingClientRect()])
            .filter(([el, r]) => r.width > 1 && r.height > 1 && r.top < innerHeight && r.bottom > 0 && !el.closest("[inert], [aria-hidden=true]") && el.checkVisibility({ opacityProperty: true, visibilityProperty: true }));
          const [low, r] = last.sort((a, b) => b[1].bottom - a[1].bottom)[0];
          return { across: Math.max(main.scrollWidth - main.clientWidth, document.documentElement.scrollWidth - innerWidth), over: Math.round(r.bottom - top), low: low.outerHTML.slice(0, 120) };
        });
        expect(seen.across, path + " 横着多出来多少").toBeLessThanOrEqual(0);
        expect(seen.over, path + " 最下面的是 " + seen.low).toBeLessThanOrEqual(0);
        await capture(page, "end" + path.replaceAll("/", "-"));
      }
    });
  });

test("收在设置里的页面，手机上进得去也回得来，旧地址照样打开", async ({ page }) => {
  await page.goto("/");
  for (const [name, path] of [["渠道", "/settings?section=feishu"], ["机器人档案", "/settings?section=bots"], ["模型", "/settings?section=tiers"]]) {
    await visit(page, name);
    await expect(page).toHaveURL(path);
    await expect(tab(page, "更多")).toHaveAttribute("aria-current", "page");
    await page.locator("main").getByRole("button", { name: "设置", exact: true }).click();
    await expect(page).toHaveURL("/settings");
  }
  await (await openSearch(page)).fill("机器人档案");
  await expect(page.locator(".pal-list").getByRole("option", { name: /^机器人档案/ })).toContainText("在设置里");
});

test("运行从「更多」进，三个视图点得到，旧名字和旧地址也到得了", async ({ page }) => {
  await page.goto("/");
  await visit(page, "运行");
  await expect(page).toHaveURL("/health");
  await expect(tab(page, "更多")).toHaveAttribute("aria-current", "page");
  for (const [name, path] of [["用量与额度", "/health?view=use"], ["每日反馈", "/health?view=day"], ["状况", "/health"]]) {
    await page.getByRole("tab", { name: new RegExp("^" + name) }).click();
    await expect(page).toHaveURL(path);
  }
  await (await openSearch(page)).fill("可观测");
  await expect(page.locator(".pal-list").getByRole("option", { name: /^用量与额度/ })).toContainText("在运行里");
  await page.keyboard.press("Enter");
  await expect(page).toHaveURL("/health?view=use");
  await page.goto("/telemetry?section=daily");
  await expect(page).toHaveURL("/health?view=day");
});

test("在手机上调整菜单，底栏当场跟着变，电脑上也是这个顺序", async ({ page, request }) => {
  await page.goto("/");
  await (await openMore(page)).getByRole("menuitem", { name: "调整菜单" }).click();
  await expectMenuChoices(panel(page));
  await still(page);
  await capture(page, "panel");
  await panel(page).getByRole("button", { name: "项目 上移" }).click();
  await expect.poll(() => tabs(page)).toBe("总台 对话 事项 项目 更多");
  await panel(page).getByRole("button", { name: "项目 上移" }).click();
  await expect.poll(() => tabs(page)).toBe("总台 对话 项目 事项 更多");
  // 按住左边那几个点拖，手指划别处是滚动。
  const spot = async (name) => { const b = await panel(page).locator(".hm-ns-row").filter({ hasText: name }).locator(".hm-ns-grip").boundingBox(); return [b.x + b.width / 2, b.y + b.height / 2]; };
  await still(page);
  // 刚才挪的那一下滑到位了再量。
  const gap = async (a, b) => Math.round((await spot(b))[1] - (await spot(a))[1]);
  await expect(async () => expect(await gap("项目", "事项")).toBe(await gap("总台", "对话"))).toPass();
  const [x, from] = await spot("设备"), [, to] = await spot("事项");
  await page.mouse.move(x, from);
  await page.mouse.down();
  await page.mouse.move(x, from - 10, { steps: 3 });
  await page.mouse.move(x, to - 6, { steps: 10 });
  await capture(page, "dragging");
  await page.mouse.up();
  await expect.poll(() => tabs(page)).toBe("总台 对话 项目 设备 更多");
  await expect.poll(async () => (await (await request.get("/api/v1/settings/layout")).json()).menu?.order?.join(" ")).toBe("/ /c /projects /nodes /missions /feishu /knowledge");
  await panel(page).getByRole("button", { name: "恢复默认" }).click();
  await expect.poll(() => tabs(page)).toBe("总台 对话 事项 飞书 更多");
  await page.getByRole("button", { name: "撤销" }).click();
  await expect.poll(() => tabs(page), "点得到撤销，没被抽屉盖住").toBe("总台 对话 项目 设备 更多");
  await page.reload();
  await expect.poll(() => tabs(page)).toBe("总台 对话 项目 设备 更多");
});

test("写字的时候底栏让开，写完回来；关上抽屉焦点回到点开它的地方", async ({ page }) => {
  await page.goto("/");
  await expect(bar(page)).toBeVisible();
  await page.locator("main .composer-editor [role=textbox]:visible").tap();
  await expect(bar(page)).toBeHidden();
  await page.locator("main .composer-editor [role=textbox]:visible").evaluate((el) => el.blur());
  await expect(bar(page)).toBeVisible();
  for (const name of ["对话", "更多"]) {
    await tab(page, name).click();
    await expect(tab(page, name)).toHaveAttribute("aria-expanded", "true");
    await expect(page.locator(".rsheet[data-open=true]")).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.locator(".rsheet")).toHaveCount(0);
    await expect(tab(page, name)).toBeFocused();
  }
  // 从「更多」换到「调整菜单」，焦点跟进去，Esc 关得掉。
  await (await openMore(page)).getByRole("menuitem", { name: "调整菜单" }).click();
  await still(page);
  expect(await panel(page).evaluate((el) => el.contains(document.activeElement))).toBe(true);
  await page.keyboard.press("Escape");
  await expect(panel(page)).toHaveCount(0);
  await expect(tab(page, "更多")).toBeFocused();
  // 点外面也关。
  await tab(page, "更多").click();
  await still(page);
  await page.touchscreen.tap(195, 60);
  await expect(page.locator(".rsheet")).toHaveCount(0);
});

test("抽屉开着按返回，换了页，抽屉也收起来", async ({ page }) => {
  await sample(page);
  await page.goto("/");
  await tab(page, "事项").click();
  await expect(page).toHaveURL(/\/missions$/);
  await bar(page).getByRole("button", { name: /对话$/ }).click();
  await expect(page.locator(".rsheet")).toBeVisible();
  await page.goBack();
  await expect(page).toHaveURL(/\/$/);
  await expect(page.locator(".rsheet")).toHaveCount(0);
});

test("键盘出来的时候，搜索待在键盘上面，写的字和找到的都看得见", async ({ page }) => {
  await page.goto("/");
  // 无头浏览器没有软键盘，把它占掉的那一块告诉页面。
  const keyboard = (height) => page.evaluate((height) => {
    Object.defineProperty(visualViewport, "height", { value: innerHeight - height, configurable: true });
    visualViewport.dispatchEvent(new Event("resize"));
  }, height);
  const box = page.getByRole("dialog", { name: "搜索", exact: true }), low = async () => { const b = await box.boundingBox(); return b.y + b.height; };
  await openSearch(page);
  await keyboard(336);
  await expect.poll(low).toBeLessThanOrEqual(844 - 336);
  await capture(page, "keyboard");
  await searchBox(page).fill("设置");
  await expect(page.locator(".pal-list").getByRole("option")).toHaveCount(1);
  expect(await low()).toBeLessThanOrEqual(844 - 336);
  await keyboard(0);
  await expect.poll(async () => (await box.boundingBox()).y, "键盘收了回到中间").toBeGreaterThan(300);
});

test("用键盘往下走，停下的地方不会压在底栏底下", async ({ page }) => {
  test.setTimeout(60_000);
  for (const path of ["/settings", "/models"]) {
    await page.goto(path);
    await expect(page.locator("main").locator("h1, .k-detail h2").first()).toBeVisible();
    const top = (await page.locator(".mob-bnav").boundingBox()).y, under = [];
    let walked = 0;
    for (let i = 0; i < 40; i++) {
      await page.keyboard.press("Tab");
      const at = await page.evaluate(() => {
        const el = document.activeElement;
        // 整块能滚的内容自己也停得住，它本来就铺到屏幕底，不算。
        return el?.closest("main") && !el.querySelector("a[href], button, input") ? [(el.getAttribute("aria-label") || el.textContent).trim().slice(0, 20), el.getBoundingClientRect().bottom] : null;
      });
      if (!at) continue;
      walked++;
      if (at[1] > top) under.push(at);
    }
    expect(walked, path).toBeGreaterThan(8);
    expect(under, path).toEqual([]);
  }
});

for (const calm of [false, true])
  test(calm ? "减弱动效时抽屉直接到位" : "抽屉是从下面滑上来的，关上滑回去", async ({ page }) => {
    await page.emulateMedia({ reducedMotion: calm ? "reduce" : "no-preference" });
    await page.goto("/");
    // 拉上来放慢了记，机器忙的时候也看得到中间几帧。收下去到点就撤走，放慢也多不出几帧，所以另外记它是不是真的在滑。
    const clock = await page.context().newCDPSession(page);
    await clock.send("Animation.setPlaybackRate", { playbackRate: 0.3 });
    await page.evaluate(() => {
      window.went = [];
      window.slid = [];
      document.addEventListener("transitionrun", (e) => {
        if (!e.target.matches(".rsheet") || e.propertyName !== "transform") return;
        window.slid.push(e.target.getAnimations().find((a) => a.transitionProperty === "transform")?.effect.getComputedTiming().duration);
      });
      const look = () => {
        const el = document.querySelector(".rsheet"), now = el && Math.round(el.getBoundingClientRect().top);
        if (el && now !== window.went.at(-1)) window.went.push(now);
        requestAnimationFrame(look);
      };
      look();
    });
    await tab(page, "对话").click();
    await expect(talks(page).or(drawer(page).locator(".companion-host-empty")).first()).toBeVisible();
    await still(page);
    await expect.poll(() => page.evaluate(() => window.went.length)).toBeGreaterThan(0); // 屏幕关着的时候一秒只画十几帧
    const up = await page.evaluate(() => ({ at: window.went.splice(0), slid: window.slid.splice(0) }));
    await page.keyboard.press("Escape");
    await expect(drawer(page)).toHaveCount(0);
    const down = await page.evaluate(() => ({ at: window.went.splice(0), slid: window.slid.splice(0) }));
    await test.info().attach("frames.json", { body: JSON.stringify({ up, down }), contentType: "application/json" });
    expect(up.at.at(-1), "停在屏幕里面").toBeLessThan(700);
    if (calm) for (const way of [up, down]) expect(way.at.length, "没有中间帧：" + way.at).toBeLessThanOrEqual(2);
    else {
      expect(up.at.length, "拉上来中间有别的帧：" + up.at).toBeGreaterThan(4);
      expect(down.at.at(-1), "收的时候往下走：" + down.at).toBeGreaterThan(up.at.at(-1));
      for (const way of [up, down]) {
        expect(way.slid.length, "只滑一次：" + way.slid).toBe(1);
        expect(way.slid[0], "看得出来在滑").toBeGreaterThan(200);
      }
    }
  });
