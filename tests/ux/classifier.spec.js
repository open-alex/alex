import { test, expect, capture, visit, settledPanel } from "./fixture.js";
import { decider, useDecider } from "./decider.js";
import { connect, pair } from "./device.js";
import { anew, answers, count, enter, goesTo, mine } from "./home.js";

const button = (page, name) => page.getByRole("button", { name, exact: true });
const box = (page) => page.locator("main textarea:visible");
const reply = (page, text) => page.getByText("ack: " + text);
const question = (page, said) => page.getByRole("region", { name: "没听准：" + said });

async function say(page, text, first) {
  await page.goto("/");
  await first?.(page);
  await box(page).fill(text);
  const sent = page.waitForResponse("**/api/v1/intake/send");
  await button(page, "发送").click();
  expect((await sent).ok()).toBeTruthy();
}

async function hand(page, text, first) {
  await say(page, text, first);
  await enter(page, text);
}

let service;
test.afterEach(() => { service?.close(); service = undefined; });

for (const width of [390, 1440]) {
  test(width + "px 从模型页加一个本地模型，试过、开启，刷新后还在，首页也看得到", async ({ page }) => {
    await page.setViewportSize({ width, height: 860 });
    service = await decider();
    const row = page.locator('[data-tier-row="classifier"]');
    const sheet = page.getByRole("complementary", { name: "分类器" });
    await page.goto("/");
    await visit(page, "模型");
    await expect(row).toContainText("未开启");
    await row.click();
    await expect(sheet.getByText("还没有候选。")).toBeVisible();
    await sheet.getByRole("button", { name: "加一个" }).click();
    // 填外部地址时，先说清楚什么会发出去。
    await sheet.getByLabel("候选 #1 地址").fill("https://api.typesafe.ai/v1/systemone");
    await expect(sheet.getByText(/最后一问一答.*会发到外部服务 api\.typesafe\.ai.*在对话里说的话也会发去/)).toBeVisible();
    await capture(page, "outside");
    await sheet.getByLabel("候选 #1 地址").fill(service.url);
    await expect(sheet.getByText("只在 Alex 所在的这台机器上判断，原话不出去。")).toBeVisible();
    await sheet.getByLabel("候选 #1 模型名").fill("my-local-model");
    await sheet.getByLabel("候选 #1 Key").fill("k-only-once");
    await expect(sheet.getByText("还没试过，停任务前先问你")).toBeVisible();
    await sheet.getByRole("button", { name: "存下并试一下" }).click();
    await expect(sheet.getByText(/20 句对 \d+ 句 · 误停 0/)).toBeVisible();
    expect(service.asked).toHaveLength(20);
    // 有几件事在做时说停一下，先问一遍是不是停，再单独问一遍停的是哪件，所以多一次。
    expect(service.halts.map((one) => one.said)).toEqual(["停一下"]);
    expect(service.asked[0].key).toBe("Bearer k-only-once");
    await sheet.getByRole("switch", { name: /开启分类器/ }).click();
    await capture(page, "tried");
    await sheet.getByRole("button", { name: "保存", exact: true }).click();
    await expect(sheet).toHaveCount(0);
    await expect(row).toContainText("已开启");
    await page.reload();
    await expect(row).toContainText("my-local-model");
    await row.click();
    await expect(sheet.getByLabel("候选 #1 Key")).toHaveValue("");
    await expect(sheet.getByLabel("候选 #1 Key")).toHaveAttribute("placeholder", /已存/);
    await expect(sheet.getByText(/20 句对/)).toBeVisible();
    await capture(page, "after-reload");
    await page.keyboard.press("Escape");
    await page.goto("/");
    await goesTo(page, "自动归类");
    await expect(page.locator("main")).not.toContainText(/my-local-model|缓存/);
  });
}

