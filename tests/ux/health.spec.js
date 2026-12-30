import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { test, expect, visit, capture, settledPanel } from "./fixture.js";

test.use({ entry: "domain", sealed: true });

async function snapshot(response, width, name) {
  expect(response.ok()).toBe(true);
  expect(new URL(response.url()).protocol).toBe("https:");
  const report = await response.json();
  await test.info().attach(name + "-" + width + ".json", { body: JSON.stringify(report, null, 2), contentType: "application/json" });
  return report;
}

for (const width of [390, 1440]) {
  test(width + "px 四条告警在卡片内完整显示", async ({ page }) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await page.route("**/api/v1/health", async route => {
      const response = await route.fetch();
      const json = await response.json();
      json.History.at(-1).Latency = [900, 900, 900, 900];
      await route.fulfill({ response, json });
    });
    await page.goto("/health");
    const card = page.locator(".hv-alarms");
    await expect(card.locator(".hv-alert").nth(3)).toBeVisible();
    await card.scrollIntoViewIfNeeded();
    await capture(page, "alarms");
    expect(await card.locator(".hv-alert").last().evaluate(el =>
      el.getBoundingClientRect().bottom - el.closest(".hv-alarms").getBoundingClientRect().bottom)).toBeLessThanOrEqual(0);
  });
}

