import { test, expect, settledPanel, capture, visit, wear } from "./fixture.js";
import { inspectRepository, leaveRepository, repositoryMenu } from "./node-list.js";
import { laptop } from "./device.js";
import { execFileSync } from "node:child_process";
import { join } from "node:path";
import { readFile, rename, writeFile } from "node:fs/promises";
for (const width of [390, 1440]) {
  test(
    width + "px 远端归并、同名区分和多仓库关联项目",
    async ({ page, hubHome, request }) => {
      await page.setViewportSize({ width, height: 880 });
      for (const [folder, origin] of [
        ["one/ui", "git@github.com:acme/ui.git"],
        ["two/copy", "https://github.com/acme/ui"],
        ["three/ui", "https://github.com/other/ui.git"],
        ["four/local", ""],
      ]) {
        const dir = join(hubHome, folder);
        execFileSync("git", ["init", "-q", "-b", "main", dir]);
        if (origin)
          execFileSync("git", ["-C", dir, "remote", "add", "origin", origin]);
        await writeFile(join(dir, "go.mod"), "module example.invalid/demo\n");
      }
      await page.goto("/");
      await visit(page, "项目");
      const click = (name) =>
        page.getByRole("button", { name, exact: true }).click();
      await expect(page.getByText("跨设备仓库")).toHaveCount(0);
      await expect(page.getByLabel("搜索仓库")).toHaveCount(0);
      await expect(page.getByRole("link", { name: "管理仓库" })).toHaveCount(0);
      await visit(page, "仓库");
      await expect(page.locator("main").getByRole("button", { name: "新建项目" })).toHaveCount(0);
      await expect(page).toHaveURL("/nodes?view=repo");
      await click("扫描仓库");
      await click("扫描并更新清单");
      await expect(page.getByText(/3 个仓库 · 4 个工作目录/)).toBeVisible();
      const rows = page.locator("[data-repository-row]"), sheet = page.getByRole("dialog");
      const a = rows.filter({ hasText: "github.com/acme/ui" }), other = rows.filter({ hasText: "github.com/other/ui" });
      await expect(rows, "同一远端并成一行，同名的分开").toHaveCount(3);
      await expect(a).toContainText("2 个目录");
      await expect(page.getByText("参考各工具会话的工作目录")).toHaveCount(0);
      await expect(page.getByRole("checkbox")).toHaveCount(0);
      await capture(page, "map");
      const detail = await inspectRepository(page, a);
      const facts = page.locator(".k-facts");
      await expect(facts).toContainText("github.com/acme/ui");
      await expect(detail).toContainText("main");
      await expect(facts).toContainText("Go");
      await expect(facts, "没有会话就不写").not.toContainText("会话");
      await expect(detail.locator("[data-copy]")).toHaveCount(2);
      await expect(page).toHaveURL(/\/nodes[?]view=repo&repo=/);
      await page.reload();
      await expect(facts).toContainText("github.com/acme/ui");
      await capture(page, "detail");
      await leaveRepository(page);
      await click("批量关联");
      await a.getByRole("checkbox").check();
      await other.getByRole("checkbox").check();
      await expect(page.getByText("已选 2 个仓库")).toBeVisible();
      await click("加入项目");
      await sheet.getByRole("button", { name: "新建项目", exact: true }).click();
      await sheet.getByLabel("项目名称").fill("研发工作");
      await expect(sheet.getByRole("list", { name: "已选的地方" }).locator("[data-place]")).toHaveCount(2);
      await click("创建项目");
      await expect(page).toHaveURL(/\/projects\/prj_/);
      await page.getByRole("tab", { name: /^仓库与目录/ }).click();
      await expect(page.locator("main").getByText("默认", { exact: true })).toHaveCount(1);
      const list = await (
        await request.get("/api/v1/projects", {
          headers: { "X-Alex-Web": "1" },
        })
      ).json();
      expect(list).toHaveLength(1);
      expect(list[0].folders, "同一个仓库在一台设备上只取一份").toHaveLength(2);
      await page.locator("main [data-place]").first().getByRole("button", { name: /更多操作$/ }).click();
      await page.getByRole("menuitem", { name: "打开仓库" }).click();
      const used = detail.locator('[data-used-by="研发工作"]');
      await expect(used).toBeVisible();
      await leaveRepository(page);
      await expect(a).toContainText("研发工作");
      await inspectRepository(page, a);
      await used.getByRole("button", { name: "研发工作", exact: true }).click();
      await expect(page).toHaveURL("/projects/" + list[0].id);
      await visit(page, "仓库");
      const by = (name) => page.getByRole("radio", { name, exact: true }).click();
      await by("按项目");
      await expect(page.getByRole("button", { name: /^研发工作\s*2$/ })).toHaveAttribute("aria-expanded", "true");
      await expect(rows.filter({ hasText: "主仓" })).toHaveCount(1);
      await capture(page, "by-project");
      await by("按设备");
      await expect(page.getByRole("button", { name: /^local\s*3$/ })).toBeVisible();
      await page.getByLabel("搜索仓库").fill("acme");
      await expect(rows).toHaveCount(1);
      await expect(a).toBeVisible();
      await expect(page.getByText(/3 个仓库 · 4 个工作目录/)).toBeVisible();
      await expect(
        await page
          .locator("main")
          .evaluate((m) => m.scrollWidth - m.clientWidth),
      ).toBeLessThanOrEqual(1);
    },
  );
}
test("会话仓库只读识别需逐次授权，不能直接转为项目执行目录", async ({
  page,
  hubHome,
  request,
}) => {
  const { mkdir } = await import("node:fs/promises");
  const { randomUUID } = await import("node:crypto");
  const repo = join(hubHome, "personal-checkout");
  const granted = join(hubHome, "approved");
  await mkdir(granted);
  await writeFile(
    join(hubHome, "nodes", "local", "project-roots.json"),
    JSON.stringify([granted]),
  );
  execFileSync("git", ["init", "-q", "-b", "main", repo]);
  const sessions = join(hubHome, ".claude", "projects", "sample");
  await mkdir(sessions, { recursive: true });
  const sid = randomUUID();
  await writeFile(
    join(sessions, sid + ".jsonl"),
    JSON.stringify({
      type: "user",
      entrypoint: "cli",
      sessionId: sid,
      cwd: repo,
      timestamp: new Date().toISOString(),
      message: { role: "user", content: "核对前端界面" },
    }) + "\n",
  );
  const click = (name) =>
    page.getByRole("button", { name, exact: true }).click();
  await page.goto("/repositories");
  await expect(page, "旧地址落到设备页的仓库里").toHaveURL("/nodes?view=repo");
  await click("扫描仓库");
  await page.getByRole("switch", { name: "参考各工具会话的工作目录" }).click();
  await click("扫描并更新清单");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await click("扫描仓库");
  await expect(page.getByText(/目录外还有 1 个会话/)).toBeVisible();
  await expect(
    page.getByText("personal-checkout", { exact: true }),
  ).toHaveCount(0);
  await page.getByRole("switch", { name: "这次也找授权目录外的会话仓库" }).click();
  await click("扫描并更新清单");
  const row = page.locator("[data-repository-row]").filter({ hasText: "personal-checkout" });
  await expect(row).toContainText("仅发现");
  await click("扫描仓库");
  await expect(
    page.getByRole("switch", { name: "这次也找授权目录外的会话仓库" }),
  ).not.toBeChecked();
  await click("取消");
  const endpoint = "/api/v1/projects/map",
    headers = { "X-Alex-Web": "1" };
  const data = await (await request.get(endpoint, { headers })).json();
  const res = await page.evaluate(
    async (data) =>
      (
        await fetch("/api/v1/projects/map", {
          method: "POST",
          headers: { "X-Alex-Web": "1", "Content-Type": "application/json" },
          body: JSON.stringify({
            Action: "link",
            Revision: data.State.Revision,
            Repos: [data.Groups[0].ID],
            Name: "不能导入",
          }),
        })
      ).status,
    data,
  );
  expect(res).toBe(409);
  expect(
    await (await request.get("/api/v1/projects", { headers })).json(),
  ).toEqual([]);
  const detail = await inspectRepository(page, row), editor = page.getByRole("dialog");
  await expect(detail).toContainText("仅发现，未授权执行");
  await click("加入项目");
  await editor.getByRole("button", { name: "新建项目", exact: true }).click();
  await editor.getByLabel("项目名称").fill("资料归档");
  await expect(editor.getByRole("list", { name: "已选的地方" })).toContainText("personal-checkout");
  await expect(editor.getByRole("list", { name: "已选的地方" })).toContainText("仅资料关联");
  await editor.getByRole("button", { name: "创建项目" }).click();
  await expect(editor).toHaveCount(0);
  const linked = await (
    await request.get("/api/v1/projects", { headers })
  ).json();
  expect(linked).toHaveLength(1);
  expect(linked[0].folders).toEqual([]);
  expect(linked[0].repositories[0].metadata_only).toBe(true);
  expect(JSON.stringify(linked)).not.toContain(repo);
  await page.goto("/repositories");
  await click("扫描仓库");
  await click("扫描并更新清单");
  await expect(page.getByText(/清单已更新/)).toBeVisible();
  await page.getByLabel("搜索仓库").fill("personal-checkout");
  await expect(row).toContainText("未扫描到");
  await inspectRepository(page, row);
  await expect(detail.locator("[data-copy]")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "加入项目", exact: true })).toBeDisabled();
  await repositoryMenu(page, "资料归档", "解除关联");
  await click("确认解除");
  await expect(page).toHaveURL("/nodes?view=repo");
  await expect(row).toHaveCount(0);
  await expect(page.getByText("当前清单中没有此仓库。")).toHaveCount(0);
  const [after] = await (await request.get("/api/v1/projects", { headers })).json();
  expect(after.repositories ?? []).toEqual([]);
});

