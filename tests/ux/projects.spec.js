import { test, expect, capture, go } from "./fixture.js";
import { info } from "./home.js";
import { deviceMenu } from "./node-list.js";
import { detail, part, pick, place, talkHere, talkRow, inProjects } from "./project.js";
import { mkdir, mkdtemp, readFile, realpath, rm, stat, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { execFileSync } from "node:child_process";
import { join } from "node:path";
import { instruct, more as settle, nextStep, openedItem, part as tab } from "./items.js";

const button = (page, name) => page.getByRole("button", { name, exact: true });
const link = (page, name) => page.getByRole("link", { name });
const field = (page, name) => page.getByLabel(name, { exact: true });
const choose = (page, where) => page.getByRole("dialog").getByRole("radio", { name: where, exact: true }).click();
/** 粘贴路径，打开看一眼，用它。 */
async function useFolder(page, folder) {
  await field(page, "搜仓库或粘贴路径").fill(folder);
  await field(page, "搜仓库或粘贴路径").press("Enter");
  await expect(page.locator("[data-current-path]")).toHaveText(folder);
  await button(page, "用这个目录").click();
}
async function createProject(page, folder) {
  await link(page, /^项目$/).click();
  await button(page, "新建项目").click();
  await field(page, "项目名称").fill("工作台回归");
  await choose(page, folder ? "用已有的" : "先不定");
  if (folder) await useFolder(page, folder);
  await button(page, "创建项目").click();
  await expect(page.getByRole("heading", { name: "工作台回归" })).toBeVisible();
}
test("已有对话转为项目事项，执行、验收、刷新与回到原对话", async ({
  page,
  request,
}) => {
  await page.goto("/");
  await createProject(page);
  await go(page, "/c");
  await page.locator("main .composer-editor [role=textbox]:visible").fill("讨论上线时间");
  await button(page, "发送消息").click();
  await expect(page.getByText("ack: 讨论上线时间")).toBeVisible();
  const chat = page.url();
  const messages = async () =>
    (
      await (
        await request.get("/api/v1/threads/" + chat.split("/").pop())
      ).json()
    ).messages;
  await button(await info(page), "关联事项").click();
  await button(page, "转为新事项").click();
  await field(page, "事项标题").fill("发布核对");
  await field(page, "初始目标描述").fill("完成发布回归");
  await page.getByLabel(/验收条件/).fill("构建通过\n核对结果");
  await pick(page, "所属项目", "工作台回归");
  await button(page, "创建事项").click();
  await expect(
    page.getByRole("heading", { name: "发布核对", exact: true }),
  ).toBeVisible();
  const mission = page.url();
  expect(await messages()).toHaveLength(2);
  await tab(page, "验收");
  await expect(button(page, "验收并完成")).toBeDisabled();
  await instruct(page, "核对构建状态");
  await expect(page.locator("[data-mail]").first()).toContainText("有结果");
  await tab(page, "成果");
  await expect(page.locator("[data-execution-result]")).toContainText(/ack:.*核对构建状态/s);
  await tab(page, "验收");
  expect(await messages()).toHaveLength(4);
  await page.reload();
  await field(page, "构建通过").check();
  await expect(field(page, "核对结果")).toBeEnabled();
  await field(page, "核对结果").check();
  await button(page, "验收并完成").click();
  await expect(openedItem(page)).toHaveAttribute("data-state", "done");
  await capture(page, "mission-result");
  await page.reload();
  await expect(field(page, "构建通过")).toBeChecked();
  await link(await tab(page, "对话与来源"), "打开对话").click();
  await expect(page).toHaveURL(chat);
  await link(await info(page), /^查看关联事项/).click();
  await expect(page).toHaveURL(mission);
  await settle(page, "重新打开");
  await expect(openedItem(page)).not.toHaveAttribute("data-state", "done");
  await expect((await tab(page, "进展")).getByRole("button", { name: "交代下一步" })).toBeVisible();
  await link(page, /^项目$/)
    .first()
    .click();
  await expect(detail(page).getByRole("button", { name: "发布核对" })).toBeVisible();
  await expect(talkRow(page, chat.split("/").pop())).toContainText("讨论上线时间");
  await capture(page, "project");
});

test("项目指定目录启动对话，手机入口可追到原事项", async ({
  hubHome,
  page,
  request,
}) => {
  const dir = await mkdtemp(join(hubHome, "alex-project-"));
  try {
    await page.goto("/");
    await createProject(page, dir);
    await page.reload();
    await part(page, "仓库与目录");
    await expect(place(page, dir)).toBeVisible();
    await part(page, "事项和对话");
    await button(page, "新建事项").click();
    await field(page, "事项标题").fill("目录关联");
    await field(page, "初始目标描述").fill("检查目录选择");
    await button(page, "创建事项").click();
    await button(nextStep(page), "开始执行").click();
    const run = page.getByRole("dialog", { name: "交代下一步" });
    await run.getByRole("combobox", { name: "执行目录" }).click();
    await page.getByRole("option").nth(1).click();
    await field(run, "下一步指令").fill("检查指定目录");
    await button(run, "开始执行").click();
    await tab(page, "进展");
    await expect(page.locator("[data-mail]").first()).toContainText("有结果");
    await page.setViewportSize({ width: 390, height: 844 });
    await capture(page, "mobile-mission");
    await link(await tab(page, "对话与来源"), "打开对话").click();
    await expect(page).toHaveURL(/\/c\/thr_/);
    const d = await (
      await request.get("/api/v1/threads/" + page.url().split("/").pop())
    ).json();
    expect(d.session.CWD).toBe(dir);
    await (await info(page)).getByRole("link", { name: /^查看关联事项/ }).click();
    await expect(
      page.getByRole("heading", { name: "目录关联", exact: true }),
    ).toBeVisible();
    expect(
      await page
        .locator("main")
        .evaluate((el) => el.scrollWidth - el.clientWidth),
    ).toBeLessThanOrEqual(1);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});

test("项目关联旧事项，事项绑定旧对话只归类不派发", async ({
  page,
  request,
}) => {
  await page.goto("/c");
  await page.locator("main .composer-editor [role=textbox]:visible").fill("原有讨论");
  await button(page, "发送消息").click();
  await expect(page.getByText("ack: 原有讨论")).toBeVisible();
  const chatURL = page.url();
  await link(page, "事项").click();
  await button(page, "新建事项").click();
  await field(page, "事项标题").fill("现有项目归类");
  await field(page, "初始目标描述").fill("只关联，不派发");
  await button(page, "创建事项").click();
  await expect(await tab(page, "对话与来源")).toContainText("独立事项");
  await createProject(page);
  await button(page, "关联已有事项").click();
  await pick(page, "独立事项", "现有项目归类");
  await button(page, "确认关联").click();
  await detail(page).getByRole("button", { name: "现有项目归类" }).click();
  const talks = async () => (await tab(page, "对话与来源")).getByRole("listitem").filter({ hasText: "原有讨论" });
  await button(await tab(page, "对话与来源"), "关联对话").click();
  await pick(page, "可关联对话", "原有讨论");
  await button(page, "确认关联").click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(await talks()).toHaveCount(1);
  await page.reload();
  await link(await talks(), "打开对话").click();
  await expect(page).toHaveURL(chatURL);
  const data = await (
    await request.get("/api/v1/threads/" + chatURL.split("/").pop())
  ).json();
  expect(data.messages).toHaveLength(2);
  await link(await info(page), /^查看关联事项/).click();
  await button(await tab(page, "对话与来源"), "换项目").click();
  await pick(page, "所属项目", "独立事项");
  await button(page, "保存归属").click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await page.reload();
  await expect((await tab(page, "对话与来源")).getByText("独立事项", { exact: true })).toBeVisible();
  await expect(await talks()).toBeVisible();
});

test("浏览设备目录，过滤中文空格，识别仓库并在保存时复核", async ({
  page,
  hubHome,
  request,
  outsider,
}) => {
  const root = join(hubHome, "工作 区");
  const repo = join(root, "测试仓库");
  await mkdir(repo, { recursive: true });
  await mkdir(join(root, ".隐藏目录"));
  await writeFile(join(root, "普通文件.txt"), "qa");
  execFileSync("git", ["init", "-q", repo]);
  await page.goto("/projects");
  await button(page, "新建项目").click();
  await field(page, "项目名称").fill("目录浏览测试");
  await choose(page, "用已有的");
  await button(page, "到设备上找目录").click();
  await button(page, "工作 区").click();
  await expect(button(page, "测试仓库")).toBeVisible();
  await expect(page.getByText("普通文件.txt")).toHaveCount(0);
  await expect(button(page, ".隐藏目录")).toHaveCount(0);
  await field(page, "显示隐藏目录").check();
  await expect(button(page, ".隐藏目录")).toBeVisible();
  await field(page, "筛选子目录").fill("仓库");
  await expect(button(page, ".隐藏目录")).toHaveCount(0);
  await button(page, "测试仓库").click();
  await expect(page.getByText("Git 仓库", { exact: true })).toBeVisible();
  await button(page, "上一级").click();
  await button(page, "测试仓库").click();
  await expect(page.locator("[data-current-path]")).toHaveText(repo);
  await capture(page, "pick-git");
  await button(page, "用这个目录").click();
  await expect(page.getByRole("list", { name: "已选的地方" })).toContainText(repo);
  await button(page, "创建项目").click();
  await expect(
    page.getByRole("heading", { name: "目录浏览测试" }),
  ).toBeVisible();
  await page.reload();
  await part(page, "仓库与目录");
  await expect(place(page, repo)).toContainText("Git 仓库");
  const headers = { "X-Alex-Web": "1" };
  const result = await request.get("/api/v1/projects", { headers });
  const saved = (await result.json())[0].folders[0];
  expect(saved.workdir_id).toBeTruthy();
  expect(saved.vcs).toBe("git");
  await button(page, "添加仓库或目录").click();
  const path = field(page, "搜仓库或粘贴路径");
  for (const [wrong, why] of [["~/工作 区/不存在", "目录不存在"], ["~/工作 区/普通文件.txt", "不是目录"]]) {
    await path.fill(wrong);
    await button(page, "打开 " + wrong).click();
    await expect(page.getByRole("alert")).toContainText(why);
  }
  await path.fill("~/工作 区/测试仓库");
  await path.press("Enter");
  await expect(page.locator("[data-current-path]")).toHaveText(repo);
  await button(page, "用这个目录").click();
  // 已经在这个项目里了：没有新加的，也就没有可保存的。
  await expect(page.getByRole("list", { name: "已选的地方" })).toHaveCount(0);
  await expect(button(page, "添加")).toBeDisabled();
  await button(page, "取消").click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  expect(
    (await (await request.get("/api/v1/projects", { headers })).json())[0]
      .folders[0].workdir_id,
  ).toBe(saved.workdir_id);
  expect(
    (
      await outsider.post("/api/v1/projects/browse", {
        data: { node_id: saved.node_id },
      })
    ).status(),
  ).toBe(403);
});

test("目录没放开时当场放开全部，保存后能收回，命令和外人放不开", async ({
  page,
  hubHome,
  request,
  outsider,
}) => {
  const outside = await realpath(await mkdtemp(join(tmpdir(), "alex-outside-")));
  const roots = join(hubHome, "nodes", "local", "project-roots.json");
  const listed = async () => JSON.parse(await readFile(roots, "utf8"));
  try {
    execFileSync("git", ["init", "-q", outside]);
    await page.goto("/projects");
    await button(page, "新建项目").click();
    await field(page, "项目名称").fill("目录之外");
    await choose(page, "用已有的");
    await field(page, "搜仓库或粘贴路径").fill(outside);
    await field(page, "搜仓库或粘贴路径").press("Enter");
    const browser = page.getByRole("region", { name: "浏览设备目录" });
    await expect(browser.getByRole("alert")).toContainText("超出该设备允许的目录范围");
    await button(browser, "放开全部目录").click();
    await capture(page, "open-all-directories");
    await button(browser, "先不放开").click();
    expect(await listed()).toEqual([hubHome]);
    await button(browser, "放开全部目录").click();
    await button(browser, "确认放开").click();
    await expect(browser.locator("[data-current-path]")).toHaveText(outside);
    await expect(browser.getByText("Git 仓库", { exact: true })).toBeVisible();
    expect(await listed()).toEqual([hubHome, "/"]);
    await expect(button(browser, "收回")).toHaveCount(0);
    await button(browser, "用这个目录").click();
    await button(page, "创建项目").click();
    await expect(page.getByRole("heading", { name: "目录之外" })).toBeVisible();
    await page.reload();
    await part(page, "仓库与目录");
    await expect(place(page, outside)).toBeVisible();

    const saved = (await (await request.get("/api/v1/projects", { headers: { "X-Alex-Web": "1" } })).json())[0].folders[0];
    expect(saved.vcs).toBe("git");
    await page.goto("/nodes/" + saved.node_id);
    await deviceMenu(page, "local", "可选目录");
    const open = page.getByRole("dialog", { name: "网页上可以选哪些目录" });
    await expect(open).toContainText("全部目录");
    await capture(page, "device-directories");
    await button(open, "收回").click();
    await expect(open).toContainText(hubHome);
    await expect(button(open, "放开全部目录")).toBeVisible();
    expect(await listed()).toEqual([hubHome]);
    const refused = await outsider.post("/api/v1/projects/browse", { data: { node_id: saved.node_id, everything: true } });
    expect(refused.status()).toBe(403);
    // The alex command, which any executor on the machine can run.
    const command = await request.post("/api/v1/projects/browse", { headers: { "X-Alex-Cli": "1" }, data: { node_id: saved.node_id, everything: true } });
    expect(command.status()).toBe(403);
    expect(await command.text()).toContain("只能由本人在网页上操作");
    expect(await listed()).toEqual([hubHome]);
  } finally {
    await rm(outside, { recursive: true, force: true });
  }
});

test("手机上从第二页选择目录，保存前发现路径已失效", async ({
  page,
  hubHome,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const dir = join(hubHome, "长列表");
  await mkdir(dir);
  for (let i = 0; i < 104; i++)
    await mkdir(join(dir, "demo-" + String(i).padStart(3, "0")));
  const now = Date.now();
  await page.clock.install({ time: new Date(now) });
  await page.goto("/projects");
  await button(page, "新建项目").click();
  await field(page, "项目名称").fill("目录测试");
  await choose(page, "用已有的");
  // Open and paginate before the search debounce would run. Mounting the
  // browser with an empty filter must never reset an already selected page.
  await page.clock.pauseAt(new Date(now + 60_000));
  for (const [name, next] of [["到设备上找目录", "长列表"], ["长列表", "下一页"], ["下一页", "demo-103"]]) {
    const reply = page.waitForResponse("**/api/v1/projects/browse");
    await button(page, name).click();
    await (await reply).finished();
    // TanStack Query batches notifications with a zero-delay timer.
    await expect.poll(async () => {
      await page.clock.runFor(5);
      return button(page, next).isVisible();
    }).toBe(true);
  }
  await page.clock.runFor(250);
  await page.clock.resume();
  await expect(button(page, "demo-103")).toBeVisible();
  await capture(page, "mobile-directory-second");
  await button(page, "上一页").click();
  await expect(button(page, "demo-000")).toBeVisible();
  for (const label of ["上一页", "下一页", "用这个目录"]) {
    await expect(button(page, label)).toBeInViewport({ ratio: 1 });
  }
  await capture(page, "mobile-directory-first");
  await button(page, "下一页").click();
  await button(page, "demo-103").click();
  await expect(page.locator("[data-current-path]")).toHaveText(
    join(dir, "demo-103"),
  );
  const dialog = page.getByRole("dialog");
  expect(
    await dialog.evaluate((el) => el.scrollWidth - el.clientWidth),
  ).toBeLessThanOrEqual(1);
  await capture(page, "mobile-directory");
  await button(page, "用这个目录").click();
  await rm(join(dir, "demo-103"), { recursive: true });
  await button(page, "创建项目").click();
  await expect(page.getByRole("alert")).toContainText("目录不存在");
  await expect(field(page, "项目名称")).toHaveValue("目录测试");
});

for (const width of [1440, 390])
  test(width + "px 新建项目时一起建目录：跟着名字叫，在那里开对话；重名先问，没存成不留空目录", async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 900 });
    const all = async () => (await request.get("/api/v1/projects", { headers: { "X-Alex-Web": "1" } })).json();
    const there = (path) => stat(path).then(() => true, () => false);
    await page.goto("/projects");
    await button(page, "新建项目").click();
    const dialog = page.getByRole("dialog"), make = button(dialog, "建目录并创建项目");
    await expect(make).toBeDisabled();
    await field(page, "项目名称").fill("个人学习");
    const path = join(hubHome, "Alex", "个人学习");
    await expect(dialog.locator("[data-new-directory]")).toHaveText(path);
    await expect(dialog.getByText("扫描设备")).toHaveCount(0);
    await capture(page, "new-project");
    expect(await dialog.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    expect(await there(path), "点创建之前不动磁盘").toBe(false);
    await make.click();
    await expect(page.getByRole("heading", { name: "个人学习", exact: true })).toBeVisible();
    expect((await stat(path)).isDirectory()).toBe(true);
    await part(page, "仓库与目录");
    await expect(place(page, path)).toBeVisible();
    await capture(page, "project-with-directory");
    await talkHere(page);
    await expect(page.locator("main .composer-editor [role=textbox]:visible").first()).toBeFocused();
    if (width === 1440) await expect(page.locator("main").getByRole("button", { name: /个人学习/ })).toBeVisible();

    // 项目重名：没存成，也没留下目录。
    await page.goto("/projects");
    await button(page, "新建项目").click();
    await field(page, "项目名称").fill("个人学习");
    await field(page, "目录名").fill("另一个");
    await make.click();
    await expect(dialog.getByRole("alert")).toContainText("项目名称已存在");
    expect(await there(join(hubHome, "Alex", "另一个"))).toBe(false);
    // 目录重名：里面有东西，先问。
    await writeFile(join(path, "书单.md"), "一本");
    await field(page, "项目名称").fill("读书");
    await field(page, "目录名").fill("个人学习");
    await make.click();
    await expect(dialog.getByRole("alert")).toContainText("里面有内容");
    expect(await all()).toHaveLength(1);
    await capture(page, "directory-occupied");
    await button(dialog, "直接用它").click();
    await expect(page.getByRole("heading", { name: "读书", exact: true })).toBeVisible();
    expect(await readFile(join(path, "书单.md"), "utf8")).toBe("一本");

  });

for (const width of [1440, 390])
  test(width + "px 先不定的项目，以后在项目页建目录，换个位置，带 Git", async ({ page, request, hubHome }) => {
    await page.setViewportSize({ width, height: 900 });
    const dialog = page.getByRole("dialog");
    const all = async () => (await request.get("/api/v1/projects", { headers: { "X-Alex-Web": "1" } })).json();
    await page.goto("/projects");
    await button(page, "新建项目").click();
    await field(page, "项目名称").fill("小工具");
    await choose(page, "先不定");
    await capture(page, "no-directory");
    await button(page, "创建项目").click();
    await expect(page.getByRole("heading", { name: "小工具", exact: true })).toBeVisible();
    await mkdir(join(hubHome, "代码"));
    await capture(page, "project-without-directory");
    await part(page, "仓库与目录");
    await button(page.locator("main"), "建目录").click();
    await button(dialog, "换个位置").click();
    await button(dialog, "代码").click();
    await expect(dialog.locator("[data-current-path]")).toHaveText(join(hubHome, "代码"));
    await button(dialog, "放在这里").click();
    const tool = join(hubHome, "代码", "小工具");
    await expect(dialog.locator("[data-new-directory]")).toHaveText(tool);
    await field(page, "同时初始化 Git").check();
    await button(dialog, "建目录并保存").click();
    await expect(dialog).toHaveCount(0);
    expect((await stat(join(tool, ".git"))).isDirectory()).toBe(true);
    const saved = (await all()).find((p) => p.name === "小工具");
    expect(saved.folders).toHaveLength(1);
    expect(saved.folders[0]).toMatchObject({ path: tool, vcs: "git" });
  });

test("设备太旧不会建目录，说清楚，不让点", async ({ page }) => {
  await page.route("**/api/v1/projects/browse", async (route) => {
    const reply = await route.fetch(), body = await reply.json();
    delete body.new_in;
    await route.fulfill({ response: reply, json: body });
  });
  await page.goto("/projects");
  await button(page, "新建项目").click();
  await field(page, "项目名称").fill("个人学习");
  await expect(page.getByText("版本太旧，还不会建目录")).toBeVisible();
  await expect(button(page, "建目录并创建项目")).toBeDisabled();
});

for (const width of [1440, 390])
  test(width + "px 归进项目的对话列在项目页，写着眼下怎么样；手机上先是名单，点开才是项目", async ({ page, request }) => {
    const headers = { "X-Alex-Web": "1" };
    const made = async (name) => (await (await request.post("/api/v1/projects", { headers, data: { name, folders: [] } })).json()).id;
    for (const name of ["照片", "花园", "阅读"]) await made(name);
    const id = await made("值班");
    const { thread_id } = await (await request.post("/api/v1/chat/send", { headers, data: { prompt: "排一下下周的班", harness: "fake", force_new_session: true } })).json();
    expect((await request.put(`/api/v1/threads/${thread_id}/project`, { headers, data: { project: id } })).ok()).toBe(true);
    await page.setViewportSize({ width, height: 844 });
    await page.goto("/projects");
    await expect(inProjects(page, "值班")).toBeInViewport();
    await inProjects(page, "值班").getByRole("button").click();
    await expect(page).toHaveURL("/projects/" + id);
    const row = talkRow(page, thread_id), head = page.getByRole("heading", { name: "值班", exact: true });
    await expect(row).toContainText("排一下下周的班");
    await expect(row).toContainText(/有新结果|已回复/);
    expect((await head.boundingBox()).y).toBeLessThan(180);
    await expect(inProjects(page, "值班")).toHaveCount(width === 390 ? 0 : 1);
    expect(await page.locator("main").evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0);
    await capture(page, "project-talks");
    await row.getByRole("button").click();
    await expect(page).toHaveURL("/c/" + thread_id);
  });
