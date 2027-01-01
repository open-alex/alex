import { once } from "node:events";
import http from "node:http";
import { join } from "node:path";
import { test, expect, capture, inMenu } from "./fixture.js";
import { openFixtureDatabase } from "./fixture-db.js";
import { enter, mine, reach } from "./home.js";
import { showAll, talk } from "./sidebar.js";

// 首页和对话页的输入框是同一套规则，同一组动作各走一遍。
const boxes = [
  { name: "首页", path: "/", sendName: "发送" },
  { name: "对话页", path: "/c", sendName: "发送消息" },
];
const HINT = "回车发送，Shift+回车换行";
const FAILED = "没送到：刚才断开了一会儿";
const SEND = /\/api\/v1\/(chat|intake)\/send$/;
const SAID = "**/api/v1/chat/said/**";
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const button = (page, name) => page.getByRole("button", { name, exact: true });
const answer = (page, text) => page.locator("[data-turn-answer]").filter({ hasText: "ack: " + text });
/** 首页发完留在首页，点那句话归到的对话去看。 */
async function replied(page, text) {
  if (new URL(page.url()).pathname === "/") await enter(page, text);
  await expect(answer(page, text)).toBeVisible();
}

function sends(page) {
  const prompts = [];
  page.on("request", (r) => {
    if (r.method() === "POST" && SEND.test(r.url())) prompts.push(r.postDataJSON().prompt);
  });
  return prompts;
}

// 从左侧导航走，不整页刷新。
const go = async (page, path) => {
  await (await inMenu(page, path)).click();
  await expect(page).toHaveURL(path);
};

async function start(request, prompt) {
  const res = await request.post("/api/v1/chat/send", { data: { prompt, tier: "workhorse" } });
  expect(res.ok(), await res.text()).toBeTruthy();
  return (await res.json()).thread_id;
}

const titles = async (request) =>
  ((await (await request.get("/api/v1/threads")).json()).threads ?? []).map((t) => t.Title);

