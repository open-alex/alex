import { test, expect, capture } from "./fixture.js";
import { here, openBar } from "./home.js";
import { inGroup, openItem } from "./items.js";

// 审批卡在总台右栏、总台正在做的那一行、事项页和会话里是同一张。只有本人点了才算数。
const headers = { "X-Alex-Web": "1" };
const button = (root, name) => root.getByRole("button", { name, exact: true });
const card = (page) => page.locator("[data-approval-card]");
const row = (page) => page.locator("[data-approval-row]");
const waiting = async (request) => (await (await request.get("/api/v1/approvals?status=pending", { headers })).json()).approvals?.length ?? 0;
const ask = async (request, n = 1) => {
  const res = await request.post("/api/v1/chat/send", { headers, data: { prompt: "推送发布分支 [FAKE:APPROVAL]", harness: "fake" } });
  expect(res.ok()).toBeTruthy();
  await expect.poll(() => waiting(request)).toBe(n);
  return (await res.json()).thread_id;
};
/** 发出去的每一次答复。 */
const answers = (page) => {
  const sent = [];
  page.on("request", (r) => r.url().endsWith("/resolve") && sent.push(r.postDataJSON().approved));
  return sent;
};
const ready = (where) => expect(button(where, "批准")).not.toHaveAttribute("aria-disabled", "true");

for (const width of [1440, 390]) for (const theme of ["light", "dark"])
  test.describe(`${width} ${theme}`, () => {
    test.use({ entry: "domain", viewport: { width, height: 844 }, colorScheme: theme, hasTouch: width === 390 });

    test("几处是同一张卡，Esc 和 ⌘↵ 都不替他答，用键盘走到按钮上才批准", async ({ page, request }) => {
      const thread = await ask(request), sent = answers(page);
      for (const [path, where, name] of [["/", row, "home"], ["/missions", row, "item"], ["/c/" + thread, card, "chat"]]) {
        if (path === "/missions") await openItem(page, "", { view: "mine", state: "you" });
        else await page.goto(path);
        if (path === "/") await openBar(page);
        const it = where(page);
        await expect(it).toContainText("git push origin main");
        await ready(it);
        await expect(it.locator("[data-approval-deadline]")).toHaveText(/^有效到(今天|明天) \d{2}:\d{2}$/);
        await expect(it).not.toContainText(/Esc|⌘|Ctrl|始终允许|风险/);
        expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
        await capture(page, name);
      }
      const yes = button(card(page), "批准"), no = button(card(page), "拒绝");
      for (const at of [yes, no, card(page)]) {
        await at.focus();
        await page.keyboard.press("Escape");
      }
      for (const key of ["Meta+Enter", "Control+Enter"]) await page.keyboard.press(key);
      await page.waitForTimeout(300);
      expect(sent).toEqual([]);
      expect(await waiting(request)).toBe(1);

      await yes.focus();
      await page.keyboard.press("Tab");
      await expect(no).toBeFocused();
      await page.keyboard.press("Shift+Tab");
      await expect(yes).toBeFocused();
      await capture(page, "focus");
      const before = (await card(page).boundingBox()).height;
      await page.keyboard.press("Enter");
      await expect(card(page)).toContainText("已批准");
      expect(Math.abs((await card(page).boundingBox()).height - before), "办完不变矮，下一条不顶上来").toBeLessThan(1);
      await page.waitForTimeout(600); // 等勾画完
      await capture(page, "approved");
      expect(sent).toEqual([true]);
    });
  });