test.describe("按设备解除仓库关联", () => {
  test.use({ entry: "domain" });
  for (const width of [390, 1440]) {
    test(width + "px 其他目录失效时只解除指定项目的全部副本", async ({
      page, hubHome, request,
    }) => {
      await page.setViewportSize({ width, height: 880 });
      const folders = ["app", "copy", "docs"].map((dir) => join(hubHome, dir));
      for (const dir of folders) {
        execFileSync("git", ["init", "-q", "-b", "main", dir]);
        if (dir !== folders[2])
          execFileSync("git", ["-C", dir, "remote", "add", "origin", "https://example.invalid/team/app.git"]);
        await writeFile(join(dir, "notes"), "keep");
      }
      await page.goto("/");
      await visit(page, "仓库");
      const click = (name) => page.getByRole("button", { name, exact: true }).click();
      await click("扫描仓库");
      await click("扫描并更新清单");
      await expect(page.getByText("2 个仓库 · 3 个工作目录")).toBeVisible();
      const api = "/api/v1/projects";
      const inventory = await (await request.get(api + "/map")).json();
      const app = inventory.Groups.find((g) => g.Name === "app");
      const node = app.Locations[0].Node;
      for (const name of ["研发", "交付"]) {
        const created = await request.post(api, { data: {
          name,
          // A project can have several explicitly chosen copies on the same device.
          folders: folders.map((path) => ({ node_id: node, path })),
          repositories: [{ id: app.ID, primary: true }],
        } });
        expect(created.ok(), await created.text()).toBeTruthy();
      }
      const projects = async () => (await request.get(api)).json();
      const before = await projects();
      const original = before.find((p) => p.name === "研发");
      expect(original.folders.filter((f) => f.repository_id === app.ID)).toHaveLength(2);
      await rename(folders[2], folders[2] + "-moved");
      await page.reload();
      await page.getByRole("radio", { name: "按设备", exact: true }).click();
      await page.getByLabel("搜索仓库").fill("team/app");
      const sheet = await inspectRepository(page, page.locator("[data-repository-row]"));
      const link = sheet.locator('[data-used-by="研发"]'), rest = sheet.locator('[data-used-by="交付"]');
      await expect(link).toBeVisible();
      await capture(page, "unlink");
      await repositoryMenu(page, "研发", "解除关联");
      const confirm = page.getByRole("alertdialog");
      await expect(confirm).toContainText("从「研发」解除「app」的关联");
      await expect(confirm).toContainText("所有设备");
      await settledPanel(confirm);
      await capture(page, "confirm-unlink");
      await click("取消");
      await expect(link).toBeVisible();
      expect(await projects()).toEqual(before);
      await repositoryMenu(page, "研发", "解除关联");
      await click("确认解除");
      await expect(link).toHaveCount(0);
      await expect(rest).toBeVisible();
      await page.reload();
      await expect(rest).toBeVisible();
      await expect(link).toHaveCount(0);
      await expect(sheet.locator("[data-copy]")).toHaveCount(2);
      const after = await projects();
      const changed = after.find((p) => p.name === "研发");
      expect(changed.folders.map((f) => f.path)).toEqual([folders[2]]);
      expect(changed.repositories).toMatchObject([{ name: "docs", primary: true }]);
      expect(after.find((p) => p.name === "交付")).toEqual(before.find((p) => p.name === "交付"));
      // The existing editor must also be able to save this removal.
      await repositoryMenu(page, "交付", "管理关联");
      await click("移除 app");
      await click("保存关联");
      await expect(page.getByRole("dialog")).toHaveCount(0);
      const other = (await projects()).find((p) => p.name === "交付");
      expect(other.folders.map((f) => f.path)).toEqual([folders[2]]);
      for (const dir of folders.slice(0, 2))
        expect(await readFile(join(dir, "notes"), "utf8")).toBe("keep");
    });
  }
});

