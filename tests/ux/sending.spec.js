import { test, expect, capture } from "./fixture.js";
import { connect, pair } from "./device.js";
import { lineShut, mine, unfold } from "./home.js";

// 一按发送，字和附件就离开输入框，另外记着。框里的都是后面写的，不管前一句怎么样，一个字都不能动。
test.describe.configure({ timeout: 60000 });
const SEND = /\/api\/v1\/(chat|intake)\/send$/;
const headers = { "X-Alex-Web": "1" };
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const button = (root, name) => root.getByRole("button", { name, exact: true });
const answer = (page, text) => page.locator("[data-turn-answer]").filter({ hasText: "ack: " + text });
const going = (page) => page.locator("[data-sending]");
const unsent = (page) => page.locator("[data-unheard]");
const waiting = (page) => page.locator("[data-pending-attachments]");
/** 已经在对话里的那句。还在交出去、没送到的不算。 */
const said = (page) => page.locator("[data-user-message]:not([data-sending] *, [data-unheard] *)");

/** 点输入框旁边的权限，换一档。没动过就是设置里的「自动」。 */
const permission = async (page, mode) => {
  await unfold(page);
  await page.locator("[data-perm-trigger]:visible").click();
  await page.locator(`[data-perm-option="${mode}"]`).click();
};
/** 手机上收在这条对话的「更多」里。 */
const startOver = async (page) => {
  if (page.viewportSize().width > 768) return button(page, "新建对话").locator("visible=true").first().click();
  await button(page.locator(".mob-top"), "更多").click();
  await page.getByRole("menuitem", { name: "新建对话", exact: true }).click();
};

const pass = (r) => r.continue();
const refuse = (r) => r.fulfill({ status: 400, contentType: "text/plain", body: "这台设备上没有装 Codex" });
/** 送到了，回音丢了。 */
const unheard = async (r) => { await r.fetch(); await r.abort("connectionreset"); };

/** 扣住下一次发送，返回放行。 */
async function hold(page, end) {
  let go;
  const held = new Promise((done) => (go = done));
  await page.route(SEND, async (r) => { await held; await end(r).catch(() => {}); }, { times: 1 });
  return go;
}

const read = async (request, path) => (await request.get("/api/v1/" + path, { headers })).json();
/** 每条对话里本人说过的话。 */
async function told(request) {
  const { threads } = await read(request, "threads");
  const all = await Promise.all((threads ?? []).map((t) => read(request, "threads/" + t.ID)));
  return all.map((t) => (t.messages ?? []).filter((m) => m.SenderType === "user").map((m) => m.Content)).filter((t) => t.length);
}

async function start(request, prompt) {
  const res = await request.post("/api/v1/chat/send", { headers, data: { prompt, harness: "fake" } });
  expect(res.ok(), await res.text()).toBeTruthy();
  return "/c/" + (await res.json()).thread_id;
}

async function attach(page, name) {
  await page.locator("main input[type=file]").setInputFiles({ name, mimeType: "text/plain", buffer: Buffer.from(name) });
  await expect(button(page, "移除 " + name)).toBeVisible();
  await expect(waiting(page).getByRole("status")).toHaveCount(0);
}

const go = async (page, path) => {
  await page.evaluate((to) => history.pushState(null, "", to), path);
  await expect(page).toHaveURL(path);
};

