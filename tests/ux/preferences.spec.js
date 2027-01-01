import {handedOver, settingsSection} from "./fixture.js";
import { test, expect, capture, visit } from "./fixture.js";
import { decider, useDecider } from "./decider.js";
import { body, list, more, note, open, record, source } from "./knowledge.js";

const button = (page, name) => page.getByRole("button", { name, exact: true });
const click = (page, name) => button(page, name).click();
const share = (page) => page.getByRole("switch", { name: "对我生效" });
const check = async (page) => { await source(page, "日常检查"); await click(page, "立即检查"); await expect(page.locator(".toast")).toContainText("检查完了"); };
const limit = async (page, name) => { await page.getByRole("combobox", { name: "识别长期偏好" }).click(); await page.getByRole("option", { name }).click(); };
// 候选在「待你确认」里。手机上先点开。
const candidate = async (page) => {
  await list(page, "待你确认");
  const row = page.locator("main [data-wish=profile]");
  if (page.viewportSize().width < 768) await row.getByRole("button").first().click();
};
const mine = (page) => page.locator("[data-profile]");

for (const width of [390, 1440]) {
  test(
    width + "px 从知识库核对偏好、延后、驳回、改写和撤销，不擅自开启共用",
    async ({ page, request }) => {
      await page.setViewportSize({ width, height: 860 });
      await page.goto("/");
      await visit(page, "知识库");
      await note(page, "沟通偏好", "结论在前");
      await source(page, "日常检查");
      await expect(page.getByText("要先在设置的「分类器」里加一个本机地址。")).toBeVisible();
      await expect(page.getByRole("combobox", { name: "识别长期偏好" })).toBeDisabled();
      // 标题像不像偏好不算数，要模型看过内容才列出来。
      await check(page);
      await expect(page.locator("[data-report]").first()).toContainText("检查 1 条");
      await list(page, "待你确认");
      await expect(page.locator("[data-wish]")).toHaveCount(0);
      const service = await decider({}, undefined, {}, {}, ["结论在前", "先给结论，末尾列出依据"]);
      try {
        await useDecider(request, service);
        await page.reload();
        await source(page, "日常检查");
        await limit(page, "每天最多 3 次");
        await expect(page.getByRole("combobox", { name: "识别长期偏好" })).toContainText("每天最多 3 次");
        await check(page);
        await candidate(page);
        await expect(body(page)).toHaveText("结论在前");
        await click(page, "延后七天");
        await expect(page.getByText("没有要你确认的")).toBeVisible();
        await open(page, /沟通偏好/);
        await expect(mine(page)).toContainText("已延后至");
        await mine(page).getByRole("button", { name: "驳回" }).click();
        await page.reload();
        await expect(mine(page)).toContainText("已驳回，原记忆还在");
        await click(page, "纠正");
        await page
          .getByRole("textbox", { name: "内容" })
          .fill("先给结论，末尾列出依据");
        await click(page, "保存纠正");
        await expect(page.locator(".toast")).toContainText("已纠正");
        await check(page);
        await candidate(page);
        await click(record(page), "确认加入画像");
        await expect(page.getByText("没有要你确认的")).toBeVisible();
        await open(page, /沟通偏好/);
        await expect(page.locator("[data-profile=accept]")).toBeVisible();
        // 名单重新算过，已经采纳的还在。
        await source(page, "日常检查");
        await limit(page, "不识别");
        await expect(page.getByRole("combobox", { name: "识别长期偏好" })).toContainText("不识别");
        await check(page);
        await page.reload();
        await open(page, /沟通偏好/);
        await expect(mine(page).getByRole("button", { name: "移出" })).toBeVisible();
        await capture(page, "confirmed-preference");
      } finally { service.close(); }
      await page.goto("/settings?section=profile");
      await settingsSection(page,"scope","使用范围");
      await expect(share(page)).not.toBeChecked();
      await settingsSection(page,"profile","个人档案");
      await expect(page.getByLabel("协作与节奏", { exact: true })).toHaveValue(
        "",
      );
      await settingsSection(page, "scope", "使用范围");
      await page.getByRole("link", { name: "去知识库" }).click();
      await open(page, /沟通偏好/);
      await mine(page).getByRole("button", { name: "移出" }).click();
      await expect(mine(page)).toContainText("已移出，原记忆还在");
      await expect(mine(page).getByRole("button", { name: "确认加入" })).toBeVisible();
    },
  );
}

test.describe("从域名进来", () => {
  test.use({ entry: "domain" });
  test("自己把一条记忆放进画像，下一轮就带上，重新检查后还在，移出后不再带", async ({ page }) => {
    const ask = async () => {
      await page.goto("/c");
      await page.locator("main .composer-editor [role=textbox]").fill("今天做什么？[FAKE:NOTE]");
      await click(page, "发送消息");
      const heard = handedOver(page);
      await expect(heard).toBeVisible();
      return heard;
    };
    await page.goto("/knowledge");
    await note(page, "写东西的习惯", "周报先写结论");
    await more(page, "放进我的画像");
    await expect(mine(page)).toContainText("个人档案关着");
    await capture(page, "note-in-profile");
    await page.getByRole("link", { name: "去打开", exact: true }).click();
    await page.getByText("对我生效", { exact: true }).click();
    await click(page, "保存设置");
    await expect(page.getByRole("status")).toContainText("下轮生效");
    await expect(await ask()).toContainText("周报先写结论");
    await page.goto("/knowledge");
    await check(page);
    await expect(page.locator("[data-report]").first()).toBeVisible();
    await open(page, "写东西的习惯");
    await page.reload();
    await expect(page.locator("[data-profile=accept]")).toContainText("已确认，下次复核");
    await expect(page.getByText(/个人档案关着/)).toHaveCount(0);
    await expect(await ask()).toContainText("周报先写结论");
    await page.goto("/knowledge");
    await open(page, "写东西的习惯");
    await more(page, "移出我的画像");
    await expect(mine(page)).toContainText("已移出");
    await expect(await ask()).not.toContainText("周报先写结论");
  });
});
