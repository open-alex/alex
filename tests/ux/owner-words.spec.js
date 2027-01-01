import { test, expect, capture, handedOver, searchBox } from "./fixture.js";
import { decider, useDecider } from "./decider.js";
import { part } from "./project.js";
import { asks, looks } from "./tools.js";
import { anew, answers, enter, mode } from "./home.js";
import { group, instruct, openedItem } from "./items.js";

test.use({ initialPermission: "auto" });

// The owner's own sentences, said the way the owner says them. Every case runs
// on localhost and again through the signed-in HTTPS entry.
const button = (page, name) => page.getByRole("button", { name, exact: true });
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const reply = (page, text) => page.getByText("ack: " + text);

async function say(page, text, first) {
  await page.goto("/");
  await first?.(page);
  await box(page).fill(text);
  const sent = page.waitForResponse("**/api/v1/intake/send");
  await button(page, "发送").click();
  expect((await sent).ok()).toBeTruthy();
}

/** 首页发完留在首页，点那句话归到的对话才进去。 */
async function hand(page, text, first) {
  await say(page, text, first);
  await enter(page, text);
}

async function follow(page, text) {
  await box(page).fill(text);
  const sent = page.waitForResponse("**/api/v1/chat/send");
  await button(page, "发送消息").click();
  expect((await sent).ok()).toBeTruthy();
}

async function read(request, path) {
  const res = await request.get("/api/v1/" + path, { headers: { "X-Alex-Web": "1" } });
  if (!res.ok()) throw new Error(path + " " + res.status() + " " + (await res.text()));
  return res.json();
}

const threads = async (request) => (await read(request, "threads")).threads ?? [];
// "completed" would mean the turn ran to its natural end instead.
const cutShort = (request, id) =>
  expect.poll(async () => (await read(request, "threads/" + id)).session.Status).toMatch(/^(failed|interrupted|paused_quota)$/);

for (const width of [390, 1440]) {
  test(width + "px 带着“进展”“好了吗”的活都去做，只有问进度才当场回，问答还能找回来", async ({ page, request }) => {
    await page.setViewportSize({ width, height: 844 });
    for (const text of [
      "写一份本周项目进展周报",
      "看一下 status 接口为什么返回 500",
      "登录页修好了吗？另外看下支付页的报错",
    ]) {
      await hand(page, text, text.startsWith("写一份") ? undefined : anew);
      await expect(reply(page, text)).toBeVisible();
    }
    const here = page.url();
    await follow(page, "看看哪些还没做，按优先级排一下");
    await expect(reply(page, "看看哪些还没做，按优先级排一下")).toBeVisible();
    expect(page.url()).toBe(here);
    expect(await threads(request)).toHaveLength(3);

    const service = await decider({ "现在在做什么": ["overall"], "进度怎么样了？": ["overall"] });
    await useDecider(request, service);
    await say(page, "现在在做什么");
    const told = answers(page, "现在没有在做的事，也没有在等你的。");
    await expect(told).toContainText("刚完成 · 3");
    await expect(told, "没有的就不列").not.toContainText("· 0");
    await capture(page, "answer");
    await enter(page, "现在在做什么");
    await page.reload();
    await expect(page.locator("main").getByText("现在在做什么", { exact: true })).toBeVisible();
    await expect(page.getByText(/^截至 \d\d-\d\d \d\d:\d\d$/)).toBeVisible();
    await expect(page.getByText("现在没有在做的事，也没有在等你的。")).toBeVisible();
    await capture(page, "record");
    await say(page, "进度怎么样了？");
    await expect(page.locator("[data-answer]").filter({ hasText: "现在没有在做的事" })).toHaveCount(2);
    expect(await threads(request), "一天的问答放在一条对话里").toHaveLength(4);
    service.close();
  });
}

