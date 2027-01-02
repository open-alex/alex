import { attach } from "./node-list.js";
import { capture, expect, settledPanel, test } from "./fixture.js";

// 设备清单：看得出哪台能升级、有哪些标签；按标签筛，自己排先后，几台一起改标签。
const button = (root, name) => root.getByRole("button", { name, exact: true });
const names = (page) => page.locator("[data-node-row]").evaluateAll((rows) => rows.map((row) => row.dataset.nodeRow));
const row = (page, name) => page.locator(`[data-node-row="${name}"]`);

async function devices(request, site, also = {}) {
  const alex = (await (await request.get("/api/v1/status")).json()).version, now = { version: alex.version, commit: alex.commit }, old = { version: "3.0.3", commit: "a".repeat(40) };
  const close = [];
  for (const [name, program, labels] of [["studio", old, { os: "darwin", arch: "arm64", gpu: "apple", display: "gui" }], ["builder", now, { os: "linux", arch: "amd64", gpu: "nvidia", display: "headless" }], ["laptop", old, { os: "darwin", arch: "arm64", display: "gui", browser: "yes" }]]) {
    const device = await (await request.post("/api/v1/nodes/pair", { data: { name } })).json();
    close.push(await attach(site, device, { ...program, labels: { ...labels, ...also[name] } }, () => undefined));
  }
  return { alex, labels: async (name) => (await (await request.get("/api/v1/nodes")).json()).nodes.find((n) => n.Name === name).Labels, end: () => close.forEach((stop) => stop()) };
}

