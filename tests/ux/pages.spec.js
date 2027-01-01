import { test, expect, capture } from "./fixture.js";

// 原型没有画的那些页，只换外框、字体和颜色：顶上一条，左边是它在菜单上的图标和名字，右边是这一页能做的。
<<<<<<< HEAD
const HEADS = [["/missions", "事项"], ["/progress", "全部进度"], ["/projects", "项目"], ["/repositories", "仓库"], ["/results", "成果"], ["/nodes", "设备"], ["/knowledge", "知识库"], ["/channels", "渠道"], ["/profiles", "机器人档案"]];
=======
const HEADS = [["/missions", "事项"], ["/progress", "全部进度"], ["/repositories", "仓库"], ["/results", "成果"], ["/nodes", "设备"], ["/channels", "渠道"], ["/profiles", "机器人档案"], ["/models", "模型与执行器"]];
>>>>>>> feat/ui-v6

for (const [width, theme] of [[1440, "light"], [1066, "dark"], [390, "light"]])
  test.describe(`域名入口 ${width} ${theme}`, () => {
    test.use({ entry: "domain", viewport: { width, height: 900 }, colorScheme: theme });

    test("通用页标题对齐，设备页标题可切换视图，收在设置里的能回设置", async ({ page }) => {
      test.setTimeout(60_000);
      const marks = []; // 最左边那个图标在哪儿
      for (const [path, name] of HEADS) {
        await page.goto(path);
        const head = page.locator("main .page-head"), title = head.getByRole("heading", { level: 1 });
        await expect(title, path).toHaveText(name);
        await expect(page.getByRole("heading", { level: 1 }), path + " 只有一个大标题").toHaveCount(1);
        if (path === "/nodes") {
          const views = head.getByRole("navigation", { name: "设备视图" });
          await expect(views.getByRole("link", { name })).toHaveAttribute("aria-current", "page");
          await expect(views.getByRole("link", { name: "仓库" })).toBeInViewport();
          await expect(head.getByRole("button", { name: "配对设备" })).toBeInViewport();
        } else {
          const mark = await head.locator("svg").first().boundingBox();
<<<<<<< HEAD
          const preferences = ["/missions", "/progress", "/channels", "/projects", "/repositories", "/results", "/knowledge"].includes(path);
=======
          const preferences = ["/missions", "/progress", "/models", "/channels", "/repositories", "/results"].includes(path);
>>>>>>> feat/ui-v6
          const { height, y } = await head.boundingBox();
          marks.push({ path, x: mark.x, y: mark.y + mark.height / 2 - (y + height / 2) });
          expect(height, path).toBe(preferences ? 56 : width === 390 ? 52 : 48);
          expect(await title.evaluate((el) => getComputedStyle(el).fontSize), path).toBe(preferences || width === 390 ? "17px" : "15px");
        }
        await expect(head.getByRole("link", { name: "设置", exact: true }), path).toHaveCount(["/channels", "/profiles"].includes(path) ? 1 : 0);
        expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth), path + " 横着多出来").toBeLessThanOrEqual(0);
        await capture(page, "page" + path.replace("/", "-"));
      }
      // 按差多少比，不取整比：正落在半像素上的两页，取整后会差出 1。
      expect(marks.filter((m) => Math.abs(m.x - marks[0].x) > 0.5 || Math.abs(m.y - marks[0].y) > 0.5), "换一页，标题不横着跳").toEqual([]);
    });
  });

test("窗口窄的时候，设备页上执行器的名字还在一行里", async ({ page }) => {
  await page.setViewportSize({ width: 1066, height: 900 });
  await page.route(/\/api\/v1\/nodes$/, async (r) => {
    const res = await r.fetch(), body = await res.json(), nodes = body.nodes ?? body, own = nodes[0].Harnesses[0];
    nodes[0].Harnesses = ["claude"].map((Harness) => ({ ...own, Harness }));
    nodes[0].Labels = { arch: "arm64", local: "true", os: "darwin" };
    Object.assign(nodes[0], { Version: "3.0.0", Commit: "" });
    await r.fulfill({ response: res, json: body });
  });
  await page.goto("/nodes");
  const row = page.locator("main [data-node-row]").first(), label = row.getByText("Claude Code", { exact: true });
  await expect(label).toBeVisible();
  expect((await label.boundingBox()).height).toBeLessThan(26);
  expect(await label.evaluate((el) => el.scrollWidth - el.clientWidth), "执行器名称完整").toBeLessThanOrEqual(1);
  await capture(page, "marks");
  expect(await row.evaluate((el) => el.parentElement.scrollWidth - el.parentElement.clientWidth), "清单不用横着滚").toBeLessThanOrEqual(0);
});
