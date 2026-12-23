import {settingsSection} from "./fixture.js";
import { test, expect, capture } from "./fixture.js";
import { mkdir, symlink } from "node:fs/promises";
import { execFileSync } from "node:child_process";
import { join } from "node:path";
const btn = (page, name) => page.getByRole("button", { name, exact: true });
for (const width of [390, 1440]) {
  test(
    width + "px 从本人对话生成画像并检查来源，保存不扩大共用范围",
    async ({ page }) => {
      await page.setViewportSize({ width, height: 860 });
      await page.goto("/settings");
      await btn(page, "来源与更新记录").click();
      await page.getByText("同时整理 Alex 本人对话", { exact: true }).click();
      await expect(
        page.getByRole("switch", { name: "同时整理 Alex 本人对话" }),
      ).toBeChecked();
      await page.goto("/c");
      await page
        .getByPlaceholder(/描述任务/)
        .fill(
          "以后叫我小林。我负责客户端开发。我习惯先听结论再看数据。" +
            '[FAKE:TOOL:alex_owner_request:{"action":"update_profile","name":"小林","preferences":["我负责客户端开发","我习惯先听结论再看数据"]}]',
        );
      await btn(page, "发送消息").click();
      await expect(page.locator("[data-owner-receipt]")).toContainText(
        "已照你的原话记进个人档案：称呼「小林」",
      );
      const origin = page.url();
      await page.goto("/settings");
      await expect(page.getByLabel("我的称呼")).toHaveValue("小林");
      await btn(page, "来源与更新记录").click();
      await page.getByText("本人自述来源").click();
      await expect(
        page.getByRole("link", { name: "查看原对话" }).first(),
      ).toHaveAttribute("href", new URL(origin).pathname);

      await expect(page.getByLabel("我的称呼")).toHaveValue("小林");
      await expect(page.getByLabel("沟通偏好", { exact: true })).toHaveValue(
        /客户端开发/,
      );
      await expect(page.getByLabel("沟通偏好", { exact: true })).toHaveValue(
        /先听结论/,
      );
      await page.getByLabel("沟通偏好", { exact: true }).fill("本人手填的偏好");
      await btn(page, "保存设置").click();
      await expect(page.getByRole("status")).toContainText("已保存");
      await page.reload();
      await expect(page.getByLabel("我的称呼")).toHaveValue("小林");
      await settingsSection(page,"scope","使用范围");
      await expect(
        page.getByRole("switch", { name: "在本人网页共用档案" }),
      ).not.toBeChecked();
      await settingsSection(page,"profile","个人档案");
      await btn(page, "来源与更新记录").click();
      await page.getByText("同时整理 Alex 本人对话", { exact: true }).click();
      await expect(
        page.getByRole("switch", { name: "同时整理 Alex 本人对话" }),
      ).not.toBeChecked();
      await expect(page.getByLabel("我的称呼")).toHaveValue("");
      await expect(page.getByLabel("沟通偏好", { exact: true })).toHaveValue(
        "本人手填的偏好",
      );
      await capture(page, "session-profile");
    },
  );
  test(
    width + "px 扫描授权根目录并批量导入仓库，重复扫描不新增项目",
    async ({ page, hubHome, request }) => {
      await page.setViewportSize({ width, height: 860 });
      for (const name of [
        "work/alpha",
        "work/beta",
        "node_modules/excluded",
        ".hidden/excluded",
      ]) {
        const path = join(hubHome, name);
        await mkdir(path, { recursive: true });
        execFileSync("git", ["init", "-q", path]);
      }
      await symlink(join(hubHome, "work"), join(hubHome, "alias"));
      await page.goto("/repositories");
      await btn(page, "按目录导入项目").click();
      await btn(page, "开始扫描").click();
      await expect(page.getByText("alpha", { exact: true })).toBeVisible();
      await expect(page.getByText("beta", { exact: true })).toBeVisible();
      await expect(page.getByText("excluded", { exact: true })).toHaveCount(0);
      await capture(page, "repository-scan");
      await btn(page, "导入所选 2 个仓库").click();
      await expect(page.getByText(/已导入 2 个/)).toBeVisible();
      await btn(page, "开始扫描").click();
      await expect(page.getByText("已关联", { exact: true })).toHaveCount(2);
      await page.getByText("自动导入新仓库", { exact: true }).click();
      await expect(
        page.getByRole("switch", { name: "自动导入新仓库" }),
      ).toBeChecked();
      await page.reload();
      await btn(page, "按目录导入项目").click();
      await expect(
        page.getByRole("switch", { name: "自动导入新仓库" }),
      ).toBeChecked();
      await page.getByText("自动导入新仓库", { exact: true }).click();
      await expect(page.getByText(/已停止自动导入/)).toBeVisible();
      await page.reload();
      await btn(page, "按目录导入项目").click();
      await btn(page, "开始扫描").click();
      await expect(
        page.getByRole("switch", { name: "自动导入新仓库" }),
      ).not.toBeChecked();
      const list = await (
        await request.get("/api/v1/projects", {
          headers: { "X-Alex-Web": "1" },
        })
      ).json();
      expect(list.map((p) => p.name)).toEqual(["alpha", "beta"]);
      expect(
        list.every(
          (p) =>
            p.folders.length === 1 &&
            p.folders[0].vcs === "git" &&
            p.mission_ids.length === 0,
        ),
      ).toBeTruthy();
    },
  );
}