for (const { name, path, sendName } of boxes) {
  test(name + "按回车就发出，Shift+回车换行，输入法选字的回车不发", async ({ page }) => {
    const prompts = sends(page);
    await page.goto(path);
    await expect(box(page)).toBeEnabled();
    await box(page).focus();
    await page.evaluate(() => {
      window.enters = [];
      addEventListener("keydown", (e) => {
        if (e.key === "Enter") window.enters.push([e.isComposing, e.keyCode]);
      }, true);
    });
    const ime = await page.context().newCDPSession(page);
    const enter = (code) =>
      ime.send("Input.dispatchKeyEvent", { type: "rawKeyDown", key: "Enter", code: "Enter", windowsVirtualKeyCode: code });

    // Chrome 选字：回车还在组字过程里。
    await ime.send("Input.imeSetComposition", { text: "ni hao", selectionStart: 6, selectionEnd: 6 });
    await expect(box(page)).toHaveValue("ni hao");
    await enter(13);
    await ime.send("Input.insertText", { text: "你好" });
    await expect(box(page)).toHaveValue("你好");
    // Safari 选字：组字先结束，回车随后才到，只剩 229 这个键码能认出来。
    await enter(229);
    expect(await page.evaluate(() => window.enters)).toEqual([[true, 13], [false, 229]]);
    await page.keyboard.press("Shift+Enter");
    await page.keyboard.type("第二行");
    await expect(box(page)).toHaveValue("你好\n第二行");
    expect(prompts).toEqual([]);

    await page.keyboard.press("Enter");
    await replied(page, "你好");
    expect(prompts).toEqual(["你好\n第二行"]);
    await go(page, path);
    await expect(button(page, sendName)).toHaveAttribute("title", HINT);
    await capture(page, "composer-1440");
  });

  test(name + "写一半离开、刷新都还在，发出后才清掉，手动删空就不再回来", async ({ page }) => {
    await page.goto(path);
    await box(page).fill("写到一半");
    await go(page, "/nodes");
    await go(page, path);
    await expect(box(page)).toHaveValue("写到一半");
    await page.reload();
    await expect(box(page)).toHaveValue("写到一半");
    await box(page).fill("");
    await page.reload();
    await expect(box(page)).toHaveValue("");

    await box(page).fill("写完了");
    await box(page).press("Enter");
    await replied(page, "写完了");
    await expect(box(page)).toHaveValue("");
    await go(page, path);
    await expect(box(page)).toHaveValue("");
    await page.reload();
    await expect(box(page)).toHaveValue("");
  });

  test(name + "发送失败字还在，刷新后还能再发，连按回车只发一次", async ({ page }) => {
    const prompts = sends(page);
    await page.route(SEND, (r) => r.fulfill({ status: 503, body: "设备都不在线" }));
    await page.goto(path);
    await box(page).fill("别弄丢我");
    await box(page).press("Enter");
    await expect(page.getByText("设备都不在线")).toBeVisible();
    await expect(box(page)).toHaveValue("别弄丢我");
    await page.reload();
    await expect(box(page)).toHaveValue("别弄丢我");
    expect(prompts).toHaveLength(1);

    await page.unroute(SEND);
    let held;
    await page.route(SEND, (r) => { held = r; }, { times: 1 });
    await box(page).press("Enter");
    await expect.poll(() => Boolean(held)).toBe(true);
    // 字已经在路上，框是空的，没有什么能再发一遍。
    await expect(box(page)).toHaveValue("");
    await expect(button(page, sendName)).toBeDisabled();
    await box(page).press("Enter");
    await held.continue();
    await replied(page, "别弄丢我");
    expect(prompts).toEqual(["别弄丢我", "别弄丢我"]);
  });

  test(name + "很快连按两下回车、双击发送按钮，都只发一次", async ({ page, request }) => {
    const prompts = sends(page);
    await page.goto(path);
    await box(page).fill("只说一次");
    // 两下之间不等页面反应，和键盘连击、页面正卡着时一样。
    const keys = await page.context().newCDPSession(page);
    const enter = () =>
      keys.send("Input.dispatchKeyEvent", { type: "rawKeyDown", key: "Enter", code: "Enter", windowsVirtualKeyCode: 13 });
    await Promise.all([enter(), enter()]);
    await replied(page, "只说一次");
    expect(prompts).toEqual(["只说一次"]);
    expect(await titles(request)).toEqual(["只说一次"]);

    await go(page, path);
    await box(page).fill("双击也一样");
    await button(page, sendName).dblclick();
    await replied(page, "双击也一样");
    expect(prompts).toEqual(["只说一次", "双击也一样"]);
  });

  test(name + "断网时按了发送再刷新，字还在；已经送到的，刷新后自己问清楚，不再留在输入框里，只做一次", async ({ page, request }) => {
    const prompts = sends(page);
    await page.goto(path);
    await box(page).fill("别弄丢我");
    // 只断发送这一个请求，这样还能刷新。
    await page.route(SEND, (r) => r.abort("internetdisconnected"), { times: 1 });
    await page.evaluate(() => window.dispatchEvent(new Event("offline")));
    await box(page).press("Enter");
    await expect(page.getByText(FAILED)).toBeVisible();
    await expect(button(page, sendName)).toBeEnabled();
    await page.reload();
    await expect(box(page)).toHaveValue("别弄丢我");
    prompts.length = 0;

    let pending;
    await page.route(SEND, (r) => { pending = r; }, { times: 1 });
    await expect(button(page, sendName)).toBeEnabled();
    await box(page).press("Enter");
    await expect.poll(() => Boolean(pending)).toBe(true);
    // Check the pending row before the server can publish the same message.
    await expect(page.locator("[data-sending]")).toContainText("别弄丢我");
    await expect(box(page)).toHaveValue("");
    // Deliver the request but withhold its HTTP response. The home timeline
    // can already confirm it via events. It must replace the pending row.
    expect((await pending.fetch()).ok()).toBe(true);
    if (path === "/") {
      await expect(mine(page, "别弄丢我")).toBeVisible();
      await expect(page.locator("[data-sending]")).toHaveCount(0);
      await expect(page.locator("[data-user-message]").filter({ hasText: "别弄丢我" })).toHaveCount(1);
    }
    await page.reload();
    await replied(page, "别弄丢我");
    await go(page, path);
    await expect(box(page)).toBeEnabled();
    await expect(box(page)).toHaveValue("");
    await expect(page.locator("[data-sending], [data-unheard]")).toHaveCount(0);
    expect(prompts).toEqual(["别弄丢我"]);
    expect(await titles(request)).toEqual(["别弄丢我"]);
  });

  test(name + "点加号加的文件、选的目录，都跟着这句一起发出去", async ({ page, hubHome }) => {
    await page.goto(path);
    await page.locator("main input[type=file]").setInputFiles({ name: "报价.txt", mimeType: "text/plain", buffer: Buffer.from("灯 42") });
    await expect(button(page, "移除 报价.txt")).toBeVisible();
    const dir = page.locator("[data-workdir-trigger]");
    await dir.click();
    await page.getByLabel("自定义 Workdir 路径").fill(hubHome);
    await page.getByLabel("自定义 Workdir 路径").press("Enter");
    await box(page).fill("对一下");
    const sent = page.waitForRequest((r) => SEND.test(r.url()));
    await button(page, sendName).click();
    expect((await sent).postDataJSON()).toMatchObject({ cwd: hubHome, asset_ids: [expect.any(String)] });
    await replied(page, "对一下");
    await expect(page.locator("[data-message-attachments]")).toContainText("报价.txt");
    await go(page, path);
    await expect(dir).toHaveText("不绑定目录");
  });

  test(name + "手机触屏上回车换行，靠按钮发送",async ({ browser, baseURL }) => {
    const phone = await browser.newContext({ baseURL, locale: "zh-CN", viewport: { width: 390, height: 844 }, hasTouch: true, isMobile: true });
    try {
      const page = await phone.newPage();
      const prompts = sends(page);
      await page.goto(path);
      expect(await page.evaluate(() => matchMedia("(pointer: coarse)").matches)).toBe(true);
      await expect(page.getByText(HINT)).toBeHidden();
      await box(page).tap();
      await page.keyboard.type("第一行");
      await page.keyboard.press("Enter");
      await page.keyboard.type("第二行");
      await expect(box(page)).toHaveValue("第一行\n第二行");
      expect(prompts).toEqual([]);
      await capture(page, "composer-390");
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(390);
      await button(page, sendName).tap();
      await replied(page, "第一行");
      expect(prompts).toEqual(["第一行\n第二行"]);
    } finally {
      await phone.close();
    }
  });
}