test("长任务在跑时回首页发 /stop，停下的是那件任务", async ({ page, request }) => {
  await hand(page, "整理值班手册 [FAKE:SLOW]");
  await expect(button(page, "停止执行")).toBeVisible();
  await say(page, "/stop");
  await expect(answers(page)).toContainText("停的是「整理值班手册");
  await capture(page, "stopped");
  const list = await threads(request);
  expect(list).toHaveLength(1);
  await expect.poll(async () => (await threads(request))[0].Status).toBe("interrupted");
  await page.goto("/c/" + list[0].ID);
  await expect(page.locator("main").getByText("/stop", { exact: true })).toBeVisible();
  await expect(button(page, "停止执行")).toHaveCount(0);
  await say(page, "/stop");
  await expect(answers(page)).toContainText("现在没有在跑的任务。");
});

test("没有分类器时，“停一下”只是一句普通的话，不会停掉在跑的任务", async ({ page, request }) => {
  await hand(page, "整理值班手册 [FAKE:SLOW]");
  await expect(button(page, "停止执行")).toBeVisible();
  const [work] = await threads(request);
  await hand(page, "停一下", anew);
  await expect(reply(page, "停一下")).toBeVisible();
  expect((await threads(request)).find((one) => one.ID === work.ID).Status).toBe("running");
});

test("登录页和支付页是两件事，分在两条对话里", async ({ page }) => {
  await hand(page, "把登录页的超时错误改成中文提示");
  await expect(reply(page, "把登录页的超时错误改成中文提示")).toBeVisible();
  const first = page.url();
  await hand(page, "给支付页的超时错误改成英文提示", anew);
  await expect(reply(page, "给支付页的超时错误改成英文提示")).toBeVisible();
  expect(page.url()).not.toBe(first);
});

test("说“负责到底”“等 2 小时后”“新建一个项目”，三句都照办", async ({ page, request }) => {
  const receipt = page.locator("[data-owner-receipt]").last();
  await hand(page, asks("帮我跟进支付告警降噪，负责到底", "goal", { goal: "支付告警降噪" }));
  await expect(receipt).toContainText("已接手目标「支付告警降噪」");
  await hand(page, asks("等 2 小时后再检查灰度结果", "wait", { until: "time", seconds: 7200, then: "检查灰度结果" }), anew);
  await expect(receipt).toContainText("接着做：检查灰度结果");
  await hand(page, asks("新建一个项目叫 蓝鲸", "create_project", { name: "蓝鲸" }), anew);
  await expect(receipt).toContainText("已创建项目 蓝鲸");
  const missions = ((await read(request, "missions")).missions ?? []).length;
  expect({
    waiting: ((await read(request, "progress")).waiting ?? []).length,
    projects: ((await read(request, "projects")) ?? []).map((project) => project.name),
  }).toEqual({ waiting: 1, projects: ["蓝鲸"] });
  expect(missions).toBe(3);
});

for (const width of [390, 1440]) {
  test(width + "px 在对话页问进度、新建项目、等一会儿，当场办好", async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    const ask = async (text) => {
      await page.goto("/c");
      await follow(page, text);
    };
    await ask(looks("现在在做什么", { all: true }));
    await expect(page.getByText("现在没有在做的事，也没有在等你的。")).toBeVisible();
    await expect(page.getByText(/槽位|^ack:/)).toHaveCount(0);
    await capture(page, "progress");

    await ask(asks("新建项目，名为支付改造", "create_project", { name: "支付改造", directory: "new" }));
    await expect(page.getByText(/已创建项目/)).toContainText("目录在 local 的");
    await capture(page, "project");
    await page.getByRole("link", { name: "支付改造", exact: true }).last().click();
    await expect(page.getByRole("heading", { name: "支付改造" })).toBeVisible();
    await part(page, "仓库与目录");
    await expect(page.locator("main").getByText(/\/Alex\/支付改造$/).first()).toBeVisible();

    await ask(asks("等一小时后再继续整理日志", "wait", { until: "time", seconds: 3600, then: "继续整理日志" }));
    await expect(page.getByText(/\d\d:\d\d 接着做：继续整理日志/)).toBeVisible();
    await capture(page, "wait");
    await page.goto("/progress?show=waiting");
    await expect(group(page, "wait")).toContainText("整理日志");
    await capture(page, "waiting");
  });
}

