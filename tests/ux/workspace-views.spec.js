import { test, expect, capture } from "./fixture.js";
for (const width of [390, 1440])
  test(
    width + "px 事项概览、筛选和详情共享标识与状态，未配置渠道也能工作",
    async ({ page, request }) => {
      await page.setViewportSize({ width, height: 920 });
      for (const title of ["检查移动端回复", "核对发布版本", "更新项目手册"]) {
        const r = await request.post("/api/v1/missions", {
          headers: { "X-Alex-Web": "1" },
          data: { title, goal: title },
        });
        expect(r.ok()).toBeTruthy();
      }
      await page.goto("/");
      await page.getByRole("link", { name: "事项", exact: true }).click();
      await expect(
        page.getByRole("link", { name: "进度概览", exact: true }),
      ).toHaveAttribute("aria-current", "page", { timeout: 3000 });
      await expect(page.getByText("飞书摘要")).toHaveCount(0);
      await capture(page, "work-overview");
      // 自己新建的，还没开始也在全部事项里；怎么推进的另有一份记录。
      await page
        .getByRole("link", { name: /全部事项/ })
        .first()
        .click();
      await expect(page.locator('[data-result-group="idle"] [data-result]')).toHaveCount(3);
      await page.getByRole("link", { name: "自动推进和等待的记录" }).click();
      await page.getByRole("searchbox", { name: "搜索事项" }).fill("发布");
      const result = page.locator("[data-mission-row]");
      await expect(result).toHaveCount(1);
      const code = await result.locator("code").innerText();
      await capture(page, "work-list");
      await result.click();
      await expect(page.locator("main")).toContainText(code);
      await expect(
        page.getByRole("heading", { name: "核对发布版本" }),
      ).toBeVisible();
      await capture(page, "work-detail");
      await page.getByRole("link", { name: "推进记录" }).click();
      await expect(
        page.getByRole("searchbox", { name: "搜索事项" }),
      ).toHaveValue("发布");
    },
  );