for (const [entry, width] of [["local", 1440], ["domain", 390]]) {
  test.describe(entry + " " + width, () => {
    test.use({ entry, viewport: { width, height: 844 } });

    // 手机上靠按钮发送，焦点还在输入框里。
    const press = async (page) => {
      if (width > 500) return box(page).press("Enter");
      await page.locator("main").getByRole("button", { name: /^发送(消息)?$/ }).click();
      await box(page).focus();
    };
    const open = async (page, request, prompt = "先开一条") => {
      const path = await start(request, prompt);
      await page.goto(path);
      await expect(answer(page, prompt)).toBeVisible();
      return path;
    };

    for (const where of ["首页", "对话页"]) {
      const at = async (page, request) => (where === "首页" ? page.goto("/") : open(page, request));

      for (const [first, second] of [["好", "好的，再把日期补全"], ["继续", "继续"]])
        test(`${where}：「${first}」还在路上，接着打「${second}」，一个字都不少，按了就排上，都只说一遍`, async ({ page, request }) => {
          await at(page, request);
          const release = await hold(page, pass);
          await box(page).fill(first);
          await press(page);
          await expect(box(page)).toHaveValue("");
          await box(page).pressSequentially(second, { delay: 20 });
          await expect(box(page)).toHaveValue(second);
          release();
          await expect(going(page)).toHaveCount(0);
          await expect(box(page)).toHaveValue(second);
          if (where === "首页") {
            await expect(page).toHaveURL("/");
            await expect(mine(page)).toContainText(first);
          }
          await press(page);
          await expect.poll(async () => (await told(request)).flat().sort()).toEqual([first, second, ...(where === "首页" ? [] : ["先开一条"])].sort());
        });

      test(`${where}：用输入法打后一句的时候前一句没送到，打到一半的拼音不断，原因写在上面`, async ({ page, request }) => {
        await at(page, request);
        const release = await hold(page, refuse);
        await box(page).fill("继续");
        await press(page);
        await expect(box(page)).toHaveValue("");
        const ime = await page.context().newCDPSession(page);
        const spell = async (letters) => {
          for (let i = 1; i <= letters.length; i++) await ime.send("Input.imeSetComposition", { text: letters.slice(0, i), selectionStart: i, selectionEnd: i });
        };
        // 分两次上屏，头一次和前一句一样。
        await box(page).focus();
        await spell("jixu");
        await ime.send("Input.insertText", { text: "继续" });
        await spell("bari");
        release();
        await expect(unsent(page)).toContainText("继续");
        await expect(unsent(page)).toContainText("没送到：这台设备上没有装 Codex");
        await ime.send("Input.imeSetComposition", { text: "bariqi", selectionStart: 6, selectionEnd: 6 });
        await ime.send("Input.insertText", { text: "把日期补全" });
        await expect(box(page)).toHaveValue("继续把日期补全");
        await capture(page, "refused-while-typing");
        await button(unsent(page), "再发一次").click();
        await expect(unsent(page)).toHaveCount(0);
        await expect.poll(async () => (await told(request)).flat()).toContain("继续");
        await expect(box(page)).toHaveValue("继续把日期补全");
      });

      test(`${where}：前一句在路上时给后一句选了询问，前一句到了还是询问，发出去也是`, async ({ page, request }) => {
        await at(page, request);
        const modes = [];
        page.on("request", (r) => SEND.test(r.url()) && modes.push([r.postDataJSON().prompt, r.postDataJSON().permission_mode]));
        const release = await hold(page, pass);
        await box(page).fill("第一句");
        await press(page);
        await permission(page, "default");
        const { pathname } = new URL(page.url());
        release();
        await expect(going(page)).toHaveCount(0);
        await expect.poll(async () => (await told(request)).flat()).toContain("第一句");
        // 选好了还没打字，也是在写下一句，不把人带走。
        await box(page).fill("第二句动手前先问");
        await expect(page).toHaveURL(pathname);
        await expect(page.locator("[data-perm-trigger]:visible")).toHaveText("询问");
        await capture(page, "still-asks-first");
        await press(page);
        await expect.poll(async () => (await told(request)).flat()).toContain("第二句动手前先问");
        expect(modes).toEqual([["第一句", undefined], ["第二句动手前先问", "default"]]);
      });

      test(`${where}：请求一直挂着，不会一直写正在交出去，到时写没等到回音，问到了就算送到，只做一遍`, async ({ page, request }) => {
        // 真等是半分钟以内，这里快十倍。
        await page.addInitScript(() => {
          const real = AbortSignal.timeout.bind(AbortSignal);
          AbortSignal.timeout = (ms) => real(ms > 20_000 && ms < 30_000 ? ms / 10 : ms);
        });
        await at(page, request);
        const asked = [];
        page.on("request", (r) => /\/chat\/said\//.test(r.url()) && asked.push(r.url().split("/").pop()));
        await page.route(SEND, async (r) => { await r.fetch(); }, { times: 1 }); // 送到了，连接却一直挂着
        await page.route("**/api/v1/chat/said/**", () => {}, { times: 1 }); // 头一次问也挂着
        // 对话里、线上读得到那句，就已经算送到了；这里连它们也读不到。
        let read;
        const unread = new Promise((ok) => (read = ok));
        if (where === "首页") read = await lineShut(page);
        else await page.route(/\/api\/v1\/threads\/thr_/, (r) => unread.then(() => r.continue()));
        const sent = page.waitForRequest(SEND);
        await box(page).fill("把发布说明发出去");
        await press(page);
        const { external_msg_id } = (await sent).postDataJSON();
        await expect(going(page)).toContainText(where === "首页" ? /把发布说明发出去[^]*正在看放到哪/ : /把发布说明发出去[^]*正在交出去/);
        await expect(going(page)).toContainText(/把发布说明发出去\s*没等到回音，不知道送到没有/);
        read();
        await expect(box(page)).toHaveValue("");
        await expect(going(page)).toHaveCount(0);
        await expect(box(page)).toHaveValue("");
        await expect(page.getByText("没送到：")).toHaveCount(0);
        expect(new Set(asked)).toEqual(new Set([external_msg_id]));
        if (where === "首页") await expect(mine(page)).toContainText("把发布说明发出去");
        else await expect(said(page)).toHaveText(["先开一条", "把发布说明发出去"]);
        expect((await told(request)).flat().sort()).toEqual(["把发布说明发出去", ...(where === "首页" ? [] : ["先开一条"])].sort());
      });
    }

    test("新对话说完第一句接着写，写的字、附件连同还在传的都跟过去，读详情再慢也不断，按了就在同一条里排上", async ({ page, request }) => {
      await page.goto("/c");
      await page.route(/\/api\/v1\/threads\/thr_[^/]+$/, async (r) => { await new Promise((done) => setTimeout(done, 600)); await r.continue().catch(() => {}); });
      let uploaded;
      const slow = new Promise((done) => (uploaded = done));
      const release = await hold(page, pass);
      await box(page).fill("核对发布清单");
      await press(page);
      await expect(box(page)).toHaveValue("");
      await attach(page, "传好的.txt");
      await page.route("**/api/v1/assets", async (r) => { await slow; await r.continue(); }, { times: 1 });
      await page.locator("main input[type=file]").setInputFiles({ name: "还在传.txt", mimeType: "text/plain", buffer: Buffer.from("慢") });
      await expect(waiting(page)).toContainText("上传中…");
      await box(page).focus();
      const typed = "先看版本号再看每个链接能不能打开";
      for (const [i, letter] of [...typed].entries()) {
        await page.keyboard.type(letter);
        if (i === 4) release();
        await page.waitForTimeout(60);
      }
      await expect(page).toHaveURL(/\/c\/.+/);
      await expect(box(page)).toHaveValue(typed);
      await expect(box(page)).toBeFocused();
      await expect(button(page, "发送消息")).toBeDisabled();
      uploaded();
      await expect(waiting(page).getByRole("status")).toHaveCount(0);
      await expect(waiting(page).getByRole("button")).toHaveCount(2);
      await capture(page, "came-along");
      await press(page);
      await expect(answer(page, typed)).toBeVisible();
      await expect(waiting(page)).toHaveCount(0);
      await expect.poll(() => told(request)).toEqual([["核对发布清单", typed]]);
      await page.goto("/c");
      await expect(box(page)).toHaveValue("");
      await expect(waiting(page)).toHaveCount(0);
    });

    test("新对话连着说三句，后两句先排着、说清在等什么，都进同一条，先后不乱；排着的能拿回来", async ({ page, request }) => {
      await page.goto("/c");
      const bodies = [];
      page.on("request", (r) => SEND.test(r.url()) && bodies.push(r.postDataJSON()));
      const release = await hold(page, pass);
      for (const words of ["第一句", "第二句", "第三句", "第四句"]) {
        await box(page).fill(words);
        await press(page);
        await expect(box(page)).toHaveValue("");
      }
      await expect(going(page)).toHaveText([/^第一句[^]*正在交出去/, /^第二句\s*等前一句有了着落就发/, /^第三句/, /^第四句/]);
      await capture(page, "in-line");
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
      await box(page).fill("又写了一点");
      await button(going(page).filter({ hasText: "第三句" }), "放回输入框").click();
      await expect(box(page)).toHaveValue("第三句\n又写了一点");
      release();
      await expect(going(page)).toHaveCount(0);
      await expect(page).toHaveURL(/\/c\/.+/);
      await expect(said(page)).toHaveText(["第一句", "第二句", "第四句"]);
      await expect(box(page)).toHaveValue("第三句\n又写了一点");
      expect(await told(request)).toEqual([["第一句", "第二句", "第四句"]]);
      // 后两句按下时还没有这条对话，轮到时就接着它用的设备和执行器，不重新挑。
      expect(bodies.slice(1)).toEqual(Array(2).fill(expect.objectContaining({ thread_id: page.url().split("/").pop(), harness: "fake", node: expect.any(String) })));
      expect(bodies[2]).not.toHaveProperty("tier");
    });

    test("新对话第一句在路上，后一句选了询问就按：进同一条，按询问发，执行器接着用", async ({ page, request }) => {
      await page.goto("/c");
      const bodies = [];
      page.on("request", (r) => SEND.test(r.url()) && bodies.push(r.postDataJSON()));
      const release = await hold(page, pass);
      await box(page).fill("第一句");
      await press(page);
      await permission(page, "default");
      await box(page).fill("第二句动手前先问");
      await press(page);
      release();
      await expect(answer(page, "第二句动手前先问")).toBeVisible();
      expect(await told(request)).toEqual([["第一句", "第二句动手前先问"]]);
      expect(bodies.map((b) => b.permission_mode)).toEqual([undefined, "default"]);
      expect(bodies[1]).toMatchObject({ thread_id: page.url().split("/").pop(), harness: "fake" });
    });

    test("选了询问的一句没送到，别的发完再点再发一次，还是询问", async ({ page, request }) => {
      await page.goto("/");
      const modes = [];
      page.on("request", (r) => SEND.test(r.url()) && modes.push([r.postDataJSON().prompt, r.postDataJSON().permission_mode]));
      const release = await hold(page, refuse);
      await permission(page, "default");
      await box(page).fill("动手前先问的一句");
      await press(page);
      await box(page).fill("普通的一句");
      release();
      await expect(unsent(page)).toContainText("动手前先问的一句");
      await permission(page, "auto");
      const back = await hold(page, pass);
      await press(page);
      await box(page).fill("先不走");
      back();
      await expect(going(page)).toHaveCount(0);
      await button(unsent(page), "再发一次").click();
      await expect.poll(async () => (await told(request)).flat()).toContain("动手前先问的一句");
      expect(modes).toEqual([["动手前先问的一句", "default"], ["普通的一句", "auto"], ["动手前先问的一句", "default"]]);
    });

    test("说完一件还没着落就新建对话：后一件另开一条，写着的不被带走，也不跳走；前一件补的那句还跟着它", async ({ page, request }) => {
      await page.goto("/c");
      let release = await hold(page, pass);
      await box(page).fill("甲事：整理值班手册");
      await press(page);
      await box(page).fill("顺便标上日期");
      await press(page);
      await startOver(page);
      await box(page).fill("乙事：订会议室");
      await expect(going(page)).toHaveCount(2);
      await capture(page, "two-matters");
      release();
      await expect(going(page)).toHaveCount(0);
      await expect(page).toHaveURL("/c");
      await expect(box(page)).toHaveValue("乙事：订会议室");
      await press(page);
      await expect(answer(page, "乙事：订会议室")).toBeVisible();
      await expect(said(page)).toHaveText(["乙事：订会议室"]);
      // 中途看了别的对话，再新建；后一件先到，前一件到了也不跳过去。
      await startOver(page);
      await expect(page).toHaveURL("/c");
      const away = page.url();
      release = await hold(page, pass);
      await box(page).fill("丙事：清点钥匙");
      await press(page);
      await go(page, "/c/" + (await read(request, "threads")).threads[0].ID);
      await startOver(page);
      await expect(page).toHaveURL(away);
      await box(page).fill("丁事：续签合同");
      await press(page);
      await expect(answer(page, "丁事：续签合同")).toBeVisible();
      const here = page.url();
      release();
      await expect.poll(async () => (await told(request)).map(String).sort()).toEqual(["丁事：续签合同", "丙事：清点钥匙", "乙事：订会议室", "甲事：整理值班手册,顺便标上日期"].sort());
      await expect(page).toHaveURL(here);
    });

    test("新建对话以后，前一件没送到：不回到框里，单独列着，再发是它自己的一条", async ({ page, request }) => {
      await page.goto("/c");
      const release = await hold(page, refuse);
      await box(page).fill("甲事：整理值班手册");
      await press(page);
      await startOver(page);
      release();
      await expect(unsent(page)).toContainText("甲事：整理值班手册");
      await expect(box(page)).toHaveValue("");
      await box(page).fill("乙事：订会议室");
      await button(unsent(page), "再发一次").click();
      await expect.poll(() => told(request)).toEqual([["甲事：整理值班手册"]]);
      await expect(unsent(page)).toHaveCount(0);
      await expect(page).toHaveURL("/c");
      await expect(box(page)).toHaveValue("乙事：订会议室");
      await press(page);
      await expect(answer(page, "乙事：订会议室")).toBeVisible();
      expect((await told(request)).map(String).sort()).toEqual(["乙事：订会议室", "甲事：整理值班手册"].sort());
    });

    test("连说两句都没送到，新建对话后只再发前一句：后一句还列着，再发进同一条", async ({ page, context, request }) => {
      await page.goto("/c");
      await context.setOffline(true);
      for (const words of ["甲事：整理值班手册", "顺便标上日期"]) {
        await box(page).fill(words);
        await press(page);
      }
      await expect(going(page)).toHaveText([/^甲事：整理值班手册\s*没等到回音，不知道送到没有/, /^顺便标上日期\s*等前一句有了着落就发/]);
      await startOver(page);
      await context.setOffline(false);
      await expect(unsent(page)).toHaveCount(2);
      await button(unsent(page).first(), "再发一次").click();
      await expect.poll(() => told(request)).toEqual([["甲事：整理值班手册"]]);
      await expect(unsent(page)).toHaveText(/^顺便标上日期\s*没送到：先停下了，还没发/);
      await expect(page).toHaveURL("/c");
      await capture(page, "one-left");
      await button(unsent(page), "再发一次").click();
      await expect.poll(() => told(request)).toEqual([["甲事：整理值班手册", "顺便标上日期"]]);
      await expect(unsent(page)).toHaveCount(0);
    });

    test("没送到的列着时换了权限，写明再发还照原来选的，放回输入框才按新选的发", async ({ page, request }) => {
      await page.goto("/");
      const modes = [];
      page.on("request", (r) => SEND.test(r.url()) && modes.push(r.postDataJSON().permission_mode));
      const release = await hold(page, refuse);
      await box(page).fill("看看值班表");
      await press(page);
      await box(page).fill("后一句");
      release();
      await expect(unsent(page)).toContainText("没送到：这台设备上没有装 Codex");
      const hint = unsent(page).getByText("再发还照原来选的；要换执行器或权限，先点「放回输入框」");
      await expect(hint).toHaveCount(0);
      await permission(page, "default");
      await expect(hint).toBeVisible();
      await capture(page, "picked-again");
      await button(unsent(page), "放回输入框").click();
      await press(page);
      await expect.poll(async () => (await told(request)).flat()).toEqual(["看看值班表\n后一句"]);
      expect(modes).toEqual([undefined, "default"]);
    });

    test("回音只收到一半就断了，不把浏览器的英文写给人看，自己问到送到了，只做一遍", async ({ page, request }) => {
      // 按下就刷新时，正在收的那一半会这样断掉。
      await page.addInitScript(() => {
        const real = window.fetch;
        let cut = false;
        window.fetch = async (...args) => {
          const res = await real(...args);
          if (cut || !String(args[0]).endsWith("/chat/send")) return res;
          cut = true;
          return new Response(new ReadableStream({ start: (c) => c.error(new TypeError("Failed to fetch")) }), { status: 200 });
        };
      });
      await open(page, request);
      let answered;
      const asked = new Promise((done) => (answered = done));
      // 对话里读得到那句，就已经算送到了；这里连对话也读不到。
      for (const path of ["**/api/v1/chat/said/**", /\/api\/v1\/threads\/thr_[^/]+$/])
        await page.route(path, async (r) => { await asked; await r.continue().catch(() => {}); });
      await box(page).fill("把发布说明发出去");
      await press(page);
      await expect(going(page)).toContainText(/把发布说明发出去\s*没等到回音，不知道送到没有/);
      await expect(page.getByText("Failed to fetch")).toHaveCount(0);
      answered();
      await expect(going(page)).toHaveCount(0);
      await expect(unsent(page)).toHaveCount(0);
      await expect(box(page)).toHaveValue("");
      expect(await told(request)).toEqual([["先开一条", "把发布说明发出去"]]);
    });

    test("前面没有话在等，不写等前一句；前一句后来发成了，排着停下的那句也不再说前一句没送到", async ({ page, request }) => {
      const path = await start(request, "先开一条");
      let detail;
      const read = new Promise((done) => (detail = done));
      await page.route(/\/api\/v1\/threads\/thr_[^/]+$/, async (r) => { await read; await r.continue().catch(() => {}); });
      await page.goto(path);
      await box(page).fill("马上发的");
      await press(page);
      await expect(going(page)).toContainText(/马上发的[^]*正在交出去/);
      detail();
      await expect(answer(page, "马上发的")).toBeVisible();
      const release = await hold(page, refuse);
      for (const words of ["核对发布清单", "只看第三节"]) {
        await box(page).fill(words);
        await press(page);
      }
      await box(page).fill("另外写着的");
      release();
      await expect(unsent(page).nth(1)).toContainText("没送到：前一句没送到，先停在这里");
      await button(unsent(page).first(), "再发一次").click();
      await expect(answer(page, "核对发布清单")).toBeVisible();
      await expect(unsent(page)).toHaveText(/^只看第三节\s*没送到：先停下了，还没发/);
    });

    test("前一句其实送到了、回音没回，马上发后一句、或者接着写了再刷新，前一句都只做一遍", async ({ page, request }) => {
      await open(page, request);
      await attach(page, "报价.txt");
      let release = await hold(page, unheard);
      await box(page).fill("把发布说明发出去");
      await press(page);
      await expect(box(page)).toHaveValue("");
      await box(page).fill("再整理手册");
      release();
      await press(page);
      await expect(said(page)).toHaveText(["先开一条", "把发布说明发出去", "再整理手册"]);
      await expect(box(page)).toHaveValue("");

      // 回音一直没来就刷新。
      let arrived;
      await page.route(SEND, async (r) => { await r.fetch(); arrived = true; }, { times: 1 });
      await box(page).fill("附件里的单价也看一下");
      await press(page);
      await expect.poll(() => arrived).toBe(true);
      await box(page).fill("后来写的");
      await attach(page, "后来的.txt");
      await page.reload();
      await expect(answer(page, "附件里的单价也看一下")).toBeVisible();
      await expect(going(page)).toHaveCount(0);
      await expect(unsent(page)).toHaveCount(0);
      await expect(box(page)).toHaveValue("后来写的");
      await expect(waiting(page).getByRole("button")).toHaveCount(1);
      await press(page);
      await expect(answer(page, "后来写的")).toBeVisible();
      await page.waitForTimeout(600); // 等久了才写出来的那一行
      await expect(going(page)).toHaveCount(0);
      expect(await told(request)).toEqual([["先开一条", "把发布说明发出去", "再整理手册", "附件里的单价也看一下", "后来写的"]]);
    });

    test("发到一半没网，其实送到了：没问清楚以前不放回框里，也不说没送到；断着时又发的一句排着，网回来自己发，都只做一遍", async ({ page, context, request }) => {
      const live = "**/api/v1/events";
      await Promise.all([page.waitForResponse(live), open(page, request)]);
      const sent = Promise.withResolvers();
      await page.route(SEND, sent.resolve, { times: 1 });
      await box(page).fill("把发布说明发出去");
      await press(page);
      await box(page).fill("再整理手册");
      const post = await sent.promise;
      // 先让浏览器断网，实时订阅和后台回读都看不到新消息。
      // 代理仍会把已发出的 POST 送到 Hub，回执在路上丢了。
      await context.setOffline(true);
      await page.waitForFunction(() => !navigator.onLine);
      const accepted = await post.fetch();
      expect(accepted.status()).toBe(200);
      await post.abort("internetdisconnected");
      await expect(going(page)).toContainText(/把发布说明发出去\s*没等到回音，不知道送到没有/);
      await expect(box(page)).toHaveValue("再整理手册");
      await press(page);
      await expect(going(page).nth(1)).toContainText(/再整理手册\s*等前一句有了着落就发/);
      await expect(unsent(page)).toHaveCount(0);
      await expect(said(page)).toHaveText(["先开一条"]);
      expect(await told(request)).toEqual([["先开一条", "把发布说明发出去"]]);
      await capture(page, "cut-off");
      await Promise.all([page.waitForResponse(live), context.setOffline(false)]);
      await expect(going(page)).toHaveCount(0);
      await expect(said(page)).toHaveText(["先开一条", "把发布说明发出去", "再整理手册"]);
      await expect(box(page)).toHaveValue("");
      expect(await told(request)).toEqual([["先开一条", "把发布说明发出去", "再整理手册"]]);
    });

    test("没网时说的，网回来才知道没送到，字和附件回到框里，再按一次只做一遍", async ({ page, context, request }) => {
      await open(page, request);
      await attach(page, "报价.txt");
      await context.setOffline(true);
      await box(page).fill("没网时说的");
      await press(page);
      await expect(going(page)).toContainText(/没网时说的\s*报价\.txt\s*没等到回音，不知道送到没有/);
      await context.setOffline(false);
      await expect(box(page)).toHaveValue("没网时说的");
      await expect(button(page, "移除 报价.txt")).toBeVisible();
      await expect(page.getByText("没送到：刚才断开了一会儿")).toBeVisible();
      await press(page);
      await expect(answer(page, "没网时说的")).toBeVisible();
      await expect(page.getByText("没送到：")).toHaveCount(0);
      await expect(waiting(page)).toHaveCount(0);
      expect(await told(request)).toEqual([["先开一条", "没网时说的"]]);
    });

    test("甲对话里的话没送到时人在乙：乙里什么都不动，回到甲有字、附件和原因，再发还是原来那句", async ({ page, request }) => {
      const other = await start(request, "乙对话");
      const here = await open(page, request, "甲对话");
      await attach(page, "报价.txt");
      const release = await hold(page, refuse);
      await box(page).fill("只说给甲");
      await press(page);
      await box(page).fill("甲的下一句");
      await go(page, other);
      await expect(answer(page, "乙对话")).toBeVisible();
      await box(page).fill("乙里写到一半");
      const back = page.waitForResponse(SEND);
      release();
      await (await back).finished();
      await expect(box(page)).toHaveValue("乙里写到一半");
      await expect(page.locator("main")).not.toContainText(/只说给甲|没送到|没有装 Codex/);
      await go(page, here);
      await expect(box(page)).toHaveValue("甲的下一句");
      await expect(waiting(page)).toHaveCount(0);
      await expect(unsent(page)).toContainText(/只说给甲\s*报价\.txt/);
      await expect(unsent(page)).toContainText("没送到：这台设备上没有装 Codex");
      await capture(page, "refused-elsewhere");
      await page.reload();
      await expect(unsent(page)).toContainText(/只说给甲\s*报价\.txt/);
      const again = page.waitForRequest(SEND);
      await button(unsent(page), "再发一次").click();
      expect((await again).postDataJSON().asset_ids).toHaveLength(1);
      await expect(answer(page, "只说给甲")).toBeVisible();
      await expect(unsent(page)).toHaveCount(0);
      await expect(box(page)).toHaveValue("甲的下一句");
    });

    test("前一句没送到，排着的那句就先停下，不会没头没尾地送过去；两句都在，能一句一句再发", async ({ page, request }) => {
      await open(page, request);
      const numbers = [];
      page.on("request", (r) => SEND.test(r.url()) && numbers.push([r.postDataJSON().prompt, r.postDataJSON().external_msg_id]));
      const release = await hold(page, refuse);
      await box(page).fill("核对发布清单");
      await press(page);
      await box(page).fill("只看第三节");
      await press(page);
      release();
      // 框空着，前一句就回到框里，接着改。
      await expect(box(page)).toHaveValue("核对发布清单");
      await expect(page.getByText("没送到：这台设备上没有装 Codex")).toBeVisible();
      await expect(unsent(page)).toContainText(/只看第三节\s*没送到：前一句没送到，先停在这里/);
      await capture(page, "stopped-in-line");
      await press(page);
      await expect(answer(page, "核对发布清单")).toBeVisible();
      await button(unsent(page), "放回输入框").click();
      await expect(box(page)).toHaveValue("只看第三节");
      (await hold(page, refuse))();
      await press(page);
      await expect(page.getByText("没送到：这台设备上没有装 Codex")).toBeVisible();
      await expect(box(page)).toHaveValue("只看第三节");
      await box(page).fill("只看第三节和附录");
      await press(page);
      await expect(answer(page, "只看第三节和附录")).toBeVisible();
      expect(await told(request)).toEqual([["先开一条", "核对发布清单", "只看第三节和附录"]]);
      // 没改过的还是同一个编号，改过的是另一句。
      expect(numbers.map(([words]) => words)).toEqual(["核对发布清单", "核对发布清单", "只看第三节", "只看第三节和附录"]);
      expect(numbers[1][1]).toBe(numbers[0][1]);
      expect(new Set(numbers.map(([, n]) => n)).size).toBe(3);
    });

    test.describe("设备断开了", () => {
      test.use({ here: false });
      test("等设备时又写了后一句再刷新，等着的那句还在；重新等，连上就发出去", async ({ page, request, site }) => {
        const token = await pair(request, "laptop");
        let laptop = await connect(site.hub, "laptop", token);
        // 页面开始听以前的变化，要等它自己下一次来问才看得到。
        await Promise.all([page.waitForResponse("**/api/v1/events"), page.goto("/c")]);
        laptop.leave();
        await expect(box(page)).toHaveAttribute("aria-placeholder", "设备没连上，话照样写，连上就发…");
        await box(page).fill("把发布说明发出去");
        await press(page);
        await expect(going(page)).toContainText(/把发布说明发出去\s*设备没连上，连上就发，这一页先别关/);
        await box(page).fill("再整理手册");
        await page.reload();
        await expect(box(page)).toHaveValue("再整理手册");
        await expect(unsent(page)).toContainText(/把发布说明发出去\s*没送到：刷新页面时还没发出去/);
        await capture(page, "held-then-reloaded");
        await button(unsent(page), "再发一次").click();
        await expect(going(page)).toContainText("设备没连上，连上就发，这一页先别关");
        laptop = await connect(site.hub, "laptop", token, { seq: laptop.seq() });
        await expect(page).toHaveURL("/c/" + (await laptop.turn()).thread_id);
        await expect(going(page)).toHaveCount(0);
        await expect(box(page)).toHaveValue("再整理手册");
        expect(await told(request)).toEqual([["把发布说明发出去"]]);
        laptop.leave();
      });

      test("等设备时新建对话再说一件，连上以后是两条对话", async ({ page, request, site }) => {
        const token = await pair(request, "laptop");
        let laptop = await connect(site.hub, "laptop", token);
        await Promise.all([page.waitForResponse("**/api/v1/events"), page.goto("/c")]);
        laptop.leave();
        await expect(box(page)).toHaveAttribute("aria-placeholder", "设备没连上，话照样写，连上就发…");
        for (const words of ["甲事：整理值班手册", "乙事：订会议室"]) {
          await startOver(page);
          await box(page).fill(words);
          await press(page);
        }
        await expect(going(page)).toHaveText([/甲事[^]*设备没连上，连上就发/, /乙事[^]*设备没连上，连上就发/]);
        laptop = await connect(site.hub, "laptop", token, { seq: laptop.seq() });
        await expect.poll(async () => (await told(request)).map(String).sort()).toEqual(["乙事：订会议室", "甲事：整理值班手册"].sort());
        laptop.leave();
      });
    });
  });
}
