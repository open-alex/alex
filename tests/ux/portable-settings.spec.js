import { mkdir, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { test, expect, capture, settingsSection, visit, kept, openKept } from "./fixture.js";

test.use({ entry: "domain" });

const settled = (page) => page.waitForFunction(() => !document.getAnimations().some((a) => a.playState === "running" && a.effect.getComputedTiming().endTime < 2000));

test("从设置用服务名和地址保存连接，重启后只有摘要，未授权不连接", async ({ page, request, site }) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await page.goto("/");
  await visit(page, "设置");
  await settingsSection(page, "mcp", "MCP 服务");
  const button = (name) => page.getByRole("button", { name, exact: true });
  await button("导入 MCP").click();
  await page.getByLabel("MCP 服务名").fill("manual-guide");
  const url = page.getByLabel("MCP 服务地址");
  await url.fill("https://example.invalid/guide?private=hidden");
  await button("保存连接草稿").click();
  await expect(page.getByRole("alert")).toContainText("查询串");
  await url.fill("https://example.invalid/guide");
  await settled(page);
  await capture(page, "plain-form");
  await button("保存连接草稿").click();
  const item = kept(page, "manual-guide");
  await expect(item).toContainText("0 项授权");
  await site.restart();
  await page.goto("/settings?section=mcp");
  await expect(item).toContainText("0 项授权");
  const saved = await request.get("/api/v1/settings/connectors", { headers: { "X-Alex-Web": "1" } });
  expect(saved.ok()).toBeTruthy();
  expect(await saved.text()).not.toContain("example.invalid");
  await openKept(page, "manual-guide");
  await button("连接并检查工具").click();
  await expect(page.getByText(/尚未配置 connectors.json/)).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
});

test("一台设备同一连接和同一 Hook 各只列一次，来源和待授权状态可核对", async ({ page, hubHome }) => {
  for (const dir of [".claude", ".codex"]) await mkdir(join(hubHome, dir), { recursive: true });
  const url = "https://example.invalid/shared";
  const hooks = { SessionStart: [{ hooks: [{ type: "starlark", script: '"pass"' }] }] };
  await writeFile(join(hubHome, ".claude", "settings.json"), JSON.stringify({ mcpServers: { manual: { url } }, hooks }));
  await writeFile(join(hubHome, ".codex", "config.toml"), '[mcp_servers.manual]\nurl="' + url + '"\n');
  await writeFile(join(hubHome, ".codex", "hooks.json"), JSON.stringify({ hooks }));
  for (const kind of ["mcp", "hooks"]) {
    await page.goto("/settings?section=" + kind);
    const area = page.locator("main");
    await area.getByRole("button", { name: "扫描设备" }).click();
    await page.getByRole("button", { name: "开始扫描" }).click();
    const row = area.locator("[data-discovered]");
    await expect(row).toHaveCount(1);
    await expect(row).toContainText("Codex");
    await expect(row).toContainText("Claude Code");
    await expect(row).not.toContainText(url);
    await capture(page, kind + "-combined");
    await row.getByRole("button", { name: "导入草稿" }).click();
    await expect(area.locator("[data-installed]")).toHaveCount(1);
    await expect(area.locator("[data-installed]")).toContainText(kind === "mcp" ? "待授权" : "待验证");
    await expect(area.locator("[data-installed]").getByRole("switch")).not.toBeChecked();
    await expect(row).toHaveCount(0);
  }
});

test("技能页说明受管设备怎么读取资源，未授权设备只带纯文字", async ({ page }) => {
  await page.goto("/settings?section=skills");
  await expect(page.getByText(/资源以只读文本/)).toBeVisible();
  await expect(page.getByText(/能用带资源文件的技能$/)).toBeVisible();
  await expect(page.getByText("只能用纯文字的技能")).toBeVisible();
  await capture(page, "skill-delivery");
});

test("资源正文需要单独同意，刷新和重启后能回读，撤销会同时收回", async ({ page, request, site }) => {
  const path = "/api/v1/settings/skills", headers = { "X-Alex-Web": "1" };
  const result = await request.post(path, { headers, data: {
    action: "import", revision: 0, markdown: "---\nname: welcome-guide\ndescription: 入职说明\n---\n按模板写",
    files: { "templates/page.md": "第一页写入职日期" },
  } });
  expect(result.ok()).toBe(true);
  const current = async () => (await (await request.get(path, { headers })).json()).library.items[0];
  const button = (name) => page.getByRole("button", { name, exact: true });
  await page.goto("/settings?section=skills");
  await openKept(page, "welcome-guide");
  await button("启用技能").click();
  const dialog = page.getByRole("dialog", { name: /^(启用|撤销) welcome-guide/ });
  const reading = dialog.getByRole("switch", { name: /允许随说明发送只读文本/ });
  await expect(reading).not.toBeChecked();
  await dialog.getByText("templates/page.md").click();
  await expect(dialog.getByText("第一页写入职日期")).toBeVisible();
  await reading.click();
  await expect(reading).toBeChecked();
  await capture(page, "share-in-progress");
  await settled(page);
  await capture(page, "review-before-sharing");
  await button("确认启用").click();
  await expect(dialog).toHaveCount(0);
  await page.reload();
  expect((await current()).read_as_text).toBe(true);
  await site.restart();
  await page.goto("/settings?section=skills");
  expect((await current()).read_as_text).toBe(true);
  await openKept(page, "welcome-guide");
  await expect(page.getByText("允许随说明发送只读文本")).toBeVisible();
  await button("撤销授权").click();
  await button("确认撤销").click();
  await expect(dialog).toHaveCount(0);
  const disabled = await current();
  expect(disabled.enabled).toBe(false);
  expect(disabled.read_as_text).toBeFalsy();
  await button("启用技能").click();
  await expect(reading).not.toBeChecked();
});
