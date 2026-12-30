import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { test, expect, capture } from "./fixture.js";
import { openTree, tree } from "./sidebar.js";

// 从一个项目里新开对话：没有代码目录的项目也行，和别的项目共用目录的也归得对。从域名进。
test.use({ entry: "domain" });
const web = { "X-Alex-Web": "1" };
const make = async (request, name, folders) => {
  const res = await request.post("/api/v1/projects", { headers: web, data: { name, folders } });
  expect(res.ok(), await res.text()).toBeTruthy();
  return (await res.json()).id;
};
const listed = async (request) => Object.fromEntries((await (await request.get("/api/v1/threads", { headers: web })).json()).threads.map((th) => [th.Title, th.project?.name ?? ""]));

for (const width of [1440, 390])
  test(`${width}px 没有目录的项目里也能新开，共用目录的归到点的那个，去掉就不归`, async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 844 });
    const [node] = (await (await request.get("/api/v1/nodes")).json()).nodes, path = join(hubHome, "Work");
    await mkdir(path, { recursive: true });
    const redis = await make(request, "缓存管控", []);
    await make(request, "日常工作", [{ node_id: node.ID, path }]);
    const oncall = await make(request, "值班", [{ node_id: node.ID, path }]);
    const begun = async (filed_in, prompt) => expect((await request.post("/api/v1/chat/send", { headers: web, data: { prompt, harness: "fake", filed_in } })).ok()).toBeTruthy();
    const composer = page.locator("main textarea:visible").first();
    const say = async (words) => {
      await composer.fill(words);
      await page.locator("main").getByRole("button", { name: "发送消息", exact: true }).click();
      await expect(page).toHaveURL(/\/c\/thr_/);
    };

    // 还没有对话的项目左栏里没有，从项目页开。
    await page.goto("/projects/" + redis);
    await page.locator("main").getByRole("button", { name: "在项目中对话", exact: true }).click();
    await expect(page).toHaveURL(/\/c$/);
    await expect(composer).toBeFocused();
    await expect(page.locator("main .dock")).toContainText("缓存管控");
    await say("看看容量");
    await expect.poll(() => listed(request)).toMatchObject({ 看看容量: "缓存管控" });

    // 左栏里那一行的选单，和加号是同一件事。
    await begun(oncall, "昨晚的告警");
    await page.goto("/progress");
    await openTree(page);
    await page.getByRole("group", { name: "按状态筛选" }).getByRole("button", { name: "全部", exact: true }).click();
    const row = tree(page).getByRole("treeitem", { name: /^值班，/ });
    await row.click({ button: "right" });
    await capture(page, "project-menu");
    await page.getByRole("menuitem", { name: "新建对话", exact: true }).click();
    await expect(page).toHaveURL(/\/c$/);
    await expect(page.locator("main .dock")).toContainText("值班 · Work");
    await capture(page, "begin-in-project");
    await say("今天的工单");
    await expect.poll(() => listed(request)).toMatchObject({ 今天的工单: "值班" });

    // 不归了。
    await page.goto("/projects/" + redis);
    await page.locator("main").getByRole("button", { name: "在项目中对话", exact: true }).click();
    await expect(page.locator("main .dock")).toContainText("缓存管控");
    if (width > 768) {
      await page.locator("main [data-workdir-trigger]").click();
      await page.getByRole("radio", { name: /新对话归到「缓存管控」/ }).click();
    } else await page.locator("[data-chosen=proj] button").click();
    await expect(page.locator("main .dock")).not.toContainText("缓存管控");
    await say("随便问问");
    await expect.poll(() => listed(request)).toMatchObject({ 随便问问: "" });
  });
