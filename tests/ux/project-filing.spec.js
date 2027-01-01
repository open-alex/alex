import { useEnglish } from "./english.js";
import { test, captureTopicPage as capture } from "./topic-device.js";
import { expect, visit } from "./fixture.js";
import { decider } from "./decider.js";
import { act, detail, pick } from "./project.js";
import { showAll, inGroup, openTree, still, talk } from "./sidebar.js";

// 建了项目，最近的对话正往里归：看得出在归、看到第几条，归完说一句，能撤回。项目删得掉，里面的都还在。从域名进。
test.use({ entry: "domain", here: false });

const web = { "X-Alex-Web": "1" };
const button = (page, name) => page.getByRole("button", { name, exact: true });
const listed = async (request) => {
  const { threads } = await (await request.get("/api/v1/threads?limit=200", { headers: web })).json();
  return Object.fromEntries(threads.map((th) => [th.Title, th.project?.name ?? ""]));
};
const about = ["风筝的标签太长", "风筝的颜色太深"], other = "今天吃什么";

/** 三条没归项目的对话，和一个放行一次才答一条的判断服务。 */
async function ready(request, desk) {
  for (const said of [...about, other]) await desk.send(said, "好了。");
  const service = await decider(), waiting = [];
  let free = false;
  service.project = async ({ current, projects }) => {
    if (!free) await new Promise((go) => waiting.push(go));
    const at = projects.find((p) => p.name === "风筝");
    return at && current.first.includes("风筝") ? [at.id, 0.99] : ["none", 0.99];
  };
  const set = await request.put("/api/v1/classifier", { headers: web, data: { on: true, candidates: [{ endpoint: service.url, model: "local" }] } });
  expect(set.ok(), await set.text()).toBe(true);
  const rest = () => {
    free = true;
    for (const go of waiting.splice(0)) go();
  };
  return {
    next: async () => {
      await expect.poll(() => waiting.length).toBeGreaterThan(0);
      waiting.shift()();
    },
    rest,
    close: () => { rest(); service.close(); },
  };
}
async function create(page, name) {
  await page.goto("/projects");
  await button(page, "新建项目").or(button(page, "创建第一个项目")).first().click();
  await page.getByLabel("项目名称", { exact: true }).fill(name);
  await page.getByRole("radio", { name: "先不定", exact: true }).click();
  await button(page, "创建项目").click();
  await expect(page.getByRole("heading", { name, exact: true })).toBeVisible();
}

for (const width of [390, 1440])
  test(width + "px 新建项目后看得出正在归、看到第几条，对话移进来，归完说几条，刷新还在，撤得回", async ({ page, request, desk }) => {
    await page.setViewportSize({ width, height: 880 });
    const judge = await ready(request, desk);
    // 从「没归项目」走进来的那几行，途中每一帧在哪儿、有没有被裁掉。
    await page.addInitScript(() => {
      window.way = [];
      const look = () => {
        for (const el of document.querySelectorAll("#hm-threads [data-moving]")) window.way.push([el.dataset.node, Math.round(el.getBoundingClientRect().top), getComputedStyle(el.closest(".sb-collapse-inner")).overflow]);
        requestAnimationFrame(look);
      };
      look();
    });
    try {
      await create(page, "风筝");
      const strip = page.locator("[data-filing]");
      await expect(strip).toContainText("看过 0/3 条");
      await expect(strip).toHaveAttribute("role", "progressbar");
      await expect(strip).toHaveAttribute("aria-valuemax", "3");
      if (width > 768) {
        await showAll(page);
        // 还没有一条归进来，左栏里已经有这个项目，写着看到第几条。
        await expect(page.getByRole("treeitem", { name: /^风筝，0 条对话，正在归最近的对话/ })).toContainText("0/3");
      }
      await judge.next();
      await expect(strip).toContainText("看过 1/3 条");
      await page.reload();
      if (width > 768) await showAll(page);
      await expect(strip, "刷新了还是看到第一条").toContainText("看过 1/3 条");
      await capture(page, "filing");
      // 只把动画放慢，才截得到走到半路的样子。
      const clock = await page.context().newCDPSession(page);
      await clock.send("Animation.setPlaybackRate", { playbackRate: 0.2 });
      judge.rest();
      if (width > 768) {
        await expect(page.locator("#hm-threads [data-moving]").first()).toBeVisible();
        await page.waitForTimeout(700);
        await capture(page, "moving");
      }
      await clock.send("Animation.setPlaybackRate", { playbackRate: 1 });
      await expect(strip).toContainText("归进来 2 条");
      await expect(page.locator("main").getByRole("progressbar")).toHaveCount(0);
      expect(await listed(request)).toEqual({ [about[0]]: "风筝", [about[1]]: "风筝", [other]: "" });
      if (width > 768) {
        const row = inGroup(page, "p:" + page.url().split("/").pop()).getByRole("treeitem", { name: new RegExp(about.join("|")) });
        await expect(row).toHaveCount(2);
        await still(page);
        const way = await page.evaluate(() => window.way);
        expect(new Set(way.map(([, top]) => top)).size, "路上有中间的位置，不是一下跳过去").toBeGreaterThan(3);
        expect(new Set(way.map(([, , overflow]) => overflow)), "路上没有被裁掉").toEqual(new Set(["visible"]));
        await expect(page.locator("#hm-threads [data-moving]")).toHaveCount(0);
      }
      await page.reload();
      await expect(strip, "刷新了结果还在").toContainText("归进来 2 条");
      await capture(page, "filed");
      await button(page, "撤回归类").click();
      await expect(page.locator(".toast")).toContainText("撤回了 2 条");
      await expect(strip).toHaveCount(0);
      expect(new Set(Object.values(await listed(request)))).toEqual(new Set([""]));

      // 又建一个：撤回过的不再动，没有要归进来的也说一声。
      await create(page, "账本");
      await expect(strip).toContainText("没有要归进来的");
      await button(page, "知道了").click();
      await expect(strip).toHaveCount(0);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    } finally {
      judge.close();
    }
  });

