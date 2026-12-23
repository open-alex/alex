import {settingsSection} from "./fixture.js";
import { test, expect, capture } from "./fixture.js";
for (const width of [390, 1440]) {
  test(
    width + "px 从知识库核对偏好、延后、驳回、改写和撤销，不擅自开启共用",
    async ({ page }) => {
      await page.setViewportSize({ width, height: 860 });
      const button = (name) => page.getByRole("button", { name, exact: true });
      const click = (name) => button(name).click();
      const open = () => page.getByText("维护记录", { exact: true }).click();
      await page.goto("/");
      if (width === 390) await click("更多页面");
      await page.getByRole("link", { name: "知识库", exact: true }).click();
      await click("新建页面");
      await page.getByRole("textbox", { name: "标题" }).fill("沟通偏好");
      await page.getByRole("textbox", { name: "知识内容" }).fill("结论在前");
      await click("保存记忆");
      await expect(page.getByRole("status")).toContainText("记忆已保存");
      await open();
      await page.getByText("偏好识别预算 · 已关闭").click();
      await expect(
        page.getByText(/请先在「模型」页的分类器里加一个本机地址/),
      ).toBeVisible();
      await expect(button("授权每天 1 次")).toHaveCount(0);
      await click("立即巡检");
      await click("延后七天");
      await expect(page.getByText(/已延后至/)).toBeVisible();
      await click("驳回候选");
      await page.reload();
      await open();
      await expect(page.getByText("已驳回，原记忆保留")).toBeVisible();
      await click("改写原记忆");
      await page
        .getByRole("textbox", { name: "知识内容" })
        .fill("先给结论，末尾列出依据");
      await click("保存纠正");
      await expect(page.getByRole("status")).toContainText("已纠正");
      await click("立即巡检");
      await click("确认加入画像");
      await expect(page.getByText(/已确认，下次复核/)).toBeVisible();
      await page.reload();
      await open();
      await expect(button("撤销画像引用")).toBeVisible();
      await capture(page, "confirmed-preference");
      await page.goto("/settings");
      await settingsSection(page,"scope","使用范围");
      await expect(
        page.getByRole("switch", { name: "在本人网页共用档案" }),
      ).not.toBeChecked();
      await settingsSection(page,"profile","个人档案");
      await expect(page.getByLabel("沟通偏好", { exact: true })).toHaveValue(
        "",
      );
      await click("来源与更新记录");
      await page.getByRole("link", { name: "管理知识库中的偏好候选" }).click();
      await open();
      await click("撤销画像引用");
      await expect(button("确认加入画像")).toBeVisible();
    },
  );
}
