import { test, expect, capture, closeKept, pickFrom } from "./fixture.js";
import { body as written, inList, list, note, record } from "./knowledge.js";
import { mkdir, writeFile } from "node:fs/promises";
import { join } from "node:path";
for (const width of [390, 1440]) {
  test(width + "px 从目录阅读知识正文、查找来源与历史", async ({ page }) => {
    await page.setViewportSize({ width, height: 910 });
    await page.goto("/knowledge");
    await expect(page.getByRole("button", { name: "记一条" }).first()).toBeVisible({
      timeout: 3000,
    });
    for (const [title, body] of [
      ["移动端回归", "检查输入法和重连"],
      [
        "版本交付",
        "## 发布前\n\n- 核对构建\n- 执行检查\n\n## 发布后\n\n回读正式入口。",
      ],
    ]) {
      await note(page, title, body);
    }
    await list(page);
    const search = page.getByRole("searchbox", { name: "搜知识、项目或原话" }), directory = page.locator("main .k-list");
    await search.fill("没有这篇");
    await expect(directory).toContainText("没有找到");
    await page.getByRole("button", { name: "清空", exact: true }).click();
    await expect(search).toHaveValue("");
    await expect(directory.getByRole("button", { name: /移动端回归/ })).toBeVisible();
    await search.fill("版本");
    await expect(inList(page, "移动端回归")).toHaveCount(0);
    await directory.getByRole("button", { name: /版本交付/ }).click();
    await expect(written(page).getByRole("heading", { name: "发布前" })).toBeVisible();
    await expect(written(page).getByRole("listitem")).toHaveCount(2);
    await expect(record(page)).toContainText("本人录入");
    await capture(page, "wiki");
  });
  test(
    width + "px MCP 和 Hooks 来源、启用状态、只读扫描及草稿",
    async ({ page, hubHome }) => {
      await page.setViewportSize({ width, height: 910 });
      await mkdir(join(hubHome, ".claude"), { recursive: true });
      await mkdir(join(hubHome, ".codex"), { recursive: true });
      await writeFile(
        join(hubHome, ".codex", "config.toml"),
        '[mcp_servers.docs]\nurl="https://example.invalid/mcp"\n',
      );
      await writeFile(
        join(hubHome, ".claude", "settings.json"),
        JSON.stringify({
          hooks: {
            SessionStart: [
              {
                hooks: [
                  { type: "starlark", script: '"pass"' },
                  { type: "command", command: "PRIVATE_DEMO" },
                ],
              },
            ],
          },
        }),
      );
      for (const [key, name] of [
        ["mcp", "docs"],
        ["hooks", "SessionStart"],
      ]) {
        await page.goto("/settings?section=" + key);
        const area = page.locator("main");
        const narrow = async (label, name) => {
          await area.getByRole("button", { name: /^筛选/ }).click();
          await pickFrom(page, label, name);
          await expect(page.getByRole("listbox")).toHaveCount(0);
          await page.keyboard.press("Escape");
          await expect(page.getByLabel("筛选来源")).toHaveCount(0);
        };
        await expect(area.locator("[data-builtin]")).toBeVisible(
          { timeout: 3000 },
        );
        await area.getByRole("button", { name: "扫描设备" }).click();
        await page.getByRole("button", { name: "开始扫描" }).click();
        await expect(area.locator("[data-discovered]").first()).toContainText(
          name,
        );
        await expect(area).not.toContainText("PRIVATE_DEMO");
        await narrow("筛选来源", "扫描发现");
        await narrow("筛选状态", "待导入");
        await expect(
          area.locator("[data-builtin]"),
        ).toHaveCount(0);
        await expect(page.getByRole("dialog")).toHaveCount(0);
        await capture(page, key + "-scan");
        await area.getByRole("button", { name: "导入草稿" }).first().click();
        await narrow("筛选状态", key === "mcp" ? "待授权" : "待验证");
        await expect(area.locator("[data-installed]").first()).toContainText(
          key === "mcp" ? "待授权" : "待验证",
        );
        await page.reload();
        await expect(area.locator("[data-installed]").first()).toContainText(
          "扫描发现",
        );
        await expect(area.locator("[data-installed]").first()).toContainText(
          key === "mcp" ? "待授权" : "待验证",
        );
        const row = area.locator("[data-installed]").first();
        await expect(row.getByRole("switch")).toBeDisabled();
        await capture(page, key + "-installed");
        if (key === "hooks") {
          await row.getByRole("button").first().click();
          await page.getByRole("button", { name: "试运行 Hook" }).click();
          await expect(page.getByText(/^进程返回/)).toBeVisible();
          await closeKept(page);
          await expect(row.getByRole("switch")).toBeEnabled();
          await row.getByRole("switch").click();
          await page.getByRole("button", { name: "取消" }).click();
          await expect(page.getByRole("alertdialog")).toHaveCount(0);
          await expect(row.getByRole("switch")).not.toBeChecked();
          await row.getByRole("switch").click();
          await page.getByRole("button", { name: "确认启用" }).click();
          await expect(row.getByRole("switch")).toBeChecked();
          await area.getByRole("button", { name: "扫描设备" }).click();
          await page.getByRole("button", { name: "开始扫描" }).click();
          await expect(page.getByRole("dialog")).toHaveCount(0);
          await expect(row.getByRole("switch")).toBeChecked();
          await expect(area.locator("[data-discovered]")).toHaveCount(1);
          await expect(area.locator("[data-discovered]")).toContainText(
            "仅查看",
          );
          await capture(page, "hook-active");
          await row.getByRole("switch").click();
          await page.getByRole("button", { name: "确认停用" }).click();
          await expect(row.getByRole("switch")).not.toBeChecked();
        }
      }
    },
  );
}