test("过一会儿提醒我：到点说一句就算办完，再问还记得前面说的", async ({ page, request }) => {
  const words = "先帮猫起名叫年糕，过一会儿再提醒我喂药";
  await hand(page, asks(words, "wait", { until: "time", seconds: 1, then: "给猫喂药", answer_only: true }));
  await expect(page.locator("[data-owner-receipt]")).toHaveText(/^办好了\s*(\d\d-\d\d )?\d\d:\d\d 提醒你：给猫喂药/);
  await expect(page.getByText(/^到点了。/)).toBeVisible({ timeout: 25000 });
  const progress = () => read(request, "progress");
  // 进度里用对话的短标题。用原对话编号和回执核对办完的是哪一件。
  const id = page.url().split("/").pop();
  await expect.poll(async () => (await progress()).done).toMatchObject([
    { thread_id: id, title: "先帮猫起名叫年糕", phase: "done", detail: "已提醒" },
  ]);
  for (const lane of ["working", "owner", "waiting"]) expect((await progress())[lane] ?? [], lane).toHaveLength(0);
  expect((await read(request, "threads/" + id)).thread.MissionID).toBe("");
  await page.reload();
  await expect(await mode(page)).toHaveText("自动");
  await follow(page, "你刚给它起的啥名来着 [FAKE:RECALL]");
  await expect(page.getByText(/^听到过：/)).toContainText("年糕");
  await expect(page.getByText(/已换新会话|没有带过去/)).toHaveCount(0);
  await capture(page, "reminded");
});

test("提醒还没到点：停掉这一轮、又说一件要负责到底的事，提醒都还在；第二条提醒登记不上就明说", async ({ page, request }) => {
  const receipts = page.locator("[data-owner-receipt]");
  await hand(page, asks("一小时后提醒我喂药，再把日志整理了", "wait", { until: "time", seconds: 3600, then: "给猫喂药", answer_only: true }) + " [FAKE:SLOW]");
  await expect(receipts).toHaveText(/^办好了\s*(\d\d-\d\d )?\d\d:\d\d 提醒你：给猫喂药/); // after eleven at night it is tomorrow
  await button(page, "停止执行").click();
  const still = /\d\d:\d\d 的提醒还在，不要了就说一声。/;
  await expect(page.getByText(/^已停止。/).filter({ hasText: still })).toBeVisible();
  await capture(page, "still-comes");

  await follow(page, asks("再过两小时提醒我收衣服", "wait", { until: "time", seconds: 7200, then: "收衣服", answer_only: true }));
  await expect(page.getByText(/没有登记。这条对话里已经有一件事在等：(\d\d-\d\d )?\d\d:\d\d 提醒「给猫喂药」/)).toBeVisible();
  await expect(receipts).toHaveCount(1);

  await follow(page, asks("灰度报告你负责到底", "goal", { goal: "写完灰度报告" }));
  await expect(receipts.last()).toContainText("已接手目标「写完灰度报告」");
  await expect(receipts.last()).toContainText(still);
  await capture(page, "goal-beside");
  const { waiting } = await read(request, "progress");
  expect(waiting).toHaveLength(1);
  await page.goto("/progress?show=waiting");
  await expect(group(page, "wait")).toContainText("写完灰度报告");
});

for (const [what, second] of [
  ["点了停止", "开始写代码 [FAKE:SLOW]"],
  ["报了 503", "开始写代码 [FAKE:503]"],
  ["碰到限流", "开始写代码 [FAKE:429]"],
]) {
  test("定好方案后第二轮" + what + "，再问还记得方案", async ({ page, request }) => {
    await hand(page, "数据库密码轮换方案定为 A");
    await expect(reply(page, "数据库密码轮换方案定为 A")).toBeVisible();
    await follow(page, second);
    if (what === "点了停止") await button(page, "停止执行").click();
    await cutShort(request, page.url().split("/").pop());
    await follow(page, "刚才定的方案是哪个？[FAKE:RECALL]");
    const answer = page.getByText(/^听到过：/);
    await expect(answer).toBeVisible();
    await expect(answer).toContainText("方案定为 A");
  });
}

