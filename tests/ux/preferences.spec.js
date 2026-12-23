import {settingsSection} from "./fixture.js";
import { test, expect, capture } from "./fixture.js";
import { decider, useDecider } from "./decider.js";

const button = (page, name) => page.getByRole("button", { name, exact: true });
const click = (page, name) => button(page, name).click();
const open = (page) => page.getByText("维护记录", { exact: true }).click();
const share = (page) => page.getByRole("switch", { name: "在本人网页共用档案" });
async function note(page, title, content) {
  await click(page, "新建页面");
  await page.getByRole("textbox", { name: "标题" }).fill(title);
  await page.getByRole("textbox", { name: "知识内容" }).fill(content);
  await click(page, "保存记忆");
  await expect(page.getByRole("status")).toContainText("记忆已保存");
}

for (const width of [390, 1440]) {
  test(
    width + "px 从知识库核对偏好、延后、驳回、改写和撤销，不擅自开启共用",
    async ({ page, request }) => {
      await page.setViewportSize({ width, height: 860 });
      await page.goto("/");
      if (width === 390) await click(page, "更多页面");
      await page.getByRole("link", { name: "知识库", exact: true }).click();
      await note(page, "沟通偏好", "结论在前");
      await open(page);
      await page.getByText("偏好识别 · 已关闭").click();
      await expect(
        page.getByText(/请先在「模型」页的分类器里加一个本机地址/),
      ).toBeVisible();
      await expect(button(page, "每天最多 1 次")).toHaveCount(0);
      // 标题像不像偏好不算数，要模型看过内容才列出来。
      await click(page, "立即检查");
      await expect(page.getByText(/^检查 1 条/)).toBeVisible();
      await expect(page.getByText("画像候选")).toHaveCount(0);
      const service = await decider({}, undefined, {}, ["结论在前", "先给结论，末尾列出依据"]);
      try {
        await useDecider(request, service);
        await page.reload();
        await open(page);
        await page.getByText("偏好识别 · 已关闭").click();
        await click(page, "每天最多 3 次");
        await expect(page.getByText("偏好识别 · 每天最多 3 次")).toBeVisible();
        await click(page, "立即检查");
        await click(page, "延后七天");
        await expect(page.getByText(/已延后至/)).toBeVisible();
        await click(page, "驳回候选");
        await page.reload();
        await open(page);
        await expect(page.getByText("已驳回，原记忆保留")).toBeVisible();
        await click(page, "改写原记忆");
        await page
          .getByRole("textbox", { name: "知识内容" })
          .fill("先给结论，末尾列出依据");
        await click(page, "保存纠正");
        await expect(page.getByRole("status")).toContainText("已纠正");
        await click(page, "立即检查");
        await click(page, "确认加入画像");
        await expect(page.getByText(/已确认，下次复核/)).toBeVisible();
        // 名单重新算过，已经采纳的还在。
        await page.getByText("偏好识别 · 每天最多 3 次").click();
        await click(page, "停止识别");
        await click(page, "立即检查");
        await page.reload();
        await open(page);
        await expect(button(page, "撤销画像引用")).toBeVisible();
        await capture(page, "confirmed-preference");
      } finally { service.close(); }
      await page.goto("/settings");
      await settingsSection(page,"scope","使用范围");
      await expect(share(page)).not.toBeChecked();
      await settingsSection(page,"profile","个人档案");
      await expect(page.getByLabel("沟通偏好", { exact: true })).toHaveValue(
        "",
      );
      await page.getByText("本人自述来源").click();
      await page.getByRole("link", { name: "管理知识库中的偏好候选" }).click();
      await open(page);
      await click(page, "撤销画像引用");
      await expect(button(page, "确认加入画像")).toBeVisible();
    },
  );
}

test.describe("从域名进来", () => {
  test.use({ entry: "domain" });
  test("自己把一条记忆放进画像，下一轮就带上，重新检查后还在，移出后不再带", async ({ page }) => {
    const ask = async () => {
      await page.goto("/c");
      await page.locator("main textarea").fill("今天做什么？[FAKE:NOTE]");
      await click(page, "发送消息");
      const heard = page.getByText(/^带来的记录：/);
      await expect(heard).toBeVisible();
      return heard;
    };
    await page.goto("/knowledge");
    await note(page, "写东西的习惯", "周报先写结论");
    await click(page, "放进我的画像");
    await expect(page.getByText(/还没有共用档案/)).toBeVisible();
    await capture(page, "note-in-profile");
    await page.getByRole("link", { name: "打开共用", exact: true }).click();
    await page.getByText("在本人网页共用档案", { exact: true }).click();
    await click(page, "保存设置");
    await expect(page.getByRole("status")).toContainText("下轮生效");
    await expect(await ask()).toContainText("周报先写结论");
    await page.goto("/knowledge");
    await open(page);
    await click(page, "立即检查");
    await expect(page.getByText(/增量检查|重建核对通过/).first()).toBeVisible();
    await page.reload();
    await expect(button(page, "移出我的画像")).toBeVisible();
    await expect(page.getByText(/还没有共用档案/)).toHaveCount(0);
    await expect(await ask()).toContainText("周报先写结论");
    await page.goto("/knowledge");
    await click(page, "移出我的画像");
    await expect(button(page, "放进我的画像")).toBeVisible();
    await expect(await ask()).not.toContainText("周报先写结论");
  });
});
