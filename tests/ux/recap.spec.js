import { test, expect, settledPanel, capture } from "./fixture.js";
import { decider, useDecider } from "./decider.js";
import { anew, answers, enter } from "./home.js";

const button = (page, name) => page.getByRole("button", { name, exact: true });
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const reply = (page, text) => page.getByText("ack: " + text);
const uses = (tool, text, args = {}) => `${text} [FAKE:TOOL:${tool}:${JSON.stringify(args)}]`;
const threadOf = (page) => page.url().match(/\/c\/(thr_\w+)/)[1];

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
const tidy = (page) => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);

let service;
test.afterEach(() => { service?.close(); service = undefined; });

for (const [entry, width] of [["domain", 390], ["local", 1440]])
  test.describe(entry === "domain" ? "域名入口" : "本机入口", () => {
    test.use({ entry, viewport: { width, height: 860 } });

    test("问这两天做了哪些，按记录说出每件和怎么结束的，点得开，再问就接着上次", async ({ page, request }) => {
      const today = new Date(Date.now() - 12 * 3600_000).toLocaleDateString("sv");
      const back = uses("alex_thread_list", "从昨晚起都忙完了哪几样", { from: today });
      service = await decider({ [back]: ["recap"] });
      await hand(page, "给阳台的花排一张浇水表");
      await expect(reply(page, "给阳台的花排一张浇水表")).toBeVisible();
      const plants = threadOf(page);
      await hand(page, "整理值班手册 [FAKE:SLOW]", anew);
      await button(page, "停止执行").click();
      await expect(button(page, "停止执行")).toBeHidden();
      await useDecider(request, service);

      await hand(page, back);
      const main = page.locator("main");
      await expect(main).toContainText("他停掉的");
      await expect(main).toContainText("ack: 给阳台的花排一张浇水表");
      await expect(main).toContainText("回答完了");
      await expect(main.locator("[data-f=proc]").last()).toHaveAttribute("aria-expanded", "false");
      await main.locator("[data-f=proc]").last().click();
      await expect(main.getByText("查看对话列表").first()).toBeVisible();
      expect(await tidy(page), "横向溢出").toBeLessThanOrEqual(1);
      await capture(page, "looked-back-" + width);
      const asking = threadOf(page);
      await main.getByRole("link", { name: "给阳台的花排一张浇水表", exact: true }).click();
      await expect(page).toHaveURL(new RegExp("/c/" + plants));

      // 再问一次接在上一次后面，上一次的回顾不算一件做过的事。
      await hand(page, back);
      await expect(page).toHaveURL(new RegExp("/c/" + asking));
      await expect(main.getByText("他停掉的")).toHaveCount(2);
      await expect(main.getByText("回答完了")).toHaveCount(2);
    });

    test("反问里没有他说的那件，点「找找更早的」就按记录往前找", async ({ page, request }) => {
      const back = uses("alex_thread_list", "早些时候托你的那件怎么样了", { from: "2020-01-01" });
      service = await decider({ [back]: ["which"] });
      const { thread_id: old } = await (await request.post("/api/v1/chat/send", { data: { harness: "fake", prompt: "量一量窗帘要多长" } })).json();
      for (let i = 1; i <= 8; i++) await request.post("/api/v1/chat/send", { data: { harness: "fake", prompt: `抄第 ${i} 页菜单` } });
      await useDecider(request, service);
      await say(page, back);
      const asked = page.locator("[data-route-question]");
      await expect(asked).toContainText("你说的是哪件事？");
      await expect(asked).not.toContainText("量一量窗帘要多长");
      await capture(page, "look-further-" + width);
      await asked.getByRole("button", { name: "不在这里面，找找更早的" }).click();
      await enter(page, "早些时候托你的那件怎么样了");
      await expect(page).toHaveURL(/\/c\//);
      await expect(page.locator("main")).toContainText("ack: 量一量窗帘要多长");
      await page.locator("main").getByRole("link", { name: "量一量窗帘要多长", exact: true }).click();
      await expect(page).toHaveURL(new RegExp("/c/" + old));
    });

    test("问的是现在手上有哪些，照旧当场答，不另开对话", async ({ page, request }) => {
      service = await decider({ "眼下手上有哪几件": ["overall"] });
      await useDecider(request, service);
      await say(page, "眼下手上有哪几件");
      await expect(answers(page)).toContainText("没有在等你的");
      await expect(page).not.toHaveURL(/\/c\//);
    });

    test("没点的反问，接着说了别的就收成一行，还能打开来选", async ({ page, request }) => {
      service = await decider({ "弄好了吗那个": ["say_new", undefined, 0.3] });
      await useDecider(request, service);
      await say(page, "弄好了吗那个");
      const asked = page.locator("[data-route-question]");
      await expect(asked).toHaveCount(1);
      await page.reload();
      await expect(asked, "还没说别的，刷新后仍摊开").toHaveCount(1);
      await hand(page, "给阳台的花排一张浇水表");
      await expect(reply(page, "给阳台的花排一张浇水表")).toBeVisible();
      await page.goto("/");
      const line = button(page, "有一句没听准：「弄好了吗那个」");
      await expect(line).toBeVisible();
      await expect(asked).toHaveCount(0);
      expect((await line.boundingBox()).height).toBeLessThanOrEqual(48);
      await capture(page, "folded-" + width);
      await line.click();
      await expect(asked).toHaveCount(1);
      await capture(page, "unfolded-" + width);
      await asked.getByRole("button", { name: "当成一件新的事" }).click();
      await enter(page, "弄好了吗那个");
      await expect(reply(page, "弄好了吗那个")).toBeVisible();
      await page.goto("/");
      await expect(box(page)).toBeEnabled();
      await expect(asked).toHaveCount(0);
      await expect(page.getByText(/没听准/)).toHaveCount(0);
    });

    test("挪走一句时，后面跟着说的可以勾上一起走，原处写明挪走的是哪句", async ({ page, request }) => {
      service = await decider({ "把日期补全": ["say", "整理值班手册"] });
      await hand(page, "整理值班手册");
      await expect(reply(page, "整理值班手册")).toBeVisible();
      const wrong = page.url();
      await useDecider(request, service);
      await hand(page, "把日期补全");
      await expect(page).toHaveURL(wrong);
      await expect(reply(page, "把日期补全")).toBeVisible();
      for (const text of ["门牌号先空着", "顺便问下现在几点"]) {
        await box(page).fill(text);
        await box(page).press("Enter");
        await expect(reply(page, text)).toBeVisible();
      }
      await button(page, "改到别的对话").last().click();
      const menu = page.getByRole("dialog", { name: "这句话该去哪儿" });
      await expect(menu).toHaveCSS("opacity", "1");
      await expect(menu.getByRole("checkbox")).toHaveCount(2);
      await expect(menu.getByRole("checkbox", { checked: true }), "跟不跟着走由本人定").toHaveCount(0);
      await menu.getByRole("checkbox", { name: "门牌号先空着" }).check();
      await settledPanel(menu);
      await expect(menu.getByRole("checkbox", { checked: true })).toHaveCount(1);
      await expect(menu.getByRole("checkbox", { name: "门牌号先空着" })).toBeChecked();
      await capture(page, "along-" + width);
      await menu.getByRole("button", { name: "新开一条" }).click();
      await expect(page).not.toHaveURL(wrong);
      await expect(page.locator("main")).toContainText("把日期补全");
      await expect(page.locator("main")).toContainText("门牌号先空着");
      await expect(page.locator("main")).not.toContainText("现在几点");
      await page.goto(wrong);
      await expect(page.getByText(/「把日期补全」和后面 1 句改到了「/)).toBeVisible();
      await expect(page.getByRole("link", { name: "已改到另一条对话" })).toHaveCount(2);
      await expect(page.locator("main")).not.toContainText(/正在停止|仍在继续/);
      await capture(page, "left-" + width);
    });
  });

test.describe("有四台设备，一台不在", () => {
  test.use({ volume: true });
  for (const width of [390, 1440]) {
    test(width + "px 问各设备什么时候启动的，一次答全，不用批准", async ({ page }) => {
      await page.setViewportSize({ width, height: 860 });
      await hand(page, uses("alex_device_list", "几台机器都是啥时候开的"));
      const main = page.locator("main");
      const alex = (await (await page.request.get("/api/v1/status")).json()).version;
      await expect(main).toContainText(`Alex 自己是 ${alex.version}，提交 ${alex.commit === "dev" ? "没有提交号" : alex.commit}`);
      await expect(main).toContainText(/构建机，在线 true，Alex 程序 \d{4}-\d\d-\d\d \d\d:\d\d 周.（\d+ 分钟前）启动/);
      await expect(main).toContainText("旧笔记本，在线 false，Alex 程序 没有上报");
      // Other conversations can be waiting for approval in the sidebar.
      await expect(main.getByText(/等你批准|待批准/)).toHaveCount(0);
      await expect(main.locator("[data-approval-card]")).toHaveCount(0);
      await expect(main.locator("[data-f=proc]").last()).toHaveAttribute("aria-expanded", "false");
      await main.locator("[data-f=proc]").last().click();
      await expect(main.getByText("查看设备").first()).toBeVisible();
      await capture(page, "devices-" + width);
    });

    test(width + "px 接着说的那条对话的设备不在，换一台在线的做，并说明换到了哪台", async ({ page, request }) => {
      await page.setViewportSize({ width, height: 860 });
      const before = await (await request.get("/api/v1/threads/thr_volume_7")).json();
      expect(before.session.NodeID).toBe("nod_laptop");
      const title = before.thread.Title;
      service = await decider({ "再补一条说明": ["say", title.slice(0, 12)] });
      await useDecider(request, service);
      await hand(page, "再补一条说明");
      await expect(page).toHaveURL(/\/c\/thr_volume_7/);
      await expect(reply(page, "再补一条说明")).toBeVisible();
      const now = (await (await request.get("/api/v1/threads/thr_volume_7")).json()).session;
      expect(["nod_local", "nod_study", "nod_build"]).toContain(now.NodeID);
      await expect(page.getByText(/原来的设备 旧笔记本 不在线，改在 \S+ 上接着做/).first()).toBeVisible();
      await capture(page, "elsewhere-" + width);
    });
  }
});
