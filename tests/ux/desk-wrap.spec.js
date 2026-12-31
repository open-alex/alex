import { test, expect, capture, settledPanel } from "./fixture.js";
import { openBar } from "./home.js";
import { asks } from "./tools.js";

test.use({ entry: "domain", sealed: true });

const button = (root, name) => root.getByRole("button", { name, exact: true });
const wrap = (text, reply, items) => asks(text, "wrap", items) + " [FAKE:SAY:" + reply + "]";

async function replay(request) {
  expect((await request.put("/api/v1/classifier", { data: { on: false, candidates: [] } })).ok()).toBeTruthy();
  return async (prompt, thread_id) => {
    const sent = await request.post("/api/v1/chat/send", { data: { harness: "fake", prompt, thread_id } });
    expect(sent.ok(), await sent.text()).toBeTruthy();
    const id = (await sent.json()).thread_id;
    await expect.poll(async () => (await (await request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe("completed");
    return id;
  };
}

for (const width of [1440, 390]) {
  test("首页逐条处理承诺、剩余范围、旧话题和本人动作 " + width, async ({ page, request, site }) => {
    await page.setViewportSize({ width, height: 900 });
    const send = await replay(request);
    const first = await send(wrap("检查报价单", "我会核对。", { pending: ["核对报价单的税率"] }));
    await send(wrap("复查附件", "日期已对过。最后还剩运费和币种。", { pending: ["复核运费", "核对币种", "复核运费"] }), first);
    await send("换个话题，今天星期几？ [FAKE:SAY:周四。]", first);
    await send(wrap("准备寄件", "请补一下地址。", { need_owner: ["补充收货地址"] }));
    await send("整理清单 [FAKE:PUSH] [FAKE:SAY:我会核对。]");
    await send("纯问答 [FAKE:SAY:我会核对。]");
    await send(asks("两小时后核对回执", "wait", { until: "time", seconds: 7200, then: "核对回执" }));
    await site.restart();
    const open = async () => {
      await page.goto("/");
      if (width === 390) await button(page.locator(".hm-mtop"), "任务清单").click();
      else await openBar(page);
    };
    await open();
    const panel = page.locator("[data-work-panel]");
    const failed = panel.locator("[data-task-group=failed]");
    const row = title => failed.locator("[data-remainder]").filter({ hasText: title });
    const owner = panel.locator("[data-owner-card] [data-remainder]");
    await expect(owner).toHaveText(/补充收货地址/);
    await expect(failed.locator("[data-remainder=pending]")).toHaveCount(3);
    await expect(row("核对报价单的税率")).toBeVisible();
    await expect(row("复核运费")).toHaveCount(1);
    await expect(row("核对币种")).toBeVisible();
    await expect(failed.locator("[data-remainder=missing]")).toHaveCount(1);
    await expect(row("没交代")).toContainText("整理清单");
    const wait = panel.locator("[data-task-group=waiting]");
    await expect(wait).toContainText("有叫醒");
    const state = await (await request.get("/api/v1/progress")).json();
    expect(state.conditions.filter(w => w.state === "waiting" && w.id)).toHaveLength(1);
    await settledPanel(panel, { parentDialog: width === 390 });
    expect(await panel.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    await capture(page, "wrap-" + width);
    const sent = page.waitForRequest(r => r.url().endsWith("/chat/send") && r.method() === "POST");
    await button(row("核对报价单的税率"), "继续").click();
    expect((await sent).postDataJSON()).toMatchObject({ thread_id: first, prompt: "继续处理「核对报价单的税率」" });
    for (const [item, action] of [[row("复核运费"), "完成"], [row("核对币种"), "放下"], [owner, "完成"], [row("没交代"), "放下"], [row("核对报价单的税率"), "完成"], [wait, "放下"]]) {
      await button(item, action).click();
      await expect(item).toHaveCount(0);
    }
    await open();
    await expect(panel.locator("[data-task-view=list]")).toBeVisible();
    await expect(panel.locator("[data-remainder], [data-task-group=waiting]")).toHaveCount(0);
  });
}
