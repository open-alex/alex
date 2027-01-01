import { test, expect, capture } from "./fixture.js";
import { showAll, sample, still, talk } from "./sidebar.js";

// 对话页分屏：拖标签、拖左栏的一行、右键，都能把另一条放到旁边。地址是有焦点的那一格。
const strip = (page) => page.getByRole("tablist", { name: "打开着的" });
const tab = (page, name) => strip(page).getByRole("tab", { name, exact: true });
const panes = (page) => page.locator("[data-pane-id]");
const pane = (page, id) => page.locator(`[data-pane-key="thr_${id}"]`);
const box = (page) => page.locator("[data-panes]");
const on = (page) => page.locator("[data-pane-id][data-on]");
const open = (page, name) => talk(page, new RegExp("^" + name)).dblclick();

/** 每条对话各有一句，看得出是谁。 */
async function begin(page) {
  await sample(page);
  await page.route(/\/api\/v1\/threads\/thr_(\w+)(\?|$)/, (r) => {
    if (r.request().method() !== "GET") return r.fulfill({ json: {} });
    const id = /thr_(\w+)/.exec(r.request().url())[1], at = new Date().toISOString(), name = { move: "搬家清单", water: "阳台浇水提醒", photo: "照片备份", cook: "菜谱整理" }[id] ?? id;
    return r.fulfill({ json: { thread: { ID: "thr_" + id, Title: name, Status: "completed", ChatID: "cht_1", CreatedAt: at, UpdatedAt: at }, session: null, tool_runs: [], approvals: [], permission_mode: "auto",
      messages: [{ ID: "msg_q" + id, ThreadID: "thr_" + id, SenderType: "user", SenderID: "web", Direction: "inbound", Content: `问${name}`, CreatedAt: at },
        { ID: "msg_a" + id, ThreadID: "thr_" + id, SessionID: "ses_" + id, SenderType: "assistant", SenderID: "codex", Direction: "outbound", Content: `答${name}`, CreatedAt: at }] } });
  });
  await page.goto("/");
  await showAll(page);
  await open(page, "搬家清单");
  await expect(pane(page, "move")).toContainText("答搬家清单");
}
async function drag(page, from, x, y, drop = true) {
  // 刚打开的标签还在长宽、并组；量早了，按下去的是挪过来的组名。
  await still(page);
  await from.hover();
  const at = await from.boundingBox();
  await page.mouse.move(at.x + at.width / 2, at.y + at.height / 2);
  await page.mouse.down();
  await page.mouse.move(at.x + at.width / 2 + 8, at.y + at.height / 2 + 40, { steps: 3 });
  await page.mouse.move(x, y, { steps: 6 });
  if (drop) await page.mouse.up();
}
const middle = async (page, fx, fy) => {
  const at = await box(page).boundingBox();
  return [at.x + at.width * fx, at.y + at.height * fy];
};
const writing = (page, id) => pane(page, id).locator(".composer-editor [role=textbox]");

test.describe("域名入口", () => {
  test.use({ entry: "domain" });
  test("右键标签分到右边：两条同时在，各写各的，点哪格地址就是哪条，刷新后还在", async ({ page }) => {
    await begin(page);
    await writing(page, "move").fill("搬家写到一半");
    await open(page, "阳台浇水提醒");
    await expect(panes(page)).toHaveCount(1);
    await tab(page, "搬家清单").click({ button: "right" });
    await page.getByRole("menuitem", { name: "分到右边" }).click();
    await expect(panes(page)).toHaveCount(2);
    await expect(page).toHaveURL(/thr_move$/);
    await expect(pane(page, "water")).toContainText("答阳台浇水提醒");
    await expect(pane(page, "move")).toContainText("答搬家清单");
    await expect(writing(page, "move")).toHaveValue("搬家写到一半");
    const [a, b] = [await pane(page, "water").boundingBox(), await pane(page, "move").boundingBox()];
    expect(b.x, "新的在右边").toBeGreaterThan(a.x + a.width - 2);
    expect(Math.abs(a.width - b.width)).toBeLessThan(2);
    await writing(page, "water").click();
    await expect(page).toHaveURL(/thr_water$/);
    await page.keyboard.type("浇水写的");
    await expect(writing(page, "water")).toHaveValue("浇水写的");
    await expect(writing(page, "move")).toHaveValue("搬家写到一半");
    await expect(on(page)).toHaveAttribute("data-pane-key", "thr_water");
    await still(page);
    await capture(page, "two");
    await page.reload();
    await showAll(page);
    await expect(panes(page)).toHaveCount(2);
    await expect(on(page)).toHaveAttribute("data-pane-key", "thr_water");
    // 去看别的一条是单独看，点回来分屏还在。
    await open(page, "照片备份");
    await expect(panes(page)).toHaveCount(1);
    await tab(page, "搬家清单").click();
    await expect(panes(page)).toHaveCount(2);
    await pane(page, "water").getByRole("button", { name: "关掉这一格" }).click();
    await expect(panes(page)).toHaveCount(1);
    await expect(page).toHaveURL(/thr_move$/);
    await expect(tab(page, "阳台浇水提醒"), "标签还在").toBeVisible();
  });
});