test("执行器候选写明会占用订阅额度，填错的地址存不下来并说明原因", async ({ page }) => {
  await page.goto("/models");
  await page.locator('[data-tier-row="classifier"]').click();
  const sheet = page.getByRole("complementary", { name: "分类器" });
  await sheet.getByRole("button", { name: "加一个" }).click();
  await sheet.getByRole("radio", { name: "Claude 或 Codex" }).click();
  await expect(sheet.getByText(/会发给 Claude Code 的模型服务，占用你的订阅额度/)).toBeVisible();
  await capture(page, "executor");
  await sheet.getByRole("radio", { name: "模型地址" }).click();
  await sheet.getByLabel("候选 #1 地址").fill("http://example.org/v1/systemone");
  await sheet.getByLabel("候选 #1 模型名").fill("x");
  await sheet.getByRole("button", { name: "保存", exact: true }).click();
  await expect(sheet.getByRole("alert")).toContainText("第 1 个候选：发到外部的地址要用 https");
});

for (const entry of ["local", "domain"]) {
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry });

    test("没听准时先问，刷新后还在问，选了才去做", async ({ page, request }) => {
      service = await decider({ "再加一节交接": ["say", "整理值班手册", 0.4] });
      await hand(page, "整理值班手册");
      await expect(reply(page, "整理值班手册")).toBeVisible();
      const work = page.url();
      await useDecider(request, service);
      await say(page, "再加一节交接");
      const ask = question(page, "再加一节交接");
      await expect(ask).toContainText("没听准这句是说哪件事，点一下：");
      await expect(box(page)).toHaveValue("");
      await capture(page, "asking");
      await page.reload();
      await ask.getByRole("button", { name: "接着说「整理值班手册」" }).click();
      await enter(page, "再加一节交接");
      await expect(page).toHaveURL(work);
      await expect(reply(page, "再加一节交接")).toBeVisible();
      await expect(page.locator("main").getByText("你指定的", { exact: true })).toBeVisible();
      await expect(page.locator("main")).not.toContainText("放在这里");
      await page.goto("/");
      await expect(page.locator("[data-route-question]")).toHaveCount(0);
    });

    test("没说清是哪件时先问哪件再答，两句闲聊放进同一条对话", async ({ page, request }) => {
      service = await decider({ "这件事弄完了吗": ["which"], "珠峰有多高": ["chat"], "讲个冷笑话": ["chat"] });
      await hand(page, "整理值班手册");
      await expect(reply(page, "整理值班手册")).toBeVisible();
      const work = page.url();
      await hand(page, "核对发布清单", anew);
      await expect(reply(page, "核对发布清单")).toBeVisible();
      await useDecider(request, service);
      await say(page, "这件事弄完了吗");
      const ask = question(page, "这件事弄完了吗");
      await expect(ask).toContainText("你说的是哪件事？");
      await expect(ask.getByRole("button", { name: "接着说「核对发布清单」" })).toBeVisible();
      await capture(page, "which-one");
      await ask.getByRole("button", { name: "接着说「整理值班手册」" }).click();
      await enter(page, "这件事弄完了吗");
      await expect(page).toHaveURL(work);
      await expect(reply(page, "这件事弄完了吗")).toBeVisible();

      await hand(page, "珠峰有多高");
      await expect(reply(page, "珠峰有多高")).toBeVisible();
      const talk = page.url();
      expect(talk).not.toBe(work);
      await hand(page, "讲个冷笑话");
      await expect(page).toHaveURL(talk);
      await expect(reply(page, "讲个冷笑话")).toBeVisible();
      await expect(page.locator("main").getByText("闲聊", { exact: true }).first()).toBeVisible();
      await capture(page, "small-talk");
    });

    test("听懂“停一下”，停下的是在跑的那件，别的都没动", async ({ page, request }) => {
      service = await decider({ "停一下": ["stop", "整理值班手册"] });
      await useDecider(request, service);
      await hand(page, "整理值班手册 [FAKE:SLOW]");
      await expect(button(page, "停止执行")).toBeVisible();
      const work = page.url();
      await say(page, "停一下");
      const told = answers(page, "停的是「整理值班手册");
      await expect(told).toContainText("已停止。");
      await expect(mine(page)).toContainText("停一下");
      await expect(told).not.toContainText(/test-model|%/);
      await expect(count(page, "owner")).toHaveCount(0); // 没有事在等他，也没有在做的
      await expect(count(page, "doing")).toHaveCount(0);
      await expect(page.locator("main")).not.toContainText(/test-model|缓存|工具审批|Trigger/);
      await expect(page.locator("[data-auto-route-toggle]")).toHaveText("自动归类");
      await capture(page, "stopped");
      await page.goto(work);
      await expect(button(page, "停止执行")).toHaveCount(0);
      await expect(page.locator("main").getByText("停一下", { exact: true })).toBeVisible();
    });

    test("隔了十条对话再说起以前那件，回到那条接着答", async ({ page, request }) => {
      const said = "修空调那小说 女主给起个名";
      service = await decider({}, undefined, {}, { [said]: "写个悬疑小说开头" });
      await hand(page, "写个悬疑小说开头，主角是修空调的");
      await expect(reply(page, "写个悬疑小说开头，主角是修空调的")).toBeVisible();
      const story = page.url();
      const headers = { "X-Alex-Web": "1" };
      for (let i = 1; i <= 10; i++) {
        const sent = await request.post("/api/v1/chat/send", { headers, data: { prompt: `帮我查一下第 ${i} 件`, harness: "fake" } });
        expect(sent.ok()).toBeTruthy();
      }
      await useDecider(request, service);
      await hand(page, said);
      await expect(page).toHaveURL(story);
      await expect(reply(page, said)).toBeVisible();
      await capture(page, "back-to-an-old-one");
      // 只是用了几个一样的字，仍是另一件事。
      await hand(page, "空调滤网多久洗一次");
      await expect(reply(page, "空调滤网多久洗一次")).toBeVisible();
      expect(page.url()).not.toBe(story);
    });

    test("开着在跑的对话说“停一下”就停下，说别的照常排着", async ({ page, request }) => {
      service = await decider({ "停一下": ["stop"] });
      await useDecider(request, service);
      await hand(page, "整理值班手册 [FAKE:SLOW]");
      await expect(button(page, "停止执行")).toBeVisible();
      const type = async (words) => {
        await expect(box(page), "上一句还没送到时，框里还是它，回车不会再发").toHaveValue("");
        await box(page).fill(words);
        await expect(button(page, "发送消息")).toBeEnabled(); // the one before is out
        await page.keyboard.press("Enter");
      };
      await type("再加一节交接");
      await expect(page.locator("main").getByText("再加一节交接", { exact: true })).toBeVisible();
      await expect(button(page, "停止执行")).toBeVisible();
      await type("停一下");
      await expect(button(page, "停止执行")).toHaveCount(0);
      await expect(page.locator("main").getByText("停一下", { exact: true })).toBeVisible();
      await capture(page, "stopped-by-word");
      expect(service.halts.map((one) => one.said)).toEqual(["再加一节交接", "停一下"]);
    });

    test("首页接着说的一句，沿用那条对话自己的只读权限，不另起一轮", async ({ page, request }) => {
      service = await decider({ "再加一节交接": ["say", "整理值班手册"] });
      await useDecider(request, service);
      const sent = await request.post("/api/v1/chat/send", { headers: { "X-Alex-Web": "1" }, data: { prompt: "整理值班手册", harness: "fake", permission_mode: "plan" } });
      const { thread_id, session_id } = await sent.json();
      await page.goto("/c/" + thread_id);
      await expect(reply(page, "整理值班手册")).toBeVisible();
      await hand(page, "再加一节交接");
      await expect(page).toHaveURL(new RegExp("/c/" + thread_id));
      await expect(reply(page, "再加一节交接")).toBeVisible();
      const { session } = await (await request.get("/api/v1/threads/" + thread_id)).json();
      expect([session.ID, session.PermissionMode]).toEqual([session_id, "plan"]);
      await capture(page, "goes-on");
    });

    test("放错对话的一句，挪到另一条去，原处留下说明", async ({ page, request }) => {
      service = await decider({ "把日期补全": ["say", "整理值班手册"] });
      await hand(page, "核对发布清单");
      await expect(reply(page, "核对发布清单")).toBeVisible();
      const right = page.url();
      await hand(page, "整理值班手册", anew);
      await expect(reply(page, "整理值班手册")).toBeVisible();
      const wrong = page.url();
      await useDecider(request, service);
      await hand(page, "把日期补全");
      await expect(page).toHaveURL(wrong);
      await expect(reply(page, "把日期补全")).toBeVisible();
      await expect(page.getByText("Alex 放在这里")).toHaveAttribute("title", "test-model 判断");
      await expect(page.locator("main")).not.toContainText("test-model");
      await button(page, "改到别的对话").last().click();
      const menu = page.getByRole("dialog", { name: "这句话该去哪儿" });
      await expect(menu).toHaveCSS("opacity", "1");
      await capture(page, "moving");
      await menu.getByRole("button", { name: /核对发布清单/ }).click();
      await expect(page).toHaveURL(right);
      await expect(reply(page, "把日期补全")).toBeVisible();
      await page.goto(wrong);
      await expect(page.getByText(/「把日期补全」这句改到了「核对发布清单/)).toBeVisible();
      await page.getByRole("link", { name: "已改到另一条对话" }).click();
      await expect(page).toHaveURL(right);
    });

    test("更早的对话按标题或说过的话都找得到；找到很多条时一条一行，往下滚能挪到最早那条", async ({ page, request }) => {
      await page.setViewportSize({ width: entry === "domain" ? 390 : 1440, height: 860 });
      service = await decider({ "把日期补全": ["say", "整理值班手册"] });
      const lead = "一项一项来，先看版本号和说明写得对不对，再看每个链接能不能打开，数字和日期都对照原稿核一遍，";
      await hand(page, "核对发布清单，" + lead + "最后把青瓦台阶那张图换掉");
      await expect(page.getByText(/ack: 核对发布清单/)).toBeVisible();
      const right = page.url();
      for (let i = 1; i <= 20; i++) expect((await request.post("/api/v1/chat/send", { data: { prompt: `第 ${i} 件小事，${lead}没有别的了` } })).ok()).toBeTruthy();
      await hand(page, "整理值班手册", anew);
      await expect(reply(page, "整理值班手册")).toBeVisible();
      await useDecider(request, service);
      await hand(page, "把日期补全");
      await expect(reply(page, "把日期补全")).toBeVisible();
      await button(page, "改到别的对话").last().click();
      const menu = page.getByRole("dialog", { name: "这句话该去哪儿" });
      const target = menu.getByRole("button", { name: /核对发布清单/ });
      const others = menu.getByRole("button", { name: /件小事/ });
      const find = menu.getByRole("textbox", { name: "按标题或说过的话找" });
      const none = menu.getByText("没有匹配的对话");
      await expect(menu).toHaveCSS("opacity", "1");
      await expect(others).toHaveCount(8);
      await expect(target).toHaveCount(0);
      // Compare the same layout measurement before and after searching. A
      // translating phone sheet can give a 44px row a 44.000061px viewport box.
      const heights = async () => {
        await settledPanel(menu);
        return others.evaluateAll((rows) => rows.map(row => parseFloat(getComputedStyle(row).height)));
      };
      const [line] = await heights();
      if (entry === "domain") expect(line).toBeGreaterThanOrEqual(44);
      await find.fill("发布清单");
      await expect(target).toBeVisible();
      await find.fill("谁也没说过");
      await expect(none).toBeVisible();
      // 标题只留开头，这几个字只有原话里有。
      await find.fill("青瓦台阶");
      await expect(target).toBeVisible();
      await expect(target).not.toContainText("青瓦台阶");
      await expect(others).toHaveCount(0);
      await capture(page, "found-older");
      await find.fill("对照原稿");
      await expect(others).toHaveCount(20);
      const lines = await heights();
      expect(lines).toHaveLength(20);
      expect(Math.min(...lines)).toBeGreaterThanOrEqual(line);
      await expect(target).not.toBeInViewport();
      await others.first().hover();
      await page.mouse.wheel(0, 2000);
      await expect(target).toBeInViewport({ ratio: 1 });
      await capture(page, "many-older");
      await target.click();
      await expect(page).toHaveURL(right);
      await expect(reply(page, "把日期补全")).toBeVisible();
    });
  });
}

