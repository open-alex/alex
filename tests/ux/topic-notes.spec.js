import { test, captureTopicPage as capture } from "./topic-device.js";
import { expect, settledPanel } from "./fixture.js";
import { showAll, openTree, tree } from "./sidebar.js";
import { decider } from "./decider.js";

test.use({ entry: "domain", here: false });

for (const width of [1440, 390]) {
  test(width + "px 从原话保存决定与前提，重启后可回查、停用和移除", async ({ page, request, desk }) => {
    await page.setViewportSize({ width, height: 900 });
    const phrase = "先导出 PDF，表格下周再看";
    const id = await desk.send(phrase, "本周先准备适合手机阅读的 PDF，表格下周再核对。");
    const note = page.getByRole("dialog", { name: "决定与经验" });
    const action = (name) => note.getByRole("button", { name, exact: true });
    const show = async () => {
      await page.goto("/");
      await openTree(page);
      await showAll(page);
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
    await desk.restart();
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

test("新原话让旧前提存疑，保留两条决定，只向本人提示", async ({ page, request, desk }) => {
  const first = "先开发桌面版", last = "手机访问量已达一半";
  const id = await desk.send(first, "先安排桌面版的开发和验收，移动端暂时保留在需求清单里。");
  await desk.send(last, "手机访问已占一半，建议重新评估移动端的优先级。此前的排期先保留，等你确认后再调整。", id);
  const model = await decider();
  let called = 0;
  model.premise = () => { called++; return ["P1", 0.99]; };
  try {
    const set = await request.put("/api/v1/classifier", { data: { on: true, topic_mode: "suggest", candidates: [{ endpoint: model.url, model: "local-topics" }] } });
    expect(set.ok()).toBeTruthy();
    await page.goto("/");
    await showAll(page);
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
