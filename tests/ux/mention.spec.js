import { connect, pair } from "./device.js";
import { test, expect, capture } from "./fixture.js";

// 输入框里打 @ 找会话、项目和设备，打 # 只找会话。选中的是哪个，设备收到的话里写着准确的编号。
const headers = { "X-Alex-Web": "1" };
const box = (page) => page.locator("main .composer-editor [role=textbox]:visible");
const list = (page) => page.getByRole("listbox");
const option = (page, name) => list(page).getByRole("option").filter({ hasText: name });
const chips = (page) => page.locator("[data-mentioned]");
const post = async (request, path, data) => {
  const res = await request.post("/api/v1/" + path, { headers, data });
  expect(res.ok(), await res.text()).toBeTruthy();
  return res.json();
};

for (const [entry, width] of [["domain", 1440], ["local", 390]])
  test.describe(entry + " " + width, () => {
    test.use({ entry, here: false, viewport: { width, height: 844 }, hasTouch: width === 390, isMobile: width === 390 });

    /** 一台设备，两条说过话的会话，一个项目。 */
    async function desk(request, site) {
      const device = await connect(site.hub, "laptop", await pair(request, "laptop"));
      const says = async (prompt, title) => {
        const { thread_id } = await post(request, "chat/send", { prompt, harness: "fake", tier: "workhorse" });
        const turn = await device.turn();
        device.report(turn, "session.started", {});
        device.report(turn, "assistant.message", { text: "好了。" });
        device.report(turn, "session.completed", {});
        await expect.poll(async () => (await (await request.get("/api/v1/threads/" + thread_id, { headers })).json()).thread.Status).toBe("completed");
        expect((await request.patch("/api/v1/threads/" + thread_id, { headers, data: { title } })).ok()).toBeTruthy();
        return thread_id;
      };
      const manual = await says("整理值班手册", "整理值班手册"), bill = await says("核对账单", "核对九月账单");
      const project = await post(request, "projects", { name: "值班台", description: "", folders: [], mission_ids: [] });
      const nodes = (await (await request.get("/api/v1/nodes", { headers })).json()).nodes;
      return { device, manual, bill, project: project.id, node: nodes.find((n) => n.Name === "laptop").ID };
    }
    const press = (page, name) => (width === 390 ? option(page, name).tap() : option(page, name).click());

    test("打 @ 分组列出会话、项目和设备，选中的变成标签，发出去带着编号", async ({ page, request, site }) => {
      const { device, manual, bill, project, node } = await desk(request, site);
      await page.goto("/c/" + bill);
      await box(page).focus();
      await page.keyboard.type("对比@");
      await expect(list(page).getByRole("group")).toHaveCount(3);
      await expect(option(page, "核对九月账单"), "不用点正开着的这条").toHaveCount(0);
      await expect(list(page)).toBeInViewport({ ratio: 1 });
      await capture(page, "at-all");
      await page.keyboard.type("手册");
      await expect(list(page).getByRole("option")).toHaveCount(1);
      await press(page, "整理值班手册");
      await expect(box(page)).toHaveValue("对比@整理值班手册 ");
      await expect(box(page)).toBeFocused();
      await page.keyboard.type("和 @值班台");
      await page.keyboard.press("Enter");
      await expect(chips(page)).toHaveCount(2);
      await page.keyboard.type("在 @lap");
      await expect(option(page, "laptop")).toContainText("在线");
      await page.keyboard.press("Tab");
      await expect(box(page)).toHaveValue("对比@整理值班手册 和 @值班台 在 @laptop ");
      await expect(chips(page)).toHaveText(["整理值班手册", "值班台", "laptop"]);
      await expect(list(page)).toHaveCount(0);
      await capture(page, "picked");
      await page.keyboard.type("上的差别");
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      const turn = await device.turn();
      expect(turn.thread_id).toBe(bill);
      expect(turn.user_prompt).toContain("对比@整理值班手册 和 @值班台 在 @laptop 上的差别");
      for (const id of ["thread_id=" + manual, "project_id=" + project, "node_id=" + node]) expect(turn.user_prompt).toContain(id);
      await expect(chips(page)).toHaveCount(0);
      const mine = page.locator("[data-user-message]").last();
      await expect(mine).toContainText("上的差别");
      await expect(mine, "编号只给执行器看").not.toContainText("thread_id=");
      device.leave();
    });

    test("首页打 # 只找会话，全角的也认，标题、编号、邮箱和贴进来的都不弹", async ({ page, request, site }) => {
      const { device, manual } = await desk(request, site);
      await page.goto("/");
      await box(page).focus();
      for (const words of ["# 标题", "#123", "a@laptop", "C#", "https://x.cn/#a"]) {
        await page.keyboard.type(words);
        await expect(list(page), words).toHaveCount(0);
        await box(page).fill("");
      }
      await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
      await page.evaluate(() => navigator.clipboard.writeText("看 @lap"));
      await page.keyboard.press("ControlOrMeta+V");
      await expect(box(page)).toHaveValue("看 @lap");
      await expect(list(page)).toHaveCount(0);
      await box(page).fill("");
      await page.keyboard.insertText("＃");
      await expect(list(page).getByRole("group")).toHaveCount(1);
      await expect(list(page).getByRole("option")).toHaveCount(2);
      await capture(page, "hash");
      await page.keyboard.type("值班");
      await expect(list(page).getByRole("option")).toHaveCount(1);
      await page.keyboard.press("Enter");
      await expect(box(page)).toHaveValue("#整理值班手册 ");
      await page.keyboard.type("说到哪了");
      const sent = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/intake/send"));
      await page.getByRole("button", { name: "发送", exact: true }).click();
      expect((await sent).postDataJSON().mentions).toEqual([{ kind: "thread", id: manual, name: "#整理值班手册" }]);
      expect((await device.turn()).user_prompt).toContain("thread_id=" + manual);
      device.leave();
    });

    test("上下键选，Esc 关掉不再弹；退格、点叉整个去掉，去掉的不会发出去", async ({ page, request, site }) => {
      const { device, bill } = await desk(request, site);
      await page.goto("/c/" + bill);
      await box(page).focus();
      await page.keyboard.type("@");
      const on = list(page).locator("[aria-selected=true]");
      await expect(on).toContainText("整理值班手册");
      await page.keyboard.press("ArrowUp");
      await expect(on).toHaveAttribute("data-mention", "device");
      await page.keyboard.press("ArrowDown");
      await expect(on).toContainText("整理值班手册");
      await expect(box(page)).toHaveAttribute("aria-activedescendant", await on.getAttribute("id"));
      await page.keyboard.press("Escape");
      await expect(list(page)).toHaveCount(0);
      await page.keyboard.type("lap");
      await expect(list(page)).toHaveCount(0);
      await box(page).fill("");

      await page.keyboard.type("@lap");
      await expect(option(page, "laptop")).toHaveCount(1);
      await page.keyboard.press("Enter");
      await page.keyboard.press("Backspace");
      await expect(list(page), "只是去掉空格").toHaveCount(0);
      await page.keyboard.press("Backspace");
      await expect(box(page)).toHaveValue("");
      await expect(chips(page)).toHaveCount(0);

      await page.keyboard.type("看看 @lap");
      await page.keyboard.press("Enter");
      await page.keyboard.type("和 @值班台");
      await page.keyboard.press("Enter");
      await expect(chips(page)).toHaveCount(2);
      await page.getByRole("button", { name: "去掉 @laptop", exact: true }).click();
      await expect(box(page)).toHaveValue("看看 和 @值班台 ");
      const sent = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/chat/send"));
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      expect((await sent).postDataJSON().mentions.map((m) => m.name)).toEqual(["@值班台"]);
      expect((await device.turn()).user_prompt).not.toContain("node_id=");
      device.leave();
    });

    test("输入法选字的回车不误选；从按钮点进来也能点名；刷新后标签还在", async ({ page, request, site }) => {
      const { device, bill } = await desk(request, site);
      await page.goto("/c/" + bill);
      await box(page).focus();
      await page.keyboard.type("@");
      const ime = await page.context().newCDPSession(page);
      await ime.send("Input.imeSetComposition", { text: "zhi ban", selectionStart: 7, selectionEnd: 7 });
      await ime.send("Input.dispatchKeyEvent", { type: "rawKeyDown", key: "Enter", code: "Enter", windowsVirtualKeyCode: 229 });
      await expect(chips(page)).toHaveCount(0);
      await ime.send("Input.insertText", { text: "值班台" });
      await expect(box(page)).toHaveValue("@值班台");
      await expect(list(page).getByRole("option")).toHaveCount(1);
      await page.keyboard.press("Enter");
      await expect(chips(page)).toHaveText(["值班台"]);
      await page.reload();
      await expect(chips(page)).toHaveText(["值班台"]);
      await expect(box(page)).toHaveValue("@值班台 ");

      await page.getByRole("button", { name: width === 390 ? "附件、引用和其他选项" : "引用", exact: true }).click();
      await page.getByRole("menuitem", { name: /点名会话、项目或设备/ }).click();
      await expect(list(page).getByRole("group")).toHaveCount(3);
      await expect(box(page)).toBeFocused();
      await capture(page, "from-button");
      await press(page, "laptop");
      await expect(chips(page)).toHaveText(["值班台", "laptop"]);
      await expect(box(page)).toHaveValue("@值班台 @laptop ");
      device.leave();
    });

    test("不在最近那一批里的会话，打字也搜得到；没有的就写没有，回车照常发", async ({ page, request, site }) => {
      const { device, bill } = await desk(request, site);
      await page.route((url) => url.pathname === "/api/v1/threads" && !url.search, (route) => route.fulfill({ json: { threads: [] } }));
      await page.goto("/c/" + bill);
      await box(page).focus();
      await page.keyboard.type("#");
      await expect(list(page)).toContainText("没有找到");
      await page.keyboard.type("手册");
      await expect(option(page, "整理值班手册")).toHaveCount(1);
      await page.keyboard.type("没这条");
      await expect(list(page)).toContainText("没有找到");
      const sent = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/chat/send"));
      await page.keyboard.press("ControlOrMeta+Enter");
      expect((await sent).postDataJSON()).not.toHaveProperty("mentions");
      await device.turn();
      device.leave();
    });
  });
