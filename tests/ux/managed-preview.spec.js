import { readFileSync, existsSync } from "node:fs";
import { test, expect, capture } from "./fixture.js";

const snapshot = new URL("./managed.html", import.meta.url);
const body = readFileSync(
  existsSync(snapshot)
    ? snapshot
    : new URL("../../docs/design/prototypes/managed.html", import.meta.url),
  "utf8",
);
const btn = (p, name) => p.getByRole("button", { name, exact: true });
const click = (p, name) => btn(p, name).click();
for (const width of [390, 1440]) {
  test.describe(width + "px 记忆与能力预览", () => {
    test.use({ viewport: { width, height: width === 390 ? 844 : 900 } });
    test.beforeEach(async ({ page, request, baseURL }) => {
      const res = await request.post(baseURL + "/api/v1/previews", {
        data: { title: "A0", content_type: "text/html; charset=utf-8", body },
      });
      expect(res.status()).toBe(201);
      const path = (await res.json()).url;
      const response = await page.goto(path);
      expect(response.headers()["content-security-policy"]).toContain(
        "sandbox allow-scripts",
      );
      await expect(page.getByRole("heading", { name: "知识库" })).toBeVisible();
    });
    async function nav(page, name) {
      if (width === 390) await click(page, "菜单");
      await page
        .getByRole("navigation")
        .getByRole("button", { name, exact: true })
        .click();
      await expect(
        page.getByRole("heading", { name, exact: true }),
      ).toBeVisible();
      await expectNoOverflow(page);
    }
    async function expectNoOverflow(page) {
      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth - innerWidth,
        ),
      ).toBeLessThanOrEqual(1);
    }
    test("查看来源、纠正、重建、忘记和撤销，核验本人身份与群聊边界", async ({
      page,
    }) => {
      await capture(page, "knowledge");
      await page.getByRole("button", { name: /团队例会时间/ }).click();
      await click(page, "查看来源");
      await expect(page.getByRole("dialog")).toContainText("每周五");
      await click(page, "关闭");
      await click(page, "纠正");
      await page
        .getByRole("textbox", { name: "内容", exact: true })
        .fill("每周一开会");
      await click(page, "保存纠正");
      await expect(page.locator(".bodytext")).toHaveText("每周一开会");
      await expect(page.locator(".timeline")).toContainText("已替代");
      await click(page, "模拟重建索引");
      await expect(page.getByRole("dialog")).not.toContainText("每周五");
      await expect(page.getByRole("dialog")).toContainText("每周一开会");
      await click(page, "关闭");
      await click(page, "忘记");
      await click(page, "确认忘记");
      await click(page, "撤销忘记");
      await expect(page.locator(".bodytext")).toHaveText("每周一开会");
      await nav(page, "维护记录");
      await expect(
        page.getByText("已撤销忘记", { exact: true }).first(),
      ).toBeVisible();
      await nav(page, "个人档案");
      await expect(page.locator(".box")).toContainText("尚未设置");
      await page.getByLabel("我的称呼").fill("小林");
      await page.getByLabel(/绑定飞书本人私聊/).check();
      await click(page, "保存档案");
      await expect(page.locator(".box")).toContainText("小林");
      await click(page, "飞书群聊");
      await expect(page.locator(".box")).not.toContainText("小林");
      await click(page, "查看执行详情");
      await expect(page.getByText("0 / 0 / 0")).toBeVisible();
      await expectNoOverflow(page);
      await capture(page, "identity-scope");
    });
    test("指令导入回滚、能力草稿与撤权、节点版本差异和重新同步", async ({
      page,
    }) => {
      await nav(page, "全局指令");
      await click(page, "从 Markdown 导入");
      await click(page, "加入编辑区");
      await click(page, "预览变更");
      await click(page, "发布新版本");
      await click(page, "回滚到此版本");
      await click(page, "发布新版本");
      await expect(page.getByLabel("Markdown 原文")).not.toHaveValue(
        /附验证证据/,
      );
      await nav(page, "能力管理");
      await click(page, "从已有环境导入");
      await capture(page, "import");
      await click(page, "预览差异");
      await click(page, "保存草稿");
      await expect(
        page.getByRole("button", { name: /知识检索.*草稿/ }),
      ).toBeVisible();
      await click(page, "审核并启用");
      await click(page, "确认启用");
      await nav(page, "身份与授权");
      await expect(page.getByText("知识检索", { exact: true })).toBeVisible();
      await click(page, "群聊助理");
      await expect(page.getByText("知识检索", { exact: true })).toHaveCount(0);
      await nav(page, "能力管理");
      await click(page, "撤销授权");
      await click(page, "确认撤销");
      await click(page, "查看节点环境");
      await expect(page.locator(".grid section:last-child")).not.toContainText(
        "知识检索",
      );
      await click(page, "模拟开发机版本不符");
      await expect(page.getByText("版本不符，停止派发")).toBeVisible();
      await click(page, "重新同步开发机");
      await expect(page.getByText("一致", { exact: true })).toHaveCount(4);
      await expectNoOverflow(page);
      await capture(page, "node");
    });
  });
}
