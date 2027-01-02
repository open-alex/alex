import { attach, closeDeviceSheet, deviceMenu, inspectDevice } from "./node-list.js";
import { capture, expect, settledPanel, test, visit } from "./fixture.js";

// 设备手上在做什么要看得见，升级和重启按它来：会重做的不挡，停不得的等它收尾，在跑的由本人选。
test.use({ entry: "domain", trace: "off" }); // 配对凭据只属于这个临时 Hub
const platform = (process.platform === "darwin" ? "darwin" : "linux") + "/" + (process.arch === "arm64" ? "arm64" : "amd64");
const old = { version: "3.0.3", commit: "a".repeat(40), update_platform: platform, update_interrupts: true, restarts: true, tells_activity: true, started_at: "2027-01-01T00:00:00Z" };
const since = "2027-01-01T01:00:00Z";
const turn = { kind: "turn", class: "goes_on", for: "ses_working", since };
const writes = { kind: "hub.ask_once", class: "again", for: "knowledge-learning", since };
const commits = { kind: "hub.project_job", class: "finishes", since };

for (const width of [390, 1440]) {
  test(width + "px 后台在做的看得见，升级前列出来，选了等做完就等着，刷新还在，能取消，空下来自己升", async ({ page, request, site }) => {
    test.setTimeout(75_000);
    await page.setViewportSize({ width, height: 860 });
    const alex = (await (await request.get("/api/v1/status")).json()).version;
    const box = await (await request.post("/api/v1/nodes/pair", { data: { name: "studio" } })).json();
    const parts = [], close = [], fits = async () => expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    const onPart = (part) => { parts.push(part); };
    const listed = page.locator('[data-node-row="studio"]'), row = page.locator('[data-node-upgrade="studio"]:visible');
    const work = (kind) => page.locator(`[data-node-work^="${kind}"]:visible`);
    const upgrade = page.getByRole("button", { name: "升级 studio 上的 Alex" }), dialog = page.getByRole("dialog", { name: "升级设备上的 Alex" });
    try {
      const studio = await attach(site, box, { ...old, activities: [writes] }, onPart);
      close.push(studio);
      await page.goto("/");
      await visit(page, "设备");
      await expect(listed).toContainText("后台在忙");
      await inspectDevice(page, "studio");
      await expect(work("knowledge-learning")).toContainText("整理知识");
      await expect(work("knowledge-learning")).toContainText(/今天 \d+ \/ \d+ 次 · 还有 \d+ 条/);
      await expect(work("knowledge-learning")).toContainText("升级或重启时停下，之后重做");
      await capture(page, "background-" + width);

      // 开关默认关着，打开后刷新还在。
      const follow = page.getByRole("switch", { name: "自动跟上新版" });
      await expect(follow).not.toBeChecked();
      await follow.click();
      await expect(follow).toBeChecked();
      await page.reload();
      await inspectDevice(page, "studio");
      await expect(follow).toBeChecked();
      await follow.click();
      await expect(follow).not.toBeChecked();
      if (!/^[0-9a-f]{40}$/.test(alex.commit)) return; // 有未提交改动的构建不用于升级

      // 整理知识不挡升级，只列出来。
      await upgrade.click();
      await expect(dialog.getByRole("button", { name: "确认升级并重启" })).toBeEnabled();
      await expect(dialog.locator("[data-ongoing]")).toContainText("整理知识");
      await settledPanel(dialog);
      await capture(page, "ready-" + width);
      await dialog.getByRole("button", { name: "关闭", exact: true }).last().click();

      // 有任务在跑，又在提交：三个选择都在，选等做完。
      studio.tell([turn, commits, writes]);
      await expect(work("hub.project_job")).toContainText("做完才会升级或重启");
      await upgrade.click();
      await expect(dialog.getByRole("button", { name: "现在升级（打断后自动接着做）" })).toBeEnabled();
      await expect(dialog.locator("[data-ongoing]")).toContainText("提交或发布改动");
      await settledPanel(dialog);
      expect(await dialog.evaluate((d) => d.scrollWidth - d.clientWidth)).toBeLessThanOrEqual(1);
      await capture(page, "choose-" + width);
      await dialog.getByRole("button", { name: "等做完再升级" }).click();
      await expect(dialog).toHaveCount(0);
      await expect(row).toContainText("件做完后升级");
      await expect(upgrade, "在等的时候，操作在那一行里").toHaveCount(0);
      await fits();
      await capture(page, "waiting-" + width);
      await page.reload();
      await inspectDevice(page, "studio");
      await expect(row, "刷新后还在").toContainText("件做完后升级");
      await closeDeviceSheet(page);
      await expect(listed).toContainText("等做完升级");

      // 取消就当没发生过，再选一次。
      await inspectDevice(page, "studio");
      await page.getByRole("button", { name: "取消 studio 的升级" }).click();
      await expect(row).toHaveCount(0);
      await upgrade.click();
      await dialog.getByRole("button", { name: "等做完再升级" }).click();
      await expect(row).toContainText("件做完后升级");

      // 任务做完了，提交还没完，仍然等着。
      studio.tell([commits, writes]);
      await expect(row).toContainText("等 1 件做完后升级", { timeout: 10_000 });
      await page.waitForTimeout(6000); // 总台每 5 秒看一次
      expect(parts, "提交没完，什么都没传").toEqual([]);
      studio.tell([writes]);
      await expect(row).toContainText("正在等设备重启后重新连上", { timeout: 30_000 });
      expect(parts.at(-1).interrupt ?? false, "没有替本人同意打断").toBe(false);
      close.push(await attach(site, box, { ...old, version: alex.version, commit: alex.commit, activities: [] }, onPart));
      await expect(row).toContainText("已升级到 " + alex.version);
      await fits();
      await capture(page, "upgraded-" + width);
    } finally {
      for (const end of close) end();
    }
  });
}