for (const width of [1440, 390]) for (const theme of ["light", "dark"])
  test.describe(`两件 ${width} ${theme}`, () => {
    test.use({ entry: "domain", viewport: { width, height: 844 }, colorScheme: theme, hasTouch: width === 390 });

    test("框只有一层：清单和事项页里的卡里面不再画框；中间和会话里的卡一层框", async ({ page, request }) => {
      const thread = await ask(request);
      await ask(request, 2);
      const look = (it) => it.evaluate((el) => {
        const drawn = (n) => { const css = getComputedStyle(n); return css.boxShadow !== "none" || parseFloat(css.borderLeftWidth) > 0; };
        return { own: drawn(el), inside: [...el.querySelectorAll("*")].filter(drawn).map((n) => n.className) };
      });
      await page.goto("/");
      if (width === 1440) expect(await look(card(page).first())).toMatchObject({ own: true, inside: [] });
      await openBar(page);
      await expect(here(page)).toHaveCount(2);
      for (const i of [1, 0]) {
        const turn = here(page).nth(i).locator("[data-item] button");
        if (await turn.getAttribute("aria-expanded") !== "true") await turn.click();
        await expect(here(page).nth(i).locator("[data-approval-row]")).toBeVisible();
        await expect(row(page), "一次只开一件").toHaveCount(1);
        await ready(row(page));
        expect((await look(row(page))).inside).toEqual([]);
      }
      await capture(page, "two-home");
      // 事项页上各是一件，打开哪件就是哪件的那张卡。
      await page.goto("/missions");
      await expect(inGroup(page, "you")).toHaveCount(2);
      for (const id of await inGroup(page, "you").evaluateAll((all) => all.map((el) => el.dataset.item))) {
        await page.goto("/missions/" + id);
        await expect(row(page)).toHaveCount(1);
        await ready(row(page));
        expect((await look(row(page))).inside).toEqual([]);
      }
      await capture(page, "two-item");
      await page.goto("/c/" + thread);
      await ready(card(page));
      expect(await look(card(page))).toMatchObject({ own: true, inside: [] });
    });
  });

test.describe("桌面", () => {
  test.use({ entry: "domain", viewport: { width: 1440, height: 844 }, reducedMotion: "reduce" });

  test("右栏按了，中间的同一件也锁上；没办成两处都还回来，能再试", async ({ page, request }) => {
    await ask(request);
    await page.goto("/");
    await openBar(page);
    const side = button(row(page), "批准"), line = button(card(page), "批准");
    for (const where of [row(page), card(page)]) await ready(where);
    let go;
    const held = new Promise((done) => (go = done));
    await page.route("**/resolve", async (r) => { await held; await r.fulfill({ status: 502, contentType: "text/html", body: "<h1>502</h1>" }); }, { times: 1 });
    const sent = answers(page);
    await side.click();
    await expect(side).toHaveAttribute("aria-busy", "true");
    for (const name of ["批准", "拒绝"]) await expect(button(card(page), name)).toHaveAttribute("aria-disabled", "true");
    await line.click({ force: true });
    expect(await side.locator("svg").evaluate((el) => getComputedStyle(el).animationDuration), "减少动态效果时不转").toBe("0s");
    await capture(page, "busy");
    go();
    await expect(page.getByRole("alert").filter({ hasText: "没有连上 Alex" })).toBeVisible();
    expect(sent).toEqual([true]);
    for (const where of [row(page), card(page)]) await ready(where);
    await side.click();
    await expect(row(page)).toContainText("已批准");
    expect(await row(page).locator(".ui-ap__result").evaluate((el) => getComputedStyle(el).animationName)).toBe("none");
    await expect.poll(() => waiting(request)).toBe(0);
    expect(sent).toEqual([true, true]);
  });

  test("别处已经处理过的，清单还没跟上时旧按钮也按不了", async ({ page, request }) => {
    await ask(request);
    await page.goto("/");
    await openBar(page);
    await ready(row(page));
    const old = await (await request.get("/api/v1/progress", { headers })).json();
    await page.route(/\/api\/v1\/progress$/, (r) => r.fulfill({ json: old }));
    const { approvals: [{ ID }] } = await (await request.get("/api/v1/approvals?status=pending", { headers })).json();
    expect((await request.post(`/api/v1/approvals/${ID}/resolve`, { headers, data: { approved: false } })).ok()).toBeTruthy();
    await expect(row(page)).toContainText("这一步已经处理过了");
    for (const name of ["批准", "拒绝"]) await expect(button(row(page), name)).toBeDisabled();
    await capture(page, "gone");
  });

  test("到点只关掉批准，页面不替他拒绝", async ({ page, request }) => {
    const thread = await ask(request), sent = answers(page);
    const till = new Date(Date.now() + 6000).toISOString();
    await page.route(/\/api\/v1\/threads\/thr_/, async (r) => {
      const json = await (await r.fetch()).json();
      for (const a of json.approvals ?? []) a.ExpiresAt = till;
      await r.fulfill({ json });
    });
    await page.goto("/c/" + thread);
    await expect(button(card(page), "批准")).toBeEnabled();
    await expect(card(page)).toContainText("已过期，不能再批准", { timeout: 9000 });
    await expect(button(card(page), "批准")).toBeDisabled();
    await expect(button(card(page), "拒绝")).toBeEnabled();
    await capture(page, "expired");
    await page.waitForTimeout(500);
    expect(sent).toEqual([]);
    expect(await waiting(request)).toBe(1);
  });
});
