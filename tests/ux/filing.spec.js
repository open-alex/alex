import { test, captureTopicPage as capture } from "./topic-device.js";
import { expect } from "./fixture.js";
import { decider } from "./decider.js";
import { showAll, act, openTree, still, talk, tree } from "./sidebar.js";

// 说的是哪个项目就列在哪个项目下面，不等做完；归错了撤得回，本人改过的不再动。从域名进。
test.use({ entry: "domain", here: false });

const web = { "X-Alex-Web": "1" };
const group = (page, name) => tree(page).getByRole("treeitem", { name: new RegExp("^" + name) }).first();
const listed = async (request, title) => {
  const { threads } = await (await request.get("/api/v1/threads?limit=200", { headers: web })).json();
  const th = threads.find((one) => one.Title === title);
  return th && { project: th.project?.name ?? "", by: th.project?.by ?? "", session: th.latest_session?.session_id, cwd: th.latest_session?.cwd, mission: th.MissionID };
};

for (const width of [390, 1440])
  test(width + "px 说到风筝就归到「风筝」，还在做的时候就看得到；撤得回，改过的不再动", async ({ page, request, desk }) => {
    await page.setViewportSize({ width, height: 880 });
    const classifier = await decider();
    try {
      for (const name of ["风筝", "账本"]) expect((await request.post("/api/v1/projects", { headers: web, data: { name, folders: [] } })).ok()).toBe(true);
      expect((await request.put("/api/v1/classifier", { headers: web, data: { on: true, candidates: [{ endpoint: classifier.url, model: "local" }] } })).ok()).toBe(true);
      classifier.project = ({ current, projects }) => {
        const at = projects.find((p) => p.name === "风筝");
        return current.first.includes("风筝") ? [at.id, 0.99] : [at.id, 0.97];
      };
      const sure = "风筝的侧栏放不下标题", unsure = "这个地方不对";
      await page.goto("/c");
      const box = page.locator("main .composer-editor [role=textbox]:visible");
      await box.fill(sure);
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      await expect.poll(async () => (await listed(request, sure))?.project, "没答完就归好了").toBe("风筝");
      const was = await listed(request, sure);
      expect(was.by).toBe("alex");
      await openTree(page);
      await expect(group(page, "风筝")).toBeVisible();
      await still(page);
      await capture(page, "filed-while-working");
      if (width === 390) await page.reload();
      await desk.answer(sure, "侧栏改窄了。");
      await expect(page.locator("main").getByText("侧栏改窄了。").first()).toBeVisible();

      await page.goto("/c");
      await box.fill(unsure);
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      await desk.answer(unsure, "哪里不对？");
      await expect(page.locator("main").getByText("哪里不对？").first()).toBeVisible();
      expect((await listed(request, unsure)).project, "没把握的不动").toBe("");

      await openTree(page);
      await showAll(page);
      const row = talk(page, new RegExp("^" + sure));
      await still(page); // 刚有一条新的，各行还在滑，指到的会变成别的行
      await act(page, row, /^归到项目…/);
      const menu = page.getByRole("menu", { name: "归到项目" });
      await expect(menu.getByText(/Alex 按内容归到了「风筝」/)).toBeVisible();
      await still(page);
      await capture(page, "choose");
      await menu.getByRole("menuitemradio", { name: "不归项目" }).click();
      await expect.poll(async () => (await listed(request, sure)).project).toBe("");
      await expect(page.locator(".toast")).toContainText("不归项目了");
      await page.locator(".toast").getByRole("button", { name: "撤回" }).click();
      await expect.poll(async () => (await listed(request, sure)).project).toBe("风筝");

      await act(page, row, /^归到项目…/);
      await menu.getByRole("menuitemradio", { name: "账本" }).click();
      await expect.poll(async () => (await listed(request, sure)).project).toBe("账本");
      // 又有了新项目，会再看一遍没归的，他改过的不动。
      expect((await request.post("/api/v1/projects", { headers: web, data: { name: "菜谱", folders: [] } })).ok()).toBe(true);
      await desk.restart();
      await page.reload();
      const now = await listed(request, sure);
      expect(now).toEqual({ ...was, project: "账本", by: "" });
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    } finally {
      classifier.close();
    }
  });

