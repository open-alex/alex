import { test, expect, capture } from "./fixture.js";
import { execFileSync } from "node:child_process";
import { join } from "node:path";
import { writeFile } from "node:fs/promises";
for (const width of [390, 1440]) {
  test(
    width + "px 远端归并、同名区分和多仓库关联项目",
    async ({ page, hubHome, request }) => {
      await page.setViewportSize({ width, height: 880 });
      for (const [folder, origin] of [
        ["one/ui", "git@github.com:acme/ui.git"],
        ["two/copy", "https://github.com/acme/ui"],
        ["three/ui", "https://github.com/other/ui.git"],
        ["four/local", ""],
      ]) {
        const dir = join(hubHome, folder);
        execFileSync("git", ["init", "-q", "-b", "main", dir]);
        if (origin)
          execFileSync("git", ["-C", dir, "remote", "add", "origin", origin]);
        await writeFile(join(dir, "go.mod"), "module example.invalid/demo\n");
      }
      await page.goto("/");
      if (width === 390)
        await page.getByRole("button", { name: "更多页面" }).click();
      await page.getByRole("link", { name: "项目", exact: true }).click();
      const click = (name) =>
        page.getByRole("button", { name, exact: true }).click();
      await click("查看仓库清单");
      await click("汇总所选节点");
      await expect(page.getByText(/3 个仓库 · 4 个工作目录/)).toBeVisible();
      const a = page
        .locator("article")
        .filter({ hasText: "github.com/acme/ui" });
      await expect(a).toContainText("2 个目录");
      await expect(a).toContainText("main");
      await expect(a).toContainText("Go");
      await a.getByRole("checkbox").check();
      await page
        .locator("article")
        .filter({ hasText: "github.com/other/ui" })
        .getByRole("checkbox")
        .check();
      await page.getByLabel("新项目名称", { exact: true }).fill("研发工作");
      await capture(page, "map");
      await click("关联 2 个仓库");
      await expect(page.getByText("已关联到项目，未开启托管。")).toBeVisible();
      const list = await (
        await request.get("/api/v1/projects", {
          headers: { "X-Alex-Web": "1" },
        })
      ).json();
      expect(list).toHaveLength(1);
      expect(list[0].folders).toHaveLength(3);
      await page.goto("/projects");
      await click("查看仓库清单");
      await expect(page.getByText(/3 个仓库 · 4 个工作目录/)).toBeVisible();
      await expect(
        await page
          .locator("main")
          .evaluate((m) => m.scrollWidth - m.clientWidth),
      ).toBeLessThanOrEqual(1);
    },
  );
}