test.describe(() => {
  test.use({ entry: "domain" });
  test("空框按上键只放回本页手输的上一句，引用、附件和子会话不带回", async ({ page, request, hubHome }) => {
    const prompts = sends(page);
    const editor = box(page);
    const up = async (value = "") => {
      await editor.press("ArrowUp");
      await expect(editor).toHaveValue(value);
    };
    const say = async (words) => {
      await editor.fill(words);
      await button(page, "发送消息").click();
      await expect(page.locator('[id^="reply-"] [data-turn-answer]').filter({ hasText: "ack: " + words.split("\n")[0] })).toBeVisible();
      return new URL(page.url()).pathname.split("/").pop();
    };
    await page.goto("/c");
    await expect(button(page, "外观和退出登录")).toBeVisible(); // 认出是本人了
    await up();
    const words = "核对采购交期\n列出仓库的收货时段";
    const first = await say(words);
    await editor.fill("  ");
    await up("  ");
    await editor.fill("一行\n另一行");
    await up("一行\n另一行");
    await editor.fill("");
    // 输入法选字、按住上键不放和组合键都不是要上一句。
    await editor.evaluate(el =>
      [{ isComposing: true }, { keyCode: 229 }, { repeat: true }, { altKey: true }, { shiftKey: true }, { ctrlKey: true }, { metaKey: true }]
        .forEach(opts => el.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true, cancelable: true, ...opts }))),
    );
    await expect(editor).toHaveValue("");
    const row = page.locator(".companion-vrow").filter({ has: page.locator("[data-user-message]") }).first();
    await reach(page, row, button(row, "引用这句"));
    await expect(page.locator("[data-quoting]")).toBeVisible();
    await up();
    await button(page, "去掉引用").click();
    await page.locator("input[type=file]").setInputFiles({ name: "notes.txt", mimeType: "text/plain", buffer: Buffer.from("brief") });
    await expect(page.locator("[data-pending-attachments]")).toContainText("notes.txt");
    await up();
    await button(page, "移除 notes.txt").click();

    const permission = page.locator("[data-perm-trigger]");
    await permission.click();
    await page.locator('[data-perm-option="auto"]').click();
    await expect(permission).toHaveText("自动");
    await up(words);
    await expect(editor).toBeFocused();
    await expect(permission).toHaveText("自动");
    await expect(page.locator("[data-pending-attachments], [data-quoting]")).toHaveCount(0);
    expect(prompts).toEqual([words]);
    await editor.fill("");
    await button(page, "新建对话").click();
    await expect(page).toHaveURL("/c");
    await up();
    const second = await say("计算含税费用");
    expect(second).not.toBe(first);
    await up("计算含税费用");
    await editor.fill("");

    // 只在临时库补上派生关系。保留这页已确认的编号，检查子会话也不会误用它。
    const db = openFixtureDatabase(join(hubHome, "alex.db"));
    try {
      expect(db.prepare("UPDATE threads SET came_from=? WHERE id=?").run(first, second).changes).toBe(1);
    } finally { db.close(); }
    expect((await request.patch("/api/v1/threads/" + second, { data: { title: "采购费用核查" } })).ok()).toBeTruthy();
    const parent = page.locator("[data-came-from]");
    await expect(parent).toBeVisible();
    await up();
    await parent.click();
    await expect(page).toHaveURL("/c/" + first);
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(editor).toHaveAttribute("aria-keyshortcuts", "ArrowUp");
    await up(words);
    await editor.fill("");
    expect(prompts).toEqual([words, "计算含税费用"]);

    // 最新输入已撤回，不能跳过它把第一句带回来。只是回环 Hub 的隐藏操作。
    const last = "再核对运费";
    await say(last);
    await up(last);
    await editor.fill("");
    const detail = await (await request.get("/api/v1/threads/" + first)).json();
    const message = detail.messages.find(m => m.SenderType === "user" && m.Content === last);
    expect((await request.post("/api/v1/channels/feishu/recall", { data: { message_id: message.ExternalMsgID } })).ok()).toBeTruthy();
    await expect(page.locator("#reply-" + message.ID)).toContainText("正文已隐藏");
    await up();
    await say("补充验收时间");
    await page.reload();
    await expect(answer(page, "补充验收时间")).toBeVisible();
    await up();
    expect(prompts).toEqual([words, "计算含税费用", last, "补充验收时间"]);
  });
});