test("在别的页面时归完说一声，也能撤回；关了动效就直接到位", async ({ page, request, desk }) => {
  const judge = await ready(request, desk);
  try {
    await page.emulateMedia({ reducedMotion: "reduce" });
    await create(page, "风筝");
    await expect(page.locator("[data-filing]")).toContainText("看过 0/3 条");
    await showAll(page);
    await visit(page, "自动化");
    await page.evaluate(() => {
      window.moved = 0;
      new MutationObserver((all) => { window.moved += all.length; }).observe(document.querySelector("#hm-threads"), { subtree: true, attributeFilter: ["data-moving"] });
    });
    judge.rest();
    const toast = page.locator(".toast");
    await expect(toast).toContainText("「风筝」归进来 2 条");
    await toast.getByRole("button", { name: "撤回" }).click();
    await expect(toast).toContainText("撤回了 2 条");
    expect(new Set(Object.values(await listed(request)))).toEqual(new Set([""]));
    expect(await page.evaluate(() => window.moved)).toBe(0);
  } finally {
    judge.close();
  }
});

for (const width of [390, 1440])
  test(width + "px 删项目先说清留下什么，删完对话回到没归项目，正在跑的接着跑", async ({ page, request, desk }) => {
    await page.setViewportSize({ width, height: 880 });
    const { id: project } = await (await request.post("/api/v1/projects", { headers: web, data: { name: "风筝", folders: [] } })).json();
    const done = await desk.send(about[0], "好了。");
    const sent = await request.post("/api/v1/chat/send", { data: { prompt: about[1], harness: "cc" } });
    const { thread_id: running } = await sent.json();
    for (const id of [done, running]) expect((await request.put(`/api/v1/threads/${id}/project`, { headers: web, data: { project } })).ok()).toBe(true);
    const mission = await request.post("/api/v1/missions", { headers: web, data: { title: "改风筝的标签", goal: "标签改短", project_id: project } });
    expect(mission.ok(), await mission.text()).toBe(true);

    await page.goto("/projects/" + project);
    await expect(detail(page).getByRole("button", { name: /改风筝的标签/ })).toBeVisible();
    await act(page, "删除项目");
    const ask = page.getByRole("alertdialog", { name: "删除项目「风筝」？" });
    await expect(ask).toContainText("回到「没归项目」");
    await expect(ask).toContainText("目录和里面的文件不动");
    await ask.evaluate((el) => Promise.all(el.getAnimations({ subtree: true }).map((a) => a.finished)));
    await capture(page, "delete");
    await ask.getByRole("button", { name: "取消" }).click();
    await expect(ask).toHaveCount(0);
    expect((await (await request.get("/api/v1/projects", { headers: web })).json()).length, "取消就不删").toBe(1);

    await act(page, "删除项目");
    await ask.getByRole("button", { name: "删除项目" }).click();
    await expect(page.locator(".toast")).toContainText("项目「风筝」删掉了");
    await expect(page).toHaveURL(/\/projects$/);
    await expect(page.getByText("把相关工作放进一个项目")).toBeVisible();
    expect(new Set(Object.values(await listed(request)))).toEqual(new Set([""]));
    const { missions } = await (await request.get("/api/v1/missions", { headers: web })).json();
    expect(missions.map((m) => m.Title)).toContain("改风筝的标签");
    await openTree(page);
    await showAll(page);
    await expect(inGroup(page, "p:").getByRole("treeitem", { name: new RegExp(about.join("|")) })).toHaveCount(2);
    await capture(page, "deleted");

    await desk.answer(about[1], "颜色改浅了。", running);
    await talk(page, new RegExp("^" + about[1])).click();
    await expect(page.locator("main").getByText("颜色改浅了。").first()).toBeVisible();
  });