test("按住一条拖进空项目，刷新还在；拖到别处和 Esc 都不算；同一件事一起走，撤回各回各处；拖完不会点开它", async ({ page, request, desk }) => {
  const rowOf = (id) => page.locator(`#hm-threads [data-thread="${id}"]`);
  const drop = (name) => page.locator("#hm-threads .sb-ws-group").filter({ has: page.getByRole("treeitem", { name: new RegExp("^" + name + "，") }) });
  const where = async (id) => {
    const { threads } = await (await request.get("/api/v1/threads?limit=200", { headers: web })).json();
    return threads.find((th) => th.ID === id).project?.name ?? "";
  };
  for (const name of ["风筝", "账本"]) expect((await request.post("/api/v1/projects", { headers: web, data: { name, folders: [] } })).ok()).toBe(true);
  const a = await desk.send("整理说明书", "整理好了。"), b = await desk.send("说明书加一页", "加了。"), c = await desk.send("另一件事", "好。");
  expect((await request.put(`/api/v1/threads/${a}/project`, { headers: web, data: { project: (await (await request.get("/api/v1/projects", { headers: web })).json()).find((p) => p.name === "账本").id } })).ok()).toBe(true);
  await page.goto("/");
  await showAll(page);
  await expect(rowOf(c)).toBeVisible();
  await expect(drop("风筝"), "平时不列空的项目").toHaveCount(0);
  const url = page.url();
  const lift = async (row) => {
    await expect(row).toBeVisible();
    await still(page); // 上一次松手后各行还在滑回原位，这时量到的位置会按到别的行上
    const at = await row.boundingBox();
    await page.mouse.move(at.x + 70, at.y + at.height / 2);
    await page.mouse.down();
    await page.mouse.move(at.x + 80, at.y + at.height / 2 + 12, { steps: 4 });
  };
  const over = async (name) => {
    await expect(drop(name)).toBeVisible();
    await still(page);
    const at = await drop(name).getByRole("treeitem").first().boundingBox();
    await page.mouse.move(at.x + 60, at.y + at.height / 2, { steps: 6 });
    await expect(drop(name)).toHaveAttribute("data-over", "true");
  };

  await lift(rowOf(c));
  await over("风筝");
  await expect(page.locator(".hm-lifted")).toHaveText("另一件事");
  await capture(page, "dragging");
  await page.keyboard.press("Escape");
  await expect(page.locator(".hm-lifted")).toHaveCount(0);
  await page.mouse.up();
  expect(await where(c), "Esc 不算").toBe("");
  await lift(rowOf(c));
  await page.mouse.move(900, 400, { steps: 6 });
  await page.mouse.up();
  expect(await where(c), "拖到外面不算").toBe("");

  await lift(rowOf(c));
  await over("风筝");
  await page.mouse.up();
  await expect.poll(() => where(c)).toBe("风筝");
  await expect(page.locator(".toast")).toContainText("归到「风筝」了");
  expect(page.url(), "没有点开它").toBe(url);
  await page.reload();
  await showAll(page);
  await expect(drop("风筝")).toBeVisible();
  await capture(page, "dropped");

  // 一条在账本，一条没归项目，归成一件以后一起拖，撤回各回各处。
  expect((await request.put(`/api/v1/threads/${b}/topic`, { headers: web, data: { with: a } })).ok()).toBe(true);
  await page.reload();
  await showAll(page);
  await lift(rowOf(b).first());
  await over("风筝");
  await page.mouse.up();
  await expect.poll(async () => [await where(a), await where(b)]).toEqual(["风筝", "风筝"]);
  await expect(page.locator(".toast")).toContainText("同一件事的 2 条一起");
  await page.locator(".toast").getByRole("button", { name: "撤回" }).click();
  await expect.poll(async () => [await where(a), await where(b)]).toEqual(["账本", ""]);

  // 没存成就回到原处，并且说一声。
  await page.route("**/threads/*/project", (r) => r.fulfill({ status: 500, contentType: "text/plain", body: "磁盘满了" }));
  await lift(rowOf(b).first());
  await over("风筝");
  await page.mouse.up();
  await expect(page.locator(".toast")).toContainText("没有归成：磁盘满了");
  expect(await where(b)).toBe("");
});