// 打字只该重画输入框。整页跟着重画时，每个字都要把滚动位置重新对一遍，内容一多打字就卡。
test.describe(() => {
  test.use({ entry: "domain" });
  for (const { name, path } of boxes) {
    test(name + "打字不让整页跟着重画", async ({ page, request }) => {
      const at = path === "/" ? "/" : "/c/" + (await start(request, "先说一句"));
      await page.addInitScript(() => {
        window.placed = 0;
        const find = Element.prototype.querySelector;
        Element.prototype.querySelector = function (selector) {
          if (selector.includes(":popover-open:not([role=tooltip])")) window.placed++;
          return find.call(this, selector);
        };
      });
      const placed = () => page.evaluate(() => window.placed);
      await page.goto(at);
      await expect(box(page)).toBeEnabled();
      if (path !== "/") await expect(answer(page, "先说一句")).toBeVisible();
      await expect(async () => {
        const seen = await placed();
        await page.waitForTimeout(500);
        expect(await placed()).toBe(seen);
      }).toPass();
      const before = await placed();
      expect(before, "探针没挂上，下面数不出东西").toBeGreaterThan(0);
      const words = "核对这批采购的交期和收货时段是否一致";
      await box(page).pressSequentially(words, { delay: 30 });
      await expect(box(page)).toHaveValue(words);
      // 框由空变非空重画一次，偶尔赶上一次刷新；跟着字数涨就是又订阅了全文。
      expect((await placed()) - before).toBeLessThan(5);
    });
  }
});

test("草稿按对话分开，互不串也互不清", async ({ page, request }) => {
  const [first, second] = [await start(request, "第一组"), await start(request, "第二组")];
  const drafts = { "/": "首页的草稿", "/c": "新对话的草稿", ["/c/" + first]: "第一组的草稿", ["/c/" + second]: "第二组的草稿" };
  for (const [path, text] of Object.entries(drafts)) {
    await page.goto(path);
    await expect(box(page)).toBeEnabled();
    await expect(box(page)).toHaveValue("");
    await box(page).fill(text);
  }
  for (const [path, text] of Object.entries(drafts)) {
    await page.goto(path);
    await expect(box(page)).toHaveValue(text);
  }
  await page.goto("/c/" + first);
  await expect(box(page)).toBeEnabled();
  await box(page).press("Enter");
  await expect(answer(page, "第一组的草稿")).toBeVisible();
  drafts["/c/" + first] = "";
  for (const [path, text] of Object.entries(drafts)) {
    await page.goto(path);
    await expect(box(page)).toHaveValue(text);
  }
});

test("发送还没返回就离开这一页，回来不会再看到已经发出的字", async ({ page, request }) => {
  const id = await start(request, "第一组");
  await page.goto("/c/" + id);
  let held;
  await page.route(SEND, (r) => { held = r; }, { times: 1 });
  await box(page).fill("已经发出");
  await box(page).press("Enter");
  await expect.poll(() => Boolean(held)).toBe(true);
  await go(page, "/nodes");
  const done = page.waitForResponse(SEND);
  await held.continue();
  await (await done).finished();
  await page.goBack();
  await expect(answer(page, "已经发出")).toBeVisible();
  await expect(box(page)).toHaveValue("");
  await page.reload();
  await expect(box(page)).toHaveValue("");
});

test("对话里的话送到了，没等到回音就刷新，自己收走；没送到的回到框里，框里有字就单独列着，能再发也能不管", async ({ page, request }) => {
  const id = await start(request, "第一组");
  const lost = page.locator("[data-unheard]");
  const cut = async () => {
    let go;
    const held = new Promise((done) => (go = done));
    await page.route(SEND, async (r) => { await held; await r.abort("connectionreset"); }, { times: 1 });
    return go;
  };
  await page.goto("/c/" + id);
  await expect(answer(page, "第一组")).toBeVisible();
  (await cut())();
  await box(page).fill("没有送到");
  await box(page).press("Enter");
  await expect(page.getByText(FAILED)).toBeVisible();
  await page.reload();
  await expect(answer(page, "第一组")).toBeVisible();
  await expect(box(page)).toHaveValue("没有送到");
  await expect(page.getByText(FAILED)).toBeVisible();
  await page.route(SEND, async (r) => { await r.fetch(); }, { times: 1 });
  await box(page).fill("已经送到");
  await box(page).press("Enter");
  await expect(answer(page, "已经送到")).toBeVisible();
  await page.reload();
  await expect(answer(page, "已经送到")).toBeVisible();
  await expect(page.locator("[data-sending]")).toHaveCount(0);
  await expect(box(page)).toHaveValue("");
  await expect(page.getByText(FAILED)).toHaveCount(0);
  let go = await cut();
  await box(page).fill("没有送到");
  await box(page).press("Enter");
  await box(page).fill("接着写第二段");
  go();
  await expect(lost).toContainText("没有送到" + FAILED);
  await page.reload();
  await expect(lost).toContainText("没有送到" + FAILED);
  await capture(page, "unheard-chat");
  await button(page, "再发一次").click();
  await expect(answer(page, "没有送到")).toBeVisible();
  await expect(lost).toHaveCount(0);
  await expect(box(page)).toHaveValue("接着写第二段");
  // 不想要了就放下，刷新也不再出来。
  go = await cut();
  await box(page).fill("这句算了");
  await box(page).press("Enter");
  await box(page).fill("换成这句");
  go();
  await expect(lost).toContainText("这句算了");
  await button(page, "不管它了").click();
  await expect(lost).toHaveCount(0);
  await page.reload();
  await expect(box(page)).toHaveValue("换成这句");
  await expect(lost).toHaveCount(0);
  const { messages } = await (await request.get("/api/v1/threads/" + id)).json();
  expect(messages.filter((m) => m.SenderType === "user").map((m) => m.Content)).toEqual(["第一组", "已经送到", "没有送到"]);
});