test("定好方案后改成询问再问，新会话接得上，对话里写明为什么换", async ({ page }) => {
  await hand(page, "数据库密码轮换方案定为 A，登录密钥是 blue-whale-77");
  await expect(page.getByText(/^\[fake.*方案定为 A/)).toBeVisible();
  const notice = page.locator("[data-system-notice]");
  await expect(notice).toHaveCount(0);
  await (await mode(page)).click();
  await page.locator('[data-perm-option="default"]').click();
  await follow(page, "现在到哪了 [FAKE:NOTE]");
  const answer = handedOver(page);
  await expect(answer).toContainText("方案定为 A");
  await expect(answer).not.toContainText("blue-whale");
  await expect(notice).toHaveText("已换新会话，原因是换了权限。最初的要求、改过的文件和最近几轮对话已经带过去。");
  await expect(page.locator("main").getByText(/ses_\w/)).toHaveCount(0);
  for (const width of [1440, 390]) {
    // 替身把收到的整段都念了出来，比真的回答长得多，窗口开高一点才放得下它和上面那一行。
    await page.setViewportSize({ width, height: 1700 });
    await expect(notice).toBeInViewport({ ratio: 1 });
    await capture(page, "moved-" + width);
  }
  await follow(page, "接着说 [FAKE:NOTE]");
  await expect(handedOver(page).last()).not.toContainText("方案定为 A");
  await expect(notice).toHaveCount(1);
});

test("说过的话，用里面的词能搜回来", async ({ page }) => {
  await hand(page, "请先回滚再部署 v0.2 的 foo-bar");
  await expect(reply(page, "请先回滚再部署 v0.2 的 foo-bar")).toBeVisible();
  await page.goto("/");
  await expect(page.getByRole("textbox", { name: "说一件事，或者问问进度" }), "页面出来了才按得到").toBeVisible();
  await page.keyboard.press("Control+k");
  const hit = page.getByRole("option", { name: /请先回滚再部署/ }).first();
  const miss = page.getByText(/没有找到。换个词试试。|消息搜索失败/);
  const finds = async (words) => {
    const answered = page.waitForResponse((res) => new URL(res.url()).searchParams.get("q") === words);
    await searchBox(page).fill(words);
    await answered;
    await expect(hit.or(miss)).toBeVisible();
    return hit.isVisible();
  };
  // Search itself must work, or an outage would be listed as the known gap.
  expect(await finds("请先回滚再部署"), "整段原话要能搜到").toBe(true);
  const missed = [];
  for (const word of ["回滚", "部署", "v0.2", "foo-bar"]) if (!(await finds(word))) missed.push(word);
  expect(missed).toEqual([]);
});

test("命令行说的一句，本人替它挪走会说明原因，自己说一遍就照办", async ({ page, request, site }) => {
  const text = "登录页你盯到上线";
  // A program on this machine, which nobody can tell from the owner's own terminal.
  const said = await fetch(site.hub + "/api/v1/intake/send", { method: "POST", body: JSON.stringify({ prompt: text }) });
  expect(said.ok).toBeTruthy();
  const { thread_id: id } = await said.json();
  await page.goto("/c/" + id);
  await expect(reply(page, text)).toBeVisible();
  await page.locator("[data-user-message]").hover();
  await button(page, "改到别的对话").click();
  const menu = page.getByRole("dialog", { name: "这句话该去哪儿" });
  await button(menu, "新开一条").click();
  await expect(menu.getByRole("alert")).toHaveText("Alex 分不清是不是你本人说的，不能替你挪走。要办这件事，自己在新对话里说一遍。");
  await capture(page, "not-moved");
  expect(await threads(request)).toHaveLength(1);
  await expect(page).toHaveURL("/c/" + id);

  await say(page, text);
  await expect.poll(async () => (await threads(request)).length).toBe(2);
  const his = (await threads(request)).find((one) => one.ID !== id);
  await page.goto("/c/" + his.ID);
  await expect(reply(page, text)).toBeVisible();
});

test("别的程序批不了、停不了，也改不了默认权限，本人在网页上照样能批", async ({ page, request, outsider, site }) => {
  await hand(page, "推送发布分支 [FAKE:APPROVAL]");
  const card = page.locator("[data-approval-card]");
  await expect(card).toContainText("git push origin main");
  const [{ ID, ThreadID }] = (await read(request, "approvals?status=pending")).approvals;
  // The executor runs here as well, and could send this about its own request.
  for (const [method, path, data, why] of [
    ["POST", `approvals/${ID}/resolve`, { approved: true }, "只有本人能批准或拒绝，请在网页或飞书里批"],
    ["POST", `threads/${ThreadID}/interrupt`, {}, "这条对话不是你开的，只能看"],
    ["PATCH", "config", { default_permission: "bypass" }, "设置只有本人能改，请在网页的设置里改"],
    ["POST", "chat/send", { prompt: "把旧的都删了", permission_mode: "bypass" }, "放宽权限只能在网页上选"],
    ["POST", "nothing-like-this", {}, "POST /api/v1/nothing-like-this 没有执行"],
  ]) {
    const no = await outsider.fetch(site.hub + "/api/v1/" + path, { method, data });
    expect(no.ok(), path).toBe(false);
    expect(await no.text()).toContain(why);
  }
  expect((await read(request, "config")).default_permission ?? "").not.toBe("bypass");
  await expect(card).toBeVisible();
  await card.getByRole("button", { name: "批准" }).click();
  await expect(reply(page, "推送发布分支")).toBeVisible();
  await expect(card).toHaveCount(0);
});

test("别人在本人的事项里说话，不算进成败，也不能让停着的重新开始", async ({ page, request, outsider, site }) => {
  const at = async (id) => read(request, "missions/" + id);
  const made = await request.post("/api/v1/missions", { data: { title: "登录页上线", goal: "登录页上线" } });
  expect(made.ok()).toBeTruthy();
  const { mission: { ID: id } } = await made.json();
  const send = (who, data) => who.post((who === outsider ? site.hub : "") + "/api/v1/missions/" + id + "/instruct", { data });
  const failThrice = async (who, before) => {
    for (const n of [1, 2, 3]) {
      expect((await send(who, { instruction: "同步账单 [FAKE:503]" })).ok()).toBeTruthy();
      await expect.poll(async () => (await at(id)).mailbox.filter((it) => it.status === "failed").length).toBe(before + n);
    }
  };
  await failThrice(outsider, 0);
  let now = await at(id);
  expect([now.mission.Status, now.consecutive_failures]).toEqual(["active", 0]);

  await failThrice(request, 3);
  now = await at(id);
  expect([now.mission.Status, now.consecutive_failures]).toEqual(["paused", 3]);
  await page.goto("/missions/" + id);
  await expect(openedItem(page)).toContainText("连续 3 次没做完，已自动暂停");
  for (const [resume, status] of [[true, 403], [undefined, 409]]) {
    const no = await send(outsider, { instruction: "看看进度", resume });
    expect(no.status()).toBe(status);
    expect(await no.text()).toContain("这件事停着，只有本人能让它重新开始，请在网页的事项页上点「恢复并执行」");
  }
  await page.reload();
  await expect(openedItem(page)).toContainText("连续 3 次没做完，已自动暂停");
  await capture(page, "still-paused");
  const dialog = await instruct(page, "把按钮改成蓝色", { send: false });
  await expect(dialog).toContainText("已暂停，继续时将恢复派发");
  await button(dialog, "恢复并执行").click();
  await expect.poll(async () => (await at(id)).mission.Status).toBe("active");
  await expect.poll(async () => (await at(id)).mailbox.at(-1)).toMatchObject({ instruction: "把按钮改成蓝色", status: "done" });
});
