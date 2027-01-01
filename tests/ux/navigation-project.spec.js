import { openDevice } from "./node-list.js";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { test, expect, capture, settledPanel, visit, openSearch, bar, openMore } from "./fixture.js";
import { openTree, sample, showAll, tree, thread, threads } from "./sidebar.js";

test.use({ entry: "domain" });
const button = (where, name) => where.getByRole("button", { name, exact: true });
const fits = async (where) => expect(await where.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);

for (const width of [1440, 390, 320]) {
  test.describe(width + "px", () => {
    test.use({ viewport: { width, height: 844 } });

    test("桌面菜单与手机底栏能到达 22 条路由，包含更多和设置下的入口", async ({ page, request }) => {
      test.setTimeout(70_000);
      const status = page.waitForResponse("**/api/v1/status");
      await page.goto("/");
      const response = await status;
      expect(response.ok()).toBe(true);
      const { version } = await response.json();
      expect(new URL(page.url()).protocol).toBe("https:");
      // 从界面点击，不能用直接 goto 代替。16 个页面和 6 个详情分别记录真实落点。
      const routes = [];
      const detail = async (name, pattern, selector) => {
        await expect(page).toHaveURL(pattern);
        await expect(page.locator(selector).first()).toBeVisible();
        routes.push({ name, url: page.url() });
      };
      for (const [name, path] of [
        ["事项", "/missions"], ["成果", "/results"], ["全部进度", "/progress"], ["对话", "/c"], ["项目", "/projects"], ["自动化", "/automations"],
        ["仓库", "/repositories"], ["设备", "/nodes"], ["知识库", "/knowledge"],
        ["设置", "/settings"], ["渠道", "/channels"], ["机器人档案", "/profiles"],
        ["模型", "/models"], ["运行", "/health"], ["用量与额度", "/health?view=use"], ["总台", "/"],
      ]) {
        await visit(page, name);
        await expect(page, name).toHaveURL(path);
        routes.push({ name, url: page.url() });
        if (name === "项目") {
          await expect(button(page, "创建第一个项目")).toBeVisible();
          await fits(page.locator("main"));
          await capture(page, "projects-empty");
        } else if (name === "全部进度") {
          await page.getByRole("navigation", { name: "事项视图" }).getByRole("link", { name: /全部事项/ }).click();
          await expect(page).toHaveURL("/results");
          await expect(button(page, "新建事项")).toBeVisible();
          await fits(page.locator("main"));
        } else if (name === "仓库") {
          const views = page.getByRole("navigation", { name: "设备视图" });
          await expect(views.getByRole("link", { name })).toHaveAttribute("aria-current", "page");
          await expect(button(page.locator("main"), "扫描设备")).toBeVisible();
          if (width >= 768) await expect(bar(page).getByRole("link", { name, exact: true })).toHaveAttribute("aria-current", "page");
          if (width < 768) {
            const more = await openMore(page);
            await expect(more.getByRole("menuitem", { name: "仓库", exact: true })).toHaveAttribute("aria-current", "page");
            await expect(more.getByRole("menuitem", { name: /^(用量与额度|每日反馈)$/ })).toHaveCount(0);
            await settledPanel(more, { parentDialog: true });
            await capture(page, "more-on-device");
            await page.keyboard.press("Escape");
            await expect(more).toHaveCount(0);
          }
          await capture(page, "device-repositories");
          await page.reload();
          await expect(views.getByRole("link", { name })).toHaveAttribute("aria-current", "page");
          await views.getByRole("link", { name: "设备" }).click();
          await expect(page).toHaveURL("/nodes");
          await views.getByRole("link", { name: "仓库" }).click();
          await expect(page).toHaveURL("/repositories");
        } else if (name === "设备") {
          await openDevice(page, "local");
          await detail("设备详情", /\/nodes\/nod_/, "main .page-head");
        } else if (name === "设置") {
          const settings = width < 768 ? page.getByRole("combobox", { name: "设置分类" }) : page.getByRole("navigation", { name: "设置分类" });
          if (width < 768) await settings.click();
          // 运行自己是菜单上的一项，设置的分类里不再列它和用量。
          const listed = width < 768 ? page.getByRole("listbox", { name: "设置分类" }).getByRole("option") : settings.getByRole("link");
          await expect(listed.filter({ hasText: /^模型$/ })).toHaveCount(1);
          await expect(listed.filter({ hasText: /^(运行|运行状况|可观测|用量与额度)$/ })).toHaveCount(0);
          if (width < 768) await page.keyboard.press("Escape");
          await capture(page, "settings-entries");
        } else if (name === "运行" || name === "用量与额度") {
          const views = page.getByRole("tablist", { name: "运行的视图" }), view = name === "运行" ? /^状况/ : name;
          await expect(page.locator("main h1")).toHaveText("运行");
          await expect(views.getByRole("tab", { name: view })).toHaveAttribute("aria-selected", "true");
          await expect(bar(page).locator('a[href="/telemetry"], a[href*="view="]')).toHaveCount(0);
          await page.reload();
          await expect(page).toHaveURL(path);
          await expect(views.getByRole("tab", { name: view })).toHaveAttribute("aria-selected", "true");
          await fits(page.locator("main"));
        } else if (name === "机器人档案") {
          await button(page.locator("main"), "新建").first().click();
          await detail("编辑档案", "/profiles/new", "main .page-head");
        }
        await fits(bar(page));
      }
      const project = await request.post("/api/v1/projects", { data: { name: "月度核对" } });
      expect(project.ok()).toBeTruthy();
      const { id } = await project.json();
      const work = await request.post("/api/v1/missions", { data: { project_id: id, title: "复核账单", goal: "复核账单" } });
      expect(work.ok()).toBeTruthy();
      const { mission } = await work.json();
      // 设备会话只需要一条本地样例。与正常对话共用列表，不能凭详情地址猜入口。
      await page.route("**/api/v1/device-sessions", r => r.fulfill({ json: { sessions: [
        { id: "ext", node_id: "nod_1", source: "codex", title: "导入的账单", project_id: id, updated: new Date().toISOString(), imported: true },
      ] } }));
      await page.route("**/api/v1/nodes/nod_1/sessions/codex/ext?*", r => r.fulfill({ json: { lines: [] } }));
      await page.reload();
      await visit(page, "项目");
      await page.locator(`main a[href="/projects/${id}"]`).click();
      await detail("项目详情", "/projects/" + id, "main h1");
      await visit(page, "事项");
      await page.locator("[data-mission-row]").filter({ hasText: "复核账单" }).click();
      await detail("事项目标", "/missions/" + mission.ID, "main .res-bar");
      await visit(page, "成果");
      await page.locator("[data-result]").filter({ hasText: "复核账单" }).click();
      await detail("成果详情", /\/results\/[^/]+$/, "main .res-bar");
      await openTree(page);
      await showAll(page);
      await tree(page).getByRole("treeitem", { name: /^导入的账单/ }).click();
      await detail("设备会话", "/nodes/nod_1/sessions/codex/ext", '[data-outside-talk="ext"]');
      expect(new Set(routes.map(r => r.url)).size).toBe(22);
      await test.info().attach("navigation-" + width + ".json", {
        body: JSON.stringify({ width, version, routes }, null, 2), contentType: "application/json",
      });
    });

    test("项目页直接开对话，实际执行目录、项目归属和草稿都对得上", async ({ page, request, hubHome }) => {
      const name = "离线记账工具", path = join(hubHome, "ledger");
      await mkdir(path);
      await page.goto("/");
      const composer = page.locator("main textarea:visible").first();
      await composer.fill("总台里没写完的周报");
      await composer.blur();
      await visit(page, "项目");
      await button(page, "新建项目").click();
      await page.getByLabel("项目名称").fill(name);
      await page.getByRole("radio", { name: "用已有的", exact: true }).click();
      await page.getByLabel("搜仓库或粘贴路径").fill(path);
      await page.getByLabel("搜仓库或粘贴路径").press("Enter");
      await button(page, "用这个目录").click();
      await button(page, "创建项目").click();
      await expect(page).toHaveURL(/\/projects\/prj_/);
      const projectURL = page.url();
      await expect(page.locator("main").getByText("在哪里做", { exact: true })).toBeVisible();
      await button(page, "调整").click();
      const places = page.getByRole("dialog", { name: "在哪里做" });
      await expect(places).toContainText("ledger");
      await expect(places.getByLabel("项目名称")).toHaveCount(0);
      await settledPanel(places);
      await capture(page, "where-to-work");
      await page.keyboard.press("Escape");
      await expect(places).toHaveCount(0);
      await capture(page, "project");
      await button(page.locator("main"), "在项目中对话").click({ timeout: 3500 });
      await expect(page).toHaveURL("/c");
      await expect(composer).toHaveValue("");
      await expect(composer).toBeFocused();
      await composer.fill("核对记账需求");
      await button(page, "发送消息").click();
      await expect(page).toHaveURL(/\/c\/thr_/);
      const conversation = page.url();
      const detail = await (await request.get("/api/v1/threads/" + conversation.split("/").at(-1))).json();
      expect(detail.session.CWD).toBe(path);
      expect(detail.thread.MissionID).toBeFalsy();
      await visit(page, "总台");
      await expect(composer).toHaveValue("总台里没写完的周报");
      await composer.blur();
      await (await openSearch(page)).fill(name);
      await page.getByRole("option", { name: "打开项目：" + name }).click();
      await expect(page).toHaveURL(projectURL);
      await page.reload();
      await page.locator("main").getByRole("link", { name: /核对记账需求/ }).click();
      await expect(page).toHaveURL(conversation);
    });

    test("手动新建只填目标，长目标有简短标题且不自动执行", async ({ page, request }) => {
      const goal = "核对每月预算执行情况并列出差异".repeat(5);
      await page.goto("/");
      await visit(page, "事项");
      await button(page, "新建事项").click();
      const create = button(page, "创建事项");
      await expect(create).toBeDisabled();
      await page.getByLabel("初始目标描述").fill(goal);
      await expect(create).toBeEnabled({ timeout: 3500 });
      await create.click();
      await expect(page).toHaveURL(/\/missions\/mis_/);
      const detail = await (await request.get("/api/v1/missions/" + page.url().split("/").at(-1))).json();
      expect(detail.mission.Title).toBe(goal.slice(0, 48) + "...");
      expect(detail.revisions.at(-1).Goal).toBe(goal);
      expect(detail.mailbox ?? []).toHaveLength(0);
      await page.reload();
      await expect(page.locator("main")).toContainText(goal);
      await fits(page.locator("main"));
      await capture(page, "one-goal");
    });
  });
}