test("对话里带着附件的话送到了，没等到回音，读到对话里有它，附件也一起收走", async ({ page, request }) => {
  const id = await start(request, "第一组");
  await page.goto("/c/" + id);
  await expect(answer(page, "第一组")).toBeVisible();
  await page.locator("input[type=file]").setInputFiles({ name: "notes.txt", mimeType: "text/plain", buffer: Buffer.from("release 42") });
  const chip = page.locator("[data-pending-attachments]").getByText("notes.txt");
  await expect(chip).toBeVisible();
  await box(page).fill("看看附件");
  await expect(button(page, "发送消息")).toBeEnabled();
  await page.route(SEND, async (r) => { await r.fetch(); await r.abort("connectionreset"); }, { times: 1 });
  await box(page).press("Enter");
  await expect(answer(page, "看看附件")).toBeVisible();
  await expect(box(page)).toHaveValue("");
  await expect(chip).toHaveCount(0);
  await expect(page.getByText("没送到")).toHaveCount(0);
});

for (const width of [1440, 390])
  test.describe("域名入口 " + width, () => {
    test.use({ entry: "domain", viewport: { width, height: 844 } });

    test(width + "px 新对话里带附件的话送到了没等到回音，问清楚以前只留上面那一行，刷新或走开再回来都在；问到了就带去那条对话，只做一次", async ({ page, request }) => {
      const users = async () => {
        const { threads } = await (await request.get("/api/v1/threads")).json();
        const all = await Promise.all((threads ?? []).map(async ({ ID }) => (await (await request.get("/api/v1/threads/" + ID)).json()).messages ?? []));
        return all.flat().filter((m) => m.SenderType === "user").map((m) => [m.Content, m.Attachments?.length]);
      };
      const going = page.locator("[data-sending]");
      const alone = async () => {
        await expect(going).toContainText("看看附件notes.txt没等到回音，不知道送到没有");
        await expect(box(page)).toHaveValue("");
        await box(page).press("ControlOrMeta+Enter");
        await page.waitForTimeout(500);
        expect(await users()).toEqual([["看看附件", 1]]);
      };
      await page.goto("/c");
      await page.locator("input[type=file]").setInputFiles({ name: "notes.txt", mimeType: "text/plain", buffer: Buffer.from("release 42") });
      await box(page).fill("看看附件");
      await expect(button(page, "发送消息")).toBeEnabled();
      await page.route(SAID, (r) => r.abort("connectionreset"));
      await page.route(SEND, async (r) => { await r.fetch(); await r.abort("connectionreset"); }, { times: 1 });
      await button(page, "发送消息").click();
      await alone();
      // 手机上写着字的时候键盘占着下面，收起来底栏才回来。
      await box(page).blur();
      const nav = page.locator("nav:visible, aside:visible");
      await nav.getByRole("link", { name: "总台", exact: true }).click();
      await expect(page).toHaveURL("/");
      await page.goBack();
      await alone();
      await page.reload();
      await alone();
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
      await capture(page, "unheard-file");
      // 自己又写了一样的字，不带附件，那是另一句，跟着去那条对话。
      await box(page).fill("看看附件");
      await expect(going).toContainText("看看附件notes.txt");
      await page.unroute(SAID);
      await expect(page).toHaveURL(/\/c\/thr_/);
      await expect(answer(page, "看看附件")).toBeVisible();
      await expect(going).toHaveCount(0);
      await expect(box(page)).toHaveValue("看看附件");
      expect(await users()).toEqual([["看看附件", 1]]);
      await page.goto("/c");
      await expect(box(page)).toHaveValue("");
      await expect(page.locator("[data-sending], [data-unheard]")).toHaveCount(0);
    });

    test(width + "px 带附件的话还在路上就离开又回来，被说没办：字、附件和原因都回来；框里另写着，就写在上面，刷新也在，再发一次附件还跟着", async ({ page, request }) => {
      const tier = async (harness) => expect((await request.put("/api/v1/tiers/workhorse", { data: { candidates: [{ harness }], is_default: true } })).ok()).toBe(true);
      const users = async () => {
        const { threads } = await (await request.get("/api/v1/threads")).json();
        const all = await Promise.all((threads ?? []).map(async ({ ID }) => (await (await request.get("/api/v1/threads/" + ID)).json()).messages ?? []));
        return all.flat().filter((m) => m.SenderType === "user").map((m) => [m.Content, m.Attachments?.length]);
      };
      const lost = page.locator("[data-unheard]");
      const going = page.locator("[data-sending]");
      const chip = button(page, "移除 notes.txt");
      const nav = page.locator("nav:visible, aside:visible");
      const away = async (words) => {
        await page.locator("input[type=file]").setInputFiles({ name: "notes.txt", mimeType: "text/plain", buffer: Buffer.from("release 42") });
        await box(page).fill(words);
        await expect(button(page, "发送消息")).toBeEnabled();
        let go;
        const held = new Promise((done) => (go = done));
        await page.route(SEND, async (r) => { const res = await r.fetch(); expect(res.ok()).toBe(false); await held; await r.fulfill({ response: res }); }, { times: 1 });
        await button(page, "发送消息").click();
        await expect(going).toBeVisible();
        await nav.getByRole("link", { name: "总台", exact: true }).click();
        await expect(page).toHaveURL("/");
        return go;
      };
      await tier("codex"); // 这台设备上没有装，Alex 真的会说没办
      await page.goto("/c");
      const words = "看看附件里第三节写得对不对，再把结论写进发布说明";
      let go = await away(words);
      await page.goBack();
      await expect(going).toContainText(words + "notes.txt");
      await expect(box(page)).toHaveValue("");
      await box(page).fill("另外写着的");
      go();
      await expect(lost).toContainText(words + "notes.txt");
      await expect(lost).toContainText(/没送到：.*没有装 Codex/);
      await expect(box(page)).toHaveValue("另外写着的");
      await expect(chip).toHaveCount(0);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
      await capture(page, "refused-file");
      await page.reload();
      await expect(lost).toContainText(words + "notes.txt");
      await tier("fake");
      await button(page, "再发一次").click();
      await expect(answer(page, words)).toBeVisible();
      expect(await users()).toEqual([[words, 1]]);
      await expect(box(page)).toHaveValue("另外写着的");
      // 只有附件没有字，说没办的时候还没回来。
      await tier("codex");
      await page.goto("/c");
      await expect(box(page)).toHaveValue("");
      await expect(lost).toHaveCount(0);
      go = await away("");
      go();
      await page.waitForTimeout(500);
      await page.goBack();
      await expect(chip).toBeVisible();
      await expect(box(page)).toHaveValue("");
      await expect(page.locator("main").getByRole("alert")).toHaveText(/没送到：.*没有装 Codex/);
      await expect(lost).toHaveCount(0);
      await tier("fake");
      await button(page, "发送消息").click();
      await expect.poll(async () => new Set((await users()).map(String))).toEqual(new Set([words + ",1", "请查看附件内容并给出分析。,1"]));
    });

    test(width + "px 人没离开时被说没办，字和附件回到框里，原因写在框下面，不列两遍；走开、刷新再回来都在，改了字再发就是另一句", async ({ page, request }) => {
      const id = await start(request, "甲对话");
      await page.goto("/c/" + id);
      await expect(answer(page, "甲对话")).toBeVisible();
      const lost = page.locator("[data-unheard]");
      const why = page.locator("main").getByRole("alert");
      const NO = "没送到：这台设备上没有装 Codex";
      const no = async () => {
        let go;
        const held = new Promise((done) => (go = done));
        await page.route(SEND, async (r) => { await held; await r.fulfill({ status: 400, contentType: "text/plain", body: "这台设备上没有装 Codex" }); }, { times: 1 });
        return go;
      };
      const numbers = [];
      page.on("request", (r) => SEND.test(r.url()) && numbers.push(r.postDataJSON().external_msg_id));
      await page.locator("input[type=file]").setInputFiles({ name: "notes.txt", mimeType: "text/plain", buffer: Buffer.from("release 42") });
      const chip = button(page, "移除 notes.txt");
      await box(page).fill("看看附件");
      await expect(button(page, "发送消息")).toBeEnabled();
      (await no())();
      await button(page, "发送消息").click();
      const back = async (words) => {
        await expect(why).toHaveText(NO);
        await expect(box(page)).toHaveValue(words);
        await expect(chip).toHaveCount(1);
        await expect(lost).toHaveCount(0);
      };
      await back("看看附件");
      await page.locator("nav:visible, aside:visible").getByRole("link", { name: "总台", exact: true }).click();
      await expect(page).toHaveURL("/");
      await page.goBack();
      await back("看看附件");
      await page.reload();
      await back("看看附件");
      (await no())();
      await button(page, "发送消息").click();
      await expect.poll(() => numbers.length).toBe(2);
      await back("看看附件");
      await box(page).fill("看看附件第三节");
      await back("看看附件第三节");
      await button(page, "发送消息").click();
      await expect(answer(page, "看看附件第三节")).toBeVisible();
      await expect(why).toHaveCount(0);
      await expect(lost).toHaveCount(0);
      await expect(chip).toHaveCount(0);
      expect(numbers[1], "一个字没改，还是同一句").toBe(numbers[0]);
      expect(numbers[2], "改了字，就是另一句").not.toBe(numbers[0]);
      // 一句列在上面，又一句回到框里；收掉上面那句，框里改到一半的不动，改之前的样子不会冒出来。
      let go = await no();
      await box(page).fill("接着往下做");
      await box(page).press("ControlOrMeta+Enter");
      await box(page).fill("换成这句");
      go();
      await expect(lost).toContainText("接着往下做" + NO);
      go = await no();
      await box(page).press("ControlOrMeta+Enter");
      go();
      await expect(why).toHaveText(NO);
      await box(page).fill("再换一句");
      await button(lost, "不管它了").click();
      await expect(lost).toHaveCount(0);
      await expect(box(page)).toHaveValue("再换一句");
      const { messages } = await (await request.get("/api/v1/threads/" + id)).json();
      expect(messages.filter((m) => m.SenderType === "user").map((m) => [m.Content, m.Attachments?.length ?? 0])).toEqual([["甲对话", 0], ["看看附件第三节", 1]]);
    });

    test(width + "px 甲的话被说没办时人在乙，乙那边不写，回到甲字和原因都在，刷新也在", async ({ page, request }) => {
      const [a, b] = [await start(request, "甲对话"), await start(request, "乙对话")];
      await page.goto("/c/" + b);
      await expect(answer(page, "乙对话")).toBeVisible();
      await page.evaluate((to) => history.pushState(null, "", to), "/c/" + a);
      await expect(answer(page, "甲对话")).toBeVisible();
      let go;
      const held = new Promise((done) => (go = done));
      await page.route(SEND, async (r) => { await held; await r.fulfill({ status: 400, contentType: "text/plain", body: "这台设备上没有装 Codex" }); }, { times: 1 });
      await box(page).fill("只说给甲");
      await button(page, "发送消息").click();
      await page.goBack();
      await expect(answer(page, "乙对话")).toBeVisible();
      go();
      await page.waitForTimeout(800);
      await expect(page.locator("main")).not.toContainText("没有装 Codex");
      await expect(box(page)).toHaveValue("");
      await page.goForward();
      const both = async () => {
        await expect(box(page)).toHaveValue("只说给甲");
        await expect(page.locator("main").getByRole("alert")).toHaveText("没送到：这台设备上没有装 Codex");
        await expect(page.locator("[data-unheard]")).toHaveCount(0);
      };
      await both();
      await page.reload();
      await both();
    });

    test(width + "px 甲的话没等到回音、问清楚是没送到时人在乙，乙那边不写，回到甲写着", async ({ page, request }) => {
      const [a, b] = [await start(request, "甲对话"), await start(request, "乙对话")];
      await page.goto("/c/" + b);
      await expect(answer(page, "乙对话")).toBeVisible();
      await page.evaluate((to) => history.pushState(null, "", to), "/c/" + a);
      await expect(answer(page, "甲对话")).toBeVisible();
      let cut;
      const held = new Promise((done) => (cut = done));
      await page.route(SEND, async (r) => { await held; await r.abort("connectionreset"); }, { times: 1 });
      await box(page).fill("只说给甲");
      await button(page, "发送消息").click();
      await page.goBack();
      await expect(answer(page, "乙对话")).toBeVisible();
      cut();
      await page.waitForTimeout(800);
      await expect(page.locator("main")).not.toContainText(/没送到|没等到回音/);
      await expect(box(page)).toHaveValue("");
      await page.goForward();
      await expect(box(page)).toHaveValue("只说给甲");
      await expect(page.locator("main").getByRole("alert")).toHaveText(FAILED);
    });
  });

