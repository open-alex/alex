import { connect, pair } from "./device.js";
import { test, expect, capture } from "./fixture.js";
import { mine, settled } from "./home.js";
import { publish } from "./publishing.js";

// 总台首页：他和总台说的话是正文，别处的动静收在「事项动态」里，一件事一格。要他定的单独放着，没做完的不点开也看得到。
const commit = "abc1234567".repeat(4);
const button = (root, name) => root.getByRole("button", { name, exact: true });
const fits = async (page) => expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);

async function desk(page, request, site) {
  expect((await request.put("/api/v1/classifier", { data: { on: false, candidates: [] } })).ok()).toBeTruthy();
  expect((await request.put("/api/v1/desk", { data: { on: true } })).ok()).toBeTruthy();
  const active = [];
  const device = await connect(site.hub, "laptop", await pair(request, "laptop"), { desk: true, active_session_ids: active });
  const uses = async (cmd, tool_name, args) => {
    const got = await device.call("node.mcp_proxy", { session_id: cmd.session_id, tool_name, arguments: args });
    expect(got, tool_name).toMatchObject({ allowed: true });
  };
  return {
    device,
    turn: async () => {
      const cmd = await device.turn();
      active.push(cmd.session_id);
      device.report(cmd, "session.started", { cli_session_ref: "native-" + cmd.session_id });
      return {
        asks: (args) => uses(cmd, "alex_owner_request", args),
        edits: () => device.report(cmd, "tool.completed", { id: "edit", kind: "file", tool: "file_change", target: "label.css", status: "ok" }),
        /** last 以前是等后台时说的话。 */
        ends: async (last, before = "") => {
          const events = [...new Set(cmd.ledger_block?.match(/evt_\w+/g))];
          if (cmd.desk && events.length) await uses(cmd, "alex_desk_settle", { items: events.map((event_id) => ({ event_id, as: "done" })) });
          active.splice(active.indexOf(cmd.session_id), 1);
          device.report(cmd, "assistant.message", { text: before + last, last_answer: before ? new TextEncoder().encode(last).length : 0 });
          device.report(cmd, "session.completed", {});
        },
        breaks: (message) => {
          active.splice(active.indexOf(cmd.session_id), 1);
          device.report(cmd, "session.error", { error_class: "protocol_error", message });
        },
      };
    },
    /** 在首页上说。 */
    says: async (text) => {
      const box = page.locator("main .composer-editor [role=textbox]:visible");
      await box.fill(text);
      await button(page, "发送").click();
      await expect(mine(page, text)).toBeVisible();
      await settled(page);
    },
    /** 直接说给另一条对话。 */
    sends: async (prompt) => expect((await request.post("/api/v1/chat/send", { data: { prompt, harness: "fake" } })).ok()).toBeTruthy(),
  };
}

for (const [width, colorScheme] of [[1440, "dark"], [390, "light"]]) test.describe(String(width), () => {
  test.use({ entry: "domain", here: false, colorScheme, viewport: { width, height: 900 }, hasTouch: width < 768, isMobile: width < 768 });

  test("一件事一格，要他定的和没做完的不点开也看得到，过程话不进正文 " + width, async ({ page, request, site, hubHome }) => {
    test.setTimeout(60_000);
    const d = await desk(page, request, site);
    try {
      await publish(hubHome, [{ commit, title: "设备标签", state: "queued" }]);
      await page.goto("/");
      await d.sends("核对仓库扫描");
      const scan = await d.turn();
      await d.sends("导出报价单");
      const quote = await d.turn();
      await d.says("把设备标签改好看些");
      const label = await d.turn();
      await label.asks({ action: "wait", until: "release", commit, then: "核对线上的标签" });
      label.edits(); // 动手做了，这条就不再是总台
      await d.says("现在都到哪了");
      await (await d.turn()).ends("三件都在做。");
      await label.ends("标签改好了，正在排队上线。");
      const group = page.locator("[data-matters]").last(), cell = group.locator("[data-matter]").filter({ hasText: "把设备标签改好看些" });
      await expect(cell).toHaveAttribute("data-stands", "shipping");
      await expect(cell).toContainText("等上线");
      await scan.asks({ action: "wrap", need_owner: ["选一台先放行"] });
      await scan.ends("核对没有通过，有两台还读不到。");
      quote.breaks("disk is gone");
      // 发布没过，Alex 自己叫醒那条对话接着看。
      await publish(hubHome, [{ commit, title: "设备标签", state: "failed", reason: "用例红了" }]);
      const again = await d.turn();
      await again.asks({ action: "wrap" });
      await again.ends("这次没能上线，不是标签改坏的。\n\n挡住它的是一处手机版式。", "刚好那边也重新排上了。\n\n");

      await expect(group.locator("[data-matter]")).toHaveCount(2);
      await expect(cell).toHaveAttribute("data-stands", "failed");
      await expect(cell.locator("[data-f=cell]")).toContainText(/没通过.*这次没能上线，不是标签改坏的。/s);
      await expect(cell).not.toContainText("排队上线");
      const broke = group.locator("[data-stands=broke]");
      await expect(broke).toContainText("没做完");
      await expect(broke.locator("[data-stopped]")).toBeVisible();
      await expect(button(broke, "先放着")).toBeVisible();
      const alone = page.locator("[data-alone]");
      await expect(alone).toHaveCount(1);
      await expect(alone).toContainText(/等你.*核对仓库扫描.*核对没有通过，有两台还读不到。.*选一台先放行/s);
      await expect(button(alone, "完成")).toBeInViewport();
      await expect(page.locator("[data-timeline]")).not.toContainText("做完了");
      // 他说的话和总台的回答还是正文，不在组里。
      await expect(page.locator("[data-line]:not([data-matter])").filter({ hasText: "三件都在做。" })).toBeVisible();
      await expect(group).not.toContainText("三件都在做。");
      await fits(page);
      await capture(page, "matters");

      await cell.locator("[data-f=cell]").click();
      await expect(cell).toContainText("挡住它的是一处手机版式。");
      await expect(page.locator("[data-timeline]")).not.toContainText("刚好那边也重新排上了");
      await expect(cell.getByRole("link", { name: "打开对话" })).toHaveAttribute("href", /^\/c\/thr_/);
      await button(cell, "之前 1 次进展").click();
      const earlier = cell.locator("[data-earlier]");
      await expect(earlier).toHaveCount(1);
      await expect(earlier, "那时候在排队，就还写那时候的").toContainText(/等上线.*标签改好了/s);
      await fits(page);
      await capture(page, "matters-open");
      await cell.locator("[data-answers]").click();
      await expect(page.locator("[data-line].is-highlighted")).toContainText("把设备标签改好看些");

      // 他又说了一句，就从下面另起，上面的不动。
      const before = await group.innerText();
      await d.says("那就先放着");
      await (await d.turn()).ends("好的。");
      await expect(page.locator("[data-line]").last()).toContainText("好的。");
      await expect(page.locator("[data-matters]")).toHaveCount(1);
      expect(await page.locator("[data-matters]").innerText()).toBe(before);

      // 办完了留在原处，按钮收走。
      await button(alone, "完成").click();
      await expect(alone.locator("[data-need]")).toHaveCount(0);
      await expect(alone).not.toContainText("等你");
      await expect(alone).toContainText("核对仓库扫描");
    } finally { d.device.leave(); }
  });
});