for (const width of [390, 1440])
  test(width + "px 合并项目先说清什么过去、什么不留，对话和事项都到另一个项目里，正在跑的接着跑", async ({ page, request, desk }) => {
    await page.setViewportSize({ width, height: 880 });
    const post = async (path, data) => {
      const res = await request.post("/api/v1/" + path, { headers: web, data });
      expect(res.ok(), await res.text()).toBe(true);
      return res.json();
    };
    const ids = {};
    for (const name of ["风筝", "手工", "菜谱"]) ids[name] = (await post("projects", { name, folders: [] })).id;
    const done = await desk.send(about[0], "好了。");
    const { thread_id: running } = await post("chat/send", { prompt: about[1], harness: "cc" });
    for (const id of [done, running]) expect((await request.put(`/api/v1/threads/${id}/project`, { headers: web, data: { project: ids["风筝"] } })).ok()).toBe(true);
    await post("missions", { title: "改风筝的标签", goal: "标签改短", project_id: ids["风筝"] });
    const names = async () => (await (await request.get("/api/v1/projects", { headers: web })).json()).map((p) => p.name).sort();
    const all = await names();

    // 从左栏点开。手机上是点「更多操作」。
    await page.goto("/");
    await openTree(page);
    await showAll(page);
    await inGroup(page, "p:" + ids["风筝"]).locator(".row.ws").hover();
    await inGroup(page, "p:" + ids["风筝"]).locator("[data-more]").click();
    await page.getByRole("menuitem", { name: "合并到别的项目…" }).click();
    const ask = page.getByRole("alertdialog", { name: "合并项目「风筝」" });
    await expect(ask).toContainText("不能一键拆开");
    await expect(ask.getByRole("button", { name: "合并", exact: true }), "没选合并到哪个，按不下去").toBeDisabled();
    await ask.getByRole("button", { name: "取消" }).click();
    await expect(ask).toHaveCount(0);
    expect(await names(), "取消就不动").toEqual(all);

    // 项目页上也有，并完就到那个项目里。
    await page.goto("/projects/" + ids["风筝"]);
    await act(page, "合并到别的项目");
    await ask.getByRole("combobox").click();
    await page.getByRole("option", { name: "手工" }).click();
    await ask.evaluate((el) => Promise.all(el.getAnimations({ subtree: true }).map((a) => a.finished)));
    await capture(page, "merge");
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
    await ask.getByRole("button", { name: "合并", exact: true }).click();
    await expect(page.locator(".toast")).toContainText("「风筝」并进「手工」了");
    await expect(page).toHaveURL(new RegExp("/projects/" + ids["手工"] + "$"));
    await expect(ask).toHaveCount(0);
    await expect(detail(page).getByRole("button", { name: /改风筝的标签/ })).toBeVisible();
    expect(await names()).toEqual(all.filter((name) => name !== "风筝"));
    expect(new Set(Object.values(await listed(request)))).toEqual(new Set(["手工"]));
    await openTree(page);
    await showAll(page);
    await expect(inGroup(page, "p:" + ids["手工"]).getByRole("treeitem", { name: new RegExp(about.join("|")) })).toHaveCount(2);
    await capture(page, "merged");

    await desk.answer(about[1], "颜色改浅了。", running);
    await talk(page, new RegExp("^" + about[1])).click();
    await expect(page.locator("main").getByText("颜色改浅了。").first()).toBeVisible();
  });