test("对话里已经存着一样的一句，这次的没送到，字还留着，再发就是第二句", async ({ page, request }) => {
  const id = await start(request, "推送发布分支 [FAKE:APPROVAL]");
  await page.goto("/c/" + id);
  await expect(button(page.locator("[data-approval-card]"), "批准")).toBeEnabled();
  await box(page).fill("接着往下做");
  await box(page).press("Enter");
  const waiting = page.locator("[data-waiting]");
  await expect(waiting).toHaveCount(1);
  await expect(box(page)).toHaveValue("");
  await page.route(SEND, (r) => r.abort("connectionreset"), { times: 1 });
  await box(page).fill("接着往下做");
  await box(page).press("Enter");
  await expect(page.getByText(FAILED)).toBeVisible();
  await page.waitForTimeout(500);
  await expect(box(page)).toHaveValue("接着往下做");
  await box(page).press("Enter");
  await expect(waiting).toHaveCount(2);
  await expect(box(page)).toHaveValue("");
});

test("首页还在挑哪条对话接着做，就刷新了页面，自己问到送到了哪儿，写出来，只做一次", async ({ page, request }) => {
  let asked = 0;
  const slow = http.createServer((_, res) => {
    asked++;
    setTimeout(() => res.end(JSON.stringify({ choices: [{ message: { content: '{"choice":"say_new","sure":1}' } }] })), 1500);
  }).listen(0, "127.0.0.1");
  try {
    await once(slow, "listening");
    const set = await request.put("/api/v1/classifier", {
      headers: { "X-Alex-Web": "1" },
      data: { on: true, candidates: [{ endpoint: `http://127.0.0.1:${slow.address().port}/v1/chat/completions`, model: "slow" }] },
    });
    expect(set.ok(), await set.text()).toBe(true);
    await page.goto("/");
    await box(page).fill("刚发就刷新");
    await box(page).press("Enter");
    await expect.poll(() => asked).toBe(1);
    await page.reload();
    // 刷新前那句还没有着落，写在上面，不回到框里让人再发一遍。
    await expect(page.locator("[data-sending]")).toContainText("刚发就刷新");
    await expect(box(page)).toHaveValue("");
    await expect(mine(page)).toContainText("刚发就刷新");
    await expect(page.locator("[data-sending]")).toHaveCount(0);
    expect(await titles(request)).toEqual(["刚发就刷新"]);
    await enter(page, "刚发就刷新");
    await expect(answer(page, "刚发就刷新")).toBeVisible();
  } finally {
    slow.closeAllConnections();
    slow.close();
  }
});

