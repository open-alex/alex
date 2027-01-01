import { mkdir, readFile } from "node:fs/promises";
import { join } from "node:path";
import { test, expect, capture, signOut } from "./fixture.js";
import { enter } from "./home.js";
import { showAll } from "./sidebar.js";

// 本人平时就是从域名进来的。
test.use({ entry: "domain" });

const button = (p, name) => p.getByRole("button", { name, exact: true });
const draft = (p) => p.locator("main .composer-editor [role=textbox]:visible");
const waiting = (p) => p.locator("[data-pending-attachments]");
const sheet = { name: "报价.xlsx", mimeType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", buffer: Buffer.from("PK 单价 42") };
const picture = {
  name: "photo.png",
  mimeType: "image/png",
  buffer: Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aXXsAAAAASUVORK5CYII=", "base64"),
};
const LEDGER = Array.from({ length: 4000 }, (_, i) => `第 ${i} 笔 超市买菜 ${i % 90} 元，微信支付`).join("\n");

async function pasteText(page, text) {
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  await draft(page).click();
  await page.evaluate((text) => navigator.clipboard.writeText(text), text);
  await page.keyboard.press("ControlOrMeta+V");
}

// 从访达复制一个文件再粘贴，浏览器给页面的就是这样一次事件，字是文件名。
const pasteFile = (page, { name, mimeType, buffer }) =>
  draft(page).evaluate((box, { name, mimeType, body }) => {
    const clipboardData = new DataTransfer();
    clipboardData.setData("text/plain", name);
    clipboardData.items.add(new File([body], name, { type: mimeType }));
    box.dispatchEvent(new ClipboardEvent("paste", { clipboardData, bubbles: true, cancelable: true }));
  }, { name, mimeType, body: buffer.toString() });

async function downloaded(page, name) {
  const file = page.waitForEvent("download");
  await page.getByLabel("下载 " + name).click();
  return readFile(await (await file).path(), "utf8");
}

test("什么文件都能选，也能直接粘贴，发出去后下载回来还是原样", async ({ page, site }) => {
  await page.goto("/c");
  // 选文件的窗口里，accept 之外的文件是灰的。
  await expect(page.locator("main input[type=file]")).not.toHaveAttribute("accept", /./);
  await pasteFile(page, sheet);
  await expect(button(page, "移除 报价.xlsx")).toBeVisible();
  await draft(page).fill("看看单价");
  await button(page, "发送消息").click();
  await expect(page.locator("[data-message-attachments]")).toContainText("报价.xlsx");
  await expect(page.getByText("ack: 看看单价")).toBeVisible();
  site.rest(); // 他多半过一会儿才点，那时连接已经断开，下载要自己新开一条
  expect(await downloaded(page, "报价.xlsx")).toBe("PK 单价 42");
});

test("太大的文件不用传就说清楚，按不动发送时写明在等什么", async ({ page }) => {
  const uploads = [];
  page.on("request", (r) => r.url().endsWith("/api/v1/assets") && uploads.push(r.url()));
  await page.goto("/c");
  await draft(page).fill("看下这段录像");
  await page.locator("main input[type=file]").setInputFiles({ name: "录像.mov", mimeType: "video/quicktime", buffer: Buffer.alloc((32 << 20) + 1) });
  await expect(waiting(page)).toContainText("超过 32 MB，传不了");
  await expect(button(page, "发送消息")).toBeDisabled();
  await expect(waiting(page).getByRole("status")).toHaveText("没传上的附件不会悄悄丢掉，移除它才能发送。");
  expect(uploads).toEqual([]);
  await page.setViewportSize({ width: 390, height: 844 });
  await capture(page, "too-big-phone");
  await button(page, "移除 录像.mov").click();
  await button(page, "发送消息").click();
  await expect(page.getByText("ack: 看下这段录像")).toBeVisible();
});

test("没发出去的附件和文字一样，刷新、离开再回来都在，发完就没了", async ({ page }) => {
  await page.goto("/c");
  await draft(page).fill("对一下报价");
  await page.locator("main input[type=file]").setInputFiles([sheet, picture]);
  await expect(waiting(page).getByRole("status")).toHaveCount(0);
  await page.reload();
  await expect(draft(page)).toHaveValue("对一下报价");
  await expect(button(page, "移除 报价.xlsx")).toBeVisible();
  await expect(waiting(page).getByAltText("photo.png")).toHaveJSProperty("naturalWidth", 1);
  await page.goto("/nodes");
  await page.goto("/c");
  await expect(button(page, "移除 photo.png")).toBeVisible();
  await button(page, "发送消息").click();
  await expect(page.getByText("ack: 对一下报价")).toBeVisible();
  // 图片在原处看，别的文件是一小片。
  await expect(page.locator("[data-message-attachments]")).toHaveCount(2);
  await expect(page.locator("[data-message-attachments]").getByAltText("photo.png")).toBeVisible();
  await expect(page.locator("[data-message-attachments]").filter({ hasText: "报价.xlsx" })).toBeVisible();
  await expect(waiting(page)).toHaveCount(0);
  await page.goto("/c");
  await expect(draft(page)).toHaveValue("");
  await expect(waiting(page)).toHaveCount(0);
});

for (const [from, send] of [["/", "发送"], ["/c", "发送消息"]]) {
  test(from + " 粘贴很长的文字会收成一个附件，全文照样送到", async ({ page }) => {
    await page.goto(from);
    await pasteText(page, "先看短的");
    await expect(draft(page)).toHaveValue("先看短的");
    await pasteText(page, LEDGER);
    await expect(button(page, "移除 粘贴的长文字.txt")).toBeVisible();
    await expect(draft(page)).toHaveValue("先看短的");
    await capture(page, "long-paste");
    await button(page, send).click();
    if (from === "/") await enter(page, "先看短的");
    await expect(page.locator("[data-message-attachments]")).toContainText("粘贴的长文字.txt");
    expect(await downloaded(page, "粘贴的长文字.txt")).toBe(LEDGER);
    await page.goto(from);
    await expect(draft(page)).toHaveValue("");
    await expect(waiting(page)).toHaveCount(0);
  });
}

for (const from of ["/", "/c"]) {
  test(from + " 从表格里复制一片，粘进来的是字，不是它的截图；复制图片文件还是附件", async ({ page }) => {
    await page.goto(from);
    await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
    await draft(page).click();
    await page.evaluate(async () => {
      const as = (type, body) => new Blob([body], { type });
      await navigator.clipboard.write([new ClipboardItem({
        "text/plain": as("text/plain", "品名\t单价\n键盘\t42"),
        "text/html": as("text/html", "<table><tr><td>品名<td>单价<tr><td>键盘<td>42</table>"),
        "image/png": new Promise((drawn) => document.createElement("canvas").toBlob(drawn)),
      })]);
    });
    await page.keyboard.press("ControlOrMeta+V");
    await expect(draft(page)).toHaveValue("品名\t单价\n键盘\t42");
    await expect(waiting(page)).toHaveCount(0);
    await pasteFile(page, picture);
    await expect(button(page, "移除 photo.png")).toBeVisible();
  });
}

test("一次贴两段很长的文字，两个附件名字不同，各是各的", async ({ page }) => {
  await page.goto("/c");
  await pasteText(page, LEDGER);
  await pasteText(page, LEDGER.replaceAll("超市", "菜场"));
  await expect(button(page, "移除 粘贴的长文字.txt")).toBeVisible();
  await expect(button(page, "移除 粘贴的长文字 2.txt")).toBeVisible();
  await button(page, "发送消息").click();
  expect(await downloaded(page, "粘贴的长文字.txt")).toContain("超市");
  expect(await downloaded(page, "粘贴的长文字 2.txt")).toContain("菜场");
});

test("读不到内容的当场说清，刷新时没传完的说要重新添加，都不会悄悄发出去", async ({ page, hubHome }) => {
  await page.goto("/c");
  const folder = join(hubHome, "合同");
  await mkdir(folder);
  const cdp = await page.context().newCDPSession(page);
  const { x, y } = await draft(page).boundingBox();
  for (const type of ["dragEnter", "dragOver", "drop"])
    await cdp.send("Input.dispatchDragEvent", { type, x: x + 9, y: y + 9, data: { items: [], files: [folder], dragOperationsMask: 1 } });
  await expect(waiting(page)).toContainText("读不到内容。文件夹请先压缩成一个文件");
  await expect(button(page, "发送消息")).toBeDisabled();
  await button(page, "移除 合同").click();
  await page.route("**/api/v1/assets", () => {}); // 一直传不完
  await page.locator("main input[type=file]").setInputFiles(sheet);
  await expect(waiting(page)).toContainText("上传中…");
  await page.reload();
  await expect(waiting(page)).toContainText("页面刷新时还没传完，请重新添加");
  await draft(page).fill("看看单价");
  await expect(button(page, "发送消息")).toBeDisabled();
  await capture(page, "not-uploaded");
});

test("附件只留在自己那段对话；还没等到结果就刷新，没送到的带回来，送到了的不带；退出登录也不带", async ({ page, request, site }) => {
  const talk = async (prompt) => "/c/" + (await (await request.post("/api/v1/chat/send", { data: { prompt } })).json()).thread_id;
  const [one, other] = [await talk("对一下报价"), await talk("订会议室")];
  const link = (path) => page.locator(`a[href="${path}"]`).first();
  await page.goto(one);
  await showAll(page);
  await page.locator("main input[type=file]").setInputFiles(sheet);
  await expect(button(page, "移除 报价.xlsx")).toBeVisible();
  await expect(waiting(page).getByRole("status")).toHaveCount(0);
  await link(other).click();
  await expect(page.locator('[id^="reply-"]').getByText("订会议室", { exact: true })).toBeVisible();
  await expect(waiting(page)).toHaveCount(0);
  await link(one).click();
  await expect(button(page, "移除 报价.xlsx")).toBeVisible();
  // 头一次没有到总台，第二次到了，页面都没等到回音。
  for (const arrives of [false, true]) {
    let gone;
    await page.route("**/api/v1/chat/send", async (r) => { if (arrives) await r.fetch(); gone = true; }, { times: 1 });
    await button(page, "发送消息").click();
    await expect.poll(() => gone).toBe(true);
    await expect(waiting(page)).toHaveCount(0);
    await page.reload();
    if (!arrives) await expect(button(page, "移除 报价.xlsx")).toBeVisible();
  }
  await expect(page.locator("[data-message-attachments]")).toContainText("报价.xlsx");
  await expect(page.locator("[data-sending]")).toHaveCount(0);
  await expect(waiting(page)).toHaveCount(0);

  await page.goto("/");
  await pasteFile(page, sheet);
  await expect(button(page, "移除 报价.xlsx")).toBeVisible();
  await expect(waiting(page).getByRole("status")).toHaveCount(0);
  await signOut(page);
  await page.getByLabel("访问令牌").fill(site.token);
  await button(page, "登录").click();
  await expect(draft(page)).toBeVisible();
  await expect(waiting(page)).toHaveCount(0);
});

test("对话里发出去还没着落，字和附件就不在输入框里了；没发成又写了后一句，就单独列着，能一起放回来；发成了只留后来写的", async ({ page, request }) => {
  const { thread_id } = await (await request.post("/api/v1/chat/send", { data: { prompt: "对一下报价" } })).json();
  await page.goto("/c/" + thread_id);
  await page.locator("main input[type=file]").setInputFiles(sheet);
  await expect(button(page, "移除 报价.xlsx")).toBeVisible();
  await expect(waiting(page).getByRole("status")).toHaveCount(0);
  const sendAndHold = async (then) => {
    let go;
    const held = new Promise((r) => (go = r));
    await page.route("**/api/v1/chat/send", async (r) => { await held; await then(r); }, { times: 1 });
    await button(page, "发送消息").click();
    await expect(draft(page)).toHaveValue("");
    await expect(waiting(page)).toHaveCount(0);
    await expect(page.locator("[data-sending]")).toContainText("单价对吗");
    await draft(page).fill("再加上税");
    return go;
  };
  await draft(page).fill("单价对吗");
  const lose = await sendAndHold((r) => r.abort());
  await capture(page, "on-its-way");
  lose();
  await expect(page.locator("[data-unheard]")).toContainText(/单价对吗\s*报价\.xlsx/);
  await expect(draft(page)).toHaveValue("再加上税");
  await expect(waiting(page)).toHaveCount(0);
  await button(page, "放回输入框").click();
  await expect(draft(page)).toHaveValue("单价对吗\n再加上税");
  await expect(button(page, "移除 报价.xlsx")).toBeVisible();
  await expect(page.locator("[data-sending]")).toHaveCount(0);
  await draft(page).fill("单价对吗");
  const pass = await sendAndHold((r) => r.continue());
  pass();
  await expect(page.getByText("ack: 单价对吗")).toBeVisible();
  await expect(draft(page)).toHaveValue("再加上税");
  await expect(waiting(page)).toHaveCount(0);
});

test("以前直接发出去的很长原话，折着时只画开头，展开才是全文", async ({ page, request }) => {
  const long = LEDGER.repeat(3);
  const res = await request.post("/api/v1/chat/send", { data: { prompt: long } });
  expect(res.ok()).toBeTruthy();
  await page.goto("/c/" + (await res.json()).thread_id);
  const said = page.locator('[id^="reply-"]').filter({ hasText: "第 0 笔" }).first();
  const open = said.getByRole("button", { name: /^展开全文，共 .+ 字$/ });
  await expect(open).toBeVisible();
  expect((await said.locator("[data-folded]").innerText()).length).toBeLessThan(5_000);
  await open.click();
  await expect(said).toContainText("第 3999 笔");
});