for (const width of [1440, 390]) {
  const phone = width === 390;
  test.describe("设备清单 · 域名入口 " + width, () => {
    test.use({ entry: "domain", viewport: { width, height: 860 }, hasTouch: phone, isMobile: phone, colorScheme: phone ? "dark" : "light" });

    test("每行写着能不能升级和有哪些标签，按标签筛得出来", async ({ page, request, site }) => {
      const made = await devices(request, site, { studio: { is_work: "true", work_env: "office" } });
      try {
        await page.goto("/nodes");
        await expect(row(page, "studio").locator("[data-behind]")).toHaveText("可升级");
        await expect(row(page, "laptop").locator("[data-behind]")).toBeVisible();
        await expect(row(page, "builder").locator("[data-behind]")).toHaveCount(0);
        await expect(page.locator("[data-upgrades]")).toContainText("2 台可以升级到 " + made.alex.version);
        await expect(button(page.locator("[data-upgrades]"), "升级 2 台")).toBeVisible();
        await expect(row(page, "studio").locator("[data-row-labels] [data-label]")).toHaveText(["is_work=true", "work_env=office", "macOS", "arm64", "Apple GPU", "有桌面"]);
        await expect(row(page, "builder").locator("[data-row-labels] [data-label]")).toHaveText(["Linux", "amd64", "NVIDIA GPU", "无桌面"]);
        // 一个标签一块，都看得全：不截断，也不伸出这一行。
        const cut = await page.locator("[data-row-labels] [data-label]").evaluateAll((all) => all.filter((it) => { const word = it.firstElementChild, at = it.getBoundingClientRect(), line = it.closest("[data-node-row]").getBoundingClientRect(); return word.scrollWidth > word.clientWidth || at.right > line.right || at.bottom > line.bottom; }).map((it) => it.textContent));
        expect(cut).toEqual([]);
        expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
        await capture(page, "device-list-" + width);
        await page.getByRole("combobox", { name: "按标签筛选" }).click();
        await page.getByRole("option", { name: "NVIDIA GPU" }).click();
        await expect.poll(() => names(page)).toEqual(["builder"]);
      } finally { made.end(); }
    });

    test("整理时勾几台一起改标签：不一样的各留各的，动过的才改", async ({ page, request, site }) => {
      const made = await devices(request, site, { studio: { net: "corp" }, laptop: { net: "home", zone: "a" } });
      try {
        await page.goto("/nodes");
        await button(page, "整理").click();
        const bar = page.locator("[data-batch]");
        await expect(button(bar, "改标签")).toBeDisabled();
        // 点一行是勾选，不是打开。
        for (const name of ["studio", "builder", "laptop"]) await row(page, name).locator(".k-row-hit").click();
        await expect(page).toHaveURL(/\/nodes$/);
        await expect(bar).toContainText("已选 3 台");
        await expect(button(bar, "升级 2 台")).toBeEnabled();
        await capture(page, "device-tidy-" + width);
        await button(bar, "改标签").click();
        const dialog = page.getByRole("dialog", { name: "改 3 台设备的标签" }), value = (key) => dialog.locator(`[data-label-row="${key}"]`).getByLabel("标签的值");
        await settledPanel(dialog);
        await expect(value("net")).toHaveValue("");
        await expect(value("net")).toHaveAttribute("placeholder", /^不一样：(corp \/ home|home \/ corp)$/);
        await expect(value("zone")).toHaveAttribute("placeholder", "不一样：1 台是 a");
        await expect(dialog.locator("[data-label-row]"), "设备自己认出来的不在这里").toHaveCount(2);
        await button(dialog, "删除标签 zone").click();
        await button(dialog, "添加标签").click();
        await dialog.getByLabel("标签名称").last().fill("team");
        await dialog.getByLabel("标签的值").last().fill("infra");
        await capture(page, "device-labels-" + width);
        await button(dialog, "保存标签").click();
        await expect(dialog).toBeHidden();
        for (const name of ["studio", "builder", "laptop"]) await expect(row(page, name).locator("[data-row-labels]")).toContainText("team=infra");
        expect(await made.labels("studio")).toMatchObject({ net: "corp", gpu: "apple", team: "infra" });
        expect(await made.labels("laptop")).toMatchObject({ net: "home", browser: "yes", team: "infra" });
        expect(await made.labels("laptop")).not.toHaveProperty("zone");
        expect(await made.labels("builder")).not.toHaveProperty("net");
        await button(bar, "完成").click();
        await expect(page.getByRole("checkbox")).toHaveCount(0);
      } finally { made.end(); }
    });

    test("按住把手拖、按上下键都能排先后，刷新后还在", async ({ page, request, site }) => {
      const made = await devices(request, site);
      try {
        await page.goto("/nodes");
        await expect(page.locator("[data-node-row]")).toHaveCount(4);
        const before = await names(page);
        await button(page, "整理").click();
        const last = before.at(-1), grip = (name) => row(page, name).locator("[data-grip]"), from = await grip(last).boundingBox(), to = await row(page, before[0]).boundingBox();
        await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2);
        await page.mouse.down();
        await page.mouse.move(from.x + from.width / 2, from.y - 30, { steps: 4 });
        await expect(row(page, last)).toHaveAttribute("data-drag", "");
        await capture(page, "device-drag-" + width);
        await page.mouse.move(from.x + from.width / 2, to.y + 4, { steps: 8 });
        await page.mouse.up();
        await expect.poll(() => names(page)).toEqual([last, ...before.slice(0, -1)]);
        await grip(last).focus();
        await page.keyboard.press("ArrowDown");
        const now = [before[0], last, ...before.slice(1, -1)];
        await expect.poll(() => names(page)).toEqual(now);
        await expect(grip(last)).toBeFocused();
        await expect.poll(async () => (await (await request.get("/api/v1/settings/layout")).json()).devices?.length).toBe(4);
        await page.reload();
        await expect.poll(() => names(page)).toEqual(now);
      } finally { made.end(); }
    });
  });
}

test("不用进整理，鼠标按住一行也能拖；只是点一下照常打开", async ({ page, request, site }) => {
  const made = await devices(request, site);
  try {
    await page.goto("/nodes");
    await expect(page.locator("[data-node-row]")).toHaveCount(4);
    const before = await names(page), from = await row(page, before[0]).boundingBox(), to = await row(page, before[2]).boundingBox();
    await page.mouse.move(from.x + 60, from.y + 14);
    await page.mouse.down();
    await page.mouse.move(from.x + 60, to.y + to.height - 2, { steps: 10 });
    await page.mouse.up();
    await expect.poll(() => names(page)).toEqual([before[1], before[2], before[0], before[3]]);
    await expect(page).toHaveURL(/\/nodes$/);
    await row(page, before[1]).click();
    await expect(page).toHaveURL(/\/nodes\/.+/);
  } finally { made.end(); }
});