test("发送还没返回就离开又回来，再说一句就排在它后面，两句各发一次，先后不乱", async ({ page, request }) => {
  const prompts = sends(page);
  const id = await start(request, "第一组");
  await page.goto("/c/" + id);
  let held;
  await page.route(SEND, (r) => { held = r; }, { times: 1 });
  await box(page).fill("只要一次");
  await box(page).press("Enter");
  await expect.poll(() => Boolean(held)).toBe(true);
  await go(page, "/nodes");
  await page.goBack();
  await expect(page.locator("[data-sending]")).toContainText("只要一次");
  await expect(box(page)).toHaveValue("");
  await expect(button(page, "发送消息")).toBeDisabled();
  await box(page).press("Enter");
  await box(page).fill("后来写的");
  await box(page).press("Enter");
  await expect(box(page)).toHaveValue("");
  await expect(page.locator("[data-sending]")).toHaveText([/^只要一次/, /^后来写的.*等前一句有了着落就发/]);
  expect(prompts).toEqual(["只要一次"]);
  await held.continue();
  await expect(answer(page, "只要一次")).toBeVisible();
  await expect(page.locator("[data-user-message]")).toHaveText(["第一组", "只要一次", "后来写的"]);
  expect(prompts).toEqual(["只要一次", "后来写的"]);
});