for (const width of [1280, 390]) {
  test("从设置查看运行状况，缺数不补零 · " + width, async ({ page }) => {
    test.setTimeout(40000);
    await page.setViewportSize({ width, height: 844 });
    const timing = page.waitForResponse("**/api/v1/health/timing");
    await page.goto("/");
    expect((await timing).ok()).toBe(true);
    await visit(page, "设置");
    if (width < 768) await page.getByRole("combobox", { name: "设置分类" }).selectOption({ label: "运行状况" });
    else await page.getByRole("link", { name: "运行状况", exact: true }).click();
    await expect(page).toHaveURL("/health");
    const board = page.locator(".hv");
    await expect(board.locator(".hv-kpis button")).toHaveCount(4);
    await expect(board.locator(".hv-services button")).toHaveCount(6);
    await expect(board.locator(".hv-kpis button").nth(2).locator("strong")).toHaveText("—");
    // The first snapshot can precede registration. Wait for a real resource sample.
    const row = board.locator(".hv-row").first();
    await expect(row).toContainText("×", { timeout: 22000 });
    const next = page.waitForResponse("**/api/v1/health");
    await board.getByRole("button", { name: "刷新", exact: true }).click();
    const report = await snapshot(await next, width, "live");
    const point = report.History.at(-1), device = report.Devices[0];
    expect(device.Online).toBe(true);
    expect(point.Load[device.ID]).toBe(device.Resources.load);
    expect(report.Messages.Sent + report.Messages.Failed).toBe(0);
    expect(report.Backup).toBeNull();
    await expect(board.locator(".hv-services button").last()).toContainText("未采集");
    await expect(board.locator(".hv-kpis strong")).toHaveText([
      String(point.Online), String(point.Active), "—", point.Latency[0] == null ? "—" : String(+point.Latency[0].toFixed(1)),
    ]);
    await expect(row).toContainText(device.Name);
    await expect(row).toContainText(device.Resources.load.toFixed(2) + "×");
    await expect(row).toContainText(Math.round(device.Resources.memory) + "%");
    await expect(row).toContainText(Math.round(device.Resources.disk) + "%");
    await capture(page, "live-" + width);
    if (width < 768) {
      await row.scrollIntoViewIfNeeded();
      await capture(page, "resources-" + width);
    }
    const alarm = await board.locator(".hv-alarms").boundingBox();
    const load = await board.locator(".hv-load").boundingBox();
    const delay = await board.locator(".hv-delay").boundingBox();
    if (width < 768) expect(alarm.y + alarm.height).toBeLessThanOrEqual(load.y);
    else expect(delay.x + delay.width).toBeLessThanOrEqual(alarm.x);
    for (const [i, n] of [15, 60, 360, 1440].entries()) {
      await board.locator(".hv-range:visible button").nth(i).click();
      await expect(board.locator("footer")).toContainText("/ " + n + " ·");
    }
    await board.getByRole("combobox", { name: "延迟指标" }).selectOption("2");
    await expect(board.locator(".hv-delay")).toContainText("点按 p75");
    await board.locator(".hv-load .hv-plot").click();
    const times = board.locator(".hv-rule");
    await expect(times).toHaveCount(2);
    expect(await times.first().innerText()).toBe(await times.last().innerText());
    await board.getByRole("button", { name: /解除固定/ }).click();
    await expect(times).toHaveCount(0);
    await board.locator(".hv-delay header button").click();
    await expect(page.getByRole("dialog")).toContainText("预警线");
    await page.keyboard.press("Escape");
    await board.locator(".hv-row").first().click();
    await expect(page.getByRole("dialog")).toContainText("工作盘剩余");
    await settledPanel(page.getByRole("dialog"));
    await capture(page, "device-" + width);
    await page.keyboard.press("Escape");
    if (width < 768) await board.getByRole("combobox", { name: "排序" }).selectOption("2");
    else {
      const sort = board.locator(".hv-columns button").nth(2);
      await sort.click();
      await expect(sort).toHaveAttribute("aria-pressed", "true");
    }
    const filter = board.getByRole("button", { name: "仅异常" });
    await filter.click();
    await expect(filter).toHaveAttribute("aria-pressed", "true");
    expect(await board.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBeTruthy();
    await visit(page, "可观测");
    await expect(page).toHaveURL("/telemetry");
    await expect(page.locator("main h1")).toHaveText("可观测与用量");
    await expect(board).toHaveCount(0);
    await expect(page.getByText("输入缓存命中率", { exact: true })).toBeVisible();
    await capture(page, "telemetry-" + width);
  });
}

// Only seed the disposable Hub's minute history. The page still reads the
// authenticated API after a real restart, including the gap in push samples.
for (const width of [1280, 390]) {
  test("域名入口从告警定位双图，缺测不推断越线 · " + width, async ({ page, request, site, hubHome }) => {
    await page.setViewportSize({ width, height: 844 });
    let minute;
    do {
      minute = Math.floor(Date.now() / 60000);
      const db = new DatabaseSync(join(hubHome, "alex.db"));
      try {
        const put = db.prepare("INSERT OR REPLACE INTO system_state(key, value) VALUES (?, ?)");
        for (const [ago, push, click] of [[2, 65, 90], [1, null, 420], [0, 740, 350]]) {
          const Minute = minute - ago;
          put.run("health-minute:" + String(Minute % 1440).padStart(4, "0"),
            JSON.stringify({ Minute, Latency: [null, push, null, click] }));
        }
      } finally { db.close(); }
      await site.restart();
      // The snapshot taken before registration must not last until the next 10s tick.
      await expect.poll(async () => {
        const response = await request.get("/api/v1/health");
        return response.ok() && (await response.json()).Devices?.[0]?.Resources?.load != null;
      }, { timeout: 5000 }).toBe(true);
    } while (Math.floor(Date.now() / 60000) !== minute);
    const next = page.waitForResponse("**/api/v1/health");
    await page.goto("/health");
    const report = await snapshot(await next, width, "history");
    expect(report.History.slice(-3).map(p => p.Latency[3])).toEqual([90, 420, 350]);
    const board = page.locator(".hv"), dialog = page.getByRole("dialog");
    await board.locator(".hv-alert").filter({ hasText: "推送 p95" }).click();
    await expect(dialog).toContainText("没有可确认的越线时刻");
    await expect(dialog.locator(".hv-trace")).toHaveCount(0);
    await settledPanel(dialog);
    await capture(page, "missing-" + width);
    await page.keyboard.press("Escape");
    await board.locator(".hv-alert").filter({ hasText: "点按 p75" }).click();
    await expect(dialog).toContainText("越线时刻");
    await settledPanel(dialog);
    await capture(page, "alert-" + width);
    await dialog.locator(".hv-trace").click();
    await expect(dialog).toHaveCount(0);
    await expect(board.getByRole("combobox", { name: "延迟指标" })).toHaveValue("2");
    for (const chart of [".hv-load", ".hv-delay"]) {
      await expect(board.locator(chart + " .hv-plot")).toHaveAttribute("aria-valuenow", String(minute - 1));
    }
    await expect(board.locator(".hv-delay .hv-legend")).toContainText("420 ms");
    await expect(board.locator(".hv-rule")).toHaveCount(2);
    await capture(page, "trace-" + width);
    if (width < 768) {
      await board.locator(".hv-delay").scrollIntoViewIfNeeded();
      await capture(page, "trace-delay-" + width);
    }
  });
}
