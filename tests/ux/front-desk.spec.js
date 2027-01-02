import { join } from "node:path";
import { openFixtureDatabase } from "./fixture-db.js";
import { test, expect, capture } from "./fixture.js";
import { decider, useDecider } from "./decider.js";
import { mine, answers, place, openBar, unfoldHere, here, inPanel, panel, shutBar, openMade } from "./home.js";
import { seek, showAll } from "./sidebar.js";
import { choose, inGroup, nextStep, openItem } from "./items.js";

// 空闲时总台接着听下一句，派出去的会回来，内部处置留在收件箱。忙时换接待的场景见 busy-followups。
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const button = (page, name) => page.getByRole("button", { name, exact: true });
const tool = (name, args) => `[FAKE:TOOL:alex_desk_${name}:${JSON.stringify(args)}]`;
const settle = (as, note) => tool("settle", { items: [{ event_id: "$EVENT", as, note }] });
const deskOf = async (page) => page.evaluate(async () => (await fetch("/api/v1/desk", { headers: { "X-Alex-Web": "1" } })).json());
const detail = (page, id) => page.evaluate(async (id) => (await fetch("/api/v1/threads/" + id, { headers: { "X-Alex-Web": "1" } })).json(), id);
const idle = (page, id) => expect.poll(async () => (await detail(page, id)).thread.Status).toBe("completed");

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
  await expect(page.getByText("默认会做到上线并核实。只有删除数据、改密钥或权限、花钱、对外发布需要你点头。")).toBeVisible();
  await on.click();
  await expect(on).toBeChecked();
  await expect(on).toBeEnabled(); // 存下了
  await page.reload();
  await expect(on).toBeChecked();
}

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(() => {
    test.use({ entry });

    test(`打开总台主会话，几句话进同一条，派出去的事回来报，插话只认那个按钮 ${entry} ${width}`, async ({ page }) => {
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
      // 等实际的唤醒轮次答完再读首页，避免在汇报还没到时就判定它没有出现。
      await expect.poll(async () => (await detail(page, first.thread)).messages.filter((m) => m.SenderType === "assistant").length).toBeGreaterThan(1);
      // 派出两件，接待位的转述和唤醒不再多算一件。
      await page.goto("/c/" + first.thread);
      await openBar(page);
      await openMade(page);
      await expect(here(page)).toHaveCount(2);
      for (const title of ["写值班手册", "对三月账单"]) await expect(here(page, title)).toHaveCount(1);
      await expect(page.locator("[data-timeline]")).not.toContainText("派出的事做完了 2 件。");
      await capture(page, "reports");

      await page.goto("/");
      if (width < 768) {
        await page.locator("[data-composer-add]").click();
        await page.getByRole("menuitemradio", { name: /^插话/ }).or(page.getByRole("menuitem", { name: /^插话/ })).first().click();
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

    test(`没发出去的话在等你里合到同一件，逐句删除或重发 ${entry} ${width}`, async ({ page, request, hubHome }) => {
      await page.setViewportSize({ width, height: 860 });
      await switchOn(page);
      const sent = await request.post("/api/v1/chat/send", { data: { harness: "fake", prompt: "整理交接手册" } });
      const { thread_id } = await sent.json();
      await idle(page, thread_id);
      // 老记录没有停止标记。两句都要留下，不能按对话只取最后一句。
      const db = openFixtureDatabase(join(hubHome, "alex.db"));
      try {
        const add = db.prepare("INSERT INTO instructions(id,source,item,queue_json,updated_at) VALUES(?,'followup',?,?,?)");
        for (const [i, prompt] of ["删掉这一句", "补上目录和日期"].entries()) {
          const at = new Date().toISOString();
          const item = { id: "flw_" + i, message: "msg_" + i, thread_id, status: "unsent", enqueued_at: at,
            instruction: prompt, error: "不确定设备有没有收到" };
          const kept = { request: { thread_id, channel: "web", harness: "fake", prompt }, owner: "web-owner" };
          add.run(item.id, JSON.stringify(item), JSON.stringify(kept), at);
        }
      } finally { db.close(); }
      await page.goto("/");
      await openBar(page);
      const matter = here(page);
      await expect(matter).toHaveCount(1);
      await expect(matter).toContainText("整理交接手册");
      await expect(matter.locator(`a[href="/c/${thread_id}"]`).first()).toBeVisible();
      const words = matter.locator("[data-unsent]");
      await expect(words).toHaveCount(2);
      await expect(words.first()).toContainText("不确定设备有没有收到");
      await expect(words.last()).toContainText("补上目录和日期");
      await expect(button(words.first(), "删除")).toBeInViewport();
      await expect(button(words.last(), "重发")).toBeInViewport();
      await capture(page, "unsent-on-desk");
      await button(words.filter({ hasText: "删掉这一句" }), "删除").click();
      await expect(words).toHaveCount(1);
      await expect(page.locator("main .composer-editor [role=textbox]").first()).toHaveValue("删掉这一句");
      await expect(words).toContainText("补上目录和日期");
      await button(words, "重发").click();
      await expect(words).toHaveCount(0);
      await page.goto("/c/" + thread_id);
      await expect(page.locator("[data-turn-answer]").filter({ hasText: "ack: 补上目录和日期" })).toBeVisible();
      await expect(page.locator("[data-turn-answer]").filter({ hasText: "ack: 删掉这一句" })).toHaveCount(0);
    });

    test(`内部处置不上首页，只有明确的问题等你选 ${entry} ${width}`, async ({ page, request }) => {
      await page.setViewportSize({ width, height: 860 });
      await switchOn(page);
      await page.goto("/");
      await say(page, "查一下发票抬头");
      await expect.poll(async () => (await deskOf(page)).items.map((it) => it.state), { timeout: 15000 }).toContain("unhandled");
      expect((await request.post("/api/v1/chat/send", { data: { harness: "fake", prompt: "核对报表 [FAKE:FAIL:protocol_error:0:unexpected frame]" } })).ok()).toBeTruthy();
      await page.reload();
      await openBar(page);
      await expect(inPanel(page, "stuck")).toContainText("核对报表");
      await expect(inPanel(page, "you")).toHaveCount(0);
      await expect(page.locator("[data-desk-line], [data-desk-item]")).toHaveCount(0);
      await expect(page.locator("[data-timeline]")).not.toContainText("还在收件箱里");
      await shutBar(page);
      const question = "导出哪种格式？";
      const options = [{ name: "表格", result: "可以再编辑" }, { name: "图片", result: "只能查看" }];
      await say(page, "发票导出 [FAKE:TOOL:alex_ask_owner:" + JSON.stringify({ question, options, recommended: "表格" }) + "] " + settle("waiting", "内部处置记录"));
      await expect(page.locator("section[data-choice]")).toBeVisible();
      await openBar(page);
      const choice = inPanel(page, "you");
      await expect(choice.locator("[data-item]")).toHaveCount(1);
      await unfoldHere(page, question);
      await expect(choice).toContainText("只能查看");
      const pick = choice.getByRole("radio", { name: /^表格/ });
      await expect(pick).toHaveAccessibleName(/推荐.*可以再编辑/);
      await expect(pick).toBeInViewport();
      await expect(panel(page)).not.toContainText("内部处置记录");
      await capture(page, "desk-choice");
      await page.getByRole("link", { name: "全部事项" }).click();
      const owner = inGroup(page, "you"), failed = inGroup(page, "stuck");
      await expect(owner).toHaveCount(1);
      await expect(owner).toContainText(question);
      await expect(failed).toHaveCount(1);
      await expect(failed).toContainText("核对报表");
      await openItem(page, "核对报表", { view: "mine", state: "stuck" });
      await expect(nextStep(page).getByRole("button", { name: /^(接着做|继续)$/ }).first()).toBeVisible();
      await page.goto("/missions");
      await owner.getByRole("button").click();
      await expect(nextStep(page)).toContainText(question);
      await expect(nextStep(page).getByRole("radio", { name: /^表格/ })).toBeVisible();
      await capture(page, "progress-choice-failure");
      await page.goto("/");
      await openBar(page);
      await choose(await unfoldHere(page, question), "表格");
      await expect(pick).toHaveCount(0);
      await shutBar(page);
      await expect(mine(page, "选了「表格」")).toBeVisible();
      await page.goto("/settings?section=desk");
      const inbox = page.locator("[data-desk-inbox]");
      const unhandled = inbox.locator("[data-desk-item=unhandled]").filter({ hasText: "查一下发票抬头" });
      // 设置页用不到首页那套样式：标题和按钮各占一行字的高度，页面不横向撑破。
      const height = async (part) => (await part.boundingBox()).height;
      expect(await height(inbox.getByRole("heading", { name: /^总台/ }))).toBeLessThan(28);
      expect(await height(unhandled.getByRole("button", { name: "不用办了" }))).toBeLessThan(40);
      await expect(unhandled.getByRole("button", { name: "不用办了" })).toBeInViewport();
      expect(await height(inbox.locator("svg").first()), "记号不会撑成一大块").toBeLessThan(18);
      await capture(page, "desk-inbox");
      await unhandled.getByRole("button", { name: "不用办了" }).click();
      await expect(unhandled).toHaveCount(0);
    });

    test(`口头让停一件，点了按钮才停，只停那一件 ${entry} ${width}`, async ({ page, request }) => {
      await page.setViewportSize({ width, height: 860 });
      await switchOn(page);
      // 两件一直在做，总台还要有位子回话；核数少的机器默认只有两个。
      expect((await request.patch("/api/v1/nodes/local", { data: { turns: 4 } })).ok()).toBeTruthy();
      await page.goto("/");
      // 只让派出去的一直在做：方括号写成转义，总台那一轮自己认不出这个暗号。
      const start = (part, title) => tool("start", { event_id: "$EVENT", part, title, task: title + " HOLD", done_when: title }).replace("HOLD", "\\u005bFAKE:STREAM:HOLD]");
      const desk = (await say(page, "这两件分别做 " + start(1, "写值班手册") + start(2, "对三月账单") + settle("done"))).thread;
      const threads = () => page.evaluate(async () => (await (await fetch("/api/v1/threads")).json()).threads.map((t) => ({ id: t.ID, title: t.Title, status: t.Status })));
      const status = async (title) => (await threads()).find((t) => t.title === title)?.status;
      await expect.poll(() => status("对三月账单")).toBe("running");
      const { id } = (await threads()).find((t) => t.title === "对三月账单");
      await idle(page, desk); // 总台那一轮还没完，下一句就插进去了，不另起一轮
      // 话里写着对话编号就直达那条，这里要的是交给总台。
      await say(page, "第二件停掉 " + tool("stop", { thread_ids: [id] }).replace("thr_", "\\u0074hr_") + settle("waiting", "等他点"));
      const ask = page.getByRole("region", { name: "等你选：要停掉《对三月账单》吗？点了才停。" }).first();
      await expect(ask).toBeVisible({ timeout: 20_000 });
      expect(await status("对三月账单")).toBe("running");
      await openBar(page);
      await expect(here(page)).toHaveCount(2);
      const deciding = await unfoldHere(page, "对三月账单");
      await expect(deciding.getByRole("radio", { name: /^停掉《对三月账单》/ })).toBeVisible();
      await expect(deciding.getByRole("button", { name: "停下", exact: true }), "停不停只问这一处").toHaveCount(0);
      await expect(inPanel(page, "you"), "在做的转来问他，就换到等他的里").toContainText("对三月账单");
      await expect(inPanel(page, "doing")).toContainText("写值班手册");
      await capture(page, "confirm-stop");
      await shutBar(page);
      const stop = ask.getByRole("button", { name: /^停掉《对三月账单》/ });
      await expect(stop).toBeEnabled();
      const picked = page.waitForResponse(/\/api\/v1\/choices\/[^/]+\/pick$/);
      await stop.click();
      expect((await picked).ok()).toBeTruthy();
      await expect.poll(() => status("对三月账单")).toBe("interrupted");
      expect(await status("写值班手册")).toBe("running");
    });
  });
}

test.describe("主会话只有首页一个入口", () => {
  test.use({ entry: "domain" });

  for (const width of [1440, 390]) test(`首页分发回读分类器的判断和去向 ${width}`, async ({ page, request }) => {
    const service = await decider();
    try {
      await page.setViewportSize({ width, height: 844 });
      await switchOn(page);
      await useDecider(request, service);
      await page.goto("/");
      const words = "查一下明天的天气";
      const { thread } = await say(page, words);
      await idle(page, thread);
      await page.reload();
      const row = mine(page, words);
      await button(row, "为什么到这里").click();
      await expect(row.locator("[data-classification]")).toHaveText(/已询问分类器.*新事.*把握 98%.*毫秒.*交给总台/);
      await capture(page, "classification-" + width);
      await page.goto("/settings?section=desk");
      await page.getByRole("switch", { name: "总台主会话" }).click();
      await expect(page.getByRole("link", { name: "打开这条对话" })).toHaveAttribute("href", "/c/" + thread);
      await page.goto("/c/" + thread);
      await button(page, "为什么到这里").click();
      await expect(page.locator("[data-classification]")).toContainText("把握 98%");
    } finally { service.close(); }
  });

  test("置顶和旧标签并回首页，续话直达还能换，新事和关闭分类器时交给总台", async ({ page, request }) => {
    test.setTimeout(45_000);
    const original = "整理值班手册", follow = "接着补上交接人的联系方式";
    const several = "给手册补上交接人，另查明天去展览的路线";
    const service = await decider({ [several]: ["say", original], [follow]: ["say", original], "拿不准的续话": ["say", original, 0.35] });
    try {
      await page.goto("/c");
      await box(page).fill(original);
      await button(page, "发送消息").click();
      await expect(page.getByText("ack: " + original).first()).toBeVisible();
      const other = new URL(page.url()).pathname.split("/").pop();
      await switchOn(page);
      await useDecider(request, service);
      await page.goto("/");
      const start = await say(page, "查一件新事 " + settle("done"));
      const id = start.thread;
      expect(id).toBeTruthy();
      expect(id).toBe((await deskOf(page)).thread_id);
      await idle(page, id); // 忙时主会话也会出现在列表中。
      await expect(button(page, "新开主会话")).toBeVisible();
      expect((await request.put("/api/v1/threads/" + id + "/pin")).ok()).toBeTruthy();
      await page.evaluate((id) => localStorage.setItem("alex-tabs", JSON.stringify([{ key: id, path: "/c/" + id }])), id);
      await page.goto("/c/" + id + "?reply=older");
      await expect(page).toHaveURL(/\/$/);
      await expect(page.locator(".hm-nav").getByRole("link", { name: /^总台/ })).toHaveAttribute("aria-current", "page");
      await expect(page.locator('[data-tid="' + id + '"]')).toHaveCount(0);
      const row = (id) => page.locator('#hm-threads [data-thread="' + id + '"]');
      await showAll(page);
      await expect(row(other)).toBeVisible();
      await expect(row(id)).toHaveCount(0);
      await expect(mine(page, original)).toHaveCount(0);
      await expect(answers(page, original)).toHaveCount(0);
      await seek(page, "查一件新事");
      await expect(row(id)).toBeVisible();
      await row(id).click();
      await expect(page).toHaveURL(/\/$/);
      await page.goto("/");
      expect((await say(page, follow)).thread).toBe(other);
      await expect(place(page, follow)).toHaveText(original);
      await expect(answers(page, "ack: " + follow)).toBeVisible();
      await capture(page, "direct");
      await button(mine(page, follow), "换").click();
      await button(page.getByRole("dialog", { name: "这句话该去哪儿" }), "新开一条").click();
      await expect(place(page, follow)).not.toHaveAttribute("href", new RegExp(other));
      await expect(answers(page, "ack: " + follow)).toBeVisible();
      service.split = ({ new_message }) => new_message === several ? ["B1", 0.99] : ["whole", 1];
      expect((await say(page, several)).thread).toBe(id);
      await idle(page, id);
      expect((await say(page, "拿不准的续话")).thread).toBe(id);
      await idle(page, id);
      await expect(page.locator("[data-route-question]")).toHaveCount(0);
      expect((await request.put("/api/v1/classifier", { data: { on: false, candidates: [] } })).ok()).toBeTruthy();
      expect((await say(page, follow)).thread).toBe(id);
      await page.goto("/settings?section=desk");
      const link = page.getByRole("link", { name: "打开这条对话" });
      await expect(link).toHaveAttribute("href", "/");
      await page.getByRole("switch", { name: "总台主会话" }).click();
      await expect(link).toHaveAttribute("href", "/c/" + id);
      await link.click();
      await expect(page).toHaveURL(new RegExp("/c/" + id + "$"));
      await showAll(page);
      await expect(row(id)).toBeVisible();
      await page.goto("/");
      await expect(mine(page, original)).toBeVisible();
      await expect(answers(page, "ack: " + original)).toBeVisible();
    } finally { service.close(); }
  });

  test("短时只读命令在首页直接回答，指定主会话换权限、归档新开", async ({ page }) => {
    await switchOn(page);
    await page.goto("/");
    const { thread } = await say(page, "看看这几步 [FAKE:STREAM] " + settle("done"));
    // 正在做的这一轮和对话页一样摊开在首页上，不是只有一行进展。
    const doing = page.locator("[data-doing]");
    await expect(doing.getByRole("button", { name: "停下" })).toBeVisible();
    await expect(doing.locator("[data-steps]")).toContainText("git status");
    await expect(doing.locator("[data-task-card]")).toHaveCount(0);
    await capture(page, "desk-doing");
    const trace = page.getByRole("dialog", { name: "这一轮的过程" });
    await answers(page, "检查完成").locator("[data-f=proc]").click({ timeout: 14000 });
    expect((await deskOf(page)).thread_id).toBe(thread);
    await expect(page.locator("[data-timeline] [data-task-card], [data-timeline] [data-report]")).toHaveCount(0);
    await expect(trace.locator("[data-steps]")).toBeVisible();
    await expect(page).toHaveURL(/\/$/);
    await expect(trace.locator("[data-steps]")).toContainText("git status");
    await expect(trace.locator("[data-steps]")).toContainText("go test ./...");
    await capture(page, "desk-process");
    await button(trace, "关闭").click();
    await button(page, "主会话").click();
    await page.locator("[data-perm-trigger]:visible").click();
    await page.locator('[data-perm-option="default"]').click();
    await box(page).fill("只看一下 " + settle("done"));
    const response = page.waitForResponse(/\/api\/v1\/chat\/send$/);
    await button(page, "发送").click();
    expect((await (await response).json()).thread_id).toBe(thread);
    await idle(page, thread);
    // 最新一条回复不用点就是全文，刷新回来也是。
    const long = "说长一点" + "，这是主会话写的一段话".repeat(60) + "，结尾记号";
    await say(page, long); // 带工具暗号的那句只回工具结果，这里要它照着回长话
    await expect(answers(page, "结尾记号")).toBeVisible({ timeout: 20_000 });
    await page.reload();
    await expect(answers(page, "结尾记号")).toBeVisible();
    await expect.poll(async () => (await detail(page, thread)).permission_mode).toBe("default");
    await idle(page, thread);
    // 收件箱里留着事，主会话就会自己起一轮去清，新开的那条也会，下一句话便换一条接。这里只看归档，先清掉。
    const left = await page.evaluate(async () => {
      const headers = { "X-Alex-Web": "1" }, { items } = await (await fetch("/api/v1/desk", { headers })).json();
      for (const { id } of items) await fetch("/api/v1/desk/events/" + id, { method: "DELETE", headers });
      return (await (await fetch("/api/v1/desk", { headers })).json()).items.length;
    });
    expect(left).toBe(0);
    await button(page, "新开主会话").click();
    // 清之前已经起了的那一轮还在做时，归档被拒，提示还在做，做完再点一次就行。
    await expect(async () => {
      if ((await deskOf(page)).thread_id === thread) await button(page, "归档并新开").click({ timeout: 2000 });
      expect((await deskOf(page)).thread_id).not.toBe(thread);
    }).toPass({ timeout: 20_000, intervals: [500] });
    await expect(mine(page, "看看这几步")).toBeVisible(); // 换了主会话，说过的话还在首页
    const next = (await deskOf(page)).thread_id;
    expect(next).toBeTruthy();
    expect((await say(page, "从头开始 [FAKE:APPROVAL]")).thread).toBe(next);
    const approval = page.locator("[data-doing] [data-approval-card]");
    await expect(approval).toContainText("git push origin main");
    await button(approval, "拒绝").click();
    await expect(answers(page, "Action denied by operator")).toBeVisible();
  });
});