for (const width of [390, 1440]) {
  test(
    width + "px 仓库入口、跨项目共享、按设备核对副本和目录权限",
    async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      const nodes = ["Studio", "Notebook", "Build"].map((Name, i) => ({
        ID: "dev" + i,
        Name,
        Status: i === 2 ? "offline" : "online",
        Harnesses: [],
      }));
      const Groups = [
        "portal",
        "service",
        "design-system",
        "metrics",
        "cli",
      ].map((Name, i) => ({
        ID: Name,
        Name,
        Remote: "git.example.org/atlas/" + Name,
        Sessions: 12 - i,
        Locations: (i === 2 ? [0, 1, 1, 2] : i === 1 ? [0, 2] : [0]).map(
          (n, j) => ({
            Node: nodes[n].ID,
            Name: nodes[n].Name,
            Path: "/work/" + Name + j,
            Main: "/work/" + Name + (j === 2 ? 1 : j),
            Branch: j === 2 ? "feature/reports" : "main",
            DiscoveryOnly: n !== 0 || i === 4,
            Tools: ["TypeScript"],
            Sessions: 1,
          }),
        ),
      }));
      const projects = ["商家工作台", "数据服务", "发布工具"].map(
        (name, i) => ({
          id: "project" + i,
          name,
          folders: [],
          mission_ids: [],
          repositories: [[0, 2], [1, 2, 3], []][i].map((j, k) => ({
            id: Groups[j].ID,
            primary: k === 0,
            alias: Groups[j].Name,
          })),
        }),
      );
      await page.route("**/api/v1/projects", (r) =>
        r.fulfill({ json: projects }),
      );
      await page.route("**/api/v1/nodes", (r) =>
        r.fulfill({ json: { nodes } }),
      );
      await page.route("**/api/v1/projects/map", (r) =>
        r.fulfill({
          json: {
            State: {
              Revision: 1,
              Nodes: [],
              Automatic: false,
              UseSessions: false,
            },
            Groups,
          },
        }),
      );
      await page.goto("/");
      if (width !== 390) await wear(page, "深色");
      await visit(page, "仓库");
      await expect(page).toHaveURL("/nodes?view=repo");
      const button = (name) => page.locator("main").getByRole("button", { name }), by = (name) => page.getByRole("radio", { name, exact: true });
      const shared = page.locator('[data-repository-row="design-system"]'), dialog = page.locator("[data-repository]");
      await expect(shared).toHaveCount(1);
      await expect(shared).toContainText("2 个项目共享");
      await expect(shared).toContainText("4 个目录");
      await settledPanel(page.locator("main"));
      await capture(page, "repository-list");
      await by("按项目").click();
      for (const name of [/^商家工作台\s*2$/, /^数据服务\s*3$/]) await expect(button(name)).toHaveAttribute("aria-expanded", "true");
      await button(/^还没有仓库的项目\s*1$/).click();
      await expect(button("发布工具")).toBeVisible();
      await expect(shared).toHaveCount(2);
      await expect(shared.first()).toContainText("1 个已授权");
      await expect(shared.first()).toContainText("2 个项目共享");
      expect(await page.locator("main").evaluate(el=>el.scrollWidth-el.clientWidth)).toBeLessThanOrEqual(1);
      await expect(page.getByText(/5 个仓库 · 9 个工作目录/)).toBeVisible();
      await expect(page.locator("main [data-repository-row]").filter({ hasText: "/work/" })).toHaveCount(0);
      await capture(page, "shared");
      await by("按设备").click();
      await expect(button(/^Build\s*离线/)).toBeVisible();
      await page.getByLabel("搜索仓库").fill("design-system");
      await expect(shared).toHaveCount(3);
      await expect(shared.nth(1)).toContainText("2 个目录");
      await expect(shared.nth(1)).toContainText("仅发现");
      await expect(shared.first(), "能做事的不用说").not.toContainText("仅发现");
      await capture(page, "devices");
      await inspectRepository(page, shared.nth(1));
      await expect(dialog.locator("[data-copy]")).toHaveCount(4);
      await expect(dialog.locator("[data-copy]").filter({ hasText: "已授权执行" }).filter({ hasNotText: "未授权" })).toHaveCount(1);
      await expect(dialog).toContainText("附加工作树");
      await expect(dialog.locator("[data-used-by]")).toHaveCount(2);
      await capture(page, "multi-detail");
      await page.goBack();
      await expect(page).toHaveURL("/nodes?view=repo&by=device");
      await expect(page.getByLabel("搜索仓库")).toHaveValue("design-system");
      await page.getByLabel("搜索仓库").fill("Notebook");
      await expect(shared).toHaveCount(1);
      await expect(shared).toContainText("2 个目录");
      await page.getByLabel("搜索仓库").fill("absent");
      await expect(page.getByText("没有匹配的仓库")).toBeVisible();
      await page.locator("main").getByRole("button", { name: "清空", exact: true }).click();
      await expect(page.getByLabel("搜索仓库")).toHaveValue("");
      await expect(by("按设备")).toBeChecked();
      await button(/^Build\s*离线/).click();
      await expect(button(/^Build\s*离线/)).toHaveAttribute("aria-expanded", "false");
    },
  );
}

