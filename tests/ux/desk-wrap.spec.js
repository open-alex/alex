import { test, expect, capture, settledPanel } from "./fixture.js";
import { count, fits, here, inPanel, matter, nothing, openBar, panel, tally, unfoldHere, openMade } from "./home.js";
import { asks } from "./tools.js";
import { counts, only } from "./sidebar.js";
import { batch, group, inGroup, more, nextStep, openItem, part } from "./items.js";

test.use({ entry: "domain", sealed: true });

const button = (root, name) => root.getByRole("button", { name, exact: true });
const wrap = (text, reply, items) => asks(text, "wrap", items) + " [FAKE:SAY:" + reply + "]";

async function replay(request) {
  expect((await request.put("/api/v1/classifier", { data: { on: false, candidates: [] } })).ok()).toBeTruthy();
  return async (prompt, thread_id) => {
    const sent = await request.post("/api/v1/chat/send", { data: { harness: "fake", prompt, thread_id } });
    expect(sent.ok(), await sent.text()).toBeTruthy();
    const id = (await sent.json()).thread_id;
    await expect.poll(async () => (await (await request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe("completed");
    return id;
  };
}

for (const width of [1440, 390]) {
  test("首页逐条处理承诺、剩余范围、旧话题和本人动作 " + width, async ({ page, request, site }) => {
    test.setTimeout(60_000);
    await page.setViewportSize({ width, height: 900 });
    const send = await replay(request);
    const first = await send(wrap("检查报价单", "我会核对。", { pending: ["核对报价单的税率"] }));
    await send(wrap("复查附件", "日期已对过。最后还剩运费和币种。", { pending: ["复核运费", "核对币种", "复核运费"] }), first);
    await send("换个话题，今天星期几？ [FAKE:SAY:周四。]", first);
    await send(wrap("准备寄件", "请补一下地址。", { need_owner: ["补充收货地址"] }));
    await send("整理清单 [FAKE:PUSH] [FAKE:SAY:我会核对。]");
    await send("纯问答 [FAKE:SAY:我会核对。]");
    await send(asks("两小时后核对回执", "wait", { until: "time", seconds: 7200, then: "核对回执" }));
    await site.restart();
    await page.goto("/");
    await openBar(page);
    const row = (title) => here(page, title), stuck = inPanel(page, "stuck");
    await expect(inPanel(page, "you").locator("[data-item]")).toHaveText([/补充收货地址/]);
    await expect(stuck.locator("[data-item]")).toHaveCount(3);
    for (const title of ["核对报价单的税率", "复核运费", "核对币种"]) await expect(row(title), "说了两遍的只列一件").toHaveCount(1);
    // 答完了只是没写收尾登记，不是没做完，和纯问答一样列在完成里。
    for (const title of ["整理清单", "纯问答"]) await expect(panel(page)).not.toContainText(title);
    await expect(panel(page).getByRole("link", { name: "还有 1 件在等条件或没开始" })).toBeVisible();
    const state = await (await request.get("/api/v1/progress")).json();
    expect(state.conditions.filter(w => w.state === "waiting" && w.id)).toHaveLength(1);
    await settledPanel(panel(page), { parentDialog: width === 390 });
    await fits(page);
    await capture(page, "wrap-" + width);
    // 每件点开都写着为什么在这里、每个按钮点了会怎样。
    const asked = await unfoldHere(page, "补充收货地址");
    await expect(asked.locator("[data-how]")).toHaveText("要你做的就是上面这件。办好了点「完成」，有话要说就去对话里答复。");
    await capture(page, "how-you-" + width);
    const stopped = await unfoldHere(page, "核对报价单的税率");
    await expect(stopped.locator("[data-next]")).toContainText("停下了，没有在接着做");
    await expect(button(stopped, "继续"), "不像是推荐他点的").toHaveAttribute("class", await button(stopped, "完成").getAttribute("class"));
    await expect(stopped.locator("[data-how]")).toHaveText("点「继续」，Alex 在原对话里接着做。已经办好点「完成」，不做了点「放下」。");
    await settledPanel(panel(page), { parentDialog: width === 390 });
    await fits(page);
    await capture(page, "how-stuck-" + width);
    const sent = page.waitForRequest(r => r.url().endsWith("/chat/send") && r.method() === "POST");
    await button(stopped, "继续").click();
    expect((await sent).postDataJSON()).toMatchObject({ thread_id: first, prompt: "继续处理「核对报价单的税率」", goes_on: true });
    for (const [title, action] of [["复核运费", "完成"], ["核对币种", "放下"], ["补充收货地址", "完成"], ["核对报价单的税率", "完成"]]) {
      await button(await unfoldHere(page, title), action).click();
      await expect(row(title)).toHaveCount(0);
    }
    await nothing(page);
    await openItem(page, "整理清单", { view: "done", state: "done" });
    await openItem(page, "核对回执", { view: "going", state: "wait" });
    await more(page, "放下");
    await expect(page.locator("[data-item-page][data-state=off]")).toBeVisible();
    await page.goto("/missions?view=going");
    await expect(page.getByRole("tab", { name: /^进行中/, selected: true })).toBeVisible();
    await expect(group(page, "wait")).toHaveCount(0);
  });
}

// The same scale as a busy desk. Remainders have their own actions even
// when several of them came from the same conversation.
async function busyDesk(page) {
  const since = n => new Date(Date.now() - (n + 1) * 60000).toISOString();
  const long = "确认支付页性能优化的上线范围，核对移动端和桌面端使用同一批订单回放后的首屏数据，明确是否保留旧版结算入口，并在本周五之前把最终验收结论和各端负责人名单发给项目组。".slice(0, 80);
  const item = (state, title, i, extra = {}) => matter("item-" + i, state, title, { since: since(i), ...extra });
  const desk = [
    ...["确认周五的发版窗口", long, "补充测试订单的收货地址"].map((title, i) => item("owner", title, i, { remainder: "need_owner" })),
    item("doing", "回放移动端支付请求", 3),
    item("waiting", "明早九点复查支付成功率", 4, { input: "msg_4" }),
    ...["核对订单导出时区", "同步退款接口文档", "对齐移动端的优惠金额", "检查退款通知的投递记录", "补上库存校验的回归用例"].map((title, i) =>
      item("failed", title, i + 5, i === 1 ? { remainder: "missing" } : { remainder: "pending" })),
    ...Array.from({ length: 44 }, (_, i) => item("replied", ["首屏耗时分析", "登录兼容性检查", "库存服务运行报告", "本周交付清单"][i % 4] + " · " + (i + 1), i + 10, { input: "msg_" + i })),
  ];
  const doing = [{ ...desk[3], matter: desk[3].id, phase: "running", detail: "正在核对第二批订单" }];
  await page.route("**/api/v1/progress", async route => {
    const data = await (await route.fetch()).json();
    await route.fulfill({ json: { ...data, desk, doing, owner: [], interrupted: [], waiting: [], idle: [] } });
  });
  return long;
}

for (const width of [1440, 390]) {
  const phone = width === 390;
  test.describe("大清单 " + width, () => {
    test.use({ viewport: { width, height: phone ? 844 : 900 }, hasTouch: phone });

    test("等你和没做完在前，长标题点开看得全，每件的按钮都能点到，整组一起收在事项页", async ({ page }) => {
      test.setTimeout(60000); // Opens every row in the pane.
      const long = await busyDesk(page);
      expect(long).toHaveLength(80);
      await page.goto("/");
      await expect(count(page, "needs")).toHaveText(tally("要你处理", 3));
      const list = await openBar(page), rows = (state) => inPanel(page, state).locator("[data-item]");
      await settledPanel(list, { parentDialog: phone });
      expect(await list.locator("[data-item-group]").evaluateAll(all => all.map(el => el.dataset.itemGroup))).toEqual(["you", "stuck", "doing", "review"]);
      await expect(rows("you")).toHaveCount(3);
      await expect(rows("stuck")).toHaveCount(3);
      await expect(rows("review"), "有结果的不催他，先收着").toHaveCount(0);
      await expect(inPanel(page, "review").locator("[data-count]")).toHaveText("44");
      await capture(page, "busy-" + width);
      await openMade(page);
      await expect(rows("review")).toHaveCount(5);
      // 一行里写不下的标题，点开那一件看得到全文，不靠指着看。
      const wide = await unfoldHere(page, long);
      await expect.poll(() => wide.evaluate((el, long) => [...el.querySelectorAll("*")].some((one) => one.textContent === long && one.scrollWidth <= one.clientWidth + 1), long)).toBe(true);
      await button(inPanel(page, "stuck"), "另外 2 件").click();
      await expect(rows("stuck")).toHaveCount(5);
      await fits(page);
      // Do not mutate the fixture. The real write and readback are covered above.
      for (const state of ["you", "stuck", "review"]) for (const id of await rows(state).evaluateAll(all => all.map(el => el.dataset.item))) {
        const row = here(page).filter({ has: page.locator(`[data-item="${id}"]`) });
        await row.locator("button[aria-expanded]").first().click();
        for (const name of ["完成", "放下"]) await button(row, name).click({ trial: true });
      }

      await page.goto("/missions?view=all");
      const bar = await batch(page), review = group(page, "review"), all = (name) => page.getByRole("checkbox", { name: "全选" + name });
      await all("有结果").check();
      await expect(bar).toContainText("已选 44 件");
      await review.locator("[data-item]").first().getByRole("checkbox").uncheck();
      await expect(bar).toContainText("已选 43 件");
      await all("有结果").check();
      await all("没做完").check();
      await expect(bar).toContainText("已选 49 件");
      await button(bar, "完成").click({ trial: true });
      await button(bar, "放下").click({ trial: true });
      await capture(page, "whole-" + width);
      await all("有结果").uncheck();
      await expect(bar).toContainText("已选 5 件");
      await button(bar, "退出").click();
      await expect(bar).toHaveCount(0);
    });
  });
}

for (const width of [1440, 390]) {
  test("三轮改口只列一件，等你能定位原回复并拆开 " + width, async ({ page, request }) => {
    await page.setViewportSize({ width, height: 900 });
    const send = await replay(request);
    const tid = await send(wrap("安排开放日", "请选周六或周日。", { need_owner: ["决定展览日期"] }));
    const read = async () => {
      const data = await (await request.get("/api/v1/progress")).json();
      return (data.desk ?? data.home).filter(it => it.remainder);
    };
    const [first] = await read();
    const ref = "#" + first.id.slice(4, 12);
    await send(wrap("再看看场地", "两天都有空。", { pending: [ref + " 核实可用日期"] }), tid);
    const quote = "请你决定开放日选周六还是周日。";
    await send(wrap("确认时间", quote, { need_owner: [ref + " 先核实开放日"], pending: ["预订展厅音响"] }), tid);
    expect((await request.patch("/api/v1/threads/" + tid, { data: { title: "展览筹备" } })).ok()).toBeTruthy();
    const all = await read();
    expect(all).toHaveLength(2);
    const item = all.find(it => it.state === "owner");
    expect(item).toMatchObject({ id: first.id, since: first.since, title: "先核实开放日", quote, source: "展览筹备" });
    expect(item.history.map(v => v.title)).toEqual(["决定展览日期", "核实可用日期"]);
    const detail = await (await request.get("/api/v1/threads/" + tid)).json();
    expect(detail.messages.find(m => m.ID === item.reply)?.Content).toBe(quote);
    const check = async parent => {
      const row = parent.locator("[data-remainder=need_owner]");
      await expect(row).toHaveCount(1);
      await expect(row).toContainText("展览筹备");
      await expect(row).toContainText(quote);
      await expect(row.locator("time")).toHaveAttribute("datetime", first.since);
      await expect(row.locator("a").first()).toHaveAttribute("href", "/c/" + tid + "?reply=" + item.reply);
      for (const name of ["完成", "放下", "继续"]) await expect(button(row, name)).toBeVisible();
      return row;
    };
    await page.goto("/");
    await openBar(page);
    const home = await unfoldHere(page, "先核实开放日");
    await expect(home).toContainText(quote);
    await expect(home.locator("[data-waited]")).toHaveAttribute("datetime", first.since);
    await expect(home.getByRole("link", { name: "去对话里答复" })).toHaveAttribute("href", "/c/" + tid + "?reply=" + item.reply);
    for (const name of ["完成", "放下"]) await expect(button(home, name)).toBeVisible();
    await capture(page, "home-" + width);
    await page.goto("/");
    if (width === 390) await button(page.locator(".mob-bnav"), "对话").click();
    await counts(page, "等你", 1);
    await only(page, "等你");
    const left = await check(page.locator(".hm-tree-list"));
    await settledPanel(left, { parentDialog: width === 390 });
    for (const colorScheme of ["light", "dark"]) {
      await page.emulateMedia({ colorScheme });
      await expect(page.locator("html")).toHaveAttribute("data-theme", colorScheme);
      await expect.poll(() => left.locator(".ax-task-link > span").evaluate(el => {
        const [r] = getComputedStyle(el).color.match(/\d+/g).map(Number);
        return r > 128 ? "dark" : "light";
      })).toBe(colorScheme);
      await settledPanel(left);
      await capture(page, "left-" + width + "-" + colorScheme);
    }
    await left.locator("a").first().click();
    await expect(page).toHaveURL(new RegExp("/c/" + tid + "[?]reply=" + item.reply));
    await expect(page.getByText(quote, { exact: true }).filter({ visible: true }).last()).toBeInViewport();
    // Both progress views must provide the same controls.
    if (width === 1440) expect((await request.put("/api/v1/desk", { data: { on: true } })).ok()).toBeTruthy();
    await page.goto("/progress?show=owner");
    const listed = inGroup(page, "you");
    await expect(listed).toHaveCount(1);
    // 改口的三轮是一件，没订的音响是另一件，在「没做完」里。页签上的数是列着的行数。
    await expect(inGroup(page, "stuck")).toHaveText(/预订展厅音响/);
    await expect(page.getByRole("tab", { name: /^待收尾/ })).toHaveText("待收尾2");
    await openItem(page, "先核实开放日", { view: "all", state: "you" });
    await expect(inGroup(page, "done").filter({ hasText: "开放日" })).toHaveCount(0);
    const row = nextStep(page);
    await expect(row).toContainText(quote);
    await expect(row.locator("[data-waited]")).toHaveAttribute("datetime", first.since);
    await expect(row.getByRole("link", { name: "去对话里答复" })).toHaveAttribute("href", "/c/" + tid + "?reply=" + item.reply);
    for (const name of ["完成", "放下"]) await expect(button(row, name)).toBeVisible();
    await button(row, "其他处理").click();
    await expect(page.getByRole("menuitem", { name: "继续" })).toBeVisible();
    await page.keyboard.press("Escape");
    await capture(page, "progress-" + width);
    const talk = await part(page, "对话与来源");
    await expect(talk).toContainText("展览筹备");
    await expect(talk).toContainText("决定展览日期");
    await button(talk, "拆开").click();
    await page.goto("/missions");
    await expect(listed).toHaveCount(2);
    await openItem(page, "决定展览日期", { view: "mine", state: "you" });
    await button(nextStep(page), "放下").click();
    await page.goto("/missions");
    await expect(listed).toHaveCount(1);
    await listed.getByRole("button").click();
    await button(nextStep(page), "完成").click();
    await page.goto("/missions");
    await expect(page.getByRole("tab", { name: /^待收尾/ })).toBeVisible();
    await expect(listed).toHaveCount(0);
    expect((await read()).map(x => x.title).sort()).toEqual(["核实可用日期", "预订展厅音响"].sort());
  });
}

for (const width of [1440, 390]) {
  test("左栏等你：处理按钮分得开，长话只露三行，不重复也不露记号 " + width, async ({ page, request }) => {
    await page.setViewportSize({ width, height: 900 });
    const send = await replay(request), title = "展厅换场地申请";
    const said = "> 看了下，主要不是场地紧，是整体预算已经超了，换一个展厅也一样，先不用改场地重提。" + "麻烦先补一下人数、时长和布展的测算依据，原单这边继续看。".repeat(4);
    const tid = await send(wrap("回复场地申请", said, { need_owner: [title] }));
    expect((await request.patch("/api/v1/threads/" + tid, { data: { title } })).ok()).toBeTruthy();
    await page.goto("/");
    if (width === 390) await button(page.locator(".mob-bnav"), "对话").click();
    await only(page, "等你");
    const row = page.locator(".hm-tree-list [data-remainder=need_owner]");
    await settledPanel(row, { parentDialog: width === 390 });
    await capture(page, "left-acts-" + width);
    await expect(row.getByText(title, { exact: true }), "对话和事情同名时只写一遍").toHaveCount(1);
    const quote = row.locator("q");
    await expect(quote).toHaveText(/^看了下/);
    expect(await quote.evaluate((el) => Math.round(el.clientHeight / parseFloat(getComputedStyle(el).lineHeight)))).toBe(3);
    const boxes = [];
    for (const name of ["完成", "继续", "放下"]) {
      await button(row, name).click({ trial: true });
      boxes.push(await button(row, name).boundingBox());
    }
    for (const [i, box] of boxes.entries()) {
      expect(box.height, "按得到").toBeGreaterThanOrEqual(width === 390 ? 40 : 24);
      if (i) expect(box.x - boxes[i - 1].x - boxes[i - 1].width, "两个按钮之间留空").toBeGreaterThanOrEqual(4);
    }
    for (const name of ["完成", "继续"]) expect(await button(row, name).evaluate((el) => parseFloat(getComputedStyle(el).borderTopWidth)), "看得出是按钮").toBeGreaterThan(0);
    await button(row, "完成").click();
    await expect(row).toHaveCount(0);
  });
}

test("左栏等你：标题自己说清了要做什么，就不把回答里的同一句再说一遍，也不把他的原话当成之前的说法", async ({ page, request }) => {
  const send = await replay(request);
  const title = "在这台设备已打开的窗口里登录一次，登好后回这条对话说一声，我再按电脑和手机两种宽度看真实首页，看完把结果写在这里，顺便核对有没有多出未读，再把两张截图放进来";
  const tid = await send("怎么登录页一直转 [FAKE:PUSH] [FAKE:SAY:在查。]");
  await send(wrap("接着看", "还要您做一步：" + title, { need_owner: [title] }), tid);
  await page.goto("/");
  await only(page, "等你");
  const row = page.locator(".hm-tree-list [data-remainder=need_owner]"), name = row.getByText(title, { exact: true });
  await settledPanel(row);
  await capture(page, "left-long");
  expect(await name.evaluate((el) => Math.round(el.clientHeight / parseFloat(getComputedStyle(el).lineHeight)))).toBe(3);
  await expect(name, "全文停一下就能看到").toHaveAttribute("title", title);
  await expect(row.locator("q")).toHaveCount(0);
  await expect(row).not.toContainText("之前的说法");
});

for (const width of [1440, 390]) {
  test("按编号办完后，首页和事项页的等你都只留未答的事 " + width, async ({ page, request }) => {
    await page.setViewportSize({ width, height: 900 });
    const send = await replay(request);
    const tid = await send(wrap("安排开放日", "请定日期和预算。", { need_owner: ["选开放日期", "确认展览预算"] }));
    const read = async () => {
      const p = await (await request.get("/api/v1/progress")).json();
      return (p.desk ?? p.home).filter(it => it.state === "owner");
    };
    const date = (await read()).find(it => it.title === "选开放日期");
    const ref = "#" + date.id.slice(4, 12);
    await page.goto("/");
    await openBar(page);
    const owner = inPanel(page, "you").locator("[data-item]");
    await expect(owner).toHaveCount(2);
    await unfoldHere(page, "选开放日期");
    await send(wrap("选周日", "已经订好。", { pending: [ref + "! 已预订周日"] }), tid);
    await expect(here(page, "已预订周日"), "正看着的那件不挪走，就地换成新的说法").toBeVisible();
    await page.reload();
    await openBar(page);
    await openMade(page);
    await expect(inPanel(page, "review").locator("[data-item]"), "办完的等他看过").toHaveText([/已预订周日/]);
    await expect((await unfoldHere(page, "已预订周日")).locator("[data-how]")).toHaveText("看过没问题点「完成」，要改点「退回修改」。");
    await expect(owner).toHaveText([/确认展览预算/]);
    await settledPanel(panel(page), { parentDialog: width === 390 });
    await capture(page, "owner-home-" + width);
    await page.goto("/progress?show=owner");
    const listed = inGroup(page, "you");
    await expect(listed).toHaveCount(1);
    await expect(listed).toContainText("确认展览预算");
    await page.reload();
    await expect(listed).toHaveCount(1);
    await expect(listed).toContainText("确认展览预算");
    await capture(page, "owner-progress-" + width);
    const budget = (await read()).find(it => it.title === "确认展览预算");
    await send(wrap("预算三万", "已按三万排好。", { need_owner: ["#" + budget.id.slice(4, 12) + " ! 预算已按三万排好，不用你操作"] }), tid);
    await page.reload();
    await expect(inGroup(page, "review").filter({ hasText: "预算已按三万排好，不用你操作" }), "写明办完了的等他看过").toHaveCount(1);
    await expect(listed, "不再等他").toHaveCount(0);
  });
}

// 他选了「先不提交」，那条登记还在「没做完」里标红。
for (const width of [1440, 390]) {
  test("他定了先放着的不算没做完，在等条件里查得到，之后又有新情况再提醒 " + width, async ({ page, request }) => {
    await page.setViewportSize({ width, height: 900 });
    const send = await replay(request), done = "三处文档已改好，还没有提交", left = "三处文档先不提交，留在本机 ~/work/docs", anew = "第三处又改了一版，链接检查没过";
    const tid = await send(wrap("把文档改对", "改好了，要提交吗？", { pending: [done] }));
    const ref = "#" + (await (await request.get("/api/v1/progress")).json()).home.find((it) => it.title === done).id.slice(4, 12);
    await page.goto("/missions");
    await expect(inGroup(page, "stuck")).toHaveText(new RegExp(done));

    await send(wrap("先不提交", "好，不提交。", { pending: [ref + "~ " + left] }), tid);
    await page.goto("/missions?view=all");
    await expect(inGroup(page, "wait")).toContainText(left);
    await expect(group(page, "stuck")).toHaveCount(0);
    await page.goto("/");
    await nothing(page);
    await openItem(page, left, { view: "going", state: "wait" });
    await expect(nextStep(page)).toContainText("你定了先放着，有新情况再提醒。");
    for (const name of ["继续", "完成", "放下"]) await expect(button(nextStep(page), name)).toBeVisible();
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    await capture(page, "left-alone-" + width);

    await send(wrap("再核对第三处", "没过。", { pending: [ref + " " + anew] }), tid);
    await page.goto("/missions");
    await expect(inGroup(page, "stuck")).toHaveText(new RegExp(anew));
  });
}
