import { connect, pair } from "./device.js";
import { capture, expect, test, visit } from "./fixture.js";
import { models, runBy } from "./home.js";

test.use({ here: false, sealed: true, entry: "domain" });
const button = (root, name) => root.getByRole("button", { name, exact: true });
const catalog = (...ids) => [{ Harness: "cc", Status: "ready", Capabilities: { asks: true, catalog: {
  default_model: ids[0], models: ids.map(id => ({ id, label: id, supported_efforts: ["low", "medium"] })),
} } }];
const start = async (request) => {
  const res = await request.put("/api/v1/tiers/workhorse", { data: { is_default: true, candidates: [{ harness: "cc", model: "silver", effort: "medium" }] } });
  expect(res.ok()).toBeTruthy();
};
async function send(page, device, words, model) {
  await page.locator("main .composer-editor [role=textbox]:visible").fill(words);
  await button(page, "发送消息").click();
  const turn = await device.turn();
  expect(turn.model).toBe(model);
  device.report(turn, "session.started", { cli_session_ref: "ref-" + turn.session_id });
  device.report(turn, "assistant.message", { text: "已核对" + words });
  device.report(turn, "session.completed", {});
  await expect(page.locator("[data-turn-answer]").last()).toContainText("已核对" + words);
  return turn;
}

for (const [width, colorScheme] of [[1440, "light"], [390, "dark"], [1440, "dark"], [390, "light"]]) {
  test.describe(width + " " + colorScheme, () => {
    test.use({ colorScheme, viewport: { width, height: 870 }, hasTouch: width === 390, isMobile: width === 390 });
    test("从设置改一次，旧对话刷新后仍沿用原会话，明确切换才交接", async ({ site, request, page }) => {
      test.setTimeout(60000);
      await start(request);
      const token = await pair(request, "study");
      const link = seq => connect(site.hub, "study", token, { seq, harnesses: catalog("silver", "amber") });
      let device = await link(0);
      try {
        await page.addInitScript(theme => localStorage.setItem("alex-theme", theme), colorScheme);
        await page.goto("/c");
        const old = await send(page, device, "原始需求", "silver");
        await page.goto("/c");
        const second = await send(page, device, "另一条", "silver");
        await page.goto("/c");
        await (await models(page)).getByRole("option", { name: "silver", exact: true }).click();
        const pinned = await send(page, device, "固定型号", "silver");
        await visit(page, "模型");
        const writes = [];
        page.on("request", r => { if (r.url().includes("/api/v1/tiers/") && r.method() !== "GET") writes.push(r); });
        await expect(button(page, "更换默认模型")).toBeInViewport();
        await expect(page.locator("html")).toHaveAttribute("data-theme", colorScheme);
        // The default comes first. The tiers are on the same page, below it.
        expect((await button(page, "更换默认模型").boundingBox()).y).toBeLessThan((await page.locator("[data-tier-row=workhorse]").boundingBox()).y);
        await expect(page.getByText("跟随默认模型", { exact: true }).filter({ visible: true }).first()).toBeVisible();
        await capture(page, "models-" + width + "-" + colorScheme);
        await button(page, "更换默认模型").click();
        const panel = page.getByRole("dialog", { name: "更换默认模型" });
        await panel.getByRole("option", { name: /^amber/ }).click();
        await capture(page, "change-" + width + "-" + colorScheme);
        await button(panel, "保存").click();
        await expect(page.getByText("已更新默认模型")).toBeVisible();
        expect(writes).toHaveLength(1);
        device.leave();
        await site.restart();
        device = await link(device.seq());
        await page.goto("/c");
        await send(page, device, "新对话", "amber");
        const open = id => page.goto("/c/" + id);
        await open(pinned.thread_id);
        const switchIt = button(page, "这条也切换");
        await expect(page.locator("[data-turn-answer]").last()).toContainText("固定型号");
        await expect(switchIt).toHaveCount(0);
        await open(old.thread_id);
        await expect(page.locator("[data-default-changed]")).toContainText("默认模型已改为 amber。这条仍用 silver。切换会新开执行器会话，带上摘要。");
        expect((await send(page, device, "继续原需求", "silver")).session_id).toBe(old.session_id);
        await page.reload();
        await expect(switchIt).toBeVisible();
        await capture(page, "notice-" + width + "-" + colorScheme);
        await switchIt.click();
        await expect(button(page, "取消这次切换")).toBeVisible();
        const switched = await send(page, device, "开始交接", "amber");
        expect(switched.session_id).not.toBe(old.session_id);
        expect(switched.ledger_block).toContain("原始需求");
        await expect(switchIt).toHaveCount(0);
        await open(second.thread_id);
        await expect(switchIt).toBeVisible();
        expect((await send(page, device, "保持原样", "silver")).session_id).toBe(second.session_id);
      } finally { device.leave(); }
    });
  });
}

