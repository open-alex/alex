import { test, captureTopicPage as capture } from "./topic-device.js";
import { expect } from "./fixture.js";
import { decider } from "./decider.js";
import { act, openTree, still, talk, tree } from "./sidebar.js";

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
      const box = page.locator("main textarea:visible");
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
      const row = talk(page, new RegExp("^" + sure));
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