test.describe("只扫其中一台", () => {
  test.use({ entry: "domain" });
  for (const width of [390, 1440]) {
    test(width + "px 扫到一半刷新页面，扫描接着做完，清单自己更新", async ({ page, hubHome, request, site }) => {
      await page.setViewportSize({ width, height: 880 });
      execFileSync("git", ["init", "-q", "-b", "main", join(hubHome, "here")]);
      const begun = Promise.withResolvers(), slow = Promise.withResolvers();
      const far = await laptop(request, site, { answers: { "hub.repository_map": () => { begun.resolve(); return slow.promise; } } });
      try {
        await page.goto("/nodes?view=repo");
        const scan = page.getByRole("button", { name: "扫描仓库", exact: true });
        await scan.click();
        await page.getByRole("button", { name: "扫描并更新清单", exact: true }).click();
        await begun.promise;
        await expect(page.getByRole("dialog"), "设备还没答复，窗口已经关了").toHaveCount(0);
        await capture(page, "scan-in-background");
        await page.goto("/projects");
        await page.goto("/nodes?view=repo");
        await expect(page.getByText("正在扫描，完成后清单自动更新")).toBeVisible();
        await expect(scan).toBeDisabled();
        await expect(page.getByRole("button", { name: "选择扫描设备", exact: true }), "不引人再扫一次").toHaveCount(0);
        await capture(page, "scan-goes-on");
        slow.resolve({ Roots: 1, Copies: [{ Path: "/work/far-away", Main: "/work/far-away", Branch: "main" }] });
        await expect(page.getByText("2 个仓库 · 2 个工作目录")).toBeVisible();
        await expect(page.getByText("正在扫描，完成后清单自动更新")).toHaveCount(0);
        await expect(scan).toBeEnabled();
      } finally { slow.resolve({ Roots: 1, Copies: [] }); far.leave(); }
    });
    test(width + "px 没勾的设备保留上次扫到的仓库，在线的默认都勾上", async ({ page, hubHome, request, site }) => {
      await page.setViewportSize({ width, height: 880 });
      execFileSync("git", ["init", "-q", "-b", "main", join(hubHome, "here")]);
      let asked = 0;
      const far = await laptop(request, site, { answers: { "hub.repository_map": () => {
        asked++;
        return { Roots: 1, Copies: [{ Path: "/work/far-away", Main: "/work/far-away", Branch: "main" }] };
      } } });
      try {
        await page.goto("/nodes?view=repo");
        const click = (name) => page.getByRole("button", { name, exact: true }).click(), dialog = page.getByRole("dialog");
        const devices = page.getByRole("group", { name: "扫描哪些设备" }).getByRole("checkbox");
        const both = async () => {
          await expect(page.getByText("2 个仓库 · 2 个工作目录")).toBeVisible();
          for (const name of ["here", "far-away"]) await expect(page.locator("[data-repository-row]").filter({ hasText: name })).toBeVisible();
        };
        await click("扫描仓库");
        await expect(devices).toHaveCount(2);
        for (const one of await devices.all()) await expect(one).toBeChecked();
        await click("扫描并更新清单");
        await expect(dialog).toHaveCount(0);
        await both();
        await click("扫描仓库");
        await dialog.getByRole("checkbox", { name: /laptop/ }).uncheck();
        await click("扫描并更新清单");
        await expect(dialog).toHaveCount(0);
        expect(asked, "没勾的不去问").toBe(1);
        await both();
        await page.reload();
        await both();
        await capture(page, "scanned-one");
      } finally { far.leave(); }
    });
  }
});
