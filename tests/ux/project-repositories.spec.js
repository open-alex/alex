import { test, expect, capture, settledPanel, visit } from "./fixture.js";
import { execFileSync } from "node:child_process";
import { join } from "node:path";
import { writeFile, stat } from "node:fs/promises";

for (const width of [390, 1440])
  test(
    width + "px 新建项目多选仓库、核对推断、重命名和解除关联",
    async ({ page, hubHome, request }) => {
      await page.setViewportSize({ width, height: 900 });
      for (const [name, pkg, dep] of [
        ["atlas-ui", "ui", "shared-kit"],
        ["atlas-copy", "ui", "shared-kit"],
        ["shared", "shared-kit", ""],
        ["other", "different", ""],
      ]) {
        const dir = join(hubHome, name);
        execFileSync("git", ["init", "-q", "-b", "main", dir]);
        execFileSync("git", [
          "-C",
          dir,
          "remote",
          "add",
          "origin",
          "https://example.invalid/team/" +
            (name === "atlas-copy" ? "atlas-ui" : name) +
            ".git",
        ]);
        await writeFile(
          join(dir, "package.json"),
          JSON.stringify({
            name: pkg,
            dependencies: dep ? { [dep]: "*" } : {},
            scripts: { build: "not-shared" },
          }),
        );
      }
      await page.goto("/");
      await visit(page, "项目");
      const button = (n) => page.getByRole("button", { name: n, exact: true });
      const click = (n) => button(n).click();
      const projects = async () =>
        await (
          await request.get("/api/v1/projects", {
            headers: { "X-Alex-Web": "1" },
          })
        ).json();
      // 清单在「仓库」页更新，不在新建项目里。
      await visit(page, "仓库");
      await click("扫描仓库");
      await click("扫描并更新清单");
      await expect(page.getByText(/3 个仓库 · 4 个工作目录/)).toBeVisible();
      await page.goto("/projects");
      await click("新建项目");
      const dialog = page.getByRole("dialog"), chosen = dialog.getByRole("list", { name: "已选的地方" }), rows = chosen.locator(":scope > li");
      await dialog.getByLabel("项目名称").fill("Atlas");
      await dialog.getByLabel("项目说明").fill("交付新的客户端");
      await dialog.getByRole("radio", { name: "用已有的", exact: true }).click();
      await expect(button("创建项目")).toBeDisabled();
      const offer = (name) => dialog.locator(`[data-repository="${name}"]`);
      await offer("atlas-ui").click();
      // 选了一个，和它有关的排到前面，写明凭什么。
      await expect(offer("shared")).toContainText("npm:shared-kit");
      await expect(dialog.locator("[data-repository]").first()).toHaveAttribute("data-repository", "shared");
      expect(await projects()).toHaveLength(0);
      await offer("shared").click();
      await expect(rows).toHaveCount(2);
      await expect(rows.filter({ hasText: "team/atlas-ui" })).toContainText("默认在这里做");
      await capture(page, "multi-project");
      expect(await dialog.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
      await click("创建项目");
      await expect(dialog).toHaveCount(0);
      await page.reload();
      await expect(page.locator("main").getByText("默认在这里做")).toHaveCount(1);
      const [p] = await projects();
      expect(p.description).toBe("交付新的客户端");
      expect(p.folders, "两份副本只取一份").toHaveLength(2);
      expect(p.repositories).toHaveLength(2);
      const primary = p.repositories.find((r) => r.primary);
      expect(primary.alias).toBe("atlas-ui");
      await settledPanel(page.locator("main"));
      await capture(page, "repo-links");
      const summary = page.locator("main summary").filter({ hasText: "atlas-ui" });
      await summary.click();
      await expect(page.locator("main code").getByText(p.folders.find((f) => f.repository_id === primary.id).path, { exact: true })).toBeVisible();
      await summary.click();
      await click("编辑项目");
      await expect(dialog.getByRole("region", { name: "在哪里做" })).toHaveCount(0);
      await expect(dialog.getByRole("searchbox")).toHaveCount(0);
      await expect(dialog.locator("input,textarea")).toHaveCount(2);
      await dialog.getByLabel("项目名称").fill("Atlas 客户端");
      await dialog.getByLabel("项目说明").fill("维护客户端和公共模块");
      await settledPanel(dialog);
      await capture(page, "edit-project");
      const edit = page.waitForRequest((r) => r.url().endsWith("/api/v1/projects") && r.method() === "POST");
      await click("保存项目");
      expect((await edit).postDataJSON()).toEqual({ edit: { id: p.id, revision: p.revision, name: "Atlas 客户端", description: "维护客户端和公共模块" } });
      await expect(dialog).toHaveCount(0);
      await page.reload();
      await expect(page.getByRole("heading", { name: "Atlas 客户端" })).toBeVisible();
      expect((await projects())[0]).toMatchObject({ folders: p.folders, repositories: p.repositories, description: "维护客户端和公共模块" });

      await click("调整");
      await expect(dialog.getByLabel("项目名称")).toHaveCount(0);
      await expect(dialog.getByLabel("项目说明")).toHaveCount(0);
      const ui = rows.filter({ hasText: "team/atlas-ui" });
      await ui.getByText("叫法和目录").click();
      await dialog.getByLabel("仓库别名 atlas-ui").fill("前端");
      await click("默认在 shared 里做");
      await settledPanel(dialog);
      await capture(page, "change-places");
      await click("保存关联");
      await expect(dialog).toHaveCount(0);
      expect((await projects())[0].repositories.map((r) => [r.alias, r.primary]).sort()).toEqual([["shared", true], ["前端", false]]);
      await click("调整");
      await click("移除 shared");
      await click("保存关联");
      await expect(dialog).toHaveCount(0);
      const [left] = await projects();
      expect(left.folders).toHaveLength(1);
      expect(left.repositories.map((r) => [r.alias, r.primary]), "默认的去掉了，剩下的顶上").toEqual([["前端", true]]);
      expect((await stat(join(hubHome, "shared", ".git"))).isDirectory()).toBeTruthy();

    },
  );
test("让 Agent 找相关仓库：只读，没等到回音再按还是同一句", async ({ page, hubHome, request }) => {
      const headers = { "X-Alex-Web": "1" }, dialog = page.getByRole("dialog");
      const click = (name) => page.getByRole("button", { name, exact: true }).click();
      const repo = join(hubHome, "atlas-ui");
      execFileSync("git", ["init", "-q", repo]);
      const { nodes: [{ ID: node }] } = await (await request.get("/api/v1/nodes", { headers })).json();
      const map = await (await request.get("/api/v1/projects/map", { headers })).json();
      expect((await request.post("/api/v1/projects/map", { headers, data: { Action: "scan", Revision: map.State.Revision, Nodes: [node], Automatic: false, UseSessions: false } })).ok()).toBe(true);
      expect((await request.post("/api/v1/projects", { headers, data: { name: "Atlas", folders: [{ node_id: node, path: repo }] } })).ok()).toBe(true);
      const [left] = await (await request.get("/api/v1/projects", { headers })).json();
      await page.goto("/projects");
      await page.route("**/api/v1/chat/send", (route) => route.fulfill({ json: { thread_id: "demo-thread" } }));
      await click("让 Agent 找相关仓库");
      await dialog.getByLabel("归纳执行器").selectOption("cc");
      // 头一次没等到回音，再按还是同一句，不会做两遍。
      await page.route("**/api/v1/chat/send", (route) => route.abort(), { times: 1 });
      const unheard = page.waitForRequest("**/api/v1/chat/send");
      await click("开始找");
      const { external_msg_id } = (await unheard).postDataJSON();
      expect(external_msg_id).toMatch(/^web_/);
      await expect(dialog).toContainText("没有连上 Alex");
      const sent = page.waitForRequest("**/api/v1/chat/send");
      await click("开始找");
      const body = (await sent).postDataJSON();
      expect(body.external_msg_id).toBe(external_msg_id);
      expect(body).toMatchObject({ permission_mode: "plan", harness: "cc", project_recognition: { automatic: true, project_id: left.id } });
      expect(body.project_recognition.repository_ids).toHaveLength(1);
      expect(body.prompt).not.toContain(hubHome);
      await expect(dialog.getByRole("link", { name: /去看这条对话/ })).toHaveAttribute("href", "/c/demo-thread");
});
test.describe("项目建议", () => {
  test.use({ entry: "domain" });
  test("Agent 草稿需本人确认，远端变化不落半个项目", async ({
    page,
    hubHome,
    request,
  }) => {
    const dirs = ["client", "payment"].map((folder) => join(hubHome, folder));
    for (const dir of dirs) execFileSync("git", ["init", "-q", dir]);
    await page.goto("/projects");
    const button = (n) => page.getByRole("button", { name: n, exact: true });
    await visit(page, "仓库");
    await button("扫描仓库").click();
    await button("扫描并更新清单").click();
    await expect(page.getByText(/2 个仓库 · 2 个工作目录/)).toBeVisible();
    const opts = { headers: { "X-Alex-Web": "1" } };
    const inv = await (await request.get("/api/v1/projects/map", opts)).json();
    const ids = inv.Groups.map((g) => g.ID);
    const draft = {
      name: "联调",
      description: "客户端与支付服务",
      project_id: "",
      primary_id: ids[0],
      repository_ids: ids,
      reasons: { [ids[0]]: "客户端入口", [ids[1]]: "支付依赖" },
      revision: inv.State.Revision,
    };
    await page.route("**/api/v1/projects/draft?*", (r) =>
      r.fulfill({ json: draft }),
    );
    await page.goto("/projects?draft=synthetic-review");
    await expect(page.getByRole("dialog")).toContainText("支付依赖");
    await expect(page.getByRole("list", { name: "已选的地方" }).locator(":scope > li")).toHaveCount(2);
    const projects = async () =>
      await (await request.get("/api/v1/projects", opts)).json();
    expect(await projects()).toEqual([]);
    await capture(page, "proposal");
    execFileSync("git", [
      "-C",
      dirs[1],
      "remote",
      "add",
      "origin",
      "https://example.invalid/new/repository",
    ]);
    await button("创建项目").click();
    await expect(page.getByRole("alert")).toContainText("不再一致");
    expect(await projects()).toEqual([]);
    execFileSync("git", ["-C", dirs[1], "remote", "remove", "origin"]);
    await button("创建项目").click();
    await expect(page.getByRole("dialog")).toHaveCount(0);
    const [p] = await projects();
    expect(p.repositories.find((r) => r.id === ids[1]).reason).toBe("支付依赖");
    expect(p.repositories.find((r) => r.primary).id).toBe(ids[0]);

    // 说明变更须在确认时可见，仍沿用本人写的项目名。
    Object.assign(draft, { project_id: p.id, name: "建议名", description: "建议说明", primary_id: ids[1] });
    await page.goto("/projects?draft=existing-review");
    const places = page.getByRole("dialog", { name: "在哪里做" });
    await expect(places).toContainText("联调");
    await expect(places.getByLabel("项目名称")).toHaveCount(0);
    await expect(places.getByLabel("项目说明")).toHaveValue(draft.description);
    await expect(places).toContainText("原说明");
    await expect(places).toContainText(p.description);
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 900 });
      await settledPanel(places);
      await capture(page, "review-" + width);
    }
    expect((await projects())[0].revision).toBe(p.revision);
    await button("保存项目").click();
    await expect(page).toHaveURL("/projects/" + p.id);
    await page.reload();
    const [saved] = await projects();
    expect(saved).toMatchObject({ name: p.name, description: draft.description });
    expect(saved.repositories.find((r) => r.primary).id).toBe(ids[1]);
  });
});