test("什么都听不懂的模型，页面写明停任务前先问", async ({ page, request }) => {
  service = await decider({}, () => "say_new");
  await useDecider(request, service);
  await page.goto("/models");
  await page.locator('[data-tier-row="classifier"]').click();
  await expect(page.getByRole("complementary", { name: "分类器" }).getByText(/20 句对 \d 句 · 误停 0 .*，停任务前先问你/)).toBeVisible();
  await capture(page, "no-stops");
});

test("不发了的那句不会再冒出来，也没有新开对话", async ({ page, request }) => {
  service = await decider({ "嗯": ["say_new", undefined, 0.3] });
  await useDecider(request, service);
  await say(page, "嗯");
  await question(page, "嗯").getByRole("button", { name: "不发了" }).click();
  await expect(page.locator("[data-route-question]")).toHaveCount(0);
  await page.reload();
  await expect(box(page)).toBeEnabled();
  await expect(page.locator("[data-route-question]")).toHaveCount(0);
  const list = (await (await request.get("/api/v1/threads")).json()).threads ?? [];
  expect(list).toHaveLength(0);
});

test("分类器连不上时，首页照常新开一条，设置里看得到原因", async ({ page, request }) => {
  service = await decider();
  await useDecider(request, service);
  service.close();
  await hand(page, "整理值班手册");
  await expect(reply(page, "整理值班手册")).toBeVisible();
  await page.goto("/models");
  await page.locator('[data-tier-row="classifier"]').click();
  const recent = page.getByRole("region", { name: "最近的判断" });
  await expect(recent).toContainText("新开一条");
  await expect(recent).toContainText("按固定规则");
  await expect(recent).toContainText("连不上");
  await capture(page, "down");
});

