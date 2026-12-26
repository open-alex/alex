import { test, expect, capture } from "./fixture.js";

// 原型没有画的那些页，只换外框、字体和颜色：顶上一条，左边是它在菜单上的图标和名字，右边是这一页能做的。
const HEADS = [["/progress", "事项"], ["/projects", "项目"], ["/automations", "自动化与渠道"], ["/repositories", "仓库"], ["/nodes", "设备"], ["/knowledge", "知识库"], ["/settings", "设置"], ["/channels", "渠道"], ["/profiles", "Profile"], ["/models", "模型与执行器"], ["/telemetry", "可观测与用量"]];

for (const [width, theme] of [[1440, "light"], [1066, "dark"], [390, "light"]])
  test.describe(`域名入口 ${width} ${theme}`, () => {
    test.use({ entry: "domain", viewport: { width, height: 900 }, colorScheme: theme });

    test("每一页顶上是同一条，一样高、一样的字，收在设置里的能回设置", async ({ page }) => {
      test.setTimeout(60_000);
      for (const [path, name] of HEADS) {
        await page.goto(path);
        const head = page.locator("main .page-head"), title = head.getByRole("heading", { level: 1 });
        await expect(title, path).toHaveText(name);
        await expect(page.getByRole("heading", { level: 1 }), path + " 只有一个大标题").toHaveCount(1);
        const { height } = await head.boundingBox();
        expect(height, path).toBe(width === 390 ? 52 : 48);
        expect(await title.evaluate((el) => getComputedStyle(el).fontSize), path).toBe(width === 390 ? "17px" : "15px");
        await expect(head.getByRole("link", { name: "设置", exact: true }), path).toHaveCount(["/channels", "/profiles", "/models", "/telemetry"].includes(path) ? 1 : 0);
        expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth), path + " 横着多出来").toBeLessThanOrEqual(0);
        await capture(page, "page" + path.replace("/", "-"));
      }
    });
  });