test("标签拖到正文的下边，左栏的一行拖到右边，Esc 反悔；缝能拖、能双击对半分", async ({ page }) => {
  await begin(page);
  await open(page, "阳台浇水提醒");
  await drag(page, tab(page, "搬家清单"), ...(await middle(page, 0.5, 0.9)), false);
  await expect(page.locator(".sh-aim")).toHaveAttribute("data-edge", "bottom");
  await capture(page, "aim");
  await page.keyboard.press("Escape");
  await page.mouse.up();
  await expect(page.locator(".sh-aim")).toHaveCount(0);
  await expect(panes(page)).toHaveCount(1);
  await drag(page, tab(page, "搬家清单"), ...(await middle(page, 0.5, 0.9)));
  await expect(panes(page)).toHaveCount(2);
  const [up, down] = [await pane(page, "water").boundingBox(), await pane(page, "move").boundingBox()];
  expect(down.y).toBeGreaterThan(up.y + up.height - 2);
  await drag(page, talk(page, /^照片备份/), ...(await middle(page, 0.95, 0.75)));
  await expect(panes(page)).toHaveCount(3);
  await expect(page).toHaveURL(/thr_photo$/);
  await still(page);
  await capture(page, "three");
  const seam = page.getByRole("separator", { name: "拖动调整大小" }).last(), at = await seam.boundingBox(), was = (await pane(page, "photo").boundingBox()).width;
  await page.mouse.move(at.x + at.width / 2, at.y + at.height / 2);
  await page.mouse.down();
  await page.mouse.move(at.x - 90, at.y + at.height / 2, { steps: 5 });
  await page.mouse.up();
  expect((await pane(page, "photo").boundingBox()).width).toBeGreaterThan(was + 60);
  await seam.dblclick();
  expect(Math.abs((await pane(page, "photo").boundingBox()).width - was)).toBeLessThan(3);
  // 关掉标签，它那一格一起收，落到旁边那格。
  await tab(page, "照片备份").getByRole("button", { name: "关闭 照片备份" }).click();
  await expect(panes(page)).toHaveCount(2);
  await expect(page).toHaveURL(/thr_(move|water)$/);
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
});

test("左栏右键、对话顶上右键都能分；没焦点的那格里说完第一句，那一格换成新对话", async ({ page }) => {
  await begin(page);
  await talk(page, /^菜谱整理/).click({ button: "right" });
  await page.getByRole("menuitem", { name: "分到下边" }).click();
  await expect(panes(page)).toHaveCount(2);
  await pane(page, "cook").getByRole("button", { name: "关掉这一格" }).click();
  await expect(panes(page)).toHaveCount(1);
  await pane(page, "move").locator(".hm-name").click({ button: "right" });
  await page.getByRole("menuitem", { name: "右边开一条新对话" }).click();
  await expect(panes(page)).toHaveCount(2);
  const blank = page.locator('[data-pane-key="new"]');
  let answer;
  await page.route(/\/api\/v1\/chat\/send|\/api\/v1\/send/, async (r) => {
    await new Promise((done) => (answer = done));
    await r.fulfill({ json: { thread_id: "thr_photo", session_id: "ses_photo" } });
  });
  await blank.locator(".composer-editor [role=textbox]").fill("看看备份");
  await blank.getByRole("button", { name: "发送消息" }).click();
  await expect.poll(() => !!answer).toBe(true);
  await writing(page, "move").click();
  await expect(page).toHaveURL(/thr_move$/);
  answer();
  await expect(pane(page, "photo")).toContainText("答照片备份");
  await expect(page, "不抢焦点").toHaveURL(/thr_move$/);
  await expect(tab(page, "照片备份")).toBeVisible();
  await expect(tab(page, "新对话")).toHaveCount(0);
});

test("手机上只有一格", async ({ page }) => {
  await begin(page);
  await open(page, "阳台浇水提醒");
  await tab(page, "搬家清单").click({ button: "right" });
  await page.getByRole("menuitem", { name: "分到右边" }).click();
  await expect(panes(page)).toHaveCount(2);
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(panes(page)).toHaveCount(1);
  await expect(page).toHaveURL(/thr_move$/);
  await page.setViewportSize({ width: 1440, height: 900 });
  await expect(panes(page)).toHaveCount(2);
});