test("现在升级遇到提交，先传程序，等提交收尾再换，等的时候能取消；重启也能等做完", async ({ page, request, site }) => {
  test.setTimeout(60_000);
  const alex = (await (await request.get("/api/v1/status")).json()).version;
  const box = await (await request.post("/api/v1/nodes/pair", { data: { name: "studio" } })).json();
  const parts = [], close = [], row = page.locator('[data-node-upgrade="studio"]:visible');
  try {
    const studio = await attach(site, box, { ...old, activities: [commits] }, (part) => { parts.push(part); });
    close.push(studio);
    await page.goto("/");
    await visit(page, "设备");
    await inspectDevice(page, "studio");

    await deviceMenu(page, "studio", "重启服务");
    const again = page.getByRole("dialog", { name: "重启服务" });
    await expect(again.locator("[data-ongoing]")).toContainText("提交或发布改动");
    await again.getByRole("button", { name: "等做完再重启" }).click();
    await expect(row).toContainText("等 1 件做完后重启");
    await page.getByRole("button", { name: "取消 studio 的重启" }).click();
    await expect(row).toHaveCount(0);
    if (!/^[0-9a-f]{40}$/.test(alex.commit)) return; // 有未提交改动的构建不用于升级

    const dialog = page.getByRole("dialog", { name: "升级设备上的 Alex" });
    const now = async () => {
      await page.getByRole("button", { name: "升级 studio 上的 Alex" }).click();
      await dialog.getByRole("button", { name: "现在升级", exact: true }).click();
      await expect(dialog).toHaveCount(0);
      await expect(row).toContainText("正在等手上的事收尾", { timeout: 30_000 });
    };
    await now();
    expect(parts.filter((part) => !part.cancel && !part.block), "没有换程序的那一帧").toEqual([]);
    await capture(page, "settle");
    await page.getByRole("button", { name: "取消 studio 的升级" }).click();
    await expect(row).toContainText("已取消升级，设备仍是原来的版本");
    await now();
    studio.tell([]);
    await expect(row).toContainText("正在等设备重启后重新连上", { timeout: 15_000 });
  } finally {
    for (const end of close) end();
  }
});
