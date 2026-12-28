import { test, expect, capture, settledPanel } from "./fixture.js";
import { openTree, tree } from "./sidebar.js";
import { decider } from "./decider.js";

test.use({ entry: "domain" });

for (const width of [1440, 390]) {
  test(width + "px 从原话保存决定与前提，重启后可回查、停用和移除", async ({ page, request, site }) => {
    await page.setViewportSize({ width, height: 900 });
    const phrase = "先导出 PDF，表格下周再看";
    const sent = await request.post("/api/v1/chat/send", { data: { prompt: phrase, harness: "fake" } });
    expect(sent.ok()).toBeTruthy();
    const { thread_id: id } = await sent.json();
    await expect.poll(async () => (await (await request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe("completed");
    const note = page.getByRole("dialog", { name: "决定与经验" });
    const action = (name) => note.getByRole("button", { name, exact: true });
    const show = async () => {
      await page.goto("/");
      await openTree(page);
      const row = tree(page).locator('[data-thread="' + id + '"]');
      await expect(row).toBeVisible();
      await settledPanel(tree(page));
      if (width > 767) await row.hover();
      await row.locator("[data-ask]").click();
      const item = page.getByRole("menuitem", { name: "决定与经验", exact: true });
      await expect(item).toBeVisible({ timeout: 3000 });
      await item.click();
      await expect(note).toBeVisible();
    };
    const card = note.locator("[data-topic-note]");
    await show();
    await action("从原话添加").click();
    await note.getByRole("button", { name: phrase, exact: true }).click();
    await expect(note.getByLabel("原因（可选）")).toHaveValue("");
    await note.getByLabel("适用前提（可选）").fill("展厅暂时只有手机");
    await action("保存记录").click();
    await expect(card).toContainText(phrase);
    await expect(card).toContainText("展厅暂时只有手机");
    await expect(card).not.toContainText("原因");
    await expect(card.getByRole("link", { name: "查看原话" })).toHaveAttribute("href", new RegExp("/c/" + id + "\\?reply=msg_"));
    await settledPanel(note);
    await capture(page, "saved");
    await site.restart();
    await show();
    await expect(card).toHaveCount(1);
    await action("编辑").click();
    await note.getByLabel("原因（可选）").fill("阅览设备有限");
    await action("保存记录").click();
    await expect(card).toContainText("阅览设备有限");
    await action("不再沿用").click();
    await expect(card).toContainText("已停用");
    await action("恢复沿用").click();
    await expect(card).not.toContainText("已停用");
    await action("移除").click();
    await action("确认移除").click();
    await expect(card).toHaveCount(0);
    await expect(note).toContainText("还没有记录");
    expect(await note.evaluate(el => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    await capture(page, "empty");
    await page.reload();
    await expect(page.getByText(phrase, { exact: true }).first()).toBeVisible();
  });
}

test("新原话让旧前提存疑，保留两条决定，只向本人提示", async ({ page, request }) => {
  const first = "先开发桌面版", last = "手机访问量已达一半";
  const send = async (prompt, thread_id) => {
    const res = await request.post("/api/v1/chat/send", { data: { prompt, thread_id, harness: "fake" } });
    expect(res.ok()).toBeTruthy();
    const id = (await res.json()).thread_id;
    await expect.poll(async () => (await (await request.get("/api/v1/threads/" + id)).json()).thread.Status).toBe("completed");
    return id;
  };
  const id = await send(first);
  await send(last, id);
  const model = await decider();
  let called = 0;
  model.premise = () => { called++; return ["P1", 0.99]; };
  try {
    const set = await request.put("/api/v1/classifier", { data: { on: true, topic_mode: "suggest", candidates: [{ endpoint: model.url, model: "test-model" }] } });
    expect(set.ok()).toBeTruthy();
    await page.goto("/");
    const row = tree(page).locator('[data-thread="' + id + '"]');
    await expect(row).toBeVisible();
    await settledPanel(tree(page));
    await row.hover();
    await row.locator("[data-ask]").click();
    await page.getByRole("menuitem", { name: "决定与经验" }).click();
    const dlg = page.getByRole("dialog", { name: "决定与经验" });
    const button = name => dlg.getByRole("button", { name, exact: true });
    for (const text of [first,last]) {
      await button("从原话添加").click();
      await button(text).click();
      if (text === first) await dlg.getByLabel("适用前提（可选）").fill("没有手机用户");
      else await expect(dlg).toContainText("只提示，不自动修改");
      await button("保存记录").click();
      await expect(dlg.locator("[data-topic-note]")).toHaveCount(text === first ? 1 : 2);
    }
    const hint = dlg.locator("[data-premise-change]");
    await expect(hint).toContainText("前提可能变了");
    await expect(hint).toContainText(last);
    await expect(hint.getByRole("link")).toHaveAttribute("href", /reply=msg_/);
    await expect(dlg.getByText("已停用")).toHaveCount(0);
    await settledPanel(dlg);
    await capture(page, "changed");
    const enabled = await request.put("/api/v1/settings/daily", { data: { enabled: true } });
    expect(enabled.ok()).toBe(true);
    const daily = await page.context().newPage();
    await daily.goto("/telemetry?section=daily");
    const compare = daily.locator("[data-daily-premise]");
    await expect(compare).toContainText("前提可能变了");
    await expect(compare.getByRole("link")).toHaveCount(2);
    const links = await compare.getByRole("link").evaluateAll(all => all.map(a => a.getAttribute("href")));
    expect(new Set(links).size).toBe(2);
    expect(links.every(href => href.startsWith("/c/" + id + "?reply=msg_"))).toBe(true);
    await capture(daily, "daily-premise");
    await button("知道了").click();
    await expect(hint).toHaveCount(0);
    await expect(dlg.locator("[data-topic-note]")).toHaveCount(2);
    expect(called).toBe(1);
    await daily.reload();
    await expect(daily.locator("[data-daily-report]")).toBeVisible();
    await expect(compare).toHaveCount(0);
    await daily.close();
  } finally {
    model.close();
  }
});
