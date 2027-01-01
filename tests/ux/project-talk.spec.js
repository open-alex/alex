import { execFileSync } from "node:child_process";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { test, expect, capture, settledPanel, visit } from "./fixture.js";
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
    await capture(page, "no-folder-chat");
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

test("新对话有草稿时，无目录项目从总台发出，重启后仍归到原项目", async ({ page, request, site }) => {
  const id = await make(request, "项目周报", []);
  const main = page.locator("main"), input = main.locator("textarea:visible").first();
  await page.goto("/c");
  await input.fill("留在新对话的草稿");
  await input.blur();
  await visit(page, "项目");
  await main.getByRole("button", { name: "在项目中对话" }).click();
  await expect(page).toHaveURL("/");
  await expect(main.locator(".dock")).toContainText("项目周报");
  await input.fill("整理本周进展");
  const sent = page.waitForResponse("**/api/v1/intake/send");
  await main.getByRole("button", { name: "发送", exact: true }).click();
  const response = await sent;
  expect(response.ok(), await response.text()).toBeTruthy();
  expect(response.request().postDataJSON()).toMatchObject({ filed_in: id, force_new_session: true });
  const { thread_id } = await response.json();
  const link = main.locator('a[href="/c/' + thread_id + '"]');
  await page.goto("/projects/" + id);
  await expect(link).toContainText("整理本周进展");
  await site.restart();
  await page.reload();
  await expect(link).toContainText("整理本周进展");
  await settledPanel(main);
  await capture(page, "project-no-folder");
  await page.goto("/c");
  await expect(input).toHaveValue("留在新对话的草稿");
});

for (const width of [1440, 390])
  test(width + "px 两个项目共用 Git 仓库，解除关联或清掉目录都不改变对话归属", async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 844 });
    await checkSharedRepository(page, request, hubHome);
  });

async function checkSharedRepository(page, request, hubHome) {
  const path = join(hubHome, "shared");
  execFileSync("git", ["init", "-q", path]);
  const main = page.locator("main");
  const button = (name) => page.getByRole("button", { name, exact: true });
  await page.goto("/");
  await visit(page, "仓库");
  await button("扫描仓库").click();
  await button("扫描并更新清单").click();
  await expect(main.getByText("1 个仓库 · 1 个工作目录")).toBeVisible();
  const first = await make(request, "日常项目", []), second = await make(request, "值班项目", []);
  for (const id of [first, second]) {
    await page.goto("/projects/" + id);
    await button("选一个").click();
    await page.locator('[data-repository="shared"]').click();
    await button("保存关联").click();
    await expect(main.getByRole("link", { name: "看仓库" })).toBeVisible();
  }
  const send = async (text, id) => {
    await main.locator("textarea:visible").first().fill(text);
    const sent = page.waitForResponse("**/api/v1/chat/send");
    await button("发送消息").click();
    const response = await sent;
    expect(response.ok(), await response.text()).toBeTruthy();
    expect(response.request().postDataJSON().filed_in).toBe(id);
    await expect(page).toHaveURL(/\/c\/thr_/);
    const thread = page.url().split("/").at(-1);
    return { link: main.locator('a[href="/c/' + thread + '"]'), session: (await (await request.get("/api/v1/threads/" + thread)).json()).session };
  };
  await button("在项目中对话").click();
  await expect(main.locator(".dock")).toContainText("值班项目 · shared");
  const chat = await send("核对共享模块", second);
  expect(chat.session.CWD).toBe(path);
  await page.goto("/projects/" + second);
  await expect(chat.link).toBeVisible();
  await settledPanel(main);
  await capture(page, "shared-project");
  await main.getByRole("link", { name: "看仓库" }).click();
  await expect(page).toHaveURL((url) => url.pathname === "/nodes" && url.searchParams.get("view") === "repo" && !!url.searchParams.get("repo"));
  await page.reload();
  const detail = page.locator("[data-repository]"), used = (name) => detail.getByRole("button", { name, exact: true });
  await used("日常项目").click();
  await expect(page).toHaveURL("/projects/" + first);
  await page.goBack();
  const back = used("值班项目");
  await expect(back).toBeVisible();
  await capture(page, "shared-repository");
  await back.click();
  await expect(page).toHaveURL("/projects/" + second);
  await expect(chat.link).toBeVisible();
  await button("调整").click();
  await button("移除 shared").click();
  await button("保存关联").click();
  await expect(button("选一个")).toBeVisible();
  await page.reload();
  await expect(chat.link).toBeVisible();
  await page.goto("/projects/" + first);
  await expect(main.getByRole("link", { name: "看仓库" })).toBeVisible();
  await expect(main.getByText(/还没有对话/)).toBeVisible();
  await expect(chat.link).toHaveCount(0);
  await button("在项目中对话").click();
  if (page.viewportSize().width < 768) {
    await main.locator("[data-composer-add]").click();
    await page.getByRole("menuitem", { name: /^项目/ }).click();
  } else await main.locator("[data-workdir-trigger]").click();
  await page.getByRole("radio", { name: "不绑定目录" }).click();
  await expect(main.locator(".dock")).toContainText("日常项目");
  const note = await send("独立整理笔记", first);
  expect(note.session.CWD).toBe(".");
  await page.goto("/projects/" + first);
  await expect(note.link).toBeVisible();
}