for (const width of [390, 1440])
  test(width + "px 建议新建项目只在确认后归入，忽略或创建后刷新都不再提示", async ({ page, request, desk }) => {
    await page.setViewportSize({ width, height: 880 });
    const service = await decider();
    service.newProject = ({ current, others }) => [
      about.includes(current.first) && about.includes(others[0].first) ? others[0].id : "none", 0.99,
    ];
    try {
      const set = await request.put("/api/v1/classifier", { headers: web, data: { on: true, candidates: [{ endpoint: service.url, model: "local" }] } });
      expect(set.ok()).toBe(true);
      for (const text of about) await desk.send(text, "好了。");
      await page.goto("/projects");
      const card = page.locator("main [data-suggestion]"), ask = page.getByRole("dialog", { name: "建议新建项目" });
      await expect(card).toContainText("2 条对话像是同一个项目");
      await button(card, "新建").click();
      for (const text of about) await expect(ask.getByRole("button", { name: text })).toBeVisible();
      expect(await listed(request)).toEqual({ [about[0]]: "", [about[1]]: "" });
      const projects = async () => (await request.get("/api/v1/projects", { headers: web })).json();
      expect(await projects()).toHaveLength(0);
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
      await capture(page, "project-suggestion");
      if (width === 390) {
        await button(ask, "忽略建议").click();
        await expect(card).toHaveCount(0);
        await page.reload();
        await expect(button(page, "创建第一个项目")).toBeVisible();
        expect(await projects()).toHaveLength(0);
      } else {
        await ask.getByLabel("项目名称", { exact: true }).fill("风筝");
        await button(ask, "创建并归入").click();
        await expect(page.getByRole("heading", { name: "风筝", exact: true })).toBeVisible();
        await page.reload();
        await expect(page.getByRole("heading", { name: "风筝", exact: true })).toBeVisible();
        expect(await projects()).toHaveLength(1);
        expect(await listed(request)).toEqual({ [about[0]]: "风筝", [about[1]]: "风筝" });
      }
      await expect(card).toHaveCount(0);
    } finally {
      service.close();
    }
  });

test("已有项目不合适才建议新建，手动移走后旧建议失效", async ({ request, desk }) => {
  const existing = await request.post("/api/v1/projects", { headers: web, data: { name: "账本", folders: [] } });
  const { id } = await existing.json();
  const service = await decider();
  service.project = ({ current }) => current.first === other ? ["uncertain", 0.99] : ["none", 0.99];
  service.newProject = () => ["T1", 0.99];
  const suggestion = async () => (await (await request.get("/api/v1/projects/filing", { headers: web })).json()).suggestion;
  try {
    const set = await request.put("/api/v1/classifier", { headers: web, data: { on: true, candidates: [{ endpoint: service.url, model: "local" }] } });
    expect(set.ok()).toBe(true);
    await desk.send(other, "好了。");
    const first = await desk.send(about[0], "好了。");
    const second = await desk.send(about[1], "好了。");
    await expect.poll(async () => (await suggestion())?.threads.sort()).toEqual([first, second].sort());
    const { key } = await suggestion();
    const move = await request.put("/api/v1/threads/" + first + "/project", { headers: web, data: { project: id } });
    expect(move.ok()).toBe(true);
    expect(await suggestion()).toBeUndefined();
    const stale = await request.post("/api/v1/projects/filing", { headers: web, data: { suggestion: key, name: "风筝" } });
    expect(stale.status()).toBe(409);
    expect(await (await request.get("/api/v1/projects", { headers: web })).json()).toHaveLength(1);
    expect(await listed(request)).toEqual({ [about[0]]: "账本", [about[1]]: "", [other]: "" });
  } finally {
    service.close();
  }
});

test("英文深色的新项目能看见归属进度和刷新后的结果", async ({ page, request, desk }) => {
  await page.emulateMedia({ colorScheme: "dark" });
  await useEnglish(request);
  const judge = await ready(request, desk);
  try {
    await page.goto("/projects");
    await button(page, "New project").or(button(page, "Create your first project")).first().click();
    await page.getByLabel("Project name", { exact: true }).fill("风筝");
    await page.getByRole("radio", { name: "Decide later", exact: true }).click();
    await button(page, "Create project").click();
    const strip = page.locator("[data-filing]");
    await expect(strip).toContainText("0/3 seen");
    await judge.next();
    await expect(strip).toContainText("1/3 seen");
    judge.rest();
    await expect(strip).toContainText(/2 moved in|Moved in: 2/);
    await page.reload();
    await expect(strip).toContainText(/2 moved in|Moved in: 2/);
    expect(await listed(request)).toEqual({ [about[0]]: "风筝", [about[1]]: "风筝", [other]: "" });
    await capture(page, "filed-en-dark");
  } finally {
    judge.close();
  }
});
