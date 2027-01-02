import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { test, expect, visit, capture, settledPanel } from "./fixture.js";

test.use({ entry: "domain", sealed: true });

const button = (where, name) => where.getByRole("button", { name, exact: true });
const choice = (page, label) => page.locator(".k-page").getByRole("combobox", { name: label, exact: true });
const ms = (n) => n == null ? "—" : (n < 1 ? n.toFixed(3) : +n.toFixed(1)) + " ms";
async function choose(page, label, option) {
  await choice(page, label).click();
  await page.getByRole("option", { name: option, exact: true }).click();
  await expect(choice(page, label)).toHaveText(option);
}

async function snapshot(response, width, name) {
  expect(response.ok()).toBe(true);
  expect(new URL(response.url()).protocol).toBe("https:");
  const report = await response.json();
  await test.info().attach(name + "-" + width + ".json", { body: JSON.stringify(report, null, 2), contentType: "application/json" });
  return report;
}

for (const width of [390, 1440]) {
  test(width + "px 四条告警都完整显示，多的在「全部告警」里", async ({ page }) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await page.route("**/api/v1/health", async route => {
      const response = await route.fetch();
      const json = await response.json();
      const now = json.History.at(-1);
      json.History = Array.from({ length: 5 }, (_, i) => ({ ...now, Minute: now.Minute - 4 + i, Latency: [900, 900, 900, 900] }));
      await route.fulfill({ response, json });
    });
    await page.goto("/health");
    const part = page.getByRole("region", { name: "当前告警" }), alerts = part.locator("[data-alert]");
    await expect(alerts.nth(3)).toBeVisible();
    await part.scrollIntoViewIfNeeded();
    await capture(page, "alarms");
    expect(await alerts.last().evaluate(el =>
      el.getBoundingClientRect().bottom - el.closest("section").getBoundingClientRect().bottom)).toBeLessThanOrEqual(0);
    for (const row of await alerts.all()) expect(await row.evaluate((el) => el.scrollWidth - el.clientWidth), "一行里的字不被切掉").toBeLessThanOrEqual(1);
    const all = part.getByRole("button", { name: /^全部告警 \d+$/ });
    if (await all.count()) {
      const n = Number((await all.innerText()).match(/\d+/)[0]);
      await all.click();
      await expect(page.getByRole("dialog").locator("[data-alert]")).toHaveCount(n);
      await settledPanel(page.getByRole("dialog"));
      await capture(page, "alarms-all");
    }
  });
}

for (const width of [1440, 390]) {
  test("一键分析优化：带着告警和断线时刻另开一条对话，没回音再按还是同一句 · " + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    let calm = true, device, minute;
    await page.route("**/api/v1/health", async (route) => {
      const response = await route.fetch(), json = await response.json(), last = json.History.at(-1);
      last.Latency = [null, null, null, null];
      json.Schedules = calm ? [] : [
        { Name: "每日清单", State: "interrupted", Failures: 0, Skipped: 0, Last: json.At },
        { Name: "卡住的那条", State: "silent", Failures: 0, Skipped: 0, Last: json.At },
        { Name: "做完的那条", State: "done", Failures: 0, Skipped: 0, Last: json.At },
      ];
      device = json.Devices[0];
      minute = last.Minute;
      Object.assign(device, { Drops: calm ? 0 : 5, Resources: null, Executors: [] });
      if (!calm) last.Drops = { [device.ID]: 5 };
      await route.fulfill({ response, json });
    });
    await page.goto("/health");
    const part = page.getByRole("region", { name: "当前告警" }), go = button(part, "分析并优化");
    await expect(part).toContainText(/未发现异常|部分检查缺少数据/);
    await expect(go, "没有告警就没有可分析的").toHaveCount(0);
    calm = false;
    await button(page.locator(".k-page"), "刷新").click();
    await expect(part.locator("[data-alert]")).toHaveCount(2);
    await expect(go).toBeVisible();
    await capture(page, "analyze-" + width);
    await page.route("**/api/v1/chat/send", (route) => route.abort(), { times: 1 });
    const unheard = page.waitForRequest("**/api/v1/chat/send");
    await go.click();
    const first = (await unheard).postDataJSON();
    await expect(page.getByText("没有开始分析")).toBeVisible();
    await expect(page).toHaveURL("/health");
    const sent = page.waitForRequest("**/api/v1/chat/send");
    await go.click();
    const body = (await sent).postDataJSON();
    expect(body, "同一个编号、同样的内容").toEqual(first);
    expect(body).toMatchObject({ auto_route: false, force_new_session: true, node: device.Name });
    expect(body.permission_mode, "权限照本人的默认").toBeUndefined();
    const at = new Date(minute * 60000).toTimeString().slice(0, 5);
    for (const words of ["2 条告警", device.Name + " · 频繁断线", "近 24 小时断开 5 次", "断开的时刻", at, "每日清单：中断", "卡住的那条：没动静", "等我同意"]) expect(body.prompt).toContain(words);
    expect(body.prompt, "没出问题的任务不带").not.toContain("做完的那条");
    await expect(page).toHaveURL(/\/c\/thr_/);
    await expect(page.locator("main")).toContainText("2 条告警");
    await settledPanel(page.locator("main"));
    await capture(page, "analyze-talk-" + width);
  });
}