for (const reverse of [true, false]) test("设备上报顺序 " + reverse + "，模型菜单改默认，另一台才支持时先选设备", async ({ page, site, request }) => {
  await start(request);
  const devices = {};
  const reports = [["study", "silver"], ["attic", "amber"]];
  try {
    for (const [name, id] of reverse ? reports.reverse() : reports) {
      devices[name] = await connect(site.hub, name, await pair(request, name), { harnesses: catalog(id) });
    }
    await page.goto("/c");
    await runBy(page, { on: "study" });
    const locked = await models(page);
    await expect(locked.getByRole("option", { name: "amber" })).toHaveCount(0);
    await page.keyboard.press("Escape");
    await send(page, devices.study, "仅在书房", "silver");
    await (await models(page)).getByRole("button", { name: /^更换默认模型/ }).click();
    const panel = page.getByRole("dialog", { name: "更换默认模型" });
    await expect(panel.getByRole("option")).toHaveText([/^amber.*1 台报告支持，0 台待核实/, /^silver.*1 台报告支持，0 台待核实/]);
    await panel.getByRole("option").first().click();
    await button(panel, "保存").click();
    await button(page, "这条也切换").click();
    await expect(page.getByText("请先选择支持默认模型的设备")).toBeVisible();
    await button(page, "取消").click();
    await send(page, devices.study, "取消后", "silver");
    await page.goto("/c");
    await send(page, devices.attic, "交给阁楼", "amber");
  } finally { for (const d of Object.values(devices)) d.leave(); }
});

test("轻量任务独立选择、撤销和恢复跟随，编辑主选不覆盖并发修改的备用顺序", async ({ page, site, request }) => {
  await start(request);
  const study = await connect(site.hub, "study", await pair(request, "study"), { harnesses: catalog("silver", "amber") });
  const saved = async id => (await (await request.get("/api/v1/tiers")).json()).tiers.find(t => t.id === id).candidates;
  try {
    await page.goto("/settings?section=tiers");
    const light = button(page, "更换轻量任务模型");
    const panel = page.getByRole("dialog");
    await light.click();
    await panel.getByRole("option", { name: /^amber/ }).click();
    await button(panel, "保存").click();
    await expect(panel).toBeHidden();
    expect((await saved("fast"))[0]).toMatchObject({ model: "amber" });
    expect((await saved("workhorse"))[0].model).toBe("silver");
    await button(page, "撤销").click();
    await expect.poll(async () => (await saved("fast"))[0].follow).toBe("default");
    await button(page, "更换默认模型").click();
    await panel.getByRole("option", { name: /^amber/ }).click();
    const candidates = [...await saved("workhorse"), { harness: "cc", model: "backup" }];
    expect((await request.put("/api/v1/tiers/workhorse", { data: { candidates } })).ok()).toBeTruthy();
    await button(panel, "保存").click();
    await expect(panel).toBeHidden();
    expect((await saved("workhorse")).map(c => c.model)).toEqual(["amber", "backup"]);
    expect((await saved("fast"))[0]).toMatchObject({ follow: "default", model: "amber" });
    await button(page, "撤销").click();
    await expect.poll(async () => (await saved("workhorse")).map(c => c.model)).toEqual(["silver", "backup"]);
  } finally { study.leave(); }
});