test("自动化页不再有路由器卡片，定时任务说得清是新开还是接着上次", async ({ page }) => {
  await page.goto("/automations");
  await expect(page.getByRole("tab", { name: "定时任务" })).toBeVisible();
  await page.getByRole("tab", { name: "飞书", exact: true }).click();
  await expect(page.getByText("飞书 / Lark 渠道")).toBeVisible();
  await expect(page.getByText(/路由/)).toHaveCount(0);
  await capture(page, "feishu-tab");
  await page.getByRole("tab", { name: "定时任务" }).click();
  await button(page, "新建定时任务").click();
  await page.getByRole("combobox", { name: "每次运行" }).click();
  await expect(page.getByRole("option", { name: "接着上次的对话" })).toBeVisible();
});

test.describe("域名入口的评价、进度和回顾", () => {
  test.use({ entry: "domain", here: false });

  test("说界面哪里不好、想照谁的样子改，单独开一条去做，不进闲聊，也不当成问进度", async ({ page, request, site }) => {
    const small = "中午吃点啥好";
    const feedback = "侧栏里一堆小圆点，分不清哪个在跑、哪个在等我";
    service = await decider({ [small]: ["chat", "", .99], [feedback]: ["say_new", "", .99] });
    const device = await connect(site.hub, "laptop", await pair(request, "laptop"));
    try {
      await useDecider(request, service);
      const done = async (text) => {
        const turn = await device.turn();
        device.report(turn, "session.started", {});
        device.report(turn, "assistant.message", { text });
        device.report(turn, "session.completed", {});
        return turn;
      };
      await say(page, small);
      const chat = await done("吃面。");
      await say(page, feedback);
      const turn = await done("圆点改成带字的状态。");
      expect(turn.user_prompt).toContain(feedback);
      expect(turn.thread_id, "不接在闲聊后面").not.toBe(chat.thread_id);
      const { threads } = await (await request.get("/api/v1/threads")).json();
      const title = (id) => { const t = threads.find((t) => (t.ID ?? t.id) === id); return t.Title ?? t.title; };
      expect(title(chat.thread_id)).toBe("闲聊");
      expect(title(turn.thread_id)).not.toMatch(/闲聊|产品反馈/);
    } finally {
      device.leave();
    }
  });

  test("让 Alex 去处理几件卡住的事、想让页面多显示个数，都交出去做，不只回一张进度；真问进度才当场回", async ({ page, request, site }) => {
    const order = "现在几个发布都有问题，你统筹协调一下", wish = "左边那两类对话旁边标个数吧，我好知道几件在跑", look = "现在几个发布怎么样了";
    service = await decider({ [order]: ["overall", "", .975], [wish]: ["overall", "", .995], [look]: ["overall", "", .99] });
    service.lookOrChange = (said) => said === wish ? "change" : "look";
    service.lookOrAct = (said) => said === order ? "act" : "look";
    const device = await connect(site.hub, "laptop", await pair(request, "laptop"));
    try {
      await useDecider(request, service);
      for (const [text, response] of [[order, "先排好这几个发布的先后。"], [wish, "两类旁边都标上数。"]]) {
        await say(page, text);
        const turn = await device.turn();
        expect(turn.user_prompt).toContain(text);
        device.report(turn, "session.started", {});
        device.report(turn, "assistant.message", { text: response });
        device.report(turn, "session.completed", {});
        await enter(page, text);
        await expect(page.getByText(response, { exact: true })).toBeVisible();
        await expect(answers(page, "没有在等你的")).toHaveCount(0);
      }
      await say(page, look);
      await expect(answers(page, "没有在等你的")).toBeVisible();
    } finally {
      device.leave();
    }
  });

  for (const width of [390, 1440]) {
    test(width + "px 刚看过进度，接着问看法会收到回答；复核不清先问，刷新后仍能选择", async ({ page, request, site }) => {
      const progress = "有几件事还等着我处理？";
      const opinion = "你觉得这个工具用起来最不顺手的地方在哪里？";
      const unsure = "那整体呢？";
      await page.setViewportSize({ width, height: 844 });
      service = await decider({
        [progress]: ["overall", "", .99], [opinion]: ["overall", "", .674406], [unsure]: ["overall", "", .63],
      });
      service.replyKind = text => text === opinion ? ["assessment", "", .92] : ["none", "", .97];
      const device = await connect(site.hub, "laptop", await pair(request, "laptop"));
      const answer = async (text, response) => {
        const turn = await device.turn();
        expect(turn.user_prompt).toContain(text);
        device.report(turn, "session.started", {});
        device.report(turn, "assistant.message", { text: response });
        device.report(turn, "session.completed", {});
        await enter(page, text);
        await expect(page.getByText(response, { exact: true })).toBeVisible();
      };
      try {
        await useDecider(request, service);
        await say(page, progress);
        await expect(answers(page, "没有在等你的")).toBeVisible();
        await say(page, opinion);
        await answer(opinion, "我会先改任务切换。用户看完进度，应该能一键回到刚才的对话。");
        const route = service.asked.filter(x => x.said === opinion);
        expect(route).toHaveLength(2);
        expect(JSON.parse(route[1].state)).toEqual({ new_message: opinion });
        expect(service.asked.filter(x => x.said === progress)).toHaveLength(1);
        await say(page, unsure);
        const ask = question(page, unsure);
        await expect(ask).toContainText("你想听我的看法，还是了解任务进展？");
        for (const choice of ["听听你的看法", "看全部进度", "说说做过哪些事", "当成一件新的事"]) {
          await expect(button(ask, choice)).toBeVisible();
        }
        await expect(button(ask, "停止")).toHaveCount(0);
        await capture(page, "reply-choice");
        await page.reload();
        await button(ask, "听听你的看法").click();
        await answer(unsure, "整体上，任务交接很清楚，切换对话还可以更顺手。");
      } finally {
        device.leave();
      }
    });
  }
});