for (const width of [1280, 390]) {
  test("从菜单打开运行，缺数不补零 · " + width, async ({ page }) => {
    test.setTimeout(40000);
    await page.setViewportSize({ width, height: 844 });
    const timing = page.waitForResponse("**/api/v1/health/timing");
    await page.goto("/");
    expect((await timing).ok()).toBe(true);
    await visit(page, "运行");
    await expect(page).toHaveURL("/health");
    const board = page.locator(".k-page"), stats = board.locator("[data-stats] dl > div"), values = board.locator("[data-stats] dt + dd"), services = board.locator("[data-services]").getByRole("button");
    await expect(stats).toHaveCount(4);
    await expect(services).toHaveCount(6);
    await expect(values.nth(2)).toHaveText("—");
    // The first snapshot can precede registration. Wait for a real resource sample.
    const row = board.locator("[data-device]").first();
    await expect(row).toContainText("×", { timeout: 22000 });
    const next = page.waitForResponse("**/api/v1/health");
    await button(board, "刷新").click();
    const report = await snapshot(await next, width, "live");
    const point = report.History.at(-1), device = report.Devices[0];
    expect(device.Online).toBe(true);
    expect(point.Load[device.ID]).toBe(device.Resources.load);
    expect(report.Messages.Sent + report.Messages.Failed).toBe(0);
    expect(report.Backup).toBeNull();
    await expect(board.locator("[data-services] .k-row").last()).toContainText("未采集");
    await expect(values).toHaveText([
      `${point.Online} / ${report.Devices.length}`, String(point.Active), "—", ms(point.Latency[0]),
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
    const alarm = await board.getByRole("region", { name: "当前告警" }).boundingBox();
    const trends = board.locator("[data-trends]"), trend = trends.locator("[data-trend=work]"), slider = trend.getByRole("slider"), held = trends.locator("[data-held]");
    if (width < 768) expect(alarm.y + alarm.height).toBeLessThanOrEqual((await trends.boundingBox()).y);
    else expect(alarm.x + alarm.width).toBeLessThanOrEqual((await board.locator("[data-services]").boundingBox()).x);
    for (const [name, n] of [["近 15 分钟", 15], ["近 6 小时", 360], ["近 24 小时", 1440], ["近 1 小时", 60]]) {
      await choose(page, "时段", name);
      await expect(board.locator("[data-samples]")).toContainText(n + " 分钟里有");
    }
    await expect(trends.locator("[data-trend]"), "七张图一起摆着，不用切换").toHaveCount(7);
    await button(trends, "放大写入与交互").click();
    for (const word of ["写入等待 p95", "点按 p75", "预警线"]) await expect(page.getByRole("dialog")).toContainText(word);
    await settledPanel(page.getByRole("dialog"));
    await capture(page, "chart-" + width);
    await page.keyboard.press("Escape");
    // 刚启动时只有在线与执行这一张一定有读数
    await slider.click();
    await expect(held).toBeVisible();
    const at = await slider.getAttribute("aria-valuetext");
    expect(at).toMatch(/^\d\d:\d\d$/);
    await expect(held).toContainText("固定在 " + at);
    // 别的图停在同一分钟。左右键挪一分钟。
    await expect(trends.locator("[data-trend=load]").getByRole("slider")).toHaveAttribute("aria-valuetext", at);
    await slider.press("ArrowLeft");
    await expect(slider).not.toHaveAttribute("aria-valuetext", at);
    await expect(held).toContainText("固定在 " + await slider.getAttribute("aria-valuetext"));
    await button(held, "解除固定").click();
    await expect(held).toHaveCount(0);
    await button(trend, "看表格").click();
    await expect(trend.getByRole("table").getByRole("row")).toHaveCount(61);
    await expect(trend.getByRole("table")).toContainText("—"); // 没采到的那几分钟写横线，不写 0
    await button(trend, "看图").click();
    await row.getByRole("button").click();
    await expect(page.getByRole("dialog")).toContainText("工作盘剩余");
    await settledPanel(page.getByRole("dialog"));
    await capture(page, "device-" + width);
    await page.keyboard.press("Escape");
    await button(board, "排序").click();
    await page.getByRole("menuitemcheckbox", { name: "内存", exact: true }).click();
    await button(board, "排序").click();
    await expect(page.getByRole("menuitemcheckbox", { name: "内存", exact: true })).toBeChecked();
    await expect(page.getByRole("menuitemcheckbox", { name: "异常优先", exact: true })).not.toBeChecked();
    await page.keyboard.press("Escape");
    const filter = button(board, "只看异常");
    await filter.click();
    await expect(filter).toHaveAttribute("aria-pressed", "true");
    expect(await board.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBeTruthy();
    await board.getByRole("tab", { name: "用量与额度" }).click();
    await expect(page).toHaveURL("/health?view=use");
    await expect(page.locator("main h1")).toHaveText("运行");
    await expect(stats).toHaveCount(0);
    await expect(board.locator("[data-totals]")).toContainText("还没有用量");
    await capture(page, "telemetry-" + width);
  });
}

// 只报值得去看的：持续多久、还剩多少，够了才算。
test("负载连续十分钟、推送连续五分钟才报，磁盘看剩多少，写明慢的页面开在哪台", async ({ page }) => {
  let busy = 9, late = 4, free = 48.5e9, ended = true;
  await page.route("**/api/v1/health", async (route) => {
    const response = await route.fetch(), json = await response.json(), device = json.Devices[0], now = json.History.at(-1).Minute;
    json.Schedules = [];
    Object.assign(device, { Name: "办公室", Online: true, Drops: 0, Executors: [], Resources: { load: 1.6, memory: 40, disk: 95, free, capacity: 494e9, cores: 12 } });
    // 近处连续超线，再往前都正常。这一分钟还没有人报上推送的读数，也算接着。
    json.History = Array.from({ length: 30 }, (_, i) => {
      const ago = 29 - i, slow = ended ? ago < late : ago > 0 && ago <= late;
      return { Minute: now - ago, Online: 1, Active: 0, Load: { [device.ID]: ago < busy ? 1.6 : 0.4 }, Latency: [20, slow ? 1077 : ago || ended ? 60 : null, 1, 40], ...(slow && { Slow: "Office MacBook Pro" }) };
    });
    await route.fulfill({ response, json });
  });
  await page.goto("/health");
  const part = page.getByRole("region", { name: "当前告警" }), alerts = part.locator("[data-alert]"), again = async () => {
    const read = page.waitForResponse("**/api/v1/health");
    await button(page.locator(".k-page"), "刷新").click();
    await read;
  };
  await expect(part, "差一分钟、还剩 48.5 GB 都不报").toContainText(/未发现异常|部分检查缺少数据/);
  await expect(alerts).toHaveCount(0);
  [busy, late, free] = [10, 5, 19e9];
  await again();
  await expect(alerts).toHaveCount(3);
  await expect(alerts.filter({ hasText: "负载过高" })).toContainText("已连续 10 分钟");
  await expect(alerts.filter({ hasText: "磁盘空间不足" })).toContainText("剩余 19.0 GB");
  await expect(alerts.filter({ hasText: "推送 p95" })).toContainText("1077 ms > 500 ms · 已连续 5 分钟 · 页面开在 Office MacBook Pro");
  await capture(page, "lasting");
  ended = false;
  await again();
  await expect(alerts.filter({ hasText: "推送 p95" }), "新的一分钟还没读数时不闪掉").toContainText("已连续 5 分钟");
  [busy, late, ended] = [0, 0, true];
  free = 20e9;
  await again();
  await expect(alerts, "都恢复了").toHaveCount(0);
});

test("页面把多久没人动过一起报上去", async ({ page }) => {
  const told = () => page.waitForRequest((r) => r.url().endsWith("/api/v1/health/timing") && r.method() === "POST", { timeout: 30000 }).then((r) => r.postDataJSON());
  await page.clock.install();
  await page.goto("/health");
  await expect(page.getByRole("region", { name: "当前告警" })).toBeVisible();
  let next = told();
  await page.clock.runFor(70000);
  expect((await next).idle).toBeGreaterThanOrEqual(9000);
  await page.locator("main h1").click();
  next = told();
  await page.clock.runFor(10000);
  expect((await next).idle, "动过就从头算").toBeLessThanOrEqual(10000);
});

// Only seed the disposable Hub's minute history. The page still reads the
// authenticated API after a real restart, including the gap in push samples.
for (const width of [1280, 390]) {
  test("域名入口从告警定位到那一分钟，缺测不推断越线 · " + width, async ({ page, request, site, hubHome }) => {
    await page.setViewportSize({ width, height: 844 });
    let minute, report;
    const seed = () => {
      minute = Math.floor(Date.now() / 60000);
      const db = new DatabaseSync(join(hubHome, "alex.db"));
      try {
        const put = db.prepare("INSERT OR REPLACE INTO system_state(key, value) VALUES (?, ?)");
        // 推送要连着五分钟超线才算，最早那次前面缺一分钟
        for (const [ago, push, click] of [[6, 65, 90], [5, null, 90], [4, 740, 90], [3, 740, 90], [2, 740, 90], [1, 740, 420], [0, 740, 350]]) {
          const Minute = minute - ago;
          put.run("health-minute:" + String(Minute % 1440).padStart(4, "0"),
            JSON.stringify({ Minute, Latency: [null, push, null, click] }));
        }
      } finally { db.close(); }
    };
    do {
      // 停着的时候写：还开着的那个每次采样都把这一分钟整行重写，写进去的就没了。
      await site.restart(seed);
      // The snapshot taken before registration must not last until the next 10s tick.
      await expect.poll(async () => {
        const response = await request.get("/api/v1/health");
        return response.ok() && (await response.json()).Devices?.[0]?.Resources?.load != null;
      }, { timeout: 5000 }).toBe(true);
      const next = page.waitForResponse("**/api/v1/health");
      await page.goto("/health");
      report = await snapshot(await next, width, "history");
    } while (report.History.at(-1).Minute !== minute); // 中间跨过了整分钟，从头再来
    // 读到的就是要看的，后面再读还是这一份，走到下一分钟也不变。
    await page.route("**/api/v1/health", (route) => route.fulfill({ json: report }));
    expect(report.History.slice(-3).map(p => p.Latency[3])).toEqual([90, 420, 350]);
    const board = page.locator(".k-page"), dialog = page.getByRole("dialog");
    await board.locator("[data-alert]").filter({ hasText: "推送 p95" }).getByRole("button").click();
    await expect(dialog).toContainText("没有可确认的越线时刻");
    await expect(dialog.getByRole("button", { name: /^定位/ })).toHaveCount(0);
    await settledPanel(dialog);
    await capture(page, "missing-" + width);
    await page.keyboard.press("Escape");
    await board.locator("[data-alert]").filter({ hasText: "点按 p75" }).getByRole("button").click();
    await expect(dialog).toContainText("越线时刻");
    await settledPanel(dialog);
    await capture(page, "alert-" + width);
    await dialog.getByRole("button", { name: /^定位 \d\d:\d\d 越线时刻$/ }).click();
    await expect(dialog).toHaveCount(0);
    const trend = board.locator("[data-trend=write]"), slider = trend.getByRole("slider"), held = board.locator("[data-held]");
    await expect(trend).toBeInViewport();
    await expect(held).toHaveAttribute("data-held", String(minute - 1));
    await expect(slider).toHaveAttribute("aria-valuenow", "58"); // 一小时里的倒数第二分钟
    await expect(slider).toHaveAttribute("aria-valuetext", await held.evaluate((_, at) => new Date(at).toLocaleTimeString("zh-CN", { hour: "2-digit", minute: "2-digit", hourCycle: "h23" }), (minute - 1) * 60000));
    await expect(held).toContainText("点按 p75420 ms");
    await expect(held).toContainText("推送 p95740 ms");
    await expect(trend.locator(".k-held")).toHaveCount(1);
    await capture(page, "trace-" + width);
    if (width < 768) {
      await held.scrollIntoViewIfNeeded();
      await capture(page, "trace-delay-" + width);
    }
  });
}

// 横向比较：每台设备一条线，一条都不用先选出来。
for (const width of [1440, 1100, 390]) {
  test("七张图一起看，负载、新分配、执行与排队都按设备分开 · " + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    const names = ["Devbox", "Devbox GPU", "MacBook Pro", "Office MacBook Pro", "local", "第六台"];
    let now;
    await page.route("**/api/v1/health", async route => {
      const response = await route.fetch(), json = await response.json(), first = json.Devices[0];
      now ??= json.History.at(-1).Minute;
      json.Devices = names.map((Name, i) => ({ ...first, ID: "dev_" + i, Name, Hub: i === 4, Online: true, Resources: { ...first.Resources, load: i + 1 } }));
      json.History = Array.from({ length: 1440 }, (_, n) => ({
        Minute: now - 1439 + n, Online: 6, Active: n % 4, Latency: [20 + n % 7, 60 + n % 11, 5 + n % 3, 90 + n % 13],
        Load: Object.fromEntries(names.map((_, i) => ["dev_" + i, +(i + 1 + Math.sin(n / 9 + i) / 3).toFixed(2)])),
        Turns: Object.fromEntries(names.map((_, i) => ["dev_" + i, (n + i) % 4])),
      }));
      // 第一台一小时里分到 6 条，第六台 2 条，另有一条在一小时以前。别的一条也没有。
      json.Assigned = { dev_0: { [now]: 1, [now - 10]: 2, [now - 30]: 3, [now - 90]: 1 }, dev_5: { [now]: 1, [now - 20]: 1 } };
      await route.fulfill({ response, json });
    });
    await page.goto("/health");
    const trends = page.locator("[data-trends]"), chart = trends.locator("[data-trend=load]"), lines = chart.locator(".recharts-area-curve");
    await expect(lines).toHaveCount(names.length);
    const looks = await lines.evaluateAll((all) => all.map((x) => x.getAttribute("stroke") + "|" + (x.getAttribute("stroke-dasharray") ?? "")));
    expect(new Set(looks).size, "每条线都认得出来").toBe(names.length);
    for (const name of names) await expect(chart.locator(".recharts-legend-wrapper").getByText(name, { exact: true })).toBeVisible();
    await expect(trends.getByRole("combobox")).toHaveCount(0);
    for (const which of ["load", "ask", "given", "turns", "write", "work", "mail"]) await expect(trends.locator(`[data-trend=${which}]`)).toBeVisible();
    const given = trends.locator("[data-trend=given]"), legend = given.locator(".recharts-legend-wrapper");
    for (const [name, n] of [["Devbox", 6], ["第六台", 2], ["local", 0]]) await expect(legend.getByText(`${name} ${n}`, { exact: true }), "名字后面是这段时间一共分到几条").toBeVisible();
    await expect(given.locator(".recharts-bar-rectangle path")).toHaveCount(5);
    const inks = await given.locator(".recharts-bar-rectangle path").evaluateAll((all) => all.map((x) => x.getAttribute("fill")));
    expect(new Set(inks).size, "第六台和第一台同色，靠条纹分开").toBe(2);
    await expect(trends.locator("[data-trend=turns] .recharts-area-curve")).toHaveCount(names.length);
    await trends.scrollIntoViewIfNeeded();
    await capture(page, "board-" + width);
    await chart.getByRole("slider").click();
    await expect(trends.locator(".k-held"), "每张有读数的图都停在同一刻").toHaveCount(6);
    for (const name of names) await expect(trends.locator("[data-held]")).toContainText(name + " 每核负载");
    const minute = Number(await trends.locator("[data-held]").getAttribute("data-held")), ago = now - minute;
    await expect(trends.locator("[data-held]")).toContainText(`Devbox 会话新分配 ${{ 0: 1, 10: 2, 30: 3 }[ago] ?? 0}，执行与排队 ${(1439 - ago) % 4}`);
    expect(await page.evaluate(() => getComputedStyle(document.activeElement).outlineStyle), "点图后没有多余的框").toBe("none");
    await capture(page, "board-held-" + width);
    expect(await page.locator(".k-page").evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
    if (width === 1440) {
      await choose(page, "时段", "近 24 小时");
      await expect(lines).toHaveCount(names.length);
      await expect(legend.getByText("Devbox 7", { exact: true }), "合计跟着时段变").toBeVisible();
      await expect(trends.locator("[data-held]"), "和并起来的那根柱子同一个数").toContainText("Devbox 会话24 分钟里新分配 3，");
      await capture(page, "board-day");
      await button(trends, "放大新分配会话").click();
      await expect(page.getByRole("dialog")).toContainText("同一条对话在原设备上重开的不算");
      await expect(page.getByRole("dialog")).toContainText("Devbox共 7");
      await settledPanel(page.getByRole("dialog"));
      await capture(page, "given-day");
    }
  });
}

test("旧地址落到对应的视图，时段和筛选原样带过去，刷新和后退都对", async ({ page }) => {
  for (const [from, to, picked] of [
    ["/telemetry", "/health?view=use", "近 7 天"],
    ["/telemetry?range=30d&from=owner", "/health?range=30d&from=owner&view=use", "近 30 天"],
    ["/telemetry?section=daily", "/health?view=day"],
  ]) {
    await page.goto("/settings");
    await page.goto(from);
    await expect(page).toHaveURL(to);
    await expect(page.locator("main h1")).toHaveText("运行");
    await page.reload();
    await expect(page).toHaveURL(to);
    if (picked) await expect(choice(page, "时段")).toHaveText(picked);
    else await expect(page.getByRole("switch", { name: "每日反馈" })).toBeVisible();
    await page.goBack();
    await expect(page, "换地址时不多留一步").toHaveURL("/settings");
  }
});
