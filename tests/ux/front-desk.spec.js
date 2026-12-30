import { test, expect, capture } from "./fixture.js";

// 总台主会话：在设置里打开，首页没点名的话都进同一条，派出去的会回来，没处理的看得到。
const box = (page) => page.locator("main textarea:visible");
const button = (page, name) => page.getByRole("button", { name, exact: true });
const tool = (name, args) => `[FAKE:TOOL:alex_desk_${name}:${JSON.stringify(args)}]`;
const settle = (as, note) => tool("settle", { items: [{ event_id: "$EVENT", as, note }] });
const deskOf = async (page) => page.evaluate(async () => (await fetch("/api/v1/desk", { headers: { "X-Alex-Web": "1" } })).json());

async function say(page, words) {
  await box(page).fill(words);
  const sent = page.waitForRequest(/\/api\/v1\/intake\/send$/);
  await button(page, "发送").click();
  const request = await sent;
  const res = await (await request.response()).json();
  return { body: request.postDataJSON(), thread: res.thread_id };
}

async function switchOn(page) {
  await page.goto("/settings?section=desk");
  const on = page.getByRole("switch", { name: "总台主会话" });
  await expect(on).not.toBeChecked();
  await on.click();
  await expect(on).toBeChecked();
  await expect(on).toBeEnabled(); // 存下了
  await page.reload();
  await expect(on).toBeChecked();
}

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`打开总台主会话，几句话进同一条，派出去的事回来报，插队只认那个按钮 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 860 });
      await switchOn(page);
      await capture(page, "switch");
      await page.goto("/");
      const start = (part, title) => tool("start", { event_id: "$EVENT", part, title, task: title, done_when: title + "，能打开看" });
      const first = await say(page, "这两件分别做 " + start(1, "写值班手册") + start(2, "对三月账单") + settle("done"));
      expect(first.body.urgent).toBeUndefined();
      const desk = await deskOf(page);
      expect(desk.thread_id).toBe(first.thread);
      // 两件各开一条，标题在对话清单里。
      const titles = () => page.evaluate(async () => (await (await fetch("/api/v1/threads")).json()).threads.map((t) => t.Title));
      await expect.poll(titles, { timeout: 20_000 }).toEqual(expect.arrayContaining(["写值班手册", "对三月账单"]));
      // 做完的回到总台：Alex 叫它起来，写着是为什么。
      await page.goto("/c/" + first.thread);
      await expect(page.getByText("派出的事做完了 2 件。", { exact: true })).toBeVisible({ timeout: 30_000 });
      await capture(page, "reports");

      await page.goto("/");
      if (width < 768) {
        await page.locator("[data-composer-add]").click();
        await page.getByRole("menuitemradio", { name: /^插队/ }).or(page.getByRole("menuitem", { name: /^插队/ })).first().click();
      } else {
        const ground = () => page.locator("[data-cut-in]").evaluate((el) => getComputedStyle(el).backgroundColor);
        const before = await ground();
        await page.locator("[data-cut-in]").click();
        await expect(page.locator("[data-cut-in]")).toHaveAttribute("aria-pressed", "true");
        await page.mouse.move(700, 200); // 不是指着它才有的颜色
        await expect.poll(ground).not.toBe(before);
        await capture(page, "cut-in");
      }
      const urgent = await say(page, "插队先说明天几点出发 " + settle("done"));
      expect(urgent.body.urgent).toBe(true);
      expect(urgent.thread).toBe(first.thread);
      // 只管这一句。
      expect((await say(page, "再问一句 " + settle("done"))).body.urgent).toBeUndefined();
    });

    test(`总台没处理的那件，本人在首页看得到，也能说不用办了 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 860 });
      await switchOn(page);
      await page.goto("/");
      await say(page, "查一下发票抬头");
      const line = page.locator("[data-desk-line]");
      const count = line.getByRole("button", { name: "总台：没处理 1 件" });
      await expect(count).toBeVisible({ timeout: 30_000 });
      await count.click();
      await expect(line.locator("[data-desk-item=unhandled]")).toContainText("你说的「查一下发票抬头」");
      await expect(line.locator("[data-desk-item=unhandled]")).toBeInViewport({ ratio: 1 });
      await capture(page, "lying");
      await line.getByRole("button", { name: "不用办了" }).click();
      await expect(line).toHaveCount(0);
      await page.goto("/c/" + (await deskOf(page)).thread_id);
      await expect(page.getByText("这几件我没处理，还在收件箱里")).toBeVisible();
    });

    test(`口头让停一件，点了按钮才停，只停那一件 ${entry} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 860 });
      await switchOn(page);
      await page.goto("/");
      // 只让派出去的一直在做：方括号写成转义，总台那一轮自己认不出这个暗号。
      const start = (part, title) => tool("start", { event_id: "$EVENT", part, title, task: title + " HOLD", done_when: title }).replace("HOLD", "\\u005bFAKE:STREAM:HOLD]");
      await say(page, "这两件分别做 " + start(1, "写值班手册") + start(2, "对三月账单") + settle("done"));
      const threads = () => page.evaluate(async () => (await (await fetch("/api/v1/threads")).json()).threads.map((t) => ({ id: t.ID, title: t.Title, status: t.Status })));
      const status = async (title) => (await threads()).find((t) => t.title === title)?.status;
      await expect.poll(() => status("对三月账单")).toBe("running");
      const { id } = (await threads()).find((t) => t.title === "对三月账单");
      // 话里写着对话编号就直达那条，这里要的是交给总台。
      await say(page, "第二件停掉 " + tool("stop", { thread_ids: [id] }).replace("thr_", "\\u0074hr_") + settle("waiting", "等他点"));
      const ask = page.getByRole("region", { name: "等你选：要停掉《对三月账单》吗？点了才停。" }).first();
      await expect(ask).toBeVisible({ timeout: 20_000 });
      expect(await status("对三月账单")).toBe("running");
      await capture(page, "confirm-stop");
      await ask.getByRole("button", { name: /^停掉《对三月账单》/ }).click();
      await expect.poll(() => status("对三月账单")).toBe("interrupted");
      expect(await status("写值班手册")).toBe("running");
    });
  });
}