for (const width of [1440, 320]) {
  test("按未读或失败筛选会话，结果不明与主动停止均不算失败 " + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 850 });
    const owner = [{ phase: "failed", thread_id: "thr_move", title: "搬家清单", detail: "上次没有完成" }];
    const stopped = thread("stopped", "停止的那次", "fake", "家里", 0, "08:22", { Status: "interrupted" });
    await sample(page, { owner, rows: [stopped, ...threads] });
    await page.goto("/");
    await openTree(page);
    const quick = page.getByRole("group", { name: "快速筛选" });
    const unread = quick.getByRole("button", { name: /^未读/ });
    await expect(unread).toBeVisible({ timeout: 3000 });
    await unread.click();
    await expect(tree(page)).toContainText("每周书单");
    await expect(tree(page)).not.toContainText("搬家清单");
    const failures = quick.getByRole("button", { name: /^没做完/ });
    await expect(failures).toHaveText(/没做完\s*1/);
    await failures.click();
    await expect(tree(page)).toContainText("搬家清单");
    await expect(tree(page)).not.toContainText("照片备份");
    await expect(tree(page)).not.toContainText("停止的那次");
    await expect(tree(page)).not.toContainText("每周书单");
    await capture(page, "failed-only");
    await failures.click();
    await expect(failures).toHaveAttribute("aria-pressed", "false");
    await expect(page.locator(".sb-seg [data-v=recent]")).toHaveAttribute("aria-pressed", "true");
    await page.locator(".sb-seg [data-v=all]").click();
    await expect(tree(page)).toContainText("每周书单");
  });

  test("项目搜索失败能重试，长名称不撑宽，空筛选可恢复且切换不带走旧条件 " + width, async ({ page, request }) => {
    await page.setViewportSize({ width, height: 850 });
    const name = "研发手册" + "超长项目名".repeat(9);
    const create = async (name) => {
      const project = await request.post("/api/v1/projects", { data: { name } });
      expect(project.ok(), await project.text()).toBeTruthy();
      const { id } = await project.json();
      const saved = await request.post("/api/v1/missions", { data: { project_id: id, title: name + "验收", goal: "检查示例" } });
      expect(saved.ok(), await saved.text()).toBeTruthy();
      return id;
    };
    const first = await create(name);
    const second = await create("其他计划");
    let down = true;
    await page.route("**/api/v1/projects", (route) => down ? route.fulfill({ status: 503, body: "稍后再试" }) : route.continue());
    await page.goto("/");
    await (await openSearch(page)).fill("研发手册");
    const retry = page.getByRole("option", { name: "项目列表没读到，重新读取" });
    await expect(retry).toBeVisible({ timeout: 5000 });
    down = false;
    await retry.click();
    const project = page.getByRole("option", { name: "打开项目：" + name });
    await expect(project).toBeVisible();
    await fits(page.locator(".pal-list"));
    await project.click();
    await expect(page).toHaveURL("/projects/" + first);
    await expect(page.getByRole("heading", { name, exact: true })).toBeVisible();
    await fits(page.locator("main"));
    const state = page.getByLabel("筛选项目事项");
    await state.selectOption("done");
    await expect(page.locator("main")).toContainText("没有匹配的事项");
    await button(page, "清空筛选").click();
    await expect(page.locator("main").getByRole("link", { name: /项目名验收/ })).toBeVisible();
    await state.selectOption("owner");
    await page.locator("main").getByRole("link", { name: /其他计划/ }).click();
    await expect(page).toHaveURL("/projects/" + second);
    await expect(state).toHaveValue("all");
    await expect(page.locator("main").getByRole("link", { name: /其他计划验收/ })).toBeVisible();
  });
}