for (const width of [390, 1440])
  test(width + "px 没把握就列最像的三个让他点：点了就归，撤得回；说不归以后不再问", async ({ page, request, desk }) => {
    await page.setViewportSize({ width, height: 880 });
    const classifier = await decider();
    try {
      for (const name of ["风筝", "账本", "菜谱", "花园"]) expect((await request.post("/api/v1/projects", { headers: web, data: { name, folders: [] } })).ok()).toBe(true);
      expect((await request.put("/api/v1/classifier", { headers: web, data: { on: true, candidates: [{ endpoint: classifier.url, model: "local" }] } })).ok()).toBe(true);
      classifier.project = ({ projects }) => {
        const at = (name) => projects.find((p) => p.name === name).id;
        return ["none", 0.9, { none: 0.9, [at("账本")]: 0.06, [at("花园")]: 0.03, [at("风筝")]: 0.01, [at("菜谱")]: 0.001 }];
      };
      const said = "看看这个月的数";
      await page.goto("/c");
      await page.locator("main .composer-editor [role=textbox]:visible").fill(said);
      await page.getByRole("button", { name: "发送消息", exact: true }).click();
      const row = page.getByRole("group", { name: "归到哪个项目？" });
      await expect(row.getByRole("button")).toHaveText(["账本", "花园", "风筝", "其他…", "不归项目"]);
      await desk.answer(said, "都对得上。");
      await expect(page.locator("main").getByText("都对得上。").first()).toBeVisible();
      expect((await listed(request, said)).project, "只是建议").toBe("");
      await still(page);
      await capture(page, "guesses");
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);

      await row.getByRole("button", { name: "账本" }).click();
      await expect.poll(async () => (await listed(request, said)).project).toBe("账本");
      await expect(row).toHaveCount(0);
      await page.locator(".toast").getByRole("button", { name: "撤回" }).click();
      await expect(row).toBeVisible();

      await row.getByRole("button", { name: "其他…" }).click();
      await page.getByRole("menu", { name: "归到项目" }).getByRole("menuitemradio", { name: "菜谱" }).click();
      await expect.poll(async () => (await listed(request, said)).project).toBe("菜谱");
      await page.locator(".toast").getByRole("button", { name: "撤回" }).last().click();
      await expect(row).toBeVisible();

      await row.getByRole("button", { name: "不归项目" }).click();
      await expect(row).toHaveCount(0);
      await page.reload();
      await expect(page.locator("main").getByText("都对得上。").first()).toBeVisible();
      await expect(row, "说了不归就不再问").toHaveCount(0);
    } finally {
      classifier.close();
    }
  });

for (const width of [390, 1440])
  test(width + "px 对话顶上就能归到项目，写着在哪个里面，刷新还在，撤得回", async ({ page, request, desk }) => {
    await page.setViewportSize({ width, height: 880 });
    const phone = width === 390;
    for (const name of ["风筝", "账本"]) expect((await request.post("/api/v1/projects", { headers: web, data: { name, folders: [] } })).ok()).toBe(true);
    const title = "看一下今天的告警", id = await desk.send(title, "看过了，都恢复了。");
    await page.goto("/c/" + id);
    await expect(page.locator("main").getByText("看过了，都恢复了。").first()).toBeVisible();
    const bar = page.locator(".hm-bar .hm-filed");
    const more = page.getByRole("menu", { name: "更多" });
    const open = async () => {
      if (phone) {
        await page.locator(".hm-mtop").getByRole("button", { name: "更多", exact: true }).click();
        await more.getByRole("menuitem", { name: /^归到项目…/ }).click();
      } else await bar.click();
    };
    const shows = async (name) => {
      if (!phone) return expect(bar).toHaveText(name || "归到项目");
      await page.locator(".hm-mtop").getByRole("button", { name: "更多", exact: true }).click();
      await expect(more.getByRole("menuitem", { name: /^归到项目…/ })).toHaveText("归到项目…" + name);
      await page.keyboard.press("Escape");
      await expect(more).toHaveCount(0);
    };
    await shows("");
    await open();
    const menu = page.getByRole("menu", { name: "归到项目" });
    await still(page);
    await capture(page, "from-the-top");
    await menu.getByRole("menuitemradio", { name: "风筝" }).click();
    await expect.poll(async () => (await listed(request, title)).project).toBe("风筝");
    await expect(page.locator(".toast")).toContainText("归到「风筝」了");
    await shows("风筝");
    await still(page);
    await capture(page, "filed-from-the-top");
    await page.locator(".toast").getByRole("button", { name: "撤回" }).click();
    await expect.poll(async () => (await listed(request, title)).project).toBe("");
    await shows("");
    await open();
    await menu.getByRole("menuitemradio", { name: "账本" }).click();
    await expect.poll(async () => (await listed(request, title)).project).toBe("账本");
    await page.reload();
    await shows("账本");
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
  });
