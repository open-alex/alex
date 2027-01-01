import { test, expect, capture, visit } from "./fixture.js";
import { back, inGroup, itemRow, openedItem, part, view } from "./items.js";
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
      await visit(page, "事项");
      await expect(
        page.getByRole("tablist", { name: "事项的视图" }).getByRole("tab", { name: /^要你处理/ }),
      ).toHaveAttribute("aria-selected", "true", { timeout: 3000 });
      await expect(page.getByText("飞书摘要")).toHaveCount(0);
      await capture(page, "work-overview");
      // 自己新建的，还没开始也在全部里；怎么推进的写在它自己那一页。
      await view(page, "全部");
      await expect(inGroup(page, "todo")).toHaveCount(3);
      const search = page.getByRole("searchbox", { name: "搜标题、编号、成果或原话" });
      await search.fill("发布");
      const result = itemRow(page);
      await expect(result).toHaveCount(1);
      const id = await result.getAttribute("data-item");
      await capture(page, "work-list");
      await result.getByRole("button").click();
      await expect(openedItem(page)).toHaveAttribute("data-item-page", id);
      await expect(openedItem(page)).toHaveAttribute("data-state", "todo");
      await expect(
        page.getByRole("heading", { name: "核对发布版本" }),
      ).toBeVisible();
      await expect((await part(page, "对话与来源")).locator("[data-work-code]")).toHaveText("#" + id.slice(-7).toUpperCase());
      await capture(page, "work-detail");
      if (width < 768) await back(page);
      await expect(search).toHaveValue("发布");
      await expect(result).toHaveCount(1);
    },
  );
