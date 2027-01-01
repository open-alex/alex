import {settingsSection} from "./fixture.js";
import { test, expect, capture } from "./fixture.js";
import { mkdir, symlink } from "node:fs/promises";
import { execFileSync } from "node:child_process";
import { join } from "node:path";
const btn = (page, name) => page.getByRole("button", { name, exact: true });
const importer = async (page) => {
  await btn(page, "设备，更多操作").click();
  await page.getByRole("menuitem", { name: "从目录批量建项目" }).click();
};
for (const width of [390, 1440]) {
  for (const entry of ["local", "domain"])
    test.describe(entry + " " + width, () => {
      test.use({ entry, viewport: { width, height: 860 } });
      test("说一句以后怎么称呼、怎么回答，档案当场照改，写明换掉了什么，还能退回", async ({ page }) => {
        const says = async (words, call) => {
          await page.locator("main .composer-editor [role=textbox]:visible").fill(words + "[FAKE:TOOL:alex_owner_request:" + JSON.stringify({ action: "update_profile", ...call }) + "]");
          await btn(page, "发送消息").click();
        };
        const receipts = page.locator("[data-owner-receipt]");
        await page.goto("/c");
        await says("以后叫我老周。回答先给结论。", { name: "老周", preferences: ["回答先给结论"] });
        await expect(receipts).toHaveText(/已照你的原话记进个人档案：称呼「老周」、「回答先给结论」。/);
        const talk = page.url();

        await page.goto("/settings?section=profile");
        await expect(page.getByLabel("我的称呼")).toHaveValue("老周");
        await expect(page.getByText("也可以在对话里直接说")).toBeVisible();
        await page.getByLabel("协作与节奏", { exact: true }).fill("回答先给结论\n用中文");
        await btn(page, "保存设置").click();
        await expect(page.getByRole("status")).toContainText("已保存");

        await page.goto(talk);
        await says("别叫我老周了，叫周工。说话可以稍微详细一点", { name: "周工", preferences: ["说话可以稍微详细一点"], replaces: ["回答先给结论"] });
        await expect(receipts.last()).toHaveText(/称呼「周工」、「说话可以稍微详细一点」。从个人档案里拿掉了「回答先给结论」。/);
        await capture(page, "profile-said");

        await page.goto("/settings?section=profile");
        await expect(page.getByLabel("我的称呼")).toHaveValue("周工");
        await expect(page.getByLabel("协作与节奏", { exact: true })).toHaveValue("用中文\n说话可以稍微详细一点");
        await capture(page, "profile-page");
        await page.getByText("以前的版本").click();
        await btn(page, "退回这一版").first().click();
        await expect(page.getByLabel("我的称呼")).toHaveValue("老周");
        await expect(page.getByLabel("协作与节奏", { exact: true })).toHaveValue("回答先给结论\n用中文");
      });
    });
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
      await importer(page);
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
      await importer(page);
      await expect(
        page.getByRole("switch", { name: "自动导入新仓库" }),
      ).toBeChecked();
      await page.getByText("自动导入新仓库", { exact: true }).click();
      await expect(page.getByText(/已停止自动导入/)).toBeVisible();
      await page.reload();
      await importer(page);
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