test("断网时按了发送再换到别的对话，恢复网络后不会把那边写到一半的话发出去", async ({ page, request }) => {
  const [first, second] = [await start(request, "第一组"), await start(request, "第二组")];
  const open = async (text) => {
    await talk(page, text).first().click();
    await expect(answer(page, text)).toBeVisible();
  };
  // 两条都打开过，断网时才都能写。
  await page.goto("/c");
  await showAll(page);
  await open("第二组");
  await open("第一组");
  await page.route(SEND, (r) => r.abort("internetdisconnected"));
  await page.evaluate(() => window.dispatchEvent(new Event("offline")));
  await box(page).fill("给第一组的话");
  await box(page).press("Enter");
  await expect(page.getByText(FAILED)).toBeVisible();
  await open("第二组");
  await expect(page.getByText(FAILED), "说在它自己的那条对话里").toHaveCount(0);
  await expect(page).toHaveURL("/c/" + second);
  await box(page).fill("第二组写到一半");
  await page.unroute(SEND);
  const prompts = sends(page);
  await page.evaluate(() => window.dispatchEvent(new Event("online")));
  await page.waitForTimeout(1000);
  expect(prompts).toEqual([]);
  await expect(box(page)).toHaveValue("第二组写到一半");
  await page.goto("/c/" + first);
  await expect(box(page)).toHaveValue("给第一组的话");
});

// 手机横过来宽过 768，页面换成宽的样子。键盘不能收起来，正看着的那句也不能跑。
for (const entry of ["local", "domain"])
  test.describe("写到一半转屏 " + entry, () => {
    test.use({ entry });
    for (const path of ["首页", "对话页"])
      test(`${path}写到一半把手机横过来再竖回去，不用再点一次输入框，接着写的字都在`, async ({ page }) => {
        await page.setViewportSize({ width: 390, height: 844 });
        await page.goto("/c");
        await box(page).fill("先说一句");
        await box(page).press("Enter");
        await expect(answer(page, "先说一句")).toBeVisible();
        if (path === "首页") await page.goto("/");
        await expect(box(page)).toBeEnabled();
        await box(page).click();
        await page.keyboard.type("竖着写的，");
        await page.setViewportSize({ width: 844, height: 390 });
        await expect(page.locator(".look [data-tier=wide]").first()).toBeVisible();
        await page.keyboard.type("横过来写的，");
        await expect(box(page)).toBeFocused();
        await page.setViewportSize({ width: 390, height: 844 });
        await expect(page.locator(".look [data-tier=mobile]").first()).toBeVisible();
        await page.keyboard.type("又竖回来写的");
        await expect(box(page)).toBeFocused();
        await expect(box(page)).toHaveValue("竖着写的，横过来写的，又竖回来写的");
        await expect(box(page)).toBeInViewport({ ratio: 1 });
      });
  });
